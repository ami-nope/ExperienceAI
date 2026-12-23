package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestModelRoutingNeverConsumesTerraForNativeOrGemini(t *testing.T) {
	var terraCalls atomic.Int32
	terraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		terraCalls.Add(1)
		http.Error(w, "Terra must not be called", http.StatusInternalServerError)
	}))
	defer terraSrv.Close()

	var geminiCalls atomic.Int32
	geminiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		geminiCalls.Add(1)
		writeGeminiText(w, "DNS translates domain names to IP addresses.")
	}))
	defer geminiSrv.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-gemini-key"
	cfg.endpoint = geminiSrv.URL + "/v1beta"
	vCfg := defaultVisualAIConfig()
	vCfg.provider = "openai_compatible"
	vCfg.baseURL = terraSrv.URL + "/v1"
	vCfg.apiKey = "sk-live-secret-terra-key-never-expose"
	vCfg.model = "openai/gpt-6.1-terra"

	b, server := newSiriHarness(t, cfg.apiKey)
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	b.visualAICfg = vCfg
	b.terra = newTerraClient(vCfg)
	b.costLedger = newCostLedger("", vCfg)
	b.siriPersonality.enabled = false
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		return commandReply{OK: true, Message: "Action completed."}, true, nil
	}

	for i, msg := range []string{"open calculator", "bluetooth status", "set volume to 50%"} {
		body, _ := json.Marshal(map[string]string{"message": msg, "request_id": fmt.Sprintf("native-%d", i)})
		resp := postSiri(server, b.siriToken, string(body))
		if resp.Code != http.StatusOK {
			t.Fatalf("%q status=%d body=%s", msg, resp.Code, resp.Body.String())
		}
	}
	if geminiCalls.Load() != 0 || terraCalls.Load() != 0 {
		t.Fatalf("native commands called AI: gemini=%d terra=%d", geminiCalls.Load(), terraCalls.Load())
	}

	// Ordinary Gemini reasoning must never touch Terra/AICredits.
	resp := postSiri(server, b.siriToken, `{"message":"Explain DNS in one sentence.","request_id":"gemini-q-1"}`)
	if resp.Code != http.StatusOK || geminiCalls.Load() != 1 || terraCalls.Load() != 0 {
		t.Fatalf("ordinary reasoning routing wrong: status=%d gemini=%d terra=%d", resp.Code, geminiCalls.Load(), terraCalls.Load())
	}
}

