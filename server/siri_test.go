package main

import (
	"context"
	"encoding/json"
	"errors"
	"math"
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
	b.siriPersonality.enabled = false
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
	b.siriPersonality.enabled = false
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

func TestSiriNativePersonalityUsesSanitizedContextWithoutTools(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		var payload geminiRequest
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Error(err)
			return
		}
		if len(payload.Tools) != 0 || payload.ToolConfig != nil {
			t.Errorf("personality model received execution tools: %#v", payload)
		}
		if payload.GenerationConfig.MaxOutputTokens != siriPersonalityMaxOutputTokens {
			t.Errorf("personality output limit=%d", payload.GenerationConfig.MaxOutputTokens)
		}
		var input struct {
			Command     string `json:"command"`
			ContextType string `json:"context_type"`
			Context     string `json:"grounded_context"`
		}
		if len(payload.Contents) != 1 || json.Unmarshal([]byte(rawPartText(payload.Contents[0].Parts[0])), &input) != nil {
			t.Errorf("personality context was not a single compact JSON message: %#v", payload.Contents)
		}
		if input.Command != "search google for cats" || input.ContextType != "confirmed_result" ||
			!strings.Contains(input.Context, "Search opened.") ||
			strings.Contains(input.Context, "supersecret") || strings.Contains(input.Context, "sensitive-token") ||
			strings.Contains(input.Context, "C:\\Users\\example") || !strings.Contains(input.Context, "[local path]") {
			t.Errorf("personality context was not safely sanitized: %#v", input)
		}
		calls.Add(1)
		writeGeminiText(response, "Chrome is open, lock in bro.")
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	b, server := newSiriHarness(t, cfg.apiKey)
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	b.siriPersonality.freshPercent = 100
	var executions atomic.Int32
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		executions.Add(1)
		return commandReply{OK: true, Message: `Search opened. password=supersecret Bearer sensitive-token C:\Users\example\private.docx`}, true, nil
	}

	response := postSiri(server, b.siriToken, `{"message":"search google for cats","request_id":"req-personality-native"}`)
	var result siriResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || !result.OK || result.Model != cfg.model ||
		result.Reply != "Chrome is open, lock in bro." ||
		calls.Load() != 1 || executions.Load() != 1 {
		t.Fatalf("unexpected personalized native response: status=%d result=%#v model=%q calls=%d executions=%d",
			response.Code, result, cfg.model, calls.Load(), executions.Load())
	}
}

func TestSiriPersonalityFailureFallsBackToNativeReply(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		http.Error(response, "provider unavailable", http.StatusBadRequest)
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	b, server := newSiriHarness(t, cfg.apiKey)
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	b.siriPersonality.freshPercent = 100
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		return commandReply{OK: true, Message: "Search launched."}, true, nil
	}
	response := postSiri(server, b.siriToken, `{"message":"search google for cats","request_id":"req-personality-fallback"}`)
	var result siriResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || !result.OK || result.Reply == "" ||
		result.Model != "native-router" || calls.Load() != 1 {
		t.Fatalf("personality failure interrupted native success: status=%d result=%#v calls=%d", response.Code, result, calls.Load())
	}
}

func TestSiriDoesNotRewritePendingNativeApproval(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		writeGeminiText(response, "Done!")
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	b, server := newSiriHarness(t, cfg.apiKey)
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		return commandReply{OK: false, Message: "Waiting for local approval."}, true, nil
	}
	response := postSiri(server, b.siriToken, `{"message":"set volume to 40%","request_id":"req-pending-approval"}`)
	var result siriResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || result.OK || result.Reply != "Waiting for approval on your PC." ||
		len(strings.Fields(result.Reply)) > siriPersonalityMaxWords || calls.Load() != 0 {
		t.Fatalf("pending approval was rewritten or misrepresented: status=%d result=%#v calls=%d", response.Code, result, calls.Load())
	}
}

