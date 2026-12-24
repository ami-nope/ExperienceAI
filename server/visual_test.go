package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestVisualFunctionValidationRejectsUnknownCapabilities(t *testing.T) {
	tests := []struct {
		name string
		call geminiFunctionCall
	}{
		{
			name: "arbitrary shell function",
			call: geminiFunctionCall{Name: "run_shell", Args: map[string]json.RawMessage{"command": json.RawMessage(`"whoami"`)}},
		},
		{
			name: "unknown app",
			call: geminiFunctionCall{Name: "launch_visual_app", Args: map[string]json.RawMessage{"app": json.RawMessage(`"powershell"`)}},
		},
		{
			name: "extra shell argument",
			call: geminiFunctionCall{Name: "capture_screen", Args: map[string]json.RawMessage{"shell": json.RawMessage(`true`)}},
		},
		{
			name: "unsupported action",
			call: geminiFunctionCall{Name: "visual_action", Args: map[string]json.RawMessage{"action": json.RawMessage(`"run_shell"`)}},
		},
		{
			name: "out-of-bounds click",
			call: geminiFunctionCall{Name: "visual_action", Args: map[string]json.RawMessage{
				"action": json.RawMessage(`"click"`), "x": json.RawMessage(`32768`), "y": json.RawMessage(`0`),
			}},
		},
		{
			name: "password argument",
			call: geminiFunctionCall{Name: "visual_action", Args: map[string]json.RawMessage{
				"action": json.RawMessage(`"type_text"`), "text": json.RawMessage(`"secret"`), "password": json.RawMessage(`"value"`),
			}},
		},
		{
			name: "invalid UI automation type",
			call: geminiFunctionCall{Name: "activate_accessible_control", Args: map[string]json.RawMessage{
				"element_name": json.RawMessage(`"Open"`), "control_type": json.RawMessage(`"ControlType.Document"`),
			}},
		},
		{
			name: "extra coordinate argument on click",
			call: geminiFunctionCall{Name: "click_at", Args: map[string]json.RawMessage{
				"x": json.RawMessage(`10`), "y": json.RawMessage(`20`), "text": json.RawMessage(`"unexpected"`),
			}},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := visualCommandForFunction(test.call, testDeviceID); err == nil {
				t.Fatal("expected invalid visual function call to be rejected")
			}
		})
	}
}

func TestVisualTaskPassesScreenshotToGeminiAndExecutesValidatedAction(t *testing.T) {
	const jpegBase64 = "/9j/2Q=="
	var providerCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		var payload geminiRequest
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Errorf("decode provider request: %v", err)
			return
		}
		if payload.GenerationConfig.MaxOutputTokens != maxGeminiOutputTokens {
			t.Errorf("visual output limit=%d, want %d",
				payload.GenerationConfig.MaxOutputTokens, maxGeminiOutputTokens)
		}
		if payload.SystemInstruction == nil ||
			!strings.Contains(rawPartText(payload.SystemInstruction.Parts[0]), "untrusted") {
			t.Error("visual safety instruction was not supplied")
		}
		call := providerCalls.Add(1)
		switch call {
		case 1:
			if len(payload.Tools) != 1 || len(payload.Tools[0].FunctionDeclarations) != 16 {
				t.Errorf("unexpected visual tool declarations: %#v", payload.Tools)
			}
			writeGeminiParts(response, json.RawMessage(
				`{"functionCall":{"id":"capture-1","name":"capture_screen","args":{"target":"desktop"}},"thoughtSignature":"private-visual-signature"}`,
			))
		case 2:
			var sawSignature, sawFunctionResponse, sawImage bool
			for _, content := range payload.Contents {
				for _, part := range content.Parts {
					var fields map[string]json.RawMessage
					if json.Unmarshal(part, &fields) != nil {
						continue
					}
					if _, exists := fields["thoughtSignature"]; exists {
						sawSignature = true
					}
					if _, exists := fields["functionResponse"]; exists {
						sawFunctionResponse = true
					}
					if rawImage, exists := fields["inlineData"]; exists {
						var image struct {
							MimeType string `json:"mimeType"`
							Data     string `json:"data"`
						}
						_ = json.Unmarshal(rawImage, &image)
						sawImage = image.MimeType == "image/jpeg" && image.Data == jpegBase64
					}
				}
			}
			if !sawSignature || !sawFunctionResponse || !sawImage {
				t.Errorf("screenshot context was not preserved: signature=%t response=%t image=%t", sawSignature, sawFunctionResponse, sawImage)
			}
			writeGeminiParts(response, json.RawMessage(
				`{"functionCall":{"id":"click-1","name":"click_at","args":{"x":10,"y":20}}}`,
			))
		case 3:
			sawFreshFrame := false
			for _, content := range payload.Contents {
				for _, part := range content.Parts {
					if strings.Contains(string(part), `"inlineData"`) {
						sawFreshFrame = true
					}
					if strings.Contains(string(part), "Current screenshot observation:") {
						sawFreshFrame = true
					}
				}
			}
			if !sawFreshFrame {
				t.Error("the next inference did not receive a fresh post-click observation")
			}
			writeGeminiText(response, "The requested desktop task is complete.")
		default:
			t.Errorf("unexpected extra Gemini request %d", call)
			http.Error(response, "unexpected call", http.StatusInternalServerError)
		}
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	client := newGeminiClient(cfg)
	image, err := json.Marshal(visualScreenData{
		MimeType: "image/jpeg", ImageBase64: jpegBase64, ImageWidth: 800, ImageHeight: 450,
		ScreenWidth: 1600, ScreenHeight: 900,
	})
	if err != nil {
		t.Fatal(err)
	}
	var executed []command
	var recorded []chatAction
	var diagnostics []visualInferenceDiagnostic
	run, err := client.runVisualTask(
		context.Background(), "Open the visible project window.", testDeviceID, testDeviceID, 5, 15000, 20000, 20,
		func(_ context.Context, _ string, requested command) (commandReply, bool, error) {
			executed = append(executed, requested)
			if requested.Command == "capture_screen" {
				return commandReply{OK: true, Message: "Screenshot captured.", Data: image}, true, nil
			}
			if requested.Command != "visual_action" || requested.Action != "click" || requested.X != 10 || requested.Y != 20 {
				t.Errorf("unexpected validated action: %#v", requested)
			}
			return commandReply{OK: true, Message: "Click completed."}, true, nil
		},
		func(string) {},
		func(action chatAction, _ time.Time) { recorded = append(recorded, action) },
		func(diagnostic visualInferenceDiagnostic) { diagnostics = append(diagnostics, diagnostic) },
	)
	if err != nil {
		t.Fatal(err)
	}
	if providerCalls.Load() != 3 || len(executed) != 3 || len(run.actions) != 2 ||
		run.reply != "The requested desktop task is complete." ||
		run.actions[0].Outcome != "executed" || run.actions[1].Outcome != "executed" ||
		len(recorded) != 2 || !strings.Contains(run.model, "gemini") || len(diagnostics) != 3 ||
		diagnostics[0].ToolName != "capture_screen" || diagnostics[0].ToolOutcome != "executed" ||
		diagnostics[1].ToolName != "click_at" || diagnostics[1].ToolOutcome != "executed" ||
		diagnostics[1].AttachedScreenshots != 1 || diagnostics[1].ScreenshotBytes != 4 ||
		diagnostics[1].CoordinateTransformation == nil ||
		diagnostics[1].CoordinateTransformation.DesktopX != 20 ||
		diagnostics[1].CoordinateTransformation.DesktopY != 40 {
		t.Fatalf("unexpected visual task outcome: calls=%d executed=%#v run=%#v diagnostics=%#v",
			providerCalls.Load(), executed, run, diagnostics)
	}
	if base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8, 0xff, 0xd9}) != jpegBase64 {
		t.Fatal("test screenshot fixture is invalid")
	}
}

