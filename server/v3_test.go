package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestV3NativeToolDeclarationsAndValidation(t *testing.T) {
	tools := nativeGeminiTools()
	got := make(map[string]bool)
	for _, declaration := range tools[0].FunctionDeclarations {
		got[declaration.Name] = true
	}
	for _, name := range []string{
		"window_action", "type_text", "keyboard_shortcut", "browser_action",
		"document_action", "list_routines", "run_routine", "execute_action_plan",
	} {
		if !got[name] {
			t.Errorf("missing V3 tool declaration %q", name)
		}
	}

	valid := []struct {
		fn   string
		args string
		want string
	}{
		{"window_action", `{"operation":"snap","app":"notepad","position":"left"}`, "window_action"},
		{"window_action", `{"operation":"resize","app":"chrome","width":1280,"height":720}`, "window_action"},
		{"type_text", `{"text":"Hello, 世界! 🚀"}`, "type_text"},
		{"keyboard_shortcut", `{"shortcut":"copy"}`, "keyboard_shortcut"},
		{"browser_action", `{"operation":"switch_tab","value":2,"browser":"chrome"}`, "browser_action"},
		{"document_action", `{"operation":"append","title":"Notes","content":"next line","format":"txt","folder":"configured"}`, "document_action"},
		{"list_routines", `{}`, "list_routines"},
		{"run_routine", `{"target":"gaming"}`, "run_routine"},
		{"audio_control", `{"target":"speakers","operation":"volume_up","value":15}`, "audio_control"},
	}
	for _, tc := range valid {
		args := map[string]json.RawMessage{}
		if err := json.Unmarshal([]byte(tc.args), &args); err != nil {
			t.Fatal(err)
		}
		cmd, _, err := commandForFunction(geminiFunctionCall{Name: tc.fn, Args: args})
		if err != nil || cmd.Command != tc.want {
			t.Fatalf("%s(%s): got cmd=%q err=%v", tc.fn, tc.args, cmd.Command, err)
		}
		if tc.fn == "type_text" && cmd.Text != "Hello, 世界! 🚀" {
			t.Fatalf("type_text altered payload: %q", cmd.Text)
		}
	}

	invalid := []struct {
		fn   string
		args string
	}{
		{"type_text", `{"text":"line1\nline2"}`},
		{"type_text", `{"text":"tab\there"}`},
		{"keyboard_shortcut", `{"shortcut":"alt_f4"}`},
		{"browser_action", `{"operation":"switch_tab","value":12}`},
		{"document_action", `{"operation":"read","title":"../secret"}`},
		{"window_action", `{"operation":"snap","position":"diagonal"}`},
		{"window_action", `{"operation":"resize","width":50,"height":50}`},
	}
	for _, tc := range invalid {
		args := map[string]json.RawMessage{}
		if err := json.Unmarshal([]byte(tc.args), &args); err != nil {
			t.Fatal(err)
		}
		if _, _, err := commandForFunction(geminiFunctionCall{Name: tc.fn, Args: args}); err == nil {
			t.Errorf("expected %s(%s) to be rejected", tc.fn, tc.args)
		}
	}
}

func TestV3DeterministicIntentRouter(t *testing.T) {
	tests := []struct {
		msg  string
		want string
		key  string
		val  string
	}{
		{"Type Hello, 世界!", "type_text", "text", "Hello, 世界!"},
		{"snap notepad left", "window_action", "position", "left"},
		{"new tab", "browser_action", "operation", "new_tab"},
		{"volume up", "audio_control", "operation", "volume_up"},
		{"copy", "keyboard_shortcut", "shortcut", "copy"},
		{"run routine gaming", "run_routine", "target", "gaming"},
		{"check battery", "get_status", "", ""},
		{"list documents", "document_action", "operation", "list"},
		{"open downloads folder", "open_folder", "folder", "downloads"},
	}
	for _, tc := range tests {
		call, ok := deterministicNativeIntent(tc.msg)
		if !ok || call.Name != tc.want {
			t.Fatalf("%q: got call=%q ok=%t want=%q", tc.msg, call.Name, ok, tc.want)
		}
		if tc.key != "" {
			var got string
			if err := json.Unmarshal(call.Args[tc.key], &got); err != nil || got != tc.val {
				t.Fatalf("%q arg %s=%q err=%v want=%q", tc.msg, tc.key, got, err, tc.val)
			}
		}
	}

	if _, ok := deterministicNativeIntent("type my email address"); ok {
		t.Fatal("personal reference should route through Gemini, not literal type_text")
	}
}

