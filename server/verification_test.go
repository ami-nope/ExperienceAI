package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestFiveButtonsTargetedVerification(t *testing.T) {
	for _, scenario := range []string{"explicit", "mixed", "wrong", "missing", "stale", "unchanged", "budget", "repeated_list"} {
		t.Run(scenario, func(t *testing.T) {
			labels := []string{"Clear", "Four", "Multiply by", "Six", "Equals"}
			var requests atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/models" {
					http.NotFound(w, r)
					return
				}
				if r.URL.Path != "/responses" || requests.Add(1) > 1 {
					t.Error("redundant inference", r.URL.Path)
					http.Error(w, "duplicate", 400)
					return
				}
				var q terraResponsesRequest
				if json.NewDecoder(r.Body).Decode(&q) != nil || !strings.Contains(string(mustMarshal(q.Input)), "obs_0") {
					t.Error("missing initial observation")
				}
				w.Header().Set("Content-Type", "application/json")
				if scenario == "repeated_list" {
					fmt.Fprint(w, `{"output":[{"type":"function_call","call_id":"repeat","name":"list_accessible_elements","arguments":"{}"}]}`)
					return
				}
				fmt.Fprint(w, `{"output":[{"type":"function_call","call_id":"go","name":"activate_accessible_sequence","arguments":"{\"observation_id\":\"obs_0\",\"element_ids\":[\"el_1\",\"el_2\",\"el_3\",\"el_4\",\"el_5\"]}"}],"usage":{"input_tokens":2300,"output_tokens":50,"total_tokens":2350}}`)
			}))
			defer srv.Close()
			cfg := defaultVisualAIConfig()
			cfg.provider = "openai_compatible"
			cfg.baseURL = srv.URL
			cfg.apiKey = "test"
			cfg.decisionsEnabled = true
			cfg.lunaEnabled = true
			b := newBridge(testToken, testAPIToken, nil)
			b.visualAICfg = cfg
			b.terra = newTerraClient(cfg)
			objective := "Open Calculator, select Clear, Four, Multiply, Six and Equals using accessible controls and verify 24"
			if scenario == "mixed" || scenario == "repeated_list" {
				objective = "Use Calculator in mixed mode to multiply 4 by 6 and report the result."
			}
			if scenario == "unchanged" {
				objective = "In Calculator press Clear, Four, Multiply, Six and Equals. Read the result."
			}
			if scenario == "budget" {
				b.aiConfig.maxVisualInputTokens = 500
			}
			step, lists := 0, 0
			b.visualExecutor = func(_ context.Context, _ string, c command) (commandReply, bool, error) {
				switch c.Command {
				case "visual_task_start", "visual_task_complete", "visual_task_cancel":
					return commandReply{OK: true}, true, nil
				case "list_windows":
					return commandReply{OK: true, Data: json.RawMessage(`[{"title":"Calculator"}]`)}, true, nil
				case "list_accessible_elements":
					lists++
					if lists > 1 {
						t.Fatal("duplicate inventory")
					}
				case "visual_action":
					if c.Action == "focus_window" {
						return commandReply{OK: true}, true, nil
					}
					if step >= 5 || c.Action != "activate_accessible_control" || c.ElementID != fmt.Sprintf("el_%d", step+1) || c.ObservationID != fmt.Sprintf("obs_%d", step) || !validVisualTaskCommand(c) {
						t.Fatalf("unexpected input %+v", c)
					}
					step++
					if (step == 5) != (c.ResultAutomationID == "CalculationResult") {
						t.Fatalf("wrong readback step %d %+v", step, c)
					}
				default:
					t.Fatal("unexpected capability", c.Command)
				}
				display := []string{"0", "0", "4", "4 x", "6", "24"}[step]
				obs := fmt.Sprintf("obs_%d", step)
				if step == 5 {
					switch scenario {
					case "wrong":
						display = "25"
					case "stale":
						obs = "obs_4"
					case "missing":
						return commandReply{OK: true}, true, nil
					case "unchanged":
						display = "6"
					}
				}
				elements := []visualAccessibleElement{{Name: "Display is " + display, AutomationID: "CalculationResult", ControlType: "ControlType.Text", Enabled: true}}
				if step < 5 {
					for i := 0; i < 40; i++ {
						name := fmt.Sprint("Other ", i)
						if i < 5 {
							name = labels[i]
						}
						if i == 5 {
							name = "Clear entry"
						}
						elements = append(elements, visualAccessibleElement{Name: name, ControlType: "ControlType.Button", Enabled: true, ElementID: fmt.Sprintf("el_%d", i+1)})
					}
				}
				return commandReply{OK: true, Data: mustMarshal(map[string]any{"observationId": obs, "elements": elements})}, true, nil
			}
			task, _, _ := b.visualTasks.create("owner", testDeviceID, "target", objective, time.Now())
			b.runVisualTask(task)
			s := task.snapshot()
			if scenario == "budget" {
				if step != 0 || s.Status == "completed" {
					t.Fatal("action before verification reserve")
				}
				return
			}
			if lists != 1 || s.Metrics.Captured != 0 || s.Metrics.DecisionRequests != 0 {
				t.Fatalf("lists=%d metrics=%+v", lists, s.Metrics)
			}
			if scenario == "repeated_list" {
				if step != 0 || requests.Load() != 1 || s.Status == "completed" || s.Metrics.Deduplicated != 1 {
					t.Fatal(s)
				}
				return
			}
			if step != 5 {
				t.Fatalf("%d steps %+v", step, s)
			}
			if scenario != "explicit" && scenario != "mixed" {
				if s.Status == "completed" {
					t.Fatal("unverified result", s)
				}
				if scenario == "wrong" && s.Metrics.Evidence != "Display is 25" {
					t.Fatal("discarded observed mismatch")
				}
				return
			}
			expectedCalls := int32(0)
			if scenario == "mixed" {
				expectedCalls = 1
			}
			if requests.Load() != expectedCalls || s.Metrics.Verified != 5 || s.Status != "completed" || s.Reply != "Display is 24" {
				t.Fatalf("requests %d status %+v", requests.Load(), s)
			}
			if s.PhaseTimings["action_execution"].Count != 5 || s.PhaseTimings["final_verification"].Count != 1 || s.PhaseTimings["task_completion"].Count != 1 {
				t.Fatal(s.PhaseTimings)
			}
		})
	}
}

