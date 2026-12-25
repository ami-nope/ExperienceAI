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
)

func TestBrowserAgentSkipsPlannerWhenObservationFails(t *testing.T) {
	var plannerCalls atomic.Int32
	fakeLuna := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plannerCalls.Add(1)
		http.Error(w, "should never be called", http.StatusInternalServerError)
	}))
	defer fakeLuna.Close()

	logPath := filepath.Join(t.TempDir(), "obs-fail.jsonl")
	logger, err := newJSONLineLogger(logPath, 1<<20, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = logger.close() }()

	b := newBridge("ws-tok", "api-tok", logger)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.baseURL = fakeLuna.URL
	b.visualAICfg.apiKey = "secret-luna-key"
	b.visualAICfg.model = "openai/gpt-6-luna"
	b.visualAICfg.lunaModel = "openai/gpt-6-luna"
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true

	var ops []string
	b.visualExecutor = func(ctx context.Context, deviceID string, cmd command) (commandReply, bool, error) {
		ops = append(ops, cmd.Operation)
		if cmd.Operation == "list_tabs" {
			return commandReply{ID: "t", OK: true, Message: "ok", Data: mustMarshal(map[string]any{
				"execution_backend": "expaibr_dom",
				"tabs":              []map[string]any{{"id": 7, "title": "GitHub", "origin": "https://github.com", "active": true}},
			})}, true, nil
		}
		if cmd.Operation == "switch_tab" {
			return commandReply{ID: "s", OK: true, Message: "switched", Data: mustMarshal(map[string]any{
				"execution_backend": "expaibr_dom",
				"tab_id":            7,
			})}, true, nil
		}
		return commandReply{
			ID: "obs-fail", OK: false, ErrorCode: "document_unavailable",
			Message: "Document body is unavailable.",
			Data:    mustMarshal(map[string]any{"execution_backend": "expaibr_dom", "readiness_blocker": "document_unavailable"}),
		}, true, nil
	}

	task, _, err := b.visualTasks.create("owner", "dev-1", "req-obs-fail", "Find three popular browser automation repos on GitHub and report names and stars", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	c := classifyTask("Find three popular browser automation repos on GitHub and report names and stars", b.visualAICfg)
	b.runUnifiedBrowserAgent(context.Background(), task, c)

	if plannerCalls.Load() != 0 {
		t.Fatalf("expected 0 planner calls when observations fail, got %d", plannerCalls.Load())
	}
	snap := task.snapshot()
	if snap.Status == "completed" {
		t.Fatalf("expected non-completed status, got %s", snap.Status)
	}
	if snap.TerminationReason != "document_unavailable" {
		t.Fatalf("expected termination reason document_unavailable, got %q", snap.TerminationReason)
	}
	if len(ops) < 3 {
		t.Fatalf("expected observe + fallback + reconnect sequence, got ops=%v", ops)
	}

	rawLog, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	logText := string(rawLog)
	if strings.Contains(logText, "secret-luna-key") {
		t.Fatal("API key leaked into diagnostic log")
	}
	if !strings.Contains(logText, `"readiness_blocker":"document_unavailable"`) {
		t.Fatalf("expected readiness_blocker in log, got:\n%s", logText)
	}
}

