package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestChatConversationRetainsSessionHistory(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if request.Header.Get("x-goog-api-key") != "mock-google-key" {
			t.Errorf("missing Google API key header")
		}
		var payload geminiRequest
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Errorf("decode provider request: %v", err)
			http.Error(response, "bad request", http.StatusBadRequest)
			return
		}
		if payload.GenerationConfig.MaxOutputTokens != defaultAIConfig().maxOutputTokens {
			t.Errorf("chat output limit=%d, want %d",
				payload.GenerationConfig.MaxOutputTokens, defaultAIConfig().maxOutputTokens)
		}
		if request.URL.Path != "/v1beta/models/gemini-3.1-flash-lite:generateContent" {
			t.Errorf("unexpected provider path %q", request.URL.Path)
		}
		if calls.Add(1) == 2 {
			if len(payload.Contents) != 3 || rawPartText(payload.Contents[0].Parts[0]) != "My name is Ada." ||
				rawPartText(payload.Contents[1].Parts[0]) != "Hello, Ada." {
				t.Errorf("conversation history was not sent: %#v", payload.Contents)
			}
			writeGeminiText(response, "You told me your name is Ada.")
			return
		}
		writeGeminiText(response, "Hello, Ada.")
	}))
	defer provider.Close()

	harness := newChatHarness(t, provider, defaultAIConfig())
	first := harness.post(chatRequest{
		Message: "My name is Ada.", SessionID: "session-a", RequestID: "request-a", DeviceID: testDeviceID,
	}, testAPIToken)
	if first.Code != http.StatusOK {
		t.Fatalf("first chat status=%d body=%s", first.Code, first.Body)
	}
	second := harness.post(chatRequest{
		Message: "What is my name?", SessionID: "session-a", RequestID: "request-b", DeviceID: testDeviceID,
	}, testAPIToken)
	if second.Code != http.StatusOK {
		t.Fatalf("second chat status=%d body=%s", second.Code, second.Body)
	}
	var result chatResponse
	if err := json.Unmarshal(second.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Reply != "You told me your name is Ada." || result.Model != defaultAIModel ||
		result.SessionID != "session-a" || result.Usage.TotalTokens == 0 {
		t.Fatalf("unexpected chat result: %#v", result)
	}
}

func TestChatRequiresBridgeAPIToken(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("provider should not be called for unauthorized request")
	}))
	defer provider.Close()
	harness := newChatHarness(t, provider, defaultAIConfig())
	response := harness.post(chatRequest{Message: "hello", DeviceID: testDeviceID}, "wrong-token")
	if response.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d, want 401", response.Code)
	}
}

func TestChatFunctionCallingPreservesSignatureAndCallID(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		var payload geminiRequest
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Errorf("decode provider request: %v", err)
			return
		}

		if calls.Add(1) == 1 {
			writeGeminiParts(response,
				json.RawMessage(`{"functionCall":{"id":"call-123","name":"launch_approved_app","args":{"app":"notepad"}},"thoughtSignature":"internal-signature-must-stay-private"}`))
			return
		}
		var sawSignature, sawFunctionResponse bool
		for _, content := range payload.Contents {
			if content.Role == "model" {
				for _, part := range content.Parts {
					var fields map[string]json.RawMessage
					if err := json.Unmarshal(part, &fields); err == nil {
						var signature string
						_ = json.Unmarshal(fields["thoughtSignature"], &signature)
						if signature == "internal-signature-must-stay-private" {
							sawSignature = true
						}
					}
				}
			}
			for _, part := range content.Parts {
				var fields struct {
					FunctionResponse struct {
						ID       string         `json:"id"`
						Name     string         `json:"name"`
						Response map[string]any `json:"response"`
					} `json:"functionResponse"`
				}
				if json.Unmarshal(part, &fields) == nil && fields.FunctionResponse.ID != "" {
					sawFunctionResponse = fields.FunctionResponse.ID == "call-123" &&
						fields.FunctionResponse.Name == "launch_approved_app" &&
						fields.FunctionResponse.Response["ok"] == true
				}
			}
		}
		if !sawSignature || !sawFunctionResponse {
			t.Errorf("missing preserved model part or function response: signature=%t response=%t", sawSignature, sawFunctionResponse)
		}
		writeGeminiText(response, "Notepad was opened.")
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	harness := newChatHarness(t, provider, cfg)
	var executions atomic.Int32
	harness.bridge.aiExecutor = func(_ context.Context, _ string, requested command) (commandReply, bool, error) {
		executions.Add(1)
		if requested.Command != "launch_approved_app" || requested.App != "notepad" {
			t.Errorf("unexpected dispatched command: %#v", requested)
		}
		return commandReply{OK: true, Message: "Started approved app: notepad."}, true, nil
	}

	response := harness.post(chatRequest{
		Message: "I need to jot down a quick draft, bring up the right text editor.", SessionID: "signature-session", RequestID: "signature-request", DeviceID: testDeviceID,
	}, testAPIToken)
	if response.Code != http.StatusOK {
		t.Fatalf("chat status=%d body=%s", response.Code, response.Body)
	}
	if strings.Contains(response.Body.String(), "internal-signature-must-stay-private") {
		t.Fatal("internal signature was exposed in the API response")
	}
	var result chatResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if executions.Load() != 1 || len(result.Actions) != 1 || result.Actions[0].Outcome != "executed" || result.Actions[0].OK == nil || !*result.Actions[0].OK {
		t.Fatalf("execution was not confirmed exactly once: executions=%d result=%#v", executions.Load(), result)
	}
}

