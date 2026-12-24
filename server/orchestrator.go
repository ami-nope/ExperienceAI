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
		plan.Complexity = "multi_step_desktop"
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
	taskKindStr := string(classification.Kind)
	if classification.Kind != taskKindComplexBrowser {
		taskKindStr = string(taskKindVisualAutopilot)
	}
	task.setTaskKind(taskKindStr, time.Now())

	providerName := b.visualAICfg.visualPrimary()
	plan := compileExecutionPlan(status.Objective, classification, providerName)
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
		RemainingSteps:     initialRemainingSteps(classification),
		CompletionCriteria: classification.CompletionCriteria,
		ActiveProvider:     "workflow_memory",
		NextGoal:           truncateUTF8(status.Objective, 160),
		ExecutionMode:      classification.ExecutionMode,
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
		instructions += " Semantic mode: call list_accessible_elements and activate controls by observation-scoped element_id. Verify the displayed text/state after actions."
	default:
		instructions += " Prefer browser_dom_action, calculator_action, and activate_accessible_control with element_id before pixel coordinates. Do not repeat completed or failed actions."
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
	lastScreenshotWindowTitle := checkpoint.CurrentWindow
	machine := &visualExecutionMachine{}
	verificationStartedAt := time.Time{}
	initialTarget := strings.TrimSpace(checkpoint.CurrentWindow)
	needsFreshObservation := initialTarget != "" && !strings.Contains(initialTarget, "://")
	coordinateAttempts := make(map[string]int)
	displayW, displayH := 1280, 720
	taskSpentINR := 0.0
	toolCalls := 0
	toolFailure := false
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
			if toolFailure {
				return run, recordedSteps, errors.New("Terra could not verify completion after a failed or rejected action")
			}
			reply := redactSensitiveText(strings.TrimSpace(res.Text))
			if reply == "" {
				return run, recordedSteps, errors.New("Terra did not return a user-visible summary")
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
				toolFailure = true
				act := chatAction{Name: tc.Name, Outcome: "rejected", Result: valErr.Error()}
				run.actions = append(run.actions, act)
				task.addAction(act, time.Now())
				nextInput = append(nextInput, formatTerraToolOutput(tc, map[string]any{"ok": false, "error": valErr.Error()}, nil))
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
				toolFailure = true
				failedCounts[actionSig]++
				checkpoint.FailedActions = append(checkpoint.FailedActions, actionSig)
				checkpoint.UpdatedAt = time.Now().UTC()
				task.setCheckpoint(checkpoint, time.Now())
				nextInput = append(nextInput, formatTerraToolOutput(tc, outcome.result, nil))
				break // Stop multi-action batch on first failure.
			}

			if outcome.action.OK != nil && *outcome.action.OK {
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
// - ONLY the single latest input_image (older images replaced with text placeholders)
// - at most maxRecentTurns complete assistant/tool-output groups so no call_id is ever orphaned.
func compactTerraInput(input []any, maxRecentTurns int) []any {
	input = compactTerraCheckpointMessages(input)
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
