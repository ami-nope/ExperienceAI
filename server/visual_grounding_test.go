package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func makeTestJPEG(t *testing.T, width, height int, shade uint8) string {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, width, height))
	c := color.RGBA{R: shade, G: shade / 2, B: 200 - shade/2, A: 255}
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			img.SetRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 70}); err != nil {
		t.Fatal(err)
	}
	return base64.StdEncoding.EncodeToString(buf.Bytes())
}

func TestAcceptancePathA_NativeCalculatorZeroAICalls(t *testing.T) {
	vCfg := defaultVisualAIConfig()
	vCfg.azureEnabled = true
	vCfg.azureAPIKey = "unused-key"
	c := classifyTask("open calculator and calculate 7 * 8", vCfg)
	if c.Kind != taskKindCalculator || !c.HasNativeCall || c.NativeCall.Name != "calculator_action" || c.Expression != "7 * 8" {
		t.Fatalf("expected native calculator_action with 0 AI calls, got %#v", c)
	}

	b, _ := newSiriHarness(t, "")
	b.visualAICfg = vCfg
	b.aiExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		if cmd.Command != "calculator_action" || cmd.Query != "7 * 8" {
			t.Fatalf("unexpected command: %#v", cmd)
		}
		return commandReply{OK: true, Message: "7 * 8 = 56"}, true, nil
	}
	res := b.runSiri(context.Background(), "open calculator and calculate 7 * 8")
	if !res.OK || res.Model != "native-router" || !strings.Contains(res.Reply, "56") {
		t.Fatalf("Path A failed: %#v", res)
	}
}

func TestVisualOnlyAndSemanticModesDoNotSubstituteNativeArithmetic(t *testing.T) {
	vCfg := defaultVisualAIConfig()
	visual := classifyTask("Pure visual Calculator test: compute 7 * 8 without native arithmetic", vCfg)
	if visual.Kind != taskKindVisualAutopilot || visual.ExecutionMode != "visual_only" || visual.HasNativeCall {
		t.Fatalf("visual_only mode misclassified: %#v", visual)
	}
	semantic := classifyTask("Use semantic controls in Calculator to compute 7 * 8", vCfg)
	if semantic.Kind != taskKindVisualAutopilot || semantic.ExecutionMode != "semantic" || semantic.HasNativeCall {
		t.Fatalf("semantic mode misclassified: %#v", semantic)
	}

	visualDenied := visualToolAllowlist("Pure visual Calculator test: 7 * 8", "visual_only")
	for _, forbidden := range []string{"calculator_action", "activate_accessible_control", "list_accessible_elements", "browser_dom_action"} {
		if !visualDenied[forbidden] {
			t.Errorf("visual_only allowlist failed to deny %q", forbidden)
		}
	}
	semanticDenied := visualToolAllowlist("Use semantic controls in Calculator: 7 * 8", "semantic")
	if !semanticDenied["calculator_action"] || semanticDenied["activate_accessible_control"] || semanticDenied["list_accessible_elements"] {
		t.Fatalf("semantic allowlist misconfigured: %#v", semanticDenied)
	}
}

