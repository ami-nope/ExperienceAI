package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDecisionsWireAndTrustBoundary(t *testing.T) {
	for _, tc := range []struct {
		choice     string
		confidence float64
		want       error
	}{{"multiply", .96, nil}, {"multiply", .25, errUncertain}, {"forged", 1, errInvalidDecision}, {"eight", .99, errInvalidDecision}, {"multiply", 1.5, errInvalidDecision}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var q decisionRequest
			if r.URL.Path != "/v1/decisions" || r.Method != "POST" || r.Header.Get("Authorization") != "Bearer test" || json.NewDecoder(r.Body).Decode(&q) != nil || q.Model != "openai/gpt-6-luna-decisions" || q.State != "display 7" || q.Questions["next_action"].Criteria["multiply"] != "Multiply" {
				t.Error("unexpected wire request")
			}
			fmt.Fprintf(w, `{"answers":{"next_action":{"type":"choice","choice":%q,"probabilities":{"multiply":0.97,"eight":0.03},"confidence":%f}},"usage":{"input_tokens":157,"output_tokens":0,"cost":0.0000157}}`, tc.choice, tc.confidence)
		}))
		cfg := defaultVisualAIConfig()
		cfg.baseURL = srv.URL + "/v1"
		cfg.apiKey = "test"
		d, e := (decisionsClient{cfg, srv.Client()}).choose(context.Background(), decisionRequest{cfg.decisionsModel, "display 7", map[string]choiceQuestion{"next_action": {"choice", "select", map[string]string{"multiply": "Multiply", "eight": "Eight"}}}})
		srv.Close()
		if !errors.Is(e, tc.want) || d.Usage.Input != 157 || d.INR <= 0 {
			t.Fatalf("%+v %v", d, e)
		}
	}
}

func TestBoundedVisualTask(t *testing.T) {
	for _, scenario := range []string{"normal", "escalate", "stale", "cancel", "disabled", "budget", "incorrect"} {
		t.Run(scenario, func(t *testing.T) {
			labels := []string{"Clear", "Eight", "Multiply", "Seven", "Equals"}
			calls, clicks, captures := 0, 0, 0
			cfg := defaultVisualAIConfig()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/responses" {
					http.NotFound(w, r)
					return
				}
				calls++
				var req terraResponsesRequest
				if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Tools) != 0 || strings.Count(string(mustMarshal(req.Input)), "input_image") != 1 {
					t.Error("unexpected frame context")
				}
				text := "56"
				if calls == 1 {
					text = `[{"label":"Clear","x":15,"y":20},{"label":"Eight","x":22,"y":10},{"label":"Multiply","x":50,"y":60},{"label":"Seven","x":50,"y":90},{"label":"Equals","x":22,"y":100}]`
				} else if scenario == "escalate" && calls == 2 || scenario == "incorrect" {
					text = "55"
				}
				if calls == 3 && req.Model != cfg.escalationModel || calls < 3 && req.Model != cfg.lunaModel {
					t.Error("wrong model")
				}
				w.Header().Set("Content-Type", "application/json")
				fmt.Fprintf(w, `{"output":[{"type":"message","content":[{"type":"output_text","text":%q}]}],"usage":{"input_tokens":900,"output_tokens":30,"total_tokens":930}}`, text)
			}))
			defer srv.Close()
			cfg.provider = "openai_compatible"
			cfg.apiKey = "test"
			cfg.baseURL = srv.URL
			cfg.lunaEnabled = true
			cfg.escalationEnabled = scenario == "escalate"
			b := newBridge(testToken, testAPIToken, nil)
			b.visualAICfg = cfg
			b.terra = newTerraClient(cfg)
			b.aiConfig = defaultAIConfig()
			if scenario == "budget" {
				b.aiConfig.maxVisualInputTokens = 620
			}
			objective := "Calculator. Click Clear, Eight, Multiply, Seven and Equals. Verify result 56. Do not use UI Automation."
			task, _, _ := b.visualTasks.create("owner", testDeviceID, "bounded", objective, time.Now())
			b.visualExecutor = func(ctx context.Context, _ string, c command) (commandReply, bool, error) {
				switch c.Command {
				case "capture_screen":
					captures++
					if scenario == "disabled" && captures == 2 {
						return commandReply{ErrorCode: "task_cancelled"}, true, nil
					}
					id := fmt.Sprint(captures)
					if scenario == "stale" {
						id = "1"
					}
					return commandReply{OK: true, Data: mustMarshal(visualScreenData{CaptureID: id, ImageWidth: 160, ImageHeight: 120, ScreenWidth: 160, ScreenHeight: 120, MimeType: "image/jpeg", ImageBase64: makeTestJPEG(t, 160, 120, uint8(captures*20)), WindowTitle: "Calculator"})}, true, nil
				case "visual_action":
					if clicks >= len(labels) || c.ExpectedLabel != labels[clicks] || c.CaptureID != fmt.Sprint(clicks+1) || !validVisualTaskCommand(c) {
						t.Fatalf("invalid dispatch %+v", c)
					}
					clicks++
					if scenario == "cancel" {
						task.requestCancel(time.Now())
					}
					return commandReply{OK: true, Data: mustMarshal(map[string]string{"hitControlName": c.ExpectedLabel})}, true, nil
				case "list_windows", "visual_task_start", "visual_task_complete", "visual_task_cancel":
				default:
					t.Fatalf("unexpected method %s", c.Command)
				}
				return commandReply{OK: true}, true, nil
			}
			b.runVisualTask(task)
			s := task.snapshot()
			if scenario == "normal" || scenario == "escalate" {
				want := 2
				if scenario == "escalate" {
					want = 3
				}
				if clicks != 5 || calls != want || s.Status != "completed" || s.Reply != "56" || s.Metrics.Verified != 5 || s.Metrics.Captured != 6 || s.Metrics.Sent != want || s.TokenUsage.PromptTokens != 900*want {
					t.Fatalf("clicks=%d calls=%d status=%+v", clicks, calls, s)
				}
				for _, step := range s.Plan.Steps {
					if step.Status != "verified" {
						t.Fatal(step)
					}
				}
			} else if s.Status == "completed" || scenario == "budget" && clicks > 0 || scenario != "incorrect" && clicks > 1 {
				t.Fatalf("unsafe success %s %d", s.Status, clicks)
			}
		})
	}
}
func TestRestrictionsAndDependencyBarrier(t *testing.T) {
	s := strings.Repeat("read the current window ", 25) + "Do not use UI Automation."
	c := classifyTask(s, defaultVisualAIConfig())
	p := compileExecutionPlan(s, c, "luna")
	if p.Objective != s || c.ExecutionMode != "visual_only" || !visualToolAllowlist(s, c.ExecutionMode)["activate_accessible_sequence"] {
		t.Fatal(c)
	}
	if newPlanExecutionTracker(p).MarkPostconditionVerified("completion_verified") {
		t.Fatal("skipped prerequisite")
	}
	if classifyTask("Use UI automation without screenshots", defaultVisualAIConfig()).ExecutionMode != "semantic" {
		t.Fatal("negative screenshot")
	}
	b := visualTokenBudget{maxInputTokens: 1000, maxTotalTokens: 5000, maxRequests: 3}
	if !errors.Is(b.reserveBeforeVerification(600, 100, 500), errVisualInputTokenBudget) || b.requests != 0 {
		t.Fatal("verification not reserved")
	}
}

