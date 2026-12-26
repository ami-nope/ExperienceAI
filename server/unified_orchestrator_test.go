package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAcceptanceA_OpenDiscordZeroAI(t *testing.T) {
	cases := []string{
		"Open Discord",
		"open discord app",
		"launch discord on windows",
		"open up discord",
		"bring up discord",
		"open discrod", // conservative 1-transposition typo
	}
	for _, msg := range cases {
		var aiCalls atomic.Int32
		b := newBridge(testToken, testAPIToken, nil)
		b.visualTasks = newVisualTaskManager(4, 16, time.Minute, time.Minute)
		b.aiExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
			if cmd.Command != "launch_application" || cmd.App != "discord" {
				t.Errorf("%q -> unexpected command %+v", msg, cmd)
			}
			return commandReply{OK: true, Message: "Started Discord."}, true, nil
		}
		// Route check across all entry points (Siri/Chat/App/Tasks).
		route := b.routeRequest(testDeviceID, msg)
		if route.RoutingLevel != 0 || route.ExecutionMethod != execNativeWindows {
			t.Fatalf("%q -> expected level=0 native_windows, got level=%d method=%s", msg, route.RoutingLevel, route.ExecutionMethod)
		}
		// Tasks API (runVisualTask) MUST execute with zero AI calls!
		task, _, err := b.visualTasks.create("owner", testDeviceID, "a-"+msg, msg, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		b.runVisualTask(task)
		st := task.snapshot()
		if st.Status != phaseCompleted || st.TokenUsage.TotalTokens != 0 || aiCalls.Load() != 0 {
			t.Fatalf("%q -> expected completed with 0 AI calls, got %+v", msg, st)
		}
		if st.Outcome == nil || st.Outcome.Telemetry == nil || st.Outcome.Telemetry.CompletionSemantics != "native_launch_confirmed" {
			t.Fatalf("%q -> expected native_launch_confirmed semantics, got %+v", msg, st.Outcome)
		}
	}
	// Verify ambiguous/unrelated target is NOT silently substituted to discord.
	if app, ok := fuzzyMatchKnownApp("xyzab"); ok {
		t.Fatalf("expected no fuzzy match for unrelated 'xyzab', got %q", app)
	}
	// Verify "open discord web" still routes to browser, not desktop Discord!
	webCall, ok := deterministicNativeIntent("open discord web")
	if !ok || webCall.Name != "browser_dom_action" {
		t.Fatalf("expected 'open discord web' routed to browser_dom_action, got ok=%t call=%+v", ok, webCall)
	}
}

func TestAcceptanceB_ListWindowsZeroAI(t *testing.T) {
	winQueries := []string{
		"list windows",
		"list open windows",
		"what windows are open",
		"list Windows windows",
		"show all windows",
	}
	for _, msg := range winQueries {
		b := newBridge(testToken, testAPIToken, nil)
		b.visualTasks = newVisualTaskManager(4, 16, time.Minute, time.Minute)
		b.aiExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
			if cmd.Command != "window_action" || cmd.Operation != "list" {
				t.Errorf("%q -> unexpected cmd %+v", msg, cmd)
			}
			return commandReply{OK: true, Message: "Open windows: Discord, Chrome."}, true, nil
		}
		task, _, _ := b.visualTasks.create("owner", testDeviceID, "b-"+msg, msg, time.Now())
		b.runVisualTask(task)
		st := task.snapshot()
		if st.Status != phaseCompleted || st.TokenUsage.TotalTokens != 0 {
			t.Fatalf("%q -> expected level-0 zero-AI completion, got %+v", msg, st)
		}
	}
	appCall, ok := deterministicNativeIntent("list installed apps")
	if !ok || appCall.Name != "list_applications" {
		t.Fatalf("expected list_applications, got ok=%t call=%+v", ok, appCall)
	}
}