func TestAcceptancePathB_SemanticCalculatorUsesElementIDsAndVerifies56(t *testing.T) {
	seq := []string{"el_1", "el_2", "el_3", "el_4", "el_5"} // Clear, Seven, Multiply, Eight, Equals
	labels := map[string]string{"el_1": "Clear", "el_2": "Seven", "el_3": "Multiply by", "el_4": "Eight", "el_5": "Equals"}
	displays := []string{"0", "0", "7", "7 ×", "8", "56"}
	step := 0
	var sawPreCollectedInventory atomic.Bool

	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req map[string]any
		_ = json.NewDecoder(r.Body).Decode(&req)
		if tools, ok := req["tools"].([]any); ok {
			for _, raw := range tools {
				if m, ok := raw.(map[string]any); ok && m["name"] == "calculator_action" {
					t.Errorf("semantic Calculator task must not expose calculator_action")
				}
			}
		}
		n := calls.Add(1)
		if n == 1 {
			bodyStr := testJSON(t, req["input"])
			if strings.Contains(bodyStr, "obs_calc_1") && strings.Contains(bodyStr, "Multiply by") && strings.Contains(bodyStr, "Invoke") {
				sawPreCollectedInventory.Store(true)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		switch {
		case int(n-1) < len(seq):
			id := seq[int(n-1)]
			body := `{"id":"r` + id + `","output":[{"type":"function_call","call_id":"act_` + id + `","name":"activate_accessible_control","arguments":"{\"element_id\":\"` + id + `\",\"observation_id\":\"obs_calc_1\"}"}],"usage":{"input_tokens":120,"output_tokens":15,"total_tokens":135}}`
			_, _ = w.Write([]byte(body))
		default:
			_, _ = w.Write([]byte(`{"id":"r_done","output":[{"type":"message","content":[{"type":"output_text","text":"Calculated 7 * 8 = 56 using semantic controls."}]}],"usage":{"input_tokens":120,"output_tokens":15,"total_tokens":135}}`))
		}
	}))
	defer srv.Close()

	vCfg := defaultVisualAIConfig()
	vCfg.azureEnabled = true
	vCfg.azureAPIKey = "azure-test"
	vCfg.azureBaseURL = srv.URL
	vCfg.azureModel = "gpt-4.1-mini"
	vCfg.primaryProvider = "azure"

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = vCfg
	b.terra = newTerraClient(vCfg)
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Command {
		case "visual_task_start", "visual_task_complete":
			return commandReply{OK: true, Message: "ok"}, true, nil
		case "list_windows":
			return commandReply{OK: true, Message: "Found 1 window.", Data: json.RawMessage(`[{"title":"Calculator","process":"CalculatorApp","x":0,"y":0,"width":320,"height":480}]`)}, true, nil
		case "calculator_action":
			t.Fatalf("native calculator_action must never be called in semantic mode")
			return commandReply{}, true, nil
		case "list_accessible_elements":
			payload := `{"observationId":"obs_calc_1","elements":[` +
				`{"elementId":"el_1","name":"Clear","controlType":"ControlType.Button","supportedPatterns":["Invoke"],"x":10,"y":10,"width":50,"height":40,"enabled":true,"isPassword":false},` +
				`{"elementId":"el_2","name":"Seven","controlType":"ControlType.Button","supportedPatterns":["Invoke"],"x":10,"y":60,"width":50,"height":40,"enabled":true,"isPassword":false},` +
				`{"elementId":"el_3","name":"Multiply by","controlType":"ControlType.Button","supportedPatterns":["Invoke"],"x":70,"y":60,"width":50,"height":40,"enabled":true,"isPassword":false},` +
				`{"elementId":"el_4","name":"Eight","controlType":"ControlType.Button","supportedPatterns":["Invoke"],"x":10,"y":110,"width":50,"height":40,"enabled":true,"isPassword":false},` +
				`{"elementId":"el_5","name":"Equals","controlType":"ControlType.Button","supportedPatterns":["Invoke"],"x":70,"y":110,"width":50,"height":40,"enabled":true,"isPassword":false},` +
				`{"elementId":"el_6","name":"Display is 0","controlType":"ControlType.Text","automationId":"CalculatorResults","x":10,"y":0,"width":150,"height":30,"enabled":true,"isPassword":false,"actionable":false}` +
				`]}`
			return commandReply{OK: true, Message: "Found 6 accessible controls.", Data: json.RawMessage(payload)}, true, nil
		case "visual_action":
			if cmd.Action == "focus_window" {
				return commandReply{OK: true, Message: "Focused Calculator."}, true, nil
			}
			if cmd.Action != "activate_accessible_control" || cmd.ElementID == "" || cmd.ObservationID != "obs_calc_1" {
				t.Fatalf("expected element_id activation, got %#v", cmd)
			}
			step++
			disp := displays[min(step, len(displays)-1)]
			payload := `{"observationId":"obs_calc_1","elements":[` +
				`{"elementId":"el_1","name":"Clear","controlType":"ControlType.Button","supportedPatterns":["Invoke"],"x":10,"y":10,"width":50,"height":40,"enabled":true,"isPassword":false},` +
				`{"elementId":"el_2","name":"Seven","controlType":"ControlType.Button","supportedPatterns":["Invoke"],"x":10,"y":60,"width":50,"height":40,"enabled":true,"isPassword":false},` +
				`{"elementId":"el_3","name":"Multiply by","controlType":"ControlType.Button","supportedPatterns":["Invoke"],"x":70,"y":60,"width":50,"height":40,"enabled":true,"isPassword":false},` +
				`{"elementId":"el_4","name":"Eight","controlType":"ControlType.Button","supportedPatterns":["Invoke"],"x":10,"y":110,"width":50,"height":40,"enabled":true,"isPassword":false},` +
				`{"elementId":"el_5","name":"Equals","controlType":"ControlType.Button","supportedPatterns":["Invoke"],"x":70,"y":110,"width":50,"height":40,"enabled":true,"isPassword":false},` +
				`{"elementId":"el_6","name":"Display is ` + disp + `","controlType":"ControlType.Text","automationId":"CalculatorResults","x":10,"y":0,"width":150,"height":30,"enabled":true,"isPassword":false,"actionable":false}` +
				`]}`
			return commandReply{OK: true, Message: "Activated " + labels[cmd.ElementID] + "; display is " + disp, Data: json.RawMessage(payload)}, true, nil
		default:
			return commandReply{OK: true}, true, nil
		}
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "path-b", "Use semantic controls in Calculator to compute 7 * 8", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status != "completed" || !strings.Contains(st.Reply, "56") || step != 5 {
		t.Fatalf("Path B failed: status=%q step=%d reply=%q err=%q", st.Status, step, st.Reply, st.Error)
	}
	if !sawPreCollectedInventory.Load() {
		t.Fatal("Turn 1 outbound Azure request did not contain pre-collected accessibility inventory")
	}
	if st.TokenBreakdown == nil || st.TokenBreakdown.AccessibilityTokens == 0 {
		t.Fatalf("expected non-zero accessibility tokens: %#v", st.TokenBreakdown)
	}
	if st.Plan == nil || st.Plan.Complexity != "multi_step_semantic" {
		t.Fatalf("expected multi_step_semantic plan, got %#v", st.Plan)
	}
}