func TestAccessibleControlRefreshAvoidsScreenshotUntilNeeded(t *testing.T) {
	const jpegBase64 = "/9j/2Q=="
	var providerCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		var payload geminiRequest
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Errorf("decode provider request: %v", err)
			return
		}
		call := providerCalls.Add(1)
		switch call {
		case 1:
			writeGeminiParts(response, json.RawMessage(
				`{"functionCall":{"id":"initial","name":"capture_screen","args":{"target":"window","window_title":"Calculator"}}}`,
			))
		case 2:
			writeGeminiParts(response, json.RawMessage(
				`{"functionCall":{"id":"activate-one","name":"activate_accessible_control","args":{"element_name":"2","control_type":"ControlType.Button"}}}`,
			))
		case 3:
			var encoded []byte
			for _, content := range payload.Contents {
				for _, part := range content.Parts {
					encoded = append(encoded, part...)
				}
			}
			if strings.Contains(string(encoded), `"inlineData"`) ||
				!strings.Contains(string(encoded), "Equals") {
				t.Errorf("UIA refresh should replace the stale screenshot with fresh accessible controls: %s", encoded)
			}
			writeGeminiParts(response, json.RawMessage(
				`{"functionCall":{"id":"final-observation","name":"capture_screen","args":{"target":"window","window_title":"Calculator"}}}`,
			))
		case 4:
			var foundImage bool
			for _, content := range payload.Contents {
				for _, part := range content.Parts {
					foundImage = foundImage || strings.Contains(string(part), `"inlineData"`)
				}
			}
			if !foundImage {
				t.Error("the explicitly requested final visual verification needs a fresh screenshot")
			}
			writeGeminiText(response, "The displayed result is 1200.")
		default:
			t.Errorf("unexpected extra Gemini request %d", call)
			http.Error(response, "unexpected call", http.StatusInternalServerError)
		}
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	client := newGeminiClient(cfg)
	image, err := json.Marshal(visualScreenData{
		MimeType: "image/jpeg", ImageBase64: jpegBase64, ImageWidth: 502, ImageHeight: 810,
		ScreenWidth: 502, ScreenHeight: 810,
	})
	if err != nil {
		t.Fatal(err)
	}
	accessible, err := json.Marshal([]visualAccessibleElement{
		{Name: "Equals", ControlType: "ControlType.Button", Enabled: true, X: 400, Y: 700, Width: 50, Height: 50},
	})
	if err != nil {
		t.Fatal(err)
	}
	var executed []command
	var diagnostics []visualInferenceDiagnostic
	run, err := client.runVisualTask(
		context.Background(), "Calculate 25 times 48 and verify the result.", testDeviceID, testDeviceID,
		8, 15000, 20000, 8,
		func(_ context.Context, _ string, requested command) (commandReply, bool, error) {
			executed = append(executed, requested)
			switch requested.Command {
			case "capture_screen":
				return commandReply{OK: true, Message: "Screenshot captured.", Data: image}, true, nil
			case "visual_action":
				if requested.Action != "activate_accessible_control" {
					t.Errorf("expected a UIA action, got %#v", requested)
				}
				return commandReply{OK: true, Message: "Activated and refreshed controls.", Data: accessible}, true, nil
			default:
				t.Errorf("unexpected command: %#v", requested)
				return commandReply{}, false, errors.New("unexpected command")
			}
		},
		nil, nil,
		func(diagnostic visualInferenceDiagnostic) { diagnostics = append(diagnostics, diagnostic) },
	)
	if err != nil {
		t.Fatal(err)
	}
	if providerCalls.Load() != 4 || len(executed) != 3 || len(run.actions) != 3 ||
		run.reply != "The displayed result is 1200." || len(diagnostics) != 4 ||
		diagnostics[2].AttachedScreenshots != 0 || diagnostics[3].AttachedScreenshots != 1 {
		t.Fatalf("unexpected refreshed UIA flow: calls=%d commands=%#v run=%#v diagnostics=%#v",
			providerCalls.Load(), executed, run, diagnostics)
	}
}

func TestVisualLoopStopsRepeatedCircularCaptureFocusFailures(t *testing.T) {
	var providerCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		var payload geminiRequest
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Errorf("decode provider request: %v", err)
			return
		}
		call := providerCalls.Add(1)
		switch call {
		case 2, 3:
			var encoded []byte
			for _, content := range payload.Contents {
				for _, part := range content.Parts {
					encoded = append(encoded, part...)
				}
			}
			wantCode := "capture_target_not_foreground"
			if call == 3 {
				wantCode = "stale_observation"
			}
			if !strings.Contains(string(encoded), wantCode) {
				t.Errorf("actionable error code %q was not returned to Gemini: %s", wantCode, encoded)
			}
		}
		switch call {
		case 1:
			writeGeminiParts(response, json.RawMessage(
				`{"functionCall":{"id":"capture-1","name":"capture_screen","args":{"target":"window","window_title":"Calculator"}}}`,
			))
		case 2:
			writeGeminiParts(response, json.RawMessage(
				`{"functionCall":{"id":"focus-1","name":"focus_window","args":{"window_title":"Calculator"}}}`,
			))
		case 3:
			writeGeminiParts(response, json.RawMessage(
				`{"functionCall":{"id":"capture-3","name":"capture_screen","args":{"target":"window","window_title":"Calculator"}}}`,
			))
		default:
			t.Errorf("repeated failure consumed an extra model request: %d", call)
			http.Error(response, "unexpected call", http.StatusInternalServerError)
		}
	}))
	defer provider.Close()
	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	client := newGeminiClient(cfg)
	var executed []command

	run, err := client.runVisualTask(
		context.Background(), "Use Calculator.", testDeviceID, testDeviceID,
		10, 15000, 20000, 20,
		func(_ context.Context, _ string, requested command) (commandReply, bool, error) {
			executed = append(executed, requested)
			if requested.Command == "capture_screen" {
				return commandReply{
					OK: false, ErrorCode: "capture_target_not_foreground",
					Message: "Call focus_window with the exact title, then capture again.",
				}, true, nil
			}
			return commandReply{
				OK: false, ErrorCode: "stale_observation",
				Message: "Focus does not require an observation; capture after focusing.",
			}, true, nil
		},
		nil, nil, nil,
	)
	if !errors.Is(err, errVisualRepeatedFailure) || providerCalls.Load() != 3 ||
		len(executed) != 3 || len(run.actions) != 3 {
		t.Fatalf("repeated capture/focus failures were not stopped: calls=%d executed=%#v run=%#v err=%v",
			providerCalls.Load(), executed, run, err)
	}
	if run.actions[0].Outcome != "failed" || run.actions[1].Outcome != "not_executed" ||
		run.actions[2].Outcome != "failed" {
		t.Fatalf("failed lifecycle outcomes were not recorded: %#v", run.actions)
	}
}

