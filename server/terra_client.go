package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	maxTerraResponseBytes = 2 * 1024 * 1024
	terraBalanceCacheTTL  = 60 * time.Second
	terraPricingCacheTTL  = 6 * time.Hour
)

type terraToolCall struct {
	Type   string          `json:"type"` // "function_call" or "computer_call"
	CallID string          `json:"call_id"`
	Name   string          `json:"name,omitempty"`
	Args   json.RawMessage `json:"arguments,omitempty"`
	Action json.RawMessage `json:"action,omitempty"`
}

type terraUsage struct {
	InputTokens       int `json:"input_tokens"`
	CachedInputTokens int `json:"cached_input_tokens"`
	OutputTokens      int `json:"output_tokens"`
	ReasoningTokens   int `json:"reasoning_tokens"`
	TotalTokens       int `json:"total_tokens"`
}

type terraResponseResult struct {
	ResponseID       string
	RequestID        string
	Status           string
	IncompleteReason string
	HTTPStatus       int
	Refusal          string
	ResponseShape    string
	Text             string
	Calls            []terraToolCall
	OutputItems      []json.RawMessage
	Usage            terraUsage
	HeaderCost       *float64
	UsedFallback     bool
	RetryCount       int
}

type terraBalance struct {
	BalanceINR float64
	Exhausted  bool
	FetchedAt  time.Time
}

type terraClient struct {
	cfg                   visualAIConfig
	httpClient            *http.Client
	computerToolSupported atomic.Bool

	mu              sync.Mutex
	cachedBalance   *terraBalance
	pricingLoadedAt time.Time
}

func newTerraClient(cfg visualAIConfig) *terraClient {
	if cfg.azureConfigured() {
		cfg.baseURL = cfg.azureBaseURL
		cfg.model = cfg.azureModel
		cfg.requestTimeout = cfg.azureTimeout
		cfg.storeResponses = false
		cfg.reasoningEffort = ""
		cfg.useComputerTool = false
	}
	client := &terraClient{
		cfg: cfg,
		httpClient: &http.Client{
			Timeout: cfg.requestTimeout,
		},
	}
	client.computerToolSupported.Store(cfg.useComputerTool)
	return client
}

func (c *terraClient) supportsComputerTool() bool {
	return c.computerToolSupported.Load()
}

type terraTextConfig struct {
	Format *terraTextFormat `json:"format,omitempty"`
}

type terraTextFormat struct {
	Type   string         `json:"type"`
	Name   string         `json:"name,omitempty"`
	Strict bool           `json:"strict,omitempty"`
	Schema map[string]any `json:"schema,omitempty"`
}

type terraResponsesRequest struct {
	Model              string           `json:"model"`
	Instructions       string           `json:"instructions,omitempty"`
	Input              []any            `json:"input"`
	Tools              []any            `json:"tools,omitempty"`
	ToolChoice         any              `json:"tool_choice,omitempty"`
	Text               *terraTextConfig `json:"text,omitempty"`
	Reasoning          *terraReasoning  `json:"reasoning,omitempty"`
	MaxOutputTokens    int              `json:"max_output_tokens,omitempty"`
	Stream             bool             `json:"stream"`
	Store              bool             `json:"store"`
	PreviousResponseID string           `json:"previous_response_id,omitempty"`
}

var (
	lunaToolChoiceMu    sync.RWMutex
	lunaToolChoiceCache = make(map[string]string)
)

func getCachedLunaToolChoice(key string) string {
	lunaToolChoiceMu.RLock()
	defer lunaToolChoiceMu.RUnlock()
	if mode, ok := lunaToolChoiceCache[key]; ok {
		return mode
	}
	return "forced_function"
}

func setCachedLunaToolChoice(key, mode string) {
	lunaToolChoiceMu.Lock()
	lunaToolChoiceCache[key] = mode
	lunaToolChoiceMu.Unlock()
}

func buildToolChoiceValue(mode, forcedToolName string) any {
	switch mode {
	case "required":
		return "required"
	case "auto":
		return "auto"
	default:
		if forcedToolName != "" {
			return map[string]any{"type": "function", "name": forcedToolName}
		}
		return "auto"
	}
}

type terraReasoning struct {
	Effort string `json:"effort"`
}

func (c *terraClient) createResponse(
	ctx context.Context,
	instructions string,
	input []any,
	previousResponseID string,
	maxOutputTokens int,
	displayWidth int,
	displayHeight int,
	toolDenylist ...map[string]bool,
) (terraResponseResult, error) {
	if c == nil || (!c.cfg.terraEnabled() && !c.cfg.azureConfigured()) {
		return terraResponseResult{}, errors.New("visual AI provider is not configured")
	}

	useComputer := !c.cfg.azureConfigured() && c.computerToolSupported.Load()
	res, statusCode, err := c.doCreateResponse(
		ctx, instructions, input, previousResponseID, maxOutputTokens, useComputer, displayWidth, displayHeight, toolDenylist...,
	)
	if !c.cfg.azureConfigured() && err != nil && useComputer && (statusCode == http.StatusBadRequest || statusCode == http.StatusUnprocessableEntity) {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "computer") || strings.Contains(lower, "tool") || strings.Contains(lower, "unsupported") || statusCode == http.StatusBadRequest || statusCode == http.StatusUnprocessableEntity {
			// Gateway rejected computer_use_preview; fall back permanently to bounded typed visual tools.
			c.computerToolSupported.Store(false)
			fallbackRes, _, fallbackErr := c.doCreateResponse(
				ctx, instructions, input, previousResponseID, maxOutputTokens, false, displayWidth, displayHeight, toolDenylist...,
			)
			fallbackRes.UsedFallback = true
			fallbackRes.RetryCount = 1
			return fallbackRes, fallbackErr
		}
	}
	return res, err
}

func (c *terraClient) doCreateResponse(
	ctx context.Context,
	instructions string,
	input []any,
	previousResponseID string,
	maxOutputTokens int,
	useComputerTool bool,
	displayWidth int,
	displayHeight int,
	toolDenylist ...map[string]bool,
) (terraResponseResult, int, error) {
	return c.doCreateResponseWithFormat(ctx, instructions, input, previousResponseID, maxOutputTokens, useComputerTool, displayWidth, displayHeight, nil, toolDenylist...)
}