func TestBrowserAgentNavigationReconciliationRecoversDestination(t *testing.T) {
	var plannerCalls atomic.Int32
	fakeLuna := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plannerCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     "resp-1",
			"status": "completed",
			"output": []map[string]any{{
				"type":      "function_call",
				"call_id":   "call-1",
				"name":      "browser_next_action",
				"arguments": `{"kind":"finish","result":"playwright (71k), puppeteer (90k), selenium (32k)","evidence":"GitHub search results: playwright 71k, puppeteer 90k, selenium 32k"}`,
			}},
			"usage": map[string]any{"input_tokens": 120, "output_tokens": 45, "total_tokens": 165},
		})
	}))
	defer fakeLuna.Close()

	logPath := filepath.Join(t.TempDir(), "nav-reconcile.jsonl")
	logger, err := newJSONLineLogger(logPath, 1<<20, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = logger.close() }()

	b := newBridge("ws-tok", "api-tok", logger)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.baseURL = fakeLuna.URL
	b.visualAICfg.apiKey = "secret-luna-key"
	b.visualAICfg.model = "openai/gpt-6-luna"
	b.visualAICfg.lunaModel = "openai/gpt-6-luna"
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true

	listCount := 0
	b.visualExecutor = func(ctx context.Context, deviceID string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "list_tabs":
			listCount++
			if listCount == 1 {
				return commandReply{ID: "l1", OK: true, Message: "ok", Data: mustMarshal(map[string]any{
					"execution_backend": "expaibr_dom",
					"tabs":              []map[string]any{{"id": 1, "title": "Blank", "origin": "https://example.com", "active": true}},
				})}, true, nil
			}
			return commandReply{ID: "l2", OK: true, Message: "ok", Data: mustMarshal(map[string]any{
				"execution_backend": "expaibr_dom",
				"tabs":              []map[string]any{{"id": 9, "title": "GitHub", "origin": "https://github.com", "active": true}},
			})}, true, nil
		case "navigate":
			return commandReply{ID: "n1", OK: false, ErrorCode: "page_loading", Message: "Page load not verified."}, true, nil
		case "observe":
			complete := true
			return commandReply{ID: "o1", OK: true, Message: "observed", Data: mustMarshal(map[string]any{
				"execution_backend":    "expaibr_dom",
				"tab_id":               9,
				"document_id":          "doc-gh-9",
				"observation_id":       "obs-1",
				"page_url":             "https://github.com/search?q=browser+automation",
				"page_title":           "GitHub Search",
				"visible_text":         "playwright 71k stars, puppeteer 90k stars, selenium 32k stars",
				"readiness_state":      "region_loading",
				"loading_indicators":   []string{"progressbar"},
				"observation_complete": complete,
			})}, true, nil
		}
		return commandReply{ID: "x", OK: false, Message: "unexpected op " + cmd.Operation}, true, nil
	}

	task, _, err := b.visualTasks.create("owner", "dev-1", "req-nav-rec", "Open GitHub and find three popular browser automation repositories", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	c := classifyTask("Open GitHub and find three popular browser automation repositories", b.visualAICfg)
	b.runUnifiedBrowserAgent(context.Background(), task, c)

	if snap := task.snapshot(); snap.Status != "completed" {
		t.Fatalf("expected completed task after navigation reconciliation, got %s (%s)", snap.Status, snap.TerminationReason)
	}
	if plannerCalls.Load() != 1 {
		t.Fatalf("expected 1 planner call after reconciliation, got %d", plannerCalls.Load())
	}
	if listCount < 2 {
		t.Fatalf("expected reconciliation list_tabs after navigate failure, got listCount=%d", listCount)
	}
}