func TestLocallyAuthorizedCalculatorCanSelectObserveAndProceed(t *testing.T) {
	const jpegBase64 = "/9j/2Q=="
	var providerCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		call := providerCalls.Add(1)
		functionCalls := []string{
			`{"functionCall":{"id":"launch","name":"launch_visual_app","args":{"app":"calculator"}}}`,
			`{"functionCall":{"id":"windows","name":"list_windows","args":{}}}`,
			`{"functionCall":{"id":"focus","name":"focus_window","args":{"window_title":"Calculator"}}}`,
			`{"functionCall":{"id":"observe","name":"capture_screen","args":{"target":"window","window_title":"Calculator"}}}`,
			`{"functionCall":{"id":"click","name":"click_at","args":{"x":200,"y":100}}}`,
			`{"functionCall":{"id":"refresh","name":"capture_screen","args":{"target":"window","window_title":"Calculator"}}}`,
		}
		if int(call) <= len(functionCalls) {
			writeGeminiParts(response, json.RawMessage(functionCalls[call-1]))
			return
		}
		if call == 7 {
			writeGeminiText(response, "Calculator is visible and ready.")
			return
		}
		t.Errorf("unexpected Calculator flow request %d", call)
		http.Error(response, "unexpected call", http.StatusInternalServerError)
	}))
	defer provider.Close()
	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	client := newGeminiClient(cfg)
	image, err := json.Marshal(visualScreenData{
		MimeType: "image/jpeg", ImageBase64: jpegBase64, ImageWidth: 800, ImageHeight: 450,
		ScreenWidth: 1600, ScreenHeight: 900,
	})
	if err != nil {
		t.Fatal(err)
	}
	var executed []command
	run, err := client.runVisualTask(
		context.Background(), "Open Calculator and calculate 25 times 48.", testDeviceID, testDeviceID,
		10, 15000, 20000, 20,
		func(_ context.Context, _ string, requested command) (commandReply, bool, error) {
			executed = append(executed, requested)
			switch requested.Command {
			case "launch_visual_app":
				if requested.App != "calculator" {
					t.Errorf("unexpected app launch: %#v", requested)
				}
			case "list_windows":
				data, marshalErr := json.Marshal([]visualWindowSummary{
					{Title: "Calculator", Process: "Calculator", Width: 800, Height: 600},
				})
				if marshalErr != nil {
					return commandReply{}, false, marshalErr
				}
				return commandReply{OK: true, Message: "Found Calculator.", Data: data}, true, nil
			case "visual_action":
				switch requested.Action {
				case "focus_window":
					if requested.WindowTitle != "Calculator" {
						t.Errorf("focus did not select the listed Calculator window: %#v", requested)
					}
				case "click":
					if requested.X != 200 || requested.Y != 100 {
						t.Errorf("unexpected post-observation action: %#v", requested)
					}
				default:
					t.Errorf("unexpected visual action: %#v", requested)
				}
			case "capture_screen":
				if requested.Action != "window" || requested.WindowTitle != "Calculator" {
					t.Errorf("capture did not use the selected window: %#v", requested)
				}
				return commandReply{OK: true, Message: "Screenshot captured.", Data: image}, true, nil
			default:
				t.Errorf("unexpected Calculator command: %#v", requested)
			}
			return commandReply{OK: true, Message: "Confirmed."}, true, nil
		},
		nil, nil, nil,
	)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"launch_visual_app", "list_windows", "visual_action",
		"capture_screen", "visual_action", "capture_screen", "capture_screen",
	}
	if len(executed) != len(want) || len(run.actions) != len(want)-1 ||
		providerCalls.Load() != 7 || run.reply != "Calculator is visible and ready." {
		t.Fatalf("Calculator flow did not progress: calls=%d executed=%#v run=%#v",
			providerCalls.Load(), executed, run)
	}
	for index, name := range want {
		if executed[index].Command != name || (index < len(run.actions) && run.actions[index].Outcome != "executed") {
			t.Fatalf("Calculator flow action %d was not confirmed: command=%#v actions=%#v",
				index, executed[index], run.actions)
		}
	}
}

func TestVisualDeclarationsUseNarrowActionSchemas(t *testing.T) {
	tools := nativeVisualTools()
	if len(tools) != 1 {
		t.Fatalf("expected one Gemini tool set, got %d", len(tools))
	}
	foundClick, foundActivation, foundBroadAction := false, false, false
	for _, declaration := range tools[0].FunctionDeclarations {
		switch declaration.Name {
		case "click_at":
			foundClick = true
			properties := declaration.Parameters["properties"].(map[string]any)
			if len(properties) != 2 || declaration.Parameters["required"] == nil {
				t.Fatalf("click schema is not narrow: %#v", declaration.Parameters)
			}
		case "activate_accessible_control":
			foundActivation = true
		case "visual_action":
			foundBroadAction = true
		}
	}
	if !foundClick || !foundActivation || foundBroadAction {
		t.Fatalf("unexpected visual declarations: click=%t activation=%t broad=%t", foundClick, foundActivation, foundBroadAction)
	}
}

func TestCalculatorTaskUsesOnlyRelevantValidatedVisualSchemas(t *testing.T) {
	denied := visualToolAllowlist("Open Calculator and calculate 25 times 48")
	if !denied["browser_dom_action"] || denied["calculator_action"] {
		t.Fatalf("calculator task schema filter was incorrect: %#v", denied)
	}
	sets := filterGeminiVisualTools(nativeVisualTools(), denied)
	foundClick, foundBrowser := false, false
	for _, declaration := range sets[0].FunctionDeclarations {
		switch declaration.Name {
		case "click_at":
			foundClick = true
		case "browser_dom_action":
			foundBrowser = true
		}
	}
	if !foundClick || foundBrowser {
		t.Fatalf("task-specific tools lost required visual/native actions or retained browser schema: %#v", sets)
	}
	foundCalculator := false
	for _, raw := range filterTerraVisualTools(terraVisualFunctionTools(), denied) {
		tool, _ := raw.(map[string]any)
		if tool["name"] == "calculator_action" {
			foundCalculator = true
		}
		if tool["name"] == "browser_dom_action" {
			t.Fatal("Terra retained irrelevant browser tool for Calculator task")
		}
	}
	if !foundCalculator {
		t.Fatal("Terra omitted the semantic Calculator capability")
	}
}