func TestCloudSemanticAzurePipeline_AutoInventoryOutboundBodyAndLocalSequence(t *testing.T) {
	var outboundBodies []string
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Errorf("decode outbound azure request: %v", err)
			return
		}
		outboundBodies = append(outboundBodies, testJSON(t, body))
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(`{"id":"az_1","output":[{"type":"function_call","call_id":"seq_1","name":"activate_accessible_sequence","arguments":"{\"observation_id\":\"obs_rot_0\",\"element_ids\":[\"el_1\",\"el_2\",\"el_3\",\"el_4\",\"el_5\"]}"}],"usage":{"input_tokens":500,"output_tokens":25,"total_tokens":525}}`))
			return
		}
		_, _ = w.Write([]byte(`{"id":"az_2","output":[{"type":"message","content":[{"type":"output_text","text":"Verified Calculator displays 56."}]}],"usage":{"input_tokens":600,"output_tokens":15,"total_tokens":615}}`))
	}))
	defer srv.Close()

	// Rotate observationId and renumber every element_id on every step to mirror real Windows 11 Calculator.
	displays := []string{"0", "0", "7", "7 ×", "8", "56"}
	buildInventory := func(step int) json.RawMessage {
		obs := "obs_rot_" + string(rune('0'+step))
		offset := step * 10
		id := func(k int) string { return "el_" + string(rune('0'+(offset+k)/10)) + string(rune('0'+(offset+k)%10)) }
		if step == 0 {
			id = func(k int) string { return "el_" + string(rune('0'+k)) }
		}
		raw, _ := json.Marshal(map[string]any{
			"observationId": obs,
			"elements": []map[string]any{
				{"elementId": id(1), "name": "Clear", "controlType": "ControlType.Button", "automationId": "clearButton", "supportedPatterns": []string{"Invoke"}, "enabled": true, "isPassword": false},
				{"elementId": id(2), "name": "Seven", "controlType": "ControlType.Button", "automationId": "num7Button", "supportedPatterns": []string{"Invoke"}, "enabled": true, "isPassword": false},
				{"elementId": id(3), "name": "Multiply by", "controlType": "ControlType.Button", "automationId": "multiplyButton", "supportedPatterns": []string{"Invoke"}, "enabled": true, "isPassword": false},
				{"elementId": id(4), "name": "Eight", "controlType": "ControlType.Button", "automationId": "num8Button", "supportedPatterns": []string{"Invoke"}, "enabled": true, "isPassword": false},
				{"elementId": id(5), "name": "Equals", "controlType": "ControlType.Button", "automationId": "equalButton", "supportedPatterns": []string{"Invoke"}, "enabled": true, "isPassword": false},
				{"elementId": id(6), "name": "Display is " + displays[min(step, len(displays)-1)], "controlType": "ControlType.Text", "automationId": "CalculatorResults", "enabled": true, "isPassword": false, "actionable": false},
			},
		})
		return raw
	}

	step := 0
	var listExecutedBeforeFirstAI atomic.Bool
	var autoListCalls atomic.Int32
	vCfg := defaultVisualAIConfig()
	vCfg.azureEnabled = true
	vCfg.azureAPIKey = "azure-test"
	vCfg.azureBaseURL = srv.URL
	vCfg.azureModel = "gpt-4.1-mini"
	vCfg.primaryProvider = "azure"

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = vCfg
	b.terra = newTerraClient(vCfg)
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Command {
		case "visual_task_start", "visual_task_complete":
			return commandReply{OK: true, Message: "ok"}, true, nil
		case "list_windows":
			return commandReply{OK: true, Data: json.RawMessage(`[{"title":"Calculator","process":"CalculatorApp","x":0,"y":0,"width":320,"height":480}]`)}, true, nil
		case "list_accessible_elements":
			autoListCalls.Add(1)
			if calls.Load() == 0 {
				listExecutedBeforeFirstAI.Store(true)
			}
			return commandReply{OK: true, Message: "Found 6 accessible controls.", Data: buildInventory(step)}, true, nil
		case "visual_action":
			if cmd.Action == "focus_window" {
				return commandReply{OK: true, Message: "Focused Calculator."}, true, nil
			}
			expectedObs := "obs_rot_" + string(rune('0'+step))
			if cmd.ObservationID != expectedObs {
				return commandReply{OK: false, ErrorCode: "stale_observation", Message: "Expected " + expectedObs + " got " + cmd.ObservationID}, true, nil
			}
			step++
			return commandReply{OK: true, Message: "Activated " + cmd.ElementID, Data: buildInventory(step)}, true, nil
		default:
			return commandReply{OK: true}, true, nil
		}
	}

	obj := "Open Calculator, select Clear, Seven, Multiply, Eight and Equals using accessible controls and verify 56"
	task, _, _ := b.visualTasks.create("owner", testDeviceID, "cloud-sem-1", obj, time.Now())
	b.runVisualTask(task)
	st := task.snapshot()

	if st.Status != "completed" || step != 5 || calls.Load() != 2 {
		t.Fatalf("cloud semantic pipeline failed: status=%q step=%d azureCalls=%d err=%q", st.Status, step, calls.Load(), st.Error)
	}
	if !listExecutedBeforeFirstAI.Load() || autoListCalls.Load() < 1 {
		t.Fatalf("expected automatic list_accessible_elements before Turn 1 (calls=%d)", autoListCalls.Load())
	}
	if st.Plan == nil || st.Plan.Complexity != "multi_step_semantic" {
		t.Fatalf("expected multi_step_semantic plan, got %#v", st.Plan)
	}
	if st.TokenBreakdown == nil || st.TokenBreakdown.AccessibilityTokens == 0 {
		t.Fatalf("expected accessibility_tokens > 0, got %#v", st.TokenBreakdown)
	}
	// Inspect the ACTUAL outbound Turn 1 Azure HTTP request body.
	turn1 := outboundBodies[0]
	for _, want := range []string{"obs_rot_0", "el_1", "el_2", "el_3", "el_4", "el_5", "Clear", "Seven", "Multiply by", "Eight", "Equals", "ControlType.Button", "Invoke"} {
		if !strings.Contains(turn1, want) {
			t.Fatalf("outbound Turn 1 Azure body missing %q: %s", want, turn1)
		}
	}
	// Inspect Turn 2 outbound body confirms Display is 56.
	if !strings.Contains(outboundBodies[1], "Display is 56") {
		t.Fatalf("outbound Turn 2 Azure body missing verified Display is 56: %s", outboundBodies[1])
	}
}

