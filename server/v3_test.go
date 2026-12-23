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
		{"type my email address", "type_text", "text", "my email address"},
		{"Type anything I say right here!", "type_text", "text", "anything I say right here!"},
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
}

func TestV3ParseGenerateAndTypeIntent(t *testing.T) {
	tests := []struct {
		msg        string
		wantPrompt string
		wantApp    string
		wantOK     bool
	}{
		{"Generate a birthday wish and type", "a birthday wish", "", true},
		{"Generate a joke and type ", "a joke", "", true},
		{"Generate an email and type it", "an email", "", true},
		{"Generate notes and type it in notepad", "notes", "notepad", true},
		{"Generate a short bio and type it into vs code!", "a short bio", "vscode", true},
		{"Generate a joke and type it in a funny way", "", "", false},
		{"Open Chrome", "", "", false},
	}
	for _, tc := range tests {
		prompt, app, ok := parseGenerateAndTypeIntent(tc.msg)
		if ok != tc.wantOK || prompt != tc.wantPrompt || app != tc.wantApp {
			t.Fatalf("%q: got (%q, %q, %t), want (%q, %q, %t)",
				tc.msg, prompt, app, ok, tc.wantPrompt, tc.wantApp, tc.wantOK)
		}
	}
}

func TestV3SiriGenerateAndTypeSuccessAndFailure(t *testing.T) {
	var genCalls, persCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		var payload geminiRequest
		if err := json.NewDecoder(request.Body).Decode(&payload); err != nil {
			t.Error(err)
			return
		}
		if len(payload.Tools) != 0 {
			t.Errorf("generate/personality call must be tool-free: %#v", payload.Tools)
		}
		if strings.Contains(request.URL.Path, "/models/gemini-personality:") {
			persCalls.Add(1)
			time.Sleep(12 * time.Millisecond)
			writeGeminiText(response, "Typed it out, lock in bro.")
			return
		}
		genCalls.Add(1)
		time.Sleep(12 * time.Millisecond)
		writeGeminiText(response, "Happy birthday!\nHave an awesome day.\tCheers!")
	}))
	defer provider.Close()

	logPath := t.TempDir() + "/siri-gen-type.jsonl"
	logger, err := newJSONLineLogger(logPath, 1024*1024, 2)
	if err != nil {
		t.Fatal(err)
	}
	defer logger.close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.model = "gemini-gen"
	cfg.endpoint = provider.URL + "/v1beta"
	b := newBridgeWithConfig(testToken, testAPIToken, logger, cfg)
	b.siriEnabled = true
	b.siriToken = "siri-test-token-with-32-characters"
	b.siriDeviceID = testDeviceID
	b.siriPersonality.model = "gemini-personality"

	var typedText, typedApp string
	b.aiExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		typedText = cmd.Text
		typedApp = cmd.App
		return commandReply{OK: true, Message: "Typed.", ExecutionMS: 9}, true, nil
	}
	server := httptest.NewServer(b.routes())
	defer server.Close()

	resp := postSiri(server, b.siriToken, `{"message":"Generate a birthday wish and type it in notepad","request_id":"req-gen-ok"}`)
	var res siriResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &res); err != nil {
		t.Fatal(err)
	}
	if resp.Code != http.StatusOK || !res.OK || res.Reply != "Typed it out, lock in bro." ||
		typedText != "Happy birthday! Have an awesome day. Cheers!" || typedApp != "notepad" ||
		genCalls.Load() != 1 || persCalls.Load() != 1 {
		t.Fatalf("unexpected generate-and-type success: status=%d res=%#v text=%q app=%q gen=%d pers=%d",
			resp.Code, res, typedText, typedApp, genCalls.Load(), persCalls.Load())
	}

	logContent, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatal(err)
	}
	var record logRecord
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(logContent))), &record); err != nil {
		t.Fatal(err)
	}
	if record.Event != "siri_request" || record.AIInferenceMS < 10 || record.WindowsExecutionMS != 9 || record.PersonalityMS < 10 {
		t.Fatalf("unexpected latency breakdown log: %#v", record)
	}

	// Failure path skips personality and caps reply to <= 7 words.
	persCalls.Store(0)
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		return commandReply{OK: false, Message: "Keyboard input is blocked on password and credential fields right now."}, true, nil
	}
	failResp := postSiri(server, b.siriToken, `{"message":"Generate a password note and type","request_id":"req-gen-fail"}`)
	var failRes siriResponse
	if err := json.Unmarshal(failResp.Body.Bytes(), &failRes); err != nil {
		t.Fatal(err)
	}
	if failResp.Code != http.StatusOK || failRes.OK || persCalls.Load() != 0 ||
		len(strings.Fields(failRes.Reply)) > siriPersonalityMaxWords {
		t.Fatalf("unexpected generate-and-type failure handling: status=%d res=%#v pers=%d",
			failResp.Code, failRes, persCalls.Load())
	}
}