func (c *terraClient) createStructuredResponse(
	ctx context.Context,
	instructions string,
	input []any,
	maxOutputTokens int,
	schemaName string,
	schema map[string]any,
) (terraResponseResult, int, error) {
	deny := map[string]bool{}
	for _, v := range terraVisualFunctionTools() {
		deny[v.(map[string]any)["name"].(string)] = true
	}
	textCfg := &terraTextConfig{
		Format: &terraTextFormat{
			Type:   "json_schema",
			Name:   schemaName,
			Strict: true,
			Schema: schema,
		},
	}
	res, status, err := c.doCreateResponseWithFormat(ctx, instructions, input, "", maxOutputTokens, false, 0, 0, textCfg, deny)
	if err != nil && (status == http.StatusBadRequest || status == http.StatusUnprocessableEntity) {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "schema") || strings.Contains(lower, "format") || strings.Contains(lower, "text") {
			// Fall back once to json_object if strict json_schema is unsupported by the gateway.
			jsonObjCfg := &terraTextConfig{Format: &terraTextFormat{Type: "json_object"}}
			res2, status2, err2 := c.doCreateResponseWithFormat(ctx, instructions, input, "", maxOutputTokens, false, 0, 0, jsonObjCfg, deny)
			res2.UsedFallback = true
			res2.RetryCount = 1
			if err2 != nil && (status2 == http.StatusBadRequest || status2 == http.StatusUnprocessableEntity) {
				res3, status3, err3 := c.doCreateResponseWithFormat(ctx, instructions, input, "", maxOutputTokens, false, 0, 0, nil, deny)
				res3.UsedFallback = true
				res3.RetryCount = 2
				return res3, status3, err3
			}
			return res2, status2, err2
		}
	}
	return res, status, err
}

func (c *terraClient) createCustomToolResponse(
	ctx context.Context,
	instructions string,
	input []any,
	maxOutputTokens int,
	reasoningEffort string,
	rawTools []any,
	forcedToolName string,
) (terraResponseResult, int, error) {
	strictTools, schemaErr := azureStrictFunctionTools(rawTools)
	if schemaErr != nil {
		return terraResponseResult{}, 0, &providerError{
			status: http.StatusBadRequest,
			code:   "invalid_function_parameters",
			stage:  "local_schema_validation",
			cause:  schemaErr,
		}
	}
	cacheKey := c.cfg.baseURL + "|" + c.cfg.model
	modeOrder := []string{"forced_function", "required", "auto"}
	startMode := getCachedLunaToolChoice(cacheKey)
	startIdx := 0
	for i, m := range modeOrder {
		if m == startMode {
			startIdx = i
			break
		}
	}
	var lastRes terraResponseResult
	var lastStatus int
	var lastErr error
	for i := startIdx; i < len(modeOrder); i++ {
		mode := modeOrder[i]
		tc := buildToolChoiceValue(mode, forcedToolName)
		res, status, err := c.doCreateCustomRequest(ctx, instructions, input, maxOutputTokens, reasoningEffort, strictTools, tc)
		lastRes, lastStatus, lastErr = res, status, err
		if i > startIdx {
			res.UsedFallback = true
			res.RetryCount = i - startIdx
			lastRes = res
		}
		if err == nil {
			setCachedLunaToolChoice(cacheKey, mode)
			return lastRes, lastStatus, nil
		}
		if (status == http.StatusBadRequest || status == http.StatusUnprocessableEntity) &&
			strings.Contains(strings.ToLower(err.Error()), "tool_choice") {
			if i+1 < len(modeOrder) {
				setCachedLunaToolChoice(cacheKey, modeOrder[i+1])
				continue
			}
		}
		return lastRes, lastStatus, lastErr
	}
	return lastRes, lastStatus, lastErr
}

func (c *terraClient) doCreateCustomRequest(
	ctx context.Context,
	instructions string,
	input []any,
	maxOutputTokens int,
	reasoningEffort string,
	tools []any,
	toolChoice any,
) (terraResponseResult, int, error) {
	reqBody := terraResponsesRequest{
		Model:           c.cfg.model,
		Instructions:    instructions,
		Input:           input,
		Tools:           tools,
		ToolChoice:      toolChoice,
		MaxOutputTokens: maxOutputTokens,
		Stream:          true,
		Store:           false,
	}
	if !c.cfg.azureConfigured() && reasoningEffort != "" && reasoningEffort != "none" {
		reqBody.Reasoning = &terraReasoning{Effort: reasoningEffort}
	}
	return c.executeResponsesRequest(ctx, reqBody)
}

func (c *terraClient) doCreateResponseWithFormat(
	ctx context.Context,
	instructions string,
	input []any,
	previousResponseID string,
	maxOutputTokens int,
	useComputerTool bool,
	displayWidth int,
	displayHeight int,
	textConfig *terraTextConfig,
	toolDenylist ...map[string]bool,
) (terraResponseResult, int, error) {
	if displayWidth <= 0 {
		displayWidth = 1280
	}
	if displayHeight <= 0 {
		displayHeight = 720
	}

	var tools []any
	if useComputerTool {
		tools = []any{map[string]any{
			"type":           "computer_use_preview",
			"display_width":  displayWidth,
			"display_height": displayHeight,
			"environment":    "windows",
		}}
	} else {
		tools = terraVisualFunctionTools()
		if len(toolDenylist) > 0 && len(toolDenylist[0]) > 0 {
			tools = filterTerraVisualTools(tools, toolDenylist[0])
		}
		if c.cfg.azureConfigured() {
			var schemaErr error
			tools, schemaErr = azureStrictFunctionTools(tools)
			if schemaErr != nil {
				return terraResponseResult{}, 0, &providerError{status: http.StatusBadRequest, code: "invalid_function_parameters", stage: "local_schema_validation", cause: schemaErr}
			}
		}
	}

	store := c.cfg.storeResponses
	reqBody := terraResponsesRequest{
		Model:           c.cfg.model,
		Instructions:    instructions,
		Input:           input,
		Tools:           tools,
		Text:            textConfig,
		MaxOutputTokens: maxOutputTokens,
		Stream:          true,
		Store:           store,
	}
	if !c.cfg.azureConfigured() && c.cfg.reasoningEffort != "" && c.cfg.reasoningEffort != "none" {
		reqBody.Reasoning = &terraReasoning{Effort: c.cfg.reasoningEffort}
	}
	if store && previousResponseID != "" {
		reqBody.PreviousResponseID = previousResponseID
	}
	return c.executeResponsesRequest(ctx, reqBody)
}

