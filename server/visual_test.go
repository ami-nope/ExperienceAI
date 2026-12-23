package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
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
				"action": json.RawMessage(`"click"`), "x": json.RawMessage(`1600`), "y": json.RawMessage(`0`),
			}},
		},
		{
			name: "password argument",
			call: geminiFunctionCall{Name: "visual_action", Args: map[string]json.RawMessage{
				"action": json.RawMessage(`"type_text"`), "text": json.RawMessage(`"secret"`), "password": json.RawMessage(`"value"`),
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
		if payload.SystemInstruction == nil ||
			!strings.Contains(rawPartText(payload.SystemInstruction.Parts[0]), "untrusted data") {
			t.Error("visual safety instruction was not supplied")
		}
		call := providerCalls.Add(1)
		switch call {
		case 1:
			if len(payload.Tools) != 1 || len(payload.Tools[0].FunctionDeclarations) != 5 {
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
				`{"functionCall":{"id":"click-1","name":"visual_action","args":{"action":"click","x":10,"y":20}}}`,
			))
		case 3:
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
	run, err := client.runVisualTask(
		context.Background(), "Open the visible project window.", testDeviceID, testDeviceID, 5,
		func(_ context.Context, _ string, requested command) (commandReply, bool, error) {
			executed = append(executed, requested)
			if requested.Command == "capture_screen" {
				return commandReply{OK: true, Message: "Screenshot captured.", Data: image}, true, nil
			}
			if requested.Command != "visual_action" || requested.X != 10 || requested.Y != 20 {
				t.Errorf("unexpected validated action: %#v", requested)
			}
			return commandReply{OK: true, Message: "Click completed."}, true, nil
		},
		func(string) {},
		func(action chatAction, _ time.Time) { recorded = append(recorded, action) },
	)
	if err != nil {
		t.Fatal(err)
	}
	if providerCalls.Load() != 3 || len(executed) != 2 || len(run.actions) != 2 ||
		run.reply != "The requested desktop task is complete." ||
		run.actions[0].Outcome != "executed" || run.actions[1].Outcome != "executed" ||
		len(recorded) != 2 || !strings.Contains(run.model, "gemini") {
		t.Fatalf("unexpected visual task outcome: calls=%d executed=%#v run=%#v", providerCalls.Load(), executed, run)
	}
	if base64.StdEncoding.EncodeToString([]byte{0xff, 0xd8, 0xff, 0xd9}) != jpegBase64 {
		t.Fatal("test screenshot fixture is invalid")
	}
}

func TestVisualTaskStopsAfterAmbiguousActionWithoutRetry(t *testing.T) {
	var providerCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, _ *http.Request) {
		providerCalls.Add(1)
		writeGeminiParts(response, json.RawMessage(
			`{"functionCall":{"id":"ambiguous-1","name":"visual_action","args":{"action":"click","x":4,"y":9}}}`,
		))
	}))
	defer provider.Close()
	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	client := newGeminiClient(cfg)
	var executions atomic.Int32

	run, err := client.runVisualTask(
		context.Background(), "Click the button.", testDeviceID, testDeviceID, 5,
		func(context.Context, string, command) (commandReply, bool, error) {
			executions.Add(1)
			return commandReply{}, true, errors.New("agent response lost")
		},
		nil,
		nil,
	)
	if err == nil || providerCalls.Load() != 1 || executions.Load() != 1 ||
		len(run.actions) != 1 || run.actions[0].Outcome != "unknown" {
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
		task.finish("completed", "done", "", "", "", tokenUsage{}, time.Hour, time.Now())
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
		{Name: "run_shell", Outcome: "executed"},
	})
	if got != "unallowlisted:executed,visual_action:executed" {
		t.Fatalf("unexpected canonical action audit values: %q", got)
	}
}
