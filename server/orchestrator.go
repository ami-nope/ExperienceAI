package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	maxTerraActionsPerTurn = 4
	maxRecoveryAttempts    = 3
)

var visualOrchestrationPattern = regexp.MustCompile(`(?i)\b(look\s+at\s+(?:my\s+|the\s+)?screen|what(?:'s|\s+is)\s+on\s+(?:my\s+|the\s+)?screen|read\s+(?:my\s+|the\s+)?screen|visual\s+autopilot|visually\s+(?:find|click|check|read|open|interact)|on\s+screen\s+click|click\s+the\s+\S+\s+button|fill\s+(?:out|in)\s+(?:the\s+)?form|operate\s+the\s+ui)\b`)

func needsVisualOrchestration(message string) bool {
	kind := classifyTask(message, defaultVisualAIConfig()).Kind
	return kind == taskKindVisualAutopilot || kind == taskKindComplexBrowser
}

type taskCheckpoint struct {
	OriginalObjective  string    `json:"original_objective,omitempty"`
	TaskKind           string    `json:"task_kind,omitempty"`
	CompletedSteps     []string  `json:"completed_steps,omitempty"`
	RemainingSteps     []string  `json:"remaining_steps,omitempty"`
	CurrentWindow      string    `json:"current_window,omitempty"`
	LastVerifiedState  string    `json:"last_verified_state,omitempty"`
	FailedActions      []string  `json:"failed_actions,omitempty"`
	RecoveryAttempts   int       `json:"recovery_attempts,omitempty"`
	CompletionCriteria string    `json:"completion_criteria,omitempty"`
	ActiveProvider        string    `json:"active_provider,omitempty"`
	NextGoal              string    `json:"next_goal,omitempty"`
	ExpectedPostcondition string    `json:"expected_postcondition,omitempty"`
	ExecutionMode         string    `json:"execution_mode,omitempty"`
	TargetApp             string    `json:"target_app,omitempty"`
	TargetWindow          string    `json:"target_window,omitempty"`
	UpdatedAt             time.Time `json:"updated_at"`
}

// executionPlan is a compact, provider-neutral description of the work a visual
// task is expected to perform. It is compiled from deterministic classification
// and is updated from verified checkpoint progress; providers never control its
// permissions or execution limits.
type executionPlan struct {
	Objective           string        `json:"objective"`
	Steps               []plannedStep `json:"steps"`
	CompletionCriteria  string        `json:"completion_criteria"`
	ObservationMode     string        `json:"observation_mode"`
	Complexity          string        `json:"complexity"`
	EstimatedCost       string        `json:"estimated_cost"`
	RequiredPermissions []string      `json:"required_permissions"`
	Source              string        `json:"source"`
}

type plannedStep struct {
	ID                   string   `json:"id"`
	Goal                 string   `json:"goal"`
	DependsOn            []string `json:"depends_on,omitempty"`
	RequiredCapabilities []string `json:"required_capabilities"`
	PreferredProvider    string   `json:"preferred_provider"`
	AlternativeProviders []string `json:"alternative_providers,omitempty"`
	Preconditions        []string `json:"preconditions,omitempty"`
	Postconditions       []string `json:"postconditions,omitempty"`
	Verification         string   `json:"verification"`
	Observation          string   `json:"observation"`
	TimeoutSeconds       int      `json:"timeout_seconds"`
	RetryPolicy          string   `json:"retry_policy"`
	Permission           string   `json:"permission"`
	Status               string   `json:"status"`
}

func compileExecutionPlan(objective string, c taskClassification, primaryProvider string) executionPlan {
	visualProvider := primaryProvider
	if visualProvider == "" {
		visualProvider = "gemini"
	}
	plan := executionPlan{
		Objective:           truncateUTF8(strings.TrimSpace(objective), 240),
		CompletionCriteria:  c.CompletionCriteria,
		ObservationMode:     "on_demand",
		Complexity:          "moderate",
		EstimatedCost:       "unknown_until_provider_usage",
		RequiredPermissions: []string{"local_visual_authorization"},
		Source:              "deterministic_classifier",
	}
	if plan.CompletionCriteria == "" {
		plan.CompletionCriteria = "Verify the requested task outcome before reporting completion."
	}
	step := func(id, goal, provider string, caps []string, deps []string, obs string, postconditions ...string) plannedStep {
		return plannedStep{ID: id, Goal: goal, DependsOn: deps, RequiredCapabilities: caps,
			PreferredProvider: provider, AlternativeProviders: []string{},
			Postconditions: postconditions,
			Verification:   "Confirm the capability response and observed postcondition.", Observation: obs,
			TimeoutSeconds: 30, RetryPolicy: "retry only confirmed pre-dispatch failures; never retry unknown outcomes",
			Permission: "existing local capability authorization", Status: "pending"}
	}
	switch c.Kind {
	case taskKindComplexBrowser:
		plan.Complexity = "multi_step_browser"
		plan.Steps = append(plan.Steps,
			step("resolve_target", "Resolve the authorized browser window", "native", []string{"window_resolution"}, nil, "none", "window_foreground"),
			step("navigate", "Navigate to the requested site when required", "semantic_browser", []string{"browser_dom_action"}, []string{"resolve_target"}, "after_action", "page_transition"),
			step("interact", "Complete the requested browser interaction", visualProvider, []string{"ui_automation", "visual_grounding"}, []string{"navigate"}, "on_demand", "ui_state_progressed"),
			step("verify", "Verify the requested page or application state", "native", []string{"browser_state", "ui_automation"}, []string{"interact"}, "on_demand", "completion_verified"),
		)
	case taskKindVisualAutopilot:
		if c.ExecutionMode == "semantic" {
			plan.Complexity = "multi_step_semantic"
			plan.Steps = append(plan.Steps,
				step("resolve_target", "Resolve and focus the authorized target window", "native", []string{"window_resolution"}, nil, "none", "window_foreground"),
				step("collect_accessibility", "Collect a fresh accessibility element inventory with observation-scoped IDs", "ui_automation", []string{"ui_automation"}, []string{"resolve_target"}, "after_action", "accessibility_inventory_fresh"),
				step("execute_semantic", "Execute validated semantic element actions or sequences", "ui_automation", []string{"ui_automation"}, []string{"collect_accessibility"}, "after_action", "ui_state_progressed"),
				step("verify_outcome", "Verify the final requested UI state from refreshed accessibility state", "ui_automation", []string{"ui_automation"}, []string{"execute_semantic"}, "on_demand", "completion_verified"),
			)
			plan.Steps[2].AlternativeProviders = []string{visualProvider}
			break
		}
		if c.ExecutionMode == "visual_only" {
			plan.Complexity = "multi_step_visual_only"
		} else {
			plan.Complexity = "multi_step_desktop"
		}
		plan.Steps = append(plan.Steps,
			step("resolve_target", "Resolve and authorize the requested desktop window", "native", []string{"window_resolution"}, nil, "none", "window_foreground"),
			step("inspect", "Inspect the current authorized UI state", "ui_automation", []string{"ui_automation", "screenshot"}, []string{"resolve_target"}, "on_demand", "observation_fresh"),
			step("execute", "Perform the requested UI actions with fresh state", "semantic_then_visual", []string{"ui_automation", "semantic_browser", "visual_grounding"}, []string{"inspect"}, "after_action", "ui_state_progressed"),
			step("verify", "Verify the requested final state", "native_then_visual", []string{"ui_automation", "screenshot"}, []string{"execute"}, "on_demand", "completion_verified"),
		)
	default:
		plan.Complexity = "single_step"
		plan.Steps = []plannedStep{step("execute", "Execute the classified native capability", "native", []string{"validated_native_command"}, nil, "none", "completion_verified")}
	}
	return plan
}

func (b *bridge) execVisual(ctx context.Context, deviceID string, cmd command) (commandReply, bool, error) {
	if b.visualExecutor != nil {
		return b.visualExecutor(ctx, deviceID, cmd)
	}
	return b.executeVisualCommand(ctx, deviceID, cmd)
}

