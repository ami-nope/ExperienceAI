package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	maxSavedWorkflows     = 100
	maxWorkflowSteps      = 12
	maxWorkflowStoreBytes = 256 * 1024
)

type workflowStep struct {
	Command       string `json:"command"`
	Action        string `json:"action,omitempty"`
	App           string `json:"app,omitempty"`
	Operation     string `json:"operation,omitempty"`
	Target        string `json:"target,omitempty"`
	SelectorName  string `json:"selector_name,omitempty"`
	ControlType   string `json:"control_type,omitempty"`
	URL           string `json:"url,omitempty"`
	ExpectedState string `json:"expected_state,omitempty"`
	VerifyRule    string `json:"verify_rule,omitempty"`
}

type savedWorkflow struct {
	Plan             *executionPlan `json:"plan,omitempty"`
	ID               string         `json:"id"`
	Name             string         `json:"name"`
	ObjectivePattern string         `json:"objective_pattern"`
	Parameters       []string       `json:"parameters,omitempty"`
	TargetApp        string         `json:"target_app,omitempty"`
	Enabled          bool           `json:"enabled"`
	Steps            []workflowStep `json:"steps"`
	SuccessCount     int            `json:"success_count"`
	FailureCount     int            `json:"failure_count"`
	CreatedAt        time.Time      `json:"created_at"`
	UpdatedAt        time.Time      `json:"updated_at"`
	LastUsedAt       *time.Time     `json:"last_used_at,omitempty"`
}

type workflowStore struct {
	mu        sync.Mutex
	path      string
	workflows []savedWorkflow
}

func newWorkflowStore(dataDir string) *workflowStore {
	store := &workflowStore{
		workflows: make([]savedWorkflow, 0),
	}
	if dataDir != "" {
		store.path = filepath.Join(dataDir, "workflows.json")
		store.loadLocked()
	}
	return store
}

func (s *workflowStore) loadLocked() {
	raw, err := os.ReadFile(s.path)
	if err != nil || len(raw) > maxWorkflowStoreBytes {
		return
	}
	var items []savedWorkflow
	if json.Unmarshal(raw, &items) != nil {
		return
	}
	if len(items) > maxSavedWorkflows {
		items = items[:maxSavedWorkflows]
	}
	s.workflows = items
}

func (s *workflowStore) saveLocked() {
	if s.path == "" {
		return
	}
	encoded, err := json.MarshalIndent(s.workflows, "", "  ")
	if err != nil || len(encoded) > maxWorkflowStoreBytes {
		return
	}
	dir := filepath.Dir(s.path)
	if os.MkdirAll(dir, 0750) != nil {
		return
	}
	tmp := s.path + ".tmp"
	if os.WriteFile(tmp, encoded, 0600) != nil {
		return
	}
	_ = os.Rename(tmp, s.path)
}

func normalizeWorkflowPattern(objective string) string {
	lower := strings.ToLower(strings.TrimSpace(objective))
	lower = redactSensitiveText(lower)
	fields := strings.Fields(strings.Trim(lower, ".!?"))
	return strings.Join(fields, " ")
}

