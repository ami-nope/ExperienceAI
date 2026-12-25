package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func boolPtr(v bool) *bool { return &v }

func TestBrowserNativeRouteAvoidsDesktopVisualAndCaptures(t *testing.T) {
	var sawVisualStart, sawListWindows, sawCapture atomic.Bool
	b := newBridge(testToken, testAPIToken, nil)
	b.workflows = newWorkflowStore(t.TempDir())
	logPath := filepath.Join(t.TempDir(), "browser.jsonl")
	logger, err := newJSONLineLogger(logPath, 1<<20, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer logger.close()
	b.logger = logger

	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Command {
		case "visual_task_start":
			sawVisualStart.Store(true)
			return commandReply{OK: false, Message: "must not call visual_task_start"}, true, nil
		case "list_windows":
			sawListWindows.Store(true)
			return commandReply{OK: false, Message: "must not list windows"}, true, nil
		case "capture_screen":
			sawCapture.Store(true)
			return commandReply{OK: false, Message: "must not capture screenshots"}, true, nil
		case "browser_dom_action":
			switch cmd.Operation {
			case "list_tabs":
				return commandReply{OK: true, Message: "1 tab", Data: mustMarshal(map[string]any{
					"execution_backend": "expaibr_dom", "extension_connected": true, "browser_authorized": true,
					"tab_id": 7, "transport_ms": 3, "dom_execution_ms": 2,
					"tabs": []map[string]any{{"id": 7, "title": "Netflix", "origin": "https://www.netflix.com", "active": true}},
				})}, true, nil
			case "select_profile":
				return commandReply{OK: true, Message: "Selected profile AMIYA", Data: mustMarshal(map[string]any{
					"execution_backend": "expaibr_dom", "extension_connected": true, "browser_authorized": true,
					"tab_id": 7, "transport_ms": 4, "dom_execution_ms": 18, "page_wait_ms": 120, "verification_ms": 6,
				})}, true, nil
			case "search":
				return commandReply{OK: true, Message: "Searched Breaking Bad", Data: mustMarshal(map[string]any{
					"execution_backend": "expaibr_dom", "extension_connected": true, "browser_authorized": true,
					"tab_id": 7, "transport_ms": 4, "dom_execution_ms": 20, "page_wait_ms": 180,
					"elements": []map[string]any{{"name": "Breaking Bad", "role": "link", "enabled": true}},
				})}, true, nil
			case "click_element":
				return commandReply{OK: true, Message: "Opened Breaking Bad", Data: mustMarshal(map[string]any{
					"execution_backend": "expaibr_dom", "extension_connected": true, "browser_authorized": true,
					"tab_id": 7, "page_url": "https://www.netflix.com/title/70143836",
				})}, true, nil
			case "play_media":
				return commandReply{OK: true, Message: "Playing (1.2s / 2800s)", Data: mustMarshal(map[string]any{
					"execution_backend": "expaibr_dom", "extension_connected": true, "browser_authorized": true,
					"tab_id": 7, "verification_ms": 450,
					"playback": map[string]any{"playing": true, "paused": false, "readyState": 4, "currentTime": 1.2, "duration": 2800, "advancing": true, "srcPresent": true},
				})}, true, nil
			}
		}
		return commandReply{OK: true}, true, nil
	}

	obj := "Open Netflix, select my AMIYA profile, search for Breaking Bad, and play the requested show."
	task, _, err := b.visualTasks.create("owner", testDeviceID, "nf-native-1", obj, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	b.runVisualTask(task)
	st := task.snapshot()

	if sawVisualStart.Load() || sawListWindows.Load() || sawCapture.Load() {
		t.Fatalf("browser task leaked into desktop visual loop: visualStart=%t listWin=%t capture=%t",
			sawVisualStart.Load(), sawListWindows.Load(), sawCapture.Load())
	}
	if st.Status != "completed" || st.ExecutionBackend != "expaibr_dom" || st.TokenUsage.TotalTokens != 0 {
		t.Fatalf("unexpected task status: %+v", st)
	}
	if !strings.Contains(st.Reply, "Verified playback") {
		t.Fatalf("expected verified playback reply, got %q", st.Reply)
	}

	// Verify structured observability log includes required fields.
	rawLog, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	logText := string(rawLog)
	for _, field := range []string{
		`"event":"browser_operation"`,
		`"task_id":"` + st.TaskID + `"`,
		`"execution_backend":"expaibr_dom"`,
		`"route_reason":"deterministic_play_verify"`,
		`"extension_connected":true`,
		`"browser_authorized":true`,
		`"operation":"play_media"`,
		`"tab_id":7`,
		`"verification_ms":450`,
		`"inference_requests":0`,
	} {
		if !strings.Contains(logText, field) {
			t.Fatalf("browser_operation log missing %s: %s", field, logText)
		}
	}
}

func TestBrowserNativeSkipsAlreadySelectedProfileAndRejectsUnverifiedPlayback(t *testing.T) {
	b := newBridge(testToken, testAPIToken, nil)
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "list_tabs":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"execution_backend": "expaibr_dom",
				"tabs":              []map[string]any{{"id": 3, "title": "Netflix", "origin": "https://www.netflix.com", "active": true}},
			})}, true, nil
		case "select_profile":
			return commandReply{OK: true, Message: "Profile already selected", Data: mustMarshal(map[string]any{
				"execution_backend": "expaibr_dom", "already_completed": true,
			})}, true, nil
		case "search":
			return commandReply{OK: true, Message: "Searched", Data: mustMarshal(map[string]any{
				"execution_backend": "expaibr_dom",
				"elements":          []map[string]any{{"name": "Breaking Bad", "role": "link", "enabled": true}},
			})}, true, nil
		case "click_element":
			return commandReply{OK: true, Message: "Opened", Data: mustMarshal(map[string]any{"execution_backend": "expaibr_dom"})}, true, nil
		case "play_media":
			// Button clicked, but video is still paused / not advancing -> must NOT claim completion!
			return commandReply{OK: true, Message: "Clicked Play", Data: mustMarshal(map[string]any{
				"execution_backend": "expaibr_dom",
				"playback":          map[string]any{"playing": false, "paused": true, "readyState": 0, "currentTime": 0, "advancing": false, "srcPresent": true},
			})}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}
	obj := "Open Netflix, select my AMIYA profile, search for Breaking Bad, and play the requested show."
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "nf-paused-1", obj, time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status == "completed" {
		t.Fatalf("must not claim playback completed when video is paused: %+v", st)
	}
	if st.TerminationReason != "action_verification_failed" {
		t.Fatalf("unexpected termination reason: %+v", st)
	}
	if !strings.Contains(st.Error, "not actively advancing") {
		t.Fatalf("expected actionable playback error, got %q", st.Error)
	}
}