func TestSiriDoesNotClaimActionWhenGeminiSkipsExecutionTool(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		writeGeminiText(response, "Calculator is open!")
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	b, server := newSiriHarness(t, cfg.apiKey)
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	b.siriPersonality.model = "gemini-personality"
	response := postSiri(server, b.siriToken, `{"message":"I want you to open the app for doing math.","request_id":"req-no-tool-call"}`)
	var result siriResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || result.OK ||
		result.Reply != "Could not confirm action on PC." ||
		len(strings.Fields(result.Reply)) > siriPersonalityMaxWords ||
		result.Model != cfg.model || calls.Load() != 1 {
		t.Fatalf("Siri claimed an unexecuted action: status=%d result=%#v calls=%d", response.Code, result, calls.Load())
	}
}

func TestSiriFailedResponsesSkipPersonalityAndStayWithinSevenWords(t *testing.T) {
	cases := []struct {
		name      string
		execReply commandReply
		attempted bool
		execErr   error
		wantReply string
	}{
		{
			name:      "long native failure",
			execReply: commandReply{OK: false, Message: "The application executable could not be found anywhere on disk today."},
			attempted: true,
			wantReply: "The application executable could not be found",
		},
		{
			name:      "native offline",
			attempted: false,
			execErr:   errors.New("device offline"),
			wantReply: "Your PC is offline, command not run.",
		},
		{
			name:      "native unknown",
			attempted: true,
			execErr:   errors.New("reply lost"),
			wantReply: "Action unconfirmed, please check your PC.",
		},
		{
			name:      "native approval denied",
			execReply: commandReply{OK: false, Message: "The local user did not approve this audio-setting change."},
			attempted: true,
			wantReply: "Approval was denied on your PC.",
		},
	}
	for i, tc := range cases {
		var calls atomic.Int32
		provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			calls.Add(1)
			writeGeminiText(response, "Should never run.")
		}))
		cfg := defaultAIConfig()
		cfg.apiKey = "mock-google-key"
		cfg.endpoint = provider.URL + "/v1beta"
		b, server := newSiriHarness(t, cfg.apiKey)
		b.ai = newGeminiClient(cfg)
		b.aiConfig = cfg
		b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
			return tc.execReply, tc.attempted, tc.execErr
		}
		reqBody := `{"message":"open chrome","request_id":"req-fail-` + string(rune('a'+i)) + `"}`
		response := postSiri(server, b.siriToken, reqBody)
		provider.Close()
		var result siriResponse
		if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if response.Code != http.StatusOK || result.OK || result.Reply != tc.wantReply ||
			len(strings.Fields(result.Reply)) > siriPersonalityMaxWords || calls.Load() != 0 {
			t.Fatalf("%s: status=%d result=%#v calls=%d", tc.name, response.Code, result, calls.Load())
		}
	}

	var calls, personalityCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		if strings.Contains(request.URL.Path, "/models/gemini-personality:") {
			personalityCalls.Add(1)
			writeGeminiText(response, "Should never run.")
			return
		}
		if calls.Load() == 1 {
			_, _ = response.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"launch_application","args":{"app":"calculator"},"id":"launch-1"}}]}}]}`))
			return
		}
		writeGeminiText(response, "Calculator failed to open because something went very wrong on your Windows PC.")
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.model = "gemini-execution"
	cfg.endpoint = provider.URL + "/v1beta"
	b, server := newSiriHarness(t, cfg.apiKey)
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	b.siriPersonality.model = "gemini-personality"
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		return commandReply{OK: false, Message: "Calculator failed to launch because the Windows package is missing right now."}, true, nil
	}

	response := postSiri(server, b.siriToken, `{"message":"I need to crunch some numbers, bring up the right app.","request_id":"req-gemini-tool-fail"}`)
	var result siriResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || result.OK || personalityCalls.Load() != 0 ||
		result.Reply != "Calculator failed to launch because the Windows" ||
		len(strings.Fields(result.Reply)) > siriPersonalityMaxWords || result.Model != "gemini-execution" {
		t.Fatalf("gemini tool failure misrepresented or personalized: status=%d result=%#v personalityCalls=%d",
			response.Code, result, personalityCalls.Load())
	}
}

func TestSiriGeminiCommandUsesToolFreePersonalityPass(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		var payload geminiRequest
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Error(err)
			return
		}
		call := calls.Add(1)
		if strings.Contains(request.URL.Path, "/models/gemini-personality:") {
			if len(payload.Tools) != 0 || payload.ToolConfig != nil {
				t.Errorf("personality pass received execution tools: %#v", payload)
			}
			if payload.GenerationConfig.MaxOutputTokens != siriPersonalityMaxOutputTokens {
				t.Errorf("personality token limit=%d", payload.GenerationConfig.MaxOutputTokens)
			}
			if payload.SystemInstruction == nil ||
				!strings.Contains(rawPartText(payload.SystemInstruction.Parts[0]), "Humor intensity: 10/10") {
				t.Errorf("personality settings missing from final pass: %#v", payload.SystemInstruction)
			}
			writeGeminiText(response, "Calc is up, lock in twin.")
			return
		}
		if len(payload.Tools) == 0 || payload.GenerationConfig.MaxOutputTokens != siriMaxOutputTokens {
			t.Errorf("execution pass did not retain the bounded native tool workflow: %#v", payload)
		}
		if !strings.Contains(rawPartText(payload.SystemInstruction.Parts[0]), "spoken Siri responses") {
			t.Errorf("execution pass did not receive Siri response constraints")
		}
		if call == 1 {
			_, _ = response.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"launch_application","args":{"app":"calculator"},"id":"launch-1"}}]}}]}`))
			return
		}
		writeGeminiText(response, "Calculator launched.")
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.model = "gemini-execution"
	cfg.endpoint = provider.URL + "/v1beta"
	b, server := newSiriHarness(t, cfg.apiKey)
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	b.siriPersonality.model = "gemini-personality"
	b.siriPersonality.freshPercent = 100
	var executions atomic.Int32
	b.aiExecutor = func(_ context.Context, deviceID string, requested command) (commandReply, bool, error) {
		executions.Add(1)
		if deviceID != testDeviceID || requested.Command != "launch_application" || requested.App != "calculator" {
			t.Errorf("unexpected command dispatch: device=%q command=%#v", deviceID, requested)
		}
		return commandReply{OK: true, Message: "Calculator launched."}, true, nil
	}

	response := postSiri(server, b.siriToken, `{"message":"I need to crunch some numbers, bring up the right app.","request_id":"req-gemini-personality"}`)
	var result siriResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || !result.OK || result.Model != "gemini-personality" ||
		result.Reply != "Calc is up, lock in twin." ||
		calls.Load() != 3 || executions.Load() != 1 {
		t.Fatalf("unexpected Gemini/personality workflow: status=%d result=%#v calls=%d executions=%d",
			response.Code, result, calls.Load(), executions.Load())
	}
}

