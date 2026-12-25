package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"
)

func (b *bridge) chat(response http.ResponseWriter, request *http.Request) {
	if !b.authorized(response, request, b.apiToken) {
		return
	}
	response.Header().Set("Cache-Control", "no-store")
	response.Header().Set("X-Content-Type-Options", "nosniff")
	if b.ai == nil || b.ai.apiKey == "" {
		writeAPIError(response, http.StatusServiceUnavailable, "AI chat is not configured")
		return
	}
	callerID := callerFingerprint(b.apiToken)
	if !b.aiLimiter.allow(callerID, time.Now()) {
		response.Header().Set("Retry-After", "60")
		writeAPIError(response, http.StatusTooManyRequests, "AI request rate limit reached")
		return
	}

	var body chatRequest
	if !decodeJSONRequestLimit(response, request, &body, maxAIRequestBytes) {
		return
	}
	if strings.TrimSpace(body.Message) == "" || len(body.Message) > 8*1024 {
		writeAPIError(response, http.StatusBadRequest, "message must contain 1-8192 bytes")
		return
	}
	if !deviceIDPattern.MatchString(body.DeviceID) {
		writeAPIError(response, http.StatusBadRequest, "a UUID device_id is required")
		return
	}

	if !sessionIDPattern.MatchString(body.SessionID) {
		writeAPIError(response, http.StatusBadRequest, "session_id must contain 1-128 letters, digits, dots, underscores, colons, or hyphens")
		return
	}

	requestID := strings.TrimSpace(body.RequestID)
	if requestID == "" {
		requestID = strings.TrimSpace(request.Header.Get("Idempotency-Key"))
	}
	if requestID == "" {
		writeAPIError(response, http.StatusBadRequest, "request_id or Idempotency-Key is required for retry-safe chat requests")
		return
	}
	if !sessionIDPattern.MatchString(requestID) {
		writeAPIError(response, http.StatusBadRequest, "request_id must contain 1-128 letters, digits, dots, underscores, colons, or hyphens")
		return
	}

	fingerprint := fingerprintChatRequest(body.Message, body.DeviceID, body.SessionID)
	idempotencyKey := requestID
	storeKey := callerID + ":" + body.DeviceID + ":" + body.SessionID
	entry, release, err := b.aiSessions.acquire(storeKey, time.Now())
	if err != nil {
		if errors.Is(err, errSessionStoreBusy) {
			response.Header().Set("Retry-After", "1")
			writeAPIError(response, http.StatusTooManyRequests, "another request is already using this chat session")
		} else {
			response.Header().Set("Retry-After", "1")
			writeAPIError(response, http.StatusServiceUnavailable, "conversation session capacity is temporarily full")
		}
		return
	}
	defer release()

	b.aiSessions.pruneReplies(entry, time.Now())
	if cached, exists := entry.replies[idempotencyKey]; exists {
		if cached.fingerprint != fingerprint {
			writeAPIError(response, http.StatusConflict, "request_id was already used for a different chat message")
			return
		}
		response.Header().Set("X-Idempotent-Replay", "true")
		writeChatResponse(response, cached.response)
		return
	}
	if !b.aiSessions.canCacheReply(entry, time.Now()) {
		retryAfter := int(b.aiSessions.replyCacheRetryAfter(entry, time.Now()).Seconds())
		if retryAfter < 1 {
			retryAfter = 1
		}
		response.Header().Set("Retry-After", fmt.Sprintf("%d", retryAfter))
		writeAPIError(response, http.StatusTooManyRequests, "chat session reached its bounded retry-safety capacity; wait or start a new session")
		return
	}

	intentStarted := time.Now()
	classified := classifyTaskWithContext(body.Message, b.visualAICfg, b.getBrowserServiceContext(body.DeviceID))
	if classified.Kind == taskKindVisualAutopilot || classified.Kind == taskKindComplexBrowser {
		if len(body.Message) > maxVisualObjectiveBytes {
			writeAPIError(response, http.StatusBadRequest, "visual objective exceeds 4096 bytes")
			return
		}
		task, created, e := b.visualTasks.create(callerID, body.DeviceID, "chat-"+fingerprintChatRequest(requestID, body.DeviceID, body.SessionID), body.Message, time.Now())
		if e != nil {
			writeAPIError(response, http.StatusConflict, "unable to reserve visual task")
			return
		}
		if created {
			if e = b.visualTasks.enqueue(task, b.runVisualTask); e != nil {
				b.visualTasks.discard(task)
				writeAPIError(response, http.StatusTooManyRequests, "visual task queue is full")
				return
			}
		}
		ack := "Queued a visual task for local authorization."
		if classified.Kind == taskKindComplexBrowser {
			ack = "Queued browser task via EXPaiBr."
		}
		result := chatResponse{TaskID: task.snapshot().TaskID, Reply: ack, SessionID: body.SessionID, RequestID: requestID, Model: "hybrid-router", Actions: []chatAction{}}
		b.aiSessions.cacheReply(entry, idempotencyKey, fingerprint, result, time.Now())
		writeChatResponse(response, result)
		return
	}
	call, matched := classified.NativeCall, classified.HasNativeCall
	intentParseMS := time.Since(intentStarted).Milliseconds()
	if matched {
		started := time.Now()
		var execLat latencyBreakdown
		execLat.IntentParseMS = intentParseMS
		measuredExecute := func(execCtx context.Context, devID string, cmd command) (commandReply, bool, error) {
			cmdStart := time.Now()
			reply, attempted, err := b.aiExecutor(execCtx, devID, cmd)
			roundTripMS := time.Since(cmdStart).Milliseconds()
			execLat.WindowsExecutionMS += reply.ExecutionMS
			execLat.WindowActivationMS += reply.WindowActivationMS
			wsMS := roundTripMS - reply.ExecutionMS
			if wsMS < 0 {
				wsMS = 0
			}
			execLat.WebSocketMS += wsMS
			return reply, attempted, err
		}
		outcome := executeFunctionCall(request.Context(), body.DeviceID, call, measuredExecute)
		if call.Name == "browser_dom_action" && outcome.action.OK != nil && *outcome.action.OK {
			var op string
			if rawOp, exists := call.Args["operation"]; exists {
				_ = json.Unmarshal(rawOp, &op)
			}
			if op == "navigate" || op == "switch_tab" {
				if pageURL, ok := outcome.result["page_url"].(string); ok && pageURL != "" {
					b.setBrowserServiceContext(body.DeviceID, pageURL, "")
				} else if rawURL, exists := call.Args["url"]; exists {
					var targetURL string
					if json.Unmarshal(rawURL, &targetURL) == nil && targetURL != "" {
						b.setBrowserServiceContext(body.DeviceID, targetURL, "")
					}
				}
			}
		}
		replyText := summarizeActions([]chatAction{outcome.action})
		if replyText == "" {
			replyText = "The native action returned no confirmed result."
		}
		result := chatResponse{
			Reply:            replyText,
			Actions:          []chatAction{outcome.action},
			SessionID:        body.SessionID,
			RequestID:        requestID,
			Model:            "native-router",
			LatencyMS:        time.Since(started).Milliseconds(),
			LatencyBreakdown: &execLat,
			Usage:            tokenUsage{ToolCallCount: 1},
		}
		b.aiSessions.appendTurn(entry, chatTurn{Contents: []geminiContent{
			textContent("user", body.Message), textContent("model", replyText),
		}})
		b.aiSessions.cacheReply(entry, idempotencyKey, fingerprint, result, time.Now())
		if b.costLedger != nil {
			b.costLedger.RecordUsage(usageRecord{
				Provider:  "native",
				Model:     "native-router",
				Event:     "chat_native",
				RequestID: requestID,
				LatencyMS: result.LatencyMS,
				Outcome:   "ok",
			})
		}
		b.logAIRequest(body.DeviceID, result, "native")
		writeChatResponse(response, result)
		return
	}

	if genPrompt, genApp, ok := parseGenerateAndTypeIntent(body.Message); ok {
		select {
		case b.aiSemaphore <- struct{}{}:
			defer func() { <-b.aiSemaphore }()
		case <-request.Context().Done():
			writeAPIError(response, http.StatusRequestTimeout, "request was cancelled")
			return
		default:
			response.Header().Set("Retry-After", "1")
			writeAPIError(response, http.StatusServiceUnavailable, "AI request capacity is temporarily full")
			return
		}
		started := time.Now()
		ctx, cancel := context.WithTimeout(request.Context(), b.aiConfig.requestTimeout)
		defer cancel()
		var lat latencyBreakdown
		lat.IntentParseMS = intentParseMS
		detailed := siriDetailedRequestPattern.MatchString(body.Message)
		generated, usedModel, aiMS, genErr := b.ai.generateTextForTyping(ctx, genPrompt, detailed)
		lat.AIInferenceMS += aiMS
		if genErr != nil {
			failedResp := chatResponse{
				Actions:          []chatAction{},
				SessionID:        body.SessionID,
				RequestID:        requestID,
				Model:            usedModel,
				LatencyMS:        time.Since(started).Milliseconds(),
				LatencyBreakdown: &lat,
			}
			b.logAIRequest(body.DeviceID, failedResp, "failed")
			writeChatFailure(response, genErr)
			return
		}
		typeArgs := map[string]any{"text": generated}
		if genApp != "" {
			typeArgs["app"] = genApp
		}
		measuredExecute := func(execCtx context.Context, devID string, cmd command) (commandReply, bool, error) {
			cmdStart := time.Now()
			reply, attempted, execErr := b.aiExecutor(execCtx, devID, cmd)
			roundTripMS := time.Since(cmdStart).Milliseconds()
			lat.WindowsExecutionMS += reply.ExecutionMS
			lat.WindowActivationMS += reply.WindowActivationMS
			wsMS := roundTripMS - reply.ExecutionMS
			if wsMS < 0 {
				wsMS = 0
			}
			lat.WebSocketMS += wsMS
			return reply, attempted, execErr
		}
		outcome := executeFunctionCall(ctx, body.DeviceID, nativeCall("type_text", typeArgs), measuredExecute)
		replyText := summarizeActions([]chatAction{outcome.action})
		if replyText == "" {
			replyText = "Generated text typing returned no confirmed result."
		}
		result := chatResponse{
			Reply:            replyText,
			Actions:          []chatAction{outcome.action},
			SessionID:        body.SessionID,
			RequestID:        requestID,
			Model:            usedModel,
			LatencyMS:        time.Since(started).Milliseconds(),
			LatencyBreakdown: &lat,
			Usage:            tokenUsage{ToolCallCount: 1},
		}
		b.aiSessions.appendTurn(entry, chatTurn{Contents: []geminiContent{
			textContent("user", body.Message), textContent("model", replyText),
		}})
		b.aiSessions.cacheReply(entry, idempotencyKey, fingerprint, result, time.Now())
		status := "success"
		if outcome.action.OK == nil || !*outcome.action.OK {
			status = "partial"
		}
		b.logAIRequest(body.DeviceID, result, status)
		writeChatResponse(response, result)
		return
	}

	select {
	case b.aiSemaphore <- struct{}{}:
		defer func() { <-b.aiSemaphore }()
	case <-request.Context().Done():
		writeAPIError(response, http.StatusRequestTimeout, "request was cancelled")
		return
	default:
		response.Header().Set("Retry-After", "1")
		writeAPIError(response, http.StatusServiceUnavailable, "AI request capacity is temporarily full")
		return
	}

	started := time.Now()
	ctx, cancel := context.WithTimeout(request.Context(), b.aiConfig.requestTimeout)
	defer cancel()
	run, runErr := b.ai.runChat(ctx, entry.turns, body.Message, body.DeviceID, b.aiConfig.maxToolCalls, b.aiExecutor)
	run.latency.IntentParseMS = intentParseMS
	lat := run.latency
	responseBody := chatResponse{
		Reply:            run.reply,
		Actions:          run.actions,
		SessionID:        body.SessionID,
		RequestID:        requestID,
		Model:            run.model,
		LatencyBreakdown: &lat,
		Usage:            run.usage,
	}
	if responseBody.Actions == nil {
		responseBody.Actions = []chatAction{}
	}

	outcome := "success"
	if runErr == nil {
		mustAvoidUnconfirmedClaim := hasUnconfirmedAction(run.actions) ||
			(len(run.actions) == 0 && run.usage.ToolCallCount == 0 && requestsSupportedAction(body.Message)) ||
			(requestsMutatingAction(body.Message) && !hasExecutedMutatingAction(run.actions))
		if mustAvoidUnconfirmedClaim {
			outcome = "partial"
			responseBody.Reply = summarizeActions(run.actions)
			if responseBody.Reply == "" {
				responseBody.Reply = "I did not receive confirmation from the Windows agent, so I cannot say that action succeeded."
			}
			if run.finalTextFromModel && len(run.turn) > 0 && run.turn[len(run.turn)-1].Role == "model" {
				run.turn[len(run.turn)-1] = textContent("model", responseBody.Reply)
			} else {
				run.turn = append(run.turn, textContent("model", responseBody.Reply))
			}
		} else if !run.finalTextFromModel && run.reply != "" {
			run.turn = append(run.turn, textContent("model", run.reply))
		}
	}
	if runErr != nil {
		if len(run.actions) == 0 {
			responseBody.LatencyMS = time.Since(started).Milliseconds()
			b.logAIRequest(body.DeviceID, responseBody, "failed")
			writeChatFailure(response, runErr)
			return
		}
		outcome = "partial"
		responseBody.Reply = summarizeActions(run.actions)
		if responseBody.Reply == "" {
			responseBody.Reply = "A device action was attempted, but I could not get a final AI response. Check the action result before trying again."
		}
		run.turn = append(run.turn, textContent("model", responseBody.Reply))
	}

	responseBody.LatencyMS = time.Since(started).Milliseconds()
	b.aiSessions.appendTurn(entry, chatTurn{Contents: run.turn})
	b.aiSessions.cacheReply(entry, idempotencyKey, fingerprint, responseBody, time.Now())
	b.logAIRequest(body.DeviceID, responseBody, outcome)
	writeChatResponse(response, responseBody)
}

