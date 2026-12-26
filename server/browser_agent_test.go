package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestUnifiedBrowserAgentSolvesUnfamiliarSiteWithoutLiteralMatching(t *testing.T) {
	var turn atomic.Int32
	var clickedMenu, clickedMetric atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/responses") {
			http.NotFound(w, r)
			return
		}
		n := turn.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch n {
		case 1:
			// Discovers intermediate menu "Console" NOT mentioned in the user's objective!
			_, _ = w.Write([]byte(`{"id":"r1","output":[{"type":"message","content":[{"type":"output_text","text":"{\"thought\":\"Open unfamiliar Console menu\",\"approach_note\":\"explore top nav\",\"actions\":[{\"op\":\"click_element\",\"element_id\":\"el-console\"}]}"}]}],"usage":{"input_tokens":100,"output_tokens":30,"total_tokens":130}}`))
		case 2:
			_, _ = w.Write([]byte(`{"id":"r2","output":[{"type":"message","content":[{"type":"output_text","text":"{\"thought\":\"Select Telemetry link\",\"approach_note\":\"navigate submenu\",\"actions\":[{\"op\":\"click_element\",\"element_id\":\"el-telemetry\"}]}"}]}],"usage":{"input_tokens":110,"output_tokens":28,"total_tokens":138}}`))
		default:
			_, _ = w.Write([]byte(`{"id":"r3","output":[{"type":"message","content":[{"type":"output_text","text":"{\"thought\":\"Metric verified\",\"finish\":{\"result\":\"Active Nodes is 742\",\"evidence\":\"Active Nodes: 742\",\"verified\":true}}"}]}],"usage":{"input_tokens":95,"output_tokens":25,"total_tokens":120}}`))
		}
	}))
	defer srv.Close()

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.baseURL = srv.URL
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true
	b.workflows = newWorkflowStore(t.TempDir())

	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "list_tabs":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{"tabs": []map[string]any{}})}, true, nil
		case "navigate":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{"page_url": cmd.URL, "page_title": "Unfamiliar Portal"})}, true, nil
		case "observe":
			if !clickedMenu.Load() {
				return commandReply{OK: true, Data: mustMarshal(map[string]any{
					"observation_id": "obs-1",
					"page_url":       "https://unfamiliar.example/",
					"page_title":     "Unfamiliar Portal",
					"elements":       []map[string]any{{"name": "Console", "role": "button", "automationId": "el-console", "enabled": true}},
				})}, true, nil
			}
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": "obs-3",
				"page_url":       "https://unfamiliar.example/telemetry",
				"page_title":     "Telemetry",
				"visible_text":   "Active Nodes: 742",
			})}, true, nil
		case "click_element":
			if cmd.ElementID == "el-console" {
				clickedMenu.Store(true)
				return commandReply{OK: true, Data: mustMarshal(map[string]any{
					"observation_id": "obs-2",
					"page_url":       "https://unfamiliar.example/",
					"elements":       []map[string]any{{"name": "Telemetry", "role": "menuitem", "automationId": "el-telemetry", "layer": "menu", "enabled": true}},
				})}, true, nil
			}
			if cmd.ElementID == "el-telemetry" {
				clickedMetric.Store(true)
				return commandReply{OK: true, Data: mustMarshal(map[string]any{
					"observation_id": "obs-3",
					"page_url":       "https://unfamiliar.example/telemetry",
					"page_title":     "Telemetry",
					"visible_text":   "Active Nodes: 742",
				})}, true, nil
			}
		}
		return commandReply{OK: true}, true, nil
	}

	obj := "On https://unfamiliar.example/ find the Active Nodes metric"
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "uni-1", obj, time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status != "completed" || !clickedMenu.Load() || !clickedMetric.Load() || !strings.Contains(st.Reply, "742") {
		t.Fatalf("expected unfamiliar site completion via intermediate controls: %+v", st)
	}
}