func TestBrowserNativeDoesNotRetryUnknownOutcomeOrSilentFallback(t *testing.T) {
	var calls atomic.Int32
	b := newBridge(testToken, testAPIToken, nil)
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		n := calls.Add(1)
		if cmd.Operation == "list_tabs" {
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"execution_backend": "expaibr_dom",
				"tabs":              []map[string]any{{"id": 1, "title": "Netflix", "origin": "https://www.netflix.com", "active": true}},
			})}, true, nil
		}
		if cmd.Operation == "select_profile" {
			return commandReply{OK: false, ErrorCode: "action_outcome_unknown", Message: "EXPaiBr timed out after dispatching the action."}, true, nil
		}
		t.Fatalf("must stop immediately after action_outcome_unknown (call #%d: %+v)", n, cmd)
		return commandReply{}, true, nil
	}
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "nf-timeout-1", "open Netflix and select profile AMIYA", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status == "completed" || calls.Load() != 2 || st.TerminationReason != "action_outcome_unknown" {
		t.Fatalf("expected immediate stop without retry: calls=%d status=%+v", calls.Load(), st)
	}
}

func TestBrowserNativeDisconnectedFailsActionably(t *testing.T) {
	b := newBridge(testToken, testAPIToken, nil)
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		if cmd.Command != "browser_dom_action" {
			t.Fatalf("unexpected non-browser fallback command: %s", cmd.Command)
		}
		return commandReply{
			OK:        false,
			ErrorCode: "extension_disconnected",
			Message:   "EXPaiBr extension is disconnected.",
			Data:      mustMarshal(map[string]any{"execution_backend": "expaibr_dom", "extension_connected": false, "browser_authorized": false}),
		}, true, nil
	}
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "nf-offline-1", "open Netflix and select profile AMIYA", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status != "failed" || st.TerminationReason != "extension_disconnected" || !strings.Contains(st.Error, "disconnected") {
		t.Fatalf("unexpected disconnected failure: %+v", st)
	}
}

func TestBrowserDeterministicNaturalLanguageReadsAndTabSwitch(t *testing.T) {
	var geminiCalls atomic.Int32
	geminiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		geminiCalls.Add(1)
		http.Error(w, "LLM must not be called for deterministic browser reads", http.StatusInternalServerError)
	}))
	defer geminiSrv.Close()

	b, _ := newSiriHarness(t, "mock-gemini")
	cfg := defaultAIConfig()
	cfg.apiKey = "mock-gemini"
	cfg.endpoint = geminiSrv.URL + "/v1beta"
	b.ai = newGeminiClient(cfg)
	b.siriPersonality.enabled = false

	cases := []struct {
		prompt    string
		wantOp    string
		wantLimit int
		wantTgt   string
		replyMsg  string
	}{
		{"What is the title of the current webpage?", "read_title", 0, "", "Artificial Intelligence — EXPaiBr Lab"},
		{"Read the first three headings.", "read_headings", 3, "", "Title: AI\nH2: Overview\nH2: Blue hour\nH2: Equipment"},
		{"Find the glossary section.", "find_section", 0, "glossary", "Glossary: Agent definition."},
		{"Read this article.", "read_article", 0, "", "Artificial intelligence studies systems."},
		{"List my browser tabs.", "list_tabs", 0, "", "1 · Netflix https://www.netflix.com"},
		{"Switch to the Netflix tab.", "switch_tab", 0, "Netflix", "Switched to Netflix"},
	}

	for _, tc := range cases {
		var gotCmd command
		b.aiExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
			gotCmd = cmd
			return commandReply{OK: true, Message: tc.replyMsg, Data: mustMarshal(map[string]any{
				"execution_backend": "expaibr_dom", "extension_connected": true, "browser_authorized": true,
			})}, true, nil
		}
		res := b.runSiri(context.Background(), tc.prompt)
		if !res.OK || res.Model != "native-router" || !strings.Contains(res.Reply, tc.replyMsg) {
			t.Fatalf("%q unexpected reply: %+v", tc.prompt, res)
		}
		if gotCmd.Command != "browser_dom_action" || gotCmd.Operation != tc.wantOp || gotCmd.Limit != tc.wantLimit || gotCmd.Target != tc.wantTgt {
			t.Fatalf("%q routed wrong: %+v", tc.prompt, gotCmd)
		}
	}
	if geminiCalls.Load() != 0 {
		t.Fatalf("expected 0 LLM calls for deterministic reads, got %d", geminiCalls.Load())
	}
}

