package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	defaultAIModel        = "gemini-3.1-flash-lite"
	maxAIRequestBytes     = 16 * 1024
	maxGeminiRequestBytes = 2 * 1024 * 1024
	maxAIResponseBytes    = 128 * 1024
	maxCachedChatReplies  = 64
	idempotencyTTL        = time.Hour
	maxFunctionRounds     = 2
	maxChatReplyBytes     = 8 * 1024
	maxActionResultBytes  = 2 * 1024
	maxStoredTurnBytes    = 64 * 1024
	maxStoredSessionBytes = 256 * 1024
	maxGeminiOutputTokens = 512
)

var modelNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
var sessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
var approvedAppIntentPattern = regexp.MustCompile(`\b(open|launch|start)\b.*\b(notepad|calculator)\b|\b(notepad|calculator)\b.*\b(open|launch|start)\b`)
var deviceProbeIntentPattern = regexp.MustCompile(`\b(ping|check (the )?(connection|status)|get status|status of (the )?(agent|device)|is (the )?(agent|device) (online|connected))\b`)
var directActionVerbs = `(?:open|launch|start|run|click|type|press|take|get|capture|share|control|use|access|check|view|browse|read|write|delete|move|copy|create|execute|install|uninstall|shutdown|restart|send|connect|disconnect|enable|disable|turn|screenshot|screen share)`
var directDesktopActionPattern = regexp.MustCompile(
	`(?i)^\s*(please\s+)?` + directActionVerbs + `\b|^\s*(can|could|would)\s+you\s+(please\s+)?` +
		directActionVerbs + `\b|^\s*i\s+(want|need)\s+you\s+to\s+` + directActionVerbs + `\b`,
)

type aiConfig struct {
	apiKey               string
	model                string
	fallbackModel        string
	endpoint             string
	requestTimeout       time.Duration
	maxConcurrent        int
	historyTurns         int
	sessionTTL           time.Duration
	maxSessions          int
	requestsPerMinute    int
	maxToolCalls         int
	maxVisualTasks       int
	maxVisualQueued      int
	maxVisualCalls       int
	maxVisualRequests    int
	maxVisualInputTokens int
	maxVisualTotalTokens int
	visualTaskTimeout    time.Duration
}

func loadAIConfig() (aiConfig, error) {
	cfg := defaultAIConfig()
	cfg.apiKey = strings.TrimSpace(os.Getenv("GOOGLE_AI_API_KEY"))
	cfg.model = envOrDefault("GOOGLE_AI_MODEL", defaultAIModel)
	cfg.fallbackModel = osEnv("GOOGLE_AI_FALLBACK_MODEL")

	var err error
	if cfg.requestTimeout, err = envSeconds("AI_REQUEST_TIMEOUT_SECONDS", 35, 5, 120); err != nil {
		return aiConfig{}, err
	}
	if cfg.maxConcurrent, err = envBoundedInt("AI_MAX_CONCURRENT_REQUESTS", 2, 1, 32); err != nil {
		return aiConfig{}, err
	}
	if cfg.historyTurns, err = envBoundedInt("AI_HISTORY_TURNS", 8, 1, 100); err != nil {
		return aiConfig{}, err
	}
	sessionMinutes, err := envBoundedInt("AI_SESSION_TTL_MINUTES", 60, 1, 1440)
	if err != nil {
		return aiConfig{}, err
	}
	cfg.sessionTTL = time.Duration(sessionMinutes) * time.Minute
	if cfg.maxSessions, err = envBoundedInt("AI_MAX_SESSIONS", 64, 1, 256); err != nil {
		return aiConfig{}, err
	}
	if cfg.requestsPerMinute, err = envBoundedInt("AI_RATE_LIMIT_PER_MINUTE", 20, 1, 10000); err != nil {
		return aiConfig{}, err
	}
	if cfg.maxToolCalls, err = envBoundedInt("AI_MAX_TOOL_CALLS", 3, 1, 10); err != nil {
		return aiConfig{}, err
	}
	if cfg.maxVisualTasks, err = envBoundedInt("VISUAL_MAX_ACTIVE_TASKS", 2, 1, 8); err != nil {
		return aiConfig{}, err
	}
	if cfg.maxVisualQueued, err = envBoundedInt("VISUAL_MAX_QUEUED_PER_DEVICE", 4, 1, 32); err != nil {
		return aiConfig{}, err
	}
	if cfg.maxVisualCalls, err = envBoundedInt("VISUAL_MAX_TOOL_CALLS", 25, 1, 100); err != nil {
		return aiConfig{}, err
	}
	if cfg.maxVisualRequests, err = envBoundedInt("VISUAL_MAX_MODEL_REQUESTS", 20, 1, 100); err != nil {
		return aiConfig{}, err
	}
	if cfg.maxVisualInputTokens, err = envBoundedInt("VISUAL_MAX_INPUT_TOKENS", 15000, 1, 1000000); err != nil {
		return aiConfig{}, err
	}
	if cfg.maxVisualTotalTokens, err = envBoundedInt("VISUAL_MAX_TOTAL_TOKENS", 20000, 1, 2000000); err != nil {
		return aiConfig{}, err
	}
	if cfg.maxVisualTotalTokens < cfg.maxVisualInputTokens {
		return aiConfig{}, errors.New("VISUAL_MAX_TOTAL_TOKENS must be greater than or equal to VISUAL_MAX_INPUT_TOKENS")
	}
	taskMinutes, err := envBoundedInt("VISUAL_TASK_TIMEOUT_MINUTES", 10, 1, 30)
	if err != nil {
		return aiConfig{}, err
	}
	cfg.visualTaskTimeout = time.Duration(taskMinutes) * time.Minute

	if !modelNamePattern.MatchString(cfg.model) {
		return aiConfig{}, errors.New("GOOGLE_AI_MODEL must contain 1-128 letters, digits, dots, underscores, or hyphens")
	}
	if cfg.fallbackModel != "" {
		if !modelNamePattern.MatchString(cfg.fallbackModel) || cfg.fallbackModel == cfg.model {
			return aiConfig{}, errors.New("GOOGLE_AI_FALLBACK_MODEL must be a valid model name different from GOOGLE_AI_MODEL")
		}
	}
	return cfg, nil
}

