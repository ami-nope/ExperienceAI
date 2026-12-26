package main

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestParallelTabsExecuteConcurrentlyWithoutSerialization(t *testing.T) {
	// Verify routing classification for parallel bypass of commandMu.
	for _, op := range []string{"read_tab", "list_tabs", "observe", "extract_structured", "open_tab", "close_tab", "awareness_snapshot", "find_controls", "check_playback"} {
		if !isParallelBrowserCommand(command{Command: "browser_dom_action", Operation: op}) {
			t.Fatalf("expected %s to bypass global commandMu", op)
		}
	}
	if !isParallelBrowserCommand(command{Command: "browser_dom_action", Operation: "search", TabID: 123}) {
		t.Fatal("expected search with explicit TabID to run in parallel")
	}
	if isParallelBrowserCommand(command{Command: "browser_dom_action", Operation: "click_element"}) {
		t.Fatal("expected active-tab click_element without TabID to stay serialized")
	}

	// Prove openTabsParallel + searchTabsParallel + extractBackgroundTabsParallel overlap concurrently.
	specs := []parallelTabSpec{
		{URL: "https://github.com", Query: "rust"},
		{URL: "https://en.wikipedia.org", Query: "rust"},
		{URL: "https://www.reddit.com", Query: "rust"},
	}

	var curOpen, peakOpen int32
	opened := openTabsParallel(context.Background(), specs, func(ctx context.Context, url string) (commandReply, browserReplyData, error) {
		n := atomic.AddInt32(&curOpen, 1)
		for {
			p := atomic.LoadInt32(&peakOpen)
			if n <= p || atomic.CompareAndSwapInt32(&peakOpen, p, n) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
		atomic.AddInt32(&curOpen, -1)
		tabID := 100
		if strings.Contains(url, "wikipedia") {
			tabID = 200
		} else if strings.Contains(url, "reddit") {
			tabID = 300
		}
		return commandReply{OK: true}, browserReplyData{TabID: tabID, PageURL: url, PageTitle: url}, nil
	})
	if peakOpen < 3 {
		t.Fatalf("expected 3 concurrent open_tab calls, got peak=%d", peakOpen)
	}

	var curSearch, peakSearch int32
	searched := searchTabsParallel(context.Background(), opened, func(ctx context.Context, tabID int, query string) (commandReply, browserReplyData, error) {
		n := atomic.AddInt32(&curSearch, 1)
		for {
			p := atomic.LoadInt32(&peakSearch)
			if n <= p || atomic.CompareAndSwapInt32(&peakSearch, p, n) {
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
		atomic.AddInt32(&curSearch, -1)
		return commandReply{OK: true}, browserReplyData{TabID: tabID, PageTitle: fmt.Sprintf("Results %s %d", query, tabID)}, nil
	})
	if peakSearch < 3 {
		t.Fatalf("expected 3 concurrent search calls, got peak=%d", peakSearch)
	}
	if len(searched) != 3 {
		t.Fatalf("expected 3 searched tabs, got %d", len(searched))
	}
}

func TestWorkingMemoryExtractsConstraintsAndSyncsSteps(t *testing.T) {
	w := newBrowserWorldState("dev-1", "task-1", "Find top 3 mechanical keyboards under ₹5000 without RGB in a table")
	if len(w.Memory.Constraints) == 0 {
		t.Fatal("expected constraints to be extracted")
	}
	joined := strings.ToLower(strings.Join(w.Memory.Constraints, " | "))
	if !strings.Contains(joined, "5000") || !strings.Contains(joined, "top 3") || !strings.Contains(joined, "rgb") {
		t.Fatalf("missing expected constraints in %q", joined)
	}
	w.Memory.Constraints = mergeTaskConstraints(w.Memory.Constraints, extractTaskConstraints("under ₹3000"))
	mergedJoined := strings.ToLower(strings.Join(w.Memory.Constraints, " | "))
	if strings.Contains(mergedJoined, "5000") || !strings.Contains(mergedJoined, "3000") {
		t.Fatalf("expected newer budget constraint to replace old one, got %q", mergedJoined)
	}
	w.Memory.addCompletedStep("browser_dom_action:open_tab")
	w.Memory.trackActiveTab(11)
	w.Memory.trackActiveTab(22)
	prompt := w.CompactPromptSummary("")
	if !strings.Contains(prompt, "[Working Memory]") || !strings.Contains(prompt, "open_tab") || !strings.Contains(prompt, "3000") {
		t.Fatalf("expected Working Memory block in planner summary, got:\n%s", prompt)
	}
}

func TestSelfCorrectionSwitchesStrategyOnIneffectiveAction(t *testing.T) {
	w := newBrowserWorldState("dev-1", "task-1", "Search laptops on Amazon India")
	w.URL = "https://www.amazon.in/"
	w.SemanticStateVersion = "sem-1"
	w.NavigationGeneration = 1

	changed := false
	ineff, reason := isIneffectiveMutation("click_element", commandReply{OK: true}, browserReplyData{Changed: &changed}, "https://www.amazon.in/", "sem-1", 1, w)
	if !ineff || reason != "no_semantic_state_change" {
		t.Fatalf("expected ineffective mutation detection, got ineff=%v reason=%q", ineff, reason)
	}
	next, switched := w.Memory.advanceStrategy(reason)
	if !switched || next != "element_identity_rebind" {
		t.Fatalf("expected strategy advance to element_identity_rebind, got %q (%v)", next, switched)
	}
	fbURL, ok := safeBuildFallbackSearchURL(taskClassification{TargetSite: "https://www.amazon.in/"}, "laptops")
	if !ok || !strings.Contains(fbURL, "laptops") {
		t.Fatalf("expected direct fallback search URL, got %q (%v)", fbURL, ok)
	}
}

func TestPredictiveContextPrefetchAndCacheHit(t *testing.T) {
	b := newBridge("tok-12345678901234567890123456789012", "api-12345678901234567890123456789012", nil)
	var mu sync.Mutex
	var ops []string
	b.prefetchBrowserContextNow("dev-1", func(ctx context.Context, deviceID string, cmd command) (commandReply, bool, error) {
		mu.Lock()
		ops = append(ops, cmd.Operation)
		mu.Unlock()
		if cmd.Operation == "list_tabs" {
			raw, _ := json.Marshal(map[string]any{"tabs": []map[string]any{{"id": 7, "title": "GitHub", "origin": "https://github.com", "active": true}}})
			return commandReply{OK: true, Data: raw}, true, nil
		}
		return commandReply{OK: true, Data: json.RawMessage(`{"page_title":"GitHub"}`)}, true, nil
	})
	entry, hit := b.predictiveCache.ConsumeFresh("dev-1", 2*time.Second)
	if !hit || !entry.TabsOK || len(entry.TabsData.Tabs) != 1 || entry.TabsData.Tabs[0].ID != 7 {
		t.Fatalf("expected fresh predictive cache hit with tab 7, got hit=%v tabsOK=%v len=%d", hit, entry.TabsOK, len(entry.TabsData.Tabs))
	}
	// Second consume should miss because cache entry is consumed once.
	if _, hitAgain := b.predictiveCache.ConsumeFresh("dev-1", 2*time.Second); hitAgain {
		t.Fatal("expected consumed predictive cache entry to not hit twice")
	}
	if len(ops) != 2 {
		t.Fatalf("expected both list_tabs and awareness_snapshot prefetched, got %v", ops)
	}
}

func TestAdaptiveReasoningZeroAICallsForMultiSiteParallel(t *testing.T) {
	// Guard: "open github and search for youtube downloader" must NOT false-trigger multi-site.
	if sites, _, _, _, ok := detectMultiSiteParallelGoal("open github and search for youtube downloader"); ok {
		t.Fatalf("expected single-site query not to trigger multi-site parallel, got %v", sites)
	}
	sites, query, isResearch, _, ok := detectMultiSiteParallelGoal("open github, wikipedia and reddit")
	if !ok || len(sites) != 3 || query != "" || isResearch {
		t.Fatalf("unexpected multi-site detection: ok=%v len=%d query=%q research=%v", ok, len(sites), query, isResearch)
	}

	b := newBridge("tok-12345678901234567890123456789012", "api-12345678901234567890123456789012", nil)
	b.visualAICfg.browserAgentV2Enabled = true
	var cur, peak int32
	var nextTab int32 = 10
	b.visualExecutor = func(ctx context.Context, deviceID string, cmd command) (commandReply, bool, error) {
		if cmd.Operation == "open_tab" {
			n := atomic.AddInt32(&cur, 1)
			for {
				p := atomic.LoadInt32(&peak)
				if n <= p || atomic.CompareAndSwapInt32(&peak, p, n) {
					break
				}
			}
			time.Sleep(40 * time.Millisecond)
			atomic.AddInt32(&cur, -1)
			id := int(atomic.AddInt32(&nextTab, 1))
			raw, _ := json.Marshal(map[string]any{"tab_id": id, "page_url": cmd.URL, "page_title": "Tab " + cmd.URL})
			return commandReply{OK: true, Message: "opened", Data: raw}, true, nil
		}
		return commandReply{OK: true, Message: "ok"}, true, nil
	}

	task := &visualTask{
		deviceID: "dev-1",
		ctx:      context.Background(),
		cancel:   func() {},
		status: visualTaskStatus{
			TaskID:    "t-multi-1",
			Status:    "running",
			Objective: "open github, wikipedia and reddit",
			CreatedAt: time.Now(),
		},
	}
	b.runUnifiedBrowserAgent(context.Background(), task, taskClassification{Kind: taskKindComplexBrowser})
	snap := task.snapshot()
	if snap.Status != "completed" {
		t.Fatalf("expected completed status, got %q (err=%q)", snap.Status, snap.Error)
	}
	if snap.Telemetry == nil || snap.Telemetry.InferenceRequests != 0 || snap.Telemetry.ReasoningTier != 0 {
		t.Fatalf("expected 0 AI calls & L0 reasoning tier, got %+v", snap.Telemetry)
	}
	if peak < 3 {
		t.Fatalf("expected 3 concurrent tab opens, got peak=%d", peak)
	}
}

func TestMidTaskInterruptionCorrectionReplansAffectedSteps(t *testing.T) {
	task := &visualTask{
		deviceID: "dev-1",
		status:   visualTaskStatus{TaskID: "t-corr-1", Status: "running", Objective: "Find laptops under ₹50000 on Amazon India"},
	}
	if !task.pushCorrection("actually search under ₹35000 without refurb") {
		t.Fatal("expected running task to accept correction")
	}
	world := newBrowserWorldState("dev-1", "t-corr-1", task.snapshot().Objective)
	cp := &taskCheckpoint{
		Milestones: []taskMilestone{
			{Name: "site_opened", Status: "verified"},
			{Name: "search_submitted", Status: "verified"},
		},
	}
	obj := task.snapshot().Objective
	cls := taskClassification{TargetSite: "https://www.amazon.in/", SearchQuery: "laptops"}
	if !applyMidTaskCorrections(task, world, cp, nil, "t-corr-1", &obj, &cls) {
		t.Fatal("expected correction to trigger replan")
	}
	if cp.Milestones[0].Status != "verified" {
		t.Fatalf("expected unrelated milestone site_opened to remain verified, got %q", cp.Milestones[0].Status)
	}
	if cp.Milestones[1].Status != "pending" {
		t.Fatalf("expected search_submitted milestone to reset to pending, got %q", cp.Milestones[1].Status)
	}
	joined := strings.ToLower(strings.Join(world.Memory.Constraints, " | "))
	if strings.Contains(joined, "50000") || !strings.Contains(joined, "35000") {
		t.Fatalf("expected budget constraint updated to 35000, got %q", joined)
	}
}

func TestIndependentOutcomeVerificationRejectsUnverifiedFinish(t *testing.T) {
	w := newBrowserWorldState("dev-1", "t-ver-1", "Find headphones under ₹3000")
	if msg := verifyOutcomeConstraints(w, "Found great headphones!", "ok"); msg == "" {
		t.Fatal("expected budget constraint verification to reject ungrounded answer without price")
	}
	if msg := verifyOutcomeConstraints(w, "Sony WH-CH520 at ₹2990", "listed on page"); msg != "" {
		t.Fatalf("expected grounded price answer to pass, got %q", msg)
	}
	w.Memory.Corrections = []string{"switch to black color"}
	if msg := verifyOutcomeConstraints(w, "done", "ok"); msg == "" {
		t.Fatal("expected too-brief answer after mid-task correction to be rejected")
	}
}