func TestAcceptanceC_NativeCalculatorZeroAI(t *testing.T) {
	cases := []struct {
		msg  string
		want string
	}{
		{"calculate 7 * 8", "7 * 8"},
		{"compute 245 times 18", "245 * 18"},
		{"open calculator and calculate 12 + 30", "12 + 30"},
		{"multiply 9 by 6 in calculator", "9 * 6"},
	}
	for _, tc := range cases {
		b := newBridge(testToken, testAPIToken, nil)
		b.visualTasks = newVisualTaskManager(4, 16, time.Minute, time.Minute)
		var gotExpr string
		b.aiExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
			if cmd.Command != "calculator_action" {
				t.Errorf("%q -> expected calculator_action, got %+v", tc.msg, cmd)
			}
			gotExpr = cmd.Content
			if gotExpr == "" {
				gotExpr = cmd.Query
			}
			return commandReply{OK: true, Message: "Calculator displays 56."}, true, nil
		}
		task, _, _ := b.visualTasks.create("owner", testDeviceID, "c-"+tc.msg, tc.msg, time.Now())
		b.runVisualTask(task)
		st := task.snapshot()
		if st.Status != phaseCompleted || st.TokenUsage.TotalTokens != 0 {
			t.Fatalf("%q -> expected zero-AI calculator completion, got %+v", tc.msg, st)
		}
		route := b.routeRequest(testDeviceID, tc.msg)
		if route.Classification.Expression != tc.want {
			t.Fatalf("%q -> expected expr %q, got %q", tc.msg, tc.want, route.Classification.Expression)
		}
	}
	// Preserve explicit visual-only exemption!
	vis := classifyTask("open calculator and compute 7 * 8 using screenshots only without native arithmetic", defaultVisualAIConfig())
	if vis.Kind != taskKindVisualAutopilot || vis.ExecutionMode != "visual_only" {
		t.Fatalf("visual-only calculator must not be hijacked to native: %+v", vis)
	}
}

func TestAcceptanceD_BrowserTaskIdenticalFromSiriAndWindows(t *testing.T) {
	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.decisionsEnabled = true
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.provider = "openai_compatible"

	msg := "Open Netflix, select my AMIYA profile, search for Breaking Bad and play it in 2x"
	rSiri := b.routeRequest(b.siriDeviceID, msg)
	rWin := b.routeRequest(testDeviceID, msg)
	if rSiri.Classification.Kind != rWin.Classification.Kind ||
		rSiri.RoutingLevel != rWin.RoutingLevel ||
		rSiri.ExecutionMethod != rWin.ExecutionMethod ||
		rSiri.Classification.TargetSite != rWin.Classification.TargetSite ||
		rSiri.Classification.SearchQuery != rWin.Classification.SearchQuery ||
		rSiri.Classification.PlaybackRate != rWin.Classification.PlaybackRate {
		t.Fatalf("Siri and Windows produced divergent routes: siri=%+v win=%+v", rSiri, rWin)
	}
}