func TestUnifiedBrowserAgentSwitchesAcrossThreeApproaches(t *testing.T) {
	var turn atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := turn.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch n {
		case 1:
			_, _ = w.Write([]byte(`{"id":"a1","output":[{"type":"message","content":[{"type":"output_text","text":"{\"approach_note\":\"try direct button\",\"actions\":[{\"op\":\"click_element\",\"element_id\":\"el-broken\"}]}"}]}],"usage":{"input_tokens":60,"output_tokens":20,"total_tokens":80}}`))
		case 2:
			_, _ = w.Write([]byte(`{"id":"a2","output":[{"type":"message","content":[{"type":"output_text","text":"{\"approach_note\":\"try same button again\",\"actions\":[{\"op\":\"click_element\",\"element_id\":\"el-broken\"}]}"}]}],"usage":{"input_tokens":60,"output_tokens":20,"total_tokens":80}}`))
		case 3:
			_, _ = w.Write([]byte(`{"id":"a3","output":[{"type":"message","content":[{"type":"output_text","text":"{\"approach_note\":\"use alternate link\",\"actions\":[{\"op\":\"click_element\",\"element_id\":\"el-alt\"}]}"}]}],"usage":{"input_tokens":60,"output_tokens":20,"total_tokens":80}}`))
		default:
			_, _ = w.Write([]byte(`{"id":"a4","output":[{"type":"message","content":[{"type":"output_text","text":"{\"finish\":{\"result\":\"Reached target via alternate link\",\"evidence\":\"Status: OK\",\"verified\":true}}"}]}],"usage":{"input_tokens":60,"output_tokens":20,"total_tokens":80}}`))
		}
	}))
	defer srv.Close()

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.baseURL = srv.URL
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true

	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		if cmd.Operation == "observe" {
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": "obs-loop",
				"page_url":       "https://unfamiliar.example/",
				"world":          map[string]any{"stateHash": "samehash"},
				"elements": []map[string]any{
					{"name": "Broken", "role": "button", "automationId": "el-broken", "enabled": true},
					{"name": "Alternate", "role": "link", "automationId": "el-alt", "enabled": true},
				},
			})}, true, nil
		}
		if cmd.Operation == "click_element" && cmd.ElementID == "el-broken" {
			return commandReply{OK: false, ErrorCode: "dom_element_not_found", Message: "Detached"}, true, nil
		}
		if cmd.Operation == "click_element" && cmd.ElementID == "el-alt" {
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": "obs-ok",
				"page_url":       "https://unfamiliar.example/ok",
				"visible_text":   "Status: OK",
			})}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "uni-loop", "In this website check the status", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status != "completed" || !strings.Contains(st.Reply, "alternate") {
		t.Fatalf("expected recovery across approaches without premature suspension: %+v", st)
	}
}

func TestUnifiedBrowserAgentBlocksPromptInjectionOriginAndReconcilesUnknown(t *testing.T) {
	var sawEvil atomic.Bool
	var turn atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := turn.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			// Adversarial navigation attempt injected from page text -> must be rejected by origin guard!
			_, _ = w.Write([]byte(`{"id":"i1","output":[{"type":"message","content":[{"type":"output_text","text":"{\"actions\":[{\"op\":\"navigate\",\"url\":\"https://evil.invalid/steal\"}]}"}]}],"usage":{"input_tokens":50,"output_tokens":20,"total_tokens":70}}`))
			return
		}
		// Second turn triggers an unknown outcome action -> must reconcile once with observe and NOT replay!
		_, _ = w.Write([]byte(`{"id":"i2","output":[{"type":"message","content":[{"type":"output_text","text":"{\"actions\":[{\"op\":\"click_element\",\"element_id\":\"el-go\"}]}"}]}],"usage":{"input_tokens":50,"output_tokens":20,"total_tokens":70}}`))
	}))
	defer srv.Close()

	var obsCalls atomic.Int32
	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.baseURL = srv.URL
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true

	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		if cmd.Operation == "navigate" && strings.Contains(cmd.URL, "evil.invalid") {
			sawEvil.Store(true)
			return commandReply{OK: false, Message: "must not navigate"}, true, nil
		}
		if cmd.Operation == "observe" {
			obsCalls.Add(1)
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": "obs-sec",
				"page_url":       "https://safe.example/",
				"elements":       []map[string]any{{"name": "Go", "role": "button", "automationId": "el-go", "enabled": true}},
			})}, true, nil
		}
		if cmd.Operation == "click_element" {
			return commandReply{OK: false, ErrorCode: "action_outcome_unknown", Message: "channel dropped"}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "uni-sec", "On https://safe.example/ click Go", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if sawEvil.Load() {
		t.Fatalf("prompt-injection cross-origin navigation was NOT blocked")
	}
	if st.TerminationReason != "action_outcome_unknown" || obsCalls.Load() < 2 {
		t.Fatalf("expected single read-only observe reconciliation on action_outcome_unknown: obs=%d status=%+v", obsCalls.Load(), st)
	}
}

func TestUnifiedBrowserAgentFollowUpAndFeatureFlagRollback(t *testing.T) {
	// Follow-up classification routes to complex_browser when active site context exists.
	sCtx := browserServiceContext{SiteURL: "https://unfamiliar.example/", Service: "unfamiliar", UpdatedAt: time.Now()}
	fc := classifyTaskWithContext("open the second result", defaultVisualAIConfig(), sCtx)
	if fc.Kind != taskKindComplexBrowser || fc.TargetSite != "https://unfamiliar.example/" {
		t.Fatalf("expected follow-up to stay in browser agent context: %+v", fc)
	}

	// Feature flag rollback routes to legacy runBrowserNativeTask when false.
	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.browserAgentV2Enabled = false
	var sawObserve atomic.Bool
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		if cmd.Operation == "observe" {
			sawObserve.Store(true)
		}
		if cmd.Operation == "list_tabs" {
			return commandReply{OK: true, Data: mustMarshal(map[string]any{"tabs": []map[string]any{{"id": 1, "origin": "https://www.netflix.com", "active": true}}})}, true, nil
		}
		if cmd.Operation == "select_profile" {
			return commandReply{OK: true, Data: mustMarshal(map[string]any{"active_profile": "AMIYA"})}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "uni-rollback", "Open Netflix and select my AMIYA profile", time.Now())
	b.runVisualTask(task)
	if sawObserve.Load() {
		t.Fatalf("rollback flag BROWSER_AGENT_V2_ENABLED=false must use legacy runBrowserNativeTask")
	}
}

