package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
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
	var calculatorReads atomic.Int32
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
	b.aiExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		if cmd.Command == "calculator_read_display" {
			calculatorReads.Add(1)
		}
		return commandReply{OK: true, Message: "Action completed."}, true, nil
	}

	for i, msg := range []string{"open calculator", "bluetooth status", "set volume to 50%", "Read Calculator", "Tell me the number displayed in Calculator", "Observe Calculator without clicking anything"} {
		body, _ := json.Marshal(map[string]string{"message": msg, "request_id": fmt.Sprintf("native-%d", i)})
		resp := postSiri(server, b.siriToken, string(body))
		if resp.Code != http.StatusOK {
			t.Fatalf("%q status=%d body=%s", msg, resp.Code, resp.Body.String())
		}
	}
	if geminiCalls.Load() != 0 || terraCalls.Load() != 0 || calculatorReads.Load() != 3 {
		t.Fatalf("native commands called AI or missed Calculator reads: gemini=%d terra=%d reads=%d", geminiCalls.Load(), terraCalls.Load(), calculatorReads.Load())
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

func TestTaskClassifierSeparatesNativeCalculatorGeminiBrowserAndVisual(t *testing.T) {
	vCfg := defaultVisualAIConfig()
	cases := []struct {
		msg  string
		want taskKind
	}{
		{"open calculator", taskKindNativeCommand},
		{"set volume to 50%", taskKindNativeCommand},
		{"run routine gaming", taskKindNativeRoutine},
		{"open calculator and calculate 245 * 18", taskKindCalculator},
		{"calculate 150 + 75 on calculator", taskKindCalculator},
		{"Read Calculator", taskKindNativeCommand},
		{"Tell me the number displayed in Calculator", taskKindNativeCommand},
		{"Observe Calculator without clicking anything", taskKindNativeCommand},
		{"Explain DNS in one sentence.", taskKindGeminiReasoning},
		{"open Netflix and select profile Ami", taskKindComplexBrowser},
		{"go to youtube.com and search for lo-fi", taskKindComplexBrowser},
		{"look at my screen and read the error", taskKindVisualAutopilot},
		{"open settings and click the privacy button", taskKindVisualAutopilot},
	}
	for _, msg := range []string{"Read Calculator", "Tell me the number displayed in Calculator", "Observe Calculator without clicking anything"} {
		got := classifyTask(msg, vCfg)
		if !got.HasNativeCall || got.NativeCall.Name != "calculator_read_display" {
			t.Fatalf("read-only Calculator request was not routed natively: %q => %#v", msg, got)
		}
	}
	for _, tc := range cases {
		got := classifyTask(tc.msg, vCfg)
		if got.Kind != tc.want {
			t.Fatalf("%q: classified as %q, want %q", tc.msg, got.Kind, tc.want)
		}
	}
	calc := classifyTask("open calculator and calculate 245 × 18", vCfg)
	if !calc.HasNativeCall || calc.NativeCall.Name != "calculator_action" || calc.Expression != "245 * 18" {
		t.Fatalf("unexpected calculator classification: %#v", calc)
	}
	if calc.Deadline != calculatorDeadline {
		t.Fatalf("expected calculator deadline %v, got %v", calculatorDeadline, calc.Deadline)
	}
	ext := classifyTask("extended visual autopilot check on my screen", vCfg)
	if ext.Deadline != maxVisualTaskTimeout {
		t.Fatalf("expected extended visual timeout %v, got %v", maxVisualTaskTimeout, ext.Deadline)
	}
}

func TestCompiledPlanUsesProviderNeutralDependenciesAndBoundedObservation(t *testing.T) {
	c := classifyTask("open Netflix and select profile Ami", defaultVisualAIConfig())
	plan := compileExecutionPlan("open Netflix and select profile Ami", c, "azure")
	if plan.Source != "deterministic_classifier" || plan.ObservationMode != "on_demand" || plan.CompletionCriteria == "" {
		t.Fatalf("plan metadata missing or unsafe: %#v", plan)
	}
	if len(plan.Steps) != 4 || plan.Steps[0].PreferredProvider != "native" || plan.Steps[1].PreferredProvider != "semantic_browser" || plan.Steps[2].PreferredProvider != "azure" {
		t.Fatalf("unexpected per-step routing: %#v", plan.Steps)
	}
	if len(plan.Steps[2].DependsOn) != 1 || plan.Steps[2].DependsOn[0] != "navigate" || plan.Steps[3].DependsOn[0] != "interact" {
		t.Fatalf("dependency graph not preserved: %#v", plan.Steps)
	}
	if plan.Steps[2].RetryPolicy == "" || plan.Steps[2].TimeoutSeconds <= 0 || plan.Steps[2].Permission == "" {
		t.Fatalf("step safety metadata missing: %#v", plan.Steps[2])
	}
}

func TestVisualTaskSnapshotCopiesPlanState(t *testing.T) {
	task := &visualTask{status: visualTaskStatus{}}
	plan := compileExecutionPlan("look at my screen", classifyTask("look at my screen", defaultVisualAIConfig()), "azure")
	task.setPlan(plan, time.Now())
	snapshot := task.snapshot()
	if snapshot.Plan == nil || len(snapshot.Plan.Steps) == 0 {
		t.Fatal("task snapshot omitted the execution plan")
	}
	snapshot.Plan.Steps[0].Goal = "mutated snapshot"
	if task.snapshot().Plan.Steps[0].Goal == "mutated snapshot" {
		t.Fatal("caller mutation leaked into the task's plan state")
	}
}

func TestProviderFailureWritesUsefulSanitizedDiagnostics(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Request-Id", "req-diagnostic-1")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"code":"rate_limit_exceeded","message":"retry later token=sk-secret-diagnostic"}}`))
	}))
	defer srv.Close()
	vCfg := defaultVisualAIConfig()
	vCfg.provider, vCfg.baseURL, vCfg.apiKey = "openai_compatible", srv.URL+"/v1", "secret-authorization-key"
	vCfg.useComputerTool = false
	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg, b.terra = vCfg, newTerraClient(vCfg)
	logPath := filepath.Join(t.TempDir(), "visual.jsonl")
	logger, err := newJSONLineLogger(logPath, 1<<20, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer logger.close()
	b.logger = logger
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "provider-diagnostic", "inspect screen", time.Now())
	_, _, runErr := b.runTerraVisualLoop(context.Background(), task, &taskCheckpoint{}, b.terra)
	if runErr == nil || !strings.Contains(sanitizeVisualTaskFailure(runErr), "rate_limit_exceeded") || !strings.Contains(sanitizeVisualTaskFailure(runErr), "retry later") {
		t.Fatalf("provider reason was hidden: %v / %s", runErr, sanitizeVisualTaskFailure(runErr))
	}
	data, readErr := os.ReadFile(logPath)
	if readErr != nil {
		t.Fatal(readErr)
	}
	logged := string(data)
	for _, want := range []string{`"task_id":"` + task.snapshot().TaskID + `"`, `"provider_request_id":"req-diagnostic-1"`, `"provider_http_status":429`, `"provider_error_code":"rate_limit_exceeded"`, `"error_stage":"http_response"`, `"inference_turn":1`, `"retry_count":0`, "retry later"} {
		if !strings.Contains(logged, want) {
			t.Fatalf("diagnostic missing %q: %s", want, logged)
		}
	}
	if strings.Contains(logged, "sk-secret-diagnostic") || strings.Contains(logged, "secret-authorization-key") {
		t.Fatalf("diagnostic leaked a credential: %s", logged)
	}
}

