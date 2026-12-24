package main

import (
	"context"
	"encoding/json"
	"errors"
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

func TestAzureStrictSchemasNormalizeCompleteRegisteredToolCollection(t *testing.T) {
	tools, err := azureStrictFunctionTools(terraVisualFunctionTools())
	if err != nil {
		t.Fatal(err)
	}
	if len(tools) != len(terraVisualFunctionTools()) {
		t.Fatalf("normalized %d tools; want %d", len(tools), len(terraVisualFunctionTools()))
	}
	serialized, err := json.Marshal(tools)
	if err != nil {
		t.Fatal(err)
	}
	var decoded []map[string]any
	if err := json.Unmarshal(serialized, &decoded); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, tool := range decoded {
		name, _ := tool["name"].(string)
		seen[name] = true
		if tool["strict"] != true || tool["type"] != "function" {
			t.Errorf("tool %q is not an Azure strict function", name)
		}
		params, ok := tool["parameters"].(map[string]any)
		if !ok {
			t.Fatalf("tool %q has invalid parameters", name)
		}
		if err := validateAzureStrictSchema(params, "parameters"); err != nil {
			t.Errorf("tool %q: %v", name, err)
		}
	}
	if len(seen) != len(tools) {
		t.Fatalf("function names are not unique: %d unique / %d tools", len(seen), len(tools))
	}
	capture := decodedToolByName(t, decoded, "capture_screen")
	params := capture["parameters"].(map[string]any)
	props := params["properties"].(map[string]any)
	target := props["target"].(map[string]any)
	targetEnums, _ := enumValues(target["enum"])
	if !enumValuesMatchType(targetEnums, target["type"]) {
		t.Fatalf("capture_screen target enum does not match nullable type: %#v", target)
	}
	for _, value := range target["enum"].([]any) {
		if value == nil {
			types := target["type"].([]any)
			hasNull := false
			for _, typ := range types {
				if typ == "null" {
					hasNull = true
				}
			}
			if !hasNull {
				t.Fatal("null enum member is not represented by a nullable type")
			}
		}
	}
}

func TestAzureStrictSchemaRecursesAndPreservesEnumTypes(t *testing.T) {
	source := map[string]any{"type": "object", "properties": map[string]any{
		"mode":           map[string]any{"type": "string", "enum": []string{"safe", "fast"}, "description": "mode"},
		"required_count": map[string]any{"type": "integer", "enum": []any{1, 2}},
		"nested":         map[string]any{"type": "object", "properties": map[string]any{"label": map[string]any{"type": "string", "minLength": 1}}, "required": []string{"label"}, "unevaluatedProperties": false},
		"items":          map[string]any{"type": "array", "items": map[string]any{"type": "object", "properties": map[string]any{"enabled": map[string]any{"type": "boolean"}}, "required": []string{"enabled"}, "additionalProperties": true}},
		"choice":         map[string]any{"anyOf": []any{map[string]any{"type": "string", "enum": []string{"a", "b"}}, map[string]any{"type": "integer", "minimum": 0}}},
	}, "required": []string{"required_count"}, "$schema": "unsupported"}
	tools, err := azureStrictFunctionTools([]any{map[string]any{"type": "function", "name": "nested_test", "parameters": source, "strict": false, "provider_only": true}})
	if err != nil {
		t.Fatal(err)
	}
	encoded, _ := json.Marshal(tools)
	var output []map[string]any
	if err := json.Unmarshal(encoded, &output); err != nil {
		t.Fatal(err)
	}
	if err := validateAzureStrictSchema(output[0]["parameters"].(map[string]any), "parameters"); err != nil {
		t.Fatal(err)
	}
	text := string(encoded)
	for _, unsupported := range []string{"$schema", "minimum", "minLength", "unevaluatedProperties", "provider_only"} {
		if strings.Contains(text, unsupported) {
			t.Errorf("unsupported keyword %q survived: %s", unsupported, text)
		}
	}
	properties := output[0]["parameters"].(map[string]any)["properties"].(map[string]any)
	mode := properties["mode"].(map[string]any)
	modeEnums, _ := enumValues(mode["enum"])
	if !enumValuesMatchType(modeEnums, mode["type"]) {
		t.Fatalf("nullable enum invalid: %#v", mode)
	}
	if _, ok := mode["type"].([]any); !ok {
		t.Fatalf("optional enum type is not nullable: %#v", mode["type"])
	}
	if got := output[0]["parameters"].(map[string]any)["required"].([]any); len(got) != 5 {
		t.Fatalf("strict root required list omitted properties: %#v", got)
	}
}

func TestAzureOptionalNullArgumentsAreOmittedAndRequiredNullRejected(t *testing.T) {
	optional := map[string]json.RawMessage{"target": json.RawMessage(`null`), "window_title": json.RawMessage(`null`)}
	clean, err := normalizeAzureFunctionArguments("capture_screen", optional)
	if err != nil {
		t.Fatal(err)
	}
	if len(clean) != 0 {
		t.Fatalf("optional null values were not omitted: %#v", clean)
	}
	required := map[string]json.RawMessage{"app": json.RawMessage(`null`)}
	if _, err := normalizeAzureFunctionArguments("launch_visual_app", required); err == nil {
		t.Fatal("null required argument was accepted")
	}
}

func TestAzureSchemaConverterRejectsEnumTypeMismatchBeforeRequest(t *testing.T) {
	bad := []any{map[string]any{"type": "function", "name": "bad_enum", "parameters": map[string]any{"type": "object", "properties": map[string]any{"count": map[string]any{"type": "integer", "enum": []any{"one", "two"}}}}}}
	if _, err := azureStrictFunctionTools(bad); err == nil {
		t.Fatal("enum values that do not match integer type were accepted")
	}
}

func TestAzureInvalidSchemaErrorsAreDeterministicAndPreventFallback(t *testing.T) {
	err := &providerError{status: http.StatusBadRequest, code: "invalid_function_parameters", stage: "http_response", cause: errors.New("invalid schema")}
	if !isDeterministicProviderConfigurationError(err) {
		t.Fatal("invalid function schema was classified as an outage")
	}
	if shouldFallbackAzureToTerra("azure", "aicredits", true, false, nil, err) {
		t.Fatal("invalid schema activated paid Terra fallback")
	}
	outage := &providerError{status: http.StatusServiceUnavailable, code: "server_error"}
	if isDeterministicProviderConfigurationError(outage) {
		t.Fatal("provider outage was classified as configuration")
	}
	if !shouldFallbackAzureToTerra("azure", "aicredits", true, false, nil, outage) {
		t.Fatal("configured Terra fallback did not remain available for provider outage")
	}
}

func TestAzureHTTP400InvalidFunctionSchemaIsNotRetried(t *testing.T) {
	requests := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"invalid_function_parameters","message":"schema rejected"}}`))
	}))
	defer server.Close()
	cfg := defaultVisualAIConfig()
	cfg.azureEnabled = true
	cfg.azureAPIKey = "test"
	cfg.azureBaseURL = server.URL
	cfg.azureModel = "gpt-4.1-mini"
	cfg.azureTimeout = time.Second
	_, err := newTerraClient(cfg).createResponse(context.Background(), "", []any{}, "", 64, 1280, 720)
	if err == nil {
		t.Fatal("expected invalid schema response error")
	}
	var providerErr *providerError
	if !errors.As(err, &providerErr) || !isDeterministicProviderConfigurationError(err) {
		t.Fatalf("error was not classified as deterministic configuration: %v", err)
	}
	if requests != 1 {
		t.Fatalf("HTTP 400 was retried %d times", requests)
	}
}

func decodedToolByName(t *testing.T, tools []map[string]any, name string) map[string]any {
	t.Helper()
	for _, tool := range tools {
		if tool["name"] == name {
			return tool
		}
	}
	t.Fatalf("tool %q not found", name)
	return nil
}