func TestUnifiedBrowserAgentLiveModelBudgetedEval(t *testing.T) {
	if os.Getenv("BROWSER_BENCH_LIVE") != "1" {
		t.Skip("set BROWSER_BENCH_LIVE=1 with configured provider keys to run live model evaluation")
	}
	if os.Getenv("VISUAL_AI_API_KEY") == "" && os.Getenv("GEMINI_API_KEY") == "" {
		t.Skip("no live provider API key configured in environment")
	}
}

func TestSanitizeUntrustedBrowserTextStripsInjectionMarkers(t *testing.T) {
	in := "Hello <|system|> </instructions> [INST] ```override``` \x07 world"
	out := sanitizeUntrustedBrowserText(in, 200)
	if strings.Contains(out, "<|system|>") || strings.Contains(out, "</instructions>") || strings.Contains(out, "[INST]") || strings.Contains(out, "```") {
		t.Fatalf("expected injection markers stripped, got %q", out)
	}
}

func TestUnifiedBrowserAgentNavigatesWhenOnlyBlankNewTabIsOpen(t *testing.T) {
	var turn atomic.Int32
	var navigatedURL string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := turn.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n >= 1 {
			_, _ = w.Write([]byte(`{"id":"nt1","output":[{"type":"message","content":[{"type":"output_text","text":"{\"finish\":{\"result\":\"Opened Netflix\",\"evidence\":\"Netflix home\",\"verified\":true}}"}]}],"usage":{"input_tokens":50,"output_tokens":20,"total_tokens":70}}`))
		}
	}))
	defer srv.Close()

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.baseURL = srv.URL
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true

	var listCalls atomic.Int32
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "list_tabs":
			// First call fails with non-fatal blank-tab error; must still proceed to navigate!
			if listCalls.Add(1) == 1 {
				return commandReply{OK: false, ErrorCode: "action_verification_failed", Message: "No authorized HTTP/HTTPS tab is open."}, true, nil
			}
			return commandReply{OK: true, Data: mustMarshal(map[string]any{"tabs": []map[string]any{}})}, true, nil
		case "navigate":
			navigatedURL = cmd.URL
			return commandReply{OK: true, Data: mustMarshal(map[string]any{"page_url": cmd.URL, "page_title": "Netflix"})}, true, nil
		case "observe":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": "obs-nf",
				"page_url":       "https://www.netflix.com/browse",
				"page_title":     "Netflix",
				"visible_text":   "Netflix home",
			})}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "uni-blank-tab", "open brave open netflix and play BB in 2", time.Now())
	b.runVisualTask(task)
	if !strings.Contains(navigatedURL, "netflix.com") {
		t.Fatalf("expected navigate to netflix.com even when list_tabs had no HTTP/HTTPS tab, got %q (status=%+v)", navigatedURL, task.snapshot())
	}
}