func TestAsyncTaskSurvivesSiriHTTPRequestCancellationAndReturnsTaskID(t *testing.T) {
	taskDone := make(chan struct{}, 1)
	b, _ := newSiriHarness(t, "")
	vCfg := defaultVisualAIConfig()
	vCfg.provider = "openai_compatible"
	vCfg.apiKey = "sk-live-mock"
	vCfg.baseURL = "http://127.0.0.1:1/v1"
	b.visualAICfg = vCfg
	b.terra = newTerraClient(vCfg)
	b.costLedger = newCostLedger("", vCfg)
	var visualStartCalled atomic.Bool
	b.visualExecutor = func(ctx context.Context, _ string, cmd command) (commandReply, bool, error) {
		if cmd.Command == "visual_task_start" {
			visualStartCalled.Store(true)
		}
		if cmd.Command == "browser_dom_action" {
			time.Sleep(120 * time.Millisecond)
			if err := ctx.Err(); err != nil {
				t.Errorf("background browser task inherited cancelled Siri request context: %v", err)
			}
			select {
			case taskDone <- struct{}{}:
			default:
			}
			return commandReply{OK: false, ErrorCode: "extension_disconnected", Message: "Stopped cleanly."}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}

	reqCtx, cancel := context.WithCancel(context.Background())
	res := b.runSiri(reqCtx, "open Netflix and select profile Ami")
	cancel() // Simulate Siri shortcut disconnecting immediately after acknowledgement.

	if !res.OK || res.Model != "hybrid-router" || res.TaskID == "" {
		t.Fatalf("expected immediate async ack with task_id, got %#v", res)
	}
	select {
	case <-taskDone:
	case <-time.After(2 * time.Second):
		t.Fatal("background task did not survive Siri HTTP context cancellation")
	}
	if visualStartCalled.Load() {
		t.Fatal("browser task must not call visual_task_start")
	}
}

func TestComplexBrowserWorkflowRoutesToTerraContinuesAndSavesMemory(t *testing.T) {
	var terraCalls atomic.Int32
	terraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		terraCalls.Add(1)
		http.Error(w, "Terra must not be called for deterministic Netflix browser workflow", http.StatusInternalServerError)
	}))
	defer terraSrv.Close()

	vCfg := defaultVisualAIConfig()
	vCfg.provider = "openai_compatible"
	vCfg.baseURL = terraSrv.URL + "/v1"
	vCfg.apiKey = "sk-live-mock"
	vCfg.useComputerTool = false

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = vCfg
	b.terra = newTerraClient(vCfg)
	b.costLedger = newCostLedger("", vCfg)
	b.workflows = newWorkflowStore(t.TempDir())
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Command {
		case "visual_task_start", "capture_screen", "list_windows":
			t.Fatalf("browser workflow entered desktop visual loop with %s", cmd.Command)
			return commandReply{}, true, nil
		case "browser_dom_action":
			if cmd.Operation == "list_tabs" {
				return commandReply{OK: true, Data: mustMarshal(map[string]any{"execution_backend": "expaibr_dom", "tabs": []map[string]any{}})}, true, nil
			}
			if cmd.Operation == "find_elements" {
				return commandReply{OK: true, Data: json.RawMessage(`[{"name":"Ami","role":"ControlType.Button","enabled":true}]`)}, true, nil
			}
			return commandReply{OK: true, Message: "Completed " + cmd.Operation, Data: json.RawMessage(`{"execution_backend":"expaibr_dom"}`)}, true, nil
		default:
			return commandReply{OK: true, Message: "ok"}, true, nil
		}
	}

	task1, _, _ := b.visualTasks.create("owner", testDeviceID, "nf-1", "open Netflix and select profile Ami", time.Now())
	b.runVisualTask(task1)
	st1 := task1.snapshot()
	if st1.Status != "completed" || st1.ExecutionBackend != "expaibr_dom" || terraCalls.Load() != 0 || st1.WorkflowID == "" {
		t.Fatalf("first Netflix task unexpected: status=%q backend=%q terraCalls=%d wf=%q err=%q", st1.Status, st1.ExecutionBackend, terraCalls.Load(), st1.WorkflowID, st1.Error)
	}

	// Second run replays the saved semantic workflow via EXPaiBr with ZERO AI calls!
	task2, _, _ := b.visualTasks.create("owner", testDeviceID, "nf-2", "open Netflix and select profile Ami", time.Now())
	b.runVisualTask(task2)
	st2 := task2.snapshot()
	if st2.Status != "completed" || st2.Model != "workflow-memory" || terraCalls.Load() != 0 {
		t.Fatalf("expected workflow memory replay with 0 Terra calls: status=%q model=%q terraCalls=%d",
			st2.Status, st2.Model, terraCalls.Load())
	}
}