func (b *bridge) runHybridVisualTask(ctx context.Context, task *visualTask) {
	status := task.snapshot()
	classification := classifyTask(status.Objective, b.visualAICfg)
	planClassification := classification
	if planClassification.Kind != taskKindComplexBrowser {
		planClassification.Kind = taskKindVisualAutopilot
	}
	if planClassification.ExecutionMode == "" && semanticOnlyPattern.MatchString(status.Objective) {
		planClassification.ExecutionMode = "semantic"
	}
	inferredApp, inferredWindow := inferVisualTargetApp(status.Objective)
	if planClassification.TargetApp == "" {
		planClassification.TargetApp = inferredApp
	}
	taskKindStr := string(planClassification.Kind)
	task.setTaskKind(taskKindStr, time.Now())

	providerName := b.visualAICfg.visualPrimary()
	plan := compileExecutionPlan(status.Objective, planClassification, providerName)
	if providerName == "azure" && b.visualAICfg.fallbackProvider == "aicredits" && b.visualAICfg.terraEnabled() {
		for i := range plan.Steps {
			if strings.Contains(strings.Join(plan.Steps[i].RequiredCapabilities, " "), "visual_grounding") {
				plan.Steps[i].AlternativeProviders = []string{"aicredits"}
			}
		}
	}
	task.setPlan(plan, time.Now())
	useTerra := providerName == "aicredits" || providerName == "azure"
	task.setProvider(providerName, time.Now())

	checkpoint := &taskCheckpoint{
		OriginalObjective:  truncateUTF8(status.Objective, 240),
		TaskKind:           taskKindStr,
		RemainingSteps:     initialRemainingSteps(planClassification),
		CompletionCriteria: planClassification.CompletionCriteria,
		ActiveProvider:     "workflow_memory",
		NextGoal:           truncateUTF8(status.Objective, 160),
		ExecutionMode:      planClassification.ExecutionMode,
		TargetApp:          planClassification.TargetApp,
		TargetWindow:       inferredWindow,
		UpdatedAt:          time.Now().UTC(),
	}
	if active := newPlanExecutionTracker(plan).ActiveStep(); active != nil && len(active.Postconditions) > 0 {
		checkpoint.ExpectedPostcondition = active.Postconditions[0]
	}
	task.setCheckpoint(checkpoint, time.Now())

	// Enforce daily/per-task budget and live wallet balance BEFORE starting paid visual inference.
	if providerName == "aicredits" && b.costLedger != nil {
		if err := b.costLedger.CanSpendVisual(0); err != nil {
			task.addAction(chatAction{
				Name:    "visual_budget_check",
				Outcome: "rejected",
				Result:  err.Error(),
			}, time.Now())
			b.finishVisualTask(task, "budget_exhausted", err.Error(), nil, err)
			return
		}
		go b.terra.RefreshPricing(context.Background(), b.costLedger)
	}

	task.setStatus("running", "Requesting local agent authorization.", time.Now())
	startCommand := command{
		Command: "visual_task_start", TaskID: status.TaskID,
		Objective: status.Objective, Progress: "Preparing hybrid task.",
	}
	startReply, attempted, err := b.execVisual(ctx, task.deviceID, startCommand)
	if err != nil || !startReply.OK {
		outcome := "failed"
		if err != nil {
			outcome = "not_executed"
			if attempted {
				outcome = "unknown"
			}
		}
		task.addAction(chatAction{
			Name: "visual_task_start", Outcome: outcome,
			Result: "The agent did not authorize Visual Autopilot locally.",
		}, time.Now())
		state := "failed"
		if errors.Is(err, context.Canceled) {
			state = "cancelled"
		} else if errors.Is(err, context.DeadlineExceeded) {
			state = "timed_out"
		}
		b.finishVisualTask(task, state, "Local Visual Autopilot authorization is required.", nil, err)
		if attempted {
			b.notifyVisualTaskEnd(task, "visual_task_cancel", "Task stopped before authorization completed.")
		}
		return
	}

	var recordedSteps []workflowStep

	// 1. Revalidate & replay matching saved workflow before invoking paid visual AI.
	// Skip workflow replay for explicit visual_only or semantic diagnostic modes.
	if b.workflows != nil && classification.ExecutionMode == "" {
		if wf, matched := b.workflows.Match(status.Objective); matched {
			task.setWorkflowID(wf.ID, time.Now())
			task.setStatus("running", "Revalidating remembered workflow steps.", time.Now())
			replayedAll := b.replayWorkflowWithRevalidation(ctx, task, wf, checkpoint)
			if replayedAll {
				b.workflows.RecordOutcome(wf.ID, true)
				checkpoint.RemainingSteps = nil
				checkpoint.LastVerifiedState = "workflow_verified"
				checkpoint.UpdatedAt = time.Now().UTC()
				task.setCheckpoint(checkpoint, time.Now())
				reply := "Completed remembered workflow after revalidating interface state."
				b.notifyVisualTaskEnd(task, "visual_task_complete", reply)
				task.finish("completed", "Task completed.", reply, "", "completed", "workflow-memory", tokenUsage{}, b.visualTasks.ttl, time.Now())
				b.logVisualTask(task)
				return
			}
			b.workflows.RecordOutcome(wf.ID, false)
			task.setCheckpoint(checkpoint, time.Now())
		}
	}

	// Complex objectives may use one bounded Gemini structured-planning call.
	// Native deterministic commands and explicit visual_only/semantic diagnostic modes never enter this path.
	if classification.ExecutionMode == "" &&
		(classification.Kind == taskKindComplexBrowser || classification.Kind == taskKindVisualAutopilot) &&
		b.ai != nil && strings.TrimSpace(b.ai.apiKey) != "" {
		task.setStatus("running", "Building a validated task plan.", time.Now())
		plannerStarted := time.Now()
		planned, plannerModel, plannerUsage, planErr := b.ai.planComplexTask(ctx, status.Objective)
		if planErr == nil {
			task.setPlan(planned, time.Now())
			if b.costLedger != nil && plannerUsage.TotalTokens > 0 {
				b.costLedger.RecordUsage(usageRecord{
					Provider: "gemini", Model: plannerModel, Event: "task_planning", TaskID: status.TaskID,
					InputTokens: plannerUsage.PromptTokens, OutputTokens: plannerUsage.CandidateTokens,
					ReasoningTokens: plannerUsage.ThoughtsTokens, LatencyMS: time.Since(plannerStarted).Milliseconds(), Outcome: "planned",
				})
			}
		}
	}

	// 2. Semantic browser pre-step for known site/profile workflows before paid visual screenshots.
	if classification.Kind == taskKindComplexBrowser && classification.TargetSite != "" && len(checkpoint.CompletedSteps) == 0 {
		task.setStatus("running", "Navigating browser semantically.", time.Now())
		navCmd := command{
			Command:   "browser_dom_action",
			TaskID:    status.TaskID,
			Operation: "navigate",
			URL:       classification.TargetSite,
			Browser:   "default",
		}
		navReply, _, navErr := b.execVisual(ctx, task.deviceID, navCmd)
		if navErr == nil && navReply.OK {
			checkpoint.CompletedSteps = append(checkpoint.CompletedSteps, "browser_dom_action:navigate")
			checkpoint.CurrentWindow = classification.TargetSite
			checkpoint.LastVerifiedState = truncateUTF8(navReply.Message, 120)
			checkpoint.RemainingSteps = removeFirstStep(checkpoint.RemainingSteps, "navigate")
			checkpoint.UpdatedAt = time.Now().UTC()
			task.setCheckpoint(checkpoint, time.Now())
			task.addAction(chatAction{Name: "browser_dom_action", Outcome: "executed", Result: truncateUTF8(navReply.Message, 120)}, time.Now())
			recordedSteps = append(recordedSteps, workflowStep{
				Command:    "browser_dom_action",
				Operation:  "navigate",
				URL:        classification.TargetSite,
				VerifyRule: "page_transition",
			})
		}
	}

	// 3. Run Visual AI loop (AICredits GPT-6.1 Terra when configured; existing Gemini visual loop otherwise).
	var run visualTaskRun
	var terraSteps []workflowStep
	var runErr error
	if useTerra {
		checkpoint.ActiveProvider = providerName
		task.setCheckpoint(checkpoint, time.Now())
		run, terraSteps, runErr = b.runTerraVisualLoop(ctx, task, checkpoint, b.terra)
		recordedSteps = append(recordedSteps, terraSteps...)
	} else {
		checkpoint.ActiveProvider = "gemini"
		task.setCheckpoint(checkpoint, time.Now())
		progress := func(name string) {
			task.setStatus("running", "Executing "+name+".", time.Now())
		}
		execute := func(execCtx context.Context, deviceID string, requested command) (commandReply, bool, error) {
			requested.TaskID = status.TaskID
			requested.Progress = "Executing " + requested.Command + "."
			return b.execVisual(execCtx, deviceID, requested)
		}
		recordInference := func(diagnostic visualInferenceDiagnostic) {
			diagnostic.Provider = "gemini"
			b.logVisualInference(task, diagnostic)
			if b.costLedger != nil && diagnostic.TotalTokens > 0 {
				b.costLedger.RecordUsage(usageRecord{
					Provider:        "gemini",
					Model:           diagnostic.Model,
					Event:           "visual_inference",
					TaskID:          status.TaskID,
					InputTokens:     diagnostic.InputTokens,
					OutputTokens:    diagnostic.OutputTokens,
					ReasoningTokens: diagnostic.ThoughtsTokens,
					LatencyMS:       diagnostic.LatencyMS,
					Outcome:         diagnostic.ToolOutcome,
				})
			}
		}
		run, runErr = b.ai.runVisualTask(
			ctx, status.Objective, task.deviceID, status.TaskID,
			b.aiConfig.maxVisualCalls, b.aiConfig.maxVisualInputTokens,
			b.aiConfig.maxVisualTotalTokens, b.aiConfig.maxVisualRequests,
			execute, progress, task.addAction, recordInference,
		)
	}

	if runErr != nil {
		// Provider fallback is safe before any action is dispatched, OR after a confirmed
		// no-progress/error-cycle stall when budget permits and no action has an unknown outcome.
		hasUnknown := false
		for _, a := range run.actions {
			if a.Outcome == "unknown" {
				hasUnknown = true
				break
			}
		}
		stallEscalation := (errors.Is(runErr, errVisualNoProgress) || errors.Is(runErr, errVisualErrorCycle)) &&
			!hasUnknown &&
			(b.costLedger == nil || b.costLedger.CanSpendVisual(0) == nil)
		if shouldFallbackAzureToTerra(providerName, b.visualAICfg.fallbackProvider, b.visualAICfg.terraEnabled(), len(run.actions) > 0 && !stallEscalation, ctx.Err(), runErr) {
			fallbackCfg := b.visualAICfg
			fallbackCfg.azureEnabled = false
			fallbackCfg.provider = "openai_compatible"
			fallback := newTerraClient(fallbackCfg)
			checkpoint.ActiveProvider = "aicredits"
			checkpoint.UpdatedAt = time.Now().UTC()
			task.setProvider("aicredits", time.Now())
			task.setCheckpoint(checkpoint, time.Now())
			if b.costLedger != nil {
				b.costLedger.RecordUsage(usageRecord{Provider: "azure", Model: b.visualAICfg.azureModel, Event: "provider_fallback", TaskID: status.TaskID, Outcome: "fallback_to_aicredits"})
			}
			fallbackRun, fallbackSteps, fallbackErr := b.runTerraVisualLoop(ctx, task, checkpoint, fallback)
			if fallbackErr == nil {
				run, runErr = fallbackRun, nil
				recordedSteps = append(recordedSteps, fallbackSteps...)
			} else {
				runErr = fallbackErr
			}
		}
	}
	if runErr != nil {
		state := "failed"
		prog := "Task stopped before confirmed completion."
		var provErr *providerError
		switch {
		case errors.Is(runErr, context.Canceled):
			state = "cancelled"
		case errors.Is(runErr, context.DeadlineExceeded):
			state = "timed_out"
			prog = "Task reached its execution deadline."
		case errors.Is(runErr, errVisualAuthorizationLost):
			state = "cancelled"
			prog = "Local Visual Autopilot was disabled."
		case errors.Is(runErr, errVisualBudgetExhausted), errors.Is(runErr, errVisualCreditsExhausted):
			state = "budget_exhausted"
			prog = runErr.Error()
		case errors.Is(runErr, errVisualNoProgress), errors.Is(runErr, errVisualErrorCycle):
			state = "failed"
			prog = sanitizeVisualTaskFailure(runErr)
		case errors.Is(runErr, errVisualRepeatedMalformed):
			state = "failed"
			prog = sanitizeVisualTaskFailure(runErr)
		case errors.Is(runErr, errVisualInputTokenBudget), errors.Is(runErr, errVisualTotalTokenBudget):
			state = "failed"
			prog = sanitizeVisualTaskFailure(runErr)
		case errors.As(runErr, &provErr) && isDeterministicProviderConfigurationError(runErr):
			state = "configuration_error"
			prog = "Visual AI provider configuration was rejected."
		case errors.As(runErr, &provErr):
			state = "provider_unavailable"
			prog = "Visual AI provider is temporarily unavailable."
		case len(checkpoint.CompletedSteps) > 0:
			state = "partially_completed"
			prog = fmt.Sprintf("Completed %d step(s) before stopping: %s", len(checkpoint.CompletedSteps), truncateUTF8(runErr.Error(), 180))
		}
		b.finishVisualTask(task, state, prog, &run, runErr)
		if !task.wasCancelNotified() {
			b.notifyVisualTaskEnd(task, "visual_task_cancel", prog)
		}
		return
	}

	// 4. Save sanitized reusable workflow sequence on verified completion.
	if b.workflows != nil && len(recordedSteps) > 0 {
		if saved, ok := b.workflows.SaveFromRun(status.Objective, checkpoint.CurrentWindow, recordedSteps); ok {
			task.setWorkflowID(saved.ID, time.Now())
		}
	}

	checkpoint.RemainingSteps = nil
	checkpoint.UpdatedAt = time.Now().UTC()
	task.setCheckpoint(checkpoint, time.Now())

	reply := redactSensitiveText(run.reply)
	b.notifyVisualTaskEnd(task, "visual_task_complete", reply)
	task.finish("completed", "Task completed.", reply, "", "completed", run.model, run.usage, b.visualTasks.ttl, time.Now())
	b.logVisualTask(task)
}

func shouldFallbackAzureToTerra(provider, configuredFallback string, terraConfigured, actionDispatched bool, contextErr, inferenceErr error) bool {
	return provider == "azure" && configuredFallback == "aicredits" && terraConfigured && !actionDispatched && contextErr == nil && !isDeterministicProviderConfigurationError(inferenceErr)
}