func TestChatRejectsUnallowlistedFunctionsAndArguments(t *testing.T) {
	tests := []struct {
		name string
		call string
	}{
		{name: "unknown function", call: `{"functionCall":{"id":"bad-1","name":"run_shell","args":{"command":"whoami"}}}`},
		{name: "unapproved app", call: `{"functionCall":{"id":"bad-2","name":"launch_approved_app","args":{"app":"powershell"}}}`},
		{name: "extra argument", call: `{"functionCall":{"id":"bad-3","name":"ping","args":{"shell":"true"}}}`},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
				if calls.Add(1) == 1 {
					writeGeminiParts(response, json.RawMessage(test.call))
				} else {
					writeGeminiText(response, "That action was rejected.")
				}
			}))
			defer provider.Close()
			cfg := defaultAIConfig()
			cfg.apiKey = "mock-google-key"
			cfg.endpoint = provider.URL + "/v1beta"
			harness := newChatHarness(t, provider, cfg)
			var executions atomic.Int32
			harness.bridge.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
				executions.Add(1)
				return commandReply{OK: true}, true, nil
			}
			response := harness.post(chatRequest{
				Message: "Do this.", SessionID: "permission-session", RequestID: "permission-request", DeviceID: testDeviceID,
			}, testAPIToken)
			if response.Code != http.StatusOK || executions.Load() != 0 {
				t.Fatalf("status=%d executions=%d body=%s", response.Code, executions.Load(), response.Body)
			}
			var result chatResponse
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			if len(result.Actions) != 1 || result.Actions[0].Outcome != "rejected" {
				t.Fatalf("unallowlisted tool was not rejected: %#v", result.Actions)
			}
		})
	}
}

func TestChatReportsDisconnectedDeviceWithoutExecution(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		if calls.Add(1) == 1 {
			writeGeminiParts(response, json.RawMessage(`{"functionCall":{"id":"offline-1","name":"ping","args":{}}}`))
		} else {
			writeGeminiText(response, "The agent is offline.")
		}
	}))
	defer provider.Close()
	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	harness := newChatHarness(t, provider, cfg)
	var executions atomic.Int32
	harness.bridge.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		executions.Add(1)
		return commandReply{}, false, errDeviceNotConnected
	}
	response := harness.post(chatRequest{
		Message: "Check my agent.", SessionID: "offline-session", RequestID: "offline-request", DeviceID: testDeviceID,
	}, testAPIToken)
	var result chatResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || executions.Load() != 1 || len(result.Actions) != 1 ||
		result.Actions[0].Outcome != "not_executed" || result.Actions[0].OK != nil ||
		strings.Contains(strings.ToLower(result.Reply), "pong") {
		t.Fatalf("disconnected device was reported incorrectly: status=%d result=%#v", response.Code, result)
	}
}