func TestStatelessTerraReplaysCallsReasoningAndBrowserObservationForThreeTurns(t *testing.T) {
	var terraCalls atomic.Int32
	var sawBrowserObservation atomic.Bool
	var sawReasoning atomic.Bool
	var sawOriginalObjective atomic.Bool
	terraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Store    bool              `json:"store"`
			Previous string            `json:"previous_response_id"`
			Input    []json.RawMessage `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		if req.Store || req.Previous != "" {
			t.Errorf("stateless request used server state: store=%t previous=%q", req.Store, req.Previous)
		}
		flat := string(mustMarshal(req.Input))
		if err := validateStatelessToolTranscript(req.Input); err != nil {
			t.Errorf("fake provider rejected continuation: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		if strings.Contains(flat, "Objective: inspect the page and calculate 2 + 2") {
			sawOriginalObjective.Store(true)
		}
		n := terraCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch n {
		case 1:
			_, _ = w.Write([]byte(`{"output":[{"type":"reasoning","id":"rs_1","encrypted_content":"opaque-reasoning-context"},{"type":"function_call","id":"fc_1","call_id":"browser-1","name":"browser_dom_action","arguments":"{\"operation\":\"read_visible_text\"}"}]}`))
		case 2:
			if !strings.Contains(flat, `"call_id":"browser-1"`) || !strings.Contains(flat, `"type":"function_call"`) || !strings.Contains(flat, "opaque-reasoning-context") {
				t.Errorf("turn 2 omitted assistant call or reasoning context: %s", flat)
			}
			if strings.Contains(flat, "opaque-reasoning-context") {
				sawReasoning.Store(true)
			}
			if strings.Contains(flat, "visible_text") && strings.Contains(flat, "Visible page content") &&
				strings.Contains(flat, "page_url") && strings.Contains(flat, "https://example.test/path") &&
				strings.Contains(flat, "Continue") && strings.Contains(flat, "ControlType.Button") &&
				!strings.Contains(flat, "private=1") {
				sawBrowserObservation.Store(true)
			}
			_, _ = w.Write([]byte(`{"output":[{"type":"function_call","id":"fc_2","call_id":"calc-2","name":"calculator_action","arguments":"{\"expression\":\"2 + 2\"}"}]}`))
		case 3:
			if !strings.Contains(flat, `"call_id":"calc-2"`) {
				t.Errorf("turn 3 omitted calculator call: %s", flat)
			}
			_, _ = w.Write([]byte(`{"output":[{"type":"message","content":[{"type":"output_text","text":"The page was read and Calculator showed 4."}]}]}`))
		default:
			t.Errorf("unexpected inference turn %d", n)
		}
	}))
	defer terraSrv.Close()

	vCfg := defaultVisualAIConfig()
	vCfg.provider, vCfg.baseURL, vCfg.apiKey = "openai_compatible", terraSrv.URL+"/v1", "mock-key"
	vCfg.storeResponses, vCfg.useComputerTool = false, false
	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg, b.terra = vCfg, newTerraClient(vCfg)
	b.aiConfig = defaultAIConfig()
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Command {
		case "browser_dom_action":
			return commandReply{OK: true, Message: "Read visible page text.", Data: json.RawMessage(`{"success":true,"page_title":"Example","page_url":"https://example.test/path?private=1","navigation_status":"Read visible page text.","visible_text":"Visible page content","elements":[{"name":"Continue","role":"ControlType.Button","enabled":true}]}`)}, true, nil
		case "calculator_action":
			return commandReply{OK: true, Message: "2 + 2 = 4", Data: json.RawMessage(`{"result":"4","verified":true}`)}, true, nil
		default:
			return commandReply{OK: true, Message: "ok"}, true, nil
		}
	}
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "stateless-3turn", "inspect the page and calculate 2 + 2", time.Now())
	checkpoint := &taskCheckpoint{}
	run, _, err := b.runTerraVisualLoop(context.Background(), task, checkpoint, b.terra)
	if err != nil || run.reply != "The page was read and Calculator showed 4." || terraCalls.Load() != 3 ||
		!sawBrowserObservation.Load() || !sawReasoning.Load() || !sawOriginalObjective.Load() {
		t.Fatalf("stateless continuation failed: calls=%d browser=%t reasoning=%t objective=%t run=%#v err=%v",
			terraCalls.Load(), sawBrowserObservation.Load(), sawReasoning.Load(), sawOriginalObjective.Load(), run, err)
	}
}

func TestInterruptedTerraBatchClosesOutstandingCallsWithoutExecutingThem(t *testing.T) {
	var terraCalls atomic.Int32
	var secondExecuted atomic.Bool
	terraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []json.RawMessage `json:"input"`
			Store bool              `json:"store"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		flat := string(mustMarshal(req.Input))
		n := terraCalls.Add(1)
		if n > 1 {
			if err := validateStatelessToolTranscript(req.Input); err != nil {
				t.Errorf("fake provider rejected interrupted continuation: %v", err)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
		}
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(`{"output":[{"type":"function_call","id":"fc_a","call_id":"failed-read","name":"browser_dom_action","arguments":"{\"operation\":\"read_visible_text\"}"},{"type":"function_call","id":"fc_b","call_id":"must-not-click","name":"browser_dom_action","arguments":"{\"operation\":\"click_element\",\"target\":\"Pay\"}"}]}`))
			return
		}
		if !strings.Contains(flat, `"call_id":"failed-read"`) || !strings.Contains(flat, `"call_id":"must-not-click"`) || !strings.Contains(flat, `not_executed`) {
			t.Errorf("interrupted batch context was incomplete: %s", flat)
		}
		_, _ = w.Write([]byte(`{"output":[{"type":"message","content":[{"type":"output_text","text":"Stopped after the read failed."}]}]}`))
	}))
	defer terraSrv.Close()
	vCfg := defaultVisualAIConfig()
	vCfg.provider, vCfg.baseURL, vCfg.apiKey = "openai_compatible", terraSrv.URL+"/v1", "mock-key"
	vCfg.storeResponses = false
	vCfg.useComputerTool = false
	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg, b.terra = vCfg, newTerraClient(vCfg)
	b.aiConfig = defaultAIConfig()
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		if cmd.Command == "browser_dom_action" && cmd.Operation == "click_element" {
			secondExecuted.Store(true)
		}
		return commandReply{OK: false, Message: "Read failed.", ErrorCode: "observation_failed"}, true, nil
	}
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "interrupted-batch", "read then maybe act", time.Now())
	run, _, err := b.runTerraVisualLoop(context.Background(), task, &taskCheckpoint{}, b.terra)
	if err == nil || run.reply != "" || terraCalls.Load() != 2 || secondExecuted.Load() {
		t.Fatalf("unsafe interrupted batch handling: calls=%d secondExecuted=%t run=%#v err=%v", terraCalls.Load(), secondExecuted.Load(), run, err)
	}
}