func TestBrowserNativeAmbiguousResultUsesLunaDecisions(t *testing.T) {
	var decisionCalls atomic.Int32
	prov := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/decisions" {
			http.NotFound(w, r)
			return
		}
		decisionCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"answers": map[string]any{
				"result": choiceAnswer{
					Type:          "choice",
					Choice:        "m1",
					Probabilities: map[string]float64{"stop": 0.01, "m0": 0.04, "m1": 0.95},
					Confidence:    0.95,
				},
			},
			"usage": map[string]any{"input_tokens": 60, "output_tokens": 2, "cost": 0.0001},
		})
	}))
	defer prov.Close()

	vCfg := defaultVisualAIConfig()
	vCfg.provider = "openai_compatible"
	vCfg.baseURL = prov.URL + "/v1"
	vCfg.apiKey = "mock-key"
	vCfg.decisionsEnabled = true

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = vCfg
	b.costLedger = newCostLedger("", vCfg)
	var clickedTarget string
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "list_tabs":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"tabs": []map[string]any{{"id": 1, "title": "Netflix", "origin": "https://www.netflix.com", "active": true}},
			})}, true, nil
		case "search":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"elements": []map[string]any{
					{"name": "Breaking Bad (Trailer)", "role": "link", "enabled": true},
					{"name": "Breaking Bad (Series)", "role": "link", "enabled": true},
				},
			})}, true, nil
		case "click_element":
			clickedTarget = cmd.Target
			return commandReply{OK: true, Message: "Opened " + cmd.Target}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "nf-ambig-1", "Open Netflix, search for Breaking Bad and open the show's page.", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status != "completed" || decisionCalls.Load() != 1 || clickedTarget != "Breaking Bad (Series)" || st.Provider != "luna_decisions" {
		t.Fatalf("expected Luna Decisions disambiguation: status=%+v decisions=%d clicked=%q", st, decisionCalls.Load(), clickedTarget)
	}
}

func TestBrowserNativeCancellationPropagatesNativeActionCancel(t *testing.T) {
	inFlight := make(chan struct{})
	cancelSeen := make(chan struct {
		cmd         command
		ctxErr      error
		hasDeadline bool
	}, 1)
	var browserCalls atomic.Int32
	b := newBridge(testToken, testAPIToken, nil)
	b.visualExecutor = func(ctx context.Context, _ string, cmd command) (commandReply, bool, error) {
		if cmd.Command == "native_action_cancel" {
			_, hasDeadline := ctx.Deadline()
			select {
			case cancelSeen <- struct {
				cmd         command
				ctxErr      error
				hasDeadline bool
			}{cmd: cmd, ctxErr: ctx.Err(), hasDeadline: hasDeadline}:
			default:
			}
			return commandReply{OK: true}, true, nil
		}
		if browserCalls.Add(1) == 1 {
			close(inFlight)
		}
		<-ctx.Done()
		return commandReply{}, true, ctx.Err()
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "nf-cancel-1", "Open Netflix and select profile AMIYA", time.Now())
	done := make(chan struct{})
	go func() {
		b.runVisualTask(task)
		close(done)
	}()
	// Guarantee the browser action is actually in flight before cancelling.
	select {
	case <-inFlight:
	case <-time.After(2 * time.Second):
		t.Fatal("browser action did not enter flight")
	}
	task.requestCancel(time.Now())
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("browser task did not exit after cancellation")
	}
	select {
	case got := <-cancelSeen:
		if got.ctxErr != nil || !got.hasDeadline {
			t.Fatalf("native_action_cancel must use a non-cancelled bounded cleanup context: err=%v hasDeadline=%t", got.ctxErr, got.hasDeadline)
		}
		if got.cmd.TaskID != task.snapshot().TaskID {
			t.Fatalf("native_action_cancel task_id mismatch: got=%q want=%q", got.cmd.TaskID, task.snapshot().TaskID)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("cancellation did not send native_action_cancel")
	}
	if browserCalls.Load() != 1 {
		t.Fatalf("expected exactly 1 browser action before cancellation, got %d", browserCalls.Load())
	}
	st := task.snapshot()
	if st.Status != "cancelled" || st.TerminationReason != "cancelled" {
		t.Fatalf("expected cancelled state and reason: %+v", st)
	}
}

func TestBrowserNativeCancellationBeforeDispatchSkipsNativeActionCancel(t *testing.T) {
	var browserCalls, cancelCalls atomic.Int32
	b := newBridge(testToken, testAPIToken, nil)
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		if cmd.Command == "native_action_cancel" {
			cancelCalls.Add(1)
			return commandReply{OK: true}, true, nil
		}
		browserCalls.Add(1)
		return commandReply{OK: true}, true, nil
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "nf-cancel-pre", "Open Netflix and select profile AMIYA", time.Now())
	task.requestCancel(time.Now())
	b.runVisualTask(task)

	if browserCalls.Load() != 0 || cancelCalls.Load() != 0 {
		t.Fatalf("pre-dispatch cancel must not dispatch browser or cancel commands: browser=%d cancel=%d", browserCalls.Load(), cancelCalls.Load())
	}
	if st := task.snapshot(); st.Status != "cancelled" {
		t.Fatalf("expected cancelled status, got %+v", st)
	}
}

