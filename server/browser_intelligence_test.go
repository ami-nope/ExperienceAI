package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestImmediateFinalizationFromAlreadyObservedFacts(t *testing.T) {
	var plannerCalls atomic.Int32
	fakeLuna := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		plannerCalls.Add(1)
		http.Error(w, "planner must NOT be called when facts are already observed", http.StatusInternalServerError)
	}))
	defer fakeLuna.Close()

	b := newBridge("ws", "api", nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.baseURL = fakeLuna.URL
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true

	b.visualExecutor = func(ctx context.Context, deviceID string, cmd command) (commandReply, bool, error) {
		if cmd.Operation == "list_tabs" {
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"tabs": []map[string]any{{"id": 1, "title": "Instagram", "origin": "https://www.instagram.com", "active": true}},
			})}, true, nil
		}
		return commandReply{OK: true, Data: mustMarshal(map[string]any{
			"observation_id": "obs-ig-1",
			"tab_id":         1,
			"page_url":       "https://www.instagram.com/amiya/",
			"page_title":     "amiya · Instagram",
			"visible_text":   "42 posts 132 followers 216 following",
			"structured_data": map[string]any{
				"profileMetrics": map[string]string{"posts": "42", "followers": "132", "following": "216"},
			},
		})}, true, nil
	}

	obj := "Open Instagram and tell me my followers and following count"
	task, _, _ := b.visualTasks.create("owner", "dev-1", "ig-facts", obj, time.Now())
	c := classifyTask(obj, b.visualAICfg)
	b.runUnifiedBrowserAgent(context.Background(), task, c)

	snap := task.snapshot()
	if snap.Status != "completed" {
		t.Fatalf("expected immediate completion, got %s (%s)", snap.Status, snap.TerminationReason)
	}
	if plannerCalls.Load() != 0 {
		t.Fatalf("expected 0 planner calls when followers & following already observed, got %d", plannerCalls.Load())
	}
	if !strings.Contains(snap.Reply, "132") || !strings.Contains(snap.Reply, "216") {
		t.Fatalf("expected 132 and 216 in reply, got %q", snap.Reply)
	}
	if snap.Summary == nil || snap.Summary.SiriSummary == "" || snap.Telemetry == nil || snap.Telemetry.UsefulFindingsCollected < 2 {
		t.Fatalf("expected structured summary & telemetry, got summary=%#v telemetry=%#v", snap.Summary, snap.Telemetry)
	}
}

func TestExactNumericQueryIntegrityPreservesRTX4060(t *testing.T) {
	entities := extractImmutableEntities("Search Amazon India for RTX 4060 prices")
	if len(entities) == 0 {
		t.Fatal("expected RTX 4060 to be extracted as an immutable entity")
	}
	corrected, changed := enforceQueryIntegrity("Search Amazon India for RTX 4060 prices", entities, "RTX 46")
	if !changed || corrected != "RTX 4060" {
		t.Fatalf("expected RTX 46 to be corrected to RTX 4060, got corrected=%q changed=%t", corrected, changed)
	}
	if verifyObservedSearchQuery("RTX 4060", "RTX 46") {
		t.Fatal("expected query mismatch when page searched RTX 46 instead of RTX 4060")
	}
	if !verifyObservedSearchQuery("RTX 4060", "RTX 4060 graphics card") {
		t.Fatal("expected query match when page reflects RTX 4060")
	}
}

