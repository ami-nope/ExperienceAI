package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func newSiriHarness(t *testing.T, apiKey string) (*bridge, *httptest.Server) {
	t.Helper()
	cfg := defaultAIConfig()
	cfg.apiKey = apiKey
	b := newBridgeWithConfig(testToken, testAPIToken, nil, cfg)
	b.siriEnabled = true
	b.siriToken = "siri-test-token-with-32-characters"
	b.siriDeviceID = testDeviceID
	server := httptest.NewServer(b.routes())
	t.Cleanup(server.Close)
	return b, server
}

func postSiri(server *httptest.Server, token, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/api/v1/siri", strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Authorization", "Bearer "+token)
	response := httptest.NewRecorder()
	server.Config.Handler.ServeHTTP(response, request)
	return response
}

func TestSiriUsesSeparateTokenAndConfiguredDeviceForNativeIntent(t *testing.T) {
	b, server := newSiriHarness(t, "")
	var executions atomic.Int32
	b.aiExecutor = func(_ context.Context, deviceID string, requested command) (commandReply, bool, error) {
		executions.Add(1)
		if deviceID != testDeviceID || requested.Command != "launch_application" || requested.App != "chrome" {
			t.Errorf("unexpected Siri dispatch: device=%q command=%#v", deviceID, requested)
		}
		return commandReply{OK: true, Message: "Chrome opened."}, true, nil
	}
	unauthorized := postSiri(server, testAPIToken, `{"message":"open chrome","request_id":"req-unauthorized"}`)
	if unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("Siri must reject the bridge API token, status=%d", unauthorized.Code)
	}
	if !strings.Contains(unauthorized.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("Siri auth errors should be JSON: %s", unauthorized.Header().Get("Content-Type"))
	}
	override := postSiri(server, b.siriToken, `{"message":"open chrome","request_id":"req-override","device_id":"00000000-0000-4000-8000-000000000002"}`)
	if override.Code != http.StatusBadRequest {
		t.Fatalf("Siri must reject device overrides, status=%d", override.Code)
	}
	response := postSiri(server, b.siriToken, `{"message":"open chrome","request_id":"req-native"}`)
	var result siriResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || !result.OK || result.Model != "native-router" || result.Reply != "Chrome opened." || executions.Load() != 1 {
		t.Fatalf("unexpected Siri response: status=%d response=%#v executions=%d", response.Code, result, executions.Load())
	}
	if strings.Contains(response.Body.String(), "token_usage") || strings.Contains(response.Body.String(), "device_id") {
		t.Fatalf("Siri response exposes unnecessary fields: %s", response.Body)
	}
}

func TestSiriDeduplicatesAndRejectsRequestIDReuse(t *testing.T) {
	b, server := newSiriHarness(t, "")
	var executions atomic.Int32
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		executions.Add(1)
		return commandReply{OK: true, Message: "Done."}, true, nil
	}
	body := `{"message":"open chrome","request_id":"same-request"}`
	first := postSiri(server, b.siriToken, body)
	second := postSiri(server, b.siriToken, body)
	if first.Code != http.StatusOK || second.Code != http.StatusOK || executions.Load() != 1 {
		t.Fatalf("duplicate was dispatched: statuses=%d/%d executions=%d", first.Code, second.Code, executions.Load())
	}
	conflict := postSiri(server, b.siriToken, `{"message":"open edge","request_id":"same-request"}`)
	if conflict.Code != http.StatusConflict || executions.Load() != 1 {
		t.Fatalf("request ID reuse was not rejected: status=%d executions=%d", conflict.Code, executions.Load())
	}
}

func TestSiriComplexRequestUsesGeminiWithoutConversationHistory(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		var payload geminiRequest
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Error(err)
			return
		}
		if len(payload.Contents) != 1 || rawPartText(payload.Contents[0].Parts[0]) != "Explain the weather in one sentence." {
			t.Errorf("Siri sent conversation history: %#v", payload.Contents)
		}
		calls.Add(1)
		writeGeminiText(response, "It is clear and mild.")
	}))
	defer provider.Close()
	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	b, server := newSiriHarness(t, "mock-google-key")
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	response := postSiri(server, b.siriToken, `{"message":"Explain the weather in one sentence.","request_id":"req-complex"}`)
	var result siriResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || !result.OK || result.Reply != "It is clear and mild." || result.Model != defaultAIModel || calls.Load() != 1 {
		t.Fatalf("unexpected complex Siri result: status=%d result=%#v calls=%d", response.Code, result, calls.Load())
	}
}