func (c *terraClient) executeResponsesRequest(ctx context.Context, reqBody terraResponsesRequest) (terraResponseResult, int, error) {

	encoded, err := json.Marshal(reqBody)
	if err != nil {
		return terraResponseResult{}, 0, fmt.Errorf("marshal terra request: %w", err)
	}

	endpoint := c.cfg.baseURL + "/responses"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return terraResponseResult{}, 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "text/event-stream, application/json")
	if c.cfg.azureConfigured() {
		req.Header.Set("api-key", c.cfg.azureAPIKey)
	} else {
		req.Header.Set("Authorization", "Bearer "+c.cfg.apiKey)
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return terraResponseResult{}, 0, err
	}
	defer resp.Body.Close()

	var headerCost *float64
	if rawCost := strings.TrimSpace(resp.Header.Get("X-AICredits-Cost-INR")); rawCost != "" {
		if parsed, err := strconv.ParseFloat(rawCost, 64); err == nil && parsed >= 0 {
			headerCost = &parsed
		}
	}
	requestID := strings.TrimSpace(resp.Header.Get("X-Request-Id"))

	if resp.StatusCode == http.StatusPaymentRequired {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		code, _ := parseTerraProviderError(body)
		if code == "provider_error" {
			code = "credits_exhausted"
		}
		return terraResponseResult{RequestID: requestID}, resp.StatusCode, &providerError{
			status: resp.StatusCode, code: code, stage: "http_response", cause: errVisualCreditsExhausted,
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		lower := strings.ToLower(string(body))
		if strings.Contains(lower, "insufficient_quota") || strings.Contains(lower, "credits_exhausted") || strings.Contains(lower, "insufficient credits") {
			code, reason := parseTerraProviderError(body)
			if code == "provider_error" {
				code = "credits_exhausted"
			}
			return terraResponseResult{RequestID: requestID}, resp.StatusCode, &providerError{
				status: resp.StatusCode, code: code, stage: "http_response", cause: fmt.Errorf("%w: %s", errVisualCreditsExhausted, reason),
			}
		}
		code, reason := parseTerraProviderError(body)
		return terraResponseResult{RequestID: requestID}, resp.StatusCode, &providerError{
			status: resp.StatusCode,
			code:   code,
			stage:  "http_response",
			cause:  errors.New(reason),
		}
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	var result terraResponseResult
	if strings.Contains(contentType, "text/event-stream") {
		result, err = parseTerraSSE(io.LimitReader(resp.Body, maxTerraResponseBytes))
	} else {
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxTerraResponseBytes))
		if readErr != nil {
			return terraResponseResult{}, resp.StatusCode, readErr
		}
		// Detect SSE body even if Content-Type header was omitted.
		if bytes.HasPrefix(bytes.TrimSpace(body), []byte("event:")) || bytes.HasPrefix(bytes.TrimSpace(body), []byte("data:")) {
			result, err = parseTerraSSE(bytes.NewReader(body))
		} else {
			result, err = parseTerraJSONResponse(body)
		}
	}
	result.RequestID = requestID
	result.HeaderCost = headerCost
	result.HTTPStatus = resp.StatusCode
	if err != nil {
		var providerErr *providerError
		if errors.As(err, &providerErr) && providerErr.status == 0 {
			providerErr.status = resp.StatusCode
		}
	}
	return result, resp.StatusCode, err
}