func TestNativeActionCancelInterruptsInFlightBrowserCommandOverWebSocket(t *testing.T) {
	logger, err := newJSONLineLogger(filepath.Join(t.TempDir(), "ws.jsonl"), 1<<20, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer logger.close()
	b := newBridge(testToken, testAPIToken, logger)
	server := httptest.NewServer(b.routes())
	defer server.Close()

	conn, _, err := websocket.DefaultDialer.Dial(websocketURL(server.URL), http.Header{"Authorization": []string{"Bearer " + testToken}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	if err = conn.WriteJSON(agentRegistration{Type: "register", DeviceID: testDeviceID}); err != nil {
		t.Fatal(err)
	}
	var ping command
	if err = conn.ReadJSON(&ping); err != nil {
		t.Fatal(err)
	}
	if err = conn.WriteJSON(commandReply{ID: ping.ID, OK: true, Message: "pong"}); err != nil {
		t.Fatal(err)
	}

	// Start an in-flight serialized browser_dom_action that holds s.commandMu until cancelled.
	actionDone := make(chan error, 1)
	actionCtx, actionCancel := context.WithCancel(context.Background())
	defer actionCancel()
	go func() {
		_, _, execErr := b.execBrowser(actionCtx, testDeviceID, command{
			Command:   "browser_dom_action",
			TaskID:    "browser-task-ws-1",
			Operation: "search",
			Query:     "Breaking Bad",
		})
		actionDone <- execErr
	}()

	var dispatched command
	if err = conn.ReadJSON(&dispatched); err != nil {
		t.Fatalf("expected browser_dom_action on WebSocket: %v", err)
	}
	if dispatched.Command != "browser_dom_action" || dispatched.Operation != "search" {
		t.Fatalf("unexpected first command: %+v", dispatched)
	}

	// While browser_dom_action is still holding s.commandMu, native_action_cancel must arrive immediately out-of-band!
	cancelDone := make(chan commandReply, 1)
	go func() {
		reply, _, cErr := b.executeNativeCancel(context.Background(), testDeviceID, "browser-task-ws-1")
		if cErr != nil {
			t.Errorf("executeNativeCancel failed: %v", cErr)
			return
		}
		cancelDone <- reply
	}()

	var cancelCmd command
	if err = conn.ReadJSON(&cancelCmd); err != nil {
		t.Fatalf("native_action_cancel blocked behind serialized command: %v", err)
	}
	if cancelCmd.Command != "native_action_cancel" || cancelCmd.TaskID != "browser-task-ws-1" {
		t.Fatalf("unexpected cancel command: %+v", cancelCmd)
	}
	if err = conn.WriteJSON(commandReply{ID: cancelCmd.ID, OK: true, Message: "cancelled"}); err != nil {
		t.Fatal(err)
	}
	select {
	case rep := <-cancelDone:
		if !rep.OK {
			t.Fatalf("expected OK cancel reply: %+v", rep)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("executeNativeCancel did not complete")
	}

	actionCancel()
	if err = conn.WriteJSON(commandReply{ID: dispatched.ID, OK: false, ErrorCode: "cancelled", Message: "cancelled"}); err != nil {
		t.Fatal(err)
	}
	select {
	case <-actionDone:
	case <-time.After(2 * time.Second):
		t.Fatal("in-flight browser command did not return")
	}
}

func TestBrowserSessionAuthSyncAndDisconnect(t *testing.T) {
	b := newBridge(testToken, testAPIToken, nil)
	session := newDeviceSession(testDeviceID, nil)
	b.register(session)

	b.handleBrowser(session, browserEvent{
		V: 1, Kind: "state", ID: browserTestID, Phase: "Idle", Mode: "Browser Autopilot",
		Connected: boolPtr(true), Armed: boolPtr(true), Autopilot: true,
	})
	conn, auth, mode := b.deviceBrowserStatus(testDeviceID)
	if !conn || !auth || mode != "Browser Autopilot" {
		t.Fatalf("expected connected & authorized: conn=%t auth=%t mode=%q", conn, auth, mode)
	}

	b.handleBrowser(session, browserEvent{
		V: 1, Kind: "state", ID: browserTestID, Phase: "Disconnected", Mode: "Restricted",
		Connected: boolPtr(false), Armed: boolPtr(false), Autopilot: false,
	})
	conn, auth, mode = b.deviceBrowserStatus(testDeviceID)
	if conn || auth || mode != "Restricted" {
		t.Fatalf("expected disconnected & unauthorized: conn=%t auth=%t mode=%q", conn, auth, mode)
	}
}

func TestSearchIntentParsingExcludesFollowupInstructions(t *testing.T) {
	cfg := defaultVisualAIConfig()
	cases := []struct {
		prompt      string
		wantSite    string
		wantQuery   string
		wantShow    bool
		wantSection string
	}{
		{
			prompt:      "Open Wikipedia, search for artificial intelligence, open the article and find the history section.",
			wantSite:    "https://en.wikipedia.org/",
			wantQuery:   "artificial intelligence",
			wantShow:    true,
			wantSection: "history",
		},
		{
			prompt:      "Open Wikipedia search for artificial intelligence open the article and find the history section",
			wantSite:    "https://en.wikipedia.org/",
			wantQuery:   "artificial intelligence",
			wantShow:    true,
			wantSection: "history",
		},
		{
			prompt:      "Open Netflix, select my AMIYA profile, search for Breaking Bad and open the show's page.",
			wantSite:    "https://www.netflix.com/",
			wantQuery:   "Breaking Bad",
			wantShow:    true,
			wantSection: "",
		},
		{
			prompt:      "Open Wikipedia, search for artificial intelligence, find the glossary and explain the first section.",
			wantSite:    "https://en.wikipedia.org/",
			wantQuery:   "artificial intelligence",
			wantShow:    false,
			wantSection: "glossary",
		},
	}
	for _, tc := range cases {
		c := classifyTask(tc.prompt, cfg)
		if c.Kind != taskKindComplexBrowser || c.TargetSite != tc.wantSite || c.SearchQuery != tc.wantQuery || c.WantsShowPage != tc.wantShow || !strings.EqualFold(c.TargetSection, tc.wantSection) {
			t.Fatalf("%q => got site=%q query=%q show=%t section=%q; want site=%q query=%q show=%t section=%q",
				tc.prompt, c.TargetSite, c.SearchQuery, c.WantsShowPage, c.TargetSection,
				tc.wantSite, tc.wantQuery, tc.wantShow, tc.wantSection)
		}
		if c.ClickTarget != "" {
			t.Fatalf("%q unexpectedly set ClickTarget=%q", tc.prompt, c.ClickTarget)
		}
	}
}

func TestWikipediaMultiStepArticleAndHistorySectionWorkflow(t *testing.T) {
	obj := "Open Wikipedia, search for artificial intelligence, open the article and find the history section."

	t.Run("search_results_open_article_then_history", func(t *testing.T) {
		var ops []string
		var clickedTarget string
		b := newBridge(testToken, testAPIToken, nil)
		b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
			ops = append(ops, cmd.Operation)
			switch cmd.Operation {
			case "list_tabs":
				return commandReply{OK: true, Data: mustMarshal(map[string]any{
					"execution_backend": "expaibr_dom",
					"tabs":              []map[string]any{{"id": 5, "title": "Wikipedia", "origin": "https://en.wikipedia.org", "active": true}},
				})}, true, nil
			case "search":
				if cmd.Query != "artificial intelligence" {
					t.Errorf("malformed search query: %q", cmd.Query)
				}
				return commandReply{OK: true, Message: "Verified search", Data: mustMarshal(map[string]any{
					"execution_backend": "expaibr_dom",
					"page_title":        "artificial intelligence - Search results - Wikipedia",
					"page_url":          "https://en.wikipedia.org/w/index.php?search=artificial+intelligence",
					"elements": []map[string]any{
						{"name": "Artificial intelligence", "role": "link", "enabled": true},
						{"name": "Artificial intelligence in fiction", "role": "link", "enabled": true},
					},
				})}, true, nil
			case "click_element":
				clickedTarget = cmd.Target
				return commandReply{OK: true, Message: "Opened article", Data: mustMarshal(map[string]any{
					"execution_backend": "expaibr_dom",
					"page_title":        "Artificial intelligence - Wikipedia",
					"page_url":          "https://en.wikipedia.org/wiki/Artificial_intelligence",
				})}, true, nil
			case "find_section":
				if !strings.EqualFold(cmd.Target, "history") {
					t.Errorf("expected history section, got %q", cmd.Target)
				}
				return commandReply{OK: true, Message: "Found History", Data: mustMarshal(map[string]any{
					"execution_backend": "expaibr_dom",
					"section_text":      "History\nFounded as an academic discipline in 1956.",
				})}, true, nil
			}
			return commandReply{OK: true}, true, nil
		}
		task, _, _ := b.visualTasks.create("owner", testDeviceID, "wiki-1", obj, time.Now())
		b.runVisualTask(task)
		st := task.snapshot()
		if st.Status != "completed" || clickedTarget != "Artificial intelligence" || !strings.Contains(st.Reply, "1956") || st.TokenUsage.TotalTokens != 0 {
			t.Fatalf("unexpected wiki result: status=%q clicked=%q reply=%q ops=%v err=%q", st.Status, clickedTarget, st.Reply, ops, st.Error)
		}
	})

	t.Run("direct_redirect_skips_redundant_click", func(t *testing.T) {
		var clicked atomic.Bool
		b := newBridge(testToken, testAPIToken, nil)
		b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
			switch cmd.Operation {
			case "list_tabs":
				return commandReply{OK: true, Data: mustMarshal(map[string]any{
					"tabs": []map[string]any{{"id": 5, "title": "Wikipedia", "origin": "https://en.wikipedia.org", "active": true}},
				})}, true, nil
			case "search":
				return commandReply{OK: true, Message: "Redirected to article", Data: mustMarshal(map[string]any{
					"page_title": "Artificial intelligence - Wikipedia",
					"page_url":   "https://en.wikipedia.org/wiki/Artificial_intelligence",
					"headings":   []map[string]any{{"level": 1, "text": "Artificial intelligence"}},
				})}, true, nil
			case "click_element":
				clicked.Store(true)
			case "find_section":
				return commandReply{OK: true, Data: mustMarshal(map[string]any{"section_text": "History\n1956 conference."})}, true, nil
			}
			return commandReply{OK: true}, true, nil
		}
		task, _, _ := b.visualTasks.create("owner", testDeviceID, "wiki-2", obj, time.Now())
		b.runVisualTask(task)
		st := task.snapshot()
		if st.Status != "completed" || clicked.Load() || !strings.Contains(st.Reply, "1956") {
			t.Fatalf("expected direct redirect completion without redundant click: status=%q clicked=%t reply=%q", st.Status, clicked.Load(), st.Reply)
		}
	})

	t.Run("must_not_complete_on_search_results_page_without_matching_link", func(t *testing.T) {
		b := newBridge(testToken, testAPIToken, nil)
		b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
			switch cmd.Operation {
			case "list_tabs":
				return commandReply{OK: true, Data: mustMarshal(map[string]any{
					"tabs": []map[string]any{{"id": 5, "title": "Wikipedia", "origin": "https://en.wikipedia.org", "active": true}},
				})}, true, nil
			case "search":
				return commandReply{OK: true, Data: mustMarshal(map[string]any{
					"page_title": "artificial intelligence - Search results - Wikipedia",
					"page_url":   "https://en.wikipedia.org/w/index.php?search=artificial+intelligence",
					"elements":   []map[string]any{{"name": "Unrelated Help", "role": "link", "enabled": true}},
				})}, true, nil
			}
			return commandReply{OK: true}, true, nil
		}
		task, _, _ := b.visualTasks.create("owner", testDeviceID, "wiki-3", obj, time.Now())
		b.runVisualTask(task)
		st := task.snapshot()
		if st.Status != "partially_completed" || st.TerminationReason != "dom_element_not_found" {
			t.Fatalf("must fail partially on search results without match: %+v", st)
		}
	})

	t.Run("must_not_complete_if_click_remains_on_search_results", func(t *testing.T) {
		b := newBridge(testToken, testAPIToken, nil)
		b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
			switch cmd.Operation {
			case "list_tabs":
				return commandReply{OK: true, Data: mustMarshal(map[string]any{
					"tabs": []map[string]any{{"id": 5, "title": "Wikipedia", "origin": "https://en.wikipedia.org", "active": true}},
				})}, true, nil
			case "search":
				return commandReply{OK: true, Data: mustMarshal(map[string]any{
					"page_title": "artificial intelligence - Search results - Wikipedia",
					"page_url":   "https://en.wikipedia.org/w/index.php?search=artificial+intelligence",
					"elements":   []map[string]any{{"name": "Artificial intelligence", "role": "link", "enabled": true}},
				})}, true, nil
			case "click_element":
				return commandReply{OK: true, Data: mustMarshal(map[string]any{
					"page_title": "artificial intelligence - Search results - Wikipedia",
					"page_url":   "https://en.wikipedia.org/w/index.php?search=artificial+intelligence",
				})}, true, nil
			}
			return commandReply{OK: true}, true, nil
		}
		task, _, _ := b.visualTasks.create("owner", testDeviceID, "wiki-4", obj, time.Now())
		b.runVisualTask(task)
		st := task.snapshot()
		if st.Status != "partially_completed" || st.TerminationReason != "action_verification_failed" {
			t.Fatalf("must not claim completion while stuck on search results: %+v", st)
		}
	})
}