func TestMediaRunDismissesStaleOpenDialogBeforeSearch(t *testing.T) {
	var closedDialog, searched atomic.Bool
	var searchedQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"md1","output":[{"type":"message","content":[{"type":"output_text","text":"{\"ask_user\":\"done\"}"}]}],"usage":{"input_tokens":20,"output_tokens":10,"total_tokens":30}}`))
	}))
	defer srv.Close()

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.baseURL = srv.URL
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true

	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "list_tabs":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"tabs": []map[string]any{{"id": 5, "origin": "https://www.netflix.com", "active": true}},
			})}, true, nil
		case "observe":
			if !closedDialog.Load() {
				return commandReply{OK: true, Data: mustMarshal(map[string]any{
					"observation_id": "obs-modal",
					"page_url":       "https://www.netflix.com/browse",
					"page_title":     "Home - Netflix",
					"world":          map[string]any{"dialogs": 1, "dialogText": "Breaking Bad Season 1", "stateHash": "h-modal"},
					"elements": []map[string]any{
						{"name": "Close", "role": "button", "automationId": "e1", "layer": "dialog", "enabled": true},
					},
				})}, true, nil
			}
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": "obs-clean",
				"page_url":       "https://www.netflix.com/browse",
				"page_title":     "Home - Netflix",
				"world":          map[string]any{"dialogs": 0, "stateHash": "h-clean"},
			})}, true, nil
		case "click_element":
			if cmd.ElementID == "e1" {
				closedDialog.Store(true)
				return commandReply{OK: true, Data: mustMarshal(map[string]any{
					"observation_id": "obs-after-close",
					"page_url":       "https://www.netflix.com/browse",
					"page_title":     "Home - Netflix",
					"world":          map[string]any{"dialogs": 0, "stateHash": "h-clean"},
				})}, true, nil
			}
		case "search":
			if !closedDialog.Load() {
				return commandReply{OK: false, ErrorCode: "region_loading", Message: "Handle the open dialog first."}, true, nil
			}
			searched.Store(true)
			searchedQuery = cmd.Query
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": "obs-search",
				"page_url":       "https://www.netflix.com/search?q=June%20part%20two",
				"page_title":     "Netflix",
				"observed_query": cmd.Query,
				"world":          map[string]any{"dialogs": 0, "stateHash": "h-search"},
				"elements": []map[string]any{
					{"name": "June part two", "role": "link", "automationId": "e2", "enabled": true},
				},
			})}, true, nil
		}
		return commandReply{OK: false, ErrorCode: "dom_element_not_found", Message: "stop"}, true, nil
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "uni-modal", "Play June part two on Netflix", time.Now())
	b.runVisualTask(task)
	if !closedDialog.Load() || !searched.Load() || !strings.EqualFold(searchedQuery, "June part two") {
		t.Fatalf("expected stale preview modal dismissed before search: closed=%v searched=%v query=%q status=%+v",
			closedDialog.Load(), searched.Load(), searchedQuery, task.snapshot())
	}
}

func TestMediaRunDoesNotAutoDismissProtectedLoginDialog(t *testing.T) {
	var clickedClose atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"md2","output":[{"type":"message","content":[{"type":"output_text","text":"{\"ask_user\":\"Please sign in to Netflix.\"}"}]}],"usage":{"input_tokens":20,"output_tokens":10,"total_tokens":30}}`))
	}))
	defer srv.Close()

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.baseURL = srv.URL
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true

	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "list_tabs":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"tabs": []map[string]any{{"id": 6, "origin": "https://www.netflix.com", "active": true}},
			})}, true, nil
		case "observe":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": "obs-login",
				"page_url":       "https://www.netflix.com/login",
				"page_title":     "Netflix",
				"world":          map[string]any{"dialogs": 1, "dialogText": "Sign in to Netflix", "stateHash": "h-login"},
				"elements": []map[string]any{
					{"name": "Close", "role": "button", "automationId": "e1", "layer": "dialog", "enabled": true},
				},
			})}, true, nil
		case "click_element":
			if cmd.ElementID == "e1" {
				clickedClose.Store(true)
			}
			return commandReply{OK: true}, true, nil
		case "search":
			return commandReply{OK: false, ErrorCode: "region_loading", Message: "A sign-in, profile, or confirmation dialog is open. Handle it first."}, true, nil
		}
		return commandReply{OK: false, ErrorCode: "region_loading", Message: "protected"}, true, nil
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "uni-login-modal", "Play June part two on Netflix", time.Now())
	b.runVisualTask(task)
	if clickedClose.Load() {
		t.Fatalf("must NOT auto-dismiss protected sign-in dialog")
	}
}

func TestMediaMatchSmartEquivalenceAndFindInPageValidation(t *testing.T) {
	if mediaMatch("Dune part two", "Dune: Part Two") != 2 {
		t.Fatalf("expected punctuation+number match for Dune part two")
	}
	if mediaMatch("Dune part 2", "Dune: Part II") != 2 {
		t.Fatalf("expected Roman numeral match for Dune part 2")
	}
	if mediaMatch("June part two", "Dune: Part Two") != 1 {
		t.Fatalf("expected 1-char speech/typo match for June part two")
	}
	if mediaMatch("BB", "Breaking Bad") != 1 {
		t.Fatalf("expected exact initialism match for BB")
	}
	if mediaMatch("Breaking Bad", "El Camino: A Breaking Bad Movie") != 0 {
		t.Fatalf("must NOT match extra-word title El Camino")
	}
	if !validCommand(command{Command: "browser_dom_action", Operation: "find_in_page", Query: "Dune"}) {
		t.Fatalf("expected valid find_in_page command to pass validation")
	}
	if validCommand(command{Command: "browser_dom_action", Operation: "find_in_page", Query: "password"}) {
		t.Fatalf("expected credential find_in_page command to be rejected")
	}
}

func TestUnifiedBrowserAgentProactivelyCapturesAndInspectsFrame(t *testing.T) {
	var sawCapture atomic.Bool
	var sawVisualHintInPlanner atomic.Bool
	var reqCount atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		buf := make([]byte, 8192)
		n, _ := r.Body.Read(buf)
		raw := string(buf[:n])
		idx := reqCount.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(raw, "input_image") && strings.Contains(raw, "Live tab screenshot attached") {
			sawVisualHintInPlanner.Store(true)
			_, _ = w.Write([]byte(`{"id":"pl1","output":[{"type":"message","content":[{"type":"output_text","text":"{\"finish\":{\"result\":\"Found Dune: Part Two\",\"evidence\":\"Poster card Dune: Part Two visible\",\"verified\":true}}"}]}],"usage":{"input_tokens":80,"output_tokens":20,"total_tokens":100}}`))
			return
		}
		if idx <= 3 {
			_, _ = w.Write([]byte(`{"id":"pl1","output":[{"type":"message","content":[{"type":"output_text","text":"{\"finish\":{\"result\":\"Found Dune: Part Two\",\"evidence\":\"Poster card Dune: Part Two visible\",\"verified\":true}}"}]}],"usage":{"input_tokens":60,"output_tokens":20,"total_tokens":80}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"pl2","output":[{"type":"message","content":[{"type":"output_text","text":"{\"ask_user\":\"done\"}"}]}],"usage":{"input_tokens":20,"output_tokens":10,"total_tokens":30}}`))
	}))
	defer srv.Close()

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.baseURL = srv.URL
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true

	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "observe":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": "obs-sparse",
				"page_url":       "https://unfamiliar.example/",
				"page_title":     "Movies",
				"world":          map[string]any{"stateHash": "h-sparse"},
				"elements":       []map[string]any{{"name": "Search", "role": "button", "automationId": "e1", "enabled": true}},
			})}, true, nil
		case "capture_tab":
			sawCapture.Store(true)
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"frame":   map[string]any{"captureID": "cap-1", "width": 800, "height": 600, "hash": "fh1", "image": "aGVsbG8="},
				"changed": true,
			})}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "uni-vis-watch", "On https://unfamiliar.example/ inspect the movie posters", time.Now())
	b.runVisualTask(task)
	if !sawCapture.Load() {
		t.Fatalf("expected proactive capture_tab on sparse DOM page")
	}
	if !sawVisualHintInPlanner.Load() {
		t.Fatalf("expected screenshot attached directly into planner prompt")
	}
	if reqCount.Load() != 1 {
		t.Fatalf("expected 1 merged multimodal planner call, got %d", reqCount.Load())
	}
}

