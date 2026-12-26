package main

import (
	"context"
	"strings"
	"time"
)

type appTaskEscalation struct {
	Reason          string   `json:"reason,omitempty"`
	PreferredTier   string   `json:"preferred_tier,omitempty"` // "luna" | "terra"
	CompletedSteps  []string `json:"completed_steps,omitempty"`
	WorldSummary    string   `json:"world_summary,omitempty"`
	ForegroundApp   string   `json:"foreground_app,omitempty"`
	ForegroundTitle string   `json:"foreground_title,omitempty"`
}

type appTaskRequest struct {
	RequestID  string             `json:"request_id"`
	Action     string             `json:"action"` // "run" | "cancel"
	Message    string             `json:"message,omitempty"`
	TaskID     string             `json:"task_id,omitempty"`
	Escalation *appTaskEscalation `json:"escalation,omitempty"`
}

type appTaskReply struct {
	RequestID string `json:"request_id"`
	OK        bool   `json:"ok"`
	Queued    bool   `json:"queued,omitempty"`
	TaskID    string `json:"task_id,omitempty"`
	Backend   string `json:"backend,omitempty"`
	Reply     string `json:"reply"`
	Error     string `json:"error,omitempty"`
	ElapsedMS int64  `json:"elapsed_ms,omitempty"`
}

type appTaskUpdate struct {
	TaskID    string `json:"task_id"`
	Phase     string `json:"phase"` // "queued" | "running" | "completed" | "partially_completed" | "failed" | "cancelled" | "timed_out"
	Objective string `json:"objective,omitempty"`
	Progress  string `json:"progress,omitempty"`
	Result    string `json:"result,omitempty"`
	Backend   string `json:"backend,omitempty"`
}

func (b *bridge) sendAppTaskEnvelope(session *deviceSession, payload any) {
	if session == nil {
		return
	}
	select {
	case <-session.done:
		return
	default:
	}
	session.writeMu.Lock()
	defer session.writeMu.Unlock()
	_ = session.connection.SetWriteDeadline(time.Now().Add(3 * time.Second))
	_ = session.connection.WriteJSON(payload)
	_ = session.connection.SetWriteDeadline(time.Time{})
}

func (b *bridge) pushInspectorTrace(deviceID string, trace *inspectorTaskTrace) {
	if b.visualExecutor != nil || deviceID == "" || trace == nil {
		return
	}
	b.sessionsM.RLock()
	session := b.sessions[deviceID]
	b.sessionsM.RUnlock()
	if session == nil {
		return
	}
	b.sendAppTaskEnvelope(session, map[string]any{"inspector_trace": trace})
}

func (b *bridge) notifyBrowserTask(deviceID, taskID, phase, objective, progress, result string) {
	// Skip in mock/unit tests that inject visualExecutor directly.
	if b.visualExecutor != nil || deviceID == "" || taskID == "" {
		return
	}
	b.sessionsM.RLock()
	session := b.sessions[deviceID]
	b.sessionsM.RUnlock()
	if session == nil {
		return
	}
	b.sendAppTaskEnvelope(session, map[string]any{
		"app_task_update": appTaskUpdate{
			TaskID:    taskID,
			Phase:     phase,
			Objective: truncateUTF8(objective, 240),
			Progress:  truncateUTF8(progress, 240),
			Result:    truncateUTF8(result, 800),
			Backend:   "expaibr_dom",
		},
	})
}