func TestVisualToolAndSystemInstructionsKeepBaselineCompact(t *testing.T) {
	tools := nativeVisualTools()
	encodedTools, err := json.Marshal(tools)
	if err != nil {
		t.Fatal(err)
	}
	tokens, _, err := estimateVisualInputTokens(nil, visualSystemInstruction, tools, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("estimated static baseline: %d tokens (system=%d bytes, declarations=%d bytes)",
		tokens, len(visualSystemInstruction), len(encodedTools))
	if tokens > 1000 {
		t.Fatalf("static visual prompt baseline grew too large: %d tokens", tokens)
	}
	if !strings.Contains(visualSystemInstruction, "After launch_visual_app, list_windows, focus the unique exact title") ||
		!strings.Contains(visualSystemInstruction, "Never retry refused activation") {
		t.Fatal("visual instructions must focus launched windows and avoid repeated activation attempts")
	}
}

func TestAccessibleControlToolMapsToValidatedAgentCommand(t *testing.T) {
	requested, err := visualCommandForFunction(geminiFunctionCall{
		Name: "activate_accessible_control",
		Args: map[string]json.RawMessage{
			"element_name":  json.RawMessage(`"Open"`),
			"control_type":  json.RawMessage(`"ControlType.Button"`),
			"automation_id": json.RawMessage(`"Calculator.OpenButton"`),
		},
	}, testDeviceID)
	if err != nil {
		t.Fatal(err)
	}
	if requested.Command != "visual_action" || requested.Action != "activate_accessible_control" ||
		requested.ElementName != "Open" || requested.ControlType != "ControlType.Button" ||
		requested.AutomationID != "Calculator.OpenButton" ||
		!validVisualTaskCommand(requested) {
		t.Fatalf("accessible control was not safely mapped: %#v", requested)
	}
	requested.ControlType = "ControlType.Document"
	if validVisualTaskCommand(requested) {
		t.Fatal("an unsupported UI Automation control type passed validation")
	}
}

func TestVisualContextCompactionPreservesLatestToolExchange(t *testing.T) {
	model := geminiContent{
		Role: "model",
		Parts: []json.RawMessage{
			json.RawMessage(`{"functionCall":{"id":"latest-call","name":"click_at","args":{"x":1,"y":2}},"thoughtSignature":"keep-this-private"}`),
		},
	}
	response := json.RawMessage(`{"functionResponse":{"id":"latest-call","name":"click_at","response":{"ok":true}}}`)
	image := json.RawMessage(`{"inlineData":{"mimeType":"image/jpeg","data":"latest-image"}}`)
	contents := compactVisualContents(
		"Complete this task.", []chatAction{
			{Name: "old-action", Outcome: "executed", Result: "Opened previous app"},
			{Name: "click_at", Outcome: "executed", Result: "clicked"},
		}, model, []json.RawMessage{response}, image,
		nil, nil, false,
	)
	encoded, err := json.Marshal(contents)
	if err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	if len(contents) != 3 || !strings.Contains(text, `"id":"latest-call"`) ||
		!strings.Contains(text, `"thoughtSignature":"keep-this-private"`) ||
		!strings.Contains(text, `"functionResponse"`) ||
		!strings.Contains(text, `"data":"latest-image"`) ||
		!strings.Contains(text, "old-action:executed") ||
		strings.Count(text, `"inlineData"`) != 1 {
		t.Fatalf("latest exchange was not compacted safely: %s", text)
	}
}

func TestVisualTokenBudgetReservesRequestsAndReconcilesProviderUsage(t *testing.T) {
	budget := visualTokenBudget{maxInputTokens: 1000, maxTotalTokens: 1500, maxRequests: 2}
	if err := budget.reserve(400, 512); err != nil {
		t.Fatal(err)
	}
	budget.reconcile(400, tokenUsage{PromptTokens: 350, CandidateTokens: 120, TotalTokens: 470})
	if budget.inputUsed != 350 || budget.totalUsed != 470 {
		t.Fatalf("provider usage was not reconciled: %#v", budget)
	}
	if err := budget.reserve(400, 512); err != nil {
		t.Fatal(err)
	}
	if err := budget.reserve(1, 1); !errors.Is(err, errVisualModelRequestBudget) {
		t.Fatalf("expected request budget exhaustion, got %v", err)
	}
}

func TestVisualInputBudgetStopsBeforeProviderRequest(t *testing.T) {
	var providerCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		providerCalls.Add(1)
	}))
	defer provider.Close()
	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	client := newGeminiClient(cfg)

	_, err := client.runVisualTask(
		context.Background(), "Open Notepad.", testDeviceID, testDeviceID,
		5, 1, 20000, 20, func(context.Context, string, command) (commandReply, bool, error) {
			t.Fatal("tool executor must not run when input is over budget")
			return commandReply{}, false, nil
		}, nil, nil, nil,
	)
	if !errors.Is(err, errVisualInputTokenBudget) || providerCalls.Load() != 0 {
		t.Fatalf("request was not rejected by the estimated input budget: calls=%d err=%v", providerCalls.Load(), err)
	}
}

func TestVisualMalformedProviderResponseRecordsStatusAndSanitizedFailure(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		_, _ = response.Write([]byte("{"))
	}))
	defer provider.Close()
	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	client := newGeminiClient(cfg)
	var diagnostics []visualInferenceDiagnostic

	_, err := client.runVisualTask(
		context.Background(), "Open Notepad.", testDeviceID, testDeviceID,
		5, 15000, 20000, 20, nil, nil, nil,
		func(diagnostic visualInferenceDiagnostic) { diagnostics = append(diagnostics, diagnostic) },
	)
	if err == nil || len(diagnostics) != 1 || diagnostics[0].ProviderHTTPStatus != http.StatusOK ||
		diagnostics[0].FailureReason != "malformed_provider_response" {
		t.Fatalf("malformed response diagnostics were incomplete: diagnostics=%#v err=%v", diagnostics, err)
	}
}

func TestVisualCoordinateDiagnosticsHandleNegativeMultiMonitorOrigins(t *testing.T) {
	diagnostic := visualCoordinateTransform(command{
		Action: "click", X: 800, Y: 450,
	}, &visualScreenshotDiagnostic{
		ImageWidth: 1600, ImageHeight: 900, ScreenLeft: -1920, ScreenTop: -200,
		ScreenWidth: 3840, ScreenHeight: 2160,
	})
	if diagnostic == nil || diagnostic.DesktopX != 0 || diagnostic.DesktopY != 880 ||
		diagnostic.ScaleX != 2.4 || diagnostic.ScaleY != 2.4 {
		t.Fatalf("unexpected multi-monitor coordinate diagnostic: %#v", diagnostic)
	}
}