func defaultAIConfig() aiConfig {
	return aiConfig{
		apiKey:               strings.TrimSpace(os.Getenv("GOOGLE_AI_API_KEY")),
		model:                defaultAIModel,
		endpoint:             "https://generativelanguage.googleapis.com/v1beta",
		requestTimeout:       35 * time.Second,
		maxConcurrent:        2,
		historyTurns:         8,
		sessionTTL:           time.Hour,
		maxSessions:          64,
		requestsPerMinute:    20,
		maxToolCalls:         3,
		maxVisualTasks:       2,
		maxVisualQueued:      4,
		maxVisualCalls:       25,
		maxVisualRequests:    20,
		maxVisualInputTokens: 15000,
		maxVisualTotalTokens: 20000,
		visualTaskTimeout:    10 * time.Minute,
	}
}

func osEnv(name string) string {
	return strings.TrimSpace(os.Getenv(name))
}

func envSeconds(name string, fallback, min, max int) (time.Duration, error) {
	value, err := envBoundedInt(name, fallback, min, max)
	if err != nil {
		return 0, err
	}
	return time.Duration(value) * time.Second, nil
}

func envBoundedInt(name string, fallback, min, max int) (int, error) {
	value := os.Getenv(name)
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < min || parsed > max {
		return 0, fmt.Errorf("%s must be an integer from %d to %d", name, min, max)
	}
	return parsed, nil
}

type chatRequest struct {
	Message   string `json:"message"`
	SessionID string `json:"session_id,omitempty"`
	DeviceID  string `json:"device_id"`
	RequestID string `json:"request_id,omitempty"`
}

type tokenUsage struct {
	PromptTokens    int `json:"prompt_tokens"`
	CandidateTokens int `json:"candidate_tokens"`
	TotalTokens     int `json:"total_tokens"`
	ThoughtsTokens  int `json:"thoughts_tokens,omitempty"`
	ToolCallCount   int `json:"tool_call_count"`
}

type chatAction struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Outcome   string          `json:"outcome"`
	OK        *bool           `json:"ok,omitempty"`
	Result    string          `json:"result,omitempty"`
}

type chatResponse struct {
	Reply     string       `json:"reply"`
	Actions   []chatAction `json:"actions"`
	SessionID string       `json:"session_id"`
	RequestID string       `json:"request_id,omitempty"`
	Model     string       `json:"model"`
	LatencyMS int64        `json:"latency_ms"`
	Usage     tokenUsage   `json:"token_usage"`
}

type chatTurn struct {
	Contents []geminiContent
}

type cachedChatReply struct {
	fingerprint string
	response    chatResponse
	createdAt   time.Time
}

type chatSession struct {
	mu      sync.Mutex
	touched atomic.Int64
	turns   []chatTurn
	replies map[string]cachedChatReply
}

type aiSessionStore struct {
	mu           sync.Mutex
	sessions     map[string]*chatSession
	maxSessions  int
	historyTurns int
	sessionTTL   time.Duration
}

var errSessionStoreBusy = errors.New("conversation session is busy")
var errSessionStoreFull = errors.New("conversation session capacity reached")

func newAISessionStore(maxSessions, historyTurns int, ttl time.Duration) *aiSessionStore {
	return &aiSessionStore{
		sessions:     make(map[string]*chatSession),
		maxSessions:  maxSessions,
		historyTurns: historyTurns,
		sessionTTL:   ttl,
	}
}