func TestChatNeverClaimsUnconfirmedDesktopActionsSucceeded(t *testing.T) {
	tests := []struct {
		name        string
		message     string
		call        *string
		reply       string
		executorOK  bool
		wantOutcome string
	}{
		{
			name:        "agent reports failure",
			call:        stringPointer(`{"functionCall":{"id":"failed-1","name":"launch_approved_app","args":{"app":"notepad"}}}`),
			reply:       "Notepad opened successfully.",
			executorOK:  false,
			wantOutcome: "failed",
		},
		{
			name:        "model claims without calling a tool",
			message:     "Open Notepad.",
			reply:       "I opened Notepad successfully.",
			wantOutcome: "",
		},
		{
			name:        "unsupported screen action",
			message:     "Take a screenshot of my desktop.",
			reply:       "The screenshot has been captured.",
			wantOutcome: "",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			providerCalls := 0
			provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
				providerCalls++
				if providerCalls == 1 && test.call != nil {
					writeGeminiParts(response, json.RawMessage(*test.call))
					return
				}
				writeGeminiText(response, test.reply)
			}))
			defer provider.Close()
			cfg := defaultAIConfig()
			cfg.apiKey = "mock-google-key"
			harness := newChatHarness(t, provider, cfg)
			harness.bridge.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
				return commandReply{OK: test.executorOK, Message: "Windows agent rejected the action."}, true, nil
			}
			message := test.message
			if message == "" {
				message = "Open Notepad."
			}
			response := harness.post(chatRequest{
				Message: message, SessionID: "truth-session", RequestID: "truth-request", DeviceID: testDeviceID,
			}, testAPIToken)
			var result chatResponse
			if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
				t.Fatal(err)
			}
			reply := strings.ToLower(result.Reply)
			if response.Code != http.StatusOK || strings.Contains(reply, "successfully") || strings.Contains(reply, "captured") {
				t.Fatalf("unconfirmed action was reported as successful: status=%d reply=%q", response.Code, result.Reply)
			}
			if test.wantOutcome != "" && (len(result.Actions) != 1 || result.Actions[0].Outcome != test.wantOutcome) {
				t.Fatalf("unexpected action outcome: %#v", result.Actions)
			}
		})
	}
}

func TestChatMalformedProviderOutputAndTimeout(t *testing.T) {
	t.Run("malformed output", func(t *testing.T) {
		provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
			_, _ = response.Write([]byte("{"))
		}))
		defer provider.Close()
		cfg := defaultAIConfig()
		cfg.apiKey = "mock-google-key"
		cfg.endpoint = provider.URL + "/v1beta"
		harness := newChatHarness(t, provider, cfg)
		response := harness.post(chatRequest{
			Message: "hello", SessionID: "bad-json", RequestID: "bad-json-request", DeviceID: testDeviceID,
		}, testAPIToken)
		if response.Code != http.StatusBadGateway {
			t.Fatalf("status=%d, want 502: %s", response.Code, response.Body)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
			time.Sleep(100 * time.Millisecond)
			writeGeminiText(response, "late response")
		}))
		defer provider.Close()
		cfg := defaultAIConfig()
		cfg.apiKey = "mock-google-key"
		cfg.endpoint = provider.URL + "/v1beta"
		cfg.requestTimeout = 30 * time.Millisecond
		harness := newChatHarness(t, provider, cfg)
		response := harness.post(chatRequest{
			Message: "hello", SessionID: "timeout", RequestID: "timeout-request", DeviceID: testDeviceID,
		}, testAPIToken)
		if response.Code != http.StatusGatewayTimeout {
			t.Fatalf("status=%d, want 504: %s", response.Code, response.Body)
		}
	})
}