func TestRememberedFocusCannotAnswerLiveRead(t *testing.T) {
	dir := t.TempDir()
	objective := "Read the number from a fresh Calculator screenshot."
	wf, ok := newWorkflowStore(dir).SaveFromRun(objective, "Calculator", []workflowStep{{Command: "list_windows"}, {Command: "visual_action", Action: "focus_window", Target: "Calculator"}})
	if !ok {
		t.Fatal("missing fixture")
	}
	b := newBridge(testToken, testAPIToken, nil)
	b.workflows = newWorkflowStore(dir)
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "fresh", objective, time.Now())
	if b.replayWorkflowWithRevalidation(context.Background(), task, wf, &taskCheckpoint{OriginalObjective: objective}) {
		t.Fatal("focus reported success")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/responses" {
			http.NotFound(w, r)
			return
		}
		var q terraResponsesRequest
		if json.NewDecoder(r.Body).Decode(&q) != nil || !strings.Contains(string(mustMarshal(q.Input)), "input_image") {
			t.Error("missing fresh frame")
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"output":[{"type":"message","content":[{"type":"output_text","text":"73"}]}],"usage":{"input_tokens":165,"output_tokens":2,"total_tokens":167}}`)
	}))
	defer srv.Close()
	cfg := defaultVisualAIConfig()
	cfg.provider = "openai_compatible"
	cfg.apiKey = "test"
	cfg.baseURL = srv.URL
	cfg.lunaEnabled = true
	b.visualAICfg = cfg
	b.terra = newTerraClient(cfg)
	b.visualExecutor = func(_ context.Context, _ string, c command) (commandReply, bool, error) {
		if c.Command == "capture_screen" {
			if c.WindowTitle != "Calculator" {
				t.Fatal("wrong window")
			}
			return commandReply{OK: true, Data: mustMarshal(visualScreenData{CaptureID: "current", ImageWidth: 160, ImageHeight: 120, ScreenWidth: 160, ScreenHeight: 120, MimeType: "image/jpeg", ImageBase64: makeTestJPEG(t, 160, 120, 90), WindowTitle: "Calculator"})}, true, nil
		}
		if c.Command == "visual_action" {
			t.Fatal("unexpected replay")
		}
		return commandReply{OK: true}, true, nil
	}
	b.runVisualTask(task)
	s := task.snapshot()
	if s.Status != "completed" || s.Reply != "73" || s.Metrics.Captured != 1 || s.Metrics.Sent != 1 || validEvidence(objective, "Window focused.") {
		t.Fatalf("%+v", s)
	}
}

func TestLocalSemanticProcedureRefreshesIDsAfterRestart(t *testing.T) {
	dir := t.TempDir()
	objective := "Calculator. Click Clear, Eight, Multiply, Seven and Equals. Verify result 56."
	labels := []string{"Clear", "Eight", "Multiply by", "Seven", "Equals"}
	cfg := defaultVisualAIConfig()
	cfg.provider = "openai_compatible"
	cfg.apiKey = "mock"
	cfg.baseURL = "http://127.0.0.1:1"
	for pass := 0; pass < 2; pass++ {
		b := newBridge(testToken, testAPIToken, nil)
		b.workflows = newWorkflowStore(dir)
		b.visualAICfg = cfg
		b.terra = newTerraClient(cfg)
		step := 0
		b.visualExecutor = func(_ context.Context, _ string, c command) (commandReply, bool, error) {
			if c.Command == "capture_screen" {
				t.Fatal("semantic capture")
			}
			if c.Action == "activate_accessible_control" {
				if c.ObservationID != fmt.Sprintf("obs_%d", step) || c.ElementID != fmt.Sprintf("el_%d", 11*step+1) || c.Interaction != "invoke" {
					t.Fatal("stale control", c)
				}
				step++
			}
			if c.Command == "list_accessible_elements" || c.Action == "activate_accessible_control" {
				var elements []visualAccessibleElement
				for i, name := range labels {
					elements = append(elements, visualAccessibleElement{ElementID: fmt.Sprintf("el_%d", 10*step+i+1), ControlType: "ControlType.Button", Name: name, Enabled: true, Width: 30, Height: 20})
				}
				elements = append(elements, visualAccessibleElement{ElementID: "el_100", Name: []string{"10", "0", "8", "8 x", "7", "56"}[step], ControlType: "ControlType.Text", Enabled: true, Width: 30, Height: 20})
				return commandReply{OK: true, Data: mustMarshal(map[string]any{"observationId": fmt.Sprintf("obs_%d", step), "elements": elements})}, true, nil
			}
			return commandReply{OK: true}, true, nil
		}
		task, _, _ := b.visualTasks.create("owner", testDeviceID, "semantic", objective, time.Now())
		b.runVisualTask(task)
		s := task.snapshot()
		if s.Status != "completed" || step != 5 || s.Reply != "56" || s.TokenUsage.TotalTokens != 0 || s.WorkflowID == "" {
			t.Fatalf("step %d %+v", step, s)
		}
		if pass == 1 && s.Plan.Source != "remembered_controls" {
			t.Fatal("did not reload safe plan")
		}
		procedures := newWorkflowStore(dir).List()
		if len(procedures) != 1 || len(procedures[0].Steps) != 5 || strings.Contains(string(mustMarshal(procedures[0].Steps)), "obs_") {
			t.Fatalf("bad procedure %+v", procedures)
		}
	}
}
func TestPausedCancellationAndAliasRestrictions(t *testing.T) {
	b := newBridge(testToken, testAPIToken, nil)
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "pause", "read screen", time.Now())
	task.setStatus("running", "", time.Now())
	task.pause(time.Now())
	if !task.requestCancel(time.Now()) || !errors.Is(task.waitIfPaused(task.ctx), context.Canceled) {
		t.Fatal("paused cancellation failed")
	}
	for _, c := range []command{{Command: "visual_action", Action: "click"}, {Command: "visual_action", Action: "activate_accessible_control", Interaction: "pointer_click"}} {
		if allowResolvedCommand(&c, visualToolAllowlist("semantic", "semantic")) {
			t.Fatal("forbidden input")
		}
	}
}

func TestBrowserPlanExecutesDependenciesAndStopsAtFailure(t *testing.T) {
	objective := "open Netflix and select profile Ami"
	c := classifyTask(objective, defaultVisualAIConfig())
	p := executionPlan{Objective: objective, Steps: []plannedStep{
		{ID: "open", TimeoutSeconds: 2, validated: command{Command: "browser_dom_action", Operation: "navigate", URL: c.TargetSite}},
		{ID: "profile", DependsOn: []string{"open"}, TimeoutSeconds: 2, validated: command{Command: "browser_dom_action", Operation: "select_profile", Target: "Ami"}},
	}}
	plan, ok := compileBrowserSteps(p, c)
	if !ok {
		t.Fatal("valid plan rejected")
	}
	for _, fail := range []bool{true, false} {
		b := newBridge(testToken, testAPIToken, nil)
		task, _, _ := b.visualTasks.create("owner", testDeviceID, "browser", objective, time.Now())
		calls := 0
		b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
			calls++
			if calls == 1 && cmd.Operation != "navigate" || calls == 2 && cmd.Operation != "select_profile" {
				t.Fatal("out of order")
			}
			return commandReply{OK: !fail, Data: json.RawMessage(`{"page_title":"Netflix"}`)}, true, nil
		}
		var steps []workflowStep
		err := b.runBrowserSteps(context.Background(), task, &taskCheckpoint{}, plan, &steps)
		if fail && (calls != 1 || err == nil) || !fail && (calls != 2 || err != nil || len(steps) != 2) {
			t.Fatalf("calls %d err %v", calls, err)
		}
	}
	if hasUniqueBrowserControl(json.RawMessage(`[{"name":"Ami","enabled":false}]`), "Ami") {
		t.Fatal("disabled candidate")
	}
}
func TestChangeGateHoldsUnchangedFrame(t *testing.T) {
	b := newBridge(testToken, testAPIToken, nil)
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "gate", "look at screen", time.Now())
	task.metrics(func(m *hybridMetrics) { m.FPS = 5 })
	data := makeTestJPEG(t, 160, 120, 80)
	hash := sha256.Sum256([]byte(data))
	var last time.Time
	calls := 0
	execute := func(_ context.Context, _ string, _ command) (commandReply, bool, error) {
		calls++
		last = time.Now()
		if calls == 2 {
			data = makeTestJPEG(t, 160, 120, 120)
		}
		return commandReply{OK: true, Data: mustMarshal(visualScreenData{CaptureID: fmt.Sprint(calls), ImageWidth: 160, ImageHeight: 120, ScreenWidth: 160, ScreenHeight: 120, MimeType: "image/jpeg", ImageBase64: data})}, true, nil
	}
	frame, _, err := gatedObservation(task.ctx, task, execute, nil, fmt.Sprintf("%x", hash[:12]), &last)
	if err != nil || calls != 2 || frame.CaptureID != "2" {
		t.Fatalf("gate %d %v", calls, err)
	}
	task.requestCancel(time.Now())
	if _, _, err = gatedObservation(task.ctx, task, execute, nil, "", &last); !errors.Is(err, context.Canceled) || calls != 2 {
		t.Fatal("capture after cancellation")
	}
}

func TestDecisionSelectionOnlyUsesFreshEnabledCandidates(t *testing.T) {
	cfg := defaultVisualAIConfig()
	cfg.provider = "openai_compatible"
	cfg.apiKey = "mock"
	cfg.decisionsEnabled = true
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q decisionRequest
		if json.NewDecoder(r.Body).Decode(&q) != nil || len(q.Questions) != 3 || len(q.Questions["next_action"].Criteria) != 2 || q.Questions["next_action"].Criteria["el_1"] != "Open file" {
			t.Error("unsafe candidates")
		}
		fmt.Fprint(w, `{"answers":{
 "next_action":{"type":"choice","choice":"el_1","confidence":0.99,"probabilities":{"el_1":1,"stop":0}},
 "readiness":{"type":"choice","choice":"ready","confidence":0.95,"probabilities":{"ready":1,"blocked":0}},
 "route":{"type":"choice","choice":"semantic","confidence":0.96,"probabilities":{"semantic":1,"stop":0}}},
 "usage":{"input_tokens":123,"output_tokens":0,"cost":0.00001}}`)
	}))
	defer srv.Close()
	cfg.baseURL = srv.URL
	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = cfg
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "pick", "Open", time.Now())
	inventory := accessibleObservationState{ObservationID: "current", Elements: []visualAccessibleElement{
		{ElementID: "el_1", Enabled: true, Name: "Open file"},
		{ElementID: "el_2", Enabled: false, Name: "Open"},
		{ElementID: "el_3", Enabled: true, Name: "Open", ObservationID: "obsolete"},
		{ElementID: "el_4", Enabled: true, Name: "Open", IsPassword: true},
	}}
	budget := visualTokenBudget{maxInputTokens: 2000, maxTotalTokens: 3000, maxRequests: 3}
	run := visualTaskRun{}
	id, e := b.resolveControl(task.ctx, task, &budget, &run, "Open", &inventory)
	if e != nil || id != "el_1" || task.snapshot().Metrics.Confidence != .95 || budget.inputUsed != 123 || run.usage.TotalTokens != 123 || task.snapshot().EstimatedCostINR <= 0 {
		t.Fatal(id, e, budget, task.snapshot())
	}
}