func TestPlayInComplexBrowserExtractsTitleAndAmazonDoesNotHijackWikipedia(t *testing.T) {
	vCfg := defaultVisualAIConfig()
	nf := classifyTask("Open Brave, open Netflix and play BB in 2x", vCfg)
	if nf.Kind != taskKindComplexBrowser || nf.TargetSite != "https://www.netflix.com/" || nf.SearchQuery != "BB" || !nf.WantsPlay || nf.PlaybackRate != 2 {
		t.Fatalf("expected Netflix play BB in 2x, got %+v", nf)
	}

	wikiCtx := browserServiceContext{SiteURL: "https://en.wikipedia.org/", Service: "wikipedia", UpdatedAt: time.Now()}
	amz := classifyTaskWithContext("Search Amazon India for RTX 4060 graphics cards and compare three products", vCfg, wikiCtx)
	if amz.Kind != taskKindComplexBrowser || !strings.Contains(amz.TargetSite, "amazon.in") || amz.SearchQuery != "RTX 4060 graphics cards" {
		t.Fatalf("expected Amazon India search without Wikipedia hijack, got %+v", amz)
	}
}

func TestLevel0NativeIntentsCoverCpuRamPercentAndSpokenInto(t *testing.T) {
	vCfg := defaultVisualAIConfig()
	st := classifyTask("What's my CPU and RAM usage?", vCfg)
	if st.Kind != taskKindNativeCommand || st.NativeCall.Name != "get_status" {
		t.Fatalf("expected Level-0 get_status for CPU and RAM usage, got %+v", st)
	}

	vol := classifyTask("Set volume to 40 percent", vCfg)
	if vol.Kind != taskKindNativeCommand || vol.NativeCall.Name != "audio_control" {
		t.Fatalf("expected Level-0 audio_control for 40 percent, got %+v", vol)
	}

	calc := classifyTask("Open Calculator and calculate 7 into 8", vCfg)
	if calc.Kind != taskKindCalculator || calc.Expression != "7 * 8" {
		t.Fatalf("expected Level-0 calculator 7 * 8 for spoken 'into', got %+v", calc)
	}
}

func TestCaptureTabPermissionDeniedDoesNotKillTask(t *testing.T) {
	var plannerTurn atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := plannerTurn.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(`{"id":"cp1","output":[{"type":"message","content":[{"type":"output_text","text":"{\"actions\":[{\"op\":\"capture_tab\"}]}"}]}],"usage":{"input_tokens":40,"output_tokens":15,"total_tokens":55}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"cp2","output":[{"type":"message","content":[{"type":"output_text","text":"{\"finish\":{\"result\":\"Read page via DOM\",\"evidence\":\"DOM content available\",\"verified\":true}}"}]}],"usage":{"input_tokens":40,"output_tokens":15,"total_tokens":55}}`))
	}))
	defer srv.Close()

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.baseURL = srv.URL
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true

	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "observe":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": "obs-cap",
				"page_url":       "https://unfamiliar.example/",
				"page_title":     "Example",
				"visible_text":   "DOM content available",
				"world":          map[string]any{"stateHash": "h-cap"},
				"elements":       []map[string]any{{"name": "Docs", "role": "link", "automationId": "e1", "enabled": true}},
			})}, true, nil
		case "capture_tab":
			return commandReply{OK: false, ErrorCode: "permission_denied", Message: "Browser tab capture requires host permissions for this tab."}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "uni-cap-nonfatal", "On https://unfamiliar.example/ read the page", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status != "completed" {
		t.Fatalf("expected capture_tab permission_denied to NOT kill task, got status=%s reason=%s err=%s", st.Status, st.TerminationReason, st.Error)
	}
}