func (s *aiSessionStore) acquire(key string, now time.Time) (*chatSession, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for existingKey, entry := range s.sessions {
		if now.Sub(time.Unix(0, entry.touched.Load())) > s.sessionTTL && entry.mu.TryLock() {
			delete(s.sessions, existingKey)
			entry.mu.Unlock()
		}
	}

	if entry := s.sessions[key]; entry != nil {
		if !entry.mu.TryLock() {
			return nil, nil, errSessionStoreBusy
		}
		entry.touched.Store(now.UnixNano())
		return entry, func() {
			entry.touched.Store(time.Now().UnixNano())
			entry.mu.Unlock()
		}, nil
	}

	if len(s.sessions) >= s.maxSessions {
		var oldestKey string
		var oldest *chatSession
		var oldestAt int64
		for candidateKey, candidate := range s.sessions {
			if !candidate.mu.TryLock() {
				continue
			}
			touched := candidate.touched.Load()
			candidate.mu.Unlock()
			if oldest == nil || touched < oldestAt {
				oldestKey, oldest, oldestAt = candidateKey, candidate, touched
			}
		}
		if oldest == nil {
			return nil, nil, errSessionStoreFull
		}
		delete(s.sessions, oldestKey)
	}

	entry := &chatSession{replies: make(map[string]cachedChatReply)}
	entry.mu.Lock()
	entry.touched.Store(now.UnixNano())
	s.sessions[key] = entry
	return entry, func() {
		entry.touched.Store(time.Now().UnixNano())
		entry.mu.Unlock()
	}, nil
}

func (s *aiSessionStore) canCacheReply(entry *chatSession, now time.Time) bool {
	s.pruneReplies(entry, now)
	return len(entry.replies) < maxCachedChatReplies
}

func (s *aiSessionStore) replyCacheRetryAfter(entry *chatSession, now time.Time) time.Duration {
	var earliest time.Time
	for _, cached := range entry.replies {
		expires := cached.createdAt.Add(idempotencyTTL)
		if earliest.IsZero() || expires.Before(earliest) {
			earliest = expires
		}
	}
	if earliest.IsZero() || !earliest.After(now) {
		return time.Second
	}
	return earliest.Sub(now)
}

func (s *aiSessionStore) cacheReply(entry *chatSession, requestID, fingerprint string, result chatResponse, now time.Time) {
	s.pruneReplies(entry, now)
	entry.replies[requestID] = cachedChatReply{
		fingerprint: fingerprint,
		response:    result,
		createdAt:   now,
	}
}

func (s *aiSessionStore) pruneReplies(entry *chatSession, now time.Time) {
	for key, cached := range entry.replies {
		if now.Sub(cached.createdAt) > idempotencyTTL {
			delete(entry.replies, key)
		}
	}
}

func (s *aiSessionStore) appendTurn(entry *chatSession, turn chatTurn) {
	encoded, err := json.Marshal(turn.Contents)
	if err != nil || len(encoded) > maxStoredTurnBytes {
		userMessage := ""
		if len(turn.Contents) > 0 {
			userMessage = visibleText(turn.Contents[0])
		}
		assistantMessage := ""
		for index := len(turn.Contents) - 1; index >= 0; index-- {
			if turn.Contents[index].Role == "model" {
				assistantMessage = visibleText(turn.Contents[index])
				if assistantMessage != "" {
					break
				}
			}
		}
		turn.Contents = []geminiContent{
			textContent("user", truncateUTF8(userMessage, maxChatReplyBytes)),
			textContent("model", truncateUTF8(assistantMessage, maxChatReplyBytes)),
		}
	}
	entry.turns = append(entry.turns, turn)
	for len(entry.turns) > s.historyTurns || sessionHistorySize(entry.turns) > maxStoredSessionBytes {
		if len(entry.turns) <= 1 {
			entry.turns = nil
			return
		}
		entry.turns = append([]chatTurn(nil), entry.turns[1:]...)
	}
}

func sessionHistorySize(turns []chatTurn) int {
	encoded, err := json.Marshal(turns)
	if err != nil {
		return maxStoredSessionBytes + 1
	}
	return len(encoded)
}

type rateBucket struct {
	window time.Time
	count  int
}

type aiRateLimiter struct {
	mu      sync.Mutex
	limit   int
	buckets map[string]rateBucket
}

func newAIRateLimiter(limit int) *aiRateLimiter {
	return &aiRateLimiter{limit: limit, buckets: make(map[string]rateBucket)}
}