func TestSiriPersonalityConfigurationValidation(t *testing.T) {
	t.Setenv("SIRI_PERSONALITY_ENABLED", "")
	t.Setenv("SIRI_PERSONALITY_MODE", "")
	t.Setenv("SIRI_HUMOR_INTENSITY", "")
	t.Setenv("SIRI_PERSONALITY_MODEL", "")
	cfg, err := loadSiriPersonalityConfig()
	if err != nil || !cfg.enabled || cfg.mode != "chaotic" || cfg.intensity != 10 || cfg.model != defaultAIModel {
		t.Fatalf("unexpected default Siri personality: %#v err=%v", cfg, err)
	}

	t.Setenv("SIRI_PERSONALITY_ENABLED", "false")
	t.Setenv("SIRI_PERSONALITY_MODE", "dry")
	t.Setenv("SIRI_HUMOR_INTENSITY", "4")
	t.Setenv("SIRI_PERSONALITY_MODEL", "gemini-custom")
	cfg, err = loadSiriPersonalityConfig()
	if err != nil || cfg.enabled || cfg.mode != "dry" || cfg.intensity != 4 || cfg.model != "gemini-custom" {
		t.Fatalf("unexpected configured Siri personality: %#v err=%v", cfg, err)
	}

	t.Setenv("SIRI_PERSONALITY_MODE", "unrestricted")
	if _, err := loadSiriPersonalityConfig(); err == nil {
		t.Fatal("invalid personality mode was accepted")
	}
	t.Setenv("SIRI_PERSONALITY_MODE", "chaotic")
	t.Setenv("SIRI_HUMOR_INTENSITY", "11")
	if _, err := loadSiriPersonalityConfig(); err == nil {
		t.Fatal("out-of-range humor intensity was accepted")
	}
	t.Setenv("SIRI_HUMOR_INTENSITY", "10")
	t.Setenv("SIRI_PERSONALITY_MODEL", "bad/model")
	if _, err := loadSiriPersonalityConfig(); err == nil {
		t.Fatal("invalid personality model name was accepted")
	}
}

