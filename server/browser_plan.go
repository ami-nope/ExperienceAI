package main

import (
	"context"
	"encoding/json"
	"strings"
	"time"
)

// Keep the validated arguments private. A browser plan may operate on one
// independently identified site, with literal user-supplied control labels or queries.
func compileBrowserSteps(p executionPlan, c taskClassification) (executionPlan, bool) {
	if c.Kind != taskKindComplexBrowser || len(p.Steps) == 0 {
		return p, false
	}
	seen := map[string]bool{}
	lowerObj := strings.ToLower(p.Objective)
	for i := range p.Steps {
		s := &p.Steps[i]
		cmd := s.validated
		if cmd.Command != "browser_dom_action" || cmd.Browser != "" && cmd.Browser != "default" || s.ID == "verify_outcome" {
			return p, false
		}
		if i == 0 && c.TargetSite != "" && cmd.Operation != "navigate" && cmd.Operation != "open_tab" {
			return p, false
		}
		label := firstNonEmpty(cmd.Target, cmd.ElementName)
		switch cmd.Operation {
		case "navigate", "open_tab":
			if cmd.URL == "" || (c.TargetSite != "" && cmd.URL != c.TargetSite) || label != "" || cmd.Query != "" {
				return p, false
			}
			label = cmd.URL
		case "find_elements", "read_visible_text", "read_article", "read_headings", "wait_transition", "list_tabs", "read_tables", "read_links":
			if cmd.URL != "" || cmd.Query != "" {
				return p, false
			}
			if label == "" {
				label = "current page"
			}
		case "find_section":
			if cmd.URL != "" || label == "" || containsCredentialKeyword(label) {
				return p, false
			}
			if !strings.Contains(lowerObj, strings.ToLower(label)) {
				return p, false
			}
		case "search":
			q := strings.TrimSpace(cmd.Query)
			if q == "" || len(q) > 120 || containsCredentialKeyword(q) || !strings.Contains(lowerObj, strings.ToLower(q)) {
				return p, false
			}
			label = q
		case "select_profile", "click_element":
			if cmd.URL != "" || label == "" || cmd.Target != "" && cmd.ElementName != "" || containsCredentialKeyword(label) {
				return p, false
			}
			l := strings.ToLower(label)
			matchedLiteral := strings.Contains(lowerObj, "click "+l) ||
				strings.Contains(lowerObj, "select profile "+l) ||
				strings.Contains(lowerObj, "select my "+l+" profile") ||
				strings.Contains(lowerObj, "select "+l+" profile") ||
				strings.Contains(lowerObj, "open "+l)
			if !matchedLiteral {
				return p, false
			}
		default:
			return p, false
		}
		key := browserStepKey(cmd)
		if cmd.Operation != "wait_transition" && seen[key] {
			return p, false
		}
		if negativeAction.MatchString(p.Objective) && cmd.Operation != "read_visible_text" && cmd.Operation != "read_headings" && cmd.Operation != "read_article" && cmd.Operation != "find_section" && cmd.Operation != "find_elements" {
			return p, false
		}
		seen[key] = true
		s.TargetApp = "browser"
		s.Control = label
		s.Goal = cmd.Operation + " " + label
		s.Observation = "accessibility"
		s.Verification = "Require a successful reply and current browser state"
		s.Postconditions = []string{key}
		if i > 0 {
			s.DependsOn = append(s.DependsOn, p.Steps[i-1].ID)
		}
	}
	p.Source = "gemini_browser"
	p.Steps = append(p.Steps, plannedStep{ID: "verify_outcome", DependsOn: []string{p.Steps[len(p.Steps)-1].ID}, TargetApp: "browser", Control: "current page", Goal: "Verify requested result from current page", Observation: "accessibility", PreferredProvider: "semantic_browser", RequiredCapabilities: []string{"browser_dom_action"}, Preconditions: []string{"browser steps verified"}, Postconditions: []string{"completion_verified"}, TimeoutSeconds: 30, RetryPolicy: "no repeat", Permission: "local_visual_authorization", Verification: "Compare observed page state with requested outcome", Status: "pending"})
	return p, true
}