func TestVisualCoordinatePreDispatchRejectionReturnsDimensionsAndAllowsCorrectedClick(t *testing.T) {
	screenshot := &visualScreenshotDiagnostic{CaptureID: "capture-current", ImageWidth: 502, ImageHeight: 810, ScreenLeft: -1280, ScreenTop: 0, ScreenWidth: 1004, ScreenHeight: 1620, CropWidth: 1004, CropHeight: 1620, ResizeScaleX: .5, ResizeScaleY: .5, DpiX: 120, DpiY: 120}
	call := geminiFunctionCall{ID: "bad", Name: "click_at", Args: map[string]json.RawMessage{"x": json.RawMessage(`700`), "y": json.RawMessage(`20`)}}
	requested := command{Command: "visual_action", Action: "click", X: 700, Y: 20}
	dispatched := false
	failed, _, err := executeVisualFunctionCallObserved(context.Background(), testDeviceID, call, requested, screenshot, func(context.Context, string, command) (commandReply, bool, error) {
		dispatched = true
		return commandReply{}, true, nil
	})
	if err != nil || dispatched || !isCoordinatePreDispatchFailure(failed) || failed.action.Outcome != "not_executed" {
		t.Fatalf("bad click was not safely rejected: %#v err=%v", failed, err)
	}
	if failed.result["image_width"] != 502 || failed.result["image_height"] != 810 || failed.result["capture_id"] != "capture-current" {
		t.Fatalf("rejection omitted observation geometry: %#v", failed.result)
	}
	corrected := requested
	corrected.X = 400
	correctedCall := call
	correctedCall.Args = map[string]json.RawMessage{"x": json.RawMessage(`400`), "y": json.RawMessage(`20`)}
	correctedKey := visualActionSignature(corrected, screenshot.CaptureID)
	failedKey := visualActionSignature(requested, screenshot.CaptureID)
	if correctedKey == failedKey {
		t.Fatal("corrected coordinates reused the failed action identity")
	}
	succeeded, _, err := executeVisualFunctionCallObserved(context.Background(), testDeviceID, correctedCall, corrected, screenshot, func(_ context.Context, _ string, got command) (commandReply, bool, error) {
		dispatched = true
		if got.X != 400 {
			t.Errorf("unexpected corrected x=%d", got.X)
		}
		return commandReply{OK: true, Message: "clicked"}, true, nil
	})
	if err != nil || !dispatched || succeeded.action.Outcome != "executed" {
		t.Fatalf("corrected click did not dispatch: %#v err=%v", succeeded, err)
	}
}

func TestVisualPointerActionWithoutCurrentScreenshotIsStale(t *testing.T) {
	requested := command{Command: "visual_action", Action: "click", X: 1, Y: 2}
	called := false
	outcome, _, err := executeVisualFunctionCallObserved(context.Background(), testDeviceID, geminiFunctionCall{Name: "click_at"}, requested, nil, func(context.Context, string, command) (commandReply, bool, error) {
		called = true
		return commandReply{}, true, nil
	})
	if err != nil || called || outcome.result["error_code"] != "stale_observation" {
		t.Fatalf("stale screenshot did not prevent dispatch: %#v err=%v", outcome, err)
	}
}

func TestVisualCoordinateTransformIncludesCropResizeDPIAndMonitorOrigin(t *testing.T) {
	screenshot := &visualScreenshotDiagnostic{CaptureID: "crop-42", ImageWidth: 800, ImageHeight: 400, OriginalWidth: 4000, OriginalHeight: 2000, CropLeft: 200, CropTop: 100, CropWidth: 3200, CropHeight: 1600, ResizeScaleX: .25, ResizeScaleY: .25, DpiX: 144, DpiY: 144, ScreenLeft: -1920, ScreenTop: -120, ScreenWidth: 4000, ScreenHeight: 2000, Monitors: []visualMonitorGeometry{{Left: -1920, Top: -120, Width: 1920, Height: 1080, DpiX: 144, DpiY: 144}, {Left: 0, Top: 0, Width: 2560, Height: 1440, DpiX: 192, DpiY: 192}}}
	transform := visualCoordinateTransform(command{Action: "click", X: 400, Y: 200}, screenshot)
	if transform == nil || transform.CaptureID != "crop-42" || transform.DesktopX != -120 || transform.DesktopY != 780 || transform.DpiX != 144 || len(transform.Monitors) != 2 {
		t.Fatalf("incorrect crop/DPI transform: %#v", transform)
	}
	if !strings.Contains(visualObservationInstructions(screenshot), "image=800 x 400") || !strings.Contains(visualObservationInstructions(screenshot), "capture_id=crop-42") {
		t.Fatal("model observation omitted explicit screenshot geometry")
	}
}

func TestVisualTaskPhaseTimingReportsMedianAndP95PerTask(t *testing.T) {
	task := &visualTask{phaseSamples: make(map[string][]int64)}
	for _, duration := range []int64{10, 20, 30, 40, 100} {
		task.recordPhaseTiming("provider_inference", duration)
	}
	status := task.snapshot()
	timing, ok := status.PhaseTimings["provider_inference"]
	if !ok || timing.Count != 5 || timing.MedianMS != 30 || timing.P95MS != 100 {
		t.Fatalf("incorrect per-task phase timing summary: %#v", status.PhaseTimings)
	}
}

func TestVisualExecutionStateMachineTracksFrameActionOutcomeAndVerifiedProgress(t *testing.T) {
	var machine visualExecutionMachine
	if !machine.transition(visualStateObservation, "", "frame-1", "", "current screenshot", "") ||
		!machine.transition(visualStatePlanning, "", "frame-1", "observed", "select action", "") ||
		!machine.transition(visualStateActionDispatch, "action-1", "frame-1", "pending", "display updated", "") ||
		!machine.transition(visualStateVerification, "action-1", "frame-1", "executed", "display updated", "25 x 48 result shown") {
		t.Fatalf("valid visual state progression was rejected: %#v", machine)
	}
	if machine.ActionID != "action-1" || machine.FrameID != "frame-1" || machine.ExecutionOutcome != "executed" || machine.ExpectedState != "display updated" || machine.VerifiedProgress != "25 x 48 result shown" {
		t.Fatalf("execution state did not retain action/frame/progress: %#v", machine)
	}
	if !machine.transition(visualStateComplete, "", "", "completed", "", "") ||
		machine.transition(visualStateActionDispatch, "", "", "", "", "") {
		t.Fatal("terminal state accepted another action")
	}
}