func initialRemainingSteps(c taskClassification) []string {
	switch c.Kind {
	case taskKindComplexBrowser:
		steps := []string{"navigate", "verify_page_ready"}
		if c.ProfileName != "" {
			steps = append(steps, "select_profile")
		}
		steps = append(steps, "verify_completion")
		return steps
	default:
		return []string{"inspect_state", "execute_actions", "verify_completion"}
	}
}

func visualActionSignature(requested command, _ string) string {
	// Intentionally capture-ID-independent so a new screenshot never bypasses loop detection.
	return semanticVisualActionKey(requested)
}

func removeFirstStep(steps []string, match string) []string {
	out := make([]string, 0, len(steps))
	removed := false
	for _, s := range steps {
		if !removed && strings.Contains(strings.ToLower(s), strings.ToLower(match)) {
			removed = true
			continue
		}
		out = append(out, s)
	}
	return out
}

func (b *bridge) replayWorkflowWithRevalidation(
	ctx context.Context,
	task *visualTask,
	wf *savedWorkflow,
	checkpoint *taskCheckpoint,
) bool {
	taskID := task.snapshot().TaskID
	for idx, step := range wf.Steps {
		if err := ctx.Err(); err != nil {
			return false
		}
		if err := task.waitIfPaused(ctx); err != nil {
			return false
		}
		// Revalidate selector/window state before executing remembered UI interaction.
		if step.Command == "visual_action" && step.Action == "activate_accessible_control" {
			listReply, _, err := b.execVisual(ctx, task.deviceID, command{
				Command: "list_accessible_elements", TaskID: taskID, Progress: "Revalidating UI selector.",
			})
			if err != nil || !listReply.OK {
				return false
			}
			elements := compactAccessibleElements(listReply.Data)
			found := false
			for _, el := range elements {
				if strings.EqualFold(el.Name, step.SelectorName) &&
					(step.ControlType == "" || strings.EqualFold(el.ControlType, step.ControlType)) {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		if step.Command == "browser_dom_action" && (step.Operation == "select_profile" || step.Operation == "click_element") && step.SelectorName != "" {
			findReply, _, err := b.execVisual(ctx, task.deviceID, command{
				Command: "browser_dom_action", TaskID: taskID, Operation: "find_elements",
			})
			if err != nil || !findReply.OK {
				return false
			}
			if len(findReply.Data) > 0 && !strings.Contains(strings.ToLower(string(findReply.Data)), strings.ToLower(step.SelectorName)) {
				return false
			}
		}

		cmd := command{
			Command:     step.Command,
			TaskID:      taskID,
			Action:      step.Action,
			App:         step.App,
			Operation:   step.Operation,
			Target:      step.Target,
			URL:         step.URL,
			WindowTitle: step.Target,
			ElementName: step.SelectorName,
			ControlType: step.ControlType,
			Progress:    fmt.Sprintf("Replaying verified step %d/%d.", idx+1, len(wf.Steps)),
		}
		reply, _, err := b.execVisual(ctx, task.deviceID, cmd)
		if err != nil || !reply.OK {
			return false
		}
		label := step.Command
		if step.Operation != "" {
			label += ":" + step.Operation
		} else if step.Action != "" {
			label += ":" + step.Action
		}
		checkpoint.CompletedSteps = append(checkpoint.CompletedSteps, label)
		if step.Target != "" {
			checkpoint.CurrentWindow = step.Target
		}
		checkpoint.LastVerifiedState = truncateUTF8(reply.Message, 120)
		checkpoint.UpdatedAt = time.Now().UTC()
		task.setCheckpoint(checkpoint, time.Now())
		task.addAction(chatAction{
			Name:    step.Command,
			Outcome: "executed",
			Result:  "Revalidated workflow step: " + truncateUTF8(reply.Message, 120),
		}, time.Now())
	}
	return len(wf.Steps) > 0
}

func (b *bridge) runTerraVisualLoop(
	ctx context.Context,
	task *visualTask,
	checkpoint *taskCheckpoint,
	client *terraClient,
) (visualTaskRun, []workflowStep, error) {
	status := task.snapshot()
	providerName := "aicredits"
	if client.cfg.azureConfigured() {
		providerName = "azure"
	}
	run := visualTaskRun{actions: []chatAction{}, model: client.cfg.model}
	var recordedSteps []workflowStep
	failedCounts := make(map[string]int)

	instructions := visualSystemInstruction
	switch checkpoint.ExecutionMode {
	case "visual_only":
		instructions += " Pure visual mode: use screenshot coordinates only; verify state transitions on each refreshed screenshot. Never repeat the same click without progress."
	case "semantic":
		instructions += " Semantic mode: use the provided Accessibility inventory (observation_id and element_id). Prefer activate_accessible_sequence to execute ordered multi-control subgoals locally in one call, or activate_accessible_control with both observation_id and element_id. Always use IDs from the latest observation. Verify displayed state before finishing."
	default:
		instructions += " Prefer browser_dom_action, calculator_action, activate_accessible_sequence, and activate_accessible_control with observation_id+element_id before pixel coordinates. Do not repeat completed or failed actions."
	}
	checkpointJSON, _ := json.Marshal(checkpoint)
	input := []any{map[string]any{
		"role": "user",
		"content": []any{map[string]any{
			"type": "input_text",
			"text": "Objective: " + status.Objective + "\nCheckpoint: " + string(checkpointJSON),
		}},
	}}

	prevResponseID := ""
	const maxStatelessTerraContextBytes = 6 * 1024 * 1024
	const maxStatelessRecentTurns = 4
	lastFrameHash := ""
	unchangedFrames := 0
	var latestScreenshot *visualScreenshotDiagnostic
	var latestAccessible *accessibleObservationState
	lastScreenshotWindowTitle := checkpoint.CurrentWindow
	machine := &visualExecutionMachine{}
	verificationStartedAt := time.Time{}
	initialTarget := strings.TrimSpace(checkpoint.CurrentWindow)
	needsFreshObservation := initialTarget != "" && !strings.Contains(initialTarget, "://") && checkpoint.ExecutionMode != "semantic"
	coordinateAttempts := make(map[string]int)
	malformedCounts := make(map[string]int)
	consecutiveMalformed := 0
	displayW, displayH := 1280, 720
	taskSpentINR := 0.0
	toolCalls := 0
	unrecoveredFailure := false
	pendingCoordinateRecovery := false
	maxCalls := b.aiConfig.maxVisualCalls
	maxReqs := b.aiConfig.maxVisualRequests
	budget := visualTokenBudget{
		maxInputTokens: b.aiConfig.maxVisualInputTokens,
		maxTotalTokens: b.aiConfig.maxVisualTotalTokens,
		maxRequests:    maxReqs,
	}
	progressTracker := newVisualProgressTracker()
	recoveryPlanned := false
	var planTracker *planExecutionTracker
	if status.Plan != nil {
		planTracker = newPlanExecutionTracker(*status.Plan)
	}
	deniedTools := visualToolAllowlist(status.Objective, checkpoint.ExecutionMode)
	activeTools := filterTerraVisualTools(terraVisualFunctionTools(), deniedTools)

	execute := func(execCtx context.Context, deviceID string, requested command) (commandReply, bool, error) {
		requested.TaskID = status.TaskID
		requested.Progress = "Executing " + requested.Command + "."
		return b.execVisual(execCtx, deviceID, requested)
	}

	// Automatic semantic bootstrap: resolve/focus target window and collect accessibility inventory
	// BEFORE the first inference call so the model never has to guess element IDs.
	if checkpoint.ExecutionMode == "semantic" {
		if err := b.bootstrapSemanticObservation(ctx, task, checkpoint, planTracker, &run, &latestAccessible, execute); err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) || errors.Is(err, errVisualAuthorizationLost) {
				return run, recordedSteps, err
			}
			// Non-fatal bootstrap errors leave latestAccessible nil; record warning for Turn 1.
			input = append(input, map[string]any{"role": "user", "content": []any{map[string]any{
				"type": "input_text", "text": "Accessibility bootstrap warning: " + truncateUTF8(redactSensitiveText(err.Error()), 240),
			}}})
		}
		if latestAccessible != nil {
			input = append(input, formatAccessibilityInventoryMessage(latestAccessible))
			input = compactTerraInput(input, maxStatelessRecentTurns)
		}
	}

	for reqIdx := 0; reqIdx < maxReqs; reqIdx++ {
		if err := task.waitIfPaused(ctx); err != nil {
			return run, recordedSteps, err
		}
		if needsFreshObservation {
			machine.transition(visualStateObservation, "", machine.FrameID, "", "fresh target frame", "")
			previous := latestScreenshot
			if previous == nil && lastScreenshotWindowTitle != "" {
				previous = &visualScreenshotDiagnostic{WindowTitle: lastScreenshotWindowTitle}
			}
			fresh, image, observeErr := acquireFreshVisualObservation(ctx, task.deviceID, status.TaskID, execute, previous)
			if observeErr != nil {
				return run, recordedSteps, fmt.Errorf("post-action observation failed: %w", observeErr)
			}
			var frame struct {
				InlineData struct {
					MimeType string `json:"mimeType"`
					Data     string `json:"data"`
				} `json:"inlineData"`
			}
			if len(image.Parts) == 0 || json.Unmarshal(image.Parts[0], &frame) != nil || frame.InlineData.Data == "" {
				return run, recordedSteps, errors.New("post-action observation returned no image")
			}
			sum := sha256.Sum256([]byte(frame.InlineData.Data))
			frameHash := hex.EncodeToString(sum[:12])
			lastFrameHash = frameHash
			progressed, progressWarn, fatalProgress := progressTracker.RecordObservation(frameHash, fresh.WindowTitle)
			if fatalProgress != nil {
				return run, recordedSteps, fatalProgress
			}
			if progressed && planTracker != nil {
				if planTracker.MarkPostconditionVerified("observation_fresh") || planTracker.MarkPostconditionVerified("ui_state_progressed") {
					task.setPlan(planTracker.Plan(), time.Now())
					if active := planTracker.ActiveStep(); active != nil && len(active.Postconditions) > 0 {
						checkpoint.ExpectedPostcondition = active.Postconditions[0]
					}
				}
			}
			latestScreenshot = fresh
			lastScreenshotWindowTitle = fresh.WindowTitle
			machine.transition(visualStatePlanning, "", fresh.CaptureID, "observed", "plan from current frame", "")
			displayW, displayH = fresh.ImageWidth, fresh.ImageHeight
			imageURL := "data:" + frame.InlineData.MimeType + ";base64," + frame.InlineData.Data
			obsText := visualObservationInstructions(fresh)
			if progressWarn != "" {
				obsText += "\nWARNING: " + progressWarn
			}
			input = append(input, map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "input_text", "text": obsText},
				map[string]any{"type": "input_image", "image_url": imageURL},
			}})
			input = compactTerraInput(input, maxStatelessRecentTurns)
			needsFreshObservation = false
		}
		if providerName == "aicredits" && b.costLedger != nil {
			if err := b.costLedger.CanSpendVisual(taskSpentINR); err != nil {
				return run, recordedSteps, err
			}
		}
		if !verificationStartedAt.IsZero() {
			task.recordPhaseTiming("verification_and_replanning", time.Since(verificationStartedAt).Milliseconds())
			verificationStartedAt = time.Time{}
		}

		// Estimate token breakdown and enforce configured per-task input/total ceilings BEFORE inference.
		breakdown, attachedCount := estimateTerraInputBreakdown(instructions, activeTools, input, latestScreenshot)
		if reserveErr := budget.reserve(breakdown.TotalEstimatedTokens, maxGeminiOutputTokens); reserveErr != nil {
			return run, recordedSteps, reserveErr
		}

		reqStarted := time.Now()
		machine.transition(visualStatePlanning, "", machine.FrameID, "", "select one next action", "")
		res, err := client.createResponse(ctx, instructions, input, prevResponseID, maxGeminiOutputTokens, displayW, displayH, deniedTools)
		latencyMS := time.Since(reqStarted).Milliseconds()
		if err != nil {
			if errors.Is(err, errVisualCreditsExhausted) && b.costLedger != nil {
				b.costLedger.MarkCreditsExhausted(true)
			}
			if b.costLedger != nil {
				b.costLedger.RecordUsage(usageRecord{
					Provider:  providerName,
					Model:     client.cfg.model,
					Event:     "visual_inference",
					TaskID:    status.TaskID,
					RequestID: res.RequestID,
					LatencyMS: latencyMS,
					Outcome:   "failed",
				})
			}
			bd := breakdown
			diagnostic := visualInferenceDiagnostic{
				Provider: providerName, Model: client.cfg.model, LatencyMS: latencyMS, TaskID: status.TaskID,
				ProviderRequestID: res.RequestID, InferenceTurn: reqIdx + 1, RetryCount: res.RetryCount,
				EstimatedInputTokens: breakdown.TotalEstimatedTokens, TokenBreakdown: &bd,
				AttachedScreenshots: attachedCount,
				ErrorStage:          "request", FailureReason: sanitizeVisualInferenceFailure(err),
			}
			var providerErr *providerError
			if errors.As(err, &providerErr) {
				diagnostic.ProviderHTTPStatus = providerErr.status
				diagnostic.ProviderErrorCode = providerErr.code
				if providerErr.stage != "" {
					diagnostic.ErrorStage = providerErr.stage
				}
				if providerErr.cause != nil {
					diagnostic.FailureReason = truncateUTF8(redactSensitiveText(strings.Join(strings.Fields(providerErr.cause.Error()), " ")), 300)
				}
			}
			b.logVisualInference(task, diagnostic)
			return run, recordedSteps, err
		}

		if res.ResponseID != "" {
			prevResponseID = res.ResponseID
		}
		budget.reconcile(breakdown.TotalEstimatedTokens, tokenUsage{
			PromptTokens:    res.Usage.InputTokens,
			CandidateTokens: res.Usage.OutputTokens,
			TotalTokens:     res.Usage.TotalTokens,
			ThoughtsTokens:  res.Usage.ReasoningTokens,
		})
		run.usage.PromptTokens += res.Usage.InputTokens
		run.usage.CandidateTokens += res.Usage.OutputTokens
		run.usage.TotalTokens += res.Usage.TotalTokens
		run.usage.ThoughtsTokens += res.Usage.ReasoningTokens

		bd := breakdown
		b.logVisualInference(task, visualInferenceDiagnostic{
			Provider: providerName, Model: client.cfg.model, LatencyMS: latencyMS, TaskID: status.TaskID,
			ProviderRequestID: res.RequestID, InferenceTurn: reqIdx + 1, RetryCount: res.RetryCount,
			InputTokens: res.Usage.InputTokens, EstimatedInputTokens: breakdown.TotalEstimatedTokens,
			OutputTokens: res.Usage.OutputTokens, ThoughtsTokens: res.Usage.ReasoningTokens,
			TotalTokens: res.Usage.TotalTokens, TokenBreakdown: &bd,
			AttachedScreenshots: attachedCount,
			ScreenshotWidth:     displayW, ScreenshotHeight: displayH,
			ToolOutcome: "ok",
		})
		if budgetErr := budget.exceeded(); budgetErr != nil {
			return run, recordedSteps, budgetErr
		}

		callCost := 0.0
		if providerName == "aicredits" && res.HeaderCost != nil {
			callCost = *res.HeaderCost
		} else if providerName == "aicredits" && b.costLedger != nil {
			callCost = b.costLedger.EstimateINR(res.Usage.InputTokens, res.Usage.CachedInputTokens, res.Usage.OutputTokens)
		}
		if providerName == "aicredits" {
			taskSpentINR += callCost
			task.addCostINR(callCost, time.Now())
		}

		if b.costLedger != nil {
			b.costLedger.RecordUsage(usageRecord{
				Provider:          providerName,
				Model:             client.cfg.model,
				Event:             "visual_inference",
				TaskID:            status.TaskID,
				RequestID:         res.RequestID,
				InputTokens:       res.Usage.InputTokens,
				CachedInputTokens: res.Usage.CachedInputTokens,
				OutputTokens:      res.Usage.OutputTokens,
				ReasoningTokens:   res.Usage.ReasoningTokens,
				CostINR:           callCost,
				LatencyMS:         latencyMS,
				Outcome:           "ok",
			})
		}

		if len(res.Calls) == 0 {
			if pendingCoordinateRecovery {
				return run, recordedSteps, errors.New("visual task did not recover from the rejected coordinate prediction")
			}
			if unrecoveredFailure {
				return run, recordedSteps, errors.New("Terra could not verify completion after a failed or rejected action")
			}
			reply := redactSensitiveText(strings.TrimSpace(res.Text))
			if reply == "" {
				return run, recordedSteps, errors.New("Terra did not return a user-visible summary")
			}
			if planTracker != nil {
				planTracker.MarkPostconditionVerified("completion_verified")
				task.setPlan(planTracker.Plan(), time.Now())
			}
			run.reply = reply
			machine.transition(visualStateComplete, "", machine.FrameID, "completed", "", reply)
			return run, recordedSteps, nil
		}
		if b.visualAICfg.storeResponses && res.ResponseID == "" {
			return run, recordedSteps, errors.New("stored Terra response did not include an id for continuation")
		}
		if !b.visualAICfg.storeResponses && !terraResponseHasMatchingCallItems(res) {
			return run, recordedSteps, errors.New("stateless Terra response omitted an assistant function call item")
		}

		// Stateless Responses requests replay the assistant's exact output items (including
		// reasoning and function_call items), followed by one matching result per call.
		nextInput := make([]any, 0, len(input)+len(res.OutputItems)+len(res.Calls))
		if b.visualAICfg.storeResponses {
			nextInput = make([]any, 0, len(res.Calls))
		} else {
			for _, item := range input {
				nextInput = append(nextInput, item)
			}
			for _, item := range res.OutputItems {
				nextInput = append(nextInput, json.RawMessage(append([]byte(nil), item...)))
			}
		}

		batchLimit := len(res.Calls)
		if batchLimit > maxTerraActionsPerTurn {
			batchLimit = maxTerraActionsPerTurn
		}

		processed := 0
		for i := 0; i < batchLimit; i++ {
			tc := res.Calls[i]
			processed = i + 1
			toolCalls++
			run.usage.ToolCallCount = toolCalls
			if toolCalls > maxCalls {
				return run, recordedSteps, errVisualModelRequestBudget
			}

			if tc.Type == "function_call" && tc.Name == "activate_accessible_sequence" {
				seqOut, seqErr := b.executeAccessibleSequence(
					ctx, task, checkpoint, planTracker, progressTracker, &run, &recordedSteps,
					&latestAccessible, tc, execute,
				)
				if seqErr != nil {
					if errors.Is(seqErr, errVisualRepeatedMalformed) || errors.Is(seqErr, errVisualNoProgress) ||
						errors.Is(seqErr, errVisualErrorCycle) || errors.Is(seqErr, context.Canceled) ||
						errors.Is(seqErr, context.DeadlineExceeded) || errors.Is(seqErr, errVisualAuthorizationLost) {
						return run, recordedSteps, seqErr
					}
					if strings.Contains(strings.ToLower(seqErr.Error()), "unknown") {
						return run, recordedSteps, seqErr
					}
				}
				if okVal, _ := seqOut["ok"].(bool); okVal {
					consecutiveMalformed = 0
					unrecoveredFailure = false
				} else {
					unrecoveredFailure = true
					if seqOut["error_code"] == "invalid_element_arguments" {
						sig := tc.Name + ":" + strings.TrimSpace(string(tc.Args)) + ":" + stringResult(seqOut["error"])
						malformedCounts[sig]++
						consecutiveMalformed++
						if malformedCounts[sig] >= 2 || consecutiveMalformed >= 3 {
							return run, recordedSteps, errVisualRepeatedMalformed
						}
					}
				}
				nextInput = append(nextInput, formatTerraToolOutput(tc, seqOut, nil))
				if latestAccessible != nil {
					nextInput = append(nextInput, formatAccessibilityInventoryMessage(latestAccessible))
				}
				break
			}

			var requested command
			var isWait bool
			var valErr error
			if tc.Type == "computer_call" {
				requested, isWait, valErr = translateComputerCall(tc.Action, status.TaskID)
			} else if tc.Name == "browser_dom_action" || tc.Name == "calculator_action" {
				argsMap := make(map[string]json.RawMessage)
				if len(tc.Args) > 0 {
					if decodeErr := json.Unmarshal(tc.Args, &argsMap); decodeErr != nil {
						valErr = errors.New("tool arguments must be a JSON object")
					}
				}
				if valErr == nil && client.cfg.azureConfigured() {
					argsMap, valErr = normalizeAzureFunctionArguments(tc.Name, argsMap)
				}
				if valErr == nil {
					requested, _, valErr = commandForFunction(geminiFunctionCall{ID: tc.CallID, Name: tc.Name, Args: argsMap})
				}
				requested.TaskID = status.TaskID
			} else {
				argsMap := make(map[string]json.RawMessage)
				if len(tc.Args) > 0 {
					if decodeErr := json.Unmarshal(tc.Args, &argsMap); decodeErr != nil {
						valErr = errors.New("tool arguments must be a JSON object")
					}
				}
				if valErr == nil && client.cfg.azureConfigured() {
					argsMap, valErr = normalizeAzureFunctionArguments(tc.Name, argsMap)
				}
				if valErr == nil {
					requested, valErr = visualCommandForFunction(geminiFunctionCall{ID: tc.CallID, Name: tc.Name, Args: argsMap}, status.TaskID)
				}
			}

			if isWait {
				task.setStatus("waiting_for_application", "Waiting for interface transition.", time.Now())
				checkpoint.RecoveryAttempts++
				task.setCheckpoint(checkpoint, time.Now())
				select {
				case <-time.After(400 * time.Millisecond):
				case <-ctx.Done():
					return run, recordedSteps, ctx.Err()
				}
				nextInput = append(nextInput, map[string]any{
					"type":    "computer_call_output",
					"call_id": tc.CallID,
					"output":  map[string]any{"type": "input_text", "text": "waited 400ms"},
				})
				break
			}

			if valErr != nil {
				unrecoveredFailure = true
				sig := tc.Name + ":" + strings.TrimSpace(string(tc.Args)) + ":" + valErr.Error()
				malformedCounts[sig]++
				consecutiveMalformed++
				act := chatAction{Name: tc.Name, Outcome: "rejected", Result: valErr.Error()}
				run.actions = append(run.actions, act)
				task.addAction(act, time.Now())
				if malformedCounts[sig] >= 2 || consecutiveMalformed >= 3 {
					return run, recordedSteps, errVisualRepeatedMalformed
				}
				errPayload := map[string]any{"ok": false, "error": valErr.Error(), "recoverable": true}
				if tc.Name == "activate_accessible_control" || tc.Name == "activate_accessible_sequence" {
					errPayload["error_code"] = "invalid_element_arguments"
					if latestAccessible == nil && checkpoint.ExecutionMode != "visual_only" {
						_, _ = b.refreshAccessibleInventory(ctx, task, checkpoint, planTracker, &run, &latestAccessible, execute)
					}
					if latestAccessible != nil {
						errPayload["observation_id"] = latestAccessible.ObservationID
						errPayload["valid_elements"] = compactSemanticInventoryPayload(latestAccessible)
					}
				}
				nextInput = append(nextInput, formatTerraToolOutput(tc, errPayload, nil))
				break
			}

			// Prevent repeatedly retrying identical failed actions.
			captureID := ""
			if latestScreenshot != nil {
				captureID = latestScreenshot.CaptureID
			}
			actionSig := visualActionSignature(requested, captureID)
			if failedCounts[actionSig] >= 1 && requested.Command != "capture_screen" {
				act := chatAction{Name: requested.Command, Outcome: "rejected", Result: "Blocked repeat of previously failed action."}
				run.actions = append(run.actions, act)
				task.addAction(act, time.Now())
				return run, recordedSteps, errors.New("stopped to avoid repeating failed action: " + actionSig)
			}

			task.setStatus("running", "Executing "+requested.Command+".", time.Now())
			gCall := geminiFunctionCall{ID: tc.CallID, Name: requested.Command}
			if requested.Command == "capture_screen" {
				machine.transition(visualStateWindowResolution, tc.CallID, captureID, "pending", "resolve selected target", "")
				machine.transition(visualStateObservation, tc.CallID, captureID, "pending", "current screenshot", "")
			} else {
				if requested.Command == "launch_visual_app" || requested.Command == "list_windows" || requested.Action == "focus_window" {
					machine.transition(visualStateWindowResolution, tc.CallID, captureID, "pending", "resolve selected target", "")
				}
				machine.transition(visualStateActionDispatch, tc.CallID, captureID, "pending", requested.Action, "")
			}
			executionStarted := time.Now()
			outcome, image, execErr := executeVisualFunctionCallObserved(ctx, task.deviceID, gCall, requested, latestScreenshot, execute)
			outcome.durationMS = time.Since(executionStarted).Milliseconds()
			if requested.Command == "capture_screen" && outcome.action.OK != nil && *outcome.action.OK {
				if observed, ok := outcome.result["capture_id"].(string); ok {
					captureID = observed
				}
				machine.transition(visualStatePlanning, tc.CallID, captureID, "observed", "plan from current frame", "")
			} else if outcome.action.OK != nil && *outcome.action.OK {
				machine.transition(visualStateVerification, tc.CallID, captureID, outcome.action.Outcome, "verify visible state after action", outcome.action.Result)
			} else {
				machine.transition(visualStateRecovery, tc.CallID, captureID, outcome.action.Outcome, "recover from tool result", "")
			}
			run.actions = append(run.actions, outcome.action)
			task.addAction(outcome.action, time.Now())
			if isRecoverablePointerObservationFailure(outcome) {
				pendingCoordinateRecovery = true
				captureID, _ = outcome.result["capture_id"].(string)
				if outcome.result["error_code"] == "stale_observation" {
					needsFreshObservation = true
				}
				failedCounts[actionSig]++
				coordinateAttempts[captureID]++
				outcome.result["recovery_attempt"] = coordinateAttempts[captureID]
				diagnostic := visualToolDiagnostic(client.cfg.model, requested, outcome, latestScreenshot)
				diagnostic.Provider = providerName
				diagnostic.TaskID = status.TaskID
				b.logVisualInference(task, diagnostic)
				checkpoint.FailedActions = append(checkpoint.FailedActions, actionSig)
				checkpoint.RecoveryAttempts = coordinateAttempts[captureID]
				checkpoint.UpdatedAt = time.Now().UTC()
				task.setCheckpoint(checkpoint, time.Now())
				if coordinateAttempts[captureID] > 3 {
					return run, recordedSteps, errors.New("coordinate prediction recovery limit reached after two corrections")
				}
				nextInput = append(nextInput, formatTerraToolOutput(tc, outcome.result, nil))
				break
			}
			if isPointerVisualAction(requested.Action) {
				diagnostic := visualToolDiagnostic(client.cfg.model, requested, outcome, latestScreenshot)
				diagnostic.Provider = providerName
				diagnostic.TaskID = status.TaskID
				b.logVisualInference(task, diagnostic)
			} else if requested.Command == "capture_screen" && outcome.action.OK != nil && *outcome.action.OK {
				diagnostic := visualToolDiagnostic(client.cfg.model, requested, outcome, screenshotDiagnostic(outcome.result))
				diagnostic.Provider = providerName
				diagnostic.TaskID = status.TaskID
				b.logVisualInference(task, diagnostic)
			}
			if visualCommandMutatesDesktop(requested) {
				latestScreenshot = nil
				latestAccessible = nil
			}
			if isPointerVisualAction(requested.Action) && outcome.action.OK != nil && *outcome.action.OK {
				pendingCoordinateRecovery = false
				needsFreshObservation = true
				verificationStartedAt = time.Now()
			}

			if execErr != nil {
				// Recover from transient window loading/focus delays up to maxRecoveryAttempts.
				if errors.Is(execErr, errVisualForeground) && checkpoint.RecoveryAttempts < maxRecoveryAttempts {
					checkpoint.RecoveryAttempts++
					task.setStatus("waiting_for_application", "Waiting for application window to become ready.", time.Now())
					task.setCheckpoint(checkpoint, time.Now())
					backoff := time.Duration(checkpoint.RecoveryAttempts*250) * time.Millisecond
					select {
					case <-time.After(backoff):
					case <-ctx.Done():
						return run, recordedSteps, ctx.Err()
					}
					nextInput = append(nextInput, formatTerraToolOutput(tc, map[string]any{"ok": false, "error": "window_not_ready", "note": "waited briefly; retry inspect or focus"}, nil))
					break
				}
				return run, recordedSteps, execErr
			}

			if outcome.action.OK != nil && !*outcome.action.OK {
				unrecoveredFailure = true
				failedCounts[actionSig]++
				checkpoint.FailedActions = append(checkpoint.FailedActions, actionSig)
				checkpoint.UpdatedAt = time.Now().UTC()
				task.setCheckpoint(checkpoint, time.Now())
				if outcome.result["error_code"] == "stale_observation" && checkpoint.ExecutionMode == "semantic" {
					if refreshed, refErr := b.refreshAccessibleInventory(ctx, task, checkpoint, planTracker, &run, &latestAccessible, execute); refErr == nil && refreshed != nil {
						outcome.result["observation_id"] = refreshed.ObservationID
						outcome.result["valid_elements"] = compactSemanticInventoryPayload(refreshed)
					}
				}
				nextInput = append(nextInput, formatTerraToolOutput(tc, outcome.result, nil))
				break // Stop multi-action batch on first failure.
			}

			if outcome.action.OK != nil && *outcome.action.OK {
				consecutiveMalformed = 0
				unrecoveredFailure = false
				// Capture refreshed accessibility state when returned by list_accessible_elements or activate_accessible_control.
				if obsID := stringResult(outcome.result["observation_id"]); obsID != "" {
					if elems, ok := outcome.result["elements"].([]visualAccessibleElement); ok {
						latestAccessible = &accessibleObservationState{
							ObservationID: obsID,
							WindowTitle:   firstNonEmpty(checkpoint.CurrentWindow, checkpoint.TargetWindow),
							Elements:      elems,
							CollectedAt:   time.Now().UTC(),
						}
						if planTracker != nil && planTracker.MarkPostconditionVerified("accessibility_inventory_fresh") {
							task.setPlan(planTracker.Plan(), time.Now())
						}
					}
				}
				// Pointer clicks are NOT marked complete until post-action observation verifies change.
				hitControl := stringResult(outcome.result["hit_control_name"])
				if isPointerVisualAction(requested.Action) {
					if warn, fatal := progressTracker.RecordDispatch(requested, hitControl, lastFrameHash); fatal != nil {
						if planTracker != nil {
							planTracker.MarkRecoveryRequired(fatal.Error())
							task.setPlan(planTracker.Plan(), time.Now())
						}
						return run, recordedSteps, fatal
					} else if warn != "" {
						outcome.result["progress_warning"] = warn
						if !recoveryPlanned && b.ai != nil && strings.TrimSpace(b.ai.apiKey) != "" {
							recoveryPlanned = true
							if guidance, recModel, recUsage, recErr := b.ai.planRecovery(ctx, status.Objective, checkpoint, warn); recErr == nil && guidance != "" {
								outcome.result["recovery_guidance"] = guidance
								if b.costLedger != nil && recUsage.TotalTokens > 0 {
									b.costLedger.RecordUsage(usageRecord{
										Provider: "gemini", Model: recModel, Event: "recovery_planning", TaskID: status.TaskID,
										InputTokens: recUsage.PromptTokens, OutputTokens: recUsage.CandidateTokens,
										ReasoningTokens: recUsage.ThoughtsTokens, Outcome: "planned",
									})
								}
							}
						}
					}
					if requested.WindowTitle != "" {
						checkpoint.CurrentWindow = requested.WindowTitle
					}
					checkpoint.LastVerifiedState = truncateUTF8("Dispatched (awaiting post-action verification): "+outcome.action.Result, 120)
					checkpoint.UpdatedAt = time.Now().UTC()
					task.setCheckpoint(checkpoint, time.Now())
				} else {
					stateDigest := outcome.action.Result
					if elems, ok := outcome.result["elements"].([]visualAccessibleElement); ok && len(elems) > 0 {
						var sb strings.Builder
						for _, el := range elems {
							if el.ControlType == "ControlType.Text" || el.Value != "" {
								sb.WriteString(el.Name)
								sb.WriteString(el.Value)
							}
						}
						if sb.Len() > 0 {
							stateDigest += "|" + sb.String()
						}
					}
					if requested.Command == "visual_action" && requested.Action == "activate_accessible_control" {
						if warn, fatal := progressTracker.RecordDispatch(requested, firstNonEmpty(requested.ElementName, requested.ElementID), lastFrameHash); fatal != nil {
							return run, recordedSteps, fatal
						} else if warn != "" {
							outcome.result["progress_warning"] = warn
						}
						if _, warn, fatal := progressTracker.RecordObservation("", stateDigest); fatal != nil {
							return run, recordedSteps, fatal
						} else if warn != "" {
							outcome.result["progress_warning"] = warn
						}
					}
					if requested.Command == "visual_action" && requested.Action == "focus_window" && planTracker != nil {
						if planTracker.MarkPostconditionVerified("window_foreground") {
							task.setPlan(planTracker.Plan(), time.Now())
						}
					}
					if requested.Command == "list_accessible_elements" && planTracker != nil {
						if planTracker.MarkPostconditionVerified("observation_fresh") {
							task.setPlan(planTracker.Plan(), time.Now())
						}
					}
					stepTag := requested.Command
					if requested.Operation != "" {
						stepTag += ":" + requested.Operation
					} else if requested.Action != "" {
						stepTag += ":" + requested.Action
					}
					checkpoint.CompletedSteps = append(checkpoint.CompletedSteps, stepTag)
					if requested.WindowTitle != "" {
						checkpoint.CurrentWindow = requested.WindowTitle
					}
					checkpoint.LastVerifiedState = truncateUTF8(outcome.action.Result, 120)
					if planTracker != nil {
						if active := planTracker.ActiveStep(); active != nil && len(active.Postconditions) > 0 {
							checkpoint.ExpectedPostcondition = active.Postconditions[0]
							checkpoint.NextGoal = active.Goal
						}
					}
					checkpoint.UpdatedAt = time.Now().UTC()
					task.setCheckpoint(checkpoint, time.Now())
					recordedSteps = append(recordedSteps, workflowStep{
						Command:      requested.Command,
						Operation:    requested.Operation,
						Action:       requested.Action,
						App:          requested.App,
						Target:       firstNonEmpty(requested.Target, requested.WindowTitle),
						SelectorName: requested.ElementName,
						ControlType:  requested.ControlType,
						URL:          requested.URL,
						VerifyRule:   "verified_transition",
					})
				}
			}

			var imageDataURL string
			if image != nil && len(image.Parts) > 0 {
				if w, ok := outcome.result["image_width"].(int); ok && w > 0 {
					displayW = w
				}
				if h, ok := outcome.result["image_height"].(int); ok && h > 0 {
					displayH = h
				}
				var imgPart struct {
					InlineData struct {
						MimeType string `json:"mimeType"`
						Data     string `json:"data"`
					} `json:"inlineData"`
				}
				if json.Unmarshal(image.Parts[0], &imgPart) == nil && imgPart.InlineData.Data != "" {
					latestScreenshot = screenshotDiagnostic(outcome.result)
					lastScreenshotWindowTitle = latestScreenshot.WindowTitle
					sum := sha256.Sum256([]byte(imgPart.InlineData.Data))
					hash := hex.EncodeToString(sum[:])
					unchanged := hash == lastFrameHash
					if unchanged {
						unchangedFrames++
						outcome.result["note"] = "screenshot unchanged from previous observation; existing frame retained"
					} else {
						lastFrameHash = hash
						unchangedFrames = 0
					}
					if !unchanged {
						imageDataURL = "data:" + imgPart.InlineData.MimeType + ";base64," + imgPart.InlineData.Data
					}
					progressed, progressWarn, fatalProgress := progressTracker.RecordObservation(hash, latestScreenshot.WindowTitle)
					if fatalProgress != nil {
						return run, recordedSteps, fatalProgress
					}
					if progressWarn != "" {
						outcome.result["progress_warning"] = progressWarn
					}
					if progressed && planTracker != nil {
						if planTracker.MarkPostconditionVerified("observation_fresh") || planTracker.MarkPostconditionVerified("ui_state_progressed") {
							task.setPlan(planTracker.Plan(), time.Now())
						}
					}
				}
			}

			if tc.Type == "computer_call" && imageDataURL != "" {
				nextInput = append(nextInput, map[string]any{
					"type":    "computer_call_output",
					"call_id": tc.CallID,
					"output": map[string]any{
						"type":      "input_image",
						"image_url": imageDataURL,
					},
				})
				nextInput = append(nextInput, map[string]any{"role": "user", "content": []any{map[string]any{"type": "input_text", "text": visualObservationInstructions(latestScreenshot)}}})
			} else {
				var imgPtr *string
				if imageDataURL != "" {
					imgPtr = &imageDataURL
				}
				nextInput = append(nextInput, formatTerraToolOutput(tc, outcome.result, imgPtr))
			}

			// In semantic mode, ensure the model always has a fresh, currently valid accessibility inventory
			// after focus/launch or any mutating action that did not return refreshed elements.
			if checkpoint.ExecutionMode == "semantic" &&
				(requested.Command == "launch_visual_app" || requested.Action == "focus_window" ||
					(visualCommandMutatesDesktop(requested) && latestAccessible == nil)) {
				if refreshed, refErr := b.refreshAccessibleInventory(ctx, task, checkpoint, planTracker, &run, &latestAccessible, execute); refErr == nil && refreshed != nil {
					nextInput = append(nextInput, formatAccessibilityInventoryMessage(refreshed))
				}
			} else if checkpoint.ExecutionMode == "semantic" &&
				requested.Command == "visual_action" && requested.Action == "activate_accessible_control" &&
				latestAccessible != nil {
				nextInput = append(nextInput, formatAccessibilityInventoryMessage(latestAccessible))
			}

			// Stop batch after a fresh screenshot so the model observes the updated frame.
			if imageDataURL != "" || (isPointerVisualAction(requested.Action) && outcome.action.OK != nil && *outcome.action.OK) {
				break
			}
		}
		// A batch may stop early after a wait, a rejection, a failed tool, or a fresh
		// screenshot. Close every unexecuted call explicitly so no call is orphaned.
		for i := processed; i < len(res.Calls); i++ {
			tc := res.Calls[i]
			nextInput = append(nextInput, formatTerraToolOutput(tc,
				map[string]any{"ok": false, "error": "not_executed", "reason": "batch_interrupted; request a fresh observation before retrying"}, nil))
		}
		if !b.visualAICfg.storeResponses {
			cpBytes, _ := json.Marshal(checkpoint)
			nextInput = append(nextInput, map[string]any{"role": "user", "content": []any{map[string]any{
				"type": "input_text", "text": "Checkpoint: " + string(cpBytes) + "\nContinue with minimal next steps.",
			}}})
			nextInput = compactTerraInput(nextInput, maxStatelessRecentTurns)
			encoded, _ := json.Marshal(nextInput)
			if len(encoded) > maxStatelessTerraContextBytes {
				return run, recordedSteps, errors.New("stateless Terra context limit reached")
			}
		} else {
			nextInput = compactTerraInput(nextInput, maxStatelessRecentTurns)
		}
		input = nextInput
	}
	return run, recordedSteps, errVisualModelRequestBudget
}