func TestCloudSemanticMalformedToolCallRecoversWithInventoryAndBlocksRepeats(t *testing.T) {
	inv := json.RawMessage(`{"observationId":"obs_m_1","elements":[{"elementId":"el_1","name":"Seven","controlType":"ControlType.Button","supportedPatterns":["Invoke"],"enabled":true,"isPassword":false}]}`)
	setupBridge := func(srvURL string) *bridge {
		vCfg := defaultVisualAIConfig()
		vCfg.azureEnabled = true
		vCfg.azureAPIKey = "azure-test"
		vCfg.azureBaseURL = srvURL
		vCfg.azureModel = "gpt-4.1-mini"
		vCfg.primaryProvider = "azure"
		b := newBridge(testToken, testAPIToken, nil)
		b.visualAICfg = vCfg
		b.terra = newTerraClient(vCfg)
		b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
			switch cmd.Command {
			case "visual_task_start", "visual_task_complete", "visual_task_cancel":
				return commandReply{OK: true}, true, nil
			case "list_windows":
				return commandReply{OK: true, Data: json.RawMessage(`[{"title":"Calculator","process":"CalculatorApp"}]`)}, true, nil
			case "list_accessible_elements":
				return commandReply{OK: true, Message: "Found 1 control.", Data: inv}, true, nil
			case "visual_action":
				if cmd.Action == "focus_window" {
					return commandReply{OK: true, Message: "Focused Calculator."}, true, nil
				}
				return commandReply{OK: true, Message: "Activated Seven.", Data: inv}, true, nil
			default:
				return commandReply{OK: true}, true, nil
			}
		}
		return b
	}

	t.Run("recovers_with_inventory", func(t *testing.T) {
		var turn2Body string
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			n := calls.Add(1)
			if n == 2 {
				turn2Body = testJSON(t, body)
			}
			w.Header().Set("Content-Type", "application/json")
			switch n {
			case 1:
				_, _ = w.Write([]byte(`{"id":"m1","output":[{"type":"function_call","call_id":"bad_1","name":"activate_accessible_control","arguments":"{\"element_id\":null,\"control_type\":null}"}]}`))
			case 2:
				_, _ = w.Write([]byte(`{"id":"m2","output":[{"type":"function_call","call_id":"ok_1","name":"activate_accessible_control","arguments":"{\"element_id\":\"el_1\",\"observation_id\":\"obs_m_1\"}"}]}`))
			default:
				_, _ = w.Write([]byte(`{"id":"m3","output":[{"type":"message","content":[{"type":"output_text","text":"Recovered and activated Seven."}]}]}`))
			}
		}))
		defer srv.Close()
		b := setupBridge(srv.URL)
		task, _, _ := b.visualTasks.create("owner", testDeviceID, "mal-recover", "Use semantic controls in Calculator to press Seven", time.Now())
		b.runVisualTask(task)
		st := task.snapshot()
		if st.Status != "completed" {
			t.Fatalf("expected recovery completion, got status=%q err=%q", st.Status, st.Error)
		}
		for _, want := range []string{"invalid_element_arguments", "obs_m_1", "valid_elements", "Seven"} {
			if !strings.Contains(turn2Body, want) {
				t.Fatalf("Turn 2 recovery payload missing %q: %s", want, turn2Body)
			}
		}
	})

	t.Run("blocks_repeated_identical_malformed", func(t *testing.T) {
		var calls atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := calls.Add(1)
			w.Header().Set("Content-Type", "application/json")
			id := "bad_" + string(rune('0'+n))
			_, _ = w.Write([]byte(`{"id":"` + id + `","output":[{"type":"function_call","call_id":"` + id + `","name":"activate_accessible_control","arguments":"{\"element_id\":null,\"control_type\":null}"}]}`))
		}))
		defer srv.Close()
		b := setupBridge(srv.URL)
		task, _, _ := b.visualTasks.create("owner", testDeviceID, "mal-repeat", "Use semantic controls in Calculator to press Seven", time.Now())
		b.runVisualTask(task)
		st := task.snapshot()
		if st.Status != "failed" || st.TerminationReason != "repeated_malformed_tool_call" {
			t.Fatalf("expected repeated_malformed_tool_call, got status=%q reason=%q err=%q", st.Status, st.TerminationReason, st.Error)
		}
		if calls.Load() != 2 {
			t.Fatalf("expected stop after 2 identical malformed calls, got %d", calls.Load())
		}
	})
}

