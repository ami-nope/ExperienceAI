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
	ResponseID   string
	RequestID    string
	Text         string
	Calls        []terraToolCall
	OutputItems  []json.RawMessage
	Usage        terraUsage
	HeaderCost   *float64
	UsedFallback bool
	RetryCount   int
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

type terraResponsesRequest struct {
	Model              string          `json:"model"`
	Instructions       string          `json:"instructions,omitempty"`
	Input              []any           `json:"input"`
	Tools              []any           `json:"tools,omitempty"`
	Reasoning          *terraReasoning `json:"reasoning,omitempty"`
	MaxOutputTokens    int             `json:"max_output_tokens,omitempty"`
	Stream             bool            `json:"stream"`
	Store              bool            `json:"store"`
	PreviousResponseID string          `json:"previous_response_id,omitempty"`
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
) (terraResponseResult, error) {
	if c == nil || (!c.cfg.terraEnabled() && !c.cfg.azureConfigured()) {
		return terraResponseResult{}, errors.New("visual AI provider is not configured")
	}

	useComputer := !c.cfg.azureConfigured() && c.computerToolSupported.Load()
	res, statusCode, err := c.doCreateResponse(
		ctx, instructions, input, previousResponseID, maxOutputTokens, useComputer, displayWidth, displayHeight,
	)
	if !c.cfg.azureConfigured() && err != nil && useComputer && (statusCode == http.StatusBadRequest || statusCode == http.StatusUnprocessableEntity) {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "computer") || strings.Contains(lower, "tool") || strings.Contains(lower, "unsupported") || statusCode == http.StatusBadRequest || statusCode == http.StatusUnprocessableEntity {
			// Gateway rejected computer_use_preview; fall back permanently to bounded typed visual tools.
			c.computerToolSupported.Store(false)
			fallbackRes, _, fallbackErr := c.doCreateResponse(
				ctx, instructions, input, previousResponseID, maxOutputTokens, false, displayWidth, displayHeight,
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
		if c.cfg.azureConfigured() {
			tools = azureStrictFunctionTools(tools)
		}
	}

	store := c.cfg.storeResponses
	reqBody := terraResponsesRequest{
		Model:           c.cfg.model,
		Instructions:    instructions,
		Input:           input,
		Tools:           tools,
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
				ID     string            `json:"id"`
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
		case "response.completed":
			if ev.Response != nil {
				if ev.Response.ID != "" {
					result.ResponseID = ev.Response.ID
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
					} else if textBuf.Len() == 0 {
						textBuf.WriteString(extractTerraMessageText(rawItem))
					}
				}
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return result, err
	}
	result.Text = textBuf.String()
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
		ID     string            `json:"id"`
		Output []json.RawMessage `json:"output"`
		Usage  *terraRawUsage    `json:"usage"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return terraResponseResult{}, fmt.Errorf("malformed terra response: %w", err)
	}
	result := terraResponseResult{ResponseID: parsed.ID}
	if parsed.Usage != nil {
		result.Usage = parsed.Usage.normalize()
	}
	var textBuf strings.Builder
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
		}
	}
	result.Text = textBuf.String()
	return result, nil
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
		"description": "Preferred semantic browser automation (navigate, find_elements, click_element, select_profile, search, wait_transition, read_visible_text) before taking screenshots. Never accesses cookies or passwords.",
		"parameters": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"operation":    map[string]any{"type": "string", "enum": []string{"navigate", "find_elements", "click_element", "select_profile", "search", "wait_transition", "read_visible_text"}},
				"browser":      map[string]any{"type": "string", "enum": []string{"default", "chrome", "brave", "edge", "firefox"}},
				"url":          map[string]any{"type": "string"},
				"target":       map[string]any{"type": "string"},
				"element_name": map[string]any{"type": "string"},
				"query":        map[string]any{"type": "string"},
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
	return out
}

// Azure Responses requires strict function schemas. The generated declarations already
// constrain every value; mark optional fields nullable and require every declared key.
func azureStrictFunctionTools(tools []any) []any {
	out := make([]any, len(tools))
	for i, raw := range tools {
		tool, ok := raw.(map[string]any)
		if !ok {
			out[i] = raw
			continue
		}
		copyTool := make(map[string]any, len(tool)+1)
		for k, v := range tool {
			copyTool[k] = v
		}
		copyTool["strict"] = true
		if schema, ok := copyTool["parameters"].(map[string]any); ok {
			copyTool["parameters"] = strictAzureSchema(schema)
		}
		out[i] = copyTool
	}
	return out
}

func strictAzureSchema(schema map[string]any) map[string]any {
	out := make(map[string]any, len(schema)+2)
	for k, v := range schema {
		out[k] = v
	}
	if props, ok := schema["properties"].(map[string]any); ok {
		required := make([]string, 0, len(props))
		for key, value := range props {
			required = append(required, key)
			if child, ok := value.(map[string]any); ok {
				propsCopy := make(map[string]any, len(child)+1)
				for ck, cv := range child {
					propsCopy[ck] = cv
				}
				if enums, has := propsCopy["enum"].([]string); has {
					values := make([]any, 0, len(enums)+1)
					for _, value := range enums {
						values = append(values, value)
					}
					propsCopy["enum"] = append(values, nil)
				} else if enums, has := propsCopy["enum"].([]any); has {
					propsCopy["enum"] = append(enums, nil)
				} else if typ, ok := propsCopy["type"].(string); ok && typ != "object" && typ != "array" {
					propsCopy["type"] = []any{typ, "null"}
				}
				if nested, ok := propsCopy["properties"].(map[string]any); ok {
					propsCopy = strictAzureSchema(propsCopy)
					_ = nested
				}
				props[key] = propsCopy
			}
		}
		out["properties"] = props
		out["required"] = required
		out["additionalProperties"] = false
	}
	return out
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