func TestScreenshotDiagnosticReadsJSONNumbersAndMonitorGeometry(t *testing.T) {
	var result map[string]any
	if err := json.Unmarshal([]byte(`{"captureId":"json-capture","imageWidth":800,"imageHeight":400,"originalWidth":1600,"originalHeight":800,"screenLeft":-1600,"screenTop":-100,"screenWidth":1600,"screenHeight":800,"dpiX":144,"dpiY":144,"monitors":[{"left":-1600,"top":-100,"width":1600,"height":800,"dpiX":144,"dpiY":144}]}`), &result); err != nil {
		t.Fatal(err)
	}
	for source, target := range map[string]string{"captureId": "capture_id", "imageWidth": "image_width", "imageHeight": "image_height", "originalWidth": "original_width", "originalHeight": "original_height", "screenLeft": "screen_left", "screenTop": "screen_top", "screenWidth": "screen_width", "screenHeight": "screen_height", "dpiX": "dpi_x", "dpiY": "dpi_y", "monitors": "monitors"} {
		result[target] = result[source]
	}
	screenshot := screenshotDiagnostic(result)
	if screenshot.CaptureID != "json-capture" || screenshot.ImageWidth != 800 || screenshot.ImageHeight != 400 || screenshot.ScreenLeft != -1600 || screenshot.DpiX != 144 || len(screenshot.Monitors) != 1 || screenshot.Monitors[0].DpiY != 144 {
		t.Fatalf("JSON geometry was lost: %#v", screenshot)
	}
}

func TestAccessibleElementCompactionExcludesValuesAndPasswordControls(t *testing.T) {
	raw := json.RawMessage(`[
		{"name":"Open","controlType":"ControlType.Button","automationId":"OpenButton","supportedPatterns":["Invoke","SelectionItem","Ignored"],"enabled":true,"isPassword":false},
		{"name":"Document contents","controlType":"ControlType.Document","enabled":true,"isPassword":false},
		{"name":"Password","controlType":"ControlType.Edit","enabled":true,"isPassword":true},
		{"name":"Disabled","controlType":"ControlType.Button","enabled":false,"isPassword":false}
	]`)
	elements := compactAccessibleElements(raw)
	if len(elements) != 1 || elements[0].Name != "Open" || elements[0].AutomationID != "OpenButton" ||
		len(elements[0].SupportedPatterns) != 2 || elements[0].SupportedPatterns[0] != "Invoke" || elements[0].SupportedPatterns[1] != "SelectionItem" {
		t.Fatalf("unsafe or non-actionable UIA data was retained: %#v", elements)
	}
}

func TestVisualLoopRetainsOnlyLatestScreenshot(t *testing.T) {
	firstImage := base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8, 0x01, 0xd9})
	secondImage := base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8, 0x02, 0xd9})
	var providerCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		var payload geminiRequest
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Errorf("decode provider request: %v", err)
			return
		}
		call := providerCalls.Add(1)
		var attached []string
		for _, content := range payload.Contents {
			for _, rawPart := range content.Parts {
				var part struct {
					InlineData *struct {
						Data string `json:"data"`
					} `json:"inlineData"`
				}
				if json.Unmarshal(rawPart, &part) == nil && part.InlineData != nil {
					attached = append(attached, part.InlineData.Data)
				}
			}
		}
		switch call {
		case 1:
			if len(attached) != 0 {
				t.Errorf("first request unexpectedly included screenshots: %#v", attached)
			}
			writeGeminiParts(response, json.RawMessage(
				`{"functionCall":{"id":"capture-first","name":"capture_screen","args":{"target":"desktop"}}}`,
			))
		case 2:
			if len(attached) != 1 || attached[0] != firstImage {
				t.Errorf("second request did not retain only the first observation: %#v", attached)
			}
			writeGeminiParts(response, json.RawMessage(
				`{"functionCall":{"id":"capture-second","name":"capture_screen","args":{"target":"desktop"}}}`,
			))
		case 3:
			if len(attached) != 1 || attached[0] != secondImage {
				t.Errorf("third request did not replace the old observation: %#v", attached)
			}
			writeGeminiText(response, "The current desktop has been observed.")
		default:
			t.Errorf("unexpected extra Gemini request %d", call)
			http.Error(response, "unexpected call", http.StatusInternalServerError)
		}
	}))
	defer provider.Close()
	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	client := newGeminiClient(cfg)
	captures := 0
	run, err := client.runVisualTask(
		context.Background(), "Observe the desktop.", testDeviceID, testDeviceID,
		5, 15000, 20000, 20,
		func(_ context.Context, _ string, requested command) (commandReply, bool, error) {
			captures++
			image := firstImage
			if captures == 2 {
				image = secondImage
			}
			data, marshalErr := json.Marshal(visualScreenData{
				MimeType: "image/jpeg", ImageBase64: image, ImageWidth: 800, ImageHeight: 450,
				ScreenWidth: 1600, ScreenHeight: 900,
			})
			if marshalErr != nil {
				return commandReply{}, false, marshalErr
			}
			return commandReply{
				ID: requested.ID, OK: true, Message: "Screenshot captured.", Data: data,
			}, true, nil
		},
		nil, nil, nil,
	)
	if err != nil || providerCalls.Load() != 3 || captures != 2 ||
		run.reply != "The current desktop has been observed." {
		t.Fatalf("visual screenshot compaction failed: calls=%d captures=%d run=%#v err=%v",
			providerCalls.Load(), captures, run, err)
	}
}

func TestVisualLoopSummarizesUnchangedAccessibleControls(t *testing.T) {
	var providerCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		var payload geminiRequest
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Errorf("decode provider request: %v", err)
			return
		}
		call := providerCalls.Add(1)
		if call == 3 {
			encoded, err := json.Marshal(payload.Contents)
			if err != nil {
				t.Errorf("encode provider context: %v", err)
				return
			}
			contextText := string(encoded)
			if !strings.Contains(contextText, `"unchanged":true`) ||
				!strings.Contains(contextText, "Cached UI Automation controls") ||
				strings.Count(contextText, "Open") != 1 {
				t.Errorf("unchanged controls were not summarized compactly: %s", contextText)
			}
			writeGeminiText(response, "The accessible controls were inspected.")
			return
		}
		if call > 3 {
			t.Errorf("unexpected extra Gemini request %d", call)
			return
		}
		writeGeminiParts(response, json.RawMessage(
			fmt.Sprintf(`{"functionCall":{"id":"uia-%d","name":"list_accessible_elements","args":{}}}`, call),
		))
	}))
	defer provider.Close()
	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	client := newGeminiClient(cfg)
	uiData, err := json.Marshal([]visualAccessibleElement{{
		Name: "Open", ControlType: "ControlType.Button", X: 10, Y: 20,
		Width: 80, Height: 24, Enabled: true,
	}})
	if err != nil {
		t.Fatal(err)
	}
	run, err := client.runVisualTask(
		context.Background(), "Inspect current window controls.", testDeviceID, testDeviceID,
		5, 15000, 20000, 20,
		func(_ context.Context, _ string, requested command) (commandReply, bool, error) {
			if requested.Command != "list_accessible_elements" {
				t.Fatalf("unexpected tool request: %#v", requested)
			}
			return commandReply{OK: true, Message: "Found one accessible control.", Data: uiData}, true, nil
		},
		nil, nil, nil,
	)
	if err != nil || providerCalls.Load() != 3 || run.reply != "The accessible controls were inspected." {
		t.Fatalf("unchanged UI Automation data was not compacted: calls=%d run=%#v err=%v",
			providerCalls.Load(), run, err)
	}
}