func TestSiriPersonalityModesAndTemperature(t *testing.T) {
	modes := []string{"chaotic", "flirty", "savage", "dry", "villain", "wholesome", "balanced"}
	seenGuidance := make(map[string]bool, len(modes))
	for _, mode := range modes {
		cfg := siriPersonalityConfig{enabled: true, mode: mode, intensity: 10, model: defaultAIModel}
		guidance := cfg.modeGuidance()
		if guidance == "" || seenGuidance[guidance] {
			t.Fatalf("mode %q did not produce unique guidance: %q", mode, guidance)
		}
		seenGuidance[guidance] = true
		instruction := cfg.instruction()
		if len(instruction) > 1100 {
			t.Fatalf("mode %q instruction exceeded compact budget: %d bytes", mode, len(instruction))
		}
		if !strings.Contains(instruction, "Mode: "+mode+". "+guidance) {
			t.Fatalf("mode %q guidance missing from instruction: %q", mode, instruction)
		}
		for _, required := range []string{"7 words max", "6-7 meme", "Valorant memes", "gamer slang"} {
			if !strings.Contains(instruction, required) {
				t.Fatalf("mode %q instruction missing %q: %q", mode, required, instruction)
			}
		}
	}

	disabled := siriPersonalityConfig{enabled: false, mode: "chaotic", intensity: 10, model: defaultAIModel}
	if math.Abs(disabled.temperature()-defaultGeminiTemperature) > 1e-9 {
		t.Fatalf("disabled temperature=%v want=%v", disabled.temperature(), defaultGeminiTemperature)
	}

	for _, tc := range []struct {
		intensity int
		wantTemp  float64
	}{
		{intensity: 1, wantTemp: 0.50},
		{intensity: 2, wantTemp: 0.55},
		{intensity: 10, wantTemp: 0.95},
	} {
		var personalityTemp, executionTemp float64
		var calls atomic.Int32
		provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
			var payload geminiRequest
			if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
				t.Error(err)
				return
			}
			call := calls.Add(1)
			if strings.Contains(request.URL.Path, "/models/gemini-personality:") {
				personalityTemp = payload.GenerationConfig.Temperature
				writeGeminiText(response, "Calculator is up.")
				return
			}
			executionTemp = payload.GenerationConfig.Temperature
			if call == 1 {
				_, _ = response.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"launch_application","args":{"app":"calculator"},"id":"launch-1"}}]}}]}`))
				return
			}
			writeGeminiText(response, "Calculator launched.")
		}))
		cfg := defaultAIConfig()
		cfg.apiKey = "mock-google-key"
		cfg.model = "gemini-execution"
		cfg.endpoint = provider.URL + "/v1beta"
		b, server := newSiriHarness(t, cfg.apiKey)
		b.ai = newGeminiClient(cfg)
		b.aiConfig = cfg
		b.siriPersonality = siriPersonalityConfig{
			enabled:      true,
			mode:         "chaotic",
			intensity:    tc.intensity,
			model:        "gemini-personality",
			freshPercent: 100,
		}
		b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
			return commandReply{OK: true, Message: "Calculator launched."}, true, nil
		}

		response := postSiri(server, b.siriToken, `{"message":"I need to crunch some numbers, bring up the right app.","request_id":"req-temp"}`)
		provider.Close()
		if response.Code != http.StatusOK || calls.Load() != 3 {
			t.Fatalf("intensity=%d: unexpected response status=%d calls=%d", tc.intensity, response.Code, calls.Load())
		}
		if math.Abs(executionTemp-defaultGeminiTemperature) > 1e-9 {
			t.Fatalf("intensity=%d: execution temperature=%v want=%v", tc.intensity, executionTemp, defaultGeminiTemperature)
		}
		if math.Abs(personalityTemp-tc.wantTemp) > 1e-9 {
			t.Fatalf("intensity=%d: personality temperature=%v want=%v", tc.intensity, personalityTemp, tc.wantTemp)
		}
	}
}

func TestSiriDetailedRequestUsesExpandedBudgetAndAllowsMultipleSentences(t *testing.T) {
	var detailedTokens, normalTokens int
	var detailedFlag bool
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		var payload geminiRequest
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Error(err)
			return
		}
		if strings.Contains(request.URL.Path, "/models/gemini-personality:") {
			var input struct {
				Detailed bool `json:"detailed"`
			}
			if err := json.Unmarshal([]byte(rawPartText(payload.Contents[0].Parts[0])), &input); err != nil {
				t.Error(err)
				return
			}
			if input.Detailed {
				detailedFlag = true
				detailedTokens = payload.GenerationConfig.MaxOutputTokens
				writeGeminiText(response, "Sentence one. Sentence two. Sentence three.")
				return
			}
			normalTokens = payload.GenerationConfig.MaxOutputTokens
			writeGeminiText(response, `She said "bet." Chrome is open. Extra sentence.`)
			return
		}
		writeGeminiText(response, "DNS maps names to IP addresses. It resolves domains in layers. Clients cache records.")
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.model = "gemini-execution"
	cfg.endpoint = provider.URL + "/v1beta"
	b, server := newSiriHarness(t, cfg.apiKey)
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	b.siriPersonality.model = "gemini-personality"
	b.siriPersonality.freshPercent = 100
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		return commandReply{OK: true, Message: "Search opened."}, true, nil
	}

	detailedResp := postSiri(server, b.siriToken, `{"message":"Explain DNS in detail.","request_id":"req-detailed"}`)
	var detailedResult siriResponse
	if err := json.Unmarshal(detailedResp.Body.Bytes(), &detailedResult); err != nil {
		t.Fatal(err)
	}
	if detailedResp.Code != http.StatusOK || !detailedResult.OK || !detailedFlag ||
		detailedTokens != siriDetailedPersonalityMaxOutputTokens ||
		detailedResult.Reply != "Sentence one. Sentence two. Sentence three." {
		t.Fatalf("unexpected detailed response: status=%d tokens=%d flag=%t result=%#v",
			detailedResp.Code, detailedTokens, detailedFlag, detailedResult)
	}

	normalResp := postSiri(server, b.siriToken, `{"message":"search google for dogs","request_id":"req-normal"}`)
	var normalResult siriResponse
	if err := json.Unmarshal(normalResp.Body.Bytes(), &normalResult); err != nil {
		t.Fatal(err)
	}
	if normalResp.Code != http.StatusOK || !normalResult.OK ||
		normalTokens != siriPersonalityMaxOutputTokens ||
		normalResult.Reply != `She said "bet."` {
		t.Fatalf("unexpected normal response: status=%d tokens=%d result=%#v",
			normalResp.Code, normalTokens, normalResult)
	}
}

func TestSiriPersonalityEnforcesOneLinerWordCap(t *testing.T) {
	if got := limitSiriOneLiner(`She said "bet." Chrome is open. Extra sentence.`, siriPersonalityMaxWords); got != `She said "bet."` {
		t.Fatalf("quoted multi-sentence reply not limited to one sentence: %q", got)
	}
	if got := limitSiriOneLiner("Chrome is open, no cap, lock in, six seven.", siriPersonalityMaxWords); got != "Chrome is open, no cap, lock in" {
		t.Fatalf("over-length single sentence not trimmed to 7 words cleanly: %q", got)
	}
	if got := limitSiriOneLiner("Chrome is open, no cap, lock in\u2014 extra words.", siriPersonalityMaxWords); got != "Chrome is open, no cap, lock in" {
		t.Fatalf("trailing em-dash not trimmed cleanly: %q", got)
	}

	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		writeGeminiText(response, "Chrome is open, no cap, lock in, six seven.")
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	b, server := newSiriHarness(t, cfg.apiKey)
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	b.siriPersonality.freshPercent = 100
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		return commandReply{OK: true, Message: "Search opened."}, true, nil
	}

	response := postSiri(server, b.siriToken, `{"message":"search google for cats","request_id":"req-one-liner-cap"}`)
	var result siriResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || !result.OK || result.Reply != "Chrome is open, no cap, lock in" {
		t.Fatalf("expected 7-word one-liner cap: status=%d result=%#v", response.Code, result)
	}
}

func TestSiriPersonalityMaxTokensTrimsIncompleteSentenceOrFallsBack(t *testing.T) {
	var replyText string
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		body, _ := json.Marshal(map[string]any{
			"candidates": []map[string]any{{
				"finishReason": "MAX_TOKENS",
				"content": map[string]any{
					"role":  "model",
					"parts": []map[string]string{{"text": replyText}},
				},
			}},
		})
		_, _ = response.Write(body)
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	b, server := newSiriHarness(t, cfg.apiKey)
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	b.siriPersonality.freshPercent = 100
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		return commandReply{OK: true, Message: "Search opened."}, true, nil
	}

	replyText = "Chrome is open. And I was about to"
	trimmedResp := postSiri(server, b.siriToken, `{"message":"search google for cats","request_id":"req-max-trim"}`)
	var trimmedResult siriResponse
	if err := json.Unmarshal(trimmedResp.Body.Bytes(), &trimmedResult); err != nil {
		t.Fatal(err)
	}
	if trimmedResp.Code != http.StatusOK || !trimmedResult.OK || trimmedResult.Reply != "Chrome is open." {
		t.Fatalf("expected trimmed complete sentence: status=%d result=%#v", trimmedResp.Code, trimmedResult)
	}

	replyText = "Chrome is currently opening and"
	fallbackResp := postSiri(server, b.siriToken, `{"message":"search google for dogs","request_id":"req-max-fallback"}`)
	var fallbackResult siriResponse
	if err := json.Unmarshal(fallbackResp.Body.Bytes(), &fallbackResult); err != nil {
		t.Fatal(err)
	}
	if fallbackResp.Code != http.StatusOK || !fallbackResult.OK ||
		fallbackResult.Reply == "" || fallbackResult.Model != "native-router" {
		t.Fatalf("expected fallback to cached/native reply: status=%d result=%#v", fallbackResp.Code, fallbackResult)
	}
}

func TestSiriPersonalityHandlesLongSanitizedInputsWithinBudget(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		var payload geminiRequest
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Error(err)
			return
		}
		raw := rawPartText(payload.Contents[0].Parts[0])
		if len(raw) > maxSiriPersonalityInputBytes {
			t.Errorf("personality payload exceeded budget: %d > %d", len(raw), maxSiriPersonalityInputBytes)
		}
		var input struct {
			Command string `json:"command"`
			Context string `json:"grounded_context"`
		}
		if err := json.Unmarshal([]byte(raw), &input); err != nil {
			t.Errorf("unmarshal personality payload: %v", err)
		}
		if len(input.Command) > maxSiriPersonalityCommandBytes || len(input.Context) > maxSiriPersonalityContextBytes {
			t.Errorf("sanitized fields exceeded bounds: command=%d context=%d", len(input.Command), len(input.Context))
		}
		calls.Add(1)
		writeGeminiText(response, "Search launched, good luck down there.")
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	b, server := newSiriHarness(t, cfg.apiKey)
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	b.siriPersonality.freshPercent = 100
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		return commandReply{OK: true, Message: strings.Repeat("r", 600)}, true, nil
	}

	longCommand := "search google for " + strings.Repeat("a", 482)
	if len(longCommand) != 500 {
		t.Fatalf("expected 500-byte command, got %d", len(longCommand))
	}
	body, _ := json.Marshal(map[string]string{"message": longCommand, "request_id": "req-long-inputs"})
	response := postSiri(server, b.siriToken, string(body))
	var result siriResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || !result.OK || calls.Load() != 1 ||
		result.Reply != "Search launched, good luck down there." || result.Model != cfg.model {
		t.Fatalf("unexpected long-input personality result: status=%d calls=%d result=%#v", response.Code, calls.Load(), result)
	}
}

func TestSiriGeminiPersonalityFailureFallsBackToConfirmedReply(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		call := calls.Add(1)
		if strings.Contains(request.URL.Path, "/models/gemini-personality:") {
			http.Error(response, "personality unavailable", http.StatusBadRequest)
			return
		}
		if call == 1 {
			_, _ = response.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"launch_application","args":{"app":"calculator"},"id":"launch-1"}}]}}]}`))
			return
		}
		writeGeminiText(response, "Calculator launched.")
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.model = "gemini-execution"
	cfg.endpoint = provider.URL + "/v1beta"
	b, server := newSiriHarness(t, cfg.apiKey)
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	b.siriPersonality.model = "gemini-personality"
	b.siriPersonality.freshPercent = 100
	var executions atomic.Int32
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		executions.Add(1)
		return commandReply{OK: true, Message: "Calculator launched."}, true, nil
	}

	response := postSiri(server, b.siriToken, `{"message":"I need to crunch some numbers, bring up the right app.","request_id":"req-gemini-fallback"}`)
	var result siriResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || !result.OK || result.Model != "gemini-execution" ||
		result.Reply != "Calculator launched." || calls.Load() != 3 || executions.Load() != 1 {
		t.Fatalf("unexpected fallback after personality failure: status=%d result=%#v calls=%d executions=%d",
			response.Code, result, calls.Load(), executions.Load())
	}
}