func sanitizeWorkflowSteps(steps []workflowStep) []workflowStep {
	clean := make([]workflowStep, 0, len(steps))
	for _, step := range steps {
		cmd := strings.ToLower(strings.TrimSpace(step.Command))
		action := strings.ToLower(strings.TrimSpace(step.Action))
		// Strictly exclude raw text typing, cookies, credentials, or screenshots from workflow memory.
		if cmd == "type_text" || action == "type_text" || cmd == "capture_screen" || cmd == "take_screenshot" {
			continue
		}
		if cmd == "key_press" || action == "key_press" || cmd == "power_action" {
			continue
		}
		allowed := false
		switch cmd {
		case "launch_visual_app", "launch_application", "open_website", "window_action", "list_windows", "list_accessible_elements":
			allowed = true
		case "browser_dom_action":
			allowed = action == "navigate" || action == "select_profile" || action == "click_element" || action == "wait_transition" ||
				step.Operation == "navigate" || step.Operation == "select_profile" || step.Operation == "click_element" || step.Operation == "wait_transition"
		case "named_button":
			allowed = buttonLabel.MatchString(step.SelectorName) && step.VerifyRule == "fresh_observation"
		case "visual_action":
			allowed = action == "focus_window" || action == "activate_accessible_control"
		}
		if !allowed {
			continue
		}
		selector := redactSensitiveText(truncateUTF8(strings.TrimSpace(step.SelectorName), 120))
		target := redactSensitiveText(truncateUTF8(strings.TrimSpace(step.Target), 120))
		urlVal := ""
		if strings.TrimSpace(step.URL) != "" && safeHTTPURL(step.URL) {
			urlVal = strings.TrimSpace(step.URL)
		}
		if selector != "" && containsCredentialKeyword(selector) {
			continue
		}
		if target != "" && containsCredentialKeyword(target) {
			continue
		}
		sanitized := workflowStep{
			Command:       cmd,
			Action:        action,
			App:           truncateUTF8(strings.TrimSpace(step.App), 64),
			Operation:     truncateUTF8(strings.TrimSpace(step.Operation), 32),
			Target:        target,
			SelectorName:  selector,
			ControlType:   truncateUTF8(strings.TrimSpace(step.ControlType), 48),
			URL:           urlVal,
			ExpectedState: redactSensitiveText(truncateUTF8(strings.TrimSpace(step.ExpectedState), 120)),
			VerifyRule:    truncateUTF8(strings.TrimSpace(step.VerifyRule), 64),
		}
		clean = append(clean, sanitized)
		if len(clean) >= maxWorkflowSteps {
			break
		}
	}
	return clean
}

func containsCredentialKeyword(value string) bool {
	lower := strings.ToLower(value)
	for _, term := range []string{"password", "passcode", "cookie", "secret", "token", "api key", "otp", "2fa", "cvv"} {
		if strings.Contains(lower, term) {
			return true
		}
	}
	return false
}

func workflowIDForPattern(pattern string) string {
	sum := sha256.Sum256([]byte(pattern))
	return "wf-" + hex.EncodeToString(sum[:6])
}

