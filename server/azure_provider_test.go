package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAzureResponsesAuthenticationStrictToolsAndImageContinuation(t *testing.T) {
	var requests []map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("api-key") != "azure-test-key" || r.Header.Get("Authorization") != "" {
			t.Errorf("unexpected auth headers: api-key=%q auth=%q", r.Header.Get("api-key"), r.Header.Get("Authorization"))
		}
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		requests = append(requests, body)
		if body["store"] != false || body["stream"] != true {
			t.Errorf("store/stream mismatch: %#v", body)
		}
		if _, ok := body["reasoning"]; ok {
			t.Error("Azure request included unsupported reasoning")
		}
		tools, _ := body["tools"].([]any)
		if len(tools) == 0 {
			t.Fatal("missing function tools")
		}
		for _, raw := range tools {
			tool := raw.(map[string]any)
			if tool["type"] == "function" && tool["strict"] != true {
				t.Errorf("tool is not strict: %#v", tool)
			}
		}
		w.Header().Set("Content-Type", "text/event-stream")
		if len(requests) == 1 {
			_, _ = w.Write([]byte("event: response.output_item.done\ndata: {\"type\":\"response.output_item.done\",\"item\":{\"type\":\"function_call\",\"call_id\":\"call-1\",\"name\":\"capture_screen\",\"arguments\":\"{}\"}}\n\nevent: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp-1\",\"output\":[{\"type\":\"function_call\",\"call_id\":\"call-1\",\"name\":\"capture_screen\",\"arguments\":\"{}\"}],\"usage\":{\"input_tokens\":10,\"output_tokens\":3}}}\n\n"))
		} else {
			_, _ = w.Write([]byte("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp-2\",\"output\":[{\"type\":\"message\",\"content\":[{\"type\":\"output_text\",\"text\":\"Done\"}]}],\"usage\":{\"input_tokens\":8,\"output_tokens\":2}}}\n\n"))
		}
	}))
	defer server.Close()
	cfg := defaultVisualAIConfig()
	cfg.azureEnabled = true
	cfg.azureAPIKey = "azure-test-key"
	cfg.azureBaseURL = server.URL
	cfg.azureModel = "gpt-4.1-mini"
	cfg.requestTimeout = 5 * time.Second
	cfg.primaryProvider = "azure"
	client := newTerraClient(cfg)
	first, err := client.createResponse(context.Background(), "instr", []any{map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_text", "text": "inspect"}, map[string]any{"type": "input_image", "image_url": "data:image/png;base64,aGVsbG8="}}}}, "", 128, 1280, 720)
	if err != nil || len(first.Calls) != 1 || first.Calls[0].CallID != "call-1" {
		t.Fatalf("first response: %#v %v", first, err)
	}
	if !strings.Contains(stringMustJSON(t, requests[0]["input"]), "input_image") {
		t.Fatal("image input not preserved")
	}
	_, err = client.createResponse(context.Background(), "instr", []any{first.OutputItems[0], map[string]any{"type": "function_call_output", "call_id": "call-1", "output": "{\"ok\":true}"}}, "", 128, 1280, 720)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := requests[1]["previous_response_id"]; ok {
		t.Fatal("stateless request used previous_response_id")
	}
	if !strings.Contains(stringMustJSON(t, requests[1]["input"]), "function_call_output") {
		t.Fatal("continuation omitted function output")
	}
}

func stringMustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAzureConfigurationDefaultsAndRouting(t *testing.T) {
	for _, key := range []string{"AZURE_AI_ENABLED", "AZURE_AI_BASE_URL", "AZURE_AI_API_KEY", "AZURE_AI_MODEL", "AZURE_AI_TIMEOUT_SECONDS", "VISUAL_AI_PRIMARY_PROVIDER", "VISUAL_AI_FALLBACK_PROVIDER"} {
		t.Setenv(key, "")
	}
	cfg, err := loadVisualAIConfig(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.azureEnabled || cfg.azureModel != "gpt-4.1-mini" || cfg.azureTimeout != 30*time.Second || cfg.primaryProvider != "azure" || cfg.fallbackProvider != "none" {
		t.Fatalf("unexpected defaults: %#v", cfg)
	}
	cfg.azureEnabled = true
	cfg.azureAPIKey = "key"
	if got := cfg.visualPrimary(); got != "azure" {
		t.Fatalf("primary=%q", got)
	}
}

func TestAzureRequestCancellation(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() }))
	defer server.Close()
	cfg := defaultVisualAIConfig()
	cfg.azureEnabled = true
	cfg.azureAPIKey = "key"
	cfg.azureBaseURL = server.URL
	cfg.requestTimeout = time.Second
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := newTerraClient(cfg).createResponse(ctx, "", []any{}, "", 32, 1280, 720)
	if err == nil {
		t.Fatal("cancelled request unexpectedly succeeded")
	}
}