func TestPlanBrowserTurnFunctionCallContractAndFallback(t *testing.T) {
	cases := []struct {
		name           string
		lunaStatus     int
		contentType    string
		lunaRaw        string
		wantFallback   bool
		wantParseErrIn string
	}{
		{
			name:        "valid_function_call_luna",
			lunaStatus:  http.StatusOK,
			contentType: "application/json",
			lunaRaw:     `{"id":"r-ok","status":"completed","output":[{"type":"function_call","call_id":"fc-1","name":"browser_next_action","arguments":"{\"kind\":\"act\",\"op\":\"search\",\"query\":\"browser automation\"}"}],"usage":{"input_tokens":100,"output_tokens":40,"total_tokens":140}}`,
		},
		{
			name:           "truncated_luna_falls_back_to_gemini",
			lunaStatus:     http.StatusOK,
			contentType:    "application/json",
			lunaRaw:        `{"id":"r-trunc","status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"{\"kind\":\"act\""}]}],"usage":{"input_tokens":100,"output_tokens":1200,"total_tokens":1300}}`,
			wantFallback:   true,
			wantParseErrIn: `"parse_outcome":"truncated"`,
		},
		{
			name:           "malformed_luna_falls_back_to_gemini",
			lunaStatus:     http.StatusOK,
			contentType:    "application/json",
			lunaRaw:        `{"id":"r-mal","status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"Sorry, I cannot output JSON right now."}]}],"usage":{"input_tokens":90,"output_tokens":12,"total_tokens":102}}`,
			wantFallback:   true,
			wantParseErrIn: `"parse_outcome":"malformed_json"`,
		},
		{
			name:           "sse_error_inside_http_200_falls_back_to_gemini",
			lunaStatus:     http.StatusOK,
			contentType:    "text/event-stream",
			lunaRaw:        "event: error\ndata: {\"type\":\"error\",\"error\":{\"code\":\"invalid_json_schema\",\"message\":\"schema mismatch\"}}\n\n",
			wantFallback:   true,
			wantParseErrIn: `"provider_error_code":"invalid_json_schema"`,
		},
		{
			name:           "luna_http_500_falls_back_to_gemini",
			lunaStatus:     http.StatusInternalServerError,
			contentType:    "application/json",
			lunaRaw:        `{"error":{"code":"internal_error","message":"boom"}}`,
			wantFallback:   true,
			wantParseErrIn: `"http_status":500`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var sawStrictTool atomic.Bool
			var gotReasoning string
			var gotMaxOut atomic.Int32
			fakeLuna := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var req map[string]any
				_ = json.NewDecoder(r.Body).Decode(&req)
				if maxOut, ok := req["max_output_tokens"].(float64); ok {
					gotMaxOut.Store(int32(maxOut))
				}
				if rObj, ok := req["reasoning"].(map[string]any); ok {
					if eff, ok := rObj["effort"].(string); ok {
						gotReasoning = eff
					}
				}
				if tools, ok := req["tools"].([]any); ok && len(tools) == 1 {
					if tool, ok := tools[0].(map[string]any); ok && tool["name"] == "browser_next_action" && tool["strict"] == true {
						if err := validateAzureStrictSchema(tool["parameters"].(map[string]any), "parameters"); err == nil {
							sawStrictTool.Store(true)
						}
					}
				}
				w.Header().Set("Content-Type", tc.contentType)
				w.WriteHeader(tc.lunaStatus)
				_, _ = w.Write([]byte(tc.lunaRaw))
			}))
			defer fakeLuna.Close()

			var geminiCalls atomic.Int32
			fakeGemini := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				geminiCalls.Add(1)
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"candidates": []map[string]any{{
						"finishReason": "STOP",
						"content": map[string]any{
							"role": "model",
							"parts": []map[string]any{{
								"functionCall": map[string]any{
									"name": "browser_next_action",
									"args": map[string]any{"kind": "act", "op": "search", "query": "browser automation"},
								},
							}},
						},
					}},
					"usageMetadata": map[string]any{"promptTokenCount": 80, "candidatesTokenCount": 35, "totalTokenCount": 115},
				})
			}))
			defer fakeGemini.Close()

			logPath := filepath.Join(t.TempDir(), tc.name+".jsonl")
			logger, err := newJSONLineLogger(logPath, 1<<20, 1)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = logger.close() }()

			aiCfg := defaultAIConfig()
			aiCfg.apiKey = "secret-gemini-key"
			aiCfg.endpoint = fakeGemini.URL
			b := newBridgeWithConfig("ws-tok", "api-tok", logger, aiCfg)
			b.visualAICfg = defaultVisualAIConfig()
			b.visualAICfg.provider = "openai_compatible"
			b.visualAICfg.baseURL = fakeLuna.URL
			b.visualAICfg.apiKey = "secret-luna-key"
			b.visualAICfg.model = "openai/gpt-6-luna"
			b.visualAICfg.lunaModel = "openai/gpt-6-luna"
			b.visualAICfg.lunaEnabled = true

			world := newBrowserWorldState("dev-1", "task-1", "Find browser automation repos")
			world.ObservationID = "obs-1"
			world.URL = "https://github.com/"
			world.Title = "GitHub"
			world.HasUsableObservation = true

			task, _, err := b.visualTasks.create("owner", "dev-1", "req-"+tc.name, "Find browser automation repos", time.Now())
			if err != nil {
				t.Fatal(err)
			}
			budget := visualTokenBudget{maxRequests: 10, maxInputTokens: 15000, maxTotalTokens: 20000}
			var usage tokenUsage
			plan, prov, err := b.planBrowserTurn(context.Background(), task, world, &budget, &usage, "", "")
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if !sawStrictTool.Load() {
				t.Fatal("expected outbound Luna request to include strict normalized browser_next_action tool passing validateAzureStrictSchema")
			}
			if gotReasoning != "low" {
				t.Fatalf("expected reasoning.effort=low, got %q", gotReasoning)
			}
			if gotMaxOut.Load() < 1000 {
				t.Fatalf("expected planner max_output_tokens >= 1000 within budget, got %d", gotMaxOut.Load())
			}
			if len(plan.Actions) != 1 || plan.Actions[0].Op != "search" {
				t.Fatalf("unexpected plan: %#v", plan)
			}
			if tc.wantFallback && (prov != "gemini" || geminiCalls.Load() != 1) {
				t.Fatalf("expected Gemini fallback function call, got provider=%q geminiCalls=%d", prov, geminiCalls.Load())
			}
			if !tc.wantFallback && (prov != "luna" || geminiCalls.Load() != 0) {
				t.Fatalf("expected primary Luna without fallback, got provider=%q geminiCalls=%d", prov, geminiCalls.Load())
			}

			rawLog, err := os.ReadFile(logPath)
			if err != nil {
				t.Fatal(err)
			}
			logText := string(rawLog)
			if strings.Contains(logText, "secret-luna-key") || strings.Contains(logText, "secret-gemini-key") {
				t.Fatal("API key leaked into planner diagnostic log")
			}
			if tc.wantParseErrIn != "" && !strings.Contains(logText, tc.wantParseErrIn) {
				t.Fatalf("expected %s in log, got:\n%s", tc.wantParseErrIn, logText)
			}
		})
	}
}