func testValidJPEGData() (string, int, int) {
	// Valid 1x1 JPEG encoded in base64 (matches jpeg.DecodeConfig).
	return "/9j/4AAQSkZJRgABAQEASABIAAD/2wBDAAgGBgcGBQgHBwcJCQgKDBQNDAsLDBkSEw8UHRofHh0aHBwgJC4nICIsIxwcKDcpLDAxNDQ0Hyc5PTgyPC4zNDL/wAALCAABAAEBAREA/8QAFAABAAAAAAAAAAAAAAAAAAAACf/EABQQAQAAAAAAAAAAAAAAAAAAAAD/2gAIAQEAAD8AVN//2Q==", 1, 1
}

func TestBrowserRecoveryLadderStagesAAndBSemanticTriggerZeroAI(t *testing.T) {
	var searchCalls atomic.Int32
	var triggerClicked atomic.Bool
	b := newBridge(testToken, testAPIToken, nil)
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "list_tabs":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"execution_backend": "expaibr_dom",
				"tabs":              []map[string]any{{"id": 9, "title": "Netflix", "origin": "https://www.netflix.com", "active": true}},
			})}, true, nil
		case "search":
			if searchCalls.Add(1) == 1 {
				return commandReply{OK: false, ErrorCode: "dom_element_not_found", Message: "No visible search input or expandable search button found."}, true, nil
			}
			if !triggerClicked.Load() {
				t.Fatalf("expected search trigger to be clicked before retry search")
			}
			return commandReply{OK: true, Message: "Verified search", Data: mustMarshal(map[string]any{
				"execution_backend": "expaibr_dom",
				"page_title":        "Breaking Bad - Search",
				"page_url":          "https://www.netflix.com/search?q=Breaking+Bad",
				"elements":          []map[string]any{{"name": "Breaking Bad", "role": "link", "enabled": true}},
			})}, true, nil
		case "find_elements":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"execution_backend": "expaibr_dom",
				"page_url":          "https://www.netflix.com/browse",
				"elements":          []map[string]any{{"name": "Search", "role": "button", "kind": "search_trigger", "enabled": true}},
			})}, true, nil
		case "click_element":
			if cmd.Target == "Search" {
				triggerClicked.Store(true)
			}
			return commandReply{OK: true, Message: "Clicked " + cmd.Target, Data: mustMarshal(map[string]any{
				"execution_backend": "expaibr_dom",
				"page_url":          "https://www.netflix.com/title/70143836",
			})}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "rec-ab-1", "Open Netflix, search for Breaking Bad and open the show's page.", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status != "completed" || st.TokenUsage.TotalTokens != 0 || !triggerClicked.Load() || searchCalls.Load() != 2 {
		t.Fatalf("expected Stage A+B recovery with 0 AI tokens: status=%q tokens=%d trigger=%t searchCalls=%d err=%q",
			st.Status, st.TokenUsage.TotalTokens, triggerClicked.Load(), searchCalls.Load(), st.Error)
	}
}