func TestAmbiguousPostconditionUsesOneTextDecision(t *testing.T) {
	var count atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var q decisionRequest
		if count.Add(1) != 1 || r.URL.Path != "/decisions" || json.NewDecoder(r.Body).Decode(&q) != nil || strings.Contains(q.State, "el_") || len(q.Questions) != 1 {
			t.Error("unexpected context")
		}
		fmt.Fprint(w, `{"answers":{"result_control":{"type":"choice","choice":"result_1","confidence":0.99,"probabilities":{"result_0":0.01,"result_1":0.99,"stop":0}}},"usage":{"input_tokens":110,"cost":0.000011}}`)
	}))
	defer srv.Close()
	b := newBridge(testToken, testAPIToken, nil)
	cfg := defaultVisualAIConfig()
	cfg.apiKey = "test"
	cfg.provider = "openai_compatible"
	cfg.baseURL = srv.URL
	cfg.decisionsEnabled = true
	b.visualAICfg = cfg
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "decision", "Read the export status", time.Now())
	budget := visualTokenBudget{maxRequests: 1, maxInputTokens: 1200, maxTotalTokens: 1500}
	if err := budget.holdVerification(task.snapshot().Objective); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(budget.reserve(1, 0), errVisualModelRequestBudget) {
		t.Fatal("verification request was not held")
	}
	run := visualTaskRun{read: finalRead{before: &accessibleObservationState{ObservationID: "old"}}}
	after := &accessibleObservationState{ObservationID: "new", Elements: []visualAccessibleElement{
		{Name: "Online", AutomationID: "ConnectionStatus", ControlType: "ControlType.Text", Enabled: true},
		{Name: "Exported", AutomationID: "ExportStatus", ControlType: "ControlType.Text", Enabled: true},
		{Name: "Save", ElementID: "el_10", ControlType: "ControlType.Button", Enabled: true},
	}}
	err := b.verifyRead(task.ctx, task, &run, &budget, after, nil)
	if err != nil || count.Load() != 1 || run.reply != "Exported" || task.snapshot().Metrics.DecisionRequests != 1 {
		t.Fatal(err, run.reply, count.Load())
	}
}