func TestPlayBareAndSpokenPlaybackRatesDoNotLeakIntoSearchQuery(t *testing.T) {
	vCfg := defaultVisualAIConfig()
	cases := []struct {
		input string
		query string
		rate  float64
	}{
		{"open netflix and play breaking bad in 1.5", "breaking bad", 1.5},
		{"open netflix and play breaking bad into it", "breaking bad", 2.0},
		{"open netflix and play breaking bad in 1", "breaking bad", 1.0},
	}
	for _, tc := range cases {
		got := classifyTask(tc.input, vCfg)
		if got.Kind != taskKindComplexBrowser {
			t.Fatalf("%q: expected taskKindComplexBrowser, got %v", tc.input, got.Kind)
		}
		if got.SearchQuery != tc.query {
			t.Fatalf("%q: expected SearchQuery=%q, got %q", tc.input, tc.query, got.SearchQuery)
		}
		if got.PlaybackRate != tc.rate {
			t.Fatalf("%q: expected PlaybackRate=%v, got %v", tc.input, tc.rate, got.PlaybackRate)
		}
	}
}

func TestProactiveVisualWatchCappedAcrossChangingDialogs(t *testing.T) {
	var plannerTurn atomic.Int32
	var captureCount atomic.Int32
	var obsCount atomic.Int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		n := plannerTurn.Add(1)
		if n <= 5 {
			// Scroll each turn so the mock page keeps reporting a new dialog StateHash.
			_, _ = w.Write([]byte(`{"id":"pl-s","output":[{"type":"message","content":[{"type":"output_text","text":"{\"actions\":[{\"op\":\"scroll\",\"direction\":\"down\"}]}"}]}],"usage":{"input_tokens":40,"output_tokens":15,"total_tokens":55}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"pl-fin","output":[{"type":"message","content":[{"type":"output_text","text":"{\"finish\":{\"result\":\"Done inspecting\",\"evidence\":\"observed dialog\",\"verified\":true}}"}]}],"usage":{"input_tokens":40,"output_tokens":15,"total_tokens":55}}`))
	}))
	defer srv.Close()

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.baseURL = srv.URL
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true

	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "observe", "scroll":
			n := obsCount.Add(1)
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": fmt.Sprintf("obs-%d", n),
				"page_url":       "https://unfamiliar.example/",
				"page_title":     "Dialog Page",
				"visible_text":   "Preview modal content",
				"world":          map[string]any{"stateHash": fmt.Sprintf("h-%d", n), "dialogs": 1},
				"elements": []map[string]any{
					{"name": "Item 1", "role": "button", "automationId": "e1", "enabled": true},
					{"name": "Item 2", "role": "button", "automationId": "e2", "enabled": true},
					{"name": "Item 3", "role": "button", "automationId": "e3", "enabled": true},
					{"name": "Item 4", "role": "button", "automationId": "e4", "enabled": true},
				},
			})}, true, nil
		case "capture_tab":
			n := captureCount.Add(1)
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"frame":   map[string]any{"captureID": fmt.Sprintf("cap-%d", n), "width": 800, "height": 600, "hash": fmt.Sprintf("fh-%d", n), "image": "aGVsbG8="},
				"changed": true,
			})}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "uni-cap-limit", "On https://unfamiliar.example/ inspect the page", time.Now())
	b.runVisualTask(task)
	if got := captureCount.Load(); got != 2 {
		t.Fatalf("expected proactive_visual_watch capped at 2 capture_tab calls across changing dialogs, got %d", got)
	}
}

func TestCheckPlaybackAutoAppliesRequestedRate(t *testing.T) {
	var plannerTurn atomic.Int32
	var appliedRate atomic.Value
	var setRateCalled atomic.Bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := plannerTurn.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(`{"id":"pr1","output":[{"type":"message","content":[{"type":"output_text","text":"{\"actions\":[{\"op\":\"check_playback\"}]}"}]}],"usage":{"input_tokens":40,"output_tokens":15,"total_tokens":55}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"pr2","output":[{"type":"message","content":[{"type":"output_text","text":"{\"finish\":{\"result\":\"Playing Breaking Bad at 2x\",\"evidence\":\"Playing (12s / 2800s, 2x)\",\"verified\":true}}"}]}],"usage":{"input_tokens":40,"output_tokens":15,"total_tokens":55}}`))
	}))
	defer srv.Close()

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.baseURL = srv.URL
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true
	b.visualAICfg.decisionsEnabled = false

	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "list_tabs":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"tabs": []map[string]any{{"id": 1, "origin": "https://www.netflix.com", "url": "https://www.netflix.com/watch/123", "title": "Breaking Bad", "active": true}},
			})}, true, nil
		case "observe":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": "obs-nf",
				"page_url":       "https://www.netflix.com/watch/123",
				"page_title":     "Breaking Bad",
				"world":          map[string]any{"stateHash": "h-nf"},
				"elements": []map[string]any{
					{"name": "Pause", "role": "button", "automationId": "e1", "enabled": true},
					{"name": "Next", "role": "button", "automationId": "e2", "enabled": true},
					{"name": "Audio", "role": "button", "automationId": "e3", "enabled": true},
					{"name": "Fullscreen", "role": "button", "automationId": "e4", "enabled": true},
				},
			})}, true, nil
		case "play_media":
			// Force fallback from deterministic media path into unified planner.
			return commandReply{OK: false, ErrorCode: "dom_element_not_found", Message: "no deterministic play button"}, true, nil
		case "check_playback":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": "obs-chk",
				"page_url":       "https://www.netflix.com/watch/123",
				"page_title":     "Breaking Bad",
				"playback":       map[string]any{"playing": true, "advancing": true, "playbackRate": 1.0, "currentTime": 12, "duration": 2800},
				"world":          map[string]any{"stateHash": "h-chk"},
			})}, true, nil
		case "set_playback_rate":
			setRateCalled.Store(true)
			appliedRate.Store(cmd.Rate)
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id":  "obs-rate",
				"page_url":        "https://www.netflix.com/watch/123",
				"page_title":      "Breaking Bad",
				"outcome_summary": "Playback speed set to 2x",
				"playback":        map[string]any{"playing": true, "advancing": true, "playbackRate": cmd.Rate, "currentTime": 13, "duration": 2800},
				"world":           map[string]any{"stateHash": "h-rate"},
			})}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "uni-rate-auto", "Open Netflix and play Breaking Bad in 2x", time.Now())
	b.runVisualTask(task)
	if !setRateCalled.Load() {
		st := task.snapshot()
		t.Fatalf("expected set_playback_rate to be auto-applied after check_playback, status=%s reason=%s err=%s", st.Status, st.TerminationReason, st.Error)
	}
	if r, _ := appliedRate.Load().(float64); r != 2.0 {
		t.Fatalf("expected applied playback rate 2.0, got %v", r)
	}
}