func TestBrowserRecoveryLadderStageCLunaDecisions(t *testing.T) {
	var decCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/decisions" {
			http.NotFound(w, r)
			return
		}
		decCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"answers":{"control":{"type":"choice","choice":"c1","probabilities":{"stop":0.02,"c0":0.08,"c1":0.90},"confidence":0.90}},"usage":{"input_tokens":50,"output_tokens":10,"cost":0.0001}}`))
	}))
	defer srv.Close()

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.baseURL = srv.URL
	b.visualAICfg.decisionsEnabled = true
	b.visualAICfg.lunaEnabled = false
	b.visualAICfg.decisionThreshold = 0.7

	var clicked string
	var searchCount atomic.Int32
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "list_tabs":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"tabs": []map[string]any{{"id": 1, "title": "App", "origin": "https://www.netflix.com", "active": true}},
			})}, true, nil
		case "search":
			if searchCount.Add(1) == 1 {
				return commandReply{OK: false, ErrorCode: "dom_element_not_found", Message: "missing search"}, true, nil
			}
			return commandReply{OK: true, Data: mustMarshal(map[string]any{"page_url": "https://www.netflix.com/search?q=Dark"})}, true, nil
		case "find_elements":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"elements": []map[string]any{
					{"name": "Find Help", "role": "link", "enabled": true},
					{"name": "Search Catalog", "role": "button", "enabled": true},
				},
			})}, true, nil
		case "click_element":
			clicked = cmd.Target
			return commandReply{OK: true, Data: mustMarshal(map[string]any{"page_url": "https://www.netflix.com/browse"})}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "rec-c-1", "Open Netflix and search for Dark", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status != "completed" || decCalls.Load() != 1 || clicked != "Search Catalog" {
		t.Fatalf("expected Stage C Luna Decisions recovery: status=%q decCalls=%d clicked=%q err=%q",
			st.Status, decCalls.Load(), clicked, st.Error)
	}
}

func TestBrowserRecoveryLadderStageDLunaResponsesValidatedAgainstDOM(t *testing.T) {
	var respCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/responses") {
			http.NotFound(w, r)
			return
		}
		respCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"resp_luna_dom","output":[{"type":"message","content":[{"type":"output_text","text":"{\"target\":\"Catalog Magnifier\"}"}]}],"usage":{"input_tokens":80,"output_tokens":12,"total_tokens":92}}`))
	}))
	defer srv.Close()

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.baseURL = srv.URL
	b.visualAICfg.decisionsEnabled = false
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.useComputerTool = false
	b.visualAICfg.browserAgentV2Enabled = false

	var clicked string
	var searchCount atomic.Int32
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "list_tabs":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"tabs": []map[string]any{{"id": 1, "title": "App", "origin": "https://www.netflix.com", "active": true}},
			})}, true, nil
		case "search":
			if searchCount.Add(1) == 1 {
				return commandReply{OK: false, ErrorCode: "dom_element_not_found", Message: "missing search"}, true, nil
			}
			return commandReply{OK: true, Data: mustMarshal(map[string]any{"page_url": "https://www.netflix.com/search?q=Dark"})}, true, nil
		case "find_elements":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"page_title": "Home",
				"page_url":   "https://www.netflix.com/browse",
				"elements": []map[string]any{
					{"name": "Catalog Magnifier", "role": "button", "enabled": true},
					{"name": "My List", "role": "link", "enabled": true},
				},
			})}, true, nil
		case "click_element":
			clicked = cmd.Target
			return commandReply{OK: true, Data: mustMarshal(map[string]any{"page_url": "https://www.netflix.com/browse"})}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "rec-d-1", "Open Netflix and search for Dark", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status != "completed" || respCalls.Load() != 1 || clicked != "Catalog Magnifier" {
		t.Fatalf("expected Stage D Luna Responses recovery: status=%q respCalls=%d clicked=%q err=%q",
			st.Status, respCalls.Load(), clicked, st.Error)
	}
}