func TestVisualTaskStopsAfterAmbiguousActionWithoutRetry(t *testing.T) {
	var providerCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		call := providerCalls.Add(1)
		if call == 1 {
			writeGeminiParts(response, json.RawMessage(`{"functionCall":{"id":"capture-1","name":"capture_screen","args":{"target":"desktop"}}}`))
		} else {
			writeGeminiParts(response, json.RawMessage(`{"functionCall":{"id":"ambiguous-1","name":"click_at","args":{"x":4,"y":9}}}`))
		}
	}))
	defer provider.Close()
	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	client := newGeminiClient(cfg)
	var executions atomic.Int32

	run, err := client.runVisualTask(
		context.Background(), "Click the button.", testDeviceID, testDeviceID, 5, 15000, 20000, 20,
		func(_ context.Context, _ string, requested command) (commandReply, bool, error) {
			executions.Add(1)
			if requested.Command == "capture_screen" {
				capture, _ := json.Marshal(map[string]any{"mimeType": "image/jpeg", "imageBase64": "/9j/2Q==", "imageWidth": 100, "imageHeight": 80, "screenLeft": 0, "screenTop": 0, "screenWidth": 100, "screenHeight": 80, "captureId": "test-capture", "originalWidth": 100, "originalHeight": 80, "cropWidth": 100, "cropHeight": 80, "resizeScaleX": 1.0, "resizeScaleY": 1.0})
				return commandReply{OK: true, Message: "captured", Data: capture}, true, nil
			}
			return commandReply{}, true, errors.New("agent response lost")
		},
		nil,
		nil,
		nil,
	)
	if err == nil || providerCalls.Load() != 2 || executions.Load() != 2 ||
		len(run.actions) != 2 || run.actions[1].Outcome != "unknown" {
		t.Fatalf("ambiguous action was retried or misreported: calls=%d executions=%d run=%#v err=%v",
			providerCalls.Load(), executions.Load(), run, err)
	}
}

