package main

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

const maxSiriMessageBytes = 8 * 1024

type siriRequest struct {
	Message   string `json:"message"`
	RequestID string `json:"request_id"`
}

type siriResponse struct {
	OK        bool   `json:"ok"`
	Reply     string `json:"reply"`
	Model     string `json:"model"`
	LatencyMS int64  `json:"latency_ms"`
}

type siriCachedResponse struct {
	fingerprint string
	response    siriResponse
	createdAt   time.Time
	done        chan struct{}
}

type siriRequestStore struct {
	mu      sync.Mutex
	entries map[string]*siriCachedResponse
	max     int
	ttl     time.Duration
}

func newSiriRequestStore(max int, ttl time.Duration) *siriRequestStore {
	return &siriRequestStore{entries: make(map[string]*siriCachedResponse), max: max, ttl: ttl}
}

func (s *siriRequestStore) reserve(key, fingerprint string, now time.Time) (*siriCachedResponse, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for existingKey, entry := range s.entries {
		select {
		case <-entry.done:
			if now.Sub(entry.createdAt) > s.ttl {
				delete(s.entries, existingKey)
			}
		default:
		}
	}
	if existing := s.entries[key]; existing != nil {
		if existing.fingerprint != fingerprint {
			return nil, false, errSiriIDConflict
		}
		return existing, false, nil
	}
	if len(s.entries) >= s.max {
		return nil, false, errSiriCacheFull
	}
	entry := &siriCachedResponse{fingerprint: fingerprint, createdAt: now, done: make(chan struct{})}
	s.entries[key] = entry
	return entry, true, nil
}

var errSiriIDConflict = errors.New("Siri request ID conflict")
var errSiriCacheFull = errors.New("Siri retry cache full")

func (s *siriRequestStore) complete(entry *siriCachedResponse, result siriResponse) {
	s.mu.Lock()
	entry.response = result
	close(entry.done)
	s.mu.Unlock()
}

func (b *bridge) siri(response http.ResponseWriter, request *http.Request) {
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("X-Content-Type-Options", "nosniff")
	if !b.siriEnabled {
		writeAPIError(response, http.StatusNotFound, "Siri integration is disabled")
		return
	}
	if !b.authorizedSiri(response, request) {
		return
	}
	var body siriRequest
	if !decodeJSONRequestLimit(response, request, &body, maxSiriMessageBytes+512) {
		return
	}
	body.Message = strings.TrimSpace(body.Message)
	body.RequestID = strings.TrimSpace(body.RequestID)
	if body.Message == "" || len(body.Message) > maxSiriMessageBytes || !sessionIDPattern.MatchString(body.RequestID) {
		writeAPIError(response, http.StatusBadRequest, "message and a valid request_id are required")
		return
	}
	if !b.siriLimiter.allow(callerFingerprint(b.siriToken), time.Now()) {
		response.Header().Set("Retry-After", "60")
		writeAPIError(response, http.StatusTooManyRequests, "Siri request limit reached")
		return
	}

	fingerprint := siriFingerprint(body.Message)
	key := callerFingerprint(b.siriToken) + ":" + body.RequestID
	entry, owner, err := b.siriRequests.reserve(key, fingerprint, time.Now())
	if err != nil {
		if errors.Is(err, errSiriIDConflict) {
			writeAPIError(response, http.StatusConflict, "request_id was already used for a different command")
		} else {
			response.Header().Set("Retry-After", "60")
			writeAPIError(response, http.StatusTooManyRequests, "Siri retry capacity is temporarily full")
		}
		return
	}
	if !owner {
		select {
		case <-entry.done:
			writeSiriResponse(response, entry.response)
		case <-request.Context().Done():
			writeAPIError(response, http.StatusRequestTimeout, "request was cancelled")
		}
		return
	}

	result := b.runSiri(request.Context(), body.Message)
	b.siriRequests.complete(entry, result)
	writeSiriResponse(response, result)
}