func TestChatDuplicateFunctionCallAndRequestRetryExecuteOnce(t *testing.T) {
	var providerCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		switch providerCalls.Add(1) {
		case 1, 2:
			id := "same-call"
			if providerCalls.Load() == 2 {
				id = "different-call-id"
			}
			writeGeminiParts(response, json.RawMessage(fmt.Sprintf(
				`{"functionCall":{"id":%q,"name":"launch_approved_app","args":{"app":"calculator"}}}`, id)))
		default:
			writeGeminiText(response, "Calculator was started.")
		}
	}))
	defer provider.Close()
	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	harness := newChatHarness(t, provider, cfg)
	var executions atomic.Int32
	harness.bridge.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		executions.Add(1)
		return commandReply{OK: true, Message: "Started approved app: calculator."}, true, nil
	}
	body := chatRequest{
		Message: "I want you to launch the app for doing math.", SessionID: "dedupe-session", RequestID: "dedupe-request", DeviceID: testDeviceID,
	}
	first := harness.post(body, testAPIToken)
	second := harness.post(body, testAPIToken)
	if first.Code != http.StatusOK || second.Code != http.StatusOK {
		t.Fatalf("statuses first=%d second=%d", first.Code, second.Code)
	}
	conflictBody := body
	conflictBody.Message = "Open Notepad."
	conflict := harness.post(conflictBody, testAPIToken)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("reused request ID with different content status=%d, want 409", conflict.Code)
	}
	if executions.Load() != 1 || providerCalls.Load() != 3 ||
		second.Header().Get("X-Idempotent-Replay") != "true" {
		t.Fatalf("duplicate execution was not prevented: executions=%d providerCalls=%d replay=%q",
			executions.Load(), providerCalls.Load(), second.Header().Get("X-Idempotent-Replay"))
	}
	var firstResult chatResponse
	if err := json.Unmarshal(first.Body.Bytes(), &firstResult); err != nil {
		t.Fatal(err)
	}
	if len(firstResult.Actions) != 2 || firstResult.Actions[0].Outcome != "executed" ||
		firstResult.Actions[1].Outcome != "deduplicated" {
		t.Fatalf("repeated function call was not deduplicated: %#v", firstResult.Actions)
	}
}

func TestAISessionStoreSeparatesCallersAndDevices(t *testing.T) {
	store := newAISessionStore(4, 2, time.Hour)
	now := time.Now()
	first, releaseFirst, err := store.acquire(callerFingerprint("caller-a")+":"+testDeviceID+":same", now)
	if err != nil {
		t.Fatal(err)
	}
	releaseFirst()
	secondDevice, releaseSecond, err := store.acquire(callerFingerprint("caller-a")+":11111111-2222-4333-8444-555555555555:same", now)
	if err != nil {
		t.Fatal(err)
	}
	releaseSecond()
	thirdCaller, releaseThird, err := store.acquire(callerFingerprint("caller-b")+":"+testDeviceID+":same", now)
	if err != nil {
		t.Fatal(err)
	}
	releaseThird()
	if first == secondDevice || first == thirdCaller || secondDevice == thirdCaller {
		t.Fatal("session store reused history across caller or device boundaries")
	}
}

func TestAISessionHistoryAndIdleExpirationAreBounded(t *testing.T) {
	store := newAISessionStore(2, 1, time.Minute)
	now := time.Now()
	entry, release, err := store.acquire("caller:device:session", now)
	if err != nil {
		t.Fatal(err)
	}
	store.appendTurn(entry, chatTurn{Contents: []geminiContent{textContent("user", "old"), textContent("model", "old reply")}})
	store.appendTurn(entry, chatTurn{Contents: []geminiContent{textContent("user", "new"), textContent("model", "new reply")}})
	if len(entry.turns) != 1 || visibleText(entry.turns[0].Contents[0]) != "new" {
		t.Fatalf("history limit was not enforced: %#v", entry.turns)
	}
	release()

	expired, releaseExpired, err := store.acquire("caller:device:session", now.Add(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	defer releaseExpired()
	if expired == entry || len(expired.turns) != 0 {
		t.Fatal("expired conversation history was retained")
	}
}

func TestChatJSONLDoesNotContainConversationOrProviderSecrets(t *testing.T) {
	const privateMessage = "private-user-message-should-not-be-logged"
	const thoughtSignature = "private-thought-signature-should-not-be-logged"
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		writeGeminiParts(response, json.RawMessage(fmt.Sprintf(
			`{"text":"The answer is safe.","thoughtSignature":%q}`, thoughtSignature)))
	}))
	defer provider.Close()
	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	harness := newChatHarness(t, provider, cfg)
	response := harness.post(chatRequest{
		Message: privateMessage, SessionID: "privacy-session", RequestID: "privacy-request", DeviceID: testDeviceID,
	}, testAPIToken)
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body)
	}
	logContent, err := os.ReadFile(harness.logPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{privateMessage, thoughtSignature, "mock-google-key", testAPIToken} {
		if strings.Contains(string(logContent), secret) {
			t.Fatalf("private value %q was written to JSONL", secret)
		}
	}
	var record logRecord
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(logContent))), &record); err != nil {
		t.Fatal(err)
	}
	if record.Event != "ai_chat" || record.Model != defaultAIModel || record.TotalTokens == 0 {
		t.Fatalf("AI metrics were not logged: %#v", record)
	}
}