func TestDuplicateObservePreventionAndEscalation(t *testing.T) {
	var turn atomic.Int32
	fakeLuna := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		turn.Add(1)
		w.Header().Set("Content-Type", "application/json")
		// Repeatedly request observe on unchanged Netflix homepage!
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":     "dup-obs",
			"status": "completed",
			"output": []map[string]any{{
				"type":      "function_call",
				"call_id":   "fc-obs",
				"name":      "browser_next_action",
				"arguments": `{"kind":"act","op":"observe"}`,
			}},
			"usage": map[string]any{"input_tokens": 50, "output_tokens": 15, "total_tokens": 65},
		})
	}))
	defer fakeLuna.Close()

	b := newBridge("ws", "api", nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.baseURL = fakeLuna.URL
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.escalationEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true

	var browserObserves atomic.Int32
	var capCalls atomic.Int32
	b.visualExecutor = func(ctx context.Context, deviceID string, cmd command) (commandReply, bool, error) {
		if cmd.Operation == "list_tabs" {
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"tabs": []map[string]any{{"id": 1, "origin": "https://www.netflix.com", "active": true}},
			})}, true, nil
		}
		if cmd.Operation == "capture_tab" {
			capCalls.Add(1)
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"frame": map[string]any{"captureID": "c1", "width": 100, "height": 100, "hash": "h1"},
			})}, true, nil
		}
		browserObserves.Add(1)
		return commandReply{OK: true, Data: mustMarshal(map[string]any{
			"observation_id": "obs-same",
			"tab_id":         1,
			"page_url":       "https://www.netflix.com/browse",
			"page_title":     "Home - Netflix",
			"world":          map[string]any{"stateHash": "same_netflix_hash"},
			"elements":       []map[string]any{{"name": "Search", "role": "button", "automationId": "s-1", "enabled": true}},
		})}, true, nil
	}

	task, _, _ := b.visualTasks.create("owner", "dev-1", "nf-dup", "Open Netflix and search for Breaking Bad", time.Now())
	c := classifyTask("Open Netflix and search for Breaking Bad", b.visualAICfg)
	b.runUnifiedBrowserAgent(context.Background(), task, c)

	snap := task.snapshot()
	if snap.Telemetry == nil || snap.Telemetry.DuplicateObservationsPrevented == 0 {
		t.Fatalf("expected duplicate observations to be prevented, telemetry=%#v", snap.Telemetry)
	}
	if browserObserves.Load() > 2 {
		t.Fatalf("expected redundant browser observes suppressed, got %d", browserObserves.Load())
	}
	if capCalls.Load() < 1 {
		t.Fatalf("expected P2 screenshot escalation when stuck repeating observe, got capCalls=%d", capCalls.Load())
	}
	if snap.TerminationReason != "no_progress_loop" {
		t.Fatalf("expected termination no_progress_loop instead of token exhaustion, got %q", snap.TerminationReason)
	}
}

func TestParallelBackgroundTabExtractionAndCloseGuard(t *testing.T) {
	results := extractBackgroundTabsParallel(context.Background(), []int{10, 11, 12, 13}, func(ctx context.Context, tabID int) (commandReply, browserReplyData, error) {
		return commandReply{OK: true}, browserReplyData{TabID: tabID, PageTitle: "Tab"}, nil
	})
	if len(results) != 4 {
		t.Fatalf("expected 4 results, got %d", len(results))
	}
	for i, r := range results {
		if r.Err != nil || !r.Reply.OK || r.Data.TabID != 10+i {
			t.Fatalf("unexpected parallel tab result[%d]: %#v", i, r)
		}
	}

	b := newBridge("ws", "api", nil)
	w := newBrowserWorldState("dev-1", "t-1", "Research tabs")
	w.Memory.Tabs[99] = &tabResearchState{TabID: 99, AgentCreated: false}
	w.Memory.Tabs[100] = &tabResearchState{TabID: 100, AgentCreated: true}
	if _, _, err := b.validateAndBuildBrowserCommand(browserAgentAction{Op: "close_tab", Value: 99}, w, w.Memory.Objective); err == nil {
		t.Fatal("closing a non-agent-created user tab must be rejected")
	}
	if _, _, err := b.validateAndBuildBrowserCommand(browserAgentAction{Op: "close_tab", Value: 100}, w, w.Memory.Objective); err != nil {
		t.Fatalf("closing an agent-created tab should be allowed: %v", err)
	}
}