func (l *aiRateLimiter) allow(caller string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	for key, bucket := range l.buckets {
		if now.Sub(bucket.window) >= time.Minute {
			delete(l.buckets, key)
		}
	}
	if _, exists := l.buckets[caller]; !exists && len(l.buckets) >= 1024 {
		return false
	}
	bucket := l.buckets[caller]
	if bucket.window.IsZero() || now.Sub(bucket.window) >= time.Minute {
		bucket = rateBucket{window: now}
	}
	if bucket.count >= l.limit {
		l.buckets[caller] = bucket
		return false
	}
	bucket.count++
	l.buckets[caller] = bucket
	return true
}

type geminiContent struct {
	Role  string            `json:"role,omitempty"`
	Parts []json.RawMessage `json:"parts"`
}

type geminiFunctionCall struct {
	ID   string                     `json:"id,omitempty"`
	Name string                     `json:"name"`
	Args map[string]json.RawMessage `json:"args"`
}

type geminiFunctionDeclaration struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters"`
}

type geminiToolSet struct {
	FunctionDeclarations []geminiFunctionDeclaration `json:"functionDeclarations"`
}

type geminiRequest struct {
	Contents          []geminiContent `json:"contents"`
	SystemInstruction *geminiContent  `json:"systemInstruction,omitempty"`
	Tools             []geminiToolSet `json:"tools,omitempty"`
	ToolConfig        *struct {
		FunctionCallingConfig struct {
			Mode string `json:"mode"`
		} `json:"functionCallingConfig"`
	} `json:"toolConfig,omitempty"`
	GenerationConfig struct {
		Temperature     float64 `json:"temperature"`
		MaxOutputTokens int     `json:"maxOutputTokens"`
	} `json:"generationConfig"`
}

type geminiResponse struct {
	Candidates []struct {
		Content      geminiContent `json:"content"`
		FinishReason string        `json:"finishReason"`
	} `json:"candidates"`
	UsageMetadata struct {
		PromptTokenCount     int `json:"promptTokenCount"`
		CandidatesTokenCount int `json:"candidatesTokenCount"`
		TotalTokenCount      int `json:"totalTokenCount"`
		ThoughtsTokenCount   int `json:"thoughtsTokenCount"`
	} `json:"usageMetadata"`
}

type geminiClient struct {
	apiKey        string
	endpoint      string
	httpClient    *http.Client
	model         string
	fallbackModel string
}

type providerError struct {
	status     int
	retryAfter time.Duration
	cause      error
}

type providerResponseError struct {
	status int
	cause  error
}

func (e *providerResponseError) Error() string { return e.cause.Error() }
func (e *providerResponseError) Unwrap() error { return e.cause }

func (e *providerError) Error() string {
	if e.cause != nil {
		return e.cause.Error()
	}
	return fmt.Sprintf("Gemini API returned HTTP %d", e.status)
}

func (e *providerError) Unwrap() error { return e.cause }

type toolOutcome struct {
	call   geminiFunctionCall
	action chatAction
	result map[string]any
}

type chatRun struct {
	turn               []geminiContent
	reply              string
	actions            []chatAction
	usage              tokenUsage
	model              string
	finalTextFromModel bool
}

type commandExecutor func(context.Context, string, command) (commandReply, bool, error)