// compactTerraInput keeps:
// - the original objective message (index 0)
// - at most the latest Checkpoint: message
// - at most the latest Accessibility inventory (...) message
// - ONLY the single latest input_image (older images replaced with text placeholders)
// - at most maxRecentTurns complete assistant/tool-output groups so no call_id is ever orphaned.
func compactTerraInput(input []any, maxRecentTurns int) []any {
	input = compactTerraCheckpointMessages(input)
	input = compactTerraAccessibilityMessages(input)
	if len(input) == 0 {
		return input
	}

	// 1. Identify complete call-ID groups for atomic turn pruning (never orphan a call_id).
	if maxRecentTurns > 0 {
		type itemMeta struct {
			raw       []byte
			typ       string
			callID    string
			isObj     bool
			isChk     bool
			isObsText bool
		}
		metas := make([]itemMeta, len(input))
		for i, item := range input {
			b, _ := json.Marshal(item)
			var obj map[string]any
			_ = json.Unmarshal(b, &obj)
			typ, _ := obj["type"].(string)
			callID, _ := obj["call_id"].(string)
			if callID == "" {
				callID, _ = obj["id"].(string)
			}
			isObj := i == 0
			isChk := false
			isObs := false
			if obj["role"] == "user" {
				if content, ok := obj["content"].([]any); ok {
					for _, p := range content {
						if part, ok := p.(map[string]any); ok {
							text, _ := part["text"].(string)
							trimmed := strings.TrimSpace(text)
							if strings.HasPrefix(trimmed, "Checkpoint:") {
								isChk = true
							}
							if strings.HasPrefix(trimmed, "Current screenshot observation:") {
								isObs = true
							}
						}
					}
				}
			}
			metas[i] = itemMeta{raw: b, typ: typ, callID: callID, isObj: isObj, isChk: isChk, isObsText: isObs}
		}

		// Group assistant tool-call items and their outputs into turn boundaries.
		var callStarts []int
		for i, m := range metas {
			if m.typ == "function_call" || m.typ == "computer_call" {
				if i == 0 || (metas[i-1].typ != "function_call" && metas[i-1].typ != "computer_call" && metas[i-1].typ != "reasoning") {
					callStarts = append(callStarts, i)
				}
			}
		}
		if len(callStarts) > maxRecentTurns {
			dropBefore := callStarts[len(callStarts)-maxRecentTurns]
			// Also walk back to keep a reasoning item attached if it belongs to dropBefore.
			if dropBefore > 1 && metas[dropBefore-1].typ == "reasoning" {
				dropBefore--
			}
			// Collect call_ids belonging to dropped region so their outputs are also dropped cleanly.
			droppedCalls := make(map[string]bool)
			for i := 1; i < dropBefore; i++ {
				if (metas[i].typ == "function_call" || metas[i].typ == "computer_call") && metas[i].callID != "" {
					droppedCalls[metas[i].callID] = true
				}
			}
			kept := make([]any, 0, len(input))
			for i, item := range input {
				m := metas[i]
				if m.isObj || m.isChk {
					kept = append(kept, item)
					continue
				}
				if i < dropBefore {
					continue
				}
				if (m.typ == "function_call_output" || m.typ == "computer_call_output") && droppedCalls[m.callID] {
					continue
				}
				kept = append(kept, item)
			}
			input = kept
		}
	}

	// 2. Strip ALL historical input_image parts except the single latest one.
	lastImageItem := -1
	for i, item := range input {
		if terraItemHasImage(item) {
			lastImageItem = i
		}
	}
	if lastImageItem >= 0 {
		stripped := make([]any, len(input))
		for i, item := range input {
			if i == lastImageItem || !terraItemHasImage(item) {
				stripped[i] = item
				continue
			}
			stripped[i] = stripTerraItemImages(item)
		}
		input = stripped
	}
	return input
}