func TestBrowserRecoveryLadderStageEScopedTabCaptureNeverUsesDesktopScreenshot(t *testing.T) {
	var sawDesktopCapture, sawTabCapture atomic.Bool
	var respCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/responses") {
			http.NotFound(w, r)
			return
		}
		n := respCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			// Stage D returns empty target so Stage E (scoped capture_tab) must run.
			_, _ = w.Write([]byte(`{"id":"resp_d","output":[{"type":"message","content":[{"type":"output_text","text":"{\"target\":\"\"}"}]}],"usage":{"input_tokens":60,"output_tokens":8,"total_tokens":68}}`))
			return
		}
		// Stage E reads the scoped screenshot and identifies the button label.
		_, _ = w.Write([]byte(`{"id":"resp_e","output":[{"type":"message","content":[{"type":"output_text","text":"The top bar contains the Lens Icon button."}]}],"usage":{"input_tokens":120,"output_tokens":12,"total_tokens":132}}`))
	}))
	defer srv.Close()

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.baseURL = srv.URL
	b.visualAICfg.decisionsEnabled = false
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.escalationEnabled = false
	b.visualAICfg.useComputerTool = false
	b.visualAICfg.browserAgentV2Enabled = false

	imgB64, w, h := testValidJPEGData()
	var clicked string
	var searchCount atomic.Int32
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		if cmd.Command == "capture_screen" {
			sawDesktopCapture.Store(true)
			return commandReply{OK: false, Message: "must never call desktop capture_screen"}, true, nil
		}
		switch cmd.Operation {
		case "list_tabs":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"tabs": []map[string]any{{"id": 1, "title": "App", "origin": "https://www.netflix.com", "active": true}},
			})}, true, nil
		case "search":
			if searchCount.Add(1) == 1 {
				return commandReply{OK: false, ErrorCode: "dom_element_not_found", Message: "missing search"}, true, nil
			}
			return commandReply{OK: true, Data: mustMarshal(map[string]any{"page_url": "https://www.netflix.com/search?q=Dark"})}, true, nil
		case "find_elements":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"elements": []map[string]any{{"name": "Lens Icon", "role": "button", "enabled": true}},
			})}, true, nil
		case "capture_tab":
			sawTabCapture.Store(true)
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"frame": map[string]any{"captureID": "11111111-1111-1111-1111-111111111111", "width": w, "height": h, "hash": "abc", "image": imgB64},
			})}, true, nil
		case "click_element":
			clicked = cmd.Target
			return commandReply{OK: true, Data: mustMarshal(map[string]any{"page_url": "https://www.netflix.com/browse"})}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "rec-e-1", "Open Netflix and search for Dark", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if sawDesktopCapture.Load() || !sawTabCapture.Load() || st.Status != "completed" || clicked != "Lens Icon" {
		t.Fatalf("expected Stage E scoped capture_tab recovery: desktop=%t tab=%t status=%q clicked=%q err=%q",
			sawDesktopCapture.Load(), sawTabCapture.Load(), st.Status, clicked, st.Error)
	}
}

