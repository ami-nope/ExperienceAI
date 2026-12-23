package main

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

var visualOrchestrationPattern = regexp.MustCompile(`(?i)\b(look\s+at\s+(?:my\s+|the\s+)?screen|what(?:'s|\s+is)\s+on\s+(?:my\s+|the\s+)?screen|read\s+(?:my\s+|the\s+)?screen|use\s+visual\s+autopilot|visually\s+(?:find|click|check|read|open|interact)|on\s+screen\s+click|click\s+the\s+\S+\s+button|fill\s+(?:out|in)\s+(?:the\s+)?form|operate\s+the\s+ui)\b`)

func needsVisualOrchestration(message string) bool {
	trimmed := strings.TrimSpace(message)
	if trimmed == "" {
		return false
	}
	// Deterministic native commands never enter visual orchestration.
	if _, matched := deterministicNativeIntent(trimmed); matched {
		return false
	}
	return visualOrchestrationPattern.MatchString(trimmed)
}

type taskCheckpoint struct {
	CompletedSteps    []string  `json:"completed_steps,omitempty"`
	CurrentWindow     string    `json:"current_window,omitempty"`
	LastVerifiedState string    `json:"last_verified_state,omitempty"`
	ActiveProvider    string    `json:"active_provider,omitempty"`
	NextGoal          string    `json:"next_goal,omitempty"`
	UpdatedAt         time.Time `json:"updated_at"`
}