func terraItemHasImage(item any) bool {
	b, err := json.Marshal(item)
	if err != nil {
		return false
	}
	return bytes.Contains(b, []byte(`"input_image"`))
}

func stripTerraItemImages(item any) any {
	b, err := json.Marshal(item)
	if err != nil {
		return item
	}
	var obj map[string]any
	if json.Unmarshal(b, &obj) != nil {
		return item
	}
	replaceParts := func(parts []any) []any {
		out := make([]any, 0, len(parts))
		for _, p := range parts {
			part, ok := p.(map[string]any)
			if !ok {
				out = append(out, p)
				continue
			}
			if part["type"] == "input_image" {
				out = append(out, map[string]any{"type": "input_text", "text": "[prior screenshot omitted]"})
				continue
			}
			out = append(out, p)
		}
		return out
	}
	if content, ok := obj["content"].([]any); ok {
		obj["content"] = replaceParts(content)
		return obj
	}
	if output, ok := obj["output"].([]any); ok {
		obj["output"] = replaceParts(output)
		return obj
	}
	if output, ok := obj["output"].(map[string]any); ok && output["type"] == "input_image" {
		obj["output"] = map[string]any{"type": "input_text", "text": "[prior screenshot omitted]"}
		return obj
	}
	return item
}

func compactTerraCheckpointMessages(input []any) []any {
	latestCheckpoint := -1
	for index, item := range input {
		message, ok := item.(map[string]any)
		if !ok || message["role"] != "user" {
			continue
		}
		content, ok := message["content"].([]any)
		if !ok {
			continue
		}
		for _, part := range content {
			textPart, ok := part.(map[string]any)
			textValue, isText := textPart["text"].(string)
			if ok && isText && strings.HasPrefix(strings.TrimSpace(textValue), "Checkpoint:") {
				latestCheckpoint = index
			}
		}
	}
	if latestCheckpoint < 0 {
		return input
	}
	compacted := make([]any, 0, len(input))
	for index, item := range input {
		if index == latestCheckpoint {
			compacted = append(compacted, item)
			continue
		}
		message, ok := item.(map[string]any)
		if !ok || message["role"] != "user" {
			compacted = append(compacted, item)
			continue
		}
		isCheckpoint := false
		if content, ok := message["content"].([]any); ok {
			for _, part := range content {
				textPart, ok := part.(map[string]any)
				textValue, isText := textPart["text"].(string)
				if ok && isText && strings.HasPrefix(strings.TrimSpace(textValue), "Checkpoint:") {
					isCheckpoint = true
					break
				}
			}
		}
		if !isCheckpoint {
			compacted = append(compacted, item)
		}
	}
	return compacted
}