func TestBrowserAgentStopsImmediatelyOnPlannerSchemaFailure(t *testing.T) {
	var lunaCalls, geminiCalls atomic.Int32
	fakeLuna := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lunaCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"s1","status":"completed","output":[{"type":"function_call","call_id":"fc-bad","name":"browser_next_action","arguments":"{}"}],"usage":{"input_tokens":50,"output_tokens":10,"total_tokens":60}}`))
	}))
	defer fakeLuna.Close()

	fakeGemini := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		geminiCalls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"finishReason":"STOP","content":{"role":"model","parts":[{"functionCall":{"name":"browser_next_action","args":{}}}]}}],"usageMetadata":{"promptTokenCount":50,"candidatesTokenCount":10,"totalTokenCount":60}}`))
	}))
	defer fakeGemini.Close()

	aiCfg := defaultAIConfig()
	aiCfg.apiKey = "secret-gemini-key"
	aiCfg.endpoint = fakeGemini.URL
	b := newBridgeWithConfig("ws-tok", "api-tok", nil, aiCfg)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.baseURL = fakeLuna.URL
	b.visualAICfg.apiKey = "secret-luna-key"
	b.visualAICfg.model = "openai/gpt-6-luna"
	b.visualAICfg.lunaModel = "openai/gpt-6-luna"
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true

	b.visualExecutor = func(ctx context.Context, deviceID string, cmd command) (commandReply, bool, error) {
		return commandReply{ID: "o", OK: true, Message: "ok", Data: mustMarshal(map[string]any{
			"observation_id": "obs-1",
			"page_url":       "https://www.instagram.com/",
			"page_title":     "Instagram",
			"elements":       []map[string]any{{"name": "Profile", "role": "link", "automationId": "el_1", "enabled": true}},
		})}, true, nil
	}

	task, _, _ := b.visualTasks.create("owner", "dev-1", "req-no-spin", "Open my Profile on Instagram", time.Now())
	c := classifyTask("Open my Profile on Instagram", b.visualAICfg)
	b.runUnifiedBrowserAgent(context.Background(), task, c)

	if lunaCalls.Load() != 1 || geminiCalls.Load() != 1 {
		t.Fatalf("expected 1 Luna + 1 Gemini call without wasteful retries, got luna=%d gemini=%d", lunaCalls.Load(), geminiCalls.Load())
	}
	if snap := task.snapshot(); snap.Status != "failed" || snap.TerminationReason != "planner_malformed" {
		t.Fatalf("expected failed/planner_malformed, got %s/%s", snap.Status, snap.TerminationReason)
	}
}

func TestValidateBrowserFinishRejectsPrematureCompletion(t *testing.T) {
	world := newBrowserWorldState("dev-1", "t-1", "Open Netflix, select AMIYA, search for Breaking Bad")
	world.URL = "https://www.netflix.com/browse"
	world.Title = "Netflix"

	c := classifyTask("Open Netflix, select AMIYA, search for Breaking Bad", defaultVisualAIConfig())
	if reason := validateBrowserFinish(c, world.Memory.Objective, world, "https://www.netflix.com/browse", "Opened Netflix"); reason == "" {
		t.Fatal("expected premature finish to be rejected before profile selection and search")
	}

	world.ActiveProfile = "AMIYA"
	if reason := validateBrowserFinish(c, world.Memory.Objective, world, "AMIYA selected", "Selected AMIYA"); reason == "" {
		t.Fatal("expected premature finish to be rejected before search executed")
	}

	world.Memory.recordAction(browserActionRecord{Operation: "search", Target: "Breaking Bad", OK: true})
	if reason := validateBrowserFinish(c, world.Memory.Objective, world, "Breaking Bad results shown", "Searched Breaking Bad"); reason != "" {
		t.Fatalf("expected valid completion after profile and search verified, got %q", reason)
	}
}