func TestAcceptanceE_DeterministicToAgenticRecoveryAndLeetCodeCompletion(t *testing.T) {
	// Part 1: Netflix deterministic playback fails despite observable Play control ->
	// recovers WITHOUT re-navigating or re-searching!
	var decCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/decisions" {
			decCalls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"answers": map[string]any{
					"next": map[string]any{
						"type": "choice", "choice": "e5", "confidence": 0.95,
						"probabilities": map[string]float64{"e5": 0.95, "e6": 0.03, "use_planner": 0.02},
					},
				},
				"usage": map[string]any{"input_tokens": 90, "output_tokens": 0, "cost": 0.00001},
			})
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	cfg := defaultVisualAIConfig()
	cfg.provider = "openai_compatible"
	cfg.baseURL = srv.URL
	cfg.apiKey = "test-key"
	cfg.lunaEnabled = true
	cfg.decisionsEnabled = true
	cfg.decisionThreshold = 0.78
	cfg.browserAgentV2Enabled = true

	var searchCount, profileCount, playAttempts atomic.Int32
	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = cfg
	b.aiConfig = aiConfig{maxVisualRequests: 25, maxVisualInputTokens: 40000, maxVisualTotalTokens: 50000, maxVisualCalls: 40}
	b.visualTasks = newVisualTaskManager(4, 16, time.Minute, time.Minute)
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "list_tabs":
			return commandReply{OK: true, Data: mustJSON(t, browserReplyData{
				Tabs: []struct {
					ID     int    `json:"id"`
					Title  string `json:"title"`
					Origin string `json:"origin"`
					Active bool   `json:"active"`
				}{{ID: 1, Title: "Netflix", Origin: "https://www.netflix.com", Active: true}},
			})}, true, nil
		case "observe":
			if searchCount.Load() == 0 {
				return commandReply{OK: true, Data: mustJSON(t, browserReplyData{
					TabID: 1, DocumentID: "nf-1", ObservationID: "obs-1",
					PageURL: "https://www.netflix.com/browse", PageTitle: "Netflix",
					Elements: []browserElementData{{Name: "AMIYA", Role: "button", AutomationID: "e1", Kind: "profile", Enabled: true}},
				})}, true, nil
			}
			// During recovery, fresh observe exposes the actual Play Episode button!
			return commandReply{OK: true, Data: mustJSON(t, browserReplyData{
				TabID: 1, DocumentID: "nf-3", ObservationID: "obs-rec",
				PageURL: "https://www.netflix.com/title/70143836", PageTitle: "Breaking Bad - Netflix", ActiveProfile: "AMIYA",
				Elements: []browserElementData{
					{Name: "Play Episode 1", Role: "button", AutomationID: "e5", Kind: "play", Region: "main", Enabled: true},
					{Name: "Watch Trailer", Role: "button", AutomationID: "e6", Region: "main", Enabled: true},
				},
			})}, true, nil
		case "select_profile":
			profileCount.Add(1)
			return commandReply{OK: true, Data: mustJSON(t, browserReplyData{
				TabID: 1, DocumentID: "nf-2", ObservationID: "obs-2",
				PageURL: "https://www.netflix.com/browse", PageTitle: "Home - Netflix", ActiveProfile: "AMIYA",
			})}, true, nil
		case "search":
			searchCount.Add(1)
			return commandReply{OK: true, Data: mustJSON(t, browserReplyData{
				TabID: 1, DocumentID: "nf-2s", ObservationID: "obs-2s",
				PageURL: "https://www.netflix.com/search?q=Breaking+Bad", PageTitle: "Search - Netflix",
				ObservedQuery: "Breaking Bad", ActiveProfile: "AMIYA",
				Elements: []browserElementData{
					{Name: "Breaking Bad", Role: "link", AutomationID: "e2", Region: "main", Enabled: true},
				},
			})}, true, nil
		case "click_element":
			return commandReply{OK: true, Data: mustJSON(t, browserReplyData{
				TabID: 1, DocumentID: "nf-3", ObservationID: "obs-3",
				PageURL: "https://www.netflix.com/title/70143836", PageTitle: "Breaking Bad - Netflix", ActiveProfile: "AMIYA",
			})}, true, nil
		case "play_media":
			if playAttempts.Add(1) == 1 {
				// First deterministic attempt fails as unverified (recoverable!).
				return commandReply{OK: false, ErrorCode: "action_verification_failed", Message: "Playback control not yet active"}, true, nil
			}
			t.Fatal("Recovery must not dispatch play twice")
			return commandReply{}, false, nil
		case "check_playback":
			// After recovery clicked Play Episode 1, verify without replaying.
			return commandReply{OK: true, Data: mustJSON(t, browserReplyData{
				TabID: 1, DocumentID: "nf-3", ObservationID: "obs-4",
				PageURL: "https://www.netflix.com/watch/70196252", PageTitle: "Breaking Bad - Netflix", ActiveProfile: "AMIYA",
				Playback: &browserPlayback{Playing: true, Advancing: true, ReadyState: 4, CurrentTime: 1.5, SrcPresent: true, PlaybackRate: 1.0},
			})}, true, nil
		default:
			return commandReply{OK: true}, true, nil
		}
	}

	obj := "Open Netflix, select my AMIYA profile, search for Breaking Bad and play it"
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "e-rec", obj, time.Now())
	b.runUnifiedBrowserAgent(context.Background(), task, classifyTask(obj, cfg))
	st := task.snapshot()
	if st.Status != phaseCompleted {
		t.Fatalf("expected recovered completion, got %+v", st)
	}
	if profileCount.Load() != 1 || searchCount.Load() != 1 {
		t.Fatalf("recovery MUST NOT restart profile (%d) or search (%d)", profileCount.Load(), searchCount.Load())
	}
	if decCalls.Load() != 1 {
		t.Fatalf("expected Decisions used to pick Play Episode 1 during recovery, got %d", decCalls.Load())
	}
	if st.Checkpoint == nil || st.Checkpoint.RecoveryAttempts != 1 {
		t.Fatalf("expected RecoveryAttempts=1, got %+v", st.Checkpoint)
	}

	// Part 2: LeetCode destination completion recognition.
	lcWorld := newBrowserWorldState(testDeviceID, "lc-1", "Open LeetCode and open Two Sum")
	lcWorld.URL = "https://leetcode.com/problems/two-sum/"
	lcWorld.Title = "Two Sum - LeetCode"
	lcClass := classifyTask("Open LeetCode and open Two Sum", cfg)
	if ok, msg := isVerifiedDestinationReached("Open LeetCode and open Two Sum", lcClass, lcWorld); !ok || !strings.Contains(msg, "Two Sum") {
		t.Fatalf("expected LeetCode problem destination recognized as complete, got ok=%t msg=%q", ok, msg)
	}
	if rej := validateBrowserFinish(lcClass, "Open LeetCode and open Two Sum", lcWorld, "opened two-sum", "Opened Two Sum"); rej != "" {
		t.Fatalf("validateBrowserFinish wrongly rejected verified LeetCode destination: %q", rej)
	}
}

