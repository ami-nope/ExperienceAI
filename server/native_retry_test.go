package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestNaturalNativeIntentRecognition(t *testing.T) {
	cases := []struct {
		prompt   string
		wantTool string
		wantOp   string
	}{
		{"how's my pc doing?", "get_status", ""},
		{"tell me my pc status", "get_status", ""},
		{"how much battery is left", "get_status", ""},
		{"what's my battery at?", "get_status", ""},
		{"how much ram is free", "get_status", ""},
		{"check my laptop", "get_status", ""},
		{"system info", "get_status", ""},
		{"open settings", "launch_application", ""},
		{"open windows settings", "launch_application", ""},
		{"launch file explorer", "launch_application", ""},
		{"open task manager", "launch_application", ""},
		{"start paint", "launch_application", ""},
		{"open terminal", "launch_application", ""},
		{"open snipping tool", "launch_application", ""},
		{"turn up the sound", "audio_control", "volume_up"},
		{"turn down the volume by 10", "audio_control", "volume_down"},
		{"lower the audio", "audio_control", "volume_down"},
		{"mute my pc", "audio_control", "mute"},
		{"unmute the laptop", "audio_control", "unmute"},
		{"make the screen brighter", "display_action", "brightness_up"},
		{"make the display dimmer by 15%", "display_action", "brightness_down"},
		{"bring chrome to the front", "window_action", "focus"},
		{"pull up notepad", "window_action", "focus"},
		{"open calculator", "launch_application", ""},
		{"what windows are open", "window_action", "list"},
	}

	for _, tc := range cases {
		call, ok := deterministicNativeIntent(tc.prompt)
		if !ok {
			t.Fatalf("prompt %q did not match native intent", tc.prompt)
		}
		if call.Name != tc.wantTool {
			t.Fatalf("prompt %q: expected tool %q, got %q", tc.prompt, tc.wantTool, call.Name)
		}
		if tc.wantOp != "" {
			if got := string(call.Args["operation"]); got != `"`+tc.wantOp+`"` {
				t.Fatalf("prompt %q: expected op %q, got %s", tc.prompt, tc.wantOp, got)
			}
		}
	}
}

func TestCloudRetryLatencyInstrumentation(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			w.Header().Set("Retry-After", "1")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"Ready."}]}}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2,"totalTokenCount":7}}`))
	}))
	defer srv.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "test-key"
	cfg.endpoint = srv.URL
	cfg.maxRetryWait = 350 * time.Millisecond
	client := newGeminiClient(cfg)

	run, err := client.runChatWithInstruction(
		context.Background(), nil, "hello", "dev-1", 4,
		func(context.Context, string, command) (commandReply, bool, error) { return commandReply{OK: true}, false, nil },
		cfg.model, 64, "Reply concisely.",
	)
	if err != nil {
		t.Fatalf("expected retry to succeed, got err: %v", err)
	}
	if run.latency.CloudAttempts != 2 || run.latency.CloudRetries != 1 {
		t.Fatalf("expected 2 attempts / 1 retry, got %+v", run.latency)
	}
	if run.latency.CloudRetryWaitMS < 250 || run.latency.CloudRetryWaitMS > 1200 {
		t.Fatalf("expected capped retry wait ~350ms, got %d ms", run.latency.CloudRetryWaitMS)
	}
	if run.latency.CloudLastHTTPStatus != http.StatusOK {
		t.Fatalf("expected last HTTP 200, got %d", run.latency.CloudLastHTTPStatus)
	}
}

func TestCloudRetryFallbackSkipsExcessiveWait(t *testing.T) {
	var primaryHits, fallbackHits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/models/fallback-fast:generateContent" {
			fallbackHits.Add(1)
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"From fallback."}]}}]}`))
			return
		}
		primaryHits.Add(1)
		w.Header().Set("Retry-After", "60")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer srv.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "test-key"
	cfg.endpoint = srv.URL
	cfg.model = "primary-model"
	cfg.fallbackModel = "fallback-fast"
	cfg.maxRetryWait = 300 * time.Millisecond
	client := newGeminiClient(cfg)

	started := time.Now()
	run, err := client.runChatWithInstruction(
		context.Background(), nil, "hi", "dev-1", 4,
		func(context.Context, string, command) (commandReply, bool, error) { return commandReply{OK: true}, false, nil },
		cfg.model, 64, "Reply concisely.",
	)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("expected fallback success, got err: %v", err)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("expected immediate failover without waiting 60s, took %v", elapsed)
	}
	if primaryHits.Load() != 1 || fallbackHits.Load() != 1 || !run.latency.CloudFallbackUsed {
		t.Fatalf("expected 1 primary + 1 fallback hit with CloudFallbackUsed=true, got primary=%d fallback=%d lat=%+v",
			primaryHits.Load(), fallbackHits.Load(), run.latency)
	}
}