type chatHarness struct {
	bridge  *bridge
	logPath string
}

func newChatHarness(t *testing.T, provider *httptest.Server, cfg aiConfig) chatHarness {
	t.Helper()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	logPath := t.TempDir() + "/bridge.jsonl"
	logger, err := newJSONLineLogger(logPath, 1024*1024, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := logger.close(); err != nil {
			t.Errorf("close test logger: %v", err)
		}
	})
	b := newBridgeWithConfig(testToken, testAPIToken, logger, cfg)
	return chatHarness{bridge: b, logPath: logPath}
}

func (h chatHarness) post(body chatRequest, token string) *httptest.ResponseRecorder {
	encoded, err := json.Marshal(body)
	if err != nil {
		panic(err)
	}
	request := httptest.NewRequest(http.MethodPost, "/api/v1/chat", strings.NewReader(string(encoded)))
	request.Header.Set("Authorization", "Bearer "+token)
	request.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	h.bridge.routes().ServeHTTP(response, request)
	return response
}

func writeGeminiText(response http.ResponseWriter, value string) {
	writeGeminiParts(response, json.RawMessage(fmt.Sprintf(`{"text":%q}`, value)))
}

func writeGeminiParts(response http.ResponseWriter, parts ...json.RawMessage) {
	response.Header().Set("Content-Type", "application/json")
	payload := map[string]any{
		"candidates": []any{
			map[string]any{
				"content": map[string]any{
					"role":  "model",
					"parts": parts,
				},
			},
		},
		"usageMetadata": map[string]any{
			"promptTokenCount":     12,
			"candidatesTokenCount": 8,
			"totalTokenCount":      20,
		},
	}
	if err := json.NewEncoder(response).Encode(payload); err != nil {
		panic(err)
	}
}

func rawPartText(raw json.RawMessage) string {
	var part struct {
		Text string `json:"text"`
	}
	_ = json.Unmarshal(raw, &part)
	return part.Text
}

func stringPointer(value string) *string {
	return &value
}

func TestChatProviderFallbackIsExplicitAndReported(t *testing.T) {
	var primaryCalls atomic.Int32
	var fallbackCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.Contains(request.URL.Path, "primary-model") {
			primaryCalls.Add(1)
			response.Header().Set("Retry-After", "0")
			http.Error(response, "unavailable", http.StatusServiceUnavailable)
			return
		}
		if strings.Contains(request.URL.Path, "backup-model") {
			fallbackCalls.Add(1)
			writeGeminiText(response, "Generated by the configured fallback.")
			return
		}
		t.Errorf("unexpected model endpoint: %s", request.URL.Path)
	}))
	defer provider.Close()
	cfg := defaultAIConfig()
	cfg.model = "primary-model"
	cfg.fallbackModel = "backup-model"
	harness := newChatHarness(t, provider, cfg)
	response := harness.post(chatRequest{
		Message: "hello", SessionID: "fallback", RequestID: "fallback-request", DeviceID: testDeviceID,
	}, testAPIToken)
	var result chatResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || result.Model != "backup-model" ||
		primaryCalls.Load() != 2 || fallbackCalls.Load() != 1 {
		t.Fatalf("fallback not reported correctly: status=%d model=%q primary=%d fallback=%d",
			response.Code, result.Model, primaryCalls.Load(), fallbackCalls.Load())
	}
}

func TestChatHandlesProvider429AndRetryAfter(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		calls.Add(1)
		response.Header().Set("Retry-After", "0")
		http.Error(response, "rate limited", http.StatusTooManyRequests)
	}))
	defer provider.Close()
	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	harness := newChatHarness(t, provider, cfg)
	response := harness.post(chatRequest{
		Message: "hello", SessionID: "rate-limited", RequestID: "rate-limited-request", DeviceID: testDeviceID,
	}, testAPIToken)
	if response.Code != http.StatusTooManyRequests || response.Header().Get("Retry-After") == "" || calls.Load() != 2 {
		t.Fatalf("provider 429 handling failed: status=%d retry-after=%q calls=%d",
			response.Code, response.Header().Get("Retry-After"), calls.Load())
	}
}

