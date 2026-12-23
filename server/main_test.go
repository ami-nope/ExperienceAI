package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

const testToken = "test-bridge-token-that-is-at-least-32-chars"
const testAPIToken = "test-api-token-that-is-also-at-least-32-chars"
const testDeviceID = "7b2c4f6e-1a3b-4c5d-8e9f-0123456789ab"

func TestHealthEndpoint(t *testing.T) {
	server, _ := newTestServer(t)
	defer server.Close()

	response, err := http.Get(server.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || string(body) != "{\"status\":\"ok\"}\n" {
		t.Fatalf("unexpected health response: status=%d body=%s", response.StatusCode, body)
	}
}

func TestWebSocketRequiresBearerTokenAndValidRegistration(t *testing.T) {
	server, _ := newTestServer(t)
	defer server.Close()

	header := make(http.Header)
	if _, response, err := websocket.DefaultDialer.Dial(websocketURL(server.URL), header); err == nil {
		t.Fatal("expected missing bearer token to be rejected")
	} else if response == nil || response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing bearer token, got response=%v err=%v", response, err)
	}

	header.Set("Authorization", "Bearer wrong-token")
	if _, response, err := websocket.DefaultDialer.Dial(websocketURL(server.URL), header); err == nil {
		t.Fatal("expected incorrect bearer token to be rejected")
	} else if response == nil || response.StatusCode != http.StatusUnauthorized {
		t.Fatalf("expected 401 for incorrect bearer token, got response=%v err=%v", response, err)
	}

	header.Set("Authorization", "Bearer "+testToken)
	connection, response, err := websocket.DefaultDialer.Dial(websocketURL(server.URL), header)
	if err != nil {
		t.Fatalf("authenticated WebSocket dial failed: response=%v err=%v", response, err)
	}
	defer connection.Close()
	if err := connection.WriteJSON(agentRegistration{Type: "register", DeviceID: "invalid-device"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := connection.ReadMessage(); err == nil {
		t.Fatal("expected invalid device registration to be rejected")
	} else {
		var closeError *websocket.CloseError
		if !errors.As(err, &closeError) || closeError.Code != websocket.ClosePolicyViolation {
			t.Fatalf("expected policy-violation close for invalid registration, got %v", err)
		}
	}
}

func TestAuthenticatedWebSocketPingRoundTrip(t *testing.T) {
	server, logPath := newTestServer(t)
	defer server.Close()

	header := http.Header{"Authorization": []string{"Bearer " + testToken}}
	connection, response, err := websocket.DefaultDialer.Dial(websocketURL(server.URL), header)
	if err != nil {
		t.Fatalf("dial failed: response=%v err=%v", response, err)
	}
	defer connection.Close()
	if err := connection.WriteJSON(agentRegistration{Type: "register", DeviceID: testDeviceID}); err != nil {
		t.Fatal(err)
	}

	var received command
	if err := connection.ReadJSON(&received); err != nil {
		t.Fatal(err)
	}
	if received.Command != "ping" || received.ID == "" {
		t.Fatalf("unexpected command: %#v", received)
	}
	if err := connection.WriteJSON(commandReply{ID: received.ID, OK: true, Message: "pong"}); err != nil {
		t.Fatal(err)
	}

	if err := waitForLog(logPath, `"event":"ping_reply"`); err != nil {
		t.Fatal(err)
	}
	content, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	var record logRecord
	lines := strings.Split(strings.TrimSpace(string(content)), "\n")
	if err := json.Unmarshal([]byte(lines[len(lines)-1]), &record); err != nil {
		t.Fatal(err)
	}
	if record.Event != "ping_reply" || record.DeviceID != testDeviceID || record.RequestID != received.ID || record.OK == nil || !*record.OK || record.Message != "pong" {
		t.Fatalf("unexpected ping log record: %#v", record)
	}
}

func TestAuthenticatedAPICommandRoundTrip(t *testing.T) {
	server, _ := newTestServer(t)
	defer server.Close()

	header := make(http.Header)
	header.Set("Authorization", "Bearer "+testToken)
	connection, response, err := websocket.DefaultDialer.Dial(websocketURL(server.URL), header)
	if err != nil {
		t.Fatalf("dial failed: response=%v err=%v", response, err)
	}
	defer connection.Close()
	if err := connection.WriteJSON(agentRegistration{Type: "register", DeviceID: testDeviceID}); err != nil {
		t.Fatal(err)
	}
	if err := connection.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}

	var ping command
	if err := connection.ReadJSON(&ping); err != nil {
		t.Fatal(err)
	}
	if err := connection.WriteJSON(commandReply{ID: ping.ID, OK: true, Message: "pong"}); err != nil {
		t.Fatal(err)
	}

	type apiResult struct {
		response *http.Response
		err      error
	}
	result := make(chan apiResult, 1)
	go func() {
		body := strings.NewReader(`{"command":"get_status"}`)
		request, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/devices/"+testDeviceID+"/commands", body)
		if err != nil {
			result <- apiResult{err: err}
			return
		}
		request.Header.Set("Authorization", "Bearer "+testAPIToken)
		request.Header.Set("Content-Type", "application/json")
		response, err := http.DefaultClient.Do(request)
		result <- apiResult{response: response, err: err}
	}()

	var statusCommand command
	if err := connection.ReadJSON(&statusCommand); err != nil {
		t.Fatal(err)
	}
	if statusCommand.Command != "get_status" || statusCommand.ID == "" {
		t.Fatalf("unexpected API command: %#v", statusCommand)
	}
	if err := connection.WriteJSON(commandReply{ID: statusCommand.ID, OK: true, Message: "Restricted mode"}); err != nil {
		t.Fatal(err)
	}

	apiResponse := <-result
	if apiResponse.err != nil {
		t.Fatal(apiResponse.err)
	}
	defer apiResponse.response.Body.Close()
	var reply commandReply
	if err := json.NewDecoder(apiResponse.response.Body).Decode(&reply); err != nil {
		t.Fatal(err)
	}
	if apiResponse.response.StatusCode != http.StatusOK || reply.ID != statusCommand.ID || !reply.OK || reply.Message != "Restricted mode" {
		t.Fatalf("unexpected API response: status=%d reply=%#v", apiResponse.response.StatusCode, reply)
	}

	voiceResult := make(chan apiResult, 1)
	go func() {
		body := strings.NewReader(`{"text":"open notepad"}`)
		request, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/devices/"+testDeviceID+"/voice", body)
		if err != nil {
			voiceResult <- apiResult{err: err}
			return
		}
		request.Header.Set("Authorization", "Bearer "+testAPIToken)
		request.Header.Set("Content-Type", "application/json")
		response, err := http.DefaultClient.Do(request)
		voiceResult <- apiResult{response: response, err: err}
	}()
	var voiceCommand command
	if err := connection.ReadJSON(&voiceCommand); err != nil {
		t.Fatal(err)
	}
	if voiceCommand.Command != "launch_approved_app" || voiceCommand.App != "notepad" {
		t.Fatalf("unexpected voice command: %#v", voiceCommand)
	}
	if err := connection.WriteJSON(commandReply{ID: voiceCommand.ID, OK: true, Message: "Started approved app: notepad."}); err != nil {
		t.Fatal(err)
	}
	voiceResponse := <-voiceResult
	if voiceResponse.err != nil {
		t.Fatal(voiceResponse.err)
	}
	defer voiceResponse.response.Body.Close()
	if voiceResponse.response.StatusCode != http.StatusOK {
		t.Fatalf("unexpected voice API status: %d", voiceResponse.response.StatusCode)
	}
}

func TestVisualCancellationInterruptsInFlightCommand(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "bridge.jsonl")
	logger, err := newJSONLineLogger(logPath, 1024*1024, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := logger.close(); err != nil {
			t.Errorf("close test logger: %v", err)
		}
	})
	bridge := newBridge(testToken, testAPIToken, logger)
	server := httptest.NewServer(bridge.routes())
	t.Cleanup(server.Close)

	header := http.Header{"Authorization": []string{"Bearer " + testToken}}
	connection, response, err := websocket.DefaultDialer.Dial(websocketURL(server.URL), header)
	if err != nil {
		t.Fatalf("dial failed: response=%v err=%v", response, err)
	}
	defer connection.Close()
	if err := connection.WriteJSON(agentRegistration{Type: "register", DeviceID: testDeviceID}); err != nil {
		t.Fatal(err)
	}
	if err := connection.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var ping command
	if err := connection.ReadJSON(&ping); err != nil {
		t.Fatal(err)
	}
	if err := connection.WriteJSON(commandReply{ID: ping.ID, OK: true, Message: "pong"}); err != nil {
		t.Fatal(err)
	}

	task, created, err := bridge.visualTasks.create(
		callerFingerprint(testAPIToken), testDeviceID, "interrupt-request", "Cancel the active action.", time.Now(),
	)
	if err != nil || !created {
		t.Fatalf("create task: created=%t err=%v", created, err)
	}
	task.setStatus("running", "Waiting for a local action.", time.Now())
	taskID := task.snapshot().TaskID
	type commandResult struct {
		reply     commandReply
		attempted bool
		err       error
	}
	actionResult := make(chan commandResult, 1)
	go func() {
		reply, attempted, err := bridge.executeVisualCommand(context.Background(), testDeviceID, command{
			Command: "visual_action", TaskID: taskID, Action: "type_text", Text: "safe text",
		})
		actionResult <- commandResult{reply: reply, attempted: attempted, err: err}
	}()
	var action command
	if err := connection.ReadJSON(&action); err != nil {
		t.Fatal(err)
	}
	if action.Command != "visual_action" {
		t.Fatalf("unexpected in-flight command: %#v", action)
	}

	deleteResult := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		request := httptest.NewRequest(http.MethodDelete, "/api/v1/tasks/"+taskID, nil)
		request.Header.Set("Authorization", "Bearer "+testAPIToken)
		response := httptest.NewRecorder()
		bridge.routes().ServeHTTP(response, request)
		deleteResult <- response
	}()
	var cancellation command
	if err := connection.ReadJSON(&cancellation); err != nil {
		t.Fatalf("cancellation did not interrupt the active command: %v", err)
	}
	if cancellation.Command != "visual_task_cancel" || cancellation.TaskID != taskID {
		t.Fatalf("unexpected cancellation command: %#v", cancellation)
	}
	if err := connection.WriteJSON(commandReply{ID: cancellation.ID, OK: true, Message: "Task cancellation requested."}); err != nil {
		t.Fatal(err)
	}
	select {
	case response := <-deleteResult:
		if response.Code != http.StatusAccepted {
			t.Fatalf("cancellation API returned status %d: %s", response.Code, response.Body.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation API did not complete")
	}
	if !errors.Is(task.ctx.Err(), context.Canceled) {
		t.Fatal("task context was not cancelled")
	}

	if err := connection.WriteJSON(commandReply{ID: action.ID, OK: false, Message: "Visual action cancelled."}); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-actionResult:
		if result.err != nil || !result.attempted || result.reply.OK {
			t.Fatalf("active action did not return its cancellation result: %#v", result)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("active action did not complete")
	}
}

func TestVoiceCommandPhrasesStayAllowlisted(t *testing.T) {
	tests := []struct {
		phrase  string
		command string
		app     string
		ok      bool
	}{
		{phrase: "open notepad", command: "launch_approved_app", app: "notepad", ok: true},
		{phrase: "check status", command: "get_status", ok: true},
		{phrase: "open calculator", command: "launch_approved_app", app: "calculator", ok: true},
		{phrase: "run powershell", ok: false},
		{phrase: "open a browser", ok: false},
	}
	for _, test := range tests {
		requested, ok := commandFromTranscript(test.phrase)
		if ok != test.ok {
			t.Errorf("%q allowed=%t, want %t", test.phrase, ok, test.ok)
			continue
		}
		if ok && (requested.Command != test.command || requested.App != test.app) {
			t.Errorf("%q mapped to %#v", test.phrase, requested)
		}
	}
}

func TestAPIRequiresSeparateBearerTokenAndAllowlistedCommand(t *testing.T) {
	server, _ := newTestServer(t)
	defer server.Close()

	for _, test := range []struct {
		token string
		body  string
		want  int
	}{
		{token: testToken, body: `{"command":"ping"}`, want: http.StatusUnauthorized},
		{token: testAPIToken, body: `{"command":"run_shell","app":"powershell"}`, want: http.StatusBadRequest},
	} {
		request, err := http.NewRequest(http.MethodPost, server.URL+"/api/v1/devices/"+testDeviceID+"/commands", strings.NewReader(test.body))
		if err != nil {
			t.Fatal(err)
		}
		request.Header.Set("Authorization", "Bearer "+test.token)
		request.Header.Set("Content-Type", "application/json")
		response, err := http.DefaultClient.Do(request)
		if err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
		if response.StatusCode != test.want {
			t.Errorf("token=%q body=%s: status=%d, want %d", test.token, test.body, response.StatusCode, test.want)
		}
	}
}

func TestJSONLineLoggerRotatesBackups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bridge.jsonl")
	logger, err := newJSONLineLogger(path, 1024, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := logger.close(); err != nil {
			t.Errorf("close rotating logger: %v", err)
		}
	})

	for index := 0; index < 30; index++ {
		if err := logger.write(logRecord{Level: "info", Event: "test", Message: strings.Repeat("x", 100)}); err != nil {
			t.Fatal(err)
		}
	}
	for _, file := range []string{path, path + ".1", path + ".2"} {
		info, err := os.Stat(file)
		if err != nil {
			t.Fatalf("expected rotated file %s: %v", file, err)
		}
		if info.Size() > 1024 {
			t.Fatalf("rotated file %s exceeds limit: %d", file, info.Size())
		}
	}
	if _, err := os.Stat(path + ".3"); !os.IsNotExist(err) {
		t.Fatalf("unexpected third backup: %v", err)
	}
}

func newTestServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	logPath := filepath.Join(t.TempDir(), "bridge.jsonl")
	logger, err := newJSONLineLogger(logPath, 1024*1024, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := logger.close(); err != nil {
			t.Errorf("close test logger: %v", err)
		}
	})
	server := httptest.NewServer(newBridge(testToken, testAPIToken, logger).routes())
	t.Cleanup(server.Close)
	return server, logPath
}

func websocketURL(httpURL string) string {
	return "ws" + strings.TrimPrefix(httpURL, "http") + "/ws"
}

func waitForLog(path, expected string) error {
	for attempt := 0; attempt < 100; attempt++ {
		content, err := os.ReadFile(path)
		if err == nil && strings.Contains(string(content), expected) {
			return nil
		}
		time.Sleep(10 * time.Millisecond)
	}
	return fmt.Errorf("log did not contain %q", expected)
}