func TestSiriNativeExecutionSucceedsWhenAISemaphoreBusy(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		writeGeminiText(response, "Should not be called.")
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.maxConcurrent = 1
	cfg.endpoint = provider.URL + "/v1beta"
	b, server := newSiriHarness(t, cfg.apiKey)
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	b.aiSemaphore = make(chan struct{}, 1)
	b.aiSemaphore <- struct{}{}
	defer func() { <-b.aiSemaphore }()

	var executions atomic.Int32
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		executions.Add(1)
		return commandReply{OK: true, Message: "Chrome opened."}, true, nil
	}

	response := postSiri(server, b.siriToken, `{"message":"open chrome","request_id":"req-busy-semaphore"}`)
	var result siriResponse
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusOK || !result.OK || result.Reply == "" ||
		result.Model != "native-router" || executions.Load() != 1 || calls.Load() != 0 {
		t.Fatalf("native execution failed when AI semaphore busy: status=%d result=%#v executions=%d calls=%d",
			response.Code, result, executions.Load(), calls.Load())
	}
}

func TestSiriCachedNativeTasksNeverCallGeminiAndReturnFiveWords(t *testing.T) {
	var geminiCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		geminiCalls.Add(1)
		writeGeminiText(response, "Should never be called.")
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	b, server := newSiriHarness(t, cfg.apiKey)
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		return commandReply{OK: true, Message: "Action completed."}, true, nil
	}

	commands := []string{
		"open chrome",
		"open calculator",
		"set volume to 50%",
		"mute mic",
		"set brightness to 70%",
		"new tab",
		"turn on bluetooth",
		"take a screenshot",
	}
	for i, cmd := range commands {
		body, _ := json.Marshal(map[string]string{
			"message":    cmd,
			"request_id": "req-cached-" + string(rune('a'+i)),
		})
		resp := postSiri(server, b.siriToken, string(body))
		var result siriResponse
		if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if resp.Code != http.StatusOK || !result.OK || result.Model != "native-router" {
			t.Fatalf("%q: unexpected response status=%d result=%#v", cmd, resp.Code, result)
		}
		words := len(strings.Fields(result.Reply))
		if words != 5 {
			t.Fatalf("%q: expected 5-word reply, got %d words: %q", cmd, words, result.Reply)
		}
	}
	if geminiCalls.Load() != 0 {
		t.Fatalf("expected 0 Gemini calls for cached native tasks, got %d", geminiCalls.Load())
	}
}