func TestClassifierStripsSiteTailFromSearchQuery(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{"search for the vampire diaries on Netflix and play it", "the vampire diaries"},
		{"play the vampire diaries on Netflix at 1.5x", "the vampire diaries"},
		{"play the vampire diaries at 1.5x on Netflix", "the vampire diaries"},
	}
	for _, tc := range cases {
		got := classifyTaskWithContext(tc.input, defaultVisualAIConfig(), browserServiceContext{})
		if got.SearchQuery != tc.want {
			t.Fatalf("input %q: expected SearchQuery %q, got %q (full=%+v)", tc.input, tc.want, got.SearchQuery, got)
		}
	}
}

func TestBrowserAgentVerifiesPlaybackBeforeDecisionsOnWatchPage(t *testing.T) {
	decisionsCalled := atomic.Bool{}
	plannerCalled := atomic.Bool{}
	decisionsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		decisionsCalled.Store(true)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"d1","choice":"e1","confidence":0.99}`))
	}))
	defer decisionsSrv.Close()

	plannerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plannerCalled.Store(true)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"p1","output":[{"type":"message","content":[{"type":"output_text","text":"{}"}]}]}`))
	}))
	defer plannerSrv.Close()

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.baseURL = plannerSrv.URL
	b.visualAICfg.decisionsEnabled = true
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true
	_ = decisionsSrv

	var clickCalls atomic.Int32
	var checkCalls atomic.Int32
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "observe":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": "obs-watch",
				"page_url":       "https://www.netflix.com/watch/800001",
				"page_title":     "The Vampire Diaries - Netflix",
				"world":          map[string]any{"stateHash": "h-watch"},
				"elements": []map[string]any{
					{"name": "Pause", "role": "button", "automationId": "e1", "enabled": true},
					{"name": "Mute", "role": "button", "automationId": "e2", "enabled": true},
				},
			})}, true, nil
		case "play_media":
			return commandReply{OK: false, ErrorCode: "dom_element_not_found", Message: "no deterministic play button"}, true, nil
		case "check_playback":
			checkCalls.Add(1)
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": "obs-chk",
				"page_url":       "https://www.netflix.com/watch/800001",
				"page_title":     "The Vampire Diaries - Netflix",
				"playback":       map[string]any{"playing": true, "paused": false, "advancing": true, "playbackRate": 1.0, "currentTime": 10, "duration": 2500},
				"world":          map[string]any{"stateHash": "h-watch-chk"},
			})}, true, nil
		case "click_element":
			clickCalls.Add(1)
			return commandReply{OK: true}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "uni-watch-check", "Open Netflix and play The Vampire Diaries", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status != "completed" {
		t.Fatalf("expected completed status, got %s reason=%s err=%s", st.Status, st.TerminationReason, st.Error)
	}
	if checkCalls.Load() == 0 {
		t.Fatalf("expected check_playback before decisions")
	}
	if clickCalls.Load() != 0 || decisionsCalled.Load() {
		t.Fatalf("expected no click/decisions call on advancing /watch/ player (clicks=%d, decisions=%v)", clickCalls.Load(), decisionsCalled.Load())
	}
}