func TestTerraPointerBatchRefreshesAuthorizedFrameBeforeReplanning(t *testing.T) {
	var providerCalls atomic.Int32
	var observedFreshFrame atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Input []json.RawMessage `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		call := providerCalls.Add(1)
		inputText := string(mustMarshal(request.Input))
		w.Header().Set("Content-Type", "application/json")
		switch call {
		case 1:
			_, _ = w.Write([]byte(`{"output":[{"type":"function_call","id":"f1","call_id":"observe-1","name":"capture_screen","arguments":"{\"target\":\"window\",\"window_title\":\"Calculator\"}"}]}`))
		case 2:
			_, _ = w.Write([]byte(`{"output":[{"type":"function_call","id":"f2","call_id":"click-1","name":"click_at","arguments":"{\"x\":10,\"y\":20}"},{"type":"function_call","id":"f3","call_id":"click-2","name":"click_at","arguments":"{\"x\":30,\"y\":40}"}]}`))
		case 3:
			if !strings.Contains(inputText, "capture_id=capture-2") || !strings.Contains(inputText, "input_image") {
				t.Errorf("replanning omitted fresh frame geometry/image: %s", inputText)
			}
			observedFreshFrame.Store(true)
			_, _ = w.Write([]byte(`{"output":[{"type":"function_call","id":"f4","call_id":"corrected-click","name":"click_at","arguments":"{\"x\":40,\"y\":50}"}]}`))
		case 4:
			_, _ = w.Write([]byte(`{"output":[{"type":"message","content":[{"type":"output_text","text":"Calculator is ready."}]}]}`))
		default:
			t.Errorf("unexpected provider call %d", call)
			http.Error(w, "unexpected call", http.StatusInternalServerError)
		}
	}))
	defer server.Close()

	cfg := defaultVisualAIConfig()
	cfg.provider, cfg.baseURL, cfg.apiKey = "openai_compatible", server.URL, "test-key"
	cfg.storeResponses, cfg.useComputerTool = false, false
	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg, b.terra, b.aiConfig = cfg, newTerraClient(cfg), defaultAIConfig()
	var captures atomic.Int32
	var pointerCoordinates []string
	b.visualExecutor = func(_ context.Context, _ string, requested command) (commandReply, bool, error) {
		switch requested.Command {
		case "capture_screen":
			if requested.Action != "window" || requested.WindowTitle != "Calculator" {
				t.Errorf("refreshed screenshot escaped the authorized target: %#v", requested)
			}
			id := captures.Add(1)
			image, _ := json.Marshal(visualScreenData{
				MimeType: "image/jpeg", ImageBase64: "/9j/2Q==", CaptureID: fmt.Sprintf("capture-%d", id),
				ImageWidth: 800, ImageHeight: 450, OriginalWidth: 800, OriginalHeight: 450,
				ScreenWidth: 800, ScreenHeight: 450, CropWidth: 800, CropHeight: 450, WindowTitle: "Calculator",
			})
			return commandReply{OK: true, Message: "Screenshot captured.", Data: image}, true, nil
		case "visual_action":
			if requested.Action != "click" {
				t.Errorf("unexpected action: %#v", requested)
			}
			pointerCoordinates = append(pointerCoordinates, fmt.Sprintf("%d,%d", requested.X, requested.Y))
			return commandReply{OK: true, Message: "Click completed."}, true, nil
		default:
			t.Errorf("unexpected native command: %#v", requested)
			return commandReply{OK: true, Message: "ok"}, true, nil
		}
	}
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "fresh-frame-batch", "Use Calculator safely.", time.Now())
	checkpoint := &taskCheckpoint{}
	run, _, err := b.runTerraVisualLoop(context.Background(), task, checkpoint, b.terra)
	if err != nil || run.reply != "Calculator is ready." || providerCalls.Load() != 4 || captures.Load() != 3 ||
		!observedFreshFrame.Load() || strings.Join(pointerCoordinates, ";") != "10,20;40,50" {
		t.Fatalf("dependent pointer calls were not refreshed and replanned: calls=%d captures=%d coords=%v run=%#v err=%v",
			providerCalls.Load(), captures.Load(), pointerCoordinates, run, err)
	}
}

func TestTerraInvalidCoordinateCanBeCorrectedWithoutDuplicateBlock(t *testing.T) {
	var providerCalls atomic.Int32
	var correctionReceived atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Input []json.RawMessage `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		call := providerCalls.Add(1)
		inputText := string(mustMarshal(request.Input))
		w.Header().Set("Content-Type", "application/json")
		switch call {
		case 1:
			_, _ = w.Write([]byte(`{"output":[{"type":"function_call","id":"f1","call_id":"observe","name":"capture_screen","arguments":"{\"target\":\"window\",\"window_title\":\"Calculator\"}"}]}`))
		case 2:
			_, _ = w.Write([]byte(`{"output":[{"type":"function_call","id":"f2","call_id":"bad-click","name":"click_at","arguments":"{\"x\":900,\"y\":30}"}]}`))
		case 3:
			if !strings.Contains(inputText, "invalid_coordinates_pre_dispatch") || !strings.Contains(inputText, "capture-1") || !strings.Contains(inputText, "image_width") {
				t.Errorf("coordinate rejection omitted current screenshot context: %s", inputText)
			}
			correctionReceived.Store(true)
			_, _ = w.Write([]byte(`{"output":[{"type":"function_call","id":"f3","call_id":"corrected-click","name":"click_at","arguments":"{\"x\":400,\"y\":30}"}]}`))
		case 4:
			_, _ = w.Write([]byte(`{"output":[{"type":"message","content":[{"type":"output_text","text":"Corrected click completed."}]}]}`))
		default:
			t.Errorf("unexpected provider call %d", call)
			http.Error(w, "unexpected call", http.StatusInternalServerError)
		}
	}))
	defer server.Close()
	cfg := defaultVisualAIConfig()
	cfg.provider, cfg.baseURL, cfg.apiKey = "openai_compatible", server.URL, "test-key"
	cfg.storeResponses, cfg.useComputerTool = false, false
	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg, b.terra, b.aiConfig = cfg, newTerraClient(cfg), defaultAIConfig()
	var clicks atomic.Int32
	b.visualExecutor = func(_ context.Context, _ string, requested command) (commandReply, bool, error) {
		if requested.Command == "capture_screen" {
			image, _ := json.Marshal(visualScreenData{MimeType: "image/jpeg", ImageBase64: "/9j/2Q==", CaptureID: "capture-1", ImageWidth: 800, ImageHeight: 450, ScreenWidth: 800, ScreenHeight: 450, CropWidth: 800, CropHeight: 450, WindowTitle: "Calculator"})
			return commandReply{OK: true, Message: "Screenshot captured.", Data: image}, true, nil
		}
		if requested.Command == "visual_action" && requested.Action == "click" {
			clicks.Add(1)
			if requested.X != 400 || requested.Y != 30 {
				t.Errorf("out-of-bounds prediction reached Windows: %#v", requested)
			}
			return commandReply{OK: true, Message: "Corrected click completed."}, true, nil
		}
		t.Errorf("unexpected command: %#v", requested)
		return commandReply{OK: false}, true, nil
	}
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "corrected-frame-action", "Click Calculator.", time.Now())
	run, _, err := b.runTerraVisualLoop(context.Background(), task, &taskCheckpoint{}, b.terra)
	if err != nil || run.reply != "Corrected click completed." || !correctionReceived.Load() || clicks.Load() != 1 || providerCalls.Load() != 4 {
		t.Fatalf("corrected click was blocked or bad click dispatched: calls=%d clicks=%d run=%#v err=%v", providerCalls.Load(), clicks.Load(), run, err)
	}
}

