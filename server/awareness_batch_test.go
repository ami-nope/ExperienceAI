package main

import (
	"path/filepath"
	"testing"
	"time"
)

func TestFourIdBatchContinuity(t *testing.T) {
	world := &browserWorldState{
		ObservationID:        "obs-2",
		ObservationVersion:   2,
		SemanticStateVersion: "sem-abc",
		NavigationGeneration: 3,
	}

	// Cosmetic observationId/observationVersion churn with identical semanticStateVersion & navigationGeneration continues batch.
	if shouldBreakActionBatch(false, "scroll", "obs-1", "sem-abc", 3, world) {
		t.Fatal("expected batch to continue when only observationId/observationVersion changed")
	}

	// Semantic state change MUST break batch.
	if !shouldBreakActionBatch(false, "scroll", "obs-1", "sem-OLD", 3, world) {
		t.Fatal("expected batch to break when semanticStateVersion changed")
	}

	// Navigation generation change MUST break batch.
	if !shouldBreakActionBatch(false, "scroll", "obs-1", "sem-abc", 2, world) {
		t.Fatal("expected batch to break when navigationGeneration changed")
	}

	// Dialog opening MUST break batch.
	if !shouldBreakActionBatch(true, "scroll", "obs-1", "sem-abc", 3, world) {
		t.Fatal("expected batch to break when a dialog is open")
	}

	// Legacy extension (no semantic/nav versions) falls back to observationId check.
	legacy := &browserWorldState{ObservationID: "obs-2"}
	if !shouldBreakActionBatch(false, "scroll", "obs-1", "", 0, legacy) {
		t.Fatal("expected legacy fallback to break batch when observationId changed")
	}
}

func TestL0ReflexRoutingLatencyAndZeroAICalls(t *testing.T) {
	ctx := browserServiceContext{SiteURL: "https://github.com/", Service: "github", UpdatedAt: time.Now()}
	cases := []struct {
		prompt string
		wantOp string
		target string
	}{
		{"go back", "go_back", ""},
		{"go forward", "go_forward", ""},
		{"open the second one", "click_element", "ordinal:2"},
		{"click this", "click_element", "this"},
	}

	for _, tc := range cases {
		start := time.Now()
		c := classifyTaskWithContext(tc.prompt, defaultVisualAIConfig(), ctx)
		elapsed := time.Since(start)
		if !c.HasNativeCall || c.NativeCall.Name != "browser_dom_action" {
			t.Fatalf("%q: expected zero-AI browser_dom_action, got %+v", tc.prompt, c)
		}
		if elapsed > 10*time.Millisecond {
			t.Fatalf("%q: routing took %v (>10ms budget)", tc.prompt, elapsed)
		}
	}
}

func TestMemoryTiersPreferencesAndSafeRepeat(t *testing.T) {
	prefPath := filepath.Join(t.TempDir(), "prefs.json")
	store := newMemoryTierStore(prefPath)

	store.setPreference("dev-1", "browser", "brave")
	if got, ok := store.getPreference("dev-1", "Browser"); !ok || got != "brave" {
		t.Fatalf("expected saved preference brave, got %q (ok=%t)", got, ok)
	}

	// Reload from disk.
	reloaded := newMemoryTierStore(prefPath)
	if got, ok := reloaded.getPreference("dev-1", "browser"); !ok || got != "brave" {
		t.Fatalf("expected persisted preference brave, got %q (ok=%t)", got, ok)
	}

	// Session repeat must skip destructive/non-repeatable calls.
	store.recordAction("dev-1", "get status", nativeCall("get_status", map[string]any{}), true, "ok")
	store.recordAction("dev-1", "lock pc", nativeCall("power_action", map[string]any{"operation": "lock"}), true, "locked")
	store.recordAction("dev-1", "close tab", nativeCall("browser_dom_action", map[string]any{"operation": "close_tab"}), true, "closed")

	last, ok := store.lastRepeatable("dev-1")
	if !ok || last.Call.Name != "get_status" {
		t.Fatalf("expected repeatable call to be get_status (skipping lock/close_tab), got ok=%t call=%+v", ok, last.Call)
	}
}