func TestSiriDataQueriesPreserveLiveValuesWithoutGemini(t *testing.T) {
	var geminiCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		geminiCalls.Add(1)
		writeGeminiText(response, "Should never be called.")
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	b, server := newSiriHarness(t, cfg.apiKey)
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	b.aiExecutor = func(_ context.Context, _ string, requested command) (commandReply, bool, error) {
		switch requested.Command {
		case "get_status":
			return commandReply{OK: true, Message: "CPU 12%, RAM 8 GB / 16 GB (50%)."}, true, nil
		case "bluetooth_action":
			return commandReply{OK: true, Message: "Bluetooth is on. Connected: AirPods Pro."}, true, nil
		default:
			return commandReply{OK: true, Message: "Display 1 brightness is 70% (WMI)."}, true, nil
		}
	}

	checks := []struct {
		id   string
		msg  string
		want string
	}{
		{"q-1", "cpu usage", "CPU 12%, RAM 8 GB / 16 GB (50%)."},
		{"q-2", "bluetooth status", "Bluetooth is on. Connected: AirPods Pro."},
		{"q-3", "get brightness", "Display 1 brightness is 70% (WMI)."},
	}
	for _, tc := range checks {
		body, _ := json.Marshal(map[string]string{"message": tc.msg, "request_id": tc.id})
		resp := postSiri(server, b.siriToken, string(body))
		var result siriResponse
		if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		if resp.Code != http.StatusOK || !result.OK || result.Reply != tc.want || result.Model != "native-router" {
			t.Fatalf("%q: got %#v want %q", tc.msg, result, tc.want)
		}
	}
	if geminiCalls.Load() != 0 {
		t.Fatalf("expected 0 Gemini calls for data queries, got %d", geminiCalls.Load())
	}
}