func (b *bridge) runHybridVisualTask(ctx context.Context, task *visualTask) {
	status := task.snapshot()
	useTerra := b.terra != nil && b.visualAICfg.terraEnabled()
	providerName := "gemini"
	if useTerra {
		providerName = "aicredits"
	}
	task.setProvider(providerName, time.Now())

	// Enforce daily/per-task budget and live wallet balance BEFORE starting paid visual inference.
	if useTerra && b.costLedger != nil {
		if err := b.costLedger.CanSpendVisual(0); err != nil {
			task.addAction(chatAction{
				Name:    "visual_budget_check",
				Outcome: "rejected",
				Result:  err.Error(),
			}, time.Now())
			b.finishVisualTask(task, "failed", err.Error(), nil, err)
			return
		}
		go b.terra.RefreshPricing(context.Background(), b.costLedger)
	}

	task.setStatus("running", "Requesting local agent authorization.", time.Now())
	startCommand := command{
		Command: "visual_task_start", TaskID: status.TaskID,
		Objective: status.Objective, Progress: "Preparing the hybrid task.",
	}
	startReply, attempted, err := b.executeVisualCommand(ctx, task.deviceID, startCommand)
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
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			state = "cancelled"
		}
		b.finishVisualTask(task, state, "Local Visual Autopilot authorization is required.", nil, err)
		if attempted {
			b.notifyVisualTaskEnd(task, "visual_task_cancel", "Task stopped before authorization completed.")
		}
		return
	}

	checkpoint := &taskCheckpoint{
		ActiveProvider: "workflow_memory",
		NextGoal:       truncateUTF8(status.Objective, 160),
		UpdatedAt:      time.Now().UTC(),
	}
	var recordedSteps []workflowStep

	// 1. Revalidate & replay matching saved workflow before invoking paid visual AI.
	if b.workflows != nil {
		if wf, matched := b.workflows.Match(status.Objective); matched {
			task.setWorkflowID(wf.ID, time.Now())
			task.setStatus("running", "Revalidating remembered workflow steps.", time.Now())
			replayedAll := b.replayWorkflowWithRevalidation(ctx, task, wf, checkpoint)
			if replayedAll {
				b.workflows.RecordOutcome(wf.ID, true)
				checkpoint.LastVerifiedState = "workflow_completed"
				checkpoint.UpdatedAt = time.Now().UTC()
				task.setCheckpoint(checkpoint, time.Now())
				reply := "Completed remembered workflow after revalidating the window state."
				b.notifyVisualTaskEnd(task, "visual_task_complete", reply)
				task.finish("completed", "Task completed.", reply, "", "completed", "workflow-memory", tokenUsage{}, b.visualTasks.ttl, time.Now())
				b.logVisualTask(task)
				return
			}
			b.workflows.RecordOutcome(wf.ID, false)
			task.setCheckpoint(checkpoint, time.Now())
		}
	}

	// 2. Run Visual AI loop (AICredits GPT-6.1 Terra when configured; existing Gemini visual loop otherwise).
	var run visualTaskRun
	var runErr error
	if useTerra {
		checkpoint.ActiveProvider = "aicredits"
		task.setCheckpoint(checkpoint, time.Now())
		run, recordedSteps, runErr = b.runTerraVisualLoop(ctx, task, checkpoint)
	} else {
		checkpoint.ActiveProvider = "gemini"
		task.setCheckpoint(checkpoint, time.Now())
		progress := func(name string) {
			task.setStatus("running", "Executing "+name+".", time.Now())
		}
		execute := func(execCtx context.Context, deviceID string, requested command) (commandReply, bool, error) {
			requested.TaskID = status.TaskID
			requested.Progress = "Executing " + requested.Command + "."
			return b.executeVisualCommand(execCtx, deviceID, requested)
		}
		recordInference := func(diagnostic visualInferenceDiagnostic) {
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
		state := "failed"
		prog := "Task stopped before confirmed completion."
		if errors.Is(runErr, context.Canceled) || errors.Is(runErr, context.DeadlineExceeded) {
			state = "cancelled"
		} else if errors.Is(runErr, errVisualAuthorizationLost) {
			state = "cancelled"
			prog = "Local Visual Autopilot was disabled."
		} else if errors.Is(runErr, errVisualBudgetExhausted) || errors.Is(runErr, errVisualCreditsExhausted) {
			prog = runErr.Error()
		}
		b.finishVisualTask(task, state, prog, &run, runErr)
		if !task.wasCancelNotified() {
			b.notifyVisualTaskEnd(task, "visual_task_cancel", "Task stopped.")
		}
		return
	}

	// 3. Save sanitized reusable workflow sequence on verified completion.
	if b.workflows != nil && len(recordedSteps) > 0 {
		if saved, ok := b.workflows.SaveFromRun(status.Objective, checkpoint.CurrentWindow, recordedSteps); ok {
			task.setWorkflowID(saved.ID, time.Now())
		}
	}

	reply := redactSensitiveText(run.reply)
	b.notifyVisualTaskEnd(task, "visual_task_complete", reply)
	task.finish("completed", "Task completed.", reply, "", "completed", run.model, run.usage, b.visualTasks.ttl, time.Now())
	b.logVisualTask(task)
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
			listReply, _, err := b.executeVisualCommand(ctx, task.deviceID, command{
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

		cmd := command{
			Command:     step.Command,
			TaskID:      taskID,
			Action:      step.Action,
			App:         step.App,
			Operation:   step.Operation,
			Target:      step.Target,
			WindowTitle: step.Target,
			ElementName: step.SelectorName,
			ControlType: step.ControlType,
			Progress:    fmt.Sprintf("Replaying verified step %d/%d.", idx+1, len(wf.Steps)),
		}
		reply, _, err := b.executeVisualCommand(ctx, task.deviceID, cmd)
		if err != nil || !reply.OK {
			return false
		}
		checkpoint.CompletedSteps = append(checkpoint.CompletedSteps, fmt.Sprintf("%s:%s", step.Command, step.Action))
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
) (visualTaskRun, []workflowStep, error) {
	status := task.snapshot()
	run := visualTaskRun{actions: []chatAction{}, model: b.visualAICfg.model}
	var recordedSteps []workflowStep

	instructions := visualSystemInstruction + " Prefer native/UIA tools over raw coordinates. Do not repeat completed steps."
	prompt := status.Objective
	if len(checkpoint.CompletedSteps) > 0 {
		prompt += "\n\nAlready completed verified steps: " + strings.Join(checkpoint.CompletedSteps, ", ")
	}
	input := []any{map[string]any{
		"role": "user",
		"content": []any{map[string]any{
			"type": "input_text",
			"text": prompt,
		}},
	}}

	prevResponseID := ""
	lastFrameHash := ""
	unchangedFrames := 0
	displayW, displayH := 1280, 720
	taskSpentINR := 0.0
	toolCalls := 0
	maxCalls := b.aiConfig.maxVisualCalls
	maxReqs := b.aiConfig.maxVisualRequests

	execute := func(execCtx context.Context, deviceID string, requested command) (commandReply, bool, error) {
		requested.TaskID = status.TaskID
		requested.Progress = "Executing " + requested.Command + "."
		return b.executeVisualCommand(execCtx, deviceID, requested)
	}

	for reqIdx := 0; reqIdx < maxReqs; reqIdx++ {
		if err := task.waitIfPaused(ctx); err != nil {
			return run, recordedSteps, err
		}
		if b.costLedger != nil {
			if err := b.costLedger.CanSpendVisual(taskSpentINR); err != nil {
				return run, recordedSteps, err
			}
		}

		reqStarted := time.Now()
		res, err := b.terra.createResponse(ctx, instructions, input, prevResponseID, maxGeminiOutputTokens, displayW, displayH)
		latencyMS := time.Since(reqStarted).Milliseconds()
		if err != nil {
			if errors.Is(err, errVisualCreditsExhausted) && b.costLedger != nil {
				b.costLedger.MarkCreditsExhausted(true)
			}
			if b.costLedger != nil {
				b.costLedger.RecordUsage(usageRecord{
					Provider:  "aicredits",
					Model:     b.visualAICfg.model,
					Event:     "visual_inference",
					TaskID:    status.TaskID,
					RequestID: res.RequestID,
					LatencyMS: latencyMS,
					Outcome:   "failed",
				})
			}
			return run, recordedSteps, err
		}

		if res.ResponseID != "" {
			prevResponseID = res.ResponseID
		}
		run.usage.PromptTokens += res.Usage.InputTokens
		run.usage.CandidateTokens += res.Usage.OutputTokens
		run.usage.TotalTokens += res.Usage.TotalTokens
		run.usage.ThoughtsTokens += res.Usage.ReasoningTokens

		callCost := 0.0
		if res.HeaderCost != nil {
			callCost = *res.HeaderCost
		} else if b.costLedger != nil {
			callCost = b.costLedger.EstimateINR(res.Usage.InputTokens, res.Usage.CachedInputTokens, res.Usage.OutputTokens)
		}
		taskSpentINR += callCost
		task.addCostINR(callCost, time.Now())

		if b.costLedger != nil {
			b.costLedger.RecordUsage(usageRecord{
				Provider:          "aicredits",
				Model:             b.visualAICfg.model,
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
			reply := redactSensitiveText(strings.TrimSpace(res.Text))
			if reply == "" {
				return run, recordedSteps, errors.New("Terra did not return a user-visible summary")
			}
			run.reply = reply
			return run, recordedSteps, nil
		}

		// Build next turn input (compact outputs only when storeResponses chains previous_response_id).
		nextInput := make([]any, 0, len(res.Calls)+1)
		if !b.visualAICfg.storeResponses {
			nextInput = append(nextInput, map[string]any{
				"role": "user",
				"content": []any{map[string]any{
					"type": "input_text",
					"text": fmt.Sprintf("Objective: %s\nCompleted: %s\nContinue with the next minimal step.",
						status.Objective, strings.Join(checkpoint.CompletedSteps, ", ")),
				}},
			})
		}

		for _, tc := range res.Calls {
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
			} else {
				argsMap := make(map[string]json.RawMessage)
				if len(tc.Args) > 0 {
					_ = json.Unmarshal(tc.Args, &argsMap)
				}
				requested, valErr = visualCommandForFunction(geminiFunctionCall{ID: tc.CallID, Name: tc.Name, Args: argsMap}, status.TaskID)
			}

			if isWait {
				task.setStatus("waiting", "Waiting briefly for interface update.", time.Now())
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
				continue
			}

			if valErr != nil {
				act := chatAction{Name: tc.Name, Outcome: "rejected", Result: valErr.Error()}
				run.actions = append(run.actions, act)
				task.addAction(act, time.Now())
				nextInput = append(nextInput, formatTerraToolOutput(tc, map[string]any{"ok": false, "error": valErr.Error()}, nil))
				continue
			}

			task.setStatus("running", "Executing "+requested.Command+".", time.Now())
			gCall := geminiFunctionCall{ID: tc.CallID, Name: requested.Command}
			outcome, image, execErr := executeVisualFunctionCall(ctx, task.deviceID, gCall, requested, execute)
			run.actions = append(run.actions, outcome.action)
			task.addAction(outcome.action, time.Now())

			if execErr != nil {
				return run, recordedSteps, execErr
			}
			if outcome.action.OK != nil && *outcome.action.OK {
				checkpoint.CompletedSteps = append(checkpoint.CompletedSteps, fmt.Sprintf("%s:%s", requested.Command, requested.Action))
				if requested.WindowTitle != "" {
					checkpoint.CurrentWindow = requested.WindowTitle
				}
				checkpoint.LastVerifiedState = truncateUTF8(outcome.action.Result, 120)
				checkpoint.UpdatedAt = time.Now().UTC()
				task.setCheckpoint(checkpoint, time.Now())
				recordedSteps = append(recordedSteps, workflowStep{
					Command:      requested.Command,
					Action:       requested.Action,
					App:          requested.App,
					Target:       requested.WindowTitle,
					SelectorName: requested.ElementName,
					ControlType:  requested.ControlType,
					VerifyRule:   "foreground_exists",
				})
			}

			// Avoid redundant inference when an unchanged screenshot is captured repeatedly.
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
					sum := sha256.Sum256([]byte(imgPart.InlineData.Data))
					hash := hex.EncodeToString(sum[:])
					if hash == lastFrameHash {
						unchangedFrames++
						if unchangedFrames >= 2 {
							outcome.result["note"] = "screenshot unchanged from previous observation"
						}
					} else {
						lastFrameHash = hash
						unchangedFrames = 0
					}
					imageDataURL = "data:" + imgPart.InlineData.MimeType + ";base64," + imgPart.InlineData.Data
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
			} else {
				var imgPtr *string
				if imageDataURL != "" {
					imgPtr = &imageDataURL
				}
				nextInput = append(nextInput, formatTerraToolOutput(tc, outcome.result, imgPtr))
			}
		}
		input = nextInput
	}
	return run, recordedSteps, errVisualModelRequestBudget
}

func formatTerraToolOutput(tc terraToolCall, result map[string]any, imageDataURL *string) any {
	encoded, _ := json.Marshal(result)
	if tc.Type == "computer_call" {
		return map[string]any{
			"type":    "computer_call_output",
			"call_id": tc.CallID,
			"output":  map[string]any{"type": "input_text", "text": string(encoded)},
		}
	}
	if imageDataURL != nil && *imageDataURL != "" {
		// Return function output plus a compact image input block in Responses format.
		_ = base64.StdEncoding // keep import clean if extended later
		return map[string]any{
			"type":    "function_call_output",
			"call_id": tc.CallID,
			"output": []any{
				map[string]any{"type": "input_text", "text": string(encoded)},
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