func (s *workflowStore) SaveFromRun(objective, targetApp string, steps []workflowStep) (*savedWorkflow, bool) {
	sanitized := sanitizeWorkflowSteps(steps)
	if len(sanitized) == 0 {
		return nil, false
	}
	pattern := normalizeWorkflowPattern(objective)
	if pattern == "" || len(pattern) > 200 || containsCredentialKeyword(pattern) {
		return nil, false
	}

	now := time.Now().UTC()
	id := workflowIDForPattern(pattern)
	var template *executionPlan
	if labels := controlList(objective); len(labels) > 0 && len(labels) == len(sanitized) && redactSensitiveText(objective) == objective {
		valid := true
		for i, step := range sanitized {
			if step.Command != "named_button" || step.SelectorName != labels[i] {
				valid = false
				break
			}
		}
		if valid {
			c := classifyTask(objective, defaultVisualAIConfig())
			plan := controlPlan(objective, c.TargetApp, labels, c.ExecutionMode == "semantic")
			template = &plan
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.workflows {
		if s.workflows[i].ID == id || s.workflows[i].ObjectivePattern == pattern {
			s.workflows[i].Plan = template
			s.workflows[i].Steps = sanitized
			s.workflows[i].TargetApp = truncateUTF8(targetApp, 64)
			s.workflows[i].SuccessCount++
			s.workflows[i].UpdatedAt = now
			s.workflows[i].LastUsedAt = &now
			s.saveLocked()
			copied := cloneWorkflow(s.workflows[i])
			return &copied, true
		}
	}

	wf := savedWorkflow{
		Plan:             template,
		ID:               id,
		Name:             truncateUTF8(strings.TrimSpace(redactSensitiveText(objective)), 80),
		ObjectivePattern: pattern,
		TargetApp:        truncateUTF8(targetApp, 64),
		Enabled:          true,
		Steps:            sanitized,
		SuccessCount:     1,
		CreatedAt:        now,
		UpdatedAt:        now,
		LastUsedAt:       &now,
	}
	s.workflows = append([]savedWorkflow{wf}, s.workflows...)
	if len(s.workflows) > maxSavedWorkflows {
		s.workflows = s.workflows[:maxSavedWorkflows]
	}
	s.saveLocked()
	copied := cloneWorkflow(wf)
	return &copied, true
}

func (s *workflowStore) Match(objective string) (*savedWorkflow, bool) {
	pattern := normalizeWorkflowPattern(objective)
	if pattern == "" {
		return nil, false
	}
	queryTokens := tokenSet(pattern)

	s.mu.Lock()
	defer s.mu.Unlock()
	var best *savedWorkflow
	bestScore := 0.0
	for i := range s.workflows {
		wf := &s.workflows[i]
		if !wf.Enabled || len(wf.Steps) == 0 {
			continue
		}
		if wf.ObjectivePattern == pattern {
			copied := cloneWorkflow(*wf)
			return &copied, true
		}
		wfTokens := tokenSet(wf.ObjectivePattern)
		if len(wfTokens) == 0 || len(queryTokens) == 0 {
			continue
		}
		overlap := 0
		for tok := range wfTokens {
			if queryTokens[tok] {
				overlap++
			}
		}
		score := float64(overlap) / float64(maxInt(len(wfTokens), len(queryTokens)))
		if score >= 0.8 && score > bestScore {
			bestScore = score
			best = wf
		}
	}
	if best == nil {
		return nil, false
	}
	copied := cloneWorkflow(*best)
	return &copied, true
}

func (s *workflowStore) RecordOutcome(id string, succeeded bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	for i := range s.workflows {
		if s.workflows[i].ID == id {
			if succeeded {
				s.workflows[i].SuccessCount++
			} else {
				s.workflows[i].FailureCount++
			}
			s.workflows[i].LastUsedAt = &now
			s.workflows[i].UpdatedAt = now
			s.saveLocked()
			return
		}
	}
}

func (s *workflowStore) List() []savedWorkflow {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]savedWorkflow, len(s.workflows))
	for i, wf := range s.workflows {
		out[i] = cloneWorkflow(wf)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	return out
}

func (s *workflowStore) SetEnabled(id string, enabled bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.workflows {
		if s.workflows[i].ID == id {
			s.workflows[i].Enabled = enabled
			s.workflows[i].UpdatedAt = time.Now().UTC()
			s.saveLocked()
			return true
		}
	}
	return false
}

func (s *workflowStore) Delete(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := range s.workflows {
		if s.workflows[i].ID == id {
			s.workflows = append(s.workflows[:i], s.workflows[i+1:]...)
			s.saveLocked()
			return true
		}
	}
	return false
}

func cloneWorkflow(wf savedWorkflow) savedWorkflow {
	copied := wf
	if wf.Plan != nil {
		plan := newPlanExecutionTracker(*wf.Plan).Plan()
		plan.RequiredPermissions = append([]string(nil), wf.Plan.RequiredPermissions...)
		copied.Plan = &plan
	}
	copied.Steps = append([]workflowStep(nil), wf.Steps...)
	copied.Parameters = append([]string(nil), wf.Parameters...)
	if wf.LastUsedAt != nil {
		t := *wf.LastUsedAt
		copied.LastUsedAt = &t
	}
	return copied
}

func tokenSet(value string) map[string]bool {
	set := make(map[string]bool)
	for _, tok := range strings.Fields(value) {
		if len(tok) >= 2 {
			set[tok] = true
		}
	}
	return set
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