func (b *bridge) handleAppTask(session *deviceSession, req appTaskRequest) {
	started := time.Now()
	reqID := strings.TrimSpace(req.RequestID)
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action == "" {
		action = "run"
	}

	reply := func(r appTaskReply) {
		r.RequestID = reqID
		if r.ElapsedMS == 0 {
			r.ElapsedMS = time.Since(started).Milliseconds()
		}
		b.sendAppTaskEnvelope(session, map[string]any{"app_task_reply": r})
	}

	if action == "cancel" {
		taskID := strings.TrimSpace(req.TaskID)
		if taskID == "" {
			reply(appTaskReply{OK: false, Error: "task_id is required to cancel"})
			return
		}
		task, err := b.visualTasks.getAny(taskID)
		if err != nil {
			reply(appTaskReply{OK: false, TaskID: taskID, Error: "task not found"})
			return
		}
		if task.deviceID != session.deviceID {
			reply(appTaskReply{OK: false, TaskID: taskID, Error: "task belongs to a different device"})
			return
		}
		cancelled := task.requestCancel(time.Now())
		if cancelled && task.snapshot().TaskKind != string(taskKindComplexBrowser) {
			go b.notifyVisualTaskCancel(task)
		}
		b.notifyBrowserTask(session.deviceID, taskID, "cancelled", task.snapshot().Objective, "Cancelled from ExperienceAI.", "")
		reply(appTaskReply{OK: cancelled, TaskID: taskID, Reply: "Cancellation requested."})
		return
	}

	if action == "correct" {
		taskID := strings.TrimSpace(req.TaskID)
		message := strings.TrimSpace(req.Message)
		if taskID == "" || message == "" || len(message) > maxVisualObjectiveBytes {
			reply(appTaskReply{OK: false, TaskID: taskID, Error: "task_id and message (1-4096 bytes) are required to correct"})
			return
		}
		task, err := b.visualTasks.getAny(taskID)
		if err != nil {
			reply(appTaskReply{OK: false, TaskID: taskID, Error: "task not found"})
			return
		}
		if task.deviceID != session.deviceID {
			reply(appTaskReply{OK: false, TaskID: taskID, Error: "task belongs to a different device"})
			return
		}
		if !task.pushCorrection(message) {
			reply(appTaskReply{OK: false, TaskID: taskID, Error: "task is no longer running"})
			return
		}
		b.notifyBrowserTask(session.deviceID, taskID, "running", task.snapshot().Objective, "Mid-task correction: "+truncateUTF8(message, 120), "")
		reply(appTaskReply{OK: true, TaskID: taskID, Backend: "expaibr_dom", Reply: "Correction applied to running task."})
		return
	}

	if action != "run" {
		reply(appTaskReply{OK: false, Error: "unsupported app_task action"})
		return
	}

	message := strings.TrimSpace(req.Message)
	if message == "" || len(message) > maxVisualObjectiveBytes {
		reply(appTaskReply{OK: false, Error: "message must contain 1-4096 bytes"})
		return
	}

	// L0 Preference memory save/recall (< 1 ms, 0 AI calls).
	if k, v, ok := parseServerSetPreference(message); ok {
		b.memoryTiers.setPreference(session.deviceID, k, v)
		reply(appTaskReply{OK: true, Backend: "memory", Reply: "Saved preferred " + k + ": " + v})
		return
	}
	if k, ok := parseServerGetPreference(message); ok {
		if v, found := b.memoryTiers.getPreference(session.deviceID, k); found {
			reply(appTaskReply{OK: true, Backend: "memory", Reply: "Your preferred " + k + " is " + v + "."})
		} else {
			reply(appTaskReply{OK: true, Backend: "memory", Reply: "No saved preference for " + k + " yet."})
		}
		return
	}

	// L0 Session memory repeat ("do that again", 0 AI calls, skips destructive calls).
	if serverRepeatRe.MatchString(message) {
		if last, found := b.memoryTiers.lastRepeatable(session.deviceID); found {
			ctx, cancel := context.WithTimeout(context.Background(), nativeRoutineDeadline)
			execFn := b.aiExecutor
			if execFn == nil {
				execFn = func(cCtx context.Context, devID string, cmd command) (commandReply, bool, error) {
					return b.sendCommand(cCtx, devID, cmd, nativeRoutineDeadline)
				}
			}
			out, cls, _ := b.executeUnifiedNativeCall(ctx, session.deviceID, last.Call, execFn)
			cancel()
			okVal := out.action.OK != nil && *out.action.OK
			b.memoryTiers.recordAction(session.deviceID, message, last.Call, okVal, out.action.Result)
			if !okVal {
				reply(appTaskReply{OK: false, Backend: "native", Error: firstNonEmpty(out.action.Result, string(cls))})
				return
			}
			reply(appTaskReply{OK: true, Backend: "native", Reply: firstNonEmpty(out.action.Result, "Repeated.")})
			return
		}
	}

	route := b.routeRequest(session.deviceID, message)
	classified := route.Classification

	// Fast path: single deterministic native commands, routines, and calculator (0 AI calls).
	if classified.HasNativeCall && len(classified.CompoundSteps) < 2 && (classified.Kind == taskKindNativeCommand || classified.Kind == taskKindNativeRoutine || classified.Kind == taskKindCalculator) {
		deadline := classified.Deadline
		if deadline <= 0 {
			deadline = nativeCommandDeadline
		}
		ctx, cancel := context.WithTimeout(context.Background(), deadline)
		execFn := b.aiExecutor
		if execFn == nil {
			execFn = func(cCtx context.Context, devID string, cmd command) (commandReply, bool, error) {
				return b.sendCommand(cCtx, devID, cmd, deadline)
			}
		}
		execStarted := time.Now()
		out, cls, _ := b.executeUnifiedNativeCall(ctx, session.deviceID, classified.NativeCall, execFn)
		execMS := time.Since(execStarted).Milliseconds()
		cancel()
		okVal := out.action.OK != nil && *out.action.OK
		traceID := "native-" + reqID
		if reqID == "" {
			traceID = "native-" + time.Now().Format("150405.000")
		}
		b.inspector.beginTask(traceID, session.deviceID, message, "L0:"+classified.NativeCall.Name, "L0", "native")
		b.inspector.recordStep(traceID, inspectorStep{
			Label:           "Intent routing",
			Operation:       "intent_routing",
			OK:              true,
			DurationMS:      route.RoutingLatencyMS,
			RouteReason:     string(route.ExecutionMethod),
			ExpectedOutcome: "deterministic_route",
			ObservedOutcome: classified.NativeCall.Name,
		})
		b.inspector.recordStep(traceID, inspectorStep{
			Label:           friendlyStepLabel(classified.NativeCall.Name, "native"),
			Operation:       classified.NativeCall.Name,
			OK:              okVal,
			DurationMS:      execMS,
			ExpectedOutcome: "action_executed",
			ObservedOutcome: firstNonEmpty(out.action.Result, string(cls)),
		})
		status := "completed"
		if !okVal {
			status = "failed"
		}
		if tr := b.inspector.finishTask(traceID, status, firstNonEmpty(out.action.Result, string(cls))); tr != nil {
			b.pushInspectorTrace(session.deviceID, tr)
		}
		if !okVal {
			reply(appTaskReply{OK: false, Backend: "native", Error: firstNonEmpty(out.action.Result, string(cls))})
			return
		}
		reply(appTaskReply{OK: true, Backend: "native", Reply: firstNonEmpty(out.action.Result, "Done.")})
		return
	}

	// Natural "write/draft/compose/generate <topic> in <app>" path:
	// Launch the target app in parallel with Gemini generation, then type multiline directly into it.
	if genPrompt, genApp, ok := parseGenerateAndTypeIntent(message); ok && (req.Escalation == nil || req.Escalation.Reason == "generate_and_write") {
		reply(b.runGenerateAndWriteTask(session.deviceID, message, genPrompt, genApp))
		return
	}

	// Compound, complex browser, visual task, or escalated local Windows task: execute asynchronously and stream live updates.
	if req.Escalation != nil || len(classified.CompoundSteps) >= 2 || classified.Kind == taskKindComplexBrowser || classified.Kind == taskKindVisualAutopilot {
		// Predictive context: prefetch browser tabs and awareness while setting up the async task.
		if shouldPrefetchBrowserContext(message) {
			b.PrefetchBrowserContext(session.deviceID)
		}
		callerID := callerFingerprint(b.token)
		key := "app-" + fingerprintChatRequest(reqID+"|"+message, session.deviceID, "in-app")
		localContext := ""
		if req.Escalation != nil && classified.Kind != taskKindComplexBrowser {
			var parts []string
			if len(req.Escalation.CompletedSteps) > 0 {
				parts = append(parts, "Completed locally: "+strings.Join(req.Escalation.CompletedSteps, "; "))
			}
			if req.Escalation.ForegroundTitle != "" {
				parts = append(parts, "Foreground: "+req.Escalation.ForegroundTitle)
			}
			if req.Escalation.WorldSummary != "" {
				parts = append(parts, truncateUTF8(req.Escalation.WorldSummary, 500))
			}
			if len(parts) > 0 {
				localContext = strings.Join(parts, " | ")
			}
		}
		task, created, err := b.visualTasks.create(callerID, session.deviceID, key, message, time.Now())
		if err != nil {
			reply(appTaskReply{OK: false, Error: "unable to reserve task: " + err.Error()})
			return
		}
		if localContext != "" {
			task.setLocalContext(localContext)
		}
		taskID := task.snapshot().TaskID
		if classified.Kind == taskKindComplexBrowser {
			task.setTaskKind(string(taskKindComplexBrowser), time.Now())
			task.setBackend("expaibr_dom", "in_app_complex_browser", time.Now())
		} else if req.Escalation != nil {
			tier := strings.ToLower(strings.TrimSpace(req.Escalation.PreferredTier))
			if tier != "terra" {
				tier = "luna"
			}
			task.setBackend("visual_autopilot", "local_escalation_"+tier, time.Now())
			task.setProvider(tier, time.Now())
		}
		if created {
			if err := b.visualTasks.enqueue(task, b.runVisualTask); err != nil {
				b.visualTasks.discard(task)
				reply(appTaskReply{OK: false, Error: "task queue is full"})
				return
			}
		}
		backend := "visual_autopilot"
		ack := "Running visual task in ExperienceAI."
		if classified.Kind == taskKindComplexBrowser {
			backend = "expaibr_dom"
			ack = "Running browser task in ExperienceAI."
			if classified.SiteName != "" {
				ack = "Running " + classified.SiteName + " task in ExperienceAI."
			}
		} else if req.Escalation != nil {
			ack = "Escalated to " + firstNonEmpty(req.Escalation.PreferredTier, "luna") + " in ExperienceAI."
		}
		if classified.Kind == taskKindComplexBrowser || len(classified.CompoundSteps) >= 2 {
			b.notifyBrowserTask(session.deviceID, taskID, "queued", message, ack, "")
		}
		reply(appTaskReply{OK: true, Queued: true, TaskID: taskID, Backend: backend, Reply: ack})
		return
	}

	// Ordinary Gemini reasoning (tool-free concise response).
	if b.ai == nil || strings.TrimSpace(b.ai.apiKey) == "" {
		reply(appTaskReply{OK: false, Backend: "gemini", Error: "AI provider is not configured on the server; direct site/native commands still work."})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), geminiTaskDeadline)
	defer cancel()
	res, _, err := b.ai.generateToolFree(ctx, b.ai.model, []geminiContent{textContent("user", message)},
		"Answer concisely in plain text. No markdown fences.", 400, 0)
	if err != nil {
		reply(appTaskReply{OK: false, Backend: "gemini", Error: err.Error()})
		return
	}
	text := ""
	if len(res.Candidates) > 0 {
		text = strings.TrimSpace(visibleText(res.Candidates[0].Content))
	}
	if text == "" {
		reply(appTaskReply{OK: false, Backend: "gemini", Error: "empty response from AI provider"})
		return
	}
	reply(appTaskReply{OK: true, Backend: "gemini", Reply: truncateUTF8(text, 1200)})
}