func compactTerraAccessibilityMessages(input []any) []any {
	latestIdx := -1
	isInv := func(item any) bool {
		message, ok := item.(map[string]any)
		if !ok || message["role"] != "user" {
			return false
		}
		content, ok := message["content"].([]any)
		if !ok {
			return false
		}
		for _, p := range content {
			textPart, ok := p.(map[string]any)
			textValue, isText := textPart["text"].(string)
			if ok && isText && strings.HasPrefix(strings.TrimSpace(textValue), "Accessibility inventory (") {
				return true
			}
		}
		return false
	}
	for i, item := range input {
		if isInv(item) {
			latestIdx = i
		}
	}
	if latestIdx < 0 {
		return input
	}
	out := make([]any, 0, len(input))
	for i, item := range input {
		if i == latestIdx || !isInv(item) {
			out = append(out, item)
		}
	}
	return out
}

type accessibleObservationState struct {
	ObservationID string
	WindowTitle   string
	Elements      []visualAccessibleElement
	CollectedAt   time.Time
}

func compactSemanticInventoryPayload(state *accessibleObservationState) []map[string]any {
	if state == nil || len(state.Elements) == 0 {
		return []map[string]any{}
	}
	out := make([]map[string]any, 0, min(len(state.Elements), 70))
	// Prioritize read-only display/status elements so results like CalculatorResults are never truncated.
	for _, el := range state.Elements {
		if el.ControlType == "ControlType.Text" || el.AutomationID == "CalculatorResults" {
			entry := map[string]any{
				"element_id":   el.ElementID,
				"name":         truncateUTF8(el.Name, 120),
				"control_type": el.ControlType,
				"actionable":   false,
			}
			if el.AutomationID != "" {
				entry["automation_id"] = el.AutomationID
			}
			if el.Value != "" {
				entry["value"] = truncateUTF8(el.Value, 80)
			}
			out = append(out, entry)
		}
	}
	actionableAdded := 0
	for _, el := range state.Elements {
		if el.ControlType == "ControlType.Text" || el.AutomationID == "CalculatorResults" {
			continue
		}
		if el.Actionable != nil && !*el.Actionable {
			continue
		}
		if !el.Enabled || el.IsPassword {
			continue
		}
		entry := map[string]any{
			"element_id":   el.ElementID,
			"name":         truncateUTF8(el.Name, 120),
			"control_type": el.ControlType,
			"actionable":   true,
		}
		if el.AutomationID != "" {
			entry["automation_id"] = el.AutomationID
		}
		if len(el.SupportedPatterns) > 0 {
			entry["patterns"] = el.SupportedPatterns
		}
		if el.Value != "" {
			entry["value"] = truncateUTF8(el.Value, 80)
		}
		out = append(out, entry)
		actionableAdded++
		if actionableAdded >= 60 {
			break
		}
	}
	return out
}