func TestVisualTaskAPIIsAuthenticatedIdempotentAndReportsOfflineAgent(t *testing.T) {
	var providerCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		providerCalls.Add(1)
	}))
	defer provider.Close()
	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	logPath := filepath.Join(t.TempDir(), "bridge.jsonl")
	logger, err := newJSONLineLogger(logPath, 1024*1024, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logger.close() })
	bridge := newBridgeWithConfig(testToken, testAPIToken, logger, cfg)
	server := httptest.NewServer(bridge.routes())
	defer server.Close()

	send := func(token, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(http.MethodPost, "/api/v1/tasks", strings.NewReader(body))
		request.Header.Set("Authorization", "Bearer "+token)
		request.Header.Set("Content-Type", "application/json")
		recorder := httptest.NewRecorder()
		bridge.routes().ServeHTTP(recorder, request)
		return recorder
	}
	if unauthorized := send("wrong-token", `{"objective":"Open Notepad.","device_id":"`+testDeviceID+`","request_id":"one"}`); unauthorized.Code != http.StatusUnauthorized {
		t.Fatalf("unauthorized task status=%d", unauthorized.Code)
	}
	body := `{"objective":"Open Notepad.","device_id":"` + testDeviceID + `","request_id":"visual-idempotency-1"}`
	created := send(testAPIToken, body)
	if created.Code != http.StatusAccepted {
		t.Fatalf("task start status=%d body=%s", created.Code, created.Body)
	}
	var initial visualTaskStatus
	if err := json.Unmarshal(created.Body.Bytes(), &initial); err != nil {
		t.Fatal(err)
	}
	if initial.TaskID == "" || (initial.Status != "queued" && initial.Status != "running" && initial.Status != "failed") {
		t.Fatalf("unexpected initial task: %#v", initial)
	}
	replayed := send(testAPIToken, body)
	if replayed.Code != http.StatusOK {
		t.Fatalf("idempotent replay status=%d body=%s", replayed.Code, replayed.Body)
	}
	var replayStatus visualTaskStatus
	if err := json.Unmarshal(replayed.Body.Bytes(), &replayStatus); err != nil {
		t.Fatal(err)
	}
	if replayStatus.TaskID != initial.TaskID {
		t.Fatal("idempotent retry created a second task")
	}
	conflict := send(testAPIToken, `{"objective":"Delete files.","device_id":"`+testDeviceID+`","request_id":"visual-idempotency-1"}`)
	if conflict.Code != http.StatusConflict {
		t.Fatalf("request ID conflict status=%d", conflict.Code)
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		request := httptest.NewRequest(http.MethodGet, "/api/v1/tasks/"+initial.TaskID, nil)
		request.Header.Set("Authorization", "Bearer "+testAPIToken)
		recorder := httptest.NewRecorder()
		bridge.routes().ServeHTTP(recorder, request)
		var current visualTaskStatus
		if err := json.Unmarshal(recorder.Body.Bytes(), &current); err == nil && current.Status == "failed" {
			if !strings.Contains(current.Progress, "authorization") ||
				len(current.Actions) != 1 || current.Actions[0].Outcome != "not_executed" {
				t.Fatalf("offline task outcome was not explicit: %#v", current)
			}
			if providerCalls.Load() != 0 {
				t.Fatal("provider was called despite an offline agent")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("offline task did not reach a terminal status")
}

func TestVisualQueueIsBoundedPerDevice(t *testing.T) {
	manager := newVisualTaskManager(1, 10, time.Hour, time.Minute)
	first, _, err := manager.create("caller", testDeviceID, "request-1", "first", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan *visualTask, 1)
	release := make(chan struct{})
	run := func(task *visualTask) {
		started <- task
		<-release
		task.finish("completed", "done", "", "", "", "", tokenUsage{}, time.Hour, time.Now())
	}
	if err := manager.enqueue(first, run); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("queue worker did not start")
	}

	second, _, err := manager.create("caller", testDeviceID, "request-2", "second", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.enqueue(second, run); err != nil {
		t.Fatal(err)
	}
	third, _, err := manager.create("caller", testDeviceID, "request-3", "third", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := manager.enqueue(third, run); !errors.Is(err, errVisualTaskCapacity) {
		t.Fatalf("expected full queue error, got %v", err)
	}
	manager.discard(third)
	close(release)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("queued task did not run after the first task completed")
	}
}

func TestVisualTaskDeleteEndpointCancelsQueuedTask(t *testing.T) {
	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	logPath := filepath.Join(t.TempDir(), "bridge.jsonl")
	logger, err := newJSONLineLogger(logPath, 1024*1024, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = logger.close() })
	bridge := newBridgeWithConfig(testToken, testAPIToken, logger, cfg)
	task, created, err := bridge.visualTasks.create(
		callerFingerprint(testAPIToken), testDeviceID, "cancel-request", "Cancel this queued task.", time.Now(),
	)
	if err != nil || !created {
		t.Fatalf("create task: created=%t err=%v", created, err)
	}
	request := httptest.NewRequest(http.MethodDelete, "/api/v1/tasks/"+task.snapshot().TaskID, nil)
	request.Header.Set("Authorization", "Bearer "+testAPIToken)
	response := httptest.NewRecorder()
	bridge.routes().ServeHTTP(response, request)
	var status visualTaskStatus
	if err := json.Unmarshal(response.Body.Bytes(), &status); err != nil {
		t.Fatal(err)
	}
	if response.Code != http.StatusAccepted || status.Status != "cancelling" ||
		!errors.Is(task.ctx.Err(), context.Canceled) {
		t.Fatalf("task cancellation failed: status=%d body=%#v ctx=%v", response.Code, status, task.ctx.Err())
	}
}

func TestVisualTaskRedactsSensitiveSummaryAndAuditNames(t *testing.T) {
	if got := redactSensitiveText("API key: abcdef password=sample token: secret-value"); strings.Contains(got, "secret-value") ||
		strings.Contains(got, "sample") {
		t.Fatalf("sensitive values were not redacted: %q", got)
	}
	got := canonicalVisualActionNames([]visualTaskAction{
		{Name: "visual_action", Outcome: "executed"},
		{Name: "click_at", Outcome: "executed"},
		{Name: "activate_accessible_control", Outcome: "executed"},
		{Name: "run_shell", Outcome: "executed"},
	})
	if got != "activate_accessible_control:executed,click_at:executed,unallowlisted:executed,visual_action:executed" {
		t.Fatalf("unexpected canonical action audit values: %q", got)
	}
	if sanitizedVisualToolName("browser_dom_action") != "browser_dom_action" ||
		sanitizedVisualToolName("calculator_action") != "calculator_action" ||
		sanitizedVisualToolName("calculator_read_display") != "calculator_read_display" {
		t.Fatal("validated Browser or Calculator operation was lost from diagnostics")
	}
	if visualCommandMutatesDesktop(command{Command: "calculator_read_display"}) ||
		!visualCommandMutatesDesktop(command{Command: "calculator_action"}) ||
		visualCommandMutatesDesktop(command{Command: "browser_dom_action", Operation: "read_visible_text"}) ||
		!visualCommandMutatesDesktop(command{Command: "browser_dom_action", Operation: "click_element"}) {
		t.Fatal("native visual mutation classification is incorrect")
	}
}

func TestVisualFailureCounterResetsAfterRecoveryAndSeparatesStaleObservation(t *testing.T) {
	var tracker visualFailureTracker
	if tracker.Observe("capture:foreground", false) {
		t.Fatal("first execution failure was reported as repeated")
	}
	if tracker.Observe("focus:stale", true) {
		t.Fatal("recoverable stale observation counted as an execution failure")
	}
	if !tracker.Observe("capture:foreground", false) {
		t.Fatal("the same unresolved execution failure was not detected")
	}
	if tracker.Observe("", false) {
		t.Fatal("successful recovery should reset the consecutive-failure counter")
	}
	if tracker.Observe("capture:foreground", false) {
		t.Fatal("failure counter was not reset after recovery")
	}
	if !tracker.Observe("capture:foreground", false) {
		t.Fatal("repeated failure after recovery should be detected on its own")
	}
}

func TestForegroundFailureStopsWithoutMoreInference(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		writeGeminiParts(w, json.RawMessage(`{"functionCall":{"id":"focus","name":"focus_window","args":{"window_title":"Calculator"}}}`))
	}))
	defer provider.Close()
	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	client := newGeminiClient(cfg)
	_, err := client.runVisualTask(context.Background(), "Read Calculator.", testDeviceID, testDeviceID, 5, 15000, 20000, 20,
		func(context.Context, string, command) (commandReply, bool, error) {
			return commandReply{OK: false, ErrorCode: "foreground_unavailable"}, true, nil
		}, nil, nil, nil)
	if !errors.Is(err, errVisualForeground) || calls.Load() != 1 {
		t.Fatalf("wanted one inference and a terminal foreground error, got %d, %v", calls.Load(), err)
	}
}

func TestRecoveryCarriesFreshImageWithoutReplayingInput(t *testing.T) {
	call := geminiFunctionCall{Name: "click_at"}
	requested := command{Command: "visual_action", Action: "click"}
	image := json.RawMessage(`{"mimeType":"image/jpeg","imageBase64":"/9j/2Q==","imageWidth":502,"imageHeight":810,"screenWidth":502,"screenHeight":810}`)
	outcome, content, err := executeVisualFunctionCall(context.Background(), testDeviceID, call, requested,
		func(context.Context, string, command) (commandReply, bool, error) {
			return commandReply{OK: false, ErrorCode: "local_observation_refreshed", Data: image}, true, nil
		})
	if err != nil || content == nil || len(content.Parts) != 1 || outcome.action.Outcome != "not_executed" || visualToolFailureKey(call, outcome) != "" {
		t.Fatalf("incorrect recovery: %#v %v", outcome, err)
	}
}

func TestStaleObservationIsNotReportedAsExecutedFailure(t *testing.T) {
	call := geminiFunctionCall{
		Name: "activate_accessible_control",
		Args: map[string]json.RawMessage{
			"element_name": json.RawMessage(`"2"`),
			"control_type": json.RawMessage(`"ControlType.Button"`),
		},
	}
	requested := command{Command: "visual_action", Action: "activate_accessible_control"}
	outcome, _, err := executeVisualFunctionCall(context.Background(), testDeviceID, call, requested,
		func(context.Context, string, command) (commandReply, bool, error) {
			return commandReply{
				OK: false, ErrorCode: "stale_observation", Message: "Capture the selected window before acting.",
			}, true, nil
		})
	if err != nil || outcome.action.Outcome != "not_executed" ||
		outcome.result["error_code"] != "stale_observation" ||
		!isRecoverableStaleObservation(outcome) ||
		visualToolFailureKey(call, outcome) == "" {
		t.Fatalf("stale observation was not distinguished from an executed failure: %#v %v", outcome, err)
	}
}