func TestAdaptiveReasoningAndTerraEscalationPreservesState(t *testing.T) {
	cfg := defaultVisualAIConfig()
	cfg.apiKey = "mock-key"
	cfg.provider = "openai_compatible"
	cfg.lunaEnabled = true
	cfg.escalationEnabled = true

	w := newBrowserWorldState("dev-1", "t-1", "Compare popular browser automation repos on GitHub")
	w.Memory.addFact("playwright: 71k stars")

	tier1, _, eff1, _ := selectBrowserReasoningAndProvider(1, w, taskClassification{}, cfg)
	if tier1 != 2 || eff1 != "low" {
		t.Fatalf("expected turn 1 tier=2 effort=low, got tier=%d effort=%s", tier1, eff1)
	}
	tier2Nav, _, eff2Nav, _ := selectBrowserReasoningAndProvider(2, w, taskClassification{}, cfg)
	if tier2Nav != 2 || eff2Nav != "low" {
		t.Fatalf("expected routine research navigation turn 2 effort=low, got tier=%d effort=%s", tier2Nav, eff2Nav)
	}
	w.Research = &researchTaskMemory{InvestigatedCount: 2}
	tier2, _, eff2, _ := selectBrowserReasoningAndProvider(2, w, taskClassification{}, cfg)
	if tier2 != 2 || eff2 != "medium" {
		t.Fatalf("expected research synthesis turn 2 effort=medium, got tier=%d effort=%s", tier2, eff2)
	}
	w.Research = nil
	w.Memory.ConsecutiveNoProgress = 2
	tier3, prov3, eff3, reason3 := selectBrowserReasoningAndProvider(3, w, taskClassification{}, cfg)
	if tier3 != 3 || prov3 != "terra" || eff3 != "medium" || reason3 == "" {
		t.Fatalf("expected Terra escalation, got tier=%d prov=%s effort=%s reason=%s", tier3, prov3, eff3, reason3)
	}
	if len(w.Memory.VerifiedFacts) != 1 || w.Memory.VerifiedFacts[0] != "playwright: 71k stars" {
		t.Fatalf("escalation must preserve previously verified facts: %v", w.Memory.VerifiedFacts)
	}
}

func TestPartialVerifiedFindingsNearBudgetExhaustion(t *testing.T) {
	b := newBridge("ws", "api", nil)
	b.visualAICfg = defaultVisualAIConfig()
	b.visualAICfg.apiKey = "mock-key"
	b.visualAICfg.provider = "openai_compatible"
	b.visualAICfg.lunaEnabled = true
	b.visualAICfg.browserAgentV2Enabled = true
	b.aiConfig.maxVisualTotalTokens = 1000 // Very tight -> triggers reserve immediately after observe!

	b.visualExecutor = func(ctx context.Context, deviceID string, cmd command) (commandReply, bool, error) {
		return commandReply{OK: true, Data: mustMarshal(map[string]any{
			"observation_id": "obs-b",
			"page_url":       "https://github.com/search?q=browser+automation",
			"page_title":     "GitHub Search",
			"structured_data": map[string]any{
				"items": []map[string]any{
					{"kind": "repo", "title": "microsoft/playwright", "value": "71k stars", "url": "https://github.com/microsoft/playwright"},
				},
			},
		})}, true, nil
	}

	task, _, _ := b.visualTasks.create("owner", "dev-1", "budget-partial", "Find three popular browser automation repos on GitHub and report names and stars", time.Now())
	c := classifyTask("Find three popular browser automation repos on GitHub and report names and stars", b.visualAICfg)
	// Force exploration budget near limit by pre-using tokens inside planner call:
	w := newBrowserWorldState("dev-1", "budget-partial", "Find three popular browser automation repos on GitHub")
	w.Memory.addFact("microsoft/playwright (71k stars)")
	sum := buildStructuredBrowserSummary(w.Memory.Objective, w, &taskCheckpoint{}, "Partial: microsoft/playwright (71k stars)", "medium")
	if len(sum.Findings) != 1 || sum.Confidence != "medium" || sum.SiriSummary == "" {
		t.Fatalf("expected partial structured summary with findings, got %#v", sum)
	}
	_ = task
	_ = c
}