func TestSiriDynamicRepliesRespect8020CacheRatio(t *testing.T) {
	var geminiCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		geminiCalls.Add(1)
		writeGeminiText(response, "Fresh cooked search, pure W.")
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	b, server := newSiriHarness(t, cfg.apiKey)
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	b.siriPersonality.freshPercent = 20
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		return commandReply{OK: true, Message: "Search opened."}, true, nil
	}

	for i := 0; i < 10; i++ {
		body, _ := json.Marshal(map[string]string{
			"message":    "search google for topic" + string(rune('a'+i)),
			"request_id": "req-ratio-" + string(rune('a'+i)),
		})
		resp := postSiri(server, b.siriToken, string(body))
		if resp.Code != http.StatusOK {
			t.Fatalf("iteration %d status=%d", i, resp.Code)
		}
	}
	if geminiCalls.Load() != 2 {
		t.Fatalf("expected exactly 2 fresh Gemini calls out of 10 (20%%), got %d", geminiCalls.Load())
	}
}

func TestSiriReplyPoolFourHourRefreshAndValidation(t *testing.T) {
	raw := "```json\n[\"Done dusted, pure aura chat.\", \"too short\", \"This sentence has way too many words inside it\", \"Ok dune, cooked that clean.\"]\n```"
	parsed := parseRefreshedReplies(raw)
	if len(parsed) != 2 || parsed[0] != "Done dusted, pure aura chat." || parsed[1] != "Ok dune, cooked that clean." {
		t.Fatalf("unexpected parsed replies: %#v", parsed)
	}

	pool := newSiriReplyPool(defaultSiriReplyRefreshInterval)
	var refreshCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		refreshCalls.Add(1)
		writeGeminiText(response, `["Dune and dusted, pure cinema.", "Bet bro, cooked it clean."]`)
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	b, _ := newSiriHarness(t, cfg.apiKey)
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	b.siriReplies = pool
	pool.refreshNow(b)

	if refreshCalls.Load() != 1 {
		t.Fatalf("expected 1 refresh call, got %d", refreshCalls.Load())
	}
	got := pool.NextReply()
	if got != "Dune and dusted, pure cinema." && got != "Bet bro, cooked it clean." {
		t.Fatalf("expected refreshed reply first, got %q", got)
	}
}

func TestSiriUnavailableCapabilityErrorDoesNotBlameOfflinePC(t *testing.T) {
	reply := conciseSiriActionReply(chatAction{
		Name:    "bluetooth_action",
		Outcome: "failed",
		Result:  "No Bluetooth radio is available on this PC.",
	})
	if strings.Contains(strings.ToLower(reply), "offline") {
		t.Fatalf("local capability error falsely blamed offline PC: %q", reply)
	}

	offline := conciseSiriActionReply(chatAction{
		Name:    "launch_application",
		Outcome: "not_executed",
		Result:  "Device unavailable.",
	})
	if !strings.Contains(strings.ToLower(offline), "offline") {
		t.Fatalf("expected offline message for not_executed, got %q", offline)
	}
}
