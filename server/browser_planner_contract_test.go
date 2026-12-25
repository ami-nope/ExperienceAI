package main

import (
	"context"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// TestLiveBrowserPlannerContract is the opt-in deployment acceptance gate verifying
// the EXACT production Go provider client, strict schema, response parser, and
// validator against live Luna and/or Gemini endpoints.
//
// Run on the VPS with the service environment loaded:
//
//	EXPERIENCE_LIVE_CONTRACT=1 go test -v -run '^TestLiveBrowserPlannerContract$' .
func TestLiveBrowserPlannerContract(t *testing.T) {
	if os.Getenv("EXPERIENCE_LIVE_CONTRACT") != "1" {
		t.Skip("set EXPERIENCE_LIVE_CONTRACT=1 with live provider credentials to run planner contract verification")
	}

	makeWorld := func() *browserWorldState {
		w := newBrowserWorldState("live-contract-device", "live-contract-task", "Open the Profile control.")
		w.ObservationID = "obs-live-contract-1"
		w.URL = "https://example.com/"
		w.Title = "Example App"
		w.ReadyState = "complete"
		w.HasUsableObservation = true
		w.Controls = []browserElementData{
			{AutomationID: "el_profile_1", Role: "button", Name: "Profile", Enabled: true},
			{AutomationID: "el_search_2", Role: "button", Name: "Search", Enabled: true},
			{AutomationID: "el_home_3", Role: "link", Name: "Home", Enabled: true},
			{AutomationID: "el_notif_4", Role: "button", Name: "Notifications", Enabled: true},
		}
		return w
	}

	t.Run("Luna", func(t *testing.T) {
		vCfg, err := loadVisualAIConfig(defaultAIConfig().visualTaskTimeout)
		if err != nil {
			t.Fatalf("loadVisualAIConfig: %v", err)
		}
		if !vCfg.lunaEnabled || !vCfg.terraEnabled() {
			t.Skip("Luna provider is not configured (VISUAL_AI_API_KEY / VISUAL_AI_BASE_URL)")
		}
		b := newBridge("ws", "api", nil)
		b.visualAICfg = vCfg
		b.ai = nil // Force Luna only — no silent fallback masking a broken Luna contract.

		world := makeWorld()
		task, _, err := b.visualTasks.create("owner", "live-contract-device", "contract-luna", world.Memory.Objective, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		budget := visualTokenBudget{maxRequests: 2, maxInputTokens: 8000, maxTotalTokens: 10000}
		var usage tokenUsage
		started := time.Now()
		plan, prov, err := b.planBrowserTurn(context.Background(), task, world, &budget, &usage, "", "")
		elapsed := time.Since(started)
		if err != nil {
			t.Fatalf("Luna contract failed after %s: %v", elapsed, err)
		}
		if prov != "luna" {
			t.Fatalf("expected provider luna, got %q", prov)
		}
		if len(plan.Actions) != 1 {
			t.Fatalf("expected 1 executable action, got %#v", plan)
		}
		cmd, _, valErr := b.validateAndBuildBrowserCommand(plan.Actions[0], world, world.Memory.Objective)
		if valErr != nil {
			t.Fatalf("Luna action failed validation: %v (%#v)", valErr, plan.Actions[0])
		}
		if cmd.ElementID != "el_profile_1" {
			t.Fatalf("expected element_id el_profile_1, got %q (op=%q target=%q)", cmd.ElementID, cmd.Operation, cmd.Target)
		}
		t.Logf("PASS Luna model=%s op=%s element_id=%s tokens=%d latency=%s", vCfg.lunaModel, cmd.Operation, cmd.ElementID, usage.TotalTokens, elapsed)
	})

	t.Run("Gemini", func(t *testing.T) {
		aiCfg, err := loadAIConfig()
		if err != nil {
			t.Fatalf("loadAIConfig: %v", err)
		}
		if strings.TrimSpace(aiCfg.apiKey) == "" {
			t.Skip("Gemini provider is not configured (GOOGLE_AI_API_KEY)")
		}
		b := newBridgeWithConfig("ws", "api", nil, aiCfg)
		b.visualAICfg = defaultVisualAIConfig()
		b.visualAICfg.lunaEnabled = false // Force Gemini only.

		world := makeWorld()
		task, _, err := b.visualTasks.create("owner", "live-contract-device", "contract-gemini", world.Memory.Objective, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		budget := visualTokenBudget{maxRequests: 2, maxInputTokens: 8000, maxTotalTokens: 10000}
		var usage tokenUsage
		started := time.Now()
		plan, prov, err := b.planBrowserTurn(context.Background(), task, world, &budget, &usage, "", "")
		elapsed := time.Since(started)
		if err != nil {
			t.Fatalf("Gemini contract failed after %s: %v", elapsed, err)
		}
		if prov != "gemini" {
			t.Fatalf("expected provider gemini, got %q", prov)
		}
		if len(plan.Actions) != 1 {
			t.Fatalf("expected 1 executable action, got %#v", plan)
		}
		cmd, _, valErr := b.validateAndBuildBrowserCommand(plan.Actions[0], world, world.Memory.Objective)
		if valErr != nil {
			t.Fatalf("Gemini action failed validation: %v (%#v)", valErr, plan.Actions[0])
		}
		if cmd.ElementID != "el_profile_1" {
			t.Fatalf("expected element_id el_profile_1, got %q (op=%q target=%q)", cmd.ElementID, cmd.Operation, cmd.Target)
		}
		t.Logf("PASS Gemini model=%s op=%s element_id=%s tokens=%d latency=%s", aiCfg.model, cmd.Operation, cmd.ElementID, usage.TotalTokens, elapsed)
	})
}

// TestLiveBrowserMultiStepEval is an opt-in multi-step planner evaluation using actual
// production provider clients (profile -> search -> extract -> finalize).
//
// Run on the VPS:
//
//	EXPERIENCE_LIVE_EVAL=1 go test -v -run '^TestLiveBrowserMultiStepEval$' .
func TestLiveBrowserMultiStepEval(t *testing.T) {
	if os.Getenv("EXPERIENCE_LIVE_EVAL") != "1" {
		t.Skip("set EXPERIENCE_LIVE_EVAL=1 with live provider credentials to run multi-step planner evaluation")
	}
	vCfg, err := loadVisualAIConfig(defaultAIConfig().visualTaskTimeout)
	if err != nil {
		t.Fatalf("loadVisualAIConfig: %v", err)
	}
	aiCfg, _ := loadAIConfig()
	if (!vCfg.lunaEnabled || !vCfg.terraEnabled()) && strings.TrimSpace(aiCfg.apiKey) == "" {
		t.Skip("no live planner provider configured")
	}
	b := newBridgeWithConfig("ws", "api", nil, aiCfg)
	b.visualAICfg = vCfg
	b.visualAICfg.browserAgentV2Enabled = true

	var step atomic.Int32
	b.visualExecutor = func(ctx context.Context, deviceID string, cmd command) (commandReply, bool, error) {
		switch cmd.Operation {
		case "list_tabs":
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"tabs": []map[string]any{{"id": 1, "title": "Shop", "origin": "https://www.amazon.in", "active": true}},
			})}, true, nil
		case "observe":
			if step.Load() == 0 {
				return commandReply{OK: true, Data: mustMarshal(map[string]any{
					"observation_id": "eval-1",
					"tab_id":         1,
					"page_url":       "https://www.amazon.in/",
					"page_title":     "Amazon India",
					"elements":       []map[string]any{{"name": "Search Amazon.in", "role": "searchbox", "kind": "search_input", "searchScope": "global", "automationId": "el_search", "enabled": true}},
				})}, true, nil
			}
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": "eval-2",
				"tab_id":         1,
				"page_url":       "https://www.amazon.in/s?k=RTX+4060",
				"page_title":     "Amazon.in : RTX 4060",
				"observed_query": "RTX 4060",
				"structured_data": map[string]any{
					"items": []map[string]any{
						{"kind": "product", "title": "MSI RTX 4060 Ventus", "value": "₹28,999"},
						{"kind": "product", "title": "Gigabyte RTX 4060 Eagle", "value": "₹29,499"},
					},
				},
			})}, true, nil
		case "search":
			step.Add(1)
			return commandReply{OK: true, Data: mustMarshal(map[string]any{
				"observation_id": "eval-2",
				"tab_id":         1,
				"page_url":       "https://www.amazon.in/s?k=" + cmd.Query,
				"observed_query": cmd.Query,
				"structured_data": map[string]any{
					"items": []map[string]any{
						{"kind": "product", "title": "MSI RTX 4060 Ventus", "value": "₹28,999"},
						{"kind": "product", "title": "Gigabyte RTX 4060 Eagle", "value": "₹29,499"},
					},
				},
			})}, true, nil
		}
		return commandReply{OK: true}, true, nil
	}

	task, _, err := b.visualTasks.create("owner", "eval-dev", "eval-multi", "Search Amazon India for RTX 4060 prices", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	c := classifyTask("Search Amazon India for RTX 4060 prices", b.visualAICfg)
	b.runUnifiedBrowserAgent(context.Background(), task, c)
	snap := task.snapshot()
	if snap.Status != "completed" {
		t.Fatalf("live multi-step eval failed: %s (%s) reply=%q", snap.Status, snap.TerminationReason, snap.Reply)
	}
	t.Logf("PASS live eval reply=%q telemetry=%+v", snap.Reply, snap.Telemetry)
}
