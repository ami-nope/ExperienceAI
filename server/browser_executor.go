package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

type browserPlayback struct {
	Playing     bool    `json:"playing"`
	Paused      bool    `json:"paused"`
	ReadyState  int     `json:"readyState"`
	CurrentTime float64 `json:"currentTime"`
	Duration    float64 `json:"duration"`
	Advancing   bool    `json:"advancing"`
	SrcPresent  bool    `json:"srcPresent"`
}

type browserReplyData struct {
	Operation          string             `json:"operation"`
	ExecutionBackend   string             `json:"execution_backend"`
	ExtensionConnected *bool              `json:"extension_connected"`
	BrowserAuthorized  *bool              `json:"browser_authorized"`
	TabID              int                `json:"tab_id"`
	TransportMS        int64              `json:"transport_ms"`
	DomExecutionMS     int64              `json:"dom_execution_ms"`
	PageWaitMS         int64              `json:"page_wait_ms"`
	VerificationMS     int64              `json:"verification_ms"`
	FallbackReason     string             `json:"fallback_reason"`
	AlreadyCompleted   bool               `json:"already_completed"`
	PageTitle          string             `json:"page_title"`
	PageURL            string             `json:"page_url"`
	NavigationStatus   string             `json:"navigation_status"`
	VisibleText        string             `json:"visible_text"`
	SectionText        string             `json:"section_text"`
	Loading            bool               `json:"loading"`
	Playback           *browserPlayback   `json:"playback"`
	Headings           []struct {
		Level int    `json:"level"`
		Text  string `json:"text"`
	} `json:"headings"`
	Tabs []struct {
		ID     int    `json:"id"`
		Title  string `json:"title"`
		Origin string `json:"origin"`
		Active bool   `json:"active"`
	} `json:"tabs"`
	Elements []struct {
		Name    string `json:"name"`
		Role    string `json:"role"`
		Enabled bool   `json:"enabled"`
	} `json:"elements"`
}

func (b *bridge) execBrowser(ctx context.Context, deviceID string, cmd command) (commandReply, bool, error) {
	if b.visualExecutor != nil {
		return b.visualExecutor(ctx, deviceID, cmd)
	}
	if !validCommand(cmd) {
		return commandReply{}, false, errors.New("command is not allowlisted")
	}
	return b.sendCommandWithMode(ctx, deviceID, cmd, browserCommandTimeout, true)
}

func parseBrowserReplyData(raw json.RawMessage) browserReplyData {
	var data browserReplyData
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &data)
	}
	return data
}

func (b *bridge) logBrowserOperation(
	taskID, requestID, deviceID, routeReason, operation string,
	reply commandReply,
	data browserReplyData,
	inferenceRequests int,
	provider string,
	totalTokens int,
	terminationReason string,
	err error,
) {
	if b.logger == nil {
		return
	}
	backend := data.ExecutionBackend
	if backend == "" {
		backend = "expaibr_dom"
	}
	extConn := data.ExtensionConnected
	authOK := data.BrowserAuthorized
	if extConn == nil || authOK == nil {
		conn, auth, _ := b.deviceBrowserStatus(deviceID)
		if extConn == nil {
			c := conn
			extConn = &c
		}
		if authOK == nil {
			a := auth
			authOK = &a
		}
	}
	ok := reply.OK && err == nil
	outcome := "executed"
	if !ok {
		if reply.ErrorCode != "" {
			outcome = reply.ErrorCode
		} else if err != nil {
			outcome = "transport_error"
		} else {
			outcome = "failed"
		}
	}
	if terminationReason == "" && !ok {
		terminationReason = outcome
	}
	_ = b.logger.write(logRecord{
		Level:              "info",
		Event:              "browser_operation",
		Command:            "browser_dom_action",
		Operation:          operation,
		DeviceID:           deviceID,
		TaskID:             taskID,
		RequestID:          firstNonEmpty(requestID, reply.ID),
		OK:                 &ok,
		Message:            truncateUTF8(redactSensitiveText(reply.Message), 240),
		Provider:           provider,
		ExecutionBackend:   backend,
		RouteReason:        routeReason,
		ExtensionConnected: extConn,
		BrowserAuthorized:  authOK,
		TabID:              data.TabID,
		TransportMS:        data.TransportMS,
		DomExecutionMS:     data.DomExecutionMS,
		PageWaitMS:         data.PageWaitMS,
		VerificationMS:     data.VerificationMS,
		InferenceRequests:  &inferenceRequests,
		TotalTokens:        totalTokens,
		FallbackReason:     data.FallbackReason,
		Outcome:            outcome,
		TerminationReason:  terminationReason,
	})
}