func parseTerraSSE(reader io.Reader) (terraResponseResult, error) {
	var result terraResponseResult
	var textBuf strings.Builder
	var refusalBuf strings.Builder
	seenCalls := make(map[string]bool)
	scanner := bufio.NewScanner(reader)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var eventType string
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event:") {
			eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			if line == "" {
				eventType = ""
			}
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}

		var ev struct {
			Type     string `json:"type"`
			Delta    string `json:"delta"`
			Response *struct {
				ID                string            `json:"id"`
				Status            string            `json:"status"`
				IncompleteDetails *struct {
					Reason string `json:"reason"`
				} `json:"incomplete_details"`
				Output []json.RawMessage `json:"output"`
				Usage  *terraRawUsage    `json:"usage"`
			} `json:"response"`
			Item json.RawMessage `json:"item"`
			Err  *struct {
				Message string `json:"message"`
				Code    string `json:"code"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(payload), &ev) != nil {
			continue
		}
		kind := ev.Type
		if kind == "" {
			kind = eventType
		}

		switch kind {
		case "error", "response.failed":
			if ev.Err != nil {
				lower := strings.ToLower(ev.Err.Code + " " + ev.Err.Message)
				if strings.Contains(lower, "insufficient") || strings.Contains(lower, "credit") {
					return result, &providerError{code: ev.Err.Code, stage: "stream", cause: fmt.Errorf("%w: %s", errVisualCreditsExhausted, truncateUTF8(redactSensitiveText(ev.Err.Message), 300))}
				}
				return result, &providerError{code: ev.Err.Code, stage: "stream", cause: errors.New("terra stream error: " + truncateUTF8(redactSensitiveText(ev.Err.Message), 200))}
			}
			return result, &providerError{stage: "stream", cause: errors.New("terra stream failed")}
		case "response.created":
			if ev.Response != nil && ev.Response.ID != "" {
				result.ResponseID = ev.Response.ID
			}
		case "response.output_text.delta":
			textBuf.WriteString(ev.Delta)
		case "response.refusal.delta":
			refusalBuf.WriteString(ev.Delta)
		case "response.output_item.done":
			if len(ev.Item) > 0 {
				result.OutputItems = append(result.OutputItems, append(json.RawMessage(nil), ev.Item...))
				if call, ok := parseTerraOutputItem(ev.Item); ok && call.CallID == "" {
					return result, errors.New("malformed Terra function call without call_id")
				} else if ok && !seenCalls[call.CallID] {
					seenCalls[call.CallID] = true
					result.Calls = append(result.Calls, call)
				}
			}
		case "response.completed", "response.incomplete":
			if ev.Response != nil {
				if ev.Response.ID != "" {
					result.ResponseID = ev.Response.ID
				}
				if ev.Response.Status != "" {
					result.Status = ev.Response.Status
				} else if kind == "response.incomplete" {
					result.Status = "incomplete"
				} else if result.Status == "" {
					result.Status = "completed"
				}
				if ev.Response.IncompleteDetails != nil && ev.Response.IncompleteDetails.Reason != "" {
					result.IncompleteReason = ev.Response.IncompleteDetails.Reason
				}
				if ev.Response.Usage != nil {
					result.Usage = ev.Response.Usage.normalize()
				}
				for _, rawItem := range ev.Response.Output {
					if len(result.OutputItems) == 0 || !terraOutputContains(result.OutputItems, rawItem) {
						result.OutputItems = append(result.OutputItems, append(json.RawMessage(nil), rawItem...))
					}
					if call, ok := parseTerraOutputItem(rawItem); ok && call.CallID == "" {
						return result, errors.New("malformed Terra function call without call_id")
					} else if ok && !seenCalls[call.CallID] {
						seenCalls[call.CallID] = true
						result.Calls = append(result.Calls, call)
					} else {
						if textBuf.Len() == 0 {
							textBuf.WriteString(extractTerraMessageText(rawItem))
						}
						if refusalBuf.Len() == 0 {
							refusalBuf.WriteString(extractTerraMessageRefusal(rawItem))
						}
					}
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return result, err
	}
	result.Text = textBuf.String()
	result.Refusal = refusalBuf.String()
	result.ResponseShape = classifyTerraResponseShape(result)
	return result, nil
}

type terraRawUsage struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	TotalTokens        int `json:"total_tokens"`
	InputTokensDetails *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
	OutputTokensDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"output_tokens_details"`
}

func (u *terraRawUsage) normalize() terraUsage {
	out := terraUsage{
		InputTokens:  u.InputTokens,
		OutputTokens: u.OutputTokens,
		TotalTokens:  u.TotalTokens,
	}
	if u.InputTokensDetails != nil {
		out.CachedInputTokens = u.InputTokensDetails.CachedTokens
	}
	if u.OutputTokensDetails != nil {
		out.ReasoningTokens = u.OutputTokensDetails.ReasoningTokens
	}
	if out.TotalTokens <= 0 {
		out.TotalTokens = out.InputTokens + out.OutputTokens
	}
	return out
}

func parseTerraJSONResponse(body []byte) (terraResponseResult, error) {
	var parsed struct {
		ID                string `json:"id"`
		Status            string `json:"status"`
		IncompleteDetails *struct {
			Reason string `json:"reason"`
		} `json:"incomplete_details"`
		Output []json.RawMessage `json:"output"`
		Usage  *terraRawUsage    `json:"usage"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return terraResponseResult{}, fmt.Errorf("malformed terra response: %w", err)
	}
	result := terraResponseResult{ResponseID: parsed.ID, Status: parsed.Status}
	if parsed.IncompleteDetails != nil {
		result.IncompleteReason = parsed.IncompleteDetails.Reason
	}
	if parsed.Usage != nil {
		result.Usage = parsed.Usage.normalize()
	}
	var textBuf strings.Builder
	var refusalBuf strings.Builder
	for _, item := range parsed.Output {
		result.OutputItems = append(result.OutputItems, append(json.RawMessage(nil), item...))
		if call, ok := parseTerraOutputItem(item); ok {
			if call.CallID == "" {
				return terraResponseResult{}, errors.New("malformed Terra function call without call_id")
			}
			result.Calls = append(result.Calls, call)
		} else {
			if txt := extractTerraMessageText(item); txt != "" {
				textBuf.WriteString(txt)
			}
			if ref := extractTerraMessageRefusal(item); ref != "" {
				refusalBuf.WriteString(ref)
			}
		}
	}
	result.Text = textBuf.String()
	result.Refusal = refusalBuf.String()
	result.ResponseShape = classifyTerraResponseShape(result)
	return result, nil
}

func classifyTerraResponseShape(r terraResponseResult) string {
	switch {
	case len(r.Calls) > 0:
		return "function_call"
	case strings.TrimSpace(r.Refusal) != "":
		return "refusal"
	case strings.TrimSpace(r.Text) != "":
		return "text"
	default:
		return "empty"
	}
}

func extractTerraMessageRefusal(raw json.RawMessage) string {
	var msg struct {
		Type    string `json:"type"`
		Content []struct {
			Type    string `json:"type"`
			Refusal string `json:"refusal"`
			Text    string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.Type != "message" {
		return ""
	}
	var out strings.Builder
	for _, part := range msg.Content {
		if part.Type == "refusal" {
			if part.Refusal != "" {
				out.WriteString(part.Refusal)
			} else if part.Text != "" {
				out.WriteString(part.Text)
			}
		}
	}
	return out.String()
}

func parseTerraProviderError(body []byte) (string, string) {
	var payload struct {
		Error struct {
			Code    string `json:"code"`
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
		Message string `json:"message"`
	}
	_ = json.Unmarshal(body, &payload)
	code := strings.TrimSpace(payload.Error.Code)
	if code == "" {
		code = strings.TrimSpace(payload.Error.Type)
	}
	if len(code) > 80 || !regexp.MustCompile(`^[A-Za-z0-9_.-]*$`).MatchString(code) {
		code = "provider_error"
	}
	reason := payload.Error.Message
	if reason == "" {
		reason = payload.Message
	}
	if reason == "" {
		reason = "Provider returned an error without a structured message."
	}
	reason = redactSensitiveText(strings.Join(strings.Fields(reason), " "))
	if reason == "" {
		reason = "Provider returned an error without a message."
	}
	return code, truncateUTF8(reason, 300)
}

func terraOutputContains(items []json.RawMessage, candidate json.RawMessage) bool {
	for _, item := range items {
		if bytes.Equal(item, candidate) {
			return true
		}
	}
	var wanted struct {
		ID     string `json:"id"`
		CallID string `json:"call_id"`
	}
	_ = json.Unmarshal(candidate, &wanted)
	for _, item := range items {
		var existing struct {
			ID     string `json:"id"`
			CallID string `json:"call_id"`
		}
		_ = json.Unmarshal(item, &existing)
		if wanted.ID != "" && wanted.ID == existing.ID {
			return true
		}
		if wanted.CallID != "" && wanted.CallID == existing.CallID {
			return true
		}
	}
	return false
}

func terraResponseHasMatchingCallItems(result terraResponseResult) bool {
	calls := make(map[string]int)
	expected := make(map[string]int)
	for _, item := range result.OutputItems {
		call, ok := parseTerraOutputItem(item)
		if ok {
			calls[call.CallID]++
		}
	}
	for _, call := range result.Calls {
		if call.CallID == "" || calls[call.CallID] != 1 {
			return false
		}
		expected[call.CallID]++
	}
	for _, count := range expected {
		if count != 1 {
			return false
		}
	}
	return true
}

func parseTerraOutputItem(raw json.RawMessage) (terraToolCall, bool) {
	var item struct {
		Type      string          `json:"type"`
		ID        string          `json:"id"`
		CallID    string          `json:"call_id"`
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
		Action    json.RawMessage `json:"action"`
	}
	if json.Unmarshal(raw, &item) != nil {
		return terraToolCall{}, false
	}
	callID := item.CallID
	if callID == "" {
		callID = item.ID
	}
	switch item.Type {
	case "function_call":
		args := item.Arguments
		// OpenAI Responses API may encode function_call.arguments as a JSON string.
		var argsStr string
		if json.Unmarshal(args, &argsStr) == nil {
			args = json.RawMessage(argsStr)
		}
		return terraToolCall{
			Type:   "function_call",
			CallID: callID,
			Name:   item.Name,
			Args:   args,
		}, true
	case "computer_call":
		return terraToolCall{
			Type:   "computer_call",
			CallID: callID,
			Action: item.Action,
		}, true
	default:
		return terraToolCall{}, false
	}
}

func extractTerraMessageText(raw json.RawMessage) string {
	var msg struct {
		Type    string `json:"type"`
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
	}
	if json.Unmarshal(raw, &msg) != nil || msg.Type != "message" {
		return ""
	}
	var out strings.Builder
	for _, part := range msg.Content {
		if part.Type == "output_text" || part.Type == "text" {
			out.WriteString(part.Text)
		}
	}
	return out.String()
}

func translateComputerCall(actionRaw json.RawMessage, taskID string) (command, bool, error) {
	var action struct {
		Type    string   `json:"type"`
		X       int      `json:"x"`
		Y       int      `json:"y"`
		Button  string   `json:"button"`
		ScrollX int      `json:"scroll_x"`
		ScrollY int      `json:"scroll_y"`
		Text    string   `json:"text"`
		Keys    []string `json:"keys"`
		Path    []struct {
			X int `json:"x"`
			Y int `json:"y"`
		} `json:"path"`
	}
	if err := json.Unmarshal(actionRaw, &action); err != nil {
		return command{}, false, fmt.Errorf("malformed computer_call action: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(action.Type)) {
	case "screenshot":
		return command{Command: "capture_screen", TaskID: taskID, Action: "desktop"}, false, nil
	case "wait":
		return command{Command: "ping"}, true, nil
	case "click":
		act := "click"
		if strings.EqualFold(action.Button, "right") {
			act = "right_click"
		}
		cmd := command{Command: "visual_action", TaskID: taskID, Action: act, X: action.X, Y: action.Y}
		return cmd, false, nil
	case "double_click":
		return command{Command: "visual_action", TaskID: taskID, Action: "double_click", X: action.X, Y: action.Y}, false, nil
	case "right_click":
		return command{Command: "visual_action", TaskID: taskID, Action: "right_click", X: action.X, Y: action.Y}, false, nil
	case "scroll":
		return command{
			Command: "visual_action", TaskID: taskID, Action: "scroll",
			X: action.X, Y: action.Y, ScrollX: action.ScrollX, ScrollY: action.ScrollY,
		}, false, nil
	case "type":
		if strings.TrimSpace(action.Text) == "" || len(action.Text) > maxVisualTextBytes {
			return command{}, false, errors.New("computer_call type text is empty or too long")
		}
		return command{Command: "visual_action", TaskID: taskID, Action: "type_text", Text: action.Text}, false, nil
	case "keypress":
		if len(action.Keys) == 0 {
			return command{}, false, errors.New("computer_call keypress has no keys")
		}
		mapped := make([]string, 0, len(action.Keys))
		for _, k := range action.Keys {
			u := strings.ToUpper(strings.TrimSpace(k))
			switch u {
			case "CONTROL":
				u = "CTRL"
			case "RETURN":
				u = "ENTER"
			case "ESCAPE":
				u = "ESC"
			case "UP":
				u = "ARROWUP"
			case "DOWN":
				u = "ARROWDOWN"
			case "LEFT":
				u = "ARROWLEFT"
			case "RIGHT":
				u = "ARROWRIGHT"
			}
			mapped = append(mapped, u)
		}
		combo := strings.Join(mapped, "+")
		if !visualAllowedKeys[combo] {
			return command{}, false, fmt.Errorf("disallowed computer_call key: %s", combo)
		}
		return command{Command: "visual_action", TaskID: taskID, Action: "key_press", Key: combo}, false, nil
	case "drag":
		if len(action.Path) < 2 {
			return command{}, false, errors.New("computer_call drag requires start and end points")
		}
		start := action.Path[0]
		end := action.Path[len(action.Path)-1]
		if isZeroDistanceDrag(start.X, start.Y, end.X, end.Y) {
			return command{}, false, errors.New("zero-distance drag rejected")
		}
		return command{
			Command: "visual_action", TaskID: taskID, Action: "drag",
			X: start.X, Y: start.Y, ToX: end.X, ToY: end.Y,
		}, false, nil
	default:
		return command{}, false, fmt.Errorf("unsupported computer_call action: %s", action.Type)
	}
}

func terraVisualFunctionTools() []any {
	var out []any
	for _, ts := range nativeVisualTools() {
		for _, decl := range ts.FunctionDeclarations {
			out = append(out, map[string]any{
				"type":        "function",
				"name":        decl.Name,
				"description": decl.Description,
				"parameters":  lowerJSONSchemaTypes(decl.Parameters),
			})
		}
	}
	// Expose semantic browser & Calculator tools to Terra BEFORE screenshot fallback.
	out = append(out, map[string]any{
		"type":        "function",
		"name":        "browser_dom_action",
		"description": "Preferred semantic browser automation via EXPaiBr (navigate, open_tab, list_tabs, switch_tab, find_elements, click_element, select_profile, search, insert_text, select_option, scroll, go_back, go_forward, wait_transition, read_visible_text, read_article, read_headings, find_section, read_tables, read_links) before taking screenshots. Never accesses cookies or passwords.",
		"parameters": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"operation":    map[string]any{"type": "string", "enum": []string{"navigate", "find_elements", "click_element", "select_profile", "search", "wait_transition", "read_visible_text", "read_article", "read_headings", "find_section", "list_tabs", "switch_tab", "open_tab", "scroll", "select_option", "insert_text", "go_back", "go_forward", "read_tables", "read_links"}},
				"browser":      map[string]any{"type": "string", "enum": []string{"default", "chrome", "brave", "edge", "firefox"}},
				"url":          map[string]any{"type": "string"},
				"target":       map[string]any{"type": "string"},
				"element_name": map[string]any{"type": "string"},
				"query":        map[string]any{"type": "string"},
				"text":         map[string]any{"type": "string"},
				"direction":    map[string]any{"type": "string", "enum": []string{"up", "down", "top", "bottom"}},
				"value":        map[string]any{"type": "integer"},
			},
			"required": []string{"operation"},
		},
	})
	out = append(out, map[string]any{
		"type":        "function",
		"name":        "calculator_action",
		"description": "Evaluate arithmetic in Windows Calculator, press Equals, and verify the displayed result.",
		"parameters": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"expression": map[string]any{"type": "string"},
			},
			"required": []string{"expression"},
		},
	})
	out = append(out, map[string]any{
		"type":        "function",
		"name":        "activate_accessible_sequence",
		"description": "Execute 1-8 validated UIA element_ids sequentially with local refresh and verification per step.",
		"parameters": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"observation_id": map[string]any{"type": "string"},
				"final":          map[string]any{"type": "boolean", "description": "True only if this completes every requested action and only reading the result remains."},
				"element_ids": map[string]any{
					"type":  "array",
					"items": map[string]any{"type": "string"},
				},
			},
			"required": []string{"observation_id", "element_ids"},
		},
	})
	return out
}

func filterTerraVisualTools(tools []any, denied map[string]bool) []any {
	if len(denied) == 0 {
		return tools
	}
	filtered := make([]any, 0, len(tools))
	for _, tool := range tools {
		entry, ok := tool.(map[string]any)
		if !ok {
			continue
		}
		name, _ := entry["name"].(string)
		if !denied[name] {
			filtered = append(filtered, tool)
		}
	}
	return filtered
}

// Azure Responses accepts a strict JSON Schema subset. Keep runtime validation based on
// the original declarations and normalize only the provider-facing copies.
func azureStrictFunctionTools(tools []any) ([]any, error) {
	out := make([]any, len(tools))
	for i, raw := range tools {
		tool, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("tool %d is not an object", i)
		}
		name, ok := tool["name"].(string)
		if !ok || strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("tool %d has no name", i)
		}
		parameters, ok := tool["parameters"].(map[string]any)
		if !ok {
			return nil, fmt.Errorf("tool %q has no parameter schema", name)
		}
		normalized, err := normalizeAzureSchema(parameters, false)
		if err != nil {
			return nil, fmt.Errorf("tool %q: %w", name, err)
		}
		if err := validateAzureStrictSchema(normalized, "parameters"); err != nil {
			return nil, fmt.Errorf("tool %q: %w", name, err)
		}
		out[i] = map[string]any{
			"type": "function", "name": name,
			"description": tool["description"],
			"parameters":  normalized, "strict": true,
		}
	}
	encoded, err := json.Marshal(out)
	if err != nil {
		return nil, fmt.Errorf("serialize Azure tools: %w", err)
	}
	var serialized []any
	if err := json.Unmarshal(encoded, &serialized); err != nil {
		return nil, fmt.Errorf("inspect serialized Azure tools: %w", err)
	}
	for i, raw := range serialized {
		tool := raw.(map[string]any)
		if tool["strict"] != true {
			return nil, fmt.Errorf("serialized tool %d is not strict", i)
		}
		if err := validateAzureStrictSchema(tool["parameters"].(map[string]any), "parameters"); err != nil {
			return nil, fmt.Errorf("serialized tool %q: %w", tool["name"], err)
		}
	}
	return serialized, nil
}

var azureSchemaKeywords = map[string]bool{
	"type": true, "description": true, "properties": true, "required": true,
	"additionalProperties": true, "items": true, "enum": true, "anyOf": true,
}

func normalizeAzureSchema(schema map[string]any, optional bool) (map[string]any, error) {
	out := make(map[string]any)
	for key, value := range schema {
		if !azureSchemaKeywords[key] {
			continue
		}
		out[key] = value
	}
	if rawProps, exists := schema["properties"]; exists {
		props, ok := rawProps.(map[string]any)
		if !ok {
			return nil, errors.New("properties must be an object")
		}
		originalRequired := make(map[string]bool)
		if rawRequired, exists := schema["required"]; exists {
			required, ok := rawRequired.([]string)
			if !ok {
				if values, ok2 := rawRequired.([]any); ok2 {
					for _, v := range values {
						s, ok := v.(string)
						if !ok {
							return nil, errors.New("required entries must be strings")
						}
						originalRequired[s] = true
					}
				} else {
					return nil, errors.New("required must be an array")
				}
			} else {
				for _, s := range required {
					originalRequired[s] = true
				}
			}
		}
		keys := make([]string, 0, len(props))
		for key := range props {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		normalizedProps := make(map[string]any, len(props))
		for _, key := range keys {
			child, ok := props[key].(map[string]any)
			if !ok {
				return nil, fmt.Errorf("property %q must have an object schema", key)
			}
			normalized, err := normalizeAzureSchema(child, !originalRequired[key])
			if err != nil {
				return nil, fmt.Errorf("property %q: %w", key, err)
			}
			normalizedProps[key] = normalized
		}
		out["properties"] = normalizedProps
		out["required"] = keys
		out["additionalProperties"] = false
	}
	if rawItems, exists := schema["items"]; exists {
		items, ok := rawItems.(map[string]any)
		if !ok {
			return nil, errors.New("items must have an object schema")
		}
		normalized, err := normalizeAzureSchema(items, false)
		if err != nil {
			return nil, fmt.Errorf("items: %w", err)
		}
		out["items"] = normalized
	}
	if rawAnyOf, exists := schema["anyOf"]; exists {
		branches, ok := rawAnyOf.([]any)
		if !ok {
			if typed, typedOK := rawAnyOf.([]map[string]any); typedOK {
				branches = make([]any, len(typed))
				for i := range typed {
					branches[i] = typed[i]
				}
			} else {
				return nil, errors.New("anyOf must be an array")
			}
		}
		normalizedBranches := make([]any, 0, len(branches)+1)
		for i, raw := range branches {
			branch, ok := raw.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("anyOf branch %d must be an object", i)
			}
			normalized, err := normalizeAzureSchema(branch, false)
			if err != nil {
				return nil, fmt.Errorf("anyOf branch %d: %w", i, err)
			}
			normalizedBranches = append(normalizedBranches, normalized)
		}
		out["anyOf"] = normalizedBranches
	}
	if optional {
		if _, hasAnyOf := out["anyOf"]; hasAnyOf {
			branches := out["anyOf"].([]any)
			branches = append(branches, map[string]any{"type": "null"})
			out["anyOf"] = branches
		} else if enum, exists := out["enum"]; exists {
			values, ok := enumValues(enum)
			if !ok {
				return nil, errors.New("enum must be an array")
			}
			typ, ok := schemaType(out["type"])
			if !ok {
				typ = inferEnumType(values)
				out["type"] = typ
			}
			if !enumValuesMatchType(values, typ) {
				return nil, errors.New("enum values do not match the declared type")
			}
			out["enum"] = append(values, nil)
			out["type"] = nullableType(typ)
		} else if typ, ok := schemaType(out["type"]); ok {
			out["type"] = nullableType(typ)
		} else {
			return nil, errors.New("optional schema has no type, enum, or anyOf")
		}
	}
	if values, exists := out["enum"]; exists {
		enums, ok := enumValues(values)
		if !ok {
			return nil, errors.New("enum must be an array")
		}
		typ, hasType := schemaType(out["type"])
		if !hasType {
			typ = inferEnumType(enums)
			out["type"] = typ
		}
		if !enumValuesMatchType(enums, typ) {
			return nil, errors.New("enum values do not match the declared type")
		}
	}
	if schemaTypeContains(out["type"], "object") {
		if _, exists := out["properties"]; !exists {
			out["properties"] = map[string]any{}
		}
		if _, exists := out["required"]; !exists {
			out["required"] = []string{}
		}
		out["additionalProperties"] = false
	}
	return out, nil
}

func schemaTypeContains(raw any, wanted string) bool {
	if typ, ok := raw.(string); ok {
		return typ == wanted
	}
	if types, ok := raw.([]any); ok {
		for _, rawType := range types {
			if typ, ok := rawType.(string); ok && typ == wanted {
				return true
			}
		}
	}
	return false
}

func schemaType(raw any) (any, bool) {
	switch value := raw.(type) {
	case string:
		return value, true
	case []any:
		return value, true
	default:
		return nil, false
	}
}
func nullableType(raw any) any {
	if typ, ok := raw.(string); ok {
		return []any{typ, "null"}
	}
	if types, ok := raw.([]any); ok {
		for _, typ := range types {
			if typ == "null" {
				return types
			}
		}
		return append(types, "null")
	}
	return raw
}
func enumValues(raw any) ([]any, bool) {
	switch values := raw.(type) {
	case []any:
		return append([]any(nil), values...), true
	case []string:
		out := make([]any, len(values))
		for i, v := range values {
			out[i] = v
		}
		return out, true
	case []int:
		out := make([]any, len(values))
		for i, v := range values {
			out[i] = v
		}
		return out, true
	case []bool:
		out := make([]any, len(values))
		for i, v := range values {
			out[i] = v
		}
		return out, true
	default:
		return nil, false
	}
}
func inferEnumType(values []any) string {
	for _, value := range values {
		switch value.(type) {
		case string:
			return "string"
		case bool:
			return "boolean"
		case float64, int, int64:
			return "integer"
		}
	}
	return "null"
}
func enumValuesMatchType(values []any, rawType any) bool {
	types := []string{}
	switch value := rawType.(type) {
	case string:
		types = append(types, value)
	case []any:
		for _, item := range value {
			if typ, ok := item.(string); ok {
				types = append(types, typ)
			}
		}
	}
	for _, value := range values {
		matches := false
		for _, typ := range types {
			switch typ {
			case "null":
				matches = value == nil
			case "string":
				_, matches = value.(string)
			case "boolean":
				_, matches = value.(bool)
			case "integer":
				switch number := value.(type) {
				case int, int64:
					matches = true
				case float64:
					matches = number == float64(int64(number))
				}
			case "number":
				switch value.(type) {
				case int, int64, float64:
					matches = true
				}
			case "object":
				_, matches = value.(map[string]any)
			case "array":
				_, matches = value.([]any)
			}
			if matches {
				break
			}
		}
		if !matches {
			return false
		}
	}
	return true
}

func validateAzureStrictSchema(schema map[string]any, path string) error {
	if props, exists := schema["properties"]; exists {
		properties, ok := props.(map[string]any)
		if !ok {
			return fmt.Errorf("%s.properties must be an object", path)
		}
		if schema["additionalProperties"] != false {
			return fmt.Errorf("%s.additionalProperties must be false", path)
		}
		requiredRaw, ok := schema["required"].([]string)
		if !ok {
			if values, ok2 := schema["required"].([]any); ok2 {
				requiredRaw = make([]string, 0, len(values))
				for _, v := range values {
					name, ok := v.(string)
					if !ok {
						return fmt.Errorf("%s.required contains a non-string", path)
					}
					requiredRaw = append(requiredRaw, name)
				}
			} else {
				return fmt.Errorf("%s.required is missing", path)
			}
		}
		if len(requiredRaw) != len(properties) {
			return fmt.Errorf("%s.required must include every property", path)
		}
		required := map[string]bool{}
		for _, key := range requiredRaw {
			required[key] = true
		}
		for key, raw := range properties {
			if !required[key] {
				return fmt.Errorf("%s.required omits %q", path, key)
			}
			child, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("%s.%s is not a schema", path, key)
			}
			if err := validateAzureStrictSchema(child, path+".properties."+key); err != nil {
				return err
			}
		}
	}
	if items, exists := schema["items"]; exists {
		child, ok := items.(map[string]any)
		if !ok {
			return fmt.Errorf("%s.items is not a schema", path)
		}
		if err := validateAzureStrictSchema(child, path+".items"); err != nil {
			return err
		}
	}
	if branches, exists := schema["anyOf"]; exists {
		list, ok := branches.([]any)
		if !ok {
			return fmt.Errorf("%s.anyOf is not an array", path)
		}
		for i, raw := range list {
			child, ok := raw.(map[string]any)
			if !ok {
				return fmt.Errorf("%s.anyOf[%d] is not a schema", path, i)
			}
			if err := validateAzureStrictSchema(child, fmt.Sprintf("%s.anyOf[%d]", path, i)); err != nil {
				return err
			}
		}
	}
	if enum, exists := schema["enum"]; exists {
		values, ok := enumValues(enum)
		if !ok {
			return fmt.Errorf("%s.enum is not an array", path)
		}
		typ, ok := schemaType(schema["type"])
		if !ok || !enumValuesMatchType(values, typ) {
			return fmt.Errorf("%s.enum values do not conform to type", path)
		}
	}
	return nil
}

func normalizeAzureFunctionArguments(name string, arguments map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	var original map[string]any
	for _, rawTool := range terraVisualFunctionTools() {
		tool, ok := rawTool.(map[string]any)
		if !ok || tool["name"] != name {
			continue
		}
		original, _ = tool["parameters"].(map[string]any)
		break
	}
	if original == nil {
		return arguments, nil
	}
	props, _ := original["properties"].(map[string]any)
	required := map[string]bool{}
	if values, ok := original["required"].([]string); ok {
		for _, key := range values {
			required[key] = true
		}
	} else if values, ok := original["required"].([]any); ok {
		for _, raw := range values {
			if key, ok := raw.(string); ok {
				required[key] = true
			}
		}
	}
	out := make(map[string]json.RawMessage, len(arguments))
	for key, raw := range arguments {
		schema, known := props[key]
		if !known {
			out[key] = raw
			continue
		}
		if strings.TrimSpace(string(raw)) == "null" {
			if required[key] {
				return nil, fmt.Errorf("required parameter %q cannot be null", key)
			}
			continue
		}
		if child, ok := schema.(map[string]any); ok {
			var nested map[string]json.RawMessage
			if json.Unmarshal(raw, &nested) == nil && nested != nil {
				normalized, err := normalizeAzureNestedArguments(child, nested)
				if err != nil {
					return nil, fmt.Errorf("parameter %q: %w", key, err)
				}
				encoded, err := json.Marshal(normalized)
				if err != nil {
					return nil, err
				}
				raw = encoded
			}
		}
		out[key] = raw
	}
	return out, nil
}
func normalizeAzureNestedArguments(schema map[string]any, arguments map[string]json.RawMessage) (map[string]json.RawMessage, error) {
	props, _ := schema["properties"].(map[string]any)
	required := map[string]bool{}
	if values, ok := schema["required"].([]string); ok {
		for _, key := range values {
			required[key] = true
		}
	} else if values, ok := schema["required"].([]any); ok {
		for _, raw := range values {
			if key, ok := raw.(string); ok {
				required[key] = true
			}
		}
	}
	out := make(map[string]json.RawMessage, len(arguments))
	for key, raw := range arguments {
		if _, known := props[key]; !known {
			out[key] = raw
			continue
		}
		if strings.TrimSpace(string(raw)) == "null" {
			if required[key] {
				return nil, fmt.Errorf("required parameter %q cannot be null", key)
			}
			continue
		}
		out[key] = raw
	}
	return out, nil
}

func isDeterministicProviderConfigurationError(err error) bool {
	var providerErr *providerError
	if !errors.As(err, &providerErr) {
		return false
	}
	if providerErr.code == "invalid_function_parameters" || providerErr.code == "invalid_request_error" || providerErr.stage == "local_schema_validation" {
		return true
	}
	return providerErr.status == http.StatusBadRequest || providerErr.status == http.StatusUnauthorized || providerErr.status == http.StatusForbidden
}

func lowerJSONSchemaTypes(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		res := make(map[string]any, len(typed))
		for k, v := range typed {
			if k == "type" {
				if s, ok := v.(string); ok {
					res[k] = strings.ToLower(s)
					continue
				}
			}
			res[k] = lowerJSONSchemaTypes(v)
		}
		return res
	case []any:
		res := make([]any, len(typed))
		for i, v := range typed {
			res[i] = lowerJSONSchemaTypes(v)
		}
		return res
	default:
		return value
	}
}

func (c *terraClient) FetchBalance(ctx context.Context, ledger *costLedger) (terraBalance, error) {
	c.mu.Lock()
	if c.cachedBalance != nil && time.Since(c.cachedBalance.FetchedAt) < terraBalanceCacheTTL {
		bal := *c.cachedBalance
		c.mu.Unlock()
		return bal, nil
	}
	c.mu.Unlock()

	if c == nil || !c.cfg.terraEnabled() {
		return terraBalance{}, errors.New("visual AI provider not configured")
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.cfg.baseURL+"/credits", nil)
	if err != nil {
		return terraBalance{}, err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.apiKey)
	resp, err := c.httpClient.Do(req)
	if err != nil {
		return terraBalance{}, err
	}
	defer resp.Body.Close()

	now := time.Now().UTC()
	if resp.StatusCode == http.StatusPaymentRequired {
		bal := terraBalance{BalanceINR: 0, Exhausted: true, FetchedAt: now}
		c.mu.Lock()
		c.cachedBalance = &bal
		c.mu.Unlock()
		if ledger != nil {
			ledger.SetBalance(0, true, now)
		}
		return bal, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return terraBalance{}, fmt.Errorf("credits endpoint returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	if err != nil {
		return terraBalance{}, err
	}
	balance := parseAICreditsBalance(body)
	bal := terraBalance{BalanceINR: balance, Exhausted: balance <= 0, FetchedAt: now}
	c.mu.Lock()
	c.cachedBalance = &bal
	c.mu.Unlock()
	if ledger != nil {
		ledger.SetBalance(balance, balance <= 0, now)
	}
	return bal, nil
}

func parseAICreditsBalance(body []byte) float64 {
	var parsed map[string]any
	if json.Unmarshal(body, &parsed) != nil {
		return 0
	}
	check := func(m map[string]any) (float64, bool) {
		for _, key := range []string{"balance_inr", "remaining_credits_inr", "remaining_inr", "credits_inr", "balance", "remaining"} {
			if val, ok := m[key].(float64); ok {
				return val, true
			}
		}
		if total, okT := m["total_credits"].(float64); okT {
			used, _ := m["total_usage"].(float64)
			return total - used, true
		}
		return 0, false
	}
	if v, ok := check(parsed); ok {
		return v
	}
	if data, ok := parsed["data"].(map[string]any); ok {
		if v, ok := check(data); ok {
			return v
		}
	}
	return 0
}

func (c *terraClient) RefreshPricing(ctx context.Context, ledger *costLedger) {
	c.mu.Lock()
	if !c.pricingLoadedAt.IsZero() && time.Since(c.pricingLoadedAt) < terraPricingCacheTTL {
		c.mu.Unlock()
		return
	}
	c.pricingLoadedAt = time.Now()
	c.mu.Unlock()

	if c == nil || ledger == nil || !c.cfg.terraEnabled() {
		return
	}
	reqCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, c.cfg.baseURL+"/models", nil)
	if err != nil {
		return
	}
	resp, err := c.httpClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		if resp != nil {
			_ = resp.Body.Close()
		}
		return
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return
	}
	var catalog struct {
		Data []struct {
			ID                    string  `json:"id"`
			InputCostPerTokenINR  float64 `json:"input_cost_per_token_inr"`
			OutputCostPerTokenINR float64 `json:"output_cost_per_token_inr"`
			CachedCostPerTokenINR float64 `json:"cached_input_cost_per_token_inr"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &catalog) != nil {
		return
	}
	for _, m := range catalog.Data {
		if strings.EqualFold(m.ID, c.cfg.model) && (m.InputCostPerTokenINR > 0 || m.OutputCostPerTokenINR > 0) {
			ledger.UpdatePricing(
				m.InputCostPerTokenINR*1_000_000,
				m.OutputCostPerTokenINR*1_000_000,
				m.CachedCostPerTokenINR*1_000_000,
			)
			return
		}
	}
}