func (b *bridge) logAIRequest(deviceID string, result chatResponse, outcome string) {
	if b.logger == nil {
		return
	}
	var lat latencyBreakdown
	if result.LatencyBreakdown != nil {
		lat = *result.LatencyBreakdown
	}
	if err := b.logger.write(logRecord{
		Level:              "info",
		Event:              "ai_chat",
		DeviceID:           deviceID,
		RequestID:          result.RequestID,
		Model:              result.Model,
		LatencyMS:          result.LatencyMS,
		IntentParseMS:      lat.IntentParseMS,
		WebSocketMS:        lat.WebSocketMS,
		WindowsExecutionMS: lat.WindowsExecutionMS,
		WindowActivationMS: lat.WindowActivationMS,
		AIInferenceMS:      lat.AIInferenceMS,
		PersonalityMS:      lat.PersonalityMS,
		PromptTokens:       result.Usage.PromptTokens,
		CandidateTokens:    result.Usage.CandidateTokens,
		TotalTokens:        result.Usage.TotalTokens,
		ToolCalls:          result.Usage.ToolCallCount,
		ToolOutcomes:       canonicalActionNames(result.Actions),
		Outcome:            outcome,
	}); err != nil {
		log.Printf("write AI request log: %v", err)
	}
}

func writeChatResponse(response http.ResponseWriter, result chatResponse) {
	response.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(response).Encode(result); err != nil {
		log.Printf("write chat response: %v", err)
	}
}

func writeChatFailure(response http.ResponseWriter, err error) {
	if isTimeoutError(err) || errors.Is(err, context.DeadlineExceeded) {
		writeAPIError(response, http.StatusGatewayTimeout, "AI request timed out")
		return
	}
	var upstream *providerError
	if errors.As(err, &upstream) {
		switch upstream.status {
		case http.StatusTooManyRequests:
			retrySeconds := int(upstream.retryAfter.Seconds())
			if retrySeconds < 1 {
				retrySeconds = 1
			}
			response.Header().Set("Retry-After", fmt.Sprintf("%d", retrySeconds))
			writeAPIError(response, http.StatusTooManyRequests, "AI provider is rate limiting requests")
		case http.StatusServiceUnavailable:
			writeAPIError(response, http.StatusServiceUnavailable, "AI provider is temporarily unavailable")
		default:
			writeAPIError(response, http.StatusBadGateway, "AI provider request failed")
		}
		return
	}
	writeAPIError(response, http.StatusBadGateway, "AI provider returned an invalid response")
}