func browserStepKey(cmd command) string {
	key := "browser_dom_action:" + cmd.Operation
	if label := firstNonEmpty(cmd.Target, firstNonEmpty(cmd.ElementName, cmd.Query)); label != "" {
		key += ":" + strings.ToLower(label)
	}
	return key
}

func (b *bridge) runBrowserSteps(ctx context.Context, t *visualTask, cp *taskCheckpoint, p executionPlan, steps *[]workflowStep) error {
	tracker := newPlanExecutionTracker(p)
	t.setPlan(p, time.Now())
	t.setProvider("semantic_browser", time.Now())
	for {
		s := tracker.ActiveStep()
		if s == nil {
			return errMissingEvidence
		}
		if s.ID == "verify_outcome" {
			cp.NextGoal = s.Goal
			cp.ExpectedPostcondition = "completion_verified"
			t.setCheckpoint(cp, time.Now())
			return nil
		}
		if err := t.waitIfPaused(ctx); err != nil {
			return err
		}
		t.metrics(func(m *hybridMetrics) { m.Step = s.Goal })
		cmd := s.validated
		cmd.TaskID = t.snapshot().TaskID
		if !validVisualTaskCommand(cmd) {
			return errMissingEvidence
		}
		stepCtx, cancel := context.WithTimeout(ctx, time.Duration(s.TimeoutSeconds)*time.Second)
		reply, _, err := b.execVisual(stepCtx, t.deviceID, cmd)
		cancel()
		if err != nil {
			return err
		}
		var state struct {
			Title    string            `json:"page_title"`
			URL      string            `json:"page_url"`
			Text     string            `json:"visible_text"`
			Section  string            `json:"section_text"`
			Headings []json.RawMessage `json:"headings"`
			Elements []json.RawMessage `json:"elements"`
		}
		if !reply.OK || json.Unmarshal(reply.Data, &state) != nil {
			return errMissingEvidence
		}
		evidence := strings.TrimSpace(state.Title + " " + state.Text + " " + state.Section)
		if evidence == "" && len(state.Elements) == 0 && len(state.Headings) == 0 && state.URL == "" {
			return errMissingEvidence
		}
		if cmd.Operation == "navigate" && state.URL != "" && !strings.HasPrefix(state.URL, cmd.URL) {
			return errMissingEvidence
		}
		if !tracker.MarkPostconditionVerified(browserStepKey(cmd)) {
			return errMissingEvidence
		}
		cp.CompletedSteps = append(cp.CompletedSteps, browserStepKey(cmd))
		cp.LastVerifiedState = truncateUTF8(redactSensitiveText(reply.Message+" "+evidence), 500)
		t.setPlan(tracker.Plan(), time.Now())
		t.setCheckpoint(cp, time.Now())
		t.addAction(chatAction{Name: cmd.Command, Outcome: "executed", Result: cp.LastVerifiedState}, time.Now())
		t.metrics(func(m *hybridMetrics) { m.Verified++ })
		*steps = append(*steps, workflowStep{Command: cmd.Command, Operation: cmd.Operation, URL: cmd.URL, SelectorName: firstNonEmpty(cmd.Target, firstNonEmpty(cmd.ElementName, cmd.Query)), VerifyRule: "page_transition"})
	}
}

func hasUniqueBrowserControl(raw json.RawMessage, label string) bool {
	type candidate struct {
		Name    string
		Enabled bool
	}
	var elements []candidate
	if json.Unmarshal(raw, &elements) != nil {
		var page struct{ Elements []candidate }
		if json.Unmarshal(raw, &page) != nil {
			return false
		}
		elements = page.Elements
	}
	found := 0
	for _, el := range elements {
		if el.Enabled && strings.EqualFold(strings.TrimSpace(el.Name), label) {
			found++
		}
	}
	return found == 1
}