func TestToolFailureIsNotRetriedAfterAmbiguousExecution(t *testing.T) {
	call := geminiFunctionCall{
		ID:   "possibly-executed",
		Name: "launch_approved_app",
		Args: map[string]json.RawMessage{"app": json.RawMessage(`"notepad"`)},
	}
	var executions atomic.Int32
	result := executeFunctionCall(context.Background(), testDeviceID, call, func(context.Context, string, command) (commandReply, bool, error) {
		executions.Add(1)
		return commandReply{}, true, errors.New("device timed out")
	})
	if executions.Load() != 1 || result.action.Outcome != "unknown" || result.result["error"] != "execution_unknown" {
		t.Fatalf("ambiguous action result was retried or misreported: %#v", result)
	}
}

func TestNativeFunctionArgumentsAreStrictlyTypedAndAllowlisted(t *testing.T) {
	tests := []struct {
		name        string
		function    string
		arguments   string
		wantCommand string
		wantContent string
		wantError   bool
	}{
		{name: "list apps", function: "list_applications", arguments: `{}`, wantCommand: "list_applications"},
		{name: "launch application", function: "launch_application", arguments: `{"app":"calculator"}`, wantCommand: "launch_application"},
		{name: "manage application", function: "manage_application", arguments: `{"app":"notepad","operation":"focus"}`, wantCommand: "manage_application"},
		{name: "validated URL", function: "open_url", arguments: `{"url":"https://example.com","browser":"default"}`, wantCommand: "open_url"},
		{name: "reject file URL", function: "open_url", arguments: `{"url":"file:///C:/Windows/win.ini"}`, wantError: true},
		{name: "reject arbitrary argument", function: "launch_application", arguments: `{"app":"notepad","path":"C:/secret"}`, wantError: true},
		{name: "web search", function: "search_web", arguments: `{"engine":"google","query":"weather"}`, wantCommand: "search_web"},
		{name: "named website", function: "open_website", arguments: `{"target":"twitch"}`, wantCommand: "open_website"},
		{name: "Spotify search", function: "spotify_search", arguments: `{"query":"jazz"}`, wantCommand: "spotify_search"},
		{name: "list audio endpoints", function: "list_audio_devices", arguments: `{}`, wantCommand: "list_audio_devices"},
		{name: "reject missing volume", function: "audio_control", arguments: `{"target":"speakers","operation":"set_volume"}`, wantError: true},
		{name: "allow zero volume", function: "audio_control", arguments: `{"target":"speakers","operation":"set_volume","value":0}`, wantCommand: "audio_control"},
		{name: "media playback", function: "media_control", arguments: `{"operation":"pause"}`, wantCommand: "media_control"},
		{name: "reject missing brightness fields", function: "display_action", arguments: `{"operation":"set_brightness"}`, wantError: true},
		{name: "allow brightness list", function: "display_action", arguments: `{"operation":"list"}`, wantCommand: "display_action"},
		{name: "allow supported folder", function: "open_folder", arguments: `{"folder":"documents"}`, wantCommand: "open_folder"},
		{name: "allow bounded document", function: "create_document", arguments: `{"title":"Notes","content":"hello","format":"txt","folder":"configured"}`, wantCommand: "create_document"},
		{name: "preserve document whitespace", function: "create_document", arguments: `{"title":"Notes","content":" \nhello\n ","format":"txt","folder":"configured"}`, wantCommand: "create_document", wantContent: " \nhello\n "},
		{name: "reject raw document path", function: "create_document", arguments: `{"title":"Notes","content":"hello","format":"txt","folder":"C:/Users"}`, wantError: true},
		{name: "allow locally approved power request", function: "power_action", arguments: `{"operation":"shutdown"}`, wantCommand: "power_action"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			args := make(map[string]json.RawMessage)
			if err := json.Unmarshal([]byte(test.arguments), &args); err != nil {
				t.Fatal(err)
			}
			requested, _, err := commandForFunction(geminiFunctionCall{Name: test.function, Args: args})
			if test.wantError {
				if err == nil {
					t.Fatal("expected invalid function arguments to be rejected")
				}
				return
			}
			if err != nil {
				t.Fatalf("valid function arguments were rejected: %v", err)
			}
			if requested.Command != test.wantCommand {
				t.Fatalf("command=%q, want %q", requested.Command, test.wantCommand)
			}
			if test.wantContent != "" && requested.Content != test.wantContent {
				t.Fatalf("document content=%q, want %q", requested.Content, test.wantContent)
			}
		})
	}
}