func TestTerraIncludesInitialAuthorizedObservationWithoutScreenshotOnlyTurn(t *testing.T) {
	var providerCalls atomic.Int32
	var sawImage atomic.Bool
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Input []json.RawMessage `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&request)
		if providerCalls.Add(1) != 1 {
			t.Errorf("expected one inference call, got more")
		}
		if strings.Contains(string(mustMarshal(request.Input)), "capture_id=known-frame") && strings.Contains(string(mustMarshal(request.Input)), "input_image") {
			sawImage.Store(true)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"output":[{"type":"message","content":[{"type":"output_text","text":"The Calculator is ready."}]}]}`))
	}))
	defer server.Close()
	cfg := defaultVisualAIConfig()
	cfg.provider, cfg.baseURL, cfg.apiKey = "openai_compatible", server.URL, "test-key"
	cfg.storeResponses, cfg.useComputerTool = false, false
	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg, b.terra, b.aiConfig = cfg, newTerraClient(cfg), defaultAIConfig()
	var captures atomic.Int32
	b.visualExecutor = func(_ context.Context, _ string, requested command) (commandReply, bool, error) {
		if requested.Command != "capture_screen" || requested.Action != "window" || requested.WindowTitle != "Calculator" {
			t.Errorf("initial observation did not target known authorized window: %#v", requested)
		}
		captures.Add(1)
		image, _ := json.Marshal(visualScreenData{MimeType: "image/jpeg", ImageBase64: "/9j/2Q==", CaptureID: "known-frame", ImageWidth: 800, ImageHeight: 450, ScreenWidth: 800, ScreenHeight: 450, CropWidth: 800, CropHeight: 450, WindowTitle: "Calculator"})
		return commandReply{OK: true, Message: "Screenshot captured.", Data: image}, true, nil
	}
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "known-initial-frame", "Inspect Calculator.", time.Now())
	run, _, err := b.runTerraVisualLoop(context.Background(), task, &taskCheckpoint{CurrentWindow: "Calculator"}, b.terra)
	if err != nil || run.reply != "The Calculator is ready." || captures.Load() != 1 || providerCalls.Load() != 1 || !sawImage.Load() {
		t.Fatalf("known target observation required an avoidable screenshot turn: captures=%d calls=%d run=%#v err=%v", captures.Load(), providerCalls.Load(), run, err)
	}
}