func TestParseWriteInNotepadIntent(t *testing.T) {
	cases := []struct {
		input      string
		wantPrompt string
		wantApp    string
	}{
		{"write 5 things about AI in 2026 in notepad", "5 things about AI in 2026", "notepad"},
		{"open notepad and write a short poem", "a short poem", "notepad"},
		{"please draft a leave email in word", "a leave email", "word"},
		{"compose a quick note into vscode", "a quick note", "vscode"},
	}
	for _, tc := range cases {
		prompt, app, ok := parseGenerateAndTypeIntent(tc.input)
		if !ok || prompt != tc.wantPrompt || app != tc.wantApp {
			t.Fatalf("input %q: got ok=%v prompt=%q app=%q, want prompt=%q app=%q", tc.input, ok, prompt, app, tc.wantPrompt, tc.wantApp)
		}
	}
}

func TestSanitizeMultilineGeneratedText(t *testing.T) {
	raw := "```\n- First point\r\n- Second\tpoint\r\n```\n"
	got := sanitizeMultilineGeneratedText(raw)
	want := "- First point\n- Second point"
	if got != want {
		t.Fatalf("expected %q, got %q", want, got)
	}
}

func TestAppTaskGenerateAndWriteInNotepad(t *testing.T) {
	geminiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"candidates":[{"content":{"role":"model","parts":[{"text":"- Point one\n- Point two"}]}}]}`))
	}))
	defer geminiSrv.Close()

	b := newBridge(testToken, testAPIToken, nil)
	cfg := defaultAIConfig()
	cfg.apiKey = "test-key"
	cfg.endpoint = geminiSrv.URL
	b.ai = newGeminiClient(cfg)

	var launched, typed, multiline bool
	var typedText string
	b.aiExecutor = func(_ context.Context, _ string, cmd command) (commandReply, bool, error) {
		switch cmd.Command {
		case "launch_application":
			if cmd.App == "notepad" {
				launched = true
			}
			return commandReply{OK: true, Message: "Notepad launched and focused."}, true, nil
		case "type_text":
			typed = cmd.App == "notepad"
			multiline = cmd.Operation == "multiline"
			typedText = cmd.Text
			return commandReply{OK: true, Message: "Typed."}, true, nil
		}
		return commandReply{OK: false, Message: "unexpected command " + cmd.Command}, true, nil
	}

	prompt, app, ok := parseGenerateAndTypeIntent("write 2 things about AI in notepad")
	if !ok {
		t.Fatalf("expected intent to match")
	}
	got := b.runGenerateAndWriteTask("dev-1", "write 2 things about AI in notepad", prompt, app)
	if !got.OK || got.Backend != "gemini+native" {
		t.Fatalf("expected gemini+native success, got %+v", got)
	}
	if !launched || !typed || !multiline || typedText != "- Point one\n- Point two" {
		t.Fatalf("unexpected execution state: launched=%v typed=%v multiline=%v text=%q", launched, typed, multiline, typedText)
	}
}