func classifyStepError(ctx context.Context, err error, attempted, hasProgress bool) (state, reason string) {
	if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
		if !attempted {
			return "cancelled", "cancelled_before_dispatch"
		}
		return "cancelled", "cancelled"
	}
	if errors.Is(err, context.DeadlineExceeded) {
		if attempted {
			return "timed_out", "action_outcome_unknown"
		}
		return "timed_out", "step_timeout"
	}
	state = "failed"
	if hasProgress {
		state = "partially_completed"
	}
	if attempted {
		return state, "action_outcome_unknown"
	}
	return state, "transport_error"
}

func originHostMatches(rawURL, targetSite string) bool {
	u1, err1 := url.Parse(rawURL)
	u2, err2 := url.Parse(targetSite)
	if err1 != nil || err2 != nil || u1.Host == "" || u2.Host == "" {
		return false
	}
	h1 := strings.TrimPrefix(strings.ToLower(u1.Hostname()), "www.")
	h2 := strings.TrimPrefix(strings.ToLower(u2.Hostname()), "www.")
	return h1 == h2
}

func isSearchResultsPage(data browserReplyData) bool {
	lowerTitle := strings.ToLower(data.PageTitle)
	lowerURL := strings.ToLower(data.PageURL)
	if strings.Contains(lowerTitle, "search results") || strings.HasPrefix(lowerTitle, "search -") {
		return true
	}
	return strings.Contains(lowerURL, "search=") || strings.Contains(lowerURL, "/search") || strings.Contains(lowerURL, "/results")
}

func isMatchingDestinationPage(data browserReplyData, query string) bool {
	q := strings.ToLower(strings.TrimSpace(query))
	if q == "" || isSearchResultsPage(data) {
		return false
	}
	words := strings.Fields(q)
	if len(words) == 0 {
		return false
	}
	hay := strings.ToLower(data.PageTitle + " " + data.PageURL)
	for _, h := range data.Headings {
		hay += " " + strings.ToLower(h.Text)
	}
	matched := 0
	for _, w := range words {
		if len(w) >= 2 && strings.Contains(hay, w) {
			matched++
		}
	}
	return matched > 0 && matched >= len(words)/2+len(words)%2
}

