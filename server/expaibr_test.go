package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const browserTestID = "c67d934c-0d18-462b-8cc6-4c934721cc83"

func TestBrowserEventSharesAuthenticatedSocket(t *testing.T) {
	server, logPath := newTestServer(t)
	conn, _, err := websocket.DefaultDialer.Dial(websocketURL(server.URL), http.Header{"Authorization": []string{"Bearer " + testToken}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	if err = conn.WriteJSON(agentRegistration{Type: "register", DeviceID: testDeviceID}); err != nil {
		t.Fatal(err)
	}
	var ping command
	if err = conn.ReadJSON(&ping); err != nil {
		t.Fatal(err)
	}
	if err = conn.WriteJSON(map[string]any{"expaibr": map[string]any{"v": 1, "id": browserTestID, "kind": "assist", "mode": "unsupported", "run": browserTestID, "objective": "read"}}); err != nil {
		t.Fatal(err)
	}
	if err = conn.WriteJSON(commandReply{ID: ping.ID, OK: true, Message: "pong"}); err != nil {
		t.Fatal(err)
	}
	var resp struct{ EXPaiBr struct{ ID, Error string } }
	if err = conn.ReadJSON(&resp); err != nil || resp.EXPaiBr.ID != browserTestID || resp.EXPaiBr.Error == "" {
		t.Fatalf("unexpected reply %v %v", resp, err)
	}
	if err = waitForLog(logPath, `"event":"ping_reply"`); err != nil {
		t.Fatal(err)
	}
}

func TestBrowserCapabilitiesProbeV2(t *testing.T) {
	server, _ := newTestServer(t)
	conn, _, err := websocket.DefaultDialer.Dial(websocketURL(server.URL), http.Header{"Authorization": []string{"Bearer " + testToken}})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	if err = conn.WriteJSON(agentRegistration{Type: "register", DeviceID: testDeviceID}); err != nil {
		t.Fatal(err)
	}
	var ping command
	if err = conn.ReadJSON(&ping); err != nil {
		t.Fatal(err)
	}
	if err = conn.WriteJSON(map[string]any{"expaibr": map[string]any{"v": 1, "id": browserTestID, "kind": "probe", "protocolVersion": 2}}); err != nil {
		t.Fatal(err)
	}
	var resp struct {
		EXPaiBr struct {
			Kind            string          `json:"kind"`
			ID              string          `json:"id"`
			ProtocolVersion int             `json:"protocolVersion"`
			Providers       map[string]bool `json:"providers"`
		} `json:"expaibr"`
	}
	if err = conn.ReadJSON(&resp); err != nil {
		t.Fatal(err)
	}
	if resp.EXPaiBr.Kind != "capabilities" || resp.EXPaiBr.ID != browserTestID || resp.EXPaiBr.ProtocolVersion != expaibrProtocolVersion {
		t.Fatalf("unexpected capabilities: %+v", resp.EXPaiBr)
	}
	if _, ok := resp.EXPaiBr.Providers["gemini"]; !ok {
		t.Fatalf("capabilities missing providers map: %+v", resp.EXPaiBr)
	}
}

func TestBrowserDecisionAndMemory(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/decisions" {
			t.Errorf("unexpected route %s", r.URL.Path)
		}
		var req struct {
			Questions map[string]any `json:"questions"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if _, isState := req.Questions["state"]; isState {
			json.NewEncoder(w).Encode(map[string]any{"answers": map[string]any{"state": choiceAnswer{"choice", "ready", map[string]float64{"ready": 0.96, "loading": 0.02, "blocked": 0.01, "error": 0.01}, .96}}, "usage": map[string]int{"input_tokens": 18, "output_tokens": 4}})
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"answers": map[string]any{"control": choiceAnswer{"choice", "b", map[string]float64{"a": 0.01, "b": 0.98, "stop": 0.01}, .98}}, "usage": map[string]int{"input_tokens": 20, "output_tokens": 4}})
	}))
	defer provider.Close()
	cfg := defaultVisualAIConfig()
	cfg.baseURL = provider.URL
	cfg.apiKey = "fixture"
	cfg.provider = "openai_compatible"
	cfg.decisionsEnabled = true
	b := &bridge{visualAICfg: cfg, workflows: newWorkflowStore(t.TempDir())}
	r := &browserRun{id: browserTestID, budget: visualTokenBudget{maxRequests: 2, maxInputTokens: 1500, maxTotalTokens: 2000}}
	out := map[string]any{}
	ev := browserEvent{V: 1, ID: browserTestID, Mode: "choose", Objective: "Find profile", Choices: []string{"button Home", "button Profile"}}
	if err := b.browserAssist(context.Background(), r, ev, out); err != nil || out["index"] != 1 || out["tokens"] != 24 {
		t.Fatalf("%v %v", err, out)
	}
	stateOut := map[string]any{}
	evState := browserEvent{V: 1, ID: browserTestID, Mode: "classify_state", Objective: "Check page", Title: "Netflix", Choices: []string{"Browse"}}
	if err := b.browserAssist(context.Background(), r, evState, stateOut); err != nil || stateOut["provider"] != "Luna Decisions" {
		t.Fatalf("classify_state failed: %v %v", err, stateOut)
	}
	if err := b.browserAssist(context.Background(), r, ev, out); err == nil {
		t.Fatal("request budget lost")
	}
	session := &deviceSession{}
	ev.Kind = "learn"
	ev.Pattern = browserTestID
	ev.Sequence = []string{"click_element", "wait_transition", "find_section"}
	b.handleBrowser(session, ev)
	if len(b.workflows.List()) != 1 {
		t.Fatal("missing sanitized workflow")
	}
	ev.Sequence = []string{"type_text"}
	b.handleBrowser(session, ev)
	if b.workflows.List()[0].SuccessCount != 1 {
		t.Fatal("unsafe step saved")
	}
}

func TestBrowserPlanStripsMarkdownFences(t *testing.T) {
	raw := "```json\n[{\"op\":\"headings\"},{\"op\":\"section\",\"target\":\"Glossary\"}]\n```"
	extracted, ok := extractJSONArray(raw)
	if !ok {
		t.Fatal("failed to extract JSON array from fenced markdown")
	}
	var steps []map[string]any
	if err := json.Unmarshal(extracted, &steps); err != nil || len(steps) != 2 {
		t.Fatalf("unexpected extracted steps: %v %s", err, extracted)
	}
}

func TestRemoteSiriBrowserReadsAndConcreteMultiStepPlans(t *testing.T) {
	vCfg := defaultVisualAIConfig()
	// 1. Read webpage title and headings (0 AI calls, verbatim result)
	hMsg := "Read the current webpage and report its title and first three section headings."
	hClass := classifyTask(hMsg, vCfg)
	if !hClass.HasNativeCall || hClass.NativeCall.Name != "browser_dom_action" {
		t.Fatalf("headings request did not route natively: %+v", hClass)
	}
	b, _ := newSiriHarness(t, "")
	b.aiExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		if cmd.Operation == "read_headings" {
			return commandReply{OK: true, Message: "Title: Artificial Intelligence | H2: Overview, Blue hour, Equipment"}, true, nil
		}
		if cmd.Operation == "find_section" && strings.EqualFold(cmd.Target, "glossary") {
			return commandReply{OK: true, Message: "Glossary: Agent and Postcondition definitions."}, true, nil
		}
		t.Fatalf("unexpected command: %+v", cmd)
		return commandReply{}, true, nil
	}
	hRes := b.runSiri(context.Background(), hMsg)
	if !hRes.OK || hRes.Model != "native-router" || !strings.Contains(hRes.Reply, "Overview") {
		t.Fatalf("Siri headings reply unexpected: %+v", hRes)
	}

	// 2. Find glossary section (0 AI calls, verbatim result)
	gMsg := "Find the glossary section of the current page."
	gRes := b.runSiri(context.Background(), gMsg)
	if !gRes.OK || gRes.Model != "native-router" || !strings.Contains(gRes.Reply, "Glossary") {
		t.Fatalf("Siri glossary reply unexpected: %+v", gRes)
	}

	// 3. Netflix concrete multi-step plan
	nfObj := "Open Netflix, select my AMIYA profile, search for Breaking Bad and open the show's page."
	nfClass := classifyTask(nfObj, vCfg)
	if nfClass.Kind != taskKindComplexBrowser || nfClass.TargetSite != "https://www.netflix.com/" || !strings.EqualFold(nfClass.ProfileName, "AMIYA") {
		t.Fatalf("Netflix classification unexpected: %+v", nfClass)
	}
	nfPlan := compileExecutionPlan(nfObj, nfClass, "azure")
	if len(nfPlan.Steps) < 6 {
		t.Fatalf("expected concrete multi-step Netflix plan, got %d steps: %+v", len(nfPlan.Steps), nfPlan.Steps)
	}

	// 4. Wikipedia concrete multi-step plan
	wkObj := "Open Wikipedia, search for artificial intelligence, find the glossary and explain the first section."
	wkClass := classifyTask(wkObj, vCfg)
	if wkClass.Kind != taskKindComplexBrowser || wkClass.TargetSite != "https://en.wikipedia.org/" {
		t.Fatalf("Wikipedia classification unexpected: %+v", wkClass)
	}
	wkPlan := compileExecutionPlan(wkObj, wkClass, "azure")
	if len(wkPlan.Steps) < 6 {
		t.Fatalf("expected concrete multi-step Wikipedia plan, got %d steps: %+v", len(wkPlan.Steps), wkPlan.Steps)
	}
}