func semanticDisplaySummary(elements []visualAccessibleElement) string {
	var parts []string
	for _, el := range elements {
		if el.ControlType == "ControlType.Text" || el.AutomationID == "CalculatorResults" {
			label := strings.TrimSpace(el.Name)
			if el.Value != "" {
				label = strings.TrimSpace(label + " " + el.Value)
			}
			if label != "" {
				parts = append(parts, truncateUTF8(label, 80))
			}
		}
	}
	return strings.Join(parts, " | ")
}

func formatAccessibilityInventoryMessage(state *accessibleObservationState) map[string]any {
	payload := compactSemanticInventoryPayload(state)
	encoded, _ := json.Marshal(payload)
	text := fmt.Sprintf("Accessibility inventory (observation_id=%s, window=%q):\n%s\nUse activate_accessible_sequence(observation_id, element_ids) for multi-control subgoals or activate_accessible_control(observation_id, element_id). Always use IDs from this latest observation.",
		state.ObservationID, truncateUTF8(state.WindowTitle, 80), string(encoded))
	return map[string]any{
		"role":    "user",
		"content": []any{map[string]any{"type": "input_text", "text": text}},
	}
}

func (b *bridge) bootstrapSemanticObservation(
	ctx context.Context,
	task *visualTask,
	checkpoint *taskCheckpoint,
	planTracker *planExecutionTracker,
	run *visualTaskRun,
	latestAccessible **accessibleObservationState,
	execute visualCommandExecutor,
) error {
	taskID := task.snapshot().TaskID
	if checkpoint.CurrentWindow == "" && checkpoint.TargetWindow != "" {
		matchedTitle := ""
		listReply, _, err := execute(ctx, task.deviceID, command{Command: "list_windows", TaskID: taskID})
		if err != nil {
			return err
		}
		if listReply.OK {
			matchedTitle = findMatchingWindowTitle(compactWindowSummaries(listReply.Data), checkpoint.TargetWindow)
		}
		if matchedTitle == "" && checkpoint.TargetApp != "" {
			launchReply, _, launchErr := execute(ctx, task.deviceID, command{
				Command: "launch_visual_app", TaskID: taskID, App: checkpoint.TargetApp,
			})
			if launchErr != nil {
				return launchErr
			}
			if launchReply.OK {
				act := chatAction{Name: "launch_visual_app", Outcome: "executed", Result: truncateUTF8(launchReply.Message, 120)}
				run.actions = append(run.actions, act)
				task.addAction(act, time.Now())
				for attempt := 0; attempt < 3; attempt++ {
					select {
					case <-time.After(250 * time.Millisecond):
					case <-ctx.Done():
						return ctx.Err()
					}
					pollReply, _, pollErr := execute(ctx, task.deviceID, command{Command: "list_windows", TaskID: taskID})
					if pollErr == nil && pollReply.OK {
						matchedTitle = findMatchingWindowTitle(compactWindowSummaries(pollReply.Data), checkpoint.TargetWindow)
						if matchedTitle != "" {
							break
						}
					}
				}
			}
		}
		if matchedTitle == "" {
			matchedTitle = checkpoint.TargetWindow
		}
		focusCmd := command{Command: "visual_action", TaskID: taskID, Action: "focus_window", WindowTitle: matchedTitle}
		focusReply, _, focusErr := execute(ctx, task.deviceID, focusCmd)
		if focusErr != nil {
			return focusErr
		}
		if focusReply.OK {
			act := chatAction{Name: "focus_window", Outcome: "executed", Result: truncateUTF8(focusReply.Message, 120)}
			run.actions = append(run.actions, act)
			task.addAction(act, time.Now())
			checkpoint.CurrentWindow = matchedTitle
			checkpoint.CompletedSteps = append(checkpoint.CompletedSteps, "visual_action:focus_window")
			if planTracker != nil && planTracker.MarkPostconditionVerified("window_foreground") {
				task.setPlan(planTracker.Plan(), time.Now())
			}
			checkpoint.UpdatedAt = time.Now().UTC()
			task.setCheckpoint(checkpoint, time.Now())
		}
	}
	_, err := b.refreshAccessibleInventory(ctx, task, checkpoint, planTracker, run, latestAccessible, execute)
	return err
}

func findMatchingWindowTitle(windows []visualWindowSummary, target string) string {
	needle := strings.ToLower(strings.TrimSpace(target))
	if needle == "" {
		return ""
	}
	for _, w := range windows {
		if strings.EqualFold(strings.TrimSpace(w.Title), needle) {
			return w.Title
		}
	}
	var partial string
	count := 0
	for _, w := range windows {
		if strings.Contains(strings.ToLower(w.Title), needle) {
			partial = w.Title
			count++
		}
	}
	if count == 1 {
		return partial
	}
	return ""
}

func (b *bridge) refreshAccessibleInventory(
	ctx context.Context,
	task *visualTask,
	checkpoint *taskCheckpoint,
	planTracker *planExecutionTracker,
	run *visualTaskRun,
	latestAccessible **accessibleObservationState,
	execute visualCommandExecutor,
) (*accessibleObservationState, error) {
	taskID := task.snapshot().TaskID
	call := geminiFunctionCall{ID: "auto_list_accessible", Name: "list_accessible_elements"}
	req := command{Command: "list_accessible_elements", TaskID: taskID}
	outcome, _, err := executeVisualFunctionCall(ctx, task.deviceID, call, req, execute)
	run.actions = append(run.actions, outcome.action)
	task.addAction(outcome.action, time.Now())
	if err != nil {
		return nil, err
	}
	if outcome.action.OK == nil || !*outcome.action.OK {
		return nil, errors.New(firstNonEmpty(outcome.action.Result, "could not list accessible elements"))
	}
	elements, _ := outcome.result["elements"].([]visualAccessibleElement)
	obsID := stringResult(outcome.result["observation_id"])
	if obsID == "" {
		obsID = fmt.Sprintf("obs_auto_%d", time.Now().UnixNano())
	}
	state := &accessibleObservationState{
		ObservationID: obsID,
		WindowTitle:   firstNonEmpty(checkpoint.CurrentWindow, checkpoint.TargetWindow),
		Elements:      elements,
		CollectedAt:   time.Now().UTC(),
	}
	*latestAccessible = state
	if planTracker != nil && planTracker.MarkPostconditionVerified("accessibility_inventory_fresh") {
		task.setPlan(planTracker.Plan(), time.Now())
		if active := planTracker.ActiveStep(); active != nil && len(active.Postconditions) > 0 {
			checkpoint.ExpectedPostcondition = active.Postconditions[0]
			checkpoint.NextGoal = active.Goal
		}
	}
	checkpoint.LastVerifiedState = truncateUTF8(fmt.Sprintf("Collected %d accessible controls (%s)", len(elements), obsID), 120)
	checkpoint.UpdatedAt = time.Now().UTC()
	task.setCheckpoint(checkpoint, time.Now())
	return state, nil
}