func (b *bridge) authorizedSiri(response http.ResponseWriter, request *http.Request) bool {
	const prefix = "Bearer "
	header := request.Header.Get("Authorization")
	provided := strings.TrimPrefix(header, prefix)
	if !strings.HasPrefix(header, prefix) || len(provided) != len(b.siriToken) ||
		subtle.ConstantTimeCompare([]byte(provided), []byte(b.siriToken)) != 1 {
		response.Header().Set("WWW-Authenticate", "Bearer")
		writeAPIError(response, http.StatusUnauthorized, "unauthorized")
		return false
	}
	return true
}

func siriFingerprint(message string) string {
	sum := sha256.Sum256([]byte(message))
	return hex.EncodeToString(sum[:])
}

func (b *bridge) runSiri(parent context.Context, message string) siriResponse {
	started := time.Now()
	ctx, cancel := context.WithTimeout(parent, b.aiConfig.requestTimeout)
	defer cancel()
	if call, matched := deterministicNativeIntent(message); matched {
		outcome := executeFunctionCall(ctx, b.siriDeviceID, call, b.aiExecutor)
		return siriResponse{OK: outcome.action.OK != nil && *outcome.action.OK,
			Reply: conciseSiriActionReply(outcome.action), Model: "native-router", LatencyMS: time.Since(started).Milliseconds()}
	}
	if b.ai == nil || b.ai.apiKey == "" {
		return siriResponse{OK: false, Reply: "AI service is unavailable right now.", Model: "unavailable", LatencyMS: time.Since(started).Milliseconds()}
	}
	select {
	case b.aiSemaphore <- struct{}{}:
		defer func() { <-b.aiSemaphore }()
	case <-ctx.Done():
		return siriResponse{OK: false, Reply: "The request timed out. Please try again.", Model: "unavailable", LatencyMS: time.Since(started).Milliseconds()}
	default:
		return siriResponse{OK: false, Reply: "AI service is busy. Please try again shortly.", Model: "unavailable", LatencyMS: time.Since(started).Milliseconds()}
	}
	run, err := b.ai.runChat(ctx, nil, message, b.siriDeviceID, b.aiConfig.maxToolCalls, b.aiExecutor)
	if err != nil {
		reply := "I could not complete that request. Please try again."
		if isTimeoutError(err) || errors.Is(err, context.DeadlineExceeded) {
			reply = "The request timed out. Please try again."
		}
		return siriResponse{OK: false, Reply: reply, Model: run.model, LatencyMS: time.Since(started).Milliseconds()}
	}
	if hasUnconfirmedAction(run.actions) {
		run.reply = summarizeActions(run.actions)
		if run.reply == "" {
			run.reply = "The action needs approval or could not be confirmed on your PC."
		}
	}
	reply := strings.TrimSpace(run.reply)
	if len(reply) > 500 {
		reply = truncateUTF8(reply, 497) + "..."
	}
	return siriResponse{OK: !hasUnconfirmedAction(run.actions), Reply: reply, Model: run.model, LatencyMS: time.Since(started).Milliseconds()}
}

func conciseSiriActionReply(action chatAction) string {
	if action.OK != nil && *action.OK {
		if text := strings.TrimSpace(action.Result); text != "" {
			return text
		}
		return "Done."
	}
	if action.Outcome == "not_executed" || strings.Contains(strings.ToLower(action.Result), "unavailable") {
		return "Your PC is offline. The command was not run."
	}
	if action.Outcome == "unknown" {
		return "I could not confirm the result. Check your PC before trying again."
	}
	if strings.Contains(strings.ToLower(action.Result), "approval") || strings.Contains(strings.ToLower(action.Result), "pending") {
		return "This action is waiting for approval on your PC."
	}
	if text := strings.TrimSpace(action.Result); text != "" {
		return truncateUTF8(text, 500)
	}
	return "The action could not be completed."
}

func writeSiriResponse(response http.ResponseWriter, result siriResponse) {
	response.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(response).Encode(result); err != nil {
		// Response content is private request output; never include it in logs.
	}
}
