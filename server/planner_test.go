package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestGeminiTaskPlannerUsesAndValidatesStructuredPlan(t *testing.T) {
	var sawOnlyPlanTool bool
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request geminiRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Fatalf("decode planner request: %v", err)
		}
		if len(request.Tools) != 1 || len(request.Tools[0].FunctionDeclarations) != 1 || request.Tools[0].FunctionDeclarations[0].Name != "execute_action_plan" {
			t.Errorf("planner received unrelated execution tools: %#v", request.Tools)
		} else {
			sawOnlyPlanTool = true
		}
		writeGeminiParts(w, json.RawMessage(`{"functionCall":{"name":"execute_action_plan","args":{"steps":[{"id":"open","command":"launch_application","args":{"app":"calculator"}},{"id":"inspect","command":"get_status","args":{},"depends_on":["open"]}]}}}`))
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "test-gemini-key"
	cfg.endpoint = provider.URL + "/v1beta"
	plan, model, usage, err := newGeminiClient(cfg).planComplexTask(context.Background(), "Open Calculator and inspect status")
	if err != nil {
		t.Fatal(err)
	}
	if !sawOnlyPlanTool || model != cfg.model || len(plan.Steps) != 2 || plan.Source != "gemini_structured_plan" {
		t.Fatalf("unexpected validated plan: %#v model=%q", plan, model)
	}
	if plan.Steps[1].DependsOn[0] != "open" || plan.Steps[0].PreferredProvider != "native" || usage.TotalTokens <= 0 {
		t.Fatalf("plan dependency, routing, or usage missing: %#v %#v", plan, usage)
	}
}

func TestGeminiTaskPlannerRejectsUnvalidatedCommand(t *testing.T) {
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeGeminiParts(w, json.RawMessage(`{"functionCall":{"name":"execute_action_plan","args":{"steps":[{"id":"bad","command":"run_shell","args":{"command":"whoami"}}]}}}`))
	}))
	defer provider.Close()

	cfg := defaultAIConfig()
	cfg.apiKey = "test-gemini-key"
	cfg.endpoint = provider.URL + "/v1beta"
	if _, _, _, err := newGeminiClient(cfg).planComplexTask(context.Background(), "Do something"); err == nil {
		t.Fatal("planner accepted a command outside the native capability allowlist")
	}
}