func TestCloudSemanticStaleObservationRejectedAndRefreshed(t *testing.T) {
	var turn2Body string
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		n := calls.Add(1)
		if n == 2 {
			turn2Body = testJSON(t, body)
		}
		w.Header().Set("Content-Type", "application/json")
		switch n {
		case 1:
			_, _ = w.Write([]byte(`{"id":"s1","output":[{"type":"function_call","call_id":"seq_stale","name":"activate_accessible_sequence","arguments":"{\"observation_id\":\"obs_stale\",\"element_ids\":[\"el_1\"]}"}]}`))
		case 2:
			_, _ = w.Write([]byte(`{"id":"s2","output":[{"type":"function_call","call_id":"seq_fresh","name":"activate_accessible_sequence","arguments":"{\"observation_id\":\"obs_fresh_2\",\"element_ids\":[\"el_1\"]}"}]}`))
		default:
			_, _ = w.Write([]byte(`{"id":"s3","output":[{"type":"message","content":[{"type":"output_text","text":"Activated after refresh."}]}]}`))
		}
	}))
	defer srv.Close()

	var listCount atomic.Int32
	vCfg := defaultVisualAIConfig()
	vCfg.azureEnabled = true
	vCfg.azureAPIKey = "azure-test"
	vCfg.azureBaseURL = srv.URL
	vCfg.azureModel = "gpt-4.1-mini"
	vCfg.primaryProvider = "azure"

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = vCfg
	b.terra = newTerraClient(vCfg)
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Command {
		case "visual_task_start", "visual_task_complete":
			return commandReply{OK: true}, true, nil
		case "list_windows":
			return commandReply{OK: true, Data: json.RawMessage(`[{"title":"Calculator","process":"CalculatorApp"}]`)}, true, nil
		case "list_accessible_elements":
			obs := "obs_fresh_1"
			if listCount.Add(1) >= 2 {
				obs = "obs_fresh_2"
			}
			data := json.RawMessage(`{"observationId":"` + obs + `","elements":[{"elementId":"el_1","name":"Seven","controlType":"ControlType.Button","supportedPatterns":["Invoke"],"enabled":true,"isPassword":false}]}`)
			return commandReply{OK: true, Data: data}, true, nil
		case "visual_action":
			if cmd.Action == "focus_window" {
				return commandReply{OK: true}, true, nil
			}
			return commandReply{OK: true, Message: "Activated Seven.", Data: json.RawMessage(`{"observationId":"obs_fresh_3","elements":[{"elementId":"el_1","name":"Display is 7","controlType":"ControlType.Text","automationId":"CalculatorResults","enabled":true,"isPassword":false,"actionable":false}]}`)}, true, nil
		default:
			return commandReply{OK: true}, true, nil
		}
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "stale-1", "Use semantic controls in Calculator to press Seven", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status != "completed" {
		t.Fatalf("expected completion after stale refresh, got status=%q err=%q", st.Status, st.Error)
	}
	if !strings.Contains(turn2Body, "stale_observation") || !strings.Contains(turn2Body, "obs_fresh_2") {
		t.Fatalf("Turn 2 did not receive stale_observation and refreshed obs_fresh_2: %s", turn2Body)
	}
}