func newGeminiClient(cfg aiConfig) *geminiClient {
	return &geminiClient{
		apiKey:   cfg.apiKey,
		endpoint: strings.TrimRight(cfg.endpoint, "/"),
		httpClient: &http.Client{
			Timeout: cfg.requestTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		model:         cfg.model,
		fallbackModel: cfg.fallbackModel,
	}
}

func (c *geminiClient) generate(ctx context.Context, model string, contents []geminiContent, tools bool) (geminiResponse, string, error) {
	instruction := "You are ExperienceAI. Respond conversationally. Only request the provided ping, get_status, or launch_approved_app functions when the user explicitly asks for those actions. Never invent or claim an action succeeded; use the function response and its confirmed result. You do not have shell, file, screenshot, or desktop-control tools."
	return c.generateWithInstruction(ctx, model, contents, tools, instruction)
}

func (c *geminiClient) generateWithInstruction(
	ctx context.Context,
	model string,
	contents []geminiContent,
	tools bool,
	instruction string,
) (geminiResponse, string, error) {
	return c.generateWithToolSet(ctx, model, contents, tools, instruction, nativeGeminiTools())
}

func (c *geminiClient) generateWithToolSet(
	ctx context.Context,
	model string,
	contents []geminiContent,
	tools bool,
	instruction string,
	toolSet []geminiToolSet,
) (geminiResponse, string, error) {
	result, usedModel, _, err := c.generateWithToolSetMeasured(
		ctx, model, contents, tools, instruction, toolSet, nil, nil,
	)
	return result, usedModel, err
}

func (c *geminiClient) generateWithToolSetMeasured(
	ctx context.Context,
	model string,
	contents []geminiContent,
	tools bool,
	instruction string,
	toolSet []geminiToolSet,
	beforeRequest func(string) (int, error),
	observeRequest func(visualInferenceDiagnostic),
) (geminiResponse, string, []visualInferenceDiagnostic, error) {
	diagnostics := make([]visualInferenceDiagnostic, 0, 3)
	activeModel := model
	generate := func(requestModel string) (geminiResponse, error) {
		estimatedInput := 0
		if beforeRequest != nil {
			var err error
			estimatedInput, err = beforeRequest(requestModel)
			if err != nil {
				return geminiResponse{}, err
			}
		}
		started := time.Now()
		result, err := c.generateOnce(ctx, requestModel, contents, tools, instruction, toolSet)
		diagnostic := visualInferenceDiagnostic{
			Model: requestModel, LatencyMS: time.Since(started).Milliseconds(),
			EstimatedInputTokens: estimatedInput,
		}
		if err == nil {
			diagnostic.ProviderHTTPStatus = http.StatusOK
			diagnostic.InputTokens = result.UsageMetadata.PromptTokenCount
			diagnostic.OutputTokens = result.UsageMetadata.CandidatesTokenCount
			diagnostic.ThoughtsTokens = result.UsageMetadata.ThoughtsTokenCount
			diagnostic.TotalTokens = result.UsageMetadata.TotalTokenCount
		} else {
			var apiErr *providerError
			if errors.As(err, &apiErr) {
				diagnostic.ProviderHTTPStatus = apiErr.status
			} else {
				var responseErr *providerResponseError
				if errors.As(err, &responseErr) {
					diagnostic.ProviderHTTPStatus = responseErr.status
				}
			}
			diagnostic.FailureReason = sanitizeVisualInferenceFailure(err)
		}
		diagnostics = append(diagnostics, diagnostic)
		if observeRequest != nil {
			observeRequest(diagnostic)
		}
		return result, err
	}

	for attempt := 0; attempt < 2; attempt++ {
		result, err := generate(activeModel)
		if err == nil {
			return result, activeModel, diagnostics, nil
		}
		var apiErr *providerError
		if !errors.As(err, &apiErr) || (apiErr.status != http.StatusTooManyRequests && apiErr.status != http.StatusServiceUnavailable) {
			return geminiResponse{}, activeModel, diagnostics, err
		}
		if attempt == 0 {
			if waitErr := waitForRetry(ctx, apiErr.retryAfter); waitErr != nil {
				return geminiResponse{}, activeModel, diagnostics, waitErr
			}
			continue
		}
		if c.fallbackModel != "" && activeModel != c.fallbackModel {
			fallbackResult, fallbackErr := generate(c.fallbackModel)
			if fallbackErr == nil {
				return fallbackResult, c.fallbackModel, diagnostics, nil
			}
			return geminiResponse{}, c.fallbackModel, diagnostics, fallbackErr
		}
		return geminiResponse{}, activeModel, diagnostics, err
	}
	return geminiResponse{}, activeModel, diagnostics, errors.New("Gemini request did not complete")
}

func (c *geminiClient) generateOnce(
	ctx context.Context,
	model string,
	contents []geminiContent,
	useTools bool,
	instructionText string,
	toolSet []geminiToolSet,
) (geminiResponse, error) {
	instruction := textContent("", instructionText)
	requestBody := geminiRequest{Contents: contents, SystemInstruction: &instruction}
	requestBody.GenerationConfig.Temperature = 0.3
	requestBody.GenerationConfig.MaxOutputTokens = maxGeminiOutputTokens
	if useTools {
		requestBody.Tools = toolSet
		requestBody.ToolConfig = &struct {
			FunctionCallingConfig struct {
				Mode string `json:"mode"`
			} `json:"functionCallingConfig"`
		}{}
		requestBody.ToolConfig.FunctionCallingConfig.Mode = "AUTO"
	}
	body, err := json.Marshal(requestBody)
	if err != nil {
		return geminiResponse{}, fmt.Errorf("encode Gemini request: %w", err)
	}
	if len(body) > maxGeminiRequestBytes {
		return geminiResponse{}, errors.New("Gemini request exceeded the size limit")
	}
	target := c.endpoint + "/models/" + url.PathEscape(model) + ":generateContent"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return geminiResponse{}, fmt.Errorf("create Gemini request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-goog-api-key", c.apiKey)

	response, err := c.httpClient.Do(request)
	if err != nil {
		return geminiResponse{}, fmt.Errorf("Gemini API request failed: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxAIResponseBytes))
		return geminiResponse{}, &providerError{
			status:     response.StatusCode,
			retryAfter: parseRetryAfter(response.Header.Get("Retry-After"), time.Now()),
			cause:      fmt.Errorf("Gemini API returned HTTP %d", response.StatusCode),
		}
	}
	limited := io.LimitReader(response.Body, maxAIResponseBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return geminiResponse{}, &providerResponseError{
			status: response.StatusCode, cause: fmt.Errorf("read Gemini response: %w", err),
		}
	}
	if len(data) > maxAIResponseBytes {
		return geminiResponse{}, &providerResponseError{
			status: response.StatusCode, cause: errors.New("Gemini response exceeded the size limit"),
		}
	}
	var decoded geminiResponse
	if err := json.Unmarshal(data, &decoded); err != nil {
		return geminiResponse{}, &providerResponseError{
			status: response.StatusCode, cause: fmt.Errorf("Gemini returned malformed JSON: %w", err),
		}
	}
	if len(decoded.Candidates) == 0 || decoded.Candidates[0].Content.Role != "model" ||
		len(decoded.Candidates[0].Content.Parts) == 0 {
		return geminiResponse{}, &providerResponseError{
			status: response.StatusCode, cause: errors.New("Gemini response did not contain a model candidate"),
		}
	}
	return decoded, nil
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	if value == "" {
		return time.Second
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 {
		if seconds > (1<<63-1)/int64(time.Second) {
			return time.Duration(1<<63 - 1)
		}
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil && when.After(now) {
		return when.Sub(now)
	}
	return time.Second
}

func waitForRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func nativeGeminiTools() []geminiToolSet {
	declarations := []geminiFunctionDeclaration{
		{
			Name:        "ping",
			Description: "Check whether the Windows agent is connected.",
			Parameters:  map[string]any{"type": "OBJECT", "properties": map[string]any{}},
		},
		{
			Name:        "get_status",
			Description: "Get the Windows agent's restricted-mode status.",
			Parameters:  map[string]any{"type": "OBJECT", "properties": map[string]any{}},
		},
		{
			Name:        "launch_approved_app",
			Description: "Launch one approved app on the connected Windows agent.",
			Parameters: map[string]any{
				"type": "OBJECT",
				"properties": map[string]any{
					"app": map[string]any{
						"type":        "STRING",
						"enum":        []string{"notepad", "calculator"},
						"description": "Must be notepad or calculator.",
					},
				},
				"required": []string{"app"},
			},
		},
	}
	return []geminiToolSet{{FunctionDeclarations: declarations}}
}

func (c *geminiClient) runChat(
	ctx context.Context,
	history []chatTurn,
	message string,
	deviceID string,
	maxCalls int,
	execute commandExecutor,
) (chatRun, error) {
	run := chatRun{turn: []geminiContent{textContent("user", message)}, model: c.model}
	seenCalls := make(map[string]toolOutcome)
	seenIDs := make(map[string]string)
	contents := flattenTurns(history)
	contents = append(contents, run.turn...)
	toolCallCount := 0
	activeModel := c.model

	for generation := 0; generation < maxFunctionRounds+2; generation++ {
		useTools := generation < maxFunctionRounds && toolCallCount < maxCalls
		providerResponse, usedModel, err := c.generate(ctx, activeModel, contents, useTools)
		run.model = usedModel
		activeModel = usedModel
		if err != nil {
			return run, err
		}
		usage := providerResponse.UsageMetadata
		run.usage.PromptTokens += usage.PromptTokenCount
		run.usage.CandidateTokens += usage.CandidatesTokenCount
		run.usage.TotalTokens += usage.TotalTokenCount
		run.usage.ThoughtsTokens += usage.ThoughtsTokenCount

		modelContent := providerResponse.Candidates[0].Content
		contents = append(contents, modelContent)
		run.turn = append(run.turn, modelContent)
		calls, err := functionCalls(modelContent)
		if err != nil {
			return run, err
		}
		if len(calls) == 0 {
			reply := redactThoughtSignatures(visibleText(modelContent), contents)
			if strings.TrimSpace(reply) == "" {
				return run, errors.New("Gemini response did not contain user-visible text")
			}
			run.reply = reply
			run.finalTextFromModel = true
			run.usage.ToolCallCount = toolCallCount
			return run, nil
		}

		responses := make([]json.RawMessage, 0, len(calls))
		for _, call := range calls {
			toolCallCount++
			run.usage.ToolCallCount = toolCallCount
			callKey := functionCallKey(call)
			idConflict := false
			var outcome toolOutcome
			if call.ID != "" {
				if previousKey, exists := seenIDs[call.ID]; exists && previousKey != callKey {
					outcome = rejectedToolOutcome(call, "function_call_id_conflict", "A function call ID was reused with different arguments.")
					run.actions = append(run.actions, outcome.action)
					idConflict = true
				} else {
					seenIDs[call.ID] = callKey
				}
			}
			if !idConflict {
				if previous, duplicate := seenCalls[callKey]; duplicate {
					outcome = previous
					if sameFunctionCall(outcome.call, call) {
						outcome.call = call
						action := outcome.action
						action.Outcome = "deduplicated"
						run.actions = append(run.actions, action)
					} else {
						outcome = rejectedToolOutcome(call, "function_call_id_conflict", "A function call ID was reused with different arguments.")
						run.actions = append(run.actions, outcome.action)
					}
				} else if toolCallCount > maxCalls || generation >= maxFunctionRounds {
					outcome = rejectedToolOutcome(call, "per_request_tool_limit", "The per-request tool call limit was reached.")
					run.actions = append(run.actions, outcome.action)
					seenCalls[callKey] = outcome
				} else {
					outcome = executeFunctionCall(ctx, deviceID, call, execute)
					run.actions = append(run.actions, outcome.action)
					seenCalls[callKey] = outcome
				}
			}
			responsePart, err := functionResponsePart(outcome)
			if err != nil {
				return run, fmt.Errorf("encode function response: %w", err)
			}
			responses = append(responses, responsePart)
		}
		responseContent := geminiContent{Role: "user", Parts: responses}
		contents = append(contents, responseContent)
		run.turn = append(run.turn, responseContent)
	}

	run.reply = summarizeActions(run.actions)
	if run.reply == "" {
		return run, errors.New("Gemini did not produce a final response")
	}
	run.usage.ToolCallCount = toolCallCount
	return run, nil
}

func flattenTurns(turns []chatTurn) []geminiContent {
	var contents []geminiContent
	for _, turn := range turns {
		contents = append(contents, turn.Contents...)
	}
	return contents
}

func textContent(role, value string) geminiContent {
	part, _ := json.Marshal(map[string]string{"text": value})
	return geminiContent{Role: role, Parts: []json.RawMessage{part}}
}

func functionCalls(content geminiContent) ([]geminiFunctionCall, error) {
	var calls []geminiFunctionCall
	for _, rawPart := range content.Parts {
		var part struct {
			FunctionCall *geminiFunctionCall `json:"functionCall"`
		}
		if err := json.Unmarshal(rawPart, &part); err != nil {
			return nil, fmt.Errorf("parse Gemini content part: %w", err)
		}
		if part.FunctionCall != nil {
			calls = append(calls, *part.FunctionCall)
		}
	}
	return calls, nil
}

func visibleText(content geminiContent) string {
	var chunks []string
	for _, rawPart := range content.Parts {
		var part struct {
			Text    string `json:"text"`
			Thought bool   `json:"thought"`
		}
		if json.Unmarshal(rawPart, &part) == nil && part.Text != "" && !part.Thought {
			chunks = append(chunks, part.Text)
		}
	}
	return truncateUTF8(strings.TrimSpace(strings.Join(chunks, "\n")), maxChatReplyBytes)
}

func redactThoughtSignatures(reply string, contents []geminiContent) string {
	for _, content := range contents {
		for _, rawPart := range content.Parts {
			var part struct {
				ThoughtSignature string `json:"thoughtSignature"`
			}
			if json.Unmarshal(rawPart, &part) == nil && part.ThoughtSignature != "" {
				reply = strings.ReplaceAll(reply, part.ThoughtSignature, "[internal signature]")
			}
		}
	}
	return reply
}

func truncateUTF8(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	value = value[:maxBytes]
	for len(value) > 0 && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}

func functionCallKey(call geminiFunctionCall) string {
	if requested, _, err := commandForFunction(call); err == nil {
		encoded, _ := json.Marshal(requested)
		sum := sha256.Sum256(encoded)
		return hex.EncodeToString(sum[:])
	}
	encoded, err := json.Marshal(struct {
		Name string                     `json:"name"`
		Args map[string]json.RawMessage `json:"args"`
	}{Name: call.Name, Args: call.Args})
	if err == nil {
		sum := sha256.Sum256(encoded)
		return hex.EncodeToString(sum[:])
	}
	sum := sha256.Sum256([]byte(call.Name))
	return hex.EncodeToString(sum[:])
}

func sameFunctionCall(left, right geminiFunctionCall) bool {
	return functionCallKey(left) == functionCallKey(right)
}

func executeFunctionCall(ctx context.Context, deviceID string, call geminiFunctionCall, execute commandExecutor) toolOutcome {
	commandToRun, argsJSON, err := commandForFunction(call)
	if err != nil {
		return rejectedToolOutcome(call, "invalid_tool_call", err.Error())
	}
	outcome := toolOutcome{
		call: call,
		action: chatAction{
			Name:      call.Name,
			Arguments: argsJSON,
		},
	}
	if !validCommand(commandToRun) {
		return rejectedToolOutcome(call, "command_not_allowlisted", "The requested command is not allowlisted.")
	}

	reply, attempted, err := execute(ctx, deviceID, commandToRun)
	if err != nil {
		if !attempted {
			outcome.action.Outcome = "not_executed"
			outcome.action.Result = "The device was unavailable before the command was sent."
			outcome.result = map[string]any{"ok": false, "error": "device_unavailable", "message": outcome.action.Result}
			return outcome
		}
		outcome.action.Outcome = "unknown"
		outcome.action.Result = "The command may have run, but the device did not confirm the result. Do not retry it automatically."
		outcome.result = map[string]any{"ok": false, "error": "execution_unknown", "message": outcome.action.Result}
		return outcome
	}

	ok := reply.OK
	outcome.action.OK = &ok
	outcome.action.Result = truncateUTF8(reply.Message, maxActionResultBytes)
	if reply.OK {
		outcome.action.Outcome = "executed"
	} else {
		outcome.action.Outcome = "failed"
	}
	outcome.result = map[string]any{"ok": reply.OK, "message": outcome.action.Result}
	return outcome
}

func commandForFunction(call geminiFunctionCall) (command, json.RawMessage, error) {
	args, err := json.Marshal(call.Args)
	if err != nil {
		return command{}, nil, errors.New("function arguments are malformed")
	}
	if call.Args == nil {
		args = []byte("{}")
	}
	switch call.Name {
	case "ping", "get_status":
		if len(call.Args) != 0 {
			return command{}, args, errors.New("this function accepts no arguments")
		}
		return command{Command: call.Name}, args, nil
	case "launch_approved_app":
		if len(call.Args) != 1 {
			return command{}, args, errors.New("launch_approved_app requires only the app argument")
		}
		rawApp, exists := call.Args["app"]
		if !exists {
			return command{}, args, errors.New("launch_approved_app requires an app")
		}
		var app string
		if err := json.Unmarshal(rawApp, &app); err != nil || !approvedApps[strings.ToLower(app)] {
			return command{}, args, errors.New("app must be notepad or calculator")
		}
		app = strings.ToLower(app)
		return command{Command: "launch_approved_app", App: app}, args, nil
	default:
		return command{}, args, errors.New("function name is not allowlisted")
	}
}

func rejectedToolOutcome(call geminiFunctionCall, code, message string) toolOutcome {
	return toolOutcome{
		call: call,
		action: chatAction{
			Name:    truncateUTF8(call.Name, 128),
			Outcome: "rejected",
			Result:  message,
		},
		result: map[string]any{"ok": false, "error": code, "message": message},
	}
}

func functionResponsePart(outcome toolOutcome) (json.RawMessage, error) {
	response := struct {
		FunctionResponse struct {
			Name     string         `json:"name"`
			ID       string         `json:"id,omitempty"`
			Response map[string]any `json:"response"`
		} `json:"functionResponse"`
	}{}
	response.FunctionResponse.Name = outcome.call.Name
	response.FunctionResponse.ID = outcome.call.ID
	response.FunctionResponse.Response = outcome.result
	return json.Marshal(response)
}

func summarizeActions(actions []chatAction) string {
	if len(actions) == 0 {
		return ""
	}
	var lines []string
	for _, action := range actions {
		switch action.Outcome {
		case "executed":
			lines = append(lines, fmt.Sprintf("%s confirmed: %s", action.Name, action.Result))
		case "unknown":
			lines = append(lines, fmt.Sprintf("%s may have run, but its result was not confirmed. It was not retried.", action.Name))
		case "not_executed":
			lines = append(lines, fmt.Sprintf("%s was not executed because the device was unavailable.", action.Name))
		case "failed", "rejected":
			lines = append(lines, fmt.Sprintf("%s did not succeed: %s", action.Name, action.Result))
		case "deduplicated":
			lines = append(lines, fmt.Sprintf("%s was not run again; the earlier result was reused.", action.Name))
		}
	}
	return strings.Join(lines, " ")
}

func hasUnconfirmedAction(actions []chatAction) bool {
	for _, action := range actions {
		if action.OK == nil || !*action.OK ||
			(action.Outcome != "executed" && action.Outcome != "deduplicated") {
			return true
		}
	}
	return false
}

func requestsSupportedAction(message string) bool {
	message = strings.ToLower(message)
	return approvedAppIntentPattern.MatchString(message) ||
		deviceProbeIntentPattern.MatchString(message) ||
		directDesktopActionPattern.MatchString(message)
}

func fingerprintChatRequest(message, deviceID, sessionID string) string {
	sum := sha256.Sum256([]byte(deviceID + "\x00" + sessionID + "\x00" + message))
	return hex.EncodeToString(sum[:])
}

func callerFingerprint(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func canonicalActionNames(actions []chatAction) string {
	names := make([]string, 0, len(actions))
	for _, action := range actions {
		name := action.Name
		if name != "ping" && name != "get_status" && name != "launch_approved_app" {
			name = "unallowlisted"
		}
		outcome := action.Outcome
		switch outcome {
		case "executed", "failed", "rejected", "unknown", "not_executed", "deduplicated":
		default:
			outcome = "unknown"
		}
		names = append(names, name+":"+outcome)
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

func isTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