func (b *bridge) runBrowserNativeTask(ctx context.Context, task *visualTask, c taskClassification) {
	status := task.snapshot()
	taskID := status.TaskID
	objective := status.Objective
	provider := "expaibr_dom"
	routeReason := "dedicated_browser_native_route"
	task.setTaskKind(string(taskKindComplexBrowser), time.Now())
	task.setBackend("expaibr_dom", routeReason, time.Now())
	task.setProvider(provider, time.Now())

	plan := compileExecutionPlan(objective, c, provider)
	plan.RequiredPermissions = []string{"browser_autopilot"}
	plan.Source = "browser_native_router"
	task.setPlan(plan, time.Now())

	cp := &taskCheckpoint{
		OriginalObjective:  objective,
		TaskKind:           string(taskKindComplexBrowser),
		RemainingSteps:     initialRemainingSteps(c),
		CompletionCriteria: c.CompletionCriteria,
		ActiveProvider:     provider,
		NextGoal:           objective,
		ExecutionMode:      "expaibr_dom",
		TargetApp:          "browser",
		UpdatedAt:          time.Now().UTC(),
	}
	task.setCheckpoint(cp, time.Now())

	var totalUsage tokenUsage
	inferenceRequests := 0
	var recordedSteps []workflowStep
	var lastData browserReplyData
	var verifiedParts []string

	execStep := func(stepCmd command, stepRoute string, stepProvider string) (commandReply, browserReplyData, bool, error) {
		if stepProvider == "" {
			stepProvider = "none"
		}
		if err := ctx.Err(); err != nil {
			b.logBrowserOperation(taskID, "", task.deviceID, stepRoute, stepCmd.Operation, commandReply{}, browserReplyData{}, inferenceRequests, stepProvider, totalUsage.TotalTokens, "cancelled_before_dispatch", err)
			task.addAction(chatAction{Name: "browser_dom_action", Outcome: "not_executed", Result: "Cancelled before dispatch."}, time.Now())
			return commandReply{}, browserReplyData{}, false, err
		}
		if err := task.waitIfPaused(ctx); err != nil {
			b.logBrowserOperation(taskID, "", task.deviceID, stepRoute, stepCmd.Operation, commandReply{}, browserReplyData{}, inferenceRequests, stepProvider, totalUsage.TotalTokens, "cancelled_before_dispatch", err)
			task.addAction(chatAction{Name: "browser_dom_action", Outcome: "not_executed", Result: "Cancelled before dispatch."}, time.Now())
			return commandReply{}, browserReplyData{}, false, err
		}
		stepCmd.TaskID = taskID
		stepCmd.Command = "browser_dom_action"
		if stepCmd.Browser == "" {
			stepCmd.Browser = "default"
		}
		task.setStatus("running", "Browser: "+stepCmd.Operation, time.Now())
		stepCtx, cancel := context.WithTimeout(ctx, browserCommandTimeout)
		reply, attempted, err := b.execBrowser(stepCtx, task.deviceID, stepCmd)
		cancel()

		// Propagate cancellation synchronously using a bounded, non-cancelled cleanup context
		// whenever an action was already dispatched and cancelled or timed out in flight.
		cancelledInFlight := errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled)
		timedOutInFlight := errors.Is(err, context.DeadlineExceeded)
		if attempted && (cancelledInFlight || timedOutInFlight) {
			cancelCtx, cancelCleanup := context.WithTimeout(context.Background(), 3*time.Second)
			_, _, _ = b.executeNativeCancel(cancelCtx, task.deviceID, taskID)
			cancelCleanup()
			if err == nil {
				err = ctx.Err()
				if err == nil {
					err = context.Canceled
				}
			}
		}

		data := parseBrowserReplyData(reply.Data)
		if data.ExecutionBackend != "" {
			task.setBackend(data.ExecutionBackend, stepRoute, time.Now())
		}
		term := ""
		if err != nil {
			if errors.Is(err, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) {
				if attempted {
					term = "cancelled"
				} else {
					term = "cancelled_before_dispatch"
				}
			} else if attempted {
				term = "action_outcome_unknown"
			} else {
				term = "transport_error"
			}
		} else if !reply.OK {
			term = firstNonEmpty(reply.ErrorCode, "action_verification_failed")
		}
		b.logBrowserOperation(taskID, reply.ID, task.deviceID, stepRoute, stepCmd.Operation, reply, data, inferenceRequests, stepProvider, totalUsage.TotalTokens, term, err)

		okVal := reply.OK && err == nil
		outcome := "executed"
		msg := reply.Message
		if err != nil {
			outcome = "not_executed"
			if attempted {
				outcome = "unknown"
			}
			msg = err.Error()
		} else if !reply.OK {
			outcome = "failed"
		}
		task.addAction(chatAction{Name: "browser_dom_action", Outcome: outcome, OK: &okVal, Result: truncateUTF8(msg, 240)}, time.Now())
		return reply, data, attempted, err
	}

	failTask := func(state, msg, reason string, cause error) {
		if state == "" {
			state = "failed"
		}
		if reason == "" {
			reason = state
		}
		cp.UpdatedAt = time.Now().UTC()
		task.setCheckpoint(cp, time.Now())
		task.finish(state, truncateUTF8(msg, 512), "", truncateUTF8(msg, 512), reason, provider, totalUsage, b.visualTasks.ttl, time.Now())
		b.logVisualTask(task)
	}

	completeTask := func(reply, usedModel string) {
		task.finish("completed", "Task completed.", reply, "", "completed", usedModel, totalUsage, b.visualTasks.ttl, time.Now())
		b.logVisualTask(task)
	}

	// Priority B: Reuse enabled verified browser workflow memory before invoking AI planning.
	if b.workflows != nil && !liveRead.MatchString(objective) && c.SearchQuery == "" && !c.WantsPlay {
		if wf, matched := b.workflows.Match(objective); matched && wf.ObjectivePattern == normalizeWorkflowPattern(objective) {
			task.setWorkflowID(wf.ID, time.Now())
			task.setStatus("running", "Revalidating saved EXPaiBr workflow.", time.Now())
			replayed := b.replayBrowserWorkflow(ctx, task, wf, cp, execStep)
			if replayed {
				b.workflows.RecordOutcome(wf.ID, true)
				cp.RemainingSteps = nil
				cp.UpdatedAt = time.Now().UTC()
				task.setCheckpoint(cp, time.Now())
				reply := "Completed remembered browser workflow via EXPaiBr."
				task.metrics(func(m *hybridMetrics) {
					m.Evidence = cp.LastVerifiedState
					m.Verified = len(cp.CompletedSteps)
					m.Step = "completed"
				})
				completeTask(reply, "workflow-memory")
				return
			}
			b.workflows.RecordOutcome(wf.ID, false)
			if errors.Is(ctx.Err(), context.Canceled) {
				failTask("cancelled", "Browser workflow was cancelled.", "cancelled", ctx.Err())
				return
			}
			if cp.Uncertain {
				failTask("failed", "Workflow action outcome is unknown; stopped without retry.", "action_outcome_unknown", errMissingEvidence)
				return
			}
			// Fall through only if no unsafe uncertain action occurred.
		}
	}

	// Priority A: Deterministic browser-native execution for structured site/profile/search/click/article/play/section workflows.
	targetSection := c.TargetSection
	if targetSection == "" && c.WantsGlossary {
		targetSection = "glossary"
	}
	hasDeterministicGoal := c.TargetSite != "" || c.ProfileName != "" || c.SearchQuery != "" || c.ClickTarget != "" || c.WantsShowPage || c.WantsPlay || targetSection != ""
	hasSubAction := c.ProfileName != "" || c.SearchQuery != "" || c.ClickTarget != "" || c.WantsPlay || targetSection != "" || c.WantsShowPage
	if hasDeterministicGoal {
		// Step 1: Resolve or navigate to target site tab without stealing Windows foreground focus.
		if c.TargetSite != "" {
			tabsReply, tabsData, attempted, err := execStep(command{Operation: "list_tabs"}, "deterministic_tab_resolution", "none")
			if err != nil {
				state, reason := classifyStepError(ctx, err, attempted, len(cp.CompletedSteps) > 0)
				failTask(state, "Could not list browser tabs: "+err.Error(), reason, err)
				return
			}
			if !tabsReply.OK {
				failTask("failed", tabsReply.Message, firstNonEmpty(tabsReply.ErrorCode, "extension_unavailable"), errors.New(tabsReply.Message))
				return
			}
			var targetTabID int
			var targetActive bool
			for _, tb := range tabsData.Tabs {
				if originHostMatches(tb.Origin, c.TargetSite) {
					targetTabID = tb.ID
					targetActive = tb.Active
					break
				}
			}
			if targetTabID > 0 {
				if !targetActive {
					swReply, swData, swAttempted, swErr := execStep(command{Operation: "switch_tab", Value: targetTabID}, "deterministic_tab_switch", "none")
					if swErr != nil {
						state, reason := classifyStepError(ctx, swErr, swAttempted, len(cp.CompletedSteps) > 0)
						failTask(state, "Could not switch to existing tab: "+swErr.Error(), reason, swErr)
						return
					}
					if !swReply.OK {
						failTask("failed", swReply.Message, firstNonEmpty(swReply.ErrorCode, "target_tab_unavailable"), errors.New(swReply.Message))
						return
					}
					lastData = swData
				}
				cp.CurrentWindow = c.TargetSite
				cp.CompletedSteps = append(cp.CompletedSteps, "browser_dom_action:resolve_tab")
				verifiedParts = append(verifiedParts, "Reused "+c.TargetSite+" tab")
			} else {
				navReply, navData, navAttempted, navErr := execStep(command{Operation: "navigate", URL: c.TargetSite}, "deterministic_navigate", "none")
				if navErr != nil {
					state, reason := classifyStepError(ctx, navErr, navAttempted, len(cp.CompletedSteps) > 0)
					failTask(state, "Navigation failed: "+navErr.Error(), reason, navErr)
					return
				}
				if !navReply.OK {
					failTask("failed", navReply.Message, firstNonEmpty(navReply.ErrorCode, "navigation_failed"), errors.New(navReply.Message))
					return
				}
				if navData.PageURL != "" && !originHostMatches(navData.PageURL, c.TargetSite) {
					failTask("failed", "Browser navigated to an unexpected origin: "+navData.PageURL, "action_verification_failed", errMissingEvidence)
					return
				}
				lastData = navData
				cp.CurrentWindow = c.TargetSite
				cp.CompletedSteps = append(cp.CompletedSteps, "browser_dom_action:navigate")
				verifiedParts = append(verifiedParts, "Opened "+c.TargetSite)
				recordedSteps = append(recordedSteps, workflowStep{Command: "browser_dom_action", Operation: "navigate", URL: c.TargetSite, VerifyRule: "page_transition"})
			}
			cp.RemainingSteps = removeFirstStep(cp.RemainingSteps, "navigate")
			cp.LastVerifiedState = truncateUTF8(lastData.PageTitle+" "+lastData.PageURL, 200)
			cp.UpdatedAt = time.Now().UTC()
			task.setCheckpoint(cp, time.Now())
		}

		// Step 2: Select profile (skips cleanly if profile is already selected).
		if c.ProfileName != "" {
			profReply, profData, profAttempted, profErr := execStep(command{Operation: "select_profile", Target: c.ProfileName}, "deterministic_select_profile", "none")
			if profErr != nil {
				state, reason := classifyStepError(ctx, profErr, profAttempted, len(cp.CompletedSteps) > 0)
				failTask(state, "Profile selection stopped: "+profErr.Error(), reason, profErr)
				return
			}
			if !profReply.OK {
				state := "failed"
				if len(cp.CompletedSteps) > 0 {
					state = "partially_completed"
				}
				failTask(state, profReply.Message, firstNonEmpty(profReply.ErrorCode, "dom_element_not_found"), errors.New(profReply.Message))
				return
			}
			lastData = profData
			cp.CompletedSteps = append(cp.CompletedSteps, "browser_dom_action:select_profile")
			cp.RemainingSteps = removeFirstStep(cp.RemainingSteps, "select_profile")
			if profData.AlreadyCompleted {
				verifiedParts = append(verifiedParts, "Profile "+c.ProfileName+" already selected")
			} else {
				verifiedParts = append(verifiedParts, "Selected profile "+c.ProfileName)
				recordedSteps = append(recordedSteps, workflowStep{Command: "browser_dom_action", Operation: "select_profile", SelectorName: c.ProfileName, VerifyRule: "page_transition"})
			}
			cp.LastVerifiedState = truncateUTF8(profReply.Message, 200)
			cp.UpdatedAt = time.Now().UTC()
			task.setCheckpoint(cp, time.Now())
		}

		// Step 2b: Explicit click target when requested directly (e.g. "open Netflix and click MissingBtn").
		if c.ClickTarget != "" && c.SearchQuery == "" && !c.WantsShowPage {
			clkReply, clkData, clkAttempted, clkErr := execStep(command{Operation: "click_element", Target: c.ClickTarget}, "deterministic_click", "none")
			if clkErr != nil {
				state, reason := classifyStepError(ctx, clkErr, clkAttempted, len(cp.CompletedSteps) > 0)
				failTask(state, "Click stopped: "+clkErr.Error(), reason, clkErr)
				return
			}
			if !clkReply.OK {
				state := "failed"
				if len(cp.CompletedSteps) > 0 {
					state = "partially_completed"
				}
				failTask(state, clkReply.Message, firstNonEmpty(clkReply.ErrorCode, "dom_element_not_found"), errors.New(clkReply.Message))
				return
			}
			lastData = clkData
			cp.CompletedSteps = append(cp.CompletedSteps, "browser_dom_action:click_element")
			verifiedParts = append(verifiedParts, "Clicked "+c.ClickTarget)
			cp.LastVerifiedState = truncateUTF8(clkReply.Message, 200)
			cp.UpdatedAt = time.Now().UTC()
			task.setCheckpoint(cp, time.Now())
		}

		// Step 3: Search for requested query.
		if c.SearchQuery != "" {
			sReply, sData, sAttempted, sErr := execStep(command{Operation: "search", Query: c.SearchQuery}, "deterministic_search", "none")
			if sErr != nil {
				state, reason := classifyStepError(ctx, sErr, sAttempted, len(cp.CompletedSteps) > 0)
				failTask(state, "Search stopped: "+sErr.Error(), reason, sErr)
				return
			}
			if !sReply.OK {
				state := "failed"
				if len(cp.CompletedSteps) > 0 {
					state = "partially_completed"
				}
				failTask(state, sReply.Message, firstNonEmpty(sReply.ErrorCode, "dom_element_not_found"), errors.New(sReply.Message))
				return
			}
			lastData = sData
			cp.CompletedSteps = append(cp.CompletedSteps, "browser_dom_action:search")
			cp.RemainingSteps = removeFirstStep(cp.RemainingSteps, "search")
			verifiedParts = append(verifiedParts, "Searched for "+c.SearchQuery)
			cp.LastVerifiedState = truncateUTF8(sReply.Message, 200)
			cp.UpdatedAt = time.Now().UTC()
			task.setCheckpoint(cp, time.Now())
		}

		// Step 4: Open matching article/show details page when requested (individually verified).
		if c.WantsShowPage || c.WantsPlay {
			if isMatchingDestinationPage(lastData, c.SearchQuery) {
				cp.CompletedSteps = append(cp.CompletedSteps, "browser_dom_action:verify_destination")
				verifiedParts = append(verifiedParts, "Opened "+firstNonEmpty(lastData.PageTitle, c.SearchQuery))
				cp.LastVerifiedState = truncateUTF8(lastData.PageTitle+" "+lastData.PageURL, 200)
				cp.UpdatedAt = time.Now().UTC()
				task.setCheckpoint(cp, time.Now())
			} else {
				elements := lastData.Elements
				if len(elements) == 0 {
					findReply, findData, findAttempted, findErr := execStep(command{Operation: "find_elements"}, "deterministic_find_result", "none")
					if findErr != nil && (errors.Is(findErr, context.Canceled) || errors.Is(ctx.Err(), context.Canceled)) {
						state, reason := classifyStepError(ctx, findErr, findAttempted, len(cp.CompletedSteps) > 0)
						failTask(state, "Element lookup cancelled: "+findErr.Error(), reason, findErr)
						return
					}
					if findErr == nil && findReply.OK {
						elements = findData.Elements
						lastData = findData
					}
				}
				var exactMatches []string
				var matching []string
				lowerQ := strings.ToLower(strings.TrimSpace(c.SearchQuery))
				for _, el := range elements {
					if !el.Enabled || strings.TrimSpace(el.Name) == "" || containsCredentialKeyword(el.Name) {
						continue
					}
					if el.Role != "link" && el.Role != "button" && el.Role != "ControlType.Hyperlink" && el.Role != "ControlType.Button" {
						continue
					}
					trimmedName := strings.TrimSpace(el.Name)
					lowerName := strings.ToLower(trimmedName)
					if lowerQ != "" && lowerName == lowerQ {
						exactMatches = append(exactMatches, trimmedName)
					}
					if lowerQ != "" && strings.Contains(lowerName, lowerQ) {
						matching = append(matching, trimmedName)
					}
				}
				if len(exactMatches) == 1 {
					matching = exactMatches
				}
				if len(matching) == 0 {
					failTask("partially_completed", "Search results loaded, but no matching article/title link was found for "+c.SearchQuery+".", "dom_element_not_found", errMissingEvidence)
					return
				}
				chosen := ""
				stepProv := "none"
				if len(matching) == 1 {
					chosen = matching[0]
				} else if len(matching) <= 12 && b.visualAICfg.decisionsEnabled && b.visualAICfg.terraEnabled() {
					// Priority C: Luna Decisions ONLY for ambiguous bounded choices.
					criteria := map[string]string{"stop": "No unambiguous match"}
					for i, label := range matching {
						criteria[fmt.Sprintf("m%d", i)] = label
					}
					budget := visualTokenBudget{
						maxRequests:    max(1, b.aiConfig.maxVisualRequests),
						maxInputTokens: max(1000, b.aiConfig.maxVisualInputTokens),
						maxTotalTokens: max(1500, b.aiConfig.maxVisualTotalTokens),
					}
					dRun := visualTaskRun{}
					inferenceRequests++
					answers, dErr := b.decide(ctx, task, &budget, &dRun, "Select the result matching: "+c.SearchQuery, map[string]choiceQuestion{
						"result": {Type: "choice", Instructions: "Select one matching title control or stop", Criteria: criteria},
					})
					totalUsage.PromptTokens += dRun.usage.PromptTokens
					totalUsage.CandidateTokens += dRun.usage.CandidateTokens
					totalUsage.TotalTokens += dRun.usage.TotalTokens
					if dErr == nil {
						pick := answers["result"].Choice
						if pick != "stop" && criteria[pick] != "" {
							chosen = criteria[pick]
							stepProv = "luna_decisions"
							provider = "luna_decisions"
							task.setProvider("luna_decisions", time.Now())
						}
					}
				} else if len(exactMatches) > 0 {
					chosen = exactMatches[0]
				} else {
					chosen = matching[0]
				}
				if chosen == "" {
					failTask("partially_completed", "Multiple ambiguous search results found for "+c.SearchQuery+".", "action_verification_failed", errMissingEvidence)
					return
				}
				clickReply, clickData, clickAttempted, clickErr := execStep(command{Operation: "click_element", Target: chosen}, "deterministic_open_result", stepProv)
				if clickErr != nil {
					state, reason := classifyStepError(ctx, clickErr, clickAttempted, len(cp.CompletedSteps) > 0)
					failTask(state, "Opening search result stopped: "+clickErr.Error(), reason, clickErr)
					return
				}
				if !clickReply.OK {
					failTask("partially_completed", clickReply.Message, firstNonEmpty(clickReply.ErrorCode, "dom_element_not_found"), errors.New(clickReply.Message))
					return
				}
				if isSearchResultsPage(clickData) {
					failTask("partially_completed", "Clicked "+chosen+", but the browser remained on the search results page.", "action_verification_failed", errMissingEvidence)
					return
				}
				lastData = clickData
				cp.CompletedSteps = append(cp.CompletedSteps, "browser_dom_action:click_element")
				verifiedParts = append(verifiedParts, "Opened "+chosen)
				cp.LastVerifiedState = truncateUTF8(clickReply.Message, 200)
				cp.UpdatedAt = time.Now().UTC()
				task.setCheckpoint(cp, time.Now())
			}
		}

		// Step 5: Verify actual video playback when requested. Never claim success merely from clicking Play.
		if c.WantsPlay {
			playReply, playData, playAttempted, playErr := execStep(command{Operation: "play_media", Target: "Play"}, "deterministic_play_verify", "none")
			if playErr != nil {
				state, reason := classifyStepError(ctx, playErr, playAttempted, len(cp.CompletedSteps) > 0)
				failTask(state, "Playback verification stopped: "+playErr.Error(), reason, playErr)
				return
			}
			if !playReply.OK {
				failTask("partially_completed", "Could not verify playback: "+playReply.Message, firstNonEmpty(playReply.ErrorCode, "action_verification_failed"), errors.New(playReply.Message))
				return
			}
			if playData.Playback == nil || !playData.Playback.Playing || playData.Playback.Paused || playData.Playback.ReadyState < 2 || !playData.Playback.Advancing {
				failTask("partially_completed", "Play was attempted, but video playback is not actively advancing (may require sign-in, DRM, or autoplay approval).", "action_verification_failed", errMissingEvidence)
				return
			}
			lastData = playData
			cp.CompletedSteps = append(cp.CompletedSteps, "browser_dom_action:play_media")
			if playData.AlreadyCompleted {
				verifiedParts = append(verifiedParts, fmt.Sprintf("Already playing (%.1fs)", playData.Playback.CurrentTime))
			} else {
				verifiedParts = append(verifiedParts, fmt.Sprintf("Verified playback (%.1fs, readyState=%d)", playData.Playback.CurrentTime, playData.Playback.ReadyState))
			}
			cp.LastVerifiedState = fmt.Sprintf("playing currentTime=%.1f readyState=%d", playData.Playback.CurrentTime, playData.Playback.ReadyState)
			cp.UpdatedAt = time.Now().UTC()
			task.setCheckpoint(cp, time.Now())
		}

		// Step 6: Locate and read requested section (e.g. history, glossary) when requested.
		if targetSection != "" {
			gReply, gData, gAttempted, gErr := execStep(command{Operation: "find_section", Target: targetSection}, "deterministic_find_section", "none")
			if gErr != nil {
				state, reason := classifyStepError(ctx, gErr, gAttempted, len(cp.CompletedSteps) > 0)
				failTask(state, "Could not locate "+targetSection+" section: "+gErr.Error(), reason, gErr)
				return
			}
			if !gReply.OK {
				failTask("partially_completed", "Could not locate "+targetSection+" section: "+gReply.Message, firstNonEmpty(gReply.ErrorCode, "dom_element_not_found"), errMissingEvidence)
				return
			}
			lastData = gData
			cp.CompletedSteps = append(cp.CompletedSteps, "browser_dom_action:find_section")
			if strings.TrimSpace(gData.SectionText) != "" {
				verifiedParts = append(verifiedParts, truncateUTF8(gData.SectionText, 600))
			} else {
				verifiedParts = append(verifiedParts, gReply.Message)
			}
		}

		if !hasSubAction && c.TargetSite != "" {
			// Only tab navigation matched deterministically; do not falsely mark a multi-step objective complete.
			if b.ai != nil && strings.TrimSpace(b.ai.apiKey) != "" {
				// Fall through to Priority D planner below with navigate already completed in cp.
			} else {
				failTask("partially_completed", "Opened "+c.TargetSite+", but the remaining browser steps require a configured planner.", "unsupported_operation", errMissingEvidence)
				return
			}
		} else {
			if b.workflows != nil && len(recordedSteps) > 0 && !c.WantsPlay && c.SearchQuery == "" {
				if saved, ok := b.workflows.SaveFromRun(objective, firstNonEmpty(cp.CurrentWindow, "EXPaiBr"), recordedSteps); ok {
					task.setWorkflowID(saved.ID, time.Now())
				}
			}

			cp.RemainingSteps = nil
			cp.UpdatedAt = time.Now().UTC()
			task.setCheckpoint(cp, time.Now())
			reply := strings.Join(verifiedParts, ". ")
			if reply == "" {
				reply = firstNonEmpty(lastData.VisibleText, "Completed browser task via EXPaiBr.")
			}
			task.metrics(func(m *hybridMetrics) {
				m.Evidence = reply
				m.Verified = len(cp.CompletedSteps)
				m.Step = "completed"
				m.FPS = 0
			})
			completeTask(reply, provider)
			return
		}
	}

	// Priority D: Bounded single-plan browser planning (ONLY when deterministic steps were insufficient).
	if b.ai != nil && strings.TrimSpace(b.ai.apiKey) != "" {
		task.setStatus("running", "Planning browser workflow.", time.Now())
		inferenceRequests++
		planned, plannerModel, plannerUsage, planErr := b.ai.planComplexTask(ctx, objective)
		totalUsage.PromptTokens += plannerUsage.PromptTokens
		totalUsage.CandidateTokens += plannerUsage.CandidateTokens
		totalUsage.TotalTokens += plannerUsage.TotalTokens
		totalUsage.ThoughtsTokens += plannerUsage.ThoughtsTokens
		if planErr == nil {
			provider = "gemini"
			task.setProvider(provider, time.Now())
			if executable, ok := compileBrowserSteps(planned, c); ok {
				for _, s := range executable.Steps {
					if s.ID == "verify_outcome" {
						continue
					}
					stepReply, stepData, attempted, err := execStep(s.validated, "planned_browser_step", "gemini")
					if err != nil {
						state, reason := classifyStepError(ctx, err, attempted, len(cp.CompletedSteps) > 0)
						failTask(state, "Planned browser step stopped: "+err.Error(), reason, err)
						return
					}
					if !stepReply.OK {
						failTask("partially_completed", stepReply.Message, firstNonEmpty(stepReply.ErrorCode, "action_verification_failed"), errors.New(stepReply.Message))
						return
					}
					lastData = stepData
					cp.CompletedSteps = append(cp.CompletedSteps, browserStepKey(s.validated))
					verifiedParts = append(verifiedParts, truncateUTF8(stepReply.Message, 160))
				}
				if b.costLedger != nil && plannerUsage.TotalTokens > 0 {
					b.costLedger.RecordUsage(usageRecord{
						Provider: "gemini", Model: plannerModel, Event: "browser_planning", TaskID: taskID,
						InputTokens: plannerUsage.PromptTokens, OutputTokens: plannerUsage.CandidateTokens,
						ReasoningTokens: plannerUsage.ThoughtsTokens, Outcome: "planned",
					})
				}
				cp.RemainingSteps = nil
				cp.UpdatedAt = time.Now().UTC()
				task.setCheckpoint(cp, time.Now())
				reply := strings.Join(verifiedParts, ". ")
				completeTask(reply, plannerModel)
				return
			}
		}
	}

	failTask("failed", "No browser-native plan matched this request. EXPaiBr did not fall back to desktop screenshots.", "unsupported_operation", errMissingEvidence)
}