func TestNativeGeminiToolDeclarationsExposeTypedCapabilities(t *testing.T) {
	tools := nativeGeminiTools()
	if len(tools) != 1 {
		t.Fatalf("got %d tool sets, want one", len(tools))
	}
	got := make(map[string]bool)
	for _, declaration := range tools[0].FunctionDeclarations {
		got[declaration.Name] = true
		if declaration.Parameters["type"] != "OBJECT" {
			t.Errorf("%s has no object parameter schema", declaration.Name)
		}
	}
	for _, name := range []string{
		"ping", "get_status", "launch_approved_app", "list_applications", "launch_application",
		"manage_application", "open_url", "search_web", "open_website", "spotify_search",
		"list_audio_devices", "audio_control", "media_control", "display_action", "create_document",
		"open_folder", "power_action",
	} {
		if !got[name] {
			t.Errorf("missing native tool declaration %q", name)
		}
	}
}

func TestNativeIntentRouterHandlesSimpleRequestsWithoutGemini(t *testing.T) {
	tests := []struct {
		message string
		name    string
		args    map[string]string
	}{
		{message: "ping", name: "ping", args: map[string]string{}},
		{message: "check status", name: "get_status", args: map[string]string{}},
		{message: "open Calculator", name: "launch_application", args: map[string]string{"app": "calculator"}},
		{message: "open Twitch", name: "open_website", args: map[string]string{"target": "twitch", "browser": "default"}},
		{message: "search Google for Go testing", name: "search_web", args: map[string]string{"engine": "google", "query": "Go testing", "browser": "default"}},
		{message: "set volume to 0%", name: "audio_control", args: map[string]string{"target": "speakers", "operation": "set_volume"}},
		{message: "mute microphone", name: "audio_control", args: map[string]string{"target": "microphone", "operation": "mute"}},
		{message: "pause music", name: "media_control", args: map[string]string{"operation": "pause"}},
	}
	for _, test := range tests {
		t.Run(test.message, func(t *testing.T) {
			call, matched := deterministicNativeIntent(test.message)
			if !matched || call.Name != test.name {
				t.Fatalf("call=%#v matched=%t, want %q", call, matched, test.name)
			}
			for key, expected := range test.args {
				var actual string
				if err := json.Unmarshal(call.Args[key], &actual); err != nil {
					t.Fatalf("argument %q has unexpected type: %s", key, call.Args[key])
				}
				if actual != expected {
					t.Errorf("%s=%q, want %q", key, actual, expected)
				}
			}
		})
	}
}

func TestNativeActionAuditNamesAreNotMarkedUnallowlisted(t *testing.T) {
	actions := []chatAction{
		{Name: "launch_application", Outcome: "executed"},
		{Name: "audio_control", Outcome: "failed"},
		{Name: "power_action", Outcome: "rejected"},
	}
	got := canonicalActionNames(actions)
	if strings.Contains(got, "unallowlisted") {
		t.Fatalf("supported native capability was logged as unallowlisted: %s", got)
	}
}

func TestAIOutputAndToolBudgetsAreConfigurableAndBounded(t *testing.T) {
	t.Setenv("AI_MAX_OUTPUT_TOKENS", "2048")
	t.Setenv("AI_MAX_TOOL_CALLS", "12")
	config, err := loadAIConfig()
	if err != nil {
		t.Fatal(err)
	}
	if config.maxOutputTokens != 2048 || config.maxToolCalls != 12 {
		t.Fatalf("unexpected AI limits: output=%d tools=%d", config.maxOutputTokens, config.maxToolCalls)
	}

	t.Setenv("AI_MAX_OUTPUT_TOKENS", "255")
	if _, err := loadAIConfig(); err == nil {
		t.Fatal("out-of-range output-token limit was accepted")
	}
	t.Setenv("AI_MAX_OUTPUT_TOKENS", "4096")
	t.Setenv("AI_MAX_TOOL_CALLS", "21")
	if _, err := loadAIConfig(); err == nil {
		t.Fatal("out-of-range tool-call limit was accepted")
	}
}