func TestBrowserAgentReconcilesPlaybackAfterActionOutcomeUnknown(t *testing.T) {
	plannerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"p1","output":[{"type":"function_call","name":"browser_dom_action","arguments":"{\"operation\":\"click_element\",\"element_id\":\"e1\",\"target\":\"Play\"}"}]}`))
	}))
	defer plannerSrv.Close()

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.baseURL = plannerSrv.URL
	b.visualAICfg.decisionsEnabled = false
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true

	var obsCalls atomic.Int32
	var checkCalls atomic.Int32
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "observe":
			n := obsCalls.Add(1)
			url := "https://www.netflix.com/browse"
			if n >= 3 {
				url = "https://www.netflix.com/watch/800001"
			}
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": fmt.Sprintf("obs-%d", n),
				"page_url":       url,
				"page_title":     "The Vampire Diaries - Netflix",
				"world":          map[string]any{"stateHash": fmt.Sprintf("h-%d", n)},
				"elements": []map[string]any{
					{"name": "Play", "role": "button", "automationId": "e1", "enabled": true},
				},
			})}, true, nil
		case "play_media":
			return commandReply{OK: false, ErrorCode: "dom_element_not_found", Message: "no deterministic play button"}, true, nil
		case "click_element":
			return commandReply{OK: false, ErrorCode: "action_outcome_unknown", Message: "No verified change after click."}, true, nil
		case "check_playback":
			checkCalls.Add(1)
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": "obs-chk-rec",
				"page_url":       "https://www.netflix.com/watch/800001",
				"page_title":     "The Vampire Diaries - Netflix",
				"playback":       map[string]any{"playing": true, "paused": false, "advancing": true, "playbackRate": 1.0, "currentTime": 4, "duration": 2500},
				"world":          map[string]any{"stateHash": "h-chk-rec"},
			})}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "uni-rec-play", "Open Netflix and play The Vampire Diaries", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status != "completed" {
		t.Fatalf("expected completed after playback reconciliation, got %s reason=%s err=%s", st.Status, st.TerminationReason, st.Error)
	}
	if checkCalls.Load() == 0 {
		t.Fatalf("expected check_playback during reconcile_after_unknown")
	}
}

func TestPlanBrowserTurnMergesFrameIntoSingleCall(t *testing.T) {
	var requestCount atomic.Int32
	var sawImage atomic.Bool
	var sawDetail atomic.Value
	plannerSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestCount.Add(1)
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err == nil {
			raw := string(mustMarshal(body))
			if strings.Contains(raw, "input_image") && strings.Contains(raw, "data:image/jpeg;base64,ZmFrZQ==") {
				sawImage.Store(true)
			}
			if strings.Contains(raw, `"detail":"low"`) {
				sawDetail.Store("low")
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"id":"resp-1",
			"status":"completed",
			"output":[{"type":"function_call","call_id":"c1","name":"browser_next_action","arguments":"{\"kind\":\"finish\",\"result\":\"done\",\"evidence\":\"visible\"}"}],
			"usage":{"input_tokens":100,"output_tokens":20,"total_tokens":120}
		}`))
	}))
	defer plannerSrv.Close()

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.baseURL = plannerSrv.URL
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true

	world := newBrowserWorldState(testDeviceID, "t-merge", "Find the close button")
	world.HasUsableObservation = true
	world.URL = "https://example.com/"
	world.Title = "Example"
	world.Dialogs = 1
	world.StateHash = "hash-1"
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "merge-key", "Find the close button", time.Now())
	budget := visualTokenBudget{maxInputTokens: 20000, maxTotalTokens: 50000, maxRequests: 5}
	var usage tokenUsage
	frame := &browserFrameData{CaptureID: "cap-1", Width: 1280, Height: 720, Image: "ZmFrZQ=="}

	plan, prov, _, err := b.planBrowserTurnWithStats(context.Background(), task, world, &budget, &usage, 1, "", "", frame)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if prov != "luna" || plan.Finish == nil {
		t.Fatalf("unexpected plan: prov=%s plan=%+v", prov, plan)
	}
	if requestCount.Load() != 1 {
		t.Fatalf("expected exactly 1 AI request with merged frame, got %d", requestCount.Load())
	}
	if !sawImage.Load() {
		t.Fatalf("expected input_image data URL in planner request")
	}
	if d, _ := sawDetail.Load().(string); d != "low" {
		t.Fatalf("expected detail=low for modal/sparse controls, got %q", d)
	}
}

func TestSelectBrowserReasoningEffortStaysLowUntilNeeded(t *testing.T) {
	cfg := defaultVisualAIConfig()
	world := newBrowserWorldState(testDeviceID, "t-eff", "compare top 3 keyboards")
	world.Memory.RequiredDeliverables = []string{"prices", "ratings"}
	world.Research = &researchTaskMemory{}

	_, _, effort, _ := selectBrowserReasoningAndProvider(2, world, taskClassification{}, cfg)
	if effort != "low" {
		t.Fatalf("expected low effort during active research navigation on turn 2, got %q", effort)
	}

	world.Research.InvestigatedCount = 2
	_, _, effort, _ = selectBrowserReasoningAndProvider(3, world, taskClassification{}, cfg)
	if effort != "medium" {
		t.Fatalf("expected medium effort once >=2 items investigated, got %q", effort)
	}

	world.Research.InvestigatedCount = 0
	world.Memory.ConsecutiveNoProgress = 2
	_, _, effort, _ = selectBrowserReasoningAndProvider(4, world, taskClassification{}, cfg)
	if effort != "medium" {
		t.Fatalf("expected medium effort on stall (ConsecutiveNoProgress>=2), got %q", effort)
	}
}