func (b *bridge) replayBrowserWorkflow(
	ctx context.Context,
	task *visualTask,
	wf *savedWorkflow,
	checkpoint *taskCheckpoint,
	execStep func(command, string, string) (commandReply, browserReplyData, bool, error),
) bool {
	if len(wf.Steps) == 0 {
		return false
	}
	for _, step := range wf.Steps {
		if step.Command != "browser_dom_action" {
			return false
		}
	}
	for idx, step := range wf.Steps {
		if err := ctx.Err(); err != nil {
			return false
		}
		if step.Operation == "select_profile" || step.Operation == "click_element" {
			label := firstNonEmpty(step.SelectorName, step.Target)
			if label == "" || !strings.Contains(strings.ToLower(checkpoint.OriginalObjective), strings.ToLower(label)) {
				return false
			}
			findReply, _, _, err := execStep(command{Operation: "find_elements"}, "workflow_revalidate", "none")
			if err != nil || !findReply.OK || !hasUniqueBrowserControl(findReply.Data, label) {
				return false
			}
		}
		cmd := command{
			Operation:   step.Operation,
			Target:      firstNonEmpty(step.Target, step.SelectorName),
			URL:         step.URL,
			ElementName: step.SelectorName,
			Progress:    fmt.Sprintf("Replaying browser step %d/%d.", idx+1, len(wf.Steps)),
		}
		reply, _, attempted, err := execStep(cmd, "workflow_memory_replay", "none")
		if err != nil || !reply.OK {
			checkpoint.Uncertain = attempted && visualCommandMutatesDesktop(command{Command: "browser_dom_action", Operation: step.Operation})
			return false
		}
		checkpoint.CompletedSteps = append(checkpoint.CompletedSteps, "browser_dom_action:"+step.Operation)
		checkpoint.LastVerifiedState = truncateUTF8(reply.Message, 200)
		checkpoint.UpdatedAt = time.Now().UTC()
		task.setCheckpoint(checkpoint, time.Now())
	}
	return true
}