func TestTerraStatelessContextKeepsOnlyLatestCheckpoint(t *testing.T) {
	input := []any{
		map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_text", "text": "Objective: calculate safely"}}},
		map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_text", "text": "Checkpoint: {\"verified\":\"first\"}"}}},
		json.RawMessage(`{"type":"function_call","call_id":"click-1"}`),
		map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_text", "text": "Checkpoint: {\"verified\":\"latest\"}"}}},
	}
	compacted := compactTerraCheckpointMessages(input)
	encoded := string(mustMarshal(compacted))
	if strings.Contains(encoded, `"verified\":\"first\"`) || !strings.Contains(encoded, `"verified\":\"latest\"`) ||
		!strings.Contains(encoded, `"call_id":"click-1"`) || !strings.Contains(encoded, "Objective: calculate safely") {
		t.Fatalf("stateless continuation lost required state or repeated checkpoints: %s", encoded)
	}
}

func validateStatelessToolTranscript(items []json.RawMessage) error {
	calls := make(map[string]int)
	outputs := make(map[string]int)
	for _, raw := range items {
		var item struct {
			Type   string `json:"type"`
			CallID string `json:"call_id"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			return err
		}
		switch item.Type {
		case "function_call":
			if item.CallID == "" {
				return errors.New("function call missing call_id")
			}
			calls[item.CallID]++
		case "function_call_output":
			if item.CallID == "" {
				return errors.New("function output missing call_id")
			}
			outputs[item.CallID]++
		}
	}
	for id, count := range calls {
		if count != 1 || outputs[id] != 1 {
			return fmt.Errorf("call %s has %d call items and %d outputs", id, count, outputs[id])
		}
	}
	for id := range outputs {
		if calls[id] != 1 {
			return fmt.Errorf("orphaned output %s", id)
		}
	}
	return nil
}

func TestFailedActionsDoNotRepeatOrProduceFalseSuccess(t *testing.T) {
	var terraCalls atomic.Int32
	terraSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			http.NotFound(w, r)
			return
		}
		n := terraCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(`{
				"id":"resp_f_1",
				"output":[{"type":"function_call","call_id":"c1","name":"browser_dom_action","arguments":"{\"operation\":\"click_element\",\"target\":\"MissingBtn\"}"}]
			}`))
			return
		}
		_, _ = w.Write([]byte(`{
			"id":"resp_f_2",
			"output":[{"type":"function_call","call_id":"c2","name":"browser_dom_action","arguments":"{\"operation\":\"click_element\",\"target\":\"MissingBtn\"}"}]
		}`))
	}))
	defer terraSrv.Close()

	vCfg := defaultVisualAIConfig()
	vCfg.provider = "openai_compatible"
	vCfg.baseURL = terraSrv.URL + "/v1"
	vCfg.apiKey = "sk-live-mock"
	vCfg.useComputerTool = false

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = vCfg
	b.terra = newTerraClient(vCfg)
	b.costLedger = newCostLedger("", vCfg)
	var clickAttempts atomic.Int32
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		if cmd.Command == "browser_dom_action" && cmd.Operation == "click_element" {
			clickAttempts.Add(1)
			return commandReply{OK: false, ErrorCode: "dom_element_not_found", Message: "MissingBtn not found"}, true, nil
		}
		if cmd.Command == "browser_dom_action" && cmd.Operation == "list_tabs" {
			return commandReply{OK: true, Data: mustMarshal(map[string]any{"tabs": []map[string]any{}})}, true, nil
		}
		return commandReply{OK: true, Message: "ok"}, true, nil
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "fail-1", "open Netflix and click MissingBtn", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	// Because navigate succeeded before click_element failed, status must be partially_completed (never false completed!)
	// and must not repeatedly retry the failed click or waste paid Terra inference calls.
	if st.Status != "partially_completed" {
		t.Fatalf("expected partially_completed after partial progress + failed click, got %q (%q)", st.Status, st.Progress)
	}
	if clickAttempts.Load() != 1 || terraCalls.Load() != 0 {
		t.Fatalf("expected 1 click attempt and 0 Terra calls, got clicks=%d terra=%d", clickAttempts.Load(), terraCalls.Load())
	}
}

func TestDashboardShowsProgressStepsElapsedTimeAndAllowsCancel(t *testing.T) {
	dashToken := "dashboard-only-secret-token-67890"
	b := newBridge(testToken, testAPIToken, nil)
	b.dashboardEnabled = true
	b.dashboardToken = dashToken

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "dash-t1", "open Netflix and select profile Ami", time.Now())
	task.setCheckpoint(&taskCheckpoint{
		CompletedSteps: []string{"browser_dom_action:navigate"},
		RemainingSteps: []string{"select_profile", "verify_completion"},
	}, time.Now())

	srv := httptest.NewServer(b.routes())
	defer srv.Close()

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/v1/dashboard/overview", nil)
	req.Header.Set("Authorization", "Bearer "+dashToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("overview failed: %v %v", resp, err)
	}
	var payload map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(payload)
	if !strings.Contains(string(raw), "elapsed_ms") || !strings.Contains(string(raw), "select_profile") {
		t.Fatalf("dashboard overview missing elapsed_ms/remaining_steps: %s", string(raw))
	}

	// Cancel via dashboard token.
	delReq, _ := http.NewRequest(http.MethodDelete, srv.URL+"/api/v1/tasks/"+task.snapshot().TaskID, nil)
	delReq.Header.Set("Authorization", "Bearer "+dashToken)
	delResp, err := http.DefaultClient.Do(delReq)
	if err != nil || delResp.StatusCode != http.StatusAccepted {
		t.Fatalf("dashboard cancel failed: %v %v", delResp, err)
	}
}