func TestV3ActionPlanParallelReadOnlyDependencySkipAndValidation(t *testing.T) {
	var mu sync.Mutex
	var inFlight, maxInFlight int
	var callOrder []string

	args := map[string]json.RawMessage{
		"steps": json.RawMessage(`[
			{"id":"s1","command":"get_status","args":{}},
			{"id":"s2","command":"list_applications","args":{}},
			{"id":"s3","command":"window_action","args":{"operation":"focus","app":"obs"},"depends_on":["s1"]},
			{"id":"s4","command":"type_text","args":{"text":"hello"},"depends_on":["s3"]}
		]`),
	}
	planOutcome, actions, lat := executeActionPlan(
		context.Background(),
		testDeviceID,
		geminiFunctionCall{Name: "execute_action_plan", Args: args},
		func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
			mu.Lock()
			inFlight++
			if inFlight > maxInFlight {
				maxInFlight = inFlight
			}
			callOrder = append(callOrder, cmd.Command)
			mu.Unlock()

			if cmd.Command == "get_status" || cmd.Command == "list_applications" {
				time.Sleep(40 * time.Millisecond)
			}

			mu.Lock()
			inFlight--
			mu.Unlock()

			if cmd.Command == "window_action" {
				return commandReply{OK: false, Message: "OBS not open", ExecutionMS: 5, WindowActivationMS: 2}, true, nil
			}
			return commandReply{OK: true, Message: "ok", ExecutionMS: 10}, true, nil
		},
	)
	if planOutcome.action.OK == nil || *planOutcome.action.OK {
		t.Fatalf("plan should fail when prerequisite step s3 fails: %#v", planOutcome)
	}
	if maxInFlight < 2 {
		t.Fatalf("independent read-only steps did not run concurrently (maxInFlight=%d)", maxInFlight)
	}
	if len(actions) != 4 || actions[3].Outcome != "skipped" {
		t.Fatalf("dependent step s4 should be skipped after s3 failure: %#v", actions)
	}
	if lat.WindowsExecutionMS == 0 || lat.WindowActivationMS != 2 {
		t.Fatalf("latency breakdown not aggregated: %#v", lat)
	}

	// Reject cycles/unknown deps and nested plans.
	for _, bad := range []string{
		`[{"id":"a","command":"get_status","args":{},"depends_on":["b"]},{"id":"b","command":"get_status","args":{},"depends_on":["a"]}]`,
		`[{"id":"a","command":"execute_action_plan","args":{"steps":[]}}]`,
	} {
		out, _, _ := executeActionPlan(
			context.Background(),
			testDeviceID,
			geminiFunctionCall{Name: "execute_action_plan", Args: map[string]json.RawMessage{"steps": json.RawMessage(bad)}},
			nil,
		)
		if out.action.Outcome != "rejected" {
			t.Fatalf("expected invalid plan rejected, got %#v", out.action)
		}
	}
}

func TestV3LatencyBreakdownLoggingPreservesSiriResponseSchema(t *testing.T) {
	var calls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		calls.Add(1)
		time.Sleep(15 * time.Millisecond)
		writeGeminiText(response, "Chrome up, lock in bro.")
	}))
	defer provider.Close()

	logPath := t.TempDir() + "/siri-v3.jsonl"
	logger, err := newJSONLineLogger(logPath, 1024*1024, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer logger.close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.endpoint = provider.URL + "/v1beta"
	b := newBridgeWithConfig(testToken, testAPIToken, logger, cfg)
	b.siriEnabled = true
	b.siriToken = "siri-test-token-with-32-characters"
	b.siriDeviceID = testDeviceID
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		return commandReply{OK: true, Message: "Chrome opened.", ExecutionMS: 12, WindowActivationMS: 8}, true, nil
	}

	server := httptest.NewServer(b.routes())
	defer server.Close()

	response := postSiri(server, b.siriToken, `{"message":"open chrome","request_id":"req-v3-lat"}`)
	if response.Code != http.StatusOK {
		t.Fatalf("unexpected status=%d body=%s", response.Code, response.Body.String())
	}
	var raw map[string]any
	if err := json.Unmarshal(response.Body.Bytes(), &raw); err != nil {
		t.Fatal(err)
	}
	if len(raw) != 4 {
		t.Fatalf("siriResponse JSON schema changed: %v", raw)
	}

	content, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	text := string(content)
	if strings.Contains(text, "open chrome") || strings.Contains(text, "lock in bro") {
		t.Fatalf("private message/reply leaked to log: %s", text)
	}
	var record logRecord
	if err := json.Unmarshal([]byte(strings.TrimSpace(text)), &record); err != nil {
		t.Fatal(err)
	}
	if record.Event != "siri_request" || record.WindowsExecutionMS != 12 || record.WindowActivationMS != 8 || record.PersonalityMS < 10 {
		t.Fatalf("unexpected siri latency log record: %#v", record)
	}
}