func (b *bridge) executeAccessibleSequence(
	ctx context.Context,
	task *visualTask,
	checkpoint *taskCheckpoint,
	planTracker *planExecutionTracker,
	progressTracker *visualProgressTracker,
	run *visualTaskRun,
	recordedSteps *[]workflowStep,
	latestAccessible **accessibleObservationState,
	tc terraToolCall,
	execute visualCommandExecutor,
) (map[string]any, error) {
	var args struct {
		ObservationID string   `json:"observation_id"`
		ElementIDs    []string `json:"element_ids"`
	}
	if err := json.Unmarshal(tc.Args, &args); err != nil {
		return map[string]any{
			"ok": false, "error_code": "invalid_element_arguments", "recoverable": true,
			"error": "activate_accessible_sequence requires observation_id and element_ids array",
		}, nil
	}
	args.ObservationID = strings.TrimSpace(args.ObservationID)
	if args.ObservationID == "" || len(args.ElementIDs) < 1 || len(args.ElementIDs) > 8 {
		resp := map[string]any{
			"ok": false, "error_code": "invalid_element_arguments", "recoverable": true,
			"error": "observation_id and 1-8 element_ids are required",
		}
		if *latestAccessible != nil {
			resp["observation_id"] = (*latestAccessible).ObservationID
			resp["valid_elements"] = compactSemanticInventoryPayload(*latestAccessible)
		}
		return resp, nil
	}
	for _, id := range args.ElementIDs {
		if !visualElementIDPattern.MatchString(strings.TrimSpace(id)) {
			resp := map[string]any{
				"ok": false, "error_code": "invalid_element_arguments", "recoverable": true,
				"error": fmt.Sprintf("invalid element_id %q; must match el_<number>", id),
			}
			if *latestAccessible != nil {
				resp["observation_id"] = (*latestAccessible).ObservationID
				resp["valid_elements"] = compactSemanticInventoryPayload(*latestAccessible)
			}
			return resp, nil
		}
	}
	if *latestAccessible == nil {
		if _, refErr := b.refreshAccessibleInventory(ctx, task, checkpoint, planTracker, run, latestAccessible, execute); refErr != nil {
			return map[string]any{"ok": false, "error_code": "stale_observation", "error": refErr.Error()}, refErr
		}
	}
	if (*latestAccessible).ObservationID != args.ObservationID {
		refreshed, _ := b.refreshAccessibleInventory(ctx, task, checkpoint, planTracker, run, latestAccessible, execute)
		resp := map[string]any{
			"ok": false, "error_code": "stale_observation", "recoverable": true,
			"error": "observation_id is stale; use the refreshed observation_id and valid_elements",
		}
		if refreshed != nil {
			resp["observation_id"] = refreshed.ObservationID
			resp["valid_elements"] = compactSemanticInventoryPayload(refreshed)
		}
		return resp, nil
	}

	type logicalTarget struct {
		ElementID    string
		Name         string
		ControlType  string
		AutomationID string
	}
	targets := make([]logicalTarget, 0, len(args.ElementIDs))
	for _, rawID := range args.ElementIDs {
		elID := strings.TrimSpace(rawID)
		var matched *visualAccessibleElement
		for i := range (*latestAccessible).Elements {
			if (*latestAccessible).Elements[i].ElementID == elID {
				matched = &(*latestAccessible).Elements[i]
				break
			}
		}
		if matched == nil || !matched.Enabled || matched.IsPassword || (matched.Actionable != nil && !*matched.Actionable) {
			return map[string]any{
				"ok": false, "error_code": "invalid_element_arguments", "recoverable": true,
				"error":          fmt.Sprintf("element_id %q is not a valid actionable control in observation %s", elID, args.ObservationID),
				"observation_id": (*latestAccessible).ObservationID,
				"valid_elements": compactSemanticInventoryPayload(*latestAccessible),
			}, nil
		}
		targets = append(targets, logicalTarget{
			ElementID:    matched.ElementID,
			Name:         matched.Name,
			ControlType:  matched.ControlType,
			AutomationID: matched.AutomationID,
		})
	}

	taskID := task.snapshot().TaskID
	stepResults := make([]map[string]any, 0, len(targets))
	executed := 0
	for idx, target := range targets {
		if err := ctx.Err(); err != nil {
			return map[string]any{"ok": false, "executed_count": executed, "steps": stepResults, "error": err.Error()}, err
		}
		if err := task.waitIfPaused(ctx); err != nil {
			return map[string]any{"ok": false, "executed_count": executed, "steps": stepResults, "error": err.Error()}, err
		}

		curObs := (*latestAccessible).ObservationID
		curElID := target.ElementID
		if idx > 0 {
			// Re-resolve logical control in the freshly refreshed observation so rotated element_ids stay valid.
			var found *visualAccessibleElement
			ambiguous := false
			for i := range (*latestAccessible).Elements {
				cand := &(*latestAccessible).Elements[i]
				if !cand.Enabled || cand.IsPassword || (cand.Actionable != nil && !*cand.Actionable) {
					continue
				}
				autoMatch := target.AutomationID != "" && strings.EqualFold(cand.AutomationID, target.AutomationID)
				nameTypeMatch := cand.Name == target.Name && cand.ControlType == target.ControlType
				if autoMatch || (target.AutomationID == "" && nameTypeMatch) {
					if found != nil {
						ambiguous = true
						break
					}
					found = cand
				}
			}
			if ambiguous || found == nil {
				return map[string]any{
					"ok": false, "executed_count": executed, "steps": stepResults,
					"error_code":     "element_unavailable_after_refresh",
					"error":          fmt.Sprintf("target %q could not be uniquely resolved after step %d", target.Name, idx),
					"observation_id": (*latestAccessible).ObservationID,
					"valid_elements": compactSemanticInventoryPayload(*latestAccessible),
				}, nil
			}
			curElID = found.ElementID
		}

		req := command{
			Command:       "visual_action",
			TaskID:        taskID,
			Action:        "activate_accessible_control",
			ElementID:     curElID,
			ObservationID: curObs,
		}
		gCall := geminiFunctionCall{ID: fmt.Sprintf("%s_%d", tc.CallID, idx), Name: "activate_accessible_control"}
		outcome, _, err := executeVisualFunctionCall(ctx, task.deviceID, gCall, req, execute)
		run.actions = append(run.actions, outcome.action)
		task.addAction(outcome.action, time.Now())
		if err != nil {
			stepResults = append(stepResults, map[string]any{"element_id": curElID, "name": target.Name, "ok": false, "error": err.Error()})
			return map[string]any{"ok": false, "executed_count": executed, "steps": stepResults, "error": err.Error()}, err
		}
		if outcome.action.OK == nil || !*outcome.action.OK {
			stepResults = append(stepResults, map[string]any{"element_id": curElID, "name": target.Name, "ok": false, "message": outcome.action.Result})
			return map[string]any{
				"ok": false, "executed_count": executed, "steps": stepResults,
				"observation_id": (*latestAccessible).ObservationID,
				"valid_elements": compactSemanticInventoryPayload(*latestAccessible),
			}, nil
		}

		executed++
		stepResults = append(stepResults, map[string]any{"element_id": curElID, "name": target.Name, "ok": true, "message": outcome.action.Result})
		*recordedSteps = append(*recordedSteps, workflowStep{
			Command:      "visual_action",
			Action:       "activate_accessible_control",
			SelectorName: target.Name,
			ControlType:  target.ControlType,
			Target:       firstNonEmpty(checkpoint.CurrentWindow, checkpoint.TargetWindow),
			VerifyRule:   "verified_transition",
		})
		checkpoint.CompletedSteps = append(checkpoint.CompletedSteps, "activate_accessible_control:"+target.Name)

		// Update latestAccessible strictly from the refreshed inventory returned by Windows.
		nextObsID := stringResult(outcome.result["observation_id"])
		nextElems, _ := outcome.result["elements"].([]visualAccessibleElement)
		if nextObsID != "" && len(nextElems) > 0 {
			*latestAccessible = &accessibleObservationState{
				ObservationID: nextObsID,
				WindowTitle:   firstNonEmpty(checkpoint.CurrentWindow, checkpoint.TargetWindow),
				Elements:      nextElems,
				CollectedAt:   time.Now().UTC(),
			}
		} else {
			*latestAccessible = nil
			if idx < len(targets)-1 {
				if _, refErr := b.refreshAccessibleInventory(ctx, task, checkpoint, planTracker, run, latestAccessible, execute); refErr != nil {
					return map[string]any{"ok": false, "executed_count": executed, "steps": stepResults, "error": refErr.Error()}, refErr
				}
			}
		}

		displayDigest := outcome.action.Result
		if *latestAccessible != nil {
			if ds := semanticDisplaySummary((*latestAccessible).Elements); ds != "" {
				displayDigest += "|" + ds
			}
		}
		if _, fatal := progressTracker.RecordDispatch(req, target.Name, ""); fatal != nil {
			return map[string]any{"ok": false, "executed_count": executed, "steps": stepResults, "error": fatal.Error()}, fatal
		}
		if _, _, fatal := progressTracker.RecordObservation("", displayDigest); fatal != nil {
			return map[string]any{"ok": false, "executed_count": executed, "steps": stepResults, "error": fatal.Error()}, fatal
		}
	}

	if *latestAccessible == nil {
		_, _ = b.refreshAccessibleInventory(ctx, task, checkpoint, planTracker, run, latestAccessible, execute)
	}
	if planTracker != nil && planTracker.MarkPostconditionVerified("ui_state_progressed") {
		task.setPlan(planTracker.Plan(), time.Now())
		if active := planTracker.ActiveStep(); active != nil && len(active.Postconditions) > 0 {
			checkpoint.ExpectedPostcondition = active.Postconditions[0]
			checkpoint.NextGoal = active.Goal
		}
	}
	displaySummary := ""
	if *latestAccessible != nil {
		displaySummary = semanticDisplaySummary((*latestAccessible).Elements)
	}
	checkpoint.LastVerifiedState = truncateUTF8(firstNonEmpty(displaySummary, fmt.Sprintf("Executed %d semantic control(s)", executed)), 120)
	checkpoint.UpdatedAt = time.Now().UTC()
	task.setCheckpoint(checkpoint, time.Now())

	resp := map[string]any{
		"ok":              true,
		"executed_count":  executed,
		"steps":           stepResults,
		"display_summary": displaySummary,
	}
	if *latestAccessible != nil {
		resp["observation_id"] = (*latestAccessible).ObservationID
		resp["valid_elements"] = compactSemanticInventoryPayload(*latestAccessible)
	}
	return resp, nil
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func formatTerraToolOutput(tc terraToolCall, result map[string]any, imageDataURL *string) any {
	encoded, _ := json.Marshal(result)
	observationText := ""
	if numericResult(result["image_width"]) > 0 && numericResult(result["image_height"]) > 0 {
		observationText = visualObservationInstructions(screenshotDiagnostic(result))
	}
	if tc.Type == "computer_call" {
		text := string(encoded)
		if observationText != "" {
			text += "\n" + observationText
		}
		return map[string]any{
			"type":    "computer_call_output",
			"call_id": tc.CallID,
			"output":  map[string]any{"type": "input_text", "text": text},
		}
	}
	if imageDataURL != nil && *imageDataURL != "" {
		text := string(encoded) + "\n" + observationText
		return map[string]any{
			"type":    "function_call_output",
			"call_id": tc.CallID,
			"output": []any{
				map[string]any{"type": "input_text", "text": text},
				map[string]any{"type": "input_image", "image_url": *imageDataURL},
			},
		}
	}
	return map[string]any{
		"type":    "function_call_output",
		"call_id": tc.CallID,
		"output":  string(encoded),
	}
}