func TestV3ChatGenerateAndTypeWorkflow(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		writeGeminiText(response, "Line one.\nLine two.")
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	harness := newChatHarness(t, provider, cfg)
	var typedText string
	harness.bridge.aiExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		if cmd.Command != "type_text" {
			t.Errorf("expected type_text, got %q", cmd.Command)
		}
		typedText = cmd.Text
		return commandReply{OK: true, Message: "Typed 18 characters.", ExecutionMS: 7}, true, nil
	}

	resp := harness.post(chatRequest{
		Message: "Generate a quick greeting and type", SessionID: "gen-chat", RequestID: "gen-req-1", DeviceID: testDeviceID,
	}, testAPIToken)
	var result chatResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if resp.Code != http.StatusOK || typedText != "Line one. Line two." ||
		len(result.Actions) != 1 || result.Actions[0].Name != "type_text" ||
		result.LatencyBreakdown == nil || result.LatencyBreakdown.WindowsExecutionMS != 7 {
		t.Fatalf("unexpected chat generate-and-type result: status=%d typed=%q result=%#v",
			resp.Code, typedText, result)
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
	b.siriPersonality.freshPercent = 100
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		return commandReply{OK: true, Message: "Search opened.", ExecutionMS: 12, WindowActivationMS: 8}, true, nil
	}

	server := httptest.NewServer(b.routes())
	defer server.Close()

	response := postSiri(server, b.siriToken, `{"message":"search google for latency","request_id":"req-v3-lat"}`)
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
	if strings.Contains(text, "search google for latency") || strings.Contains(text, "lock in bro") {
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

func TestV3ExecuteFunctionCallForwardsDataPayload(t *testing.T) {
	outcome := executeFunctionCall(
		context.Background(),
		testDeviceID,
		nativeCall("get_status", map[string]any{}),
		func(context.Context, string, command) (commandReply, bool, error) {
			return commandReply{
				OK:      true,
				Message: "CPU 12.5%, RAM 8.2 GB / 16 GB (51.3%).",
				Data:    json.RawMessage(`{"cpu_percent":12.5,"memory_used_display":"8.2 GB","memory_total_display":"16 GB"}`),
			}, true, nil
		},
	)
	data, ok := outcome.result["data"].(map[string]any)
	if !ok || data["memory_used_display"] != "8.2 GB" || data["cpu_percent"] != 12.5 {
		t.Fatalf("reply.Data was not forwarded to Gemini functionResponse: %#v", outcome.result)
	}
}

func TestV3SpotifyPlayAndDynamicAppLaunchRouting(t *testing.T) {
	tests := []struct {
		msg  string
		want string
		key  string
		val  string
	}{
		{"open spotify and play blinding lights", "spotify_play", "query", "blinding lights"},
		{"play starboy on spotify", "spotify_play", "query", "starboy"},
		{"play starboy in spotify", "spotify_play", "query", "starboy"},
		{"spotify play starboy", "spotify_play", "query", "starboy"},
		{"open spotify and play", "spotify_play", "", ""},
		{"open obsidian", "launch_application", "app", "obsidian"},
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

	for _, blocked := range []string{"open powershell", "open cmd", "open regedit"} {
		if call, ok := deterministicNativeIntent(blocked); ok {
			t.Fatalf("blocked app %q should not route deterministically: %#v", blocked, call)
		}
		if safeLaunchAppName(strings.TrimPrefix(blocked, "open ")) {
			t.Fatalf("blocked app %q passed safeLaunchAppName", blocked)
		}
	}
}

func TestV3SiriDoesNotClaimSuccessWhenOnlyReadOnlyToolRan(t *testing.T) {
	var calls, persCalls atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if strings.Contains(request.URL.Path, "/models/gemini-personality:") {
			persCalls.Add(1)
			writeGeminiText(response, "Obsidian is ready, go touch grass.")
			return
		}
		if calls.Add(1) == 1 {
			_, _ = response.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"list_applications","args":{},"id":"list-1"}}]}}]}`))
			return
		}
		writeGeminiText(response, "Obsidian is ready!")
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "mock-google-key"
	cfg.model = "gemini-exec"
	cfg.endpoint = provider.URL + "/v1beta"
	b, server := newSiriHarness(t, cfg.apiKey)
	b.ai = newGeminiClient(cfg)
	b.aiConfig = cfg
	b.siriPersonality.model = "gemini-personality"
	b.aiExecutor = func(context.Context, string, command) (commandReply, bool, error) {
		return commandReply{OK: true, Message: "Supported installed applications listed.", Data: json.RawMessage(`[]`)}, true, nil
	}

	resp := postSiri(server, b.siriToken, `{"message":"I need you to launch the app for my markdown notes.","request_id":"req-obsidian-readonly"}`)
	var result siriResponse
	if err := json.Unmarshal(resp.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if resp.Code != http.StatusOK || result.OK || persCalls.Load() != 0 ||
		len(strings.Fields(result.Reply)) > siriPersonalityMaxWords {
		t.Fatalf("Siri falsely confirmed a read-only discovery for an open command: status=%d res=%#v pers=%d",
			resp.Code, result, persCalls.Load())
	}
}

func TestV3DisplayBrightnessValidationAndRouting(t *testing.T) {
	valid := []struct {
		args string
		op   string
	}{
		{`{"operation":"get_brightness"}`, "get_brightness"},
		{`{"operation":"get_brightness","display_index":0}`, "get_brightness"},
		{`{"operation":"brightness_up","value":15}`, "brightness_up"},
		{`{"operation":"brightness_down"}`, "brightness_down"},
		{`{"operation":"set_brightness","display_index":0,"value":70}`, "set_brightness"},
	}
	for _, tc := range valid {
		args := map[string]json.RawMessage{}
		if err := json.Unmarshal([]byte(tc.args), &args); err != nil {
			t.Fatal(err)
		}
		cmd, _, err := commandForFunction(geminiFunctionCall{Name: "display_action", Args: args})
		if err != nil || cmd.Operation != tc.op {
			t.Fatalf("display_action(%s): got op=%q err=%v", tc.args, cmd.Operation, err)
		}
	}

	if _, _, err := commandForFunction(geminiFunctionCall{
		Name: "display_action",
		Args: map[string]json.RawMessage{
			"operation": json.RawMessage(`"get_brightness"`),
			"value":     json.RawMessage(`50`),
		},
	}); err == nil {
		t.Fatal("get_brightness should reject value argument")
	}

	routes := []struct {
		msg string
		op  string
	}{
		{"set brightness to 70%", "set_brightness"},
		{"increase brightness by 15", "brightness_up"},
		{"brightness down", "brightness_down"},
		{"check brightness", "get_brightness"},
		{"brighter", "brightness_up"},
		{"dimmer", "brightness_down"},
	}
	for _, tc := range routes {
		call, ok := deterministicNativeIntent(tc.msg)
		if !ok || call.Name != "display_action" {
			t.Fatalf("%q: got call=%#v ok=%t", tc.msg, call, ok)
		}
		var op string
		if err := json.Unmarshal(call.Args["operation"], &op); err != nil || op != tc.op {
			t.Fatalf("%q: op=%q err=%v want=%q", tc.msg, op, err, tc.op)
		}
	}
}

func TestV3InstantConversationalRoutingAndAllCategories(t *testing.T) {
	clearNativeIntentCache()
	cases := []struct {
		msg     string
		wantCmd string
		wantKey string
		wantVal string
	}{
		// Application launch & polite variants
		{"open calculator", "launch_application", "app", "calculator"},
		{"can you open calculator", "launch_application", "app", "calculator"},
		{"please open calculator", "launch_application", "app", "calculator"},
		{"hey could you please open calculator for me?", "launch_application", "app", "calculator"},
		{"Could you open Notepad for me?", "launch_application", "app", "notepad"},
		{"Open Chrome", "launch_application", "app", "chrome"},
		{"launch Valorant", "launch_application", "app", "valorant"},
		{"open Obsidian", "launch_application", "app", "Obsidian"},
		// Application management
		{"Close Spotify", "window_action", "operation", "close"},
		{"minimize Discord", "window_action", "operation", "minimize"},
		{"close Obsidian", "window_action", "operation", "close"},
		// Typing (exact payload preservation with polite prefix)
		{"Type hello world", "type_text", "text", "hello world"},
		{"please type Hello World!", "type_text", "text", "Hello World!"},
		// Window management
		{"Maximize", "window_action", "operation", "maximize"},
		{"minimize", "window_action", "operation", "minimize"},
		{"switch windows", "window_action", "operation", "switch"},
		{"snap left", "window_action", "position", "left"},
		// Browser
		{"New tab", "browser_action", "operation", "new_tab"},
		{"close tab", "browser_action", "operation", "close_tab"},
		{"refresh", "browser_action", "operation", "refresh"},
		{"go back", "browser_action", "operation", "back"},
		// Web navigation
		{"Open Twitch", "open_website", "target", "twitch"},
		{"open ChatGPT", "open_website", "target", "chatgpt"},
		{"search Google for cats", "search_web", "query", "cats"},
		// Volume
		{"Set volume to 50%", "audio_control", "operation", "set_volume"},
		{"increase volume", "audio_control", "operation", "volume_up"},
		{"decrease volume by 15%", "audio_control", "operation", "volume_down"},
		// Microphone
		{"Mute mic", "audio_control", "target", "microphone"},
		{"unmute mic", "audio_control", "operation", "unmute"},
		// Brightness
		{"Set brightness to 70%", "display_action", "operation", "set_brightness"},
		{"dim the screen", "display_action", "operation", "brightness_down"},
		{"brighten the screen", "display_action", "operation", "brightness_up"},
		// Media
		{"Pause", "media_control", "operation", "pause"},
		{"resume", "media_control", "operation", "play"},
		{"next song", "media_control", "operation", "next"},
		{"previous song", "media_control", "operation", "previous"},
		// System stats, storage, connectivity
		{"CPU usage", "get_status", "", ""},
		{"RAM usage", "get_status", "", ""},
		{"battery percentage", "get_status", "", ""},
		{"Free space on C drive", "get_status", "", ""},
		{"Check Wi-Fi status", "get_status", "", ""},
		{"connection speed", "get_status", "", ""},
		// Folders (without requiring "folder")
		{"Open Downloads", "open_folder", "folder", "downloads"},
		{"open documents", "open_folder", "folder", "documents"},
		{"open pictures", "open_folder", "folder", "pictures"},
		// Editing
		{"Undo", "keyboard_shortcut", "shortcut", "undo"},
		{"redo", "keyboard_shortcut", "shortcut", "redo"},
		{"select all", "keyboard_shortcut", "shortcut", "select_all"},
		{"paste", "keyboard_shortcut", "shortcut", "paste"},
		{"save", "keyboard_shortcut", "shortcut", "save"},
		// Power
		{"Lock", "power_action", "operation", "lock"},
		{"sleep", "power_action", "operation", "sleep"},
		{"restart", "power_action", "operation", "restart"},
		{"shutdown", "power_action", "operation", "shutdown"},
		// Screenshots
		{"take a screenshot", "take_screenshot", "", ""},
		{"please take a fullscreen screenshot", "take_screenshot", "", ""},
		{"take a screenshot of chrome", "take_screenshot", "app", "chrome"},
		{"screenshot Obsidian", "take_screenshot", "app", "Obsidian"},
		// Bluetooth
		{"bluetooth status", "bluetooth_action", "operation", "status"},
		{"what's connected to bluetooth", "bluetooth_action", "operation", "status"},
		{"turn on bluetooth", "bluetooth_action", "operation", "enable"},
		{"turn off bluetooth", "bluetooth_action", "operation", "disable"},
		{"disconnect AirPods from bluetooth", "bluetooth_action", "target", "AirPods"},
		{"is AirPods connected", "bluetooth_action", "operation", "device_status"},
	}

	for _, tc := range cases {
		call, ok := deterministicNativeIntent(tc.msg)
		if !ok || call.Name != tc.wantCmd {
			t.Fatalf("%q: got name=%q ok=%t want=%q", tc.msg, call.Name, ok, tc.wantCmd)
		}
		if tc.wantKey != "" {
			var got string
			if err := json.Unmarshal(call.Args[tc.wantKey], &got); err != nil || got != tc.wantVal {
				t.Fatalf("%q: arg %s=%q err=%v want=%q", tc.msg, tc.wantKey, got, err, tc.wantVal)
			}
		}
	}

	// Verify cache isolation & that unique payloads (type_text, search_web) are NOT cached.
	first, ok := deterministicNativeIntent("open calculator")
	if !ok {
		t.Fatal("expected open calculator match")
	}
	first.Args["app"] = json.RawMessage(`"mutated"`)
	second, ok := deterministicNativeIntent("please open calculator!")
	if !ok {
		t.Fatal("expected cached open calculator match")
	}
	var app string
	if err := json.Unmarshal(second.Args["app"], &app); err != nil || app != "calculator" {
		t.Fatalf("cache was mutated: app=%q err=%v", app, err)
	}
	nativeIntentCacheMu.RLock()
	for k, v := range nativeIntentCache {
		if v.Name == "type_text" || v.Name == "search_web" || v.Name == "spotify_search" {
			t.Fatalf("unique payload intent should not be cached: key=%q cmd=%q", k, v.Name)
		}
	}
	nativeIntentCacheMu.RUnlock()
}

func TestV3ScreenshotValidation(t *testing.T) {
	if !validCommand(command{Command: "take_screenshot"}) {
		t.Fatal("fullscreen take_screenshot should be valid")
	}
	if !validCommand(command{Command: "take_screenshot", App: "chrome"}) {
		t.Fatal("app-wise take_screenshot should be valid")
	}
	if validCommand(command{Command: "take_screenshot", App: "powershell"}) {
		t.Fatal("blocked app should be rejected for take_screenshot")
	}
	cmd, _, err := commandForFunction(geminiFunctionCall{
		Name: "take_screenshot",
		Args: map[string]json.RawMessage{"app": json.RawMessage(`"Obsidian"`)},
	})
	if err != nil || cmd.Command != "take_screenshot" || cmd.App != "Obsidian" {
		t.Fatalf("unexpected take_screenshot command: %#v err=%v", cmd, err)
	}
	if _, _, err := commandForFunction(geminiFunctionCall{
		Name: "take_screenshot",
		Args: map[string]json.RawMessage{"app": json.RawMessage(`"cmd.exe"`)},
	}); err == nil {
		t.Fatal("expected blocked app to fail take_screenshot validation")
	}
}

func TestV3BluetoothValidation(t *testing.T) {
	if !validCommand(command{Command: "bluetooth_action", Operation: "status"}) {
		t.Fatal("bluetooth status should be valid")
	}
	if validCommand(command{Command: "bluetooth_action", Operation: "disconnect"}) {
		t.Fatal("bluetooth disconnect without target should be rejected")
	}
	cmd, _, err := commandForFunction(geminiFunctionCall{
		Name: "bluetooth_action",
		Args: map[string]json.RawMessage{
			"operation": json.RawMessage(`"disconnect"`),
			"target":    json.RawMessage(`"WH-1000XM5"`),
		},
	})
	if err != nil || cmd.Command != "bluetooth_action" || cmd.Operation != "disconnect" || cmd.Target != "WH-1000XM5" {
		t.Fatalf("unexpected bluetooth_action command: %#v err=%v", cmd, err)
	}
}