func TestAcceptanceF_StaleObservationRecoveryAndNoUnknownRetry(t *testing.T) {
	// Outcome classification safety rules
	if canRecoverOutcome(outcomeUnknownExecution) {
		t.Fatal("unknown_execution MUST NEVER be retryable/recoverable")
	}
	if canRecoverOutcome(outcomePermissionFailure) {
		t.Fatal("permission_failure MUST NOT auto-retry")
	}
	if canRecoverOutcome(outcomeCancelled) {
		t.Fatal("cancelled MUST NOT auto-retry")
	}
	if canRecoverOutcome(outcomeBudgetExhausted) {
		t.Fatal("budget_exhausted MUST NOT auto-retry")
	}
	if strat := planRecovery(outcomeStaleObservation, 0, true, true); strat != recoveryRefreshObservation {
		t.Fatalf("expected refresh_observation for stale_observation, got %s", strat)
	}
	if strat := planRecovery(outcomeAmbiguousTarget, 0, true, true); strat != recoveryDecisionsDisambig {
		t.Fatalf("expected decisions_disambiguate for ambiguous_target, got %s", strat)
	}
	if strat := planRecovery(outcomeUnknownExecution, 0, true, true); strat != recoveryStopWithPartial {
		t.Fatalf("expected stop_with_partial for unknown_execution, got %s", strat)
	}
	// Unified observation staleness check
	obs := &unifiedObservation{Fresh: true, ObservationID: "obs-new", DocumentID: "doc-2"}
	if !obs.IsStale("obs-old", "doc-2") {
		t.Fatal("expected mismatched observation_id detected as stale")
	}
	if !obs.IsStale("obs-new", "doc-1") {
		t.Fatal("expected mismatched document_id detected as stale")
	}
	if obs.IsStale("obs-new", "doc-2") {
		t.Fatal("expected matching observation_id and document_id fresh")
	}
	// Unknown execution outcome during deadline exceeded after dispatch
	if cls := classifyExecutionOutcome(false, true, "", "timeout", context.DeadlineExceeded); cls != outcomeUnknownExecution {
		t.Fatalf("expected unknown_execution on post-dispatch timeout, got %s", cls)
	}
}