func TestTerraStreamingResponsesAPIWithComputerToolAndFallback(t *testing.T) {
	var attempts atomic.Int32
	var sawFallbackTools atomic.Bool
	var sawPrevID atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if prev, ok := req["previous_response_id"].(string); ok && prev == "resp_first_123" {
			sawPrevID.Store(true)
		}
		n := attempts.Add(1)
		if n == 1 {
			// Simulate gateway rejecting computer_use_preview -> client must auto-fallback to typed tools.
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"unsupported tool: computer_use_preview"}}`))
			return
		}
		tools, _ := req["tools"].([]any)
		if len(tools) > 0 {
			if first, ok := tools[0].(map[string]any); ok && first["type"] == "function" {
				sawFallbackTools.Store(true)
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("X-Request-Id", "req_aicredits_1")
		w.Header().Set("X-AICredits-Cost-INR", "0.125")
		flusher, _ := w.(http.Flusher)
		events := []string{
			"event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_first_123\"}}\n\n",
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"Hello \"}\n\n",
			"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"Terra!\"}\n\n",
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_first_123\",\"usage\":{\"input_tokens\":120,\"output_tokens\":18,\"total_tokens\":138,\"input_tokens_details\":{\"cached_tokens\":20},\"output_tokens_details\":{\"reasoning_tokens\":5}}}}\n\n",
		}
		for _, ev := range events {
			_, _ = w.Write([]byte(ev))
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	cfg := defaultVisualAIConfig()
	cfg.provider = "openai_compatible"
	cfg.baseURL = srv.URL + "/v1"
	cfg.apiKey = "sk-live-mock"
	cfg.storeResponses = true
	client := newTerraClient(cfg)

	res, err := client.createResponse(context.Background(), "instr", []any{
		map[string]any{"role": "user", "content": "hi"},
	}, "", 256, 1280, 720)
	if err != nil {
		t.Fatalf("createResponse failed: %v", err)
	}
	if !res.UsedFallback || !sawFallbackTools.Load() {
		t.Fatal("expected automatic fallback from computer_use_preview to typed visual function tools")
	}
	if res.ResponseID != "resp_first_123" || res.Text != "Hello Terra!" || res.HeaderCost == nil || *res.HeaderCost != 0.125 {
		t.Fatalf("unexpected SSE result: %#v", res)
	}
	if res.Usage.InputTokens != 120 || res.Usage.CachedInputTokens != 20 || res.Usage.ReasoningTokens != 5 {
		t.Fatalf("unexpected usage: %#v", res.Usage)
	}

	// Second call chains previous_response_id when storeResponses is true.
	_, err = client.createResponse(context.Background(), "instr", []any{
		map[string]any{"role": "user", "content": "next"},
	}, res.ResponseID, 256, 1280, 720)
	if err != nil || !sawPrevID.Load() {
		t.Fatalf("expected previous_response_id chaining: err=%v sawPrev=%t", err, sawPrevID.Load())
	}

	// Verify computer_call translation enforces allowlist.
	clickCmd, _, err := translateComputerCall(json.RawMessage(`{"type":"click","x":120,"y":240}`), testDeviceID)
	if err != nil || clickCmd.Command != "visual_action" || clickCmd.Action != "click" || clickCmd.X != 120 {
		t.Fatalf("unexpected click translation: %#v err=%v", clickCmd, err)
	}
	if _, _, err := translateComputerCall(json.RawMessage(`{"type":"keypress","keys":["WIN","R"]}`), testDeviceID); err == nil {
		t.Fatal("disallowed WIN+R keypress should be rejected")
	}
}

func TestTerraHandlesExhaustedCreditsBudgetAndPreservesNative(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/credits" {
			w.WriteHeader(http.StatusPaymentRequired)
			return
		}
		w.WriteHeader(http.StatusPaymentRequired)
		_, _ = w.Write([]byte(`{"error":{"code":"credits_exhausted","message":"insufficient credits"}}`))
	}))
	defer srv.Close()

	vCfg := defaultVisualAIConfig()
	vCfg.provider = "openai_compatible"
	vCfg.baseURL = srv.URL + "/v1"
	vCfg.apiKey = "sk-live-mock"
	vCfg.dailyBudgetINR = 1.0
	vCfg.taskBudgetINR = 0.5

	ledger := newCostLedger("", vCfg)
	if err := ledger.CanSpendVisual(0.5); !errors.Is(err, errVisualBudgetExhausted) {
		t.Fatalf("expected per-task budget stop, got %v", err)
	}

	client := newTerraClient(vCfg)
	_, err := client.createResponse(context.Background(), "instr", []any{}, "", 128, 1280, 720)
	if !errors.Is(err, errVisualCreditsExhausted) {
		t.Fatalf("expected credits exhausted error on 402, got %v", err)
	}

	bal, err := client.FetchBalance(context.Background(), ledger)
	if err != nil || !bal.Exhausted {
		t.Fatalf("expected exhausted balance on 402: %#v err=%v", bal, err)
	}

	// Native commands still succeed when visual credits are exhausted.
	b, server := newSiriHarness(t, "")
	b.visualAICfg = vCfg
	b.terra = client
	b.costLedger = ledger
	b.siriPersonality.enabled = false
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		return commandReply{OK: true, Message: "Calculator launched."}, true, nil
	}
	nativeResp := postSiri(server, b.siriToken, `{"message":"open calculator","request_id":"native-after-402"}`)
	if nativeResp.Code != http.StatusOK {
		t.Fatalf("native command failed after credits exhausted: %d %s", nativeResp.Code, nativeResp.Body.String())
	}
}

func TestWorkflowMemoryPersistenceSanitizationAndManagement(t *testing.T) {
	dir := t.TempDir()
	store := newWorkflowStore(dir)
	saved, ok := store.SaveFromRun("Open Chrome settings tab", "chrome", []workflowStep{
		{Command: "launch_visual_app", App: "chrome"},
		{Command: "visual_action", Action: "type_text", Target: "my secret password"},
		{Command: "capture_screen"},
		{Command: "visual_action", Action: "activate_accessible_control", SelectorName: "Settings", ControlType: "ControlType.Button"},
		{Command: "visual_action", Action: "activate_accessible_control", SelectorName: "Password field", ControlType: "ControlType.Edit"},
	})
	if !ok || saved == nil {
		t.Fatal("expected workflow to be saved")
	}
	if len(saved.Steps) != 2 {
		t.Fatalf("expected only 2 sanitized steps (no type_text/capture_screen/password), got %#v", saved.Steps)
	}

	// Persistence across reload.
	reloaded := newWorkflowStore(filepath.Clean(dir))
	matched, found := reloaded.Match("open chrome settings tab")
	if !found || matched.ID != saved.ID {
		t.Fatalf("expected workflow match after reload: found=%t matched=%#v", found, matched)
	}

	// API enable/disable/delete controls.
	b := newBridge(testToken, testAPIToken, nil)
	b.workflows = reloaded
	b.dashboardEnabled = true
	b.dashboardToken = "dashboard-test-token-32-chars-ok"
	srv := httptest.NewServer(b.routes())
	defer srv.Close()

	patchReq, _ := http.NewRequest(http.MethodPatch, srv.URL+"/api/v1/workflows/"+saved.ID, strings.NewReader(`{"enabled":false}`))
	patchReq.Header.Set("Authorization", "Bearer "+b.dashboardToken)
	patchReq.Header.Set("Content-Type", "application/json")
	patchResp, err := http.DefaultClient.Do(patchReq)
	if err != nil || patchResp.StatusCode != http.StatusOK {
		t.Fatalf("PATCH workflow failed: resp=%v err=%v", patchResp, err)
	}
	if _, stillMatches := reloaded.Match("open chrome settings tab"); stillMatches {
		t.Fatal("disabled workflow must not match")
	}

	delReq, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/v1/workflows/"+saved.ID, nil)
	delReq.Header.Set("Authorization", "Bearer "+b.dashboardToken)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil || delResp.StatusCode != http.StatusOK || len(reloaded.List()) != 0 {
		t.Fatalf("DELETE workflow failed: resp=%v err=%v count=%d", delResp, err, len(reloaded.List()))
	}
}

func TestSiriAcknowledgesVisualTasksImmediatelyAndRunsAsync(t *testing.T) {
	b, server := newSiriHarness(t, "")
	vCfg := defaultVisualAIConfig()
	vCfg.provider = "openai_compatible"
	vCfg.apiKey = "sk-live-mock"
	vCfg.baseURL = "http://127.0.0.1:1/v1"
	b.visualAICfg = vCfg
	b.terra = newTerraClient(vCfg)
	b.costLedger = newCostLedger("", vCfg)

	start := time.Now()
	resp := postSiri(server, b.siriToken, `{"message":"look at my screen and read the error","request_id":"siri-visual-1"}`)
	elapsed := time.Since(start)
	var result siriResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if resp.Code != http.StatusOK || !result.OK || result.Model != "hybrid-router" || elapsed > time.Second {
		t.Fatalf("expected immediate async ack: status=%d elapsed=%v result=%#v", resp.Code, elapsed, result)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		tasks := b.visualTasks.listAll()
		if len(tasks) == 1 && tasks[0].Provider == "aicredits" && tasks[0].Status == "failed" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("async visual task did not execute in background: %#v", b.visualTasks.listAll())
}

func TestDashboardAuthIsolationAndNoSecretExposure(t *testing.T) {
	t.Setenv("DASHBOARD_ENABLED", "true")
	t.Setenv("DASHBOARD_TOKEN", testAPIToken) // intentionally colliding -> must fail!
	if _, err := loadDashboardConfig(testToken, testAPIToken, "siri-test-token-with-32-characters"); err == nil {
		t.Fatal("DASHBOARD_TOKEN colliding with BRIDGE_API_TOKEN must be rejected")
	}

	dashToken := "dashboard-only-secret-token-12345"
	b := newBridge(testToken, testAPIToken, nil)
	b.dashboardEnabled = true
	b.dashboardToken = dashToken
	vCfg := defaultVisualAIConfig()
	vCfg.apiKey = "sk-live-super-secret-do-not-leak"
	b.visualAICfg = vCfg
	b.costLedger = newCostLedger("", vCfg)
	b.costLedger.SetBalance(123.45, false, time.Now())

	srv := httptest.NewServer(b.routes())
	defer srv.Close()

	// Reject API token on dashboard overview.
	badReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/dashboard/overview", nil)
	badReq.Header.Set("Authorization", "Bearer "+testAPIToken)
	badResp, err := http.DefaultClient.Do(badReq)
	if err != nil || badResp.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for non-dashboard token, got %v err=%v", badResp, err)
	}

	// Accept dashboard token and never expose API keys.
	okReq, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/dashboard/overview", nil)
	okReq.Header.Set("Authorization", "Bearer "+dashToken)
	okResp, err := http.DefaultClient.Do(okReq)
	if err != nil || okResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for dashboard overview, got %v err=%v", okResp, err)
	}
	var raw map[string]any
	if err := json.NewDecoder(okResp.Body).Decode(&raw); err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(raw)
	if strings.Contains(string(encoded), "sk-live-super-secret-do-not-leak") {
		t.Fatal("dashboard leaked VISUAL_AI_API_KEY")
	}
	if !strings.Contains(string(encoded), "123.45") {
		t.Fatalf("dashboard missing balance: %s", string(encoded))
	}
}
