package main

import (
	"context"
	"os"
	"strings"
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