func TestAcceptanceG_PreservationOfCompletedMilestones(t *testing.T) {
	cp := &taskCheckpoint{
		OriginalObjective: "Open Netflix, select AMIYA, search Breaking Bad, play",
		Milestones: []taskMilestone{
			{Name: "profile_active", Status: "verified", Detail: "AMIYA"},
			{Name: "search_submitted", Status: "verified", Detail: "Breaking Bad"},
			{Name: "playback_started", Status: "failed", Detail: "DRM blocked"},
		},
	}
	res := buildUnifiedTaskResult(phasePartiallyCompleted, "Reached Breaking Bad.", "DRM blocked", outcomePermissionFailure, cp, &unifiedTaskTelemetry{ExecutionMethod: execBrowserDOM})
	if len(res.VerifiedResults) != 2 || len(res.IncompleteMilestones) != 1 || res.IncompleteMilestones[0] != "playback_started" {
		t.Fatalf("milestones not preserved accurately: %+v", res)
	}
	if !strings.Contains(res.WindowsReply, "playback_started") {
		t.Fatalf("expected incomplete milestone named in WindowsReply: %q", res.WindowsReply)
	}
}

func TestAcceptanceH_CancellationDuringRecovery(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cfg := defaultVisualAIConfig()
	cfg.lunaEnabled = true
	cfg.decisionsEnabled = true
	cfg.apiKey = "test-key"
	cfg.provider = "openai_compatible"
	cfg.browserAgentV2Enabled = true

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = cfg
	b.aiConfig = aiConfig{maxVisualRequests: 25, maxVisualInputTokens: 40000, maxVisualTotalTokens: 50000, maxVisualCalls: 40}
	b.visualTasks = newVisualTaskManager(4, 16, time.Minute, time.Minute)
	var recoverySeen atomic.Bool
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "list_tabs":
			return commandReply{OK: true, Data: mustJSON(t, browserReplyData{
				Tabs: []struct {
					ID     int    `json:"id"`
					Title  string `json:"title"`
					Origin string `json:"origin"`
					Active bool   `json:"active"`
				}{{ID: 1, Title: "Netflix", Origin: "https://www.netflix.com", Active: true}},
			})}, true, nil
		case "observe":
			if recoverySeen.Load() {
				cancel()
				return commandReply{}, false, context.Canceled
			}
			return commandReply{OK: true, Data: mustJSON(t, browserReplyData{
				TabID: 1, DocumentID: "d1", ObservationID: "o1",
				PageURL: "https://www.netflix.com/title/1", PageTitle: "Breaking Bad - Netflix",
			})}, true, nil
		case "play_media":
			recoverySeen.Store(true)
			return commandReply{OK: false, ErrorCode: "action_verification_failed", Message: "Play failed"}, true, nil
		default:
			return commandReply{OK: true}, true, nil
		}
	}
	obj := "Open Netflix, search for Breaking Bad and play it"
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "h-cancel", obj, time.Now())
	b.runUnifiedBrowserAgent(ctx, task, classifyTask(obj, cfg))
	st := task.snapshot()
	if st.Status != phaseCancelled {
		t.Fatalf("expected task cancelled during recovery, got %+v", st)
	}
}