func TestSemanticClassificationCoversNaturalPhrasingsAndVisualTasksNeverFallBackToSingleStep(t *testing.T) {
	vCfg := defaultVisualAIConfig()
	phrasings := []string{
		"Open Calculator, select Clear, Seven, Multiply, Eight and Equals using accessible controls and verify 56",
		"Use UI Automation in Calculator to compute 7 * 8",
		"Use semantic workflow on Calculator with element IDs",
	}
	for _, msg := range phrasings {
		c := classifyTask(msg, vCfg)
		if c.Kind != taskKindVisualAutopilot || c.ExecutionMode != "semantic" || c.TargetApp != "calculator" {
			t.Fatalf("%q misclassified: %#v", msg, c)
		}
		plan := compileExecutionPlan(msg, c, "azure")
		if plan.Complexity != "multi_step_semantic" || len(plan.Steps) < 4 {
			t.Fatalf("%q produced wrong plan: %#v", msg, plan)
		}
	}
}

func TestAcceptancePathC_PureVisualCalculatorUsesScreenshotsAndBoundsContext(t *testing.T) {
	clicks := [][2]int{{100, 100}, {120, 200}, {220, 200}, {160, 200}, {220, 280}}
	clickNames := []string{"Clear", "Seven", "Multiply by", "Eight", "Equals"}
	var frameSeq atomic.Int32
	var calls atomic.Int32
	maxImagesSeen := 0

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Tools []map[string]any  `json:"tools"`
			Input []json.RawMessage `json:"input"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		for _, tool := range req.Tools {
			name, _ := tool["name"].(string)
			if name == "calculator_action" || name == "activate_accessible_control" {
				t.Errorf("visual_only mode exposed forbidden tool %q", name)
			}
		}
		if err := validateStatelessToolTranscript(req.Input); err != nil {
			t.Errorf("invalid stateless continuation: %v", err)
		}
		imgCount := 0
		for _, item := range req.Input {
			imgCount += strings.Count(string(item), `"input_image"`)
		}
		if imgCount > maxImagesSeen {
			maxImagesSeen = imgCount
		}

		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case n == 1:
			_, _ = w.Write([]byte(`{"id":"v1","output":[{"type":"function_call","call_id":"cap_1","name":"capture_screen","arguments":"{\"target\":\"window\",\"window_title\":\"Calculator\"}"}],"usage":{"input_tokens":300,"output_tokens":10,"total_tokens":310}}`))
		case int(n-2) < len(clicks):
			pt := clicks[int(n-2)]
			body, _ := json.Marshal(map[string]any{
				"id": "vc",
				"output": []any{map[string]any{
					"type": "function_call", "call_id": "clk_" + clickNames[int(n-2)],
					"name": "click_at", "arguments": mustMarshal(map[string]int{"x": pt[0], "y": pt[1]}),
				}},
				"usage": map[string]int{"input_tokens": 400, "output_tokens": 12, "total_tokens": 412},
			})
			_, _ = w.Write(body)
		default:
			_, _ = w.Write([]byte(`{"id":"v_done","output":[{"type":"message","content":[{"type":"output_text","text":"Pure visual Calculator click sequence verified 56."}]}],"usage":{"input_tokens":380,"output_tokens":15,"total_tokens":395}}`))
		}
	}))
	defer srv.Close()

	vCfg := defaultVisualAIConfig()
	vCfg.azureEnabled = true
	vCfg.azureAPIKey = "azure-test"
	vCfg.azureBaseURL = srv.URL
	vCfg.azureModel = "gpt-4.1-mini"
	vCfg.primaryProvider = "azure"

	clickIdx := 0
	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = vCfg
	b.terra = newTerraClient(vCfg)
	b.aiConfig.maxVisualInputTokens = 15000
	b.aiConfig.maxVisualTotalTokens = 20000
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Command {
		case "visual_task_start", "visual_task_complete":
			return commandReply{OK: true, Message: "ok"}, true, nil
		case "capture_screen":
			shade := uint8(20 + frameSeq.Add(1)*25)
			jpegB64 := makeTestJPEG(t, 320, 480, shade)
			data, _ := json.Marshal(map[string]any{
				"mimeType": "image/jpeg", "imageBase64": jpegB64,
				"captureId": "cap_" + string(rune('a'+shade)),
				"imageWidth": 320, "imageHeight": 480,
				"screenLeft": 0, "screenTop": 0, "screenWidth": 320, "screenHeight": 480,
				"windowTitle": "Calculator",
			})
			return commandReply{OK: true, Message: "Screenshot captured.", Data: data}, true, nil
		case "visual_action":
			name := clickNames[min(clickIdx, len(clickNames)-1)]
			clickIdx++
			diag, _ := json.Marshal(map[string]any{
				"desktopX": cmd.X, "desktopY": cmd.Y, "cursorX": cmd.X, "cursorY": cmd.Y,
				"hitControlName": name, "hitControlType": "ControlType.Button",
			})
			return commandReply{OK: true, Message: "Clicked " + name, Data: diag}, true, nil
		default:
			return commandReply{OK: true}, true, nil
		}
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "path-c", "Pure visual Calculator test: click 7 * 8 without native arithmetic", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status != "completed" || !strings.Contains(st.Reply, "56") || clickIdx != 5 {
		t.Fatalf("Path C failed: status=%q clickIdx=%d err=%q", st.Status, clickIdx, st.Error)
	}
	if maxImagesSeen > 1 {
		t.Fatalf("historical screenshots accumulated: maxImagesSeen=%d (want <= 1)", maxImagesSeen)
	}
}

func TestErrorResetCycleStopsEvenWithFreshCaptureIDs(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if n == 1 {
			_, _ = w.Write([]byte(`{"id":"e1","output":[{"type":"function_call","call_id":"cap0","name":"capture_screen","arguments":"{\"target\":\"window\",\"window_title\":\"Calculator\"}"}]}`))
			return
		}
		// Alternate Clear (100,100) and Reciprocal 1/x (100,180) forever!
		x, y := 100, 100
		if n%2 == 1 {
			y = 180
		}
		body, _ := json.Marshal(map[string]any{
			"id": "loop",
			"output": []any{map[string]any{
				"type": "function_call", "call_id": "clk_" + string(rune('a'+n)),
				"name": "click_at", "arguments": mustMarshal(map[string]int{"x": x, "y": y}),
			}},
		})
		_, _ = w.Write(body)
	}))
	defer srv.Close()

	vCfg := defaultVisualAIConfig()
	vCfg.azureEnabled = true
	vCfg.azureAPIKey = "azure-test"
	vCfg.azureBaseURL = srv.URL
	vCfg.azureModel = "gpt-4.1-mini"
	vCfg.primaryProvider = "azure"

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = vCfg
	b.terra = newTerraClient(vCfg)
	var capN atomic.Int32
	sameJPEG := makeTestJPEG(t, 320, 480, 80)
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Command {
		case "visual_task_start", "visual_task_cancel":
			return commandReply{OK: true}, true, nil
		case "capture_screen":
			id := "fresh_cap_" + string(rune('0'+capN.Add(1))) // Always a brand new capture_id!
			data, _ := json.Marshal(map[string]any{
				"mimeType": "image/jpeg", "imageBase64": sameJPEG,
				"captureId": id, "imageWidth": 320, "imageHeight": 480,
				"screenWidth": 320, "screenHeight": 480, "windowTitle": "Calculator",
			})
			return commandReply{OK: true, Message: "Screenshot captured.", Data: data}, true, nil
		case "visual_action":
			name := "Clear"
			if cmd.Y == 180 {
				name = "Reciprocal"
			}
			diag, _ := json.Marshal(map[string]any{
				"desktopX": cmd.X, "desktopY": cmd.Y, "cursorX": cmd.X, "cursorY": cmd.Y,
				"hitControlName": name, "hitControlType": "ControlType.Button",
			})
			return commandReply{OK: true, Message: "Clicked " + name, Data: diag}, true, nil
		default:
			return commandReply{OK: true}, true, nil
		}
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "loop-1", "Pure visual Calculator test: 7 * 8", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.Status != "failed" || (st.TerminationReason != "error_reset_cycle" && st.TerminationReason != "no_progress_loop") {
		t.Fatalf("expected error_reset_cycle or no_progress_loop failure, got status=%q reason=%q err=%q", st.Status, st.TerminationReason, st.Error)
	}
	if calls.Load() > 6 {
		t.Fatalf("loop ran too many turns: %d (want <= 6)", calls.Load())
	}
}

func TestZeroDistanceDragRejected(t *testing.T) {
	_, err := visualCommandForFunction(geminiFunctionCall{
		Name: "drag_between",
		Args: map[string]json.RawMessage{
			"x": json.RawMessage(`100`), "y": json.RawMessage(`100`),
			"to_x": json.RawMessage(`101`), "to_y": json.RawMessage(`101`),
		},
	}, testDeviceID)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "zero-distance") {
		t.Fatalf("expected zero-distance drag rejection, got %v", err)
	}

	_, _, err = translateComputerCall(json.RawMessage(`{"type":"drag","path":[{"x":50,"y":50},{"x":50,"y":50}]}`), testDeviceID)
	if err == nil || !strings.Contains(strings.ToLower(err.Error()), "zero-distance") {
		t.Fatalf("expected computer_call zero-distance drag rejection, got %v", err)
	}
}

func TestJPEGDimensionMismatchRejected(t *testing.T) {
	realJPEG := makeTestJPEG(t, 640, 480, 90)
	data, _ := json.Marshal(map[string]any{
		"mimeType": "image/jpeg", "imageBase64": realJPEG,
		"captureId": "mismatch", "imageWidth": 800, "imageHeight": 600,
		"screenWidth": 800, "screenHeight": 600,
	})
	_, _, err := executeVisualFunctionCall(context.Background(), testDeviceID,
		geminiFunctionCall{Name: "capture_screen"},
		command{Command: "capture_screen"},
		func(context.Context, string, command) (commandReply, bool, error) {
			return commandReply{OK: true, Data: data}, true, nil
		})
	if err == nil || !strings.Contains(err.Error(), "mismatch") {
		t.Fatalf("expected JPEG dimension mismatch error, got %v", err)
	}
}

func TestTerraTokenBudgetCeilingEnforced(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"b1","output":[{"type":"function_call","call_id":"lw","name":"list_windows","arguments":"{}"}],"usage":{"input_tokens":500,"output_tokens":20,"total_tokens":520}}`))
	}))
	defer srv.Close()

	vCfg := defaultVisualAIConfig()
	vCfg.azureEnabled = true
	vCfg.azureAPIKey = "azure-test"
	vCfg.azureBaseURL = srv.URL
	vCfg.azureModel = "gpt-4.1-mini"
	vCfg.primaryProvider = "azure"

	b := newBridge(testToken, testAPIToken, nil)
	b.visualAICfg = vCfg
	b.terra = newTerraClient(vCfg)
	b.aiConfig.maxVisualInputTokens = 100
	b.aiConfig.maxVisualTotalTokens = 200
	b.visualExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		return commandReply{OK: true}, true, nil
	}

	task, _, _ := b.visualTasks.create("owner", testDeviceID, "budget-1", "Pure visual test", time.Now())
	b.runVisualTask(task)
	st := task.snapshot()
	if st.TerminationReason != "token_budget_exhausted" {
		t.Fatalf("expected token_budget_exhausted, got status=%q reason=%q", st.Status, st.TerminationReason)
	}
}