func TestBrowserRecoveryNeverRunsOnUnknownOutcome(t *testing.T) {
	var findCalls atomic.Int32
	b := newBridge(testToken, testAPIToken, nil)
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "list_tabs":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"tabs": []map[string]any{{"id": 1, "title": "App", "origin": "https://www.netflix.com", "active": true}},
			})}, true, nil
		case "search":
			return commandReply{OK: false, ErrorCode: "action_outcome_unknown", Message: "channel closed ambiguously"}, true, nil
		case "find_elements":
			findCalls.Add(1)
		}
		return commandReply{OK: true}, true, nil
	}
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "rec-unk-1", "Open Netflix and search for Dark", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status == "completed" || findCalls.Load() != 0 || st.TerminationReason != "action_outcome_unknown" {
		t.Fatalf("must never invoke recovery on action_outcome_unknown: findCalls=%d status=%+v", findCalls.Load(), st)
	}
}

func TestBrowserActiveProfileMismatchFailsVerification(t *testing.T) {
	b := newBridge(testToken, testAPIToken, nil)
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "list_tabs":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"tabs": []map[string]any{{"id": 1, "title": "Netflix", "origin": "https://www.netflix.com", "active": true}},
			})}, true, nil
		case "select_profile":
			return commandReply{OK: true, Message: "On browse page", Data: mustMarshal(map[string]any{
				"page_url":       "https://www.netflix.com/browse",
				"active_profile": "Guest",
			})}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "prof-mismatch-1", "Open Netflix and select my AMIYA profile", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status == "completed" || st.TerminationReason != "action_verification_failed" || !strings.Contains(st.Error, "Guest") {
		t.Fatalf("expected active profile mismatch failure: %+v", st)
	}
}

func TestServiceAwareMediaRouting(t *testing.T) {
	// 1. "Open Netflix" prefers browser navigate (not launch_application).
	cOpen := classifyTask("Open Netflix", defaultVisualAIConfig())
	if !cOpen.HasNativeCall || cOpen.NativeCall.Name != "browser_dom_action" {
		t.Fatalf("expected Open Netflix to route to browser_dom_action navigate, got %+v", cOpen)
	}

	// 2. "Play Breaking Bad on Netflix" routes to Netflix browser workflow, never Spotify.
	cExplicit := classifyTask("Play Breaking Bad on Netflix", defaultVisualAIConfig())
	if cExplicit.Kind != taskKindComplexBrowser || cExplicit.TargetSite != "https://www.netflix.com/" || cExplicit.SearchQuery != "Breaking Bad" || !cExplicit.WantsPlay {
		t.Fatalf("expected explicit Netflix media route, got %+v", cExplicit)
	}

	// 3. "Play Breaking Bad" with active Netflix browser context routes to Netflix, NOT Spotify.
	nfCtx := browserServiceContext{SiteURL: "https://www.netflix.com/", Service: "netflix", Profile: "AMIYA", UpdatedAt: time.Now()}
	cCtxPlay := classifyTaskWithContext("Play Breaking Bad", defaultVisualAIConfig(), nfCtx)
	if cCtxPlay.Kind != taskKindComplexBrowser || cCtxPlay.TargetSite != "https://www.netflix.com/" || cCtxPlay.SearchQuery != "Breaking Bad" || !cCtxPlay.WantsPlay {
		t.Fatalf("expected context-aware Netflix play route, got %+v", cCtxPlay)
	}

	// 4. Explicit Spotify ALWAYS overrides Netflix browser context.
	cSpotify := classifyTaskWithContext("Play Starboy on Spotify", defaultVisualAIConfig(), nfCtx)
	if !cSpotify.HasNativeCall || cSpotify.NativeCall.Name != "spotify_play" {
		t.Fatalf("expected explicit Spotify override, got %+v", cSpotify)
	}
}

func TestGoalBasedMilestonesVerifiedOnFullNetflixFlow(t *testing.T) {
	b := newBridge(testToken, testAPIToken, nil)
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "list_tabs":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"tabs": []map[string]any{{"id": 7, "title": "Netflix", "origin": "https://www.netflix.com", "active": true}},
			})}, true, nil
		case "select_profile":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{"active_profile": "AMIYA"})}, true, nil
		case "search":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"page_url": "https://www.netflix.com/search?q=Breaking+Bad",
				"elements": []map[string]any{{"name": "Breaking Bad", "role": "link", "enabled": true}},
			})}, true, nil
		case "click_element":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{"page_url": "https://www.netflix.com/title/70143836"})}, true, nil
		case "play_media":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"playback": map[string]any{"playing": true, "paused": false, "readyState": 4, "currentTime": 1.5, "duration": 2800, "advancing": true, "srcPresent": true},
			})}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}
	obj := "Open Netflix, select my AMIYA profile, search for Breaking Bad, and play the requested show."
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "milestones-1", obj, time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status != "completed" || st.Checkpoint == nil {
		t.Fatalf("expected completed task with checkpoint milestones: %+v", st)
	}
	want := []string{"site_opened", "profile_active", "search_ready", "search_submitted", "match_identified", "destination_opened", "playback_started"}
	got := map[string]string{}
	for _, m := range st.Checkpoint.Milestones {
		got[m.Name] = m.Status
	}
	for _, name := range want {
		if got[name] != "verified" {
			t.Fatalf("milestone %q not verified: %+v", name, st.Checkpoint.Milestones)
		}
	}
}