func TestInventoryDedupIgnoresRotationButUsesOnlyCurrentIDs(t *testing.T) {
	a := &accessibleObservationState{ObservationID: "old", WindowTitle: "Editor", Elements: []visualAccessibleElement{{ElementID: "el_12", Enabled: true, Name: "Paste"}}}
	b := &accessibleObservationState{ObservationID: "new", WindowTitle: "Editor", Elements: []visualAccessibleElement{{ElementID: "el_2", Enabled: true, Name: "Paste", X: 80}}}
	if inventorySignature(a) != inventorySignature(b) {
		t.Fatal("ID churn counted as new content")
	}
	b.Elements[0].Name = "Cut"
	if inventorySignature(a) == inventorySignature(b) {
		t.Fatal("changed controls suppressed")
	}
}

func TestGeminiFinalControlReadbackWithoutSummaryTurn(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch calls.Add(1) {
		case 1:
			writeGeminiParts(w, json.RawMessage(`{"functionCall":{"id":"inspect","name":"list_accessible_elements","args":{}}}`))
		case 2:
			writeGeminiParts(w, json.RawMessage(`{"functionCall":{"id":"apply","name":"activate_accessible_control","args":{"observation_id":"obs_pre","element_id":"el_2"}}}`))
		default:
			t.Error("redundant post-action inference")
			http.Error(w, "unexpected", 400)
		}
	}))
	defer srv.Close()
	cfg := defaultAIConfig()
	cfg.apiKey = "test"
	cfg.endpoint = srv.URL + "/v1beta"
	b := newBridgeWithConfig(testToken, testAPIToken, nil, cfg)
	b.visualExecutor = func(_ context.Context, _ string, c command) (commandReply, bool, error) {
		switch c.Command {
		case "list_accessible_elements":
			return commandReply{OK: true, Data: json.RawMessage(`{"observationId":"obs_pre","elements":[{"elementId":"el_1","name":"Pending","automationId":"ExportStatus","enabled":true,"controlType":"ControlType.Text"},{"elementId":"el_2","name":"Apply","enabled":true,"controlType":"ControlType.Button"}]}`)}, true, nil
		case "visual_action":
			if c.ResultAutomationID != "ExportStatus" || c.ElementID != "el_2" {
				t.Fatal(c)
			}
			return commandReply{OK: true, Data: json.RawMessage(`{"observationId":"obs_post","elements":[{"name":"Export complete","automationId":"ExportStatus","enabled":true,"controlType":"ControlType.Text"}]}`)}, true, nil
		case "visual_task_start", "visual_task_complete", "visual_task_cancel":
			return commandReply{OK: true}, true, nil
		default:
			t.Fatal(c.Command)
			return commandReply{}, false, nil
		}
	}
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "apply", "Use accessible controls to press Apply and report the status.", time.Now())
	b.runVisualTask(task)
	s := task.snapshot()
	if s.Status != "completed" || s.Reply != "Export complete" || calls.Load() != 2 {
		t.Fatalf("%+v", s)
	}
}

func TestMixedModeButtonPhrasing(t *testing.T) {
	for _, s := range []string{
		"Open Calculator, select Clear, Four, Multiply, Six and Equals using accessible controls and verify 24",
		"Click Clear -> Four -> Multiply -> Six -> Equals, then read the display.",
		"Press Clear, then Four, then Multiply, then Six, then Equals. Report the result.",
	} {
		if labels := strings.Join(controlList(s), " "); labels != "Clear Four Multiply Six Equals" {
			t.Fatalf("wrong action list %q: %q", s, labels)
		}
	}
	if classifyTask("Use Calculator in mixed mode to multiply 4 by 6 and report the result.", defaultVisualAIConfig()).Kind != taskKindVisualAutopilot {
		t.Fatal("mixed request skipped desktop routing")
	}
}