func TestAcceptanceI_CompoundBrowserAndWindowsWorkflow(t *testing.T) {
	b := newBridge(testToken, testAPIToken, nil)
	b.visualTasks = newVisualTaskManager(4, 16, time.Minute, time.Minute)
	var ops []string
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		ops = append(ops, cmd.Command+":"+firstNonEmpty(cmd.App, cmd.URL))
		return commandReply{OK: true, Message: "Executed " + cmd.Command}, true, nil
	}
	obj := "Open Discord and open GitHub"
	route := b.routeRequest(testDeviceID, obj)
	if len(route.CompoundSteps) != 2 {
		t.Fatalf("expected 2 compound steps, got %+v", route)
	}
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "i-cmp", obj, time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status != phaseCompleted || len(ops) != 2 {
		t.Fatalf("expected compound workflow completed with 2 ops, got status=%s ops=%v", st.Status, ops)
	}
	if st.Outcome == nil || st.Outcome.Telemetry == nil || st.Outcome.Telemetry.CompletionSemantics != "compound_verified" {
		t.Fatalf("expected compound_verified semantics, got %+v", st.Outcome)
	}
	// Ensure pure browser multi-step task is NOT mistakenly split!
	nf := b.routeRequest(testDeviceID, "Open Netflix and search for Breaking Bad")
	if len(nf.CompoundSteps) != 0 || nf.Classification.Kind != taskKindComplexBrowser {
		t.Fatalf("Netflix flow must NOT be split as compound workflow: %+v", nf)
	}
}

func TestAcceptanceJ_VerifiedPartialResultsWhenBlocked(t *testing.T) {
	b := newBridge(testToken, testAPIToken, nil)
	b.visualTasks = newVisualTaskManager(4, 16, time.Minute, time.Minute)
	step := 0
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		step++
		if step == 1 {
			return commandReply{OK: true, Message: "Started Discord."}, true, nil
		}
		return commandReply{OK: false, ErrorCode: "browser_authorization_missing", Message: "Browser Autopilot is not enabled."}, true, nil
	}
	obj := "Open Discord and open GitHub"
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "j-part", obj, time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status != phasePartiallyCompleted {
		t.Fatalf("expected partially_completed, got %+v", st)
	}
	if st.Outcome == nil || len(st.Outcome.VerifiedResults) != 1 || len(st.Outcome.IncompleteMilestones) != 1 {
		t.Fatalf("expected 1 verified and 1 incomplete milestone, got %+v", st.Outcome)
	}
	if st.Outcome.SiriReply == "" || st.Outcome.WindowsReply == "" || st.Outcome.FailureReason == "" {
		t.Fatalf("expected populated SiriReply, WindowsReply, and FailureReason: %+v", st.Outcome)
	}
}

func TestCapabilityRegistryAndLiveSessionConfig(t *testing.T) {
	spec, ok := lookupCapability("calculator_action", "")
	if !ok || spec.Backend != execNativeWindows || spec.RetryAllowed {
		t.Fatalf("unexpected calculator_action spec: ok=%t spec=%+v", ok, spec)
	}
	obsSpec, ok := lookupCapability("browser_dom_action", "observe")
	if !ok || obsSpec.Backend != execReadOnlyObserve || obsSpec.MutatesState {
		t.Fatalf("unexpected observe spec: ok=%t spec=%+v", ok, obsSpec)
	}
	// Ensure no unrestricted shell capability exists.
	if _, ok := lookupCapability("exec_shell", ""); ok {
		t.Fatal("unrestricted shell capability must never exist in registry")
	}
	cfg := liveSessionConfig{
		SessionID:       "live-1",
		DeviceID:        testDeviceID,
		Provider:        "gemini_live",
		ObservationMode: liveObserveChangeGated,
		MaxFPS:          1,
	}
	if err := cfg.validate(); err != nil {
		t.Fatalf("expected valid liveSessionConfig, got %v", err)
	}
	cfg.MaxFPS = 10
	if err := cfg.validate(); err == nil {
		t.Fatal("expected max_fps > 2 rejected")
	}
	// Ensure bridge implements liveSessionHost methods for routing and registry.
	b := newBridge(testToken, testAPIToken, nil)
	if len(b.Registry()) == 0 {
		t.Fatal("expected non-empty capability registry")
	}
	if r := b.RouteLiveUtterance(testDeviceID, "Open Discord"); r.RoutingLevel != 0 {
		t.Fatalf("expected live utterance routing to reuse Level 0, got %+v", r)
	}
	var _ = errors.New
}
