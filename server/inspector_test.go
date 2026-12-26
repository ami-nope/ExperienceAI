package main

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentInspector_StepsRepeatedWastedSanitizeAndCompare(t *testing.T) {
	persist := filepath.Join(t.TempDir(), "inspector.jsonl")
	store := newAgentInspectorStore(persist)

	// Version v1 trace with repeated step + wasted AI call + secret in objective/input.
	store.version = "v1"
	store.beginTask("t1", "dev-1", "Open Netflix Bearer secret1234567890", "browser_agent:Netflix", "L2/L3", "expaibr_dom")
	store.recordStep("t1", inspectorStep{
		Label: "Resolve browser tab", Operation: "list_tabs", OK: true,
		DurationMS: 34, NetworkMS: 12, ExpectedOutcome: "tabs_listed", ObservedOutcome: "6 tabs",
	})
	store.recordStep("t1", inspectorStep{
		Label: "Resolve browser tab", Operation: "list_tabs", OK: true,
		DurationMS: 31, NetworkMS: 10, ExpectedOutcome: "tabs_listed", ObservedOutcome: "6 tabs",
	})
	store.recordAICall("t1", inspectorAICall{
		Provider: "decisions", Model: "gpt-6-luna-decisions", Tier: "L2",
		LatencyMS: 210, PromptTokens: 300, CandidateTokens: 0, TotalTokens: 300,
		EstimatedCostINR: 0.05, InputSummary: "api_key=sk-12345678901234567890",
		OutputSummary: "below threshold", ParseOutcome: "decision_failed", FallbackReason: "decision_failed",
	})
	store.recordAICall("t1", inspectorAICall{
		Provider: "luna", Model: "gpt-6-luna", Tier: "L3",
		LatencyMS: 720, PromptTokens: 500, CandidateTokens: 40, TotalTokens: 540,
		EstimatedCostINR: 0.12, InputSummary: "user@example.com", OutputSummary: "click Resume", ParseOutcome: "ok",
	})
	tr1 := store.finishTask("t1", "completed", "Playing Breaking Bad")
	if tr1 == nil {
		t.Fatal("expected completed trace")
	}
	if tr1.RepeatedActions != 1 {
		t.Fatalf("expected 1 repeated action, got %d", tr1.RepeatedActions)
	}
	if tr1.TotalTokens != 840 || tr1.WastedTokens != 300 || tr1.TotalAICalls != 2 {
		t.Fatalf("unexpected token totals: total=%d wasted=%d calls=%d", tr1.TotalTokens, tr1.WastedTokens, tr1.TotalAICalls)
	}

	md := renderInspectorMarkdown(*tr1)
	if strings.Contains(md, "secret1234567890") || strings.Contains(md, "sk-12345678901234567890") || strings.Contains(md, "user@example.com") {
		t.Fatalf("sanitized markdown leaked secrets:\n%s", md)
	}
	if !strings.Contains(md, "REPEATED") || !strings.Contains(md, "YES") {
		t.Fatalf("expected REPEATED and WASTED=YES flags in markdown:\n%s", md)
	}

	// Version v2 trace (faster, fewer tokens, no wasted calls).
	store.version = "v2"
	store.beginTask("t2", "dev-1", "Open Netflix and play Breaking Bad", "browser_agent:Netflix", "L2", "expaibr_dom")
	store.recordStep("t2", inspectorStep{Label: "Start playback", Operation: "play_media", OK: true, DurationMS: 400, NetworkMS: 40})
	store.recordAICall("t2", inspectorAICall{
		Provider: "luna", Model: "gpt-6-luna", Tier: "L3",
		LatencyMS: 300, PromptTokens: 320, CandidateTokens: 20, TotalTokens: 340,
		EstimatedCostINR: 0.06, ParseOutcome: "ok",
	})
	store.finishTask("t2", "completed", "Playing")

	cmp := store.compareVersions("v1", "v2")
	if cmp.DeltaTokens != -500 {
		t.Fatalf("expected delta tokens -500, got %.1f", cmp.DeltaTokens)
	}
	if cmp.DeltaAICalls != -1 {
		t.Fatalf("expected delta AI calls -1, got %.2f", cmp.DeltaAICalls)
	}
	cmpMd := renderVersionComparisonMarkdown(cmp)
	if !strings.Contains(cmpMd, "v1") || !strings.Contains(cmpMd, "v2") {
		t.Fatalf("unexpected comparison markdown:\n%s", cmpMd)
	}

	// Reload persisted history from disk.
	reloaded := newAgentInspectorStore(persist)
	if len(reloaded.list("", 10)) != 2 {
		t.Fatalf("expected 2 reloaded traces, got %d", len(reloaded.list("", 10)))
	}
}

func TestAgentInspector_HTTPEndpoints(t *testing.T) {
	b := newBridge(testToken, testAPIToken, nil)
	b.inspector.beginTask("http-t1", "dev-1", "Go back", "L0:go_back", "L0", "native")
	b.inspector.recordStep("http-t1", inspectorStep{Label: "Go back", Operation: "go_back", OK: true, DurationMS: 18})
	b.inspector.finishTask("http-t1", "completed", "Navigated back")

	srv := httptest.NewServer(b.routes())
	defer srv.Close()

	req, _ := http.NewRequest("GET", srv.URL+"/api/v1/inspector/tasks/http-t1/export.md", nil)
	req.Header.Set("Authorization", "Bearer "+testAPIToken)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/markdown") {
		t.Fatalf("expected text/markdown, got %q", ct)
	}
}