func TestPlanExecutionTrackerAndRecoveryPlanner(t *testing.T) {
	plan := compileExecutionPlan("open settings and check display", classifyTask("open settings and click the display button", defaultVisualAIConfig()), "azure")
	tracker := newPlanExecutionTracker(plan)
	if active := tracker.ActiveStep(); active == nil || active.ID != "resolve_target" {
		t.Fatalf("expected resolve_target first, got %#v", active)
	}
	if !tracker.MarkPostconditionVerified("window_foreground") {
		t.Fatal("expected window_foreground to advance plan")
	}
	if active := tracker.ActiveStep(); active == nil || active.ID != "inspect" {
		t.Fatalf("expected inspect next, got %#v", active)
	}

	var sawNoTools bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req geminiRequest
		_ = json.NewDecoder(r.Body).Decode(&req)
		sawNoTools = len(req.Tools) == 0
		writeGeminiParts(w, json.RawMessage(`{"text":"Click the Seven button instead of Clear."}`))
	}))
	defer srv.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "test-key"
	cfg.endpoint = srv.URL + "/v1beta"
	guidance, _, _, err := newGeminiClient(cfg).planRecovery(context.Background(), "Calculate 7 * 8", &taskCheckpoint{}, "Repeated Clear")
	if err != nil || !sawNoTools || !strings.Contains(guidance, "Seven") {
		t.Fatalf("unexpected recovery result: guidance=%q sawNoTools=%v err=%v", guidance, sawNoTools, err)
	}
}

func TestSemanticProgressTrackerDetectsNoProgressStreak(t *testing.T) {
	pt := newVisualProgressTracker()
	cmd := command{Command: "visual_action", Action: "click", X: 100, Y: 100}
	_, _, _ = pt.RecordObservation("hashA", "0")
	if _, err := pt.RecordDispatch(cmd, "Seven", "hashA"); err != nil {
		t.Fatal(err)
	}
	if progressed, _, err := pt.RecordObservation("hashA", "0"); progressed || err != nil {
		t.Fatalf("expected no progress without fatal on attempt 1: progressed=%v err=%v", progressed, err)
	}
	if _, err := pt.RecordDispatch(cmd, "Seven", "hashA"); err != nil {
		t.Fatal(err)
	}
	_, _, err := pt.RecordObservation("hashA", "0")
	if !errors.Is(err, errVisualNoProgress) {
		t.Fatalf("expected errVisualNoProgress on repeated unchanged click, got %v", err)
	}
}