func (b *bridge) runGenerateAndWriteTask(deviceID, message, genPrompt, genApp string) appTaskReply {
	if b.ai == nil || strings.TrimSpace(b.ai.apiKey) == "" {
		return appTaskReply{OK: false, Backend: "gemini", Error: "AI provider is not configured on the server; direct site/native commands still work."}
	}
	ctx, cancel := context.WithTimeout(context.Background(), geminiTaskDeadline)
	defer cancel()
	execFn := b.aiExecutor
	if execFn == nil {
		execFn = func(cCtx context.Context, devID string, cmd command) (commandReply, bool, error) {
			return b.sendCommand(cCtx, devID, cmd, nativeCommandDeadline)
		}
	}

	type launchRes struct {
		ok  bool
		err string
	}
	var launchCh chan launchRes
	if genApp != "" {
		launchCh = make(chan launchRes, 1)
		go func() {
			lOut, _, _ := b.executeUnifiedNativeCall(ctx, deviceID, nativeCall("launch_application", map[string]any{"app": genApp}), execFn)
			okVal := lOut.action.OK != nil && *lOut.action.OK
			launchCh <- launchRes{ok: okVal, err: lOut.action.Result}
		}()
	}

	generated, _, _, genErr := b.ai.generateMultilineTextForTyping(ctx, genPrompt, siriDetailedRequestPattern.MatchString(message))
	if launchCh != nil {
		lr := <-launchCh
		if genErr == nil && !lr.ok {
			return appTaskReply{OK: false, Backend: "native", Error: firstNonEmpty(lr.err, "Could not open "+genApp+".")}
		}
	}
	if genErr != nil {
		return appTaskReply{OK: false, Backend: "gemini", Error: genErr.Error()}
	}

	typeArgs := map[string]any{"text": generated, "operation": "multiline"}
	if genApp != "" {
		typeArgs["app"] = genApp
	}
	typeStarted := time.Now()
	tOut, tCls, _ := b.executeUnifiedNativeCall(ctx, deviceID, nativeCall("type_text", typeArgs), execFn)
	typeMS := time.Since(typeStarted).Milliseconds()
	traceID := "gen-" + time.Now().Format("150405.000")
	b.inspector.beginTask(traceID, deviceID, message, "generate_and_write", "L3", "gemini+native")
	b.inspector.recordAICall(traceID, inspectorAICall{
		Provider:        "gemini",
		Model:           b.ai.model,
		Tier:            "L3",
		LatencyMS:       0,
		InputSummary:    genPrompt,
		OutputSummary:   truncateUTF8(generated, 200),
		ParseOutcome:    "ok",
	})
	tOK := tOut.action.OK != nil && *tOut.action.OK
	b.inspector.recordStep(traceID, inspectorStep{
		Label:           "Insert generated text",
		Operation:       "type_text",
		OK:              tOK,
		DurationMS:      typeMS,
		ExpectedOutcome: "multiline_text_inserted",
		ObservedOutcome: firstNonEmpty(tOut.action.Result, string(tCls)),
	})
	status := "completed"
	if !tOK {
		status = "failed"
	}
	if tr := b.inspector.finishTask(traceID, status, firstNonEmpty(tOut.action.Result, string(tCls))); tr != nil {
		b.pushInspectorTrace(deviceID, tr)
	}
	if !tOK {
		return appTaskReply{OK: false, Backend: "native", Error: firstNonEmpty(tOut.action.Result, string(tCls))}
	}
	targetName := firstNonEmpty(genApp, "active window")
	return appTaskReply{OK: true, Backend: "gemini+native", Reply: "Wrote into " + targetName + ":\n" + truncateUTF8(generated, 900)}
}
