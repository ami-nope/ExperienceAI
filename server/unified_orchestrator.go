package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Consistent Phase 2.1 task lifecycle states across Siri, Chat, Windows App,
// EXPaiBr, and Tasks API.
const (
	phaseQueued             = "queued"
	phasePlanning           = "planning"
	phaseObserving          = "observing"
	phaseExecuting          = "executing"
	phaseVerifying          = "verifying"
	phaseRecovering         = "recovering"
	phaseWaitingForUser     = "waiting_for_user"
	phaseCompleted          = "completed"
	phasePartiallyCompleted = "partially_completed"
	phaseFailed             = "failed"
	phaseCancelled          = "cancelled"
)

// executionMethod is selected independently from AI provider (Level 0-3).
type executionMethod string

const (
	execNativeWindows   executionMethod = "native_windows"
	execUIAutomation    executionMethod = "ui_automation"
	execBrowserDOM      executionMethod = "browser_dom"
	execVisualPointer   executionMethod = "visual_pointer"
	execReadOnlyObserve executionMethod = "read_only_observe"
	execWorkflowReplay  executionMethod = "workflow_replay"
)

// outcomeClass classifies every execution attempt across native, UIA, visual,
// and browser backends into one shared 11-state taxonomy.
type outcomeClass string

const (
	outcomeVerifiedSuccess         outcomeClass = "verified_success"
	outcomePreDispatchFailure      outcomeClass = "pre_dispatch_failure"
	outcomeStaleObservation        outcomeClass = "stale_observation"
	outcomeMissingTarget           outcomeClass = "missing_target"
	outcomeAmbiguousTarget         outcomeClass = "ambiguous_target"
	outcomeLoadingUnavailable      outcomeClass = "loading_unavailable"
	outcomePostconditionUnsatisfied outcomeClass = "postcondition_unsatisfied"
	outcomeUnknownExecution        outcomeClass = "unknown_execution"
	outcomePermissionFailure       outcomeClass = "permission_failure"
	outcomeCancelled               outcomeClass = "cancelled"
	outcomeBudgetExhausted         outcomeClass = "budget_exhausted"
)

// capabilitySpec describes one validated, typed capability in the shared
// ExperienceAI registry. No shell, arbitrary code, or credential extraction.
type capabilitySpec struct {
	Name                   string          `json:"name"`
	Operation              string          `json:"operation,omitempty"`
	SupportedArgs          []string        `json:"supported_args"`
	Backend                executionMethod `json:"backend"`
	RequiredAuth           string          `json:"required_auth"`
	Preconditions          []string        `json:"preconditions"`
	ExpectedPostconditions []string        `json:"expected_postconditions"`
	MutatesState           bool            `json:"mutates_state"`
	RetryAllowed           bool            `json:"retry_allowed"`
	Timeout                time.Duration   `json:"timeout"`
	CancellationBehavior   string          `json:"cancellation_behavior"`
	VerificationMethod     string          `json:"verification_method"`
}

func defaultCapabilityRegistry() []capabilitySpec {
	return []capabilitySpec{
		{
			Name: "ping", SupportedArgs: nil, Backend: execReadOnlyObserve,
			RequiredAuth: "device_token", Preconditions: []string{"device_connected"},
			ExpectedPostconditions: []string{"pong_received"}, MutatesState: false, RetryAllowed: true,
			Timeout: nativeCommandDeadline, CancellationBehavior: "immediate", VerificationMethod: "reply_ok",
		},
		{
			Name: "get_status", SupportedArgs: nil, Backend: execReadOnlyObserve,
			RequiredAuth: "device_token", Preconditions: []string{"device_connected"},
			ExpectedPostconditions: []string{"system_stats_read"}, MutatesState: false, RetryAllowed: true,
			Timeout: nativeCommandDeadline, CancellationBehavior: "immediate", VerificationMethod: "reply_ok",
		},
		{
			Name: "list_applications", SupportedArgs: nil, Backend: execReadOnlyObserve,
			RequiredAuth: "device_token", Preconditions: []string{"device_connected"},
			ExpectedPostconditions: []string{"installed_apps_listed"}, MutatesState: false, RetryAllowed: true,
			Timeout: nativeCommandDeadline, CancellationBehavior: "immediate", VerificationMethod: "reply_ok",
		},
		{
			Name: "launch_application", SupportedArgs: []string{"app"}, Backend: execNativeWindows,
			RequiredAuth: "device_token", Preconditions: []string{"app_resolved"},
			ExpectedPostconditions: []string{"native_launch_confirmed"}, MutatesState: true, RetryAllowed: false,
			Timeout: nativeCommandDeadline, CancellationBehavior: "cancel_before_dispatch", VerificationMethod: "process_or_window_detected",
		},
		{
			Name: "window_action", Operation: "list", SupportedArgs: []string{"operation"}, Backend: execReadOnlyObserve,
			RequiredAuth: "device_token", Preconditions: []string{"device_connected"},
			ExpectedPostconditions: []string{"windows_listed"}, MutatesState: false, RetryAllowed: true,
			Timeout: nativeCommandDeadline, CancellationBehavior: "immediate", VerificationMethod: "reply_ok",
		},
		{
			Name: "window_action", Operation: "focus|minimize|maximize|restore|snap|switch|close", SupportedArgs: []string{"operation", "app", "position", "direction"}, Backend: execNativeWindows,
			RequiredAuth: "device_token", Preconditions: []string{"window_exists"},
			ExpectedPostconditions: []string{"state_change_verified"}, MutatesState: true, RetryAllowed: false,
			Timeout: nativeCommandDeadline, CancellationBehavior: "cancel_before_dispatch", VerificationMethod: "window_state_check",
		},
		{
			Name: "calculator_action", SupportedArgs: []string{"expression"}, Backend: execNativeWindows,
			RequiredAuth: "device_token", Preconditions: []string{"valid_arithmetic_expression"},
			ExpectedPostconditions: []string{"state_change_verified"}, MutatesState: true, RetryAllowed: false,
			Timeout: calculatorDeadline, CancellationBehavior: "cancel_in_flight", VerificationMethod: "calculator_display_readback",
		},
		{
			Name: "calculator_read_display", SupportedArgs: nil, Backend: execReadOnlyObserve,
			RequiredAuth: "device_token", Preconditions: []string{"calculator_running"},
			ExpectedPostconditions: []string{"display_read"}, MutatesState: false, RetryAllowed: true,
			Timeout: nativeCommandDeadline, CancellationBehavior: "immediate", VerificationMethod: "uia_readback",
		},
		{
			Name: "audio_control", SupportedArgs: []string{"target", "operation", "value", "endpoint_id"}, Backend: execNativeWindows,
			RequiredAuth: "device_token", Preconditions: []string{"audio_endpoint_present"},
			ExpectedPostconditions: []string{"state_change_verified"}, MutatesState: true, RetryAllowed: true,
			Timeout: nativeCommandDeadline, CancellationBehavior: "immediate", VerificationMethod: "endpoint_readback",
		},
		{
			Name: "media_control", SupportedArgs: []string{"operation", "app"}, Backend: execNativeWindows,
			RequiredAuth: "device_token", Preconditions: []string{"media_session_present"},
			ExpectedPostconditions: []string{"state_change_verified"}, MutatesState: true, RetryAllowed: false,
			Timeout: nativeCommandDeadline, CancellationBehavior: "immediate", VerificationMethod: "reply_ok",
		},
		{
			Name: "spotify_play", SupportedArgs: []string{"query"}, Backend: execNativeWindows,
			RequiredAuth: "device_token", Preconditions: []string{"device_connected"},
			ExpectedPostconditions: []string{"state_change_verified"}, MutatesState: true, RetryAllowed: false,
			Timeout: nativeRoutineDeadline, CancellationBehavior: "cancel_in_flight", VerificationMethod: "reply_ok",
		},
		{
			Name: "display_action", SupportedArgs: []string{"operation", "display_index", "value"}, Backend: execNativeWindows,
			RequiredAuth: "device_token", Preconditions: []string{"supported_display_backend"},
			ExpectedPostconditions: []string{"state_change_verified"}, MutatesState: true, RetryAllowed: true,
			Timeout: nativeCommandDeadline, CancellationBehavior: "immediate", VerificationMethod: "brightness_readback",
		},
		{
			Name: "take_screenshot", SupportedArgs: []string{"app"}, Backend: execReadOnlyObserve,
			RequiredAuth: "device_token", Preconditions: []string{"device_connected"},
			ExpectedPostconditions: []string{"screenshot_saved_and_copied"}, MutatesState: false, RetryAllowed: true,
			Timeout: nativeRoutineDeadline, CancellationBehavior: "immediate", VerificationMethod: "file_and_clipboard_verified",
		},
		{
			Name: "open_folder", SupportedArgs: []string{"folder", "operation"}, Backend: execNativeWindows,
			RequiredAuth: "device_token", Preconditions: []string{"folder_allowlisted"},
			ExpectedPostconditions: []string{"native_launch_confirmed"}, MutatesState: true, RetryAllowed: false,
			Timeout: nativeCommandDeadline, CancellationBehavior: "cancel_before_dispatch", VerificationMethod: "reply_ok",
		},
		{
			Name: "document_action", SupportedArgs: []string{"operation", "title", "content", "format", "folder"}, Backend: execNativeWindows,
			RequiredAuth: "device_token", Preconditions: []string{"configured_folder"},
			ExpectedPostconditions: []string{"state_change_verified"}, MutatesState: true, RetryAllowed: false,
			Timeout: nativeRoutineDeadline, CancellationBehavior: "cancel_before_dispatch", VerificationMethod: "reply_ok",
		},
		{
			Name: "type_text", SupportedArgs: []string{"text", "app", "operation"}, Backend: execUIAutomation,
			RequiredAuth: "device_token", Preconditions: []string{"editable_non_sensitive_focus"},
			ExpectedPostconditions: []string{"state_change_verified"}, MutatesState: true, RetryAllowed: false,
			Timeout: nativeCommandDeadline, CancellationBehavior: "stop_on_focus_change", VerificationMethod: "uia_or_input_verified",
		},
		{
			Name: "power_action", SupportedArgs: []string{"operation"}, Backend: execNativeWindows,
			RequiredAuth: "local_owner_approval", Preconditions: []string{"explicit_approval_for_restart_or_shutdown"},
			ExpectedPostconditions: []string{"power_command_accepted"}, MutatesState: true, RetryAllowed: false,
			Timeout: nativeRoutineDeadline, CancellationBehavior: "cancel_before_approval", VerificationMethod: "reply_ok",
		},
		{
			Name: "browser_dom_action", Operation: "observe|find_controls|read_content|read_title|read_headings|read_article|read_section|read_tables|read_links|list_tabs|read_tab|extract_structured|check_playback",
			SupportedArgs: []string{"operation", "target", "limit", "offset", "value"}, Backend: execReadOnlyObserve,
			RequiredAuth: "browser_autopilot", Preconditions: []string{"extension_connected", "authorized_origin"},
			ExpectedPostconditions: []string{"fresh_observation"}, MutatesState: false, RetryAllowed: true,
			Timeout: browserCommandTimeout, CancellationBehavior: "immediate", VerificationMethod: "observation_id_present",
		},
		{
			Name: "browser_dom_action", Operation: "navigate|open_tab|switch_tab|close_tab|click_element|select_profile|search|insert_text|select_option|hover_element|expand_element|focus_element|press_allowed_key|scroll|scroll_to|play_media|set_playback_rate|go_back|go_forward",
			SupportedArgs: []string{"operation", "url", "target", "element_id", "query", "text", "direction", "key", "value", "rate", "observation_id"}, Backend: execBrowserDOM,
			RequiredAuth: "browser_autopilot", Preconditions: []string{"extension_connected", "fresh_observation"},
			ExpectedPostconditions: []string{"state_change_verified"}, MutatesState: true, RetryAllowed: false,
			Timeout: browserCommandTimeout, CancellationBehavior: "native_action_cancel_if_in_flight", VerificationMethod: "postcondition_and_refreshed_observation",
		},
		{
			Name: "visual_action", SupportedArgs: []string{"action", "x", "y", "element_id", "observation_id", "capture_id", "text", "key"}, Backend: execVisualPointer,
			RequiredAuth: "local_visual_authorization", Preconditions: []string{"foreground_verified", "fresh_frame_or_uia"},
			ExpectedPostconditions: []string{"state_change_verified"}, MutatesState: true, RetryAllowed: false,
			Timeout: 30 * time.Second, CancellationBehavior: "stop_and_release_input", VerificationMethod: "fresh_frame_or_uia_readback",
		},
		{
			Name: "workflow_replay", SupportedArgs: []string{"workflow_id"}, Backend: execWorkflowReplay,
			RequiredAuth: "local_visual_or_browser_auth", Preconditions: []string{"workflow_revalidated"},
			ExpectedPostconditions: []string{"state_change_verified"}, MutatesState: true, RetryAllowed: false,
			Timeout: nativeRoutineDeadline, CancellationBehavior: "cancel_in_flight", VerificationMethod: "step_postconditions_verified",
		},
	}
}

func lookupCapability(name, op string) (capabilitySpec, bool) {
	n := strings.ToLower(strings.TrimSpace(name))
	o := strings.ToLower(strings.TrimSpace(op))
	reg := defaultCapabilityRegistry()
	for _, spec := range reg {
		if spec.Name != n {
			continue
		}
		if spec.Operation == "" {
			return spec, true
		}
		for _, candidate := range strings.Split(spec.Operation, "|") {
			if candidate == o {
				return spec, true
			}
		}
	}
	return capabilitySpec{}, false
}

// classifyExecutionOutcome maps transport/native/browser/UIA outcomes to one of
// the 11 shared outcome classes. Unknown outcomes are NEVER treated as retryable.
func classifyExecutionOutcome(ok bool, attempted bool, errorCode, message string, err error) outcomeClass {
	if err != nil {
		if errors.Is(err, context.Canceled) {
			return outcomeCancelled
		}
		if errors.Is(err, errVisualCreditsExhausted) || errors.Is(err, errVisualBudgetExhausted) ||
			errors.Is(err, errVisualInputTokenBudget) || errors.Is(err, errVisualTotalTokenBudget) ||
			errors.Is(err, errVisualModelRequestBudget) {
			return outcomeBudgetExhausted
		}
		if errors.Is(err, errVisualStaleObservation) {
			return outcomeStaleObservation
		}
		if errors.Is(err, context.DeadlineExceeded) {
			if attempted {
				return outcomeUnknownExecution
			}
			return outcomeLoadingUnavailable
		}
		if attempted {
			return outcomeUnknownExecution
		}
		return outcomePreDispatchFailure
	}
	if ok {
		return outcomeVerifiedSuccess
	}
	code := strings.ToLower(strings.TrimSpace(errorCode))
	lowerMsg := strings.ToLower(strings.TrimSpace(message))
	switch code {
	case "cancelled", "owner_cancelled":
		return outcomeCancelled
	case "budget_exhausted", "credits_exhausted", "token_budget_exhausted", "model_request_budget_exhausted", "tool_call_budget_exhausted":
		return outcomeBudgetExhausted
	case "action_outcome_unknown":
		return outcomeUnknownExecution
	case "permission_denied", "browser_authorization_missing", "sensitive_field_blocked", "local_authorization_required", "authorization_revoked":
		return outcomePermissionFailure
	case "stale_observation":
		return outcomeStaleObservation
	case "dom_element_not_found", "element_not_found", "profile_not_found", "search_input_not_found":
		return outcomeMissingTarget
	case "ambiguous_target":
		return outcomeAmbiguousTarget
	case "page_loading", "region_loading", "document_unavailable", "extension_disconnected", "browser_window_unavailable", "transport_timeout":
		return outcomeLoadingUnavailable
	case "browser_verification_failed", "action_verification_failed", "media_unverified", "query_mismatch":
		return outcomePostconditionUnsatisfied
	case "invalid_url", "invalid_search_query", "invalid_target", "invalid_browser_operation", "unsupported_operation", "validation_rejected":
		return outcomePreDispatchFailure
	}
	switch {
	case strings.Contains(lowerMsg, "outcome is unknown"):
		return outcomeUnknownExecution
	case strings.Contains(lowerMsg, "permission") || strings.Contains(lowerMsg, "not authorized") || strings.Contains(lowerMsg, "requires confirmation") || strings.Contains(lowerMsg, "blocked"):
		return outcomePermissionFailure
	case strings.Contains(lowerMsg, "stale"):
		return outcomeStaleObservation
	case strings.Contains(lowerMsg, "ambiguous") || strings.Contains(lowerMsg, "multiple"):
		return outcomeAmbiguousTarget
	case strings.Contains(lowerMsg, "not found") || strings.Contains(lowerMsg, "no matching") || strings.Contains(lowerMsg, "unavailable"):
		return outcomeMissingTarget
	case strings.Contains(lowerMsg, "loading") || strings.Contains(lowerMsg, "timed out"):
		return outcomeLoadingUnavailable
	case strings.Contains(lowerMsg, "budget") || strings.Contains(lowerMsg, "credit"):
		return outcomeBudgetExhausted
	case strings.Contains(lowerMsg, "cancel"):
		return outcomeCancelled
	case attempted:
		return outcomePostconditionUnsatisfied
	default:
		return outcomePreDispatchFailure
	}
}

func canRecoverOutcome(cls outcomeClass) bool {
	switch cls {
	case outcomeStaleObservation, outcomeMissingTarget, outcomeAmbiguousTarget,
		outcomeLoadingUnavailable, outcomePostconditionUnsatisfied, outcomePreDispatchFailure:
		return true
	default:
		// Never blindly recover/retry verified_success, unknown_execution,
		// permission_failure, cancelled, or budget_exhausted.
		return false
	}
}

type recoveryStrategy string

const (
	recoveryRefreshObservation   recoveryStrategy = "refresh_observation"
	recoveryWaitReadiness        recoveryStrategy = "wait_target_readiness"
	recoveryDecisionsDisambig    recoveryStrategy = "decisions_disambiguate"
	recoveryEscalateAgentic      recoveryStrategy = "escalate_agentic_loop"
	recoveryAskUser              recoveryStrategy = "ask_user"
	recoveryStopWithPartial      recoveryStrategy = "stop_with_partial"
)

func planRecovery(cls outcomeClass, attempt int, hasDecisions, hasPlanner bool) recoveryStrategy {
	if !canRecoverOutcome(cls) || attempt >= maxRecoveryAttempts {
		return recoveryStopWithPartial
	}
	switch cls {
	case outcomeStaleObservation:
		if attempt == 0 {
			return recoveryRefreshObservation
		}
		if hasPlanner {
			return recoveryEscalateAgentic
		}
		return recoveryStopWithPartial
	case outcomeLoadingUnavailable:
		if attempt == 0 {
			return recoveryWaitReadiness
		}
		return recoveryRefreshObservation
	case outcomeAmbiguousTarget:
		if hasDecisions {
			return recoveryDecisionsDisambig
		}
		if hasPlanner {
			return recoveryEscalateAgentic
		}
		return recoveryAskUser
	case outcomeMissingTarget, outcomePostconditionUnsatisfied:
		if attempt == 0 {
			return recoveryRefreshObservation
		}
		if hasPlanner {
			return recoveryEscalateAgentic
		}
		if hasDecisions {
			return recoveryDecisionsDisambig
		}
		return recoveryStopWithPartial
	case outcomePreDispatchFailure:
		if hasPlanner {
			return recoveryEscalateAgentic
		}
		return recoveryStopWithPartial
	default:
		return recoveryStopWithPartial
	}
}

// unifiedObservation is the shared perception envelope covering Windows desktop
// UIA, visual frames, and EXPaiBr browser DOM observations.
type unifiedObservation struct {
	Backend            executionMethod             `json:"backend"`
	AppName            string                      `json:"app_name,omitempty"`
	WindowTitle        string                      `json:"window_title,omitempty"`
	Foreground         bool                        `json:"foreground,omitempty"`
	TabID              int                         `json:"tab_id,omitempty"`
	DocumentID         string                      `json:"document_id,omitempty"`
	PageURL            string                      `json:"page_url,omitempty"`
	PageTitle          string                      `json:"page_title,omitempty"`
	ObservationID      string                      `json:"observation_id,omitempty"`
	CapturedAt         time.Time                   `json:"captured_at"`
	Fresh              bool                        `json:"fresh"`
	StateHash          string                      `json:"state_hash,omitempty"`
	DeltaCount         int                         `json:"delta_count,omitempty"`
	Changed            bool                        `json:"changed,omitempty"`
	Loading            bool                        `json:"loading,omitempty"`
	ReadinessState     string                      `json:"readiness_state,omitempty"`
	ReadinessBlocker   string                      `json:"readiness_blocker,omitempty"`
	AccessibleElements []visualAccessibleElement   `json:"accessible_elements,omitempty"`
	SemanticControls   []browserElementData        `json:"semantic_controls,omitempty"`
	Geometry           *visualScreenshotDiagnostic `json:"geometry,omitempty"`
	Content            string                      `json:"content,omitempty"`
	StructuredItems    []browserStructuredItem     `json:"structured_items,omitempty"`
}

func (o *unifiedObservation) IsStale(expectedObsID, expectedDocID string) bool {
	if o == nil || !o.Fresh {
		return true
	}
	if expectedObsID != "" && o.ObservationID != "" && o.ObservationID != expectedObsID {
		return true
	}
	if expectedDocID != "" && o.DocumentID != "" && o.DocumentID != expectedDocID {
		return true
	}
	return false
}

func observationFromBrowserWorld(w *browserWorldState) *unifiedObservation {
	if w == nil {
		return nil
	}
	return &unifiedObservation{
		Backend:          execBrowserDOM,
		AppName:          "browser",
		WindowTitle:      w.Title,
		TabID:            w.TabID,
		DocumentID:       w.DocumentID,
		PageURL:          w.URL,
		PageTitle:        w.Title,
		ObservationID:    w.ObservationID,
		CapturedAt:       w.UpdatedAt,
		Fresh:            w.HasUsableObservation,
		StateHash:        w.StateHash,
		DeltaCount:       w.DeltaCount,
		Changed:          w.StateHash != w.PreviousHash,
		Loading:          w.Loading,
		ReadinessState:   w.ReadinessState,
		ReadinessBlocker: w.ReadinessBlocker,
		SemanticControls: w.Controls,
		Content:          w.VisibleText,
		StructuredItems:  w.StructuredItems,
	}
}

func observationFromAccessibleState(inv *accessibleObservationState) *unifiedObservation {
	if inv == nil {
		return nil
	}
	return &unifiedObservation{
		Backend:            execUIAutomation,
		WindowTitle:        inv.WindowTitle,
		Foreground:         inv.WindowTitle != "",
		ObservationID:      inv.ObservationID,
		CapturedAt:         inv.CollectedAt,
		Fresh:              inv.ObservationID != "",
		ReadinessState:     "ready",
		AccessibleElements: inv.Elements,
	}
}

// unifiedTaskTelemetry aggregates latency, inference, and budget telemetry
// identically across Level 0-3 and desktop/browser execution methods.
type unifiedTaskTelemetry struct {
	RoutingLevel          int             `json:"routing_level"`
	ExecutionMethod       executionMethod `json:"execution_method"`
	RoutingLatencyMS      int64           `json:"routing_latency_ms,omitempty"`
	PlanningLatencyMS     int64           `json:"planning_latency_ms,omitempty"`
	NativeExecutionMS     int64           `json:"native_execution_ms,omitempty"`
	ObservationLatencyMS  int64           `json:"observation_latency_ms,omitempty"`
	RecoveryLatencyMS     int64           `json:"recovery_latency_ms,omitempty"`
	AIInferenceLatencyMS  int64           `json:"ai_inference_latency_ms,omitempty"`
	VerificationLatencyMS int64           `json:"verification_latency_ms,omitempty"`
	ModelRequests         int             `json:"model_requests"`
	DecisionRequests      int             `json:"decision_requests"`
	ToolCalls             int             `json:"tool_calls"`
	PromptTokens          int             `json:"prompt_tokens,omitempty"`
	CandidateTokens       int             `json:"candidate_tokens,omitempty"`
	TotalTokens           int             `json:"total_tokens,omitempty"`
	EstimatedCostINR      float64         `json:"estimated_cost_inr,omitempty"`
	CompletionSemantics   string          `json:"completion_semantics,omitempty"` // native_launch_confirmed | state_change_verified | compound_verified
}

// unifiedTaskResult provides consistent terminal delivery for Siri, Windows,
// and API callers without disguising unverified or partial execution.
type unifiedTaskResult struct {
	Outcome              outcomeClass          `json:"outcome"`
	SiriReply            string                `json:"siri_reply"`
	WindowsReply         string                `json:"windows_reply"`
	VerifiedResults      []string              `json:"verified_results,omitempty"`
	IncompleteMilestones []string              `json:"incomplete_milestones,omitempty"`
	FailureReason        string                `json:"failure_reason,omitempty"`
	Telemetry            *unifiedTaskTelemetry `json:"telemetry,omitempty"`
}

func buildUnifiedTaskResult(status, reply, failureReason string, outcome outcomeClass, cp *taskCheckpoint, tel *unifiedTaskTelemetry) *unifiedTaskResult {
	var verified, incomplete []string
	if cp != nil {
		for _, m := range cp.Milestones {
			if m.Status == "verified" {
				label := m.Name
				if m.Detail != "" {
					label += ": " + truncateUTF8(m.Detail, 80)
				}
				verified = append(verified, label)
			} else if m.Status == "pending" || m.Status == "failed" {
				incomplete = append(incomplete, m.Name)
			}
		}
		if len(verified) == 0 && len(cp.CompletedSteps) > 0 {
			verified = append(verified, cp.CompletedSteps...)
		}
	}
	winReply := strings.TrimSpace(reply)
	if winReply == "" {
		switch status {
		case phaseCompleted:
			winReply = "Task completed and verified."
		case phasePartiallyCompleted:
			winReply = "Task partially completed."
		case phaseCancelled:
			winReply = "Task cancelled."
		default:
			winReply = firstNonEmpty(failureReason, "Task failed.")
		}
	}
	if status == phasePartiallyCompleted && len(incomplete) > 0 && !strings.Contains(strings.ToLower(winReply), "incomplete") {
		winReply = winReply + " Incomplete: " + strings.Join(incomplete, ", ") + "."
	}
	if outcome == "" {
		switch status {
		case phaseCompleted:
			outcome = outcomeVerifiedSuccess
		case phaseCancelled:
			outcome = outcomeCancelled
		default:
			outcome = classifyExecutionOutcome(false, true, failureReason, winReply, nil)
		}
	}
	siri := truncateUTF8(winReply, 200)
	return &unifiedTaskResult{
		Outcome:              outcome,
		SiriReply:            siri,
		WindowsReply:         truncateUTF8(winReply, 1200),
		VerifiedResults:      verified,
		IncompleteMilestones: incomplete,
		FailureReason:        truncateUTF8(failureReason, 240),
		Telemetry:            tel,
	}
}

type compoundSubtask struct {
	RawText        string
	Classification taskClassification
	Method         executionMethod
}

type unifiedRouteDecision struct {
	Classification   taskClassification
	RoutingLevel     int
	ExecutionMethod  executionMethod
	RoutingLatencyMS int64
	CompoundSteps    []compoundSubtask
}

var compoundSplitRe = regexp.MustCompile(`(?i)\s+(?:,\s*(?:and\s+then|then|and)\s+|(?:and\s+then|then|and)\s+)`)

// parseCompoundWorkflow detects clean 2-step Desktop + Browser requests (e.g.,
// "Open Discord and open GitHub"). It intentionally never splits pure browser
// or pure desktop single-domain flows like "Open Netflix and search for Breaking Bad".
func parseCompoundWorkflow(message string, visualCfg visualAIConfig, browserCtx browserServiceContext) []compoundSubtask {
	trimmed := strings.TrimSpace(message)
	if trimmed == "" || visualOnlyPattern.MatchString(trimmed) || semanticOnlyPattern.MatchString(trimmed) {
		return nil
	}
	parts := compoundSplitRe.Split(trimmed, -1)
	if len(parts) != 2 {
		return nil
	}
	p0 := strings.TrimSpace(parts[0])
	p1 := strings.TrimSpace(parts[1])
	if p0 == "" || p1 == "" {
		return nil
	}
	// Do not split if the second part is a continuation pronoun or browser sub-action
	// belonging to the first part (e.g., "open Netflix and play it", "search for X and open the show").
	lower1 := strings.ToLower(p1)
	for _, cont := range []string{"play ", "watch ", "search ", "select ", "pick ", "choose ", "click ", "find ", "read ", "scroll ", "calculate ", "compute ", "type ", "press ", "start playing", "start watching", "begin playing", "begin watching", "resume playing", "open it", "open that", "open this"} {
		if strings.HasPrefix(lower1, cont) {
			return nil
		}
	}
	c0 := classifyTaskNoCompound(p0, visualCfg, browserCtx)
	c1 := classifyTaskNoCompound(p1, visualCfg, browserCtx)
	isDesktop := func(c taskClassification) bool {
		return c.HasNativeCall && c.NativeCall.Name != "browser_dom_action" && c.NativeCall.Name != "open_website" && c.NativeCall.Name != "search_web" &&
			(c.Kind == taskKindNativeCommand || c.Kind == taskKindCalculator || c.Kind == taskKindNativeRoutine)
	}
	isBrowser := func(c taskClassification) bool {
		return c.Kind == taskKindComplexBrowser ||
			(c.HasNativeCall && (c.NativeCall.Name == "browser_dom_action" || c.NativeCall.Name == "open_website" || c.NativeCall.Name == "search_web"))
	}
	if !((isDesktop(c0) && isBrowser(c1)) || (isBrowser(c0) && isDesktop(c1))) {
		return nil
	}
	methodFor := func(c taskClassification) executionMethod {
		if c.Kind == taskKindComplexBrowser || (c.HasNativeCall && c.NativeCall.Name == "browser_dom_action") {
			return execBrowserDOM
		}
		if c.HasNativeCall && c.NativeCall.Name == "type_text" {
			return execUIAutomation
		}
		return execNativeWindows
	}
	return []compoundSubtask{
		{RawText: p0, Classification: c0, Method: methodFor(c0)},
		{RawText: p1, Classification: c1, Method: methodFor(c1)},
	}
}

// routeRequest is the single authoritative entry-point router shared by Siri,
// Chat, Windows App, and the authenticated Tasks API.
func (b *bridge) routeRequest(deviceID, message string) unifiedRouteDecision {
	started := time.Now()
	browserCtx := b.getBrowserServiceContext(deviceID)
	classified := classifyTaskWithContext(message, b.visualAICfg, browserCtx)
	level := 2
	method := execReadOnlyObserve
	switch {
	case len(classified.CompoundSteps) >= 2:
		level = 0
		method = execNativeWindows
	case classified.HasNativeCall && (classified.Kind == taskKindNativeCommand || classified.Kind == taskKindNativeRoutine || classified.Kind == taskKindCalculator):
		level = 0
		if classified.NativeCall.Name == "browser_dom_action" {
			method = execBrowserDOM
		} else if classified.NativeCall.Name == "type_text" {
			method = execUIAutomation
		} else if isDataQueryIntent(classified.NativeCall) {
			method = execReadOnlyObserve
		} else {
			method = execNativeWindows
		}
	case classified.Kind == taskKindComplexBrowser:
		level = 2
		method = execBrowserDOM
		if b.visualAICfg.decisionsEnabled && b.visualAICfg.terraEnabled() {
			level = 1
		}
	case classified.Kind == taskKindVisualAutopilot:
		if classified.ExecutionMode == "semantic" {
			level = 2
			method = execUIAutomation
		} else if classified.ExecutionMode == "visual_only" {
			level = 3
			method = execVisualPointer
		} else {
			level = 2
			method = execUIAutomation
		}
	default:
		level = 2
		method = execReadOnlyObserve
	}
	return unifiedRouteDecision{
		Classification:   classified,
		RoutingLevel:     level,
		ExecutionMethod:  method,
		RoutingLatencyMS: time.Since(started).Milliseconds(),
		CompoundSteps:    classified.CompoundSteps,
	}
}

// executeUnifiedNativeCall executes a validated Level-0 capability through the
// shared executor, synchronizes browserServiceContext, and classifies outcome.
func (b *bridge) executeUnifiedNativeCall(
	ctx context.Context,
	deviceID string,
	call geminiFunctionCall,
	executor commandExecutor,
) (toolOutcome, outcomeClass, string) {
	if executor == nil {
		executor = b.aiExecutor
	}
	outcome := executeFunctionCall(ctx, deviceID, call, executor)
	okVal := outcome.action.OK != nil && *outcome.action.OK
	errCode, _ := outcome.result["error_code"].(string)
	if errCode == "" {
		errCode, _ = outcome.result["error"].(string)
	}
	if okVal && call.Name == "browser_dom_action" {
		var op string
		if rawOp, exists := call.Args["operation"]; exists {
			_ = json.Unmarshal(rawOp, &op)
		}
		if op == "navigate" || op == "switch_tab" {
			if pageURL, ok := outcome.result["page_url"].(string); ok && pageURL != "" {
				b.setBrowserServiceContext(deviceID, pageURL, "")
			} else if rawURL, exists := call.Args["url"]; exists {
				var targetURL string
				if json.Unmarshal(rawURL, &targetURL) == nil && targetURL != "" {
					b.setBrowserServiceContext(deviceID, targetURL, "")
				}
			}
		}
	}
	cls := classifyExecutionOutcome(okVal, true, errCode, outcome.action.Result, nil)
	b.memoryTiers.recordAction(deviceID, call.Name, call, okVal, outcome.action.Result)
	semantics := "state_change_verified"
	if call.Name == "launch_application" || call.Name == "open_folder" || call.Name == "open_website" {
		semantics = "native_launch_confirmed"
	} else if isDataQueryIntent(call) {
		semantics = "read_only_verified"
	}
	return outcome, cls, semantics
}

func (b *bridge) runCompoundWorkflow(ctx context.Context, task *visualTask, route unifiedRouteDecision) {
	started := time.Now()
	status := task.snapshot()
	taskID := status.TaskID
	objective := status.Objective
	tel := &unifiedTaskTelemetry{
		RoutingLevel:        route.RoutingLevel,
		ExecutionMethod:     execNativeWindows,
		RoutingLatencyMS:    route.RoutingLatencyMS,
		CompletionSemantics: "compound_verified",
	}
	cp := &taskCheckpoint{
		OriginalObjective:  objective,
		TaskKind:           "compound_workflow",
		CompletionCriteria: "Verify every desktop and browser step in the compound workflow.",
		UpdatedAt:          time.Now().UTC(),
	}
	for i, step := range route.CompoundSteps {
		cp.Milestones = append(cp.Milestones, taskMilestone{
			Name:   fmt.Sprintf("step_%d_%s", i+1, step.Method),
			Status: "pending",
			Detail: truncateUTF8(step.RawText, 64),
		})
	}
	task.setPhase(phaseExecuting, "Running compound workflow.", time.Now())
	task.setCheckpoint(cp, time.Now())

	execFn := b.aiExecutor
	if b.visualExecutor != nil {
		ve := b.visualExecutor
		execFn = func(cCtx context.Context, devID string, cmd command) (commandReply, bool, error) {
			return ve(cCtx, devID, cmd)
		}
	}
	var verifiedParts []string
	var lastFailure string
	lastOutcome := outcomeVerifiedSuccess

	for i, step := range route.CompoundSteps {
		if ctx.Err() != nil {
			lastOutcome = outcomeCancelled
			lastFailure = "cancelled"
			cp.Milestones[i].Status = "failed"
			cp.Milestones[i].Detail = "cancelled"
			break
		}
		if step.Classification.HasNativeCall {
			stepStarted := time.Now()
			out, cls, _ := b.executeUnifiedNativeCall(ctx, task.deviceID, step.Classification.NativeCall, execFn)
			tel.NativeExecutionMS += time.Since(stepStarted).Milliseconds()
			tel.ToolCalls++
			okVal := out.action.OK != nil && *out.action.OK
			task.addAction(out.action, time.Now())
			if !okVal {
				lastOutcome = cls
				lastFailure = firstNonEmpty(out.action.Result, string(cls))
				cp.Milestones[i].Status = "failed"
				cp.Milestones[i].Detail = truncateUTF8(lastFailure, 80)
				cp.FailedActions = append(cp.FailedActions, step.RawText+": "+truncateUTF8(lastFailure, 80))
				break
			}
			cp.Milestones[i].Status = "verified"
			cp.Milestones[i].VerifiedAt = time.Now().UTC()
			cp.CompletedSteps = append(cp.CompletedSteps, fmt.Sprintf("%s:%s", step.Method, step.Classification.NativeCall.Name))
			verifiedParts = append(verifiedParts, firstNonEmpty(out.action.Result, "Done: "+step.RawText))
			continue
		}
		// Complex browser sub-step inside compound workflow: execute inline via runUnifiedBrowserAgent
		// on a child task, preserving parent milestones and telemetry.
		subTask, _, err := b.visualTasks.create(task.caller, task.deviceID, "sub-"+taskID+fmt.Sprintf("-%d", i), step.RawText, time.Now())
		if err != nil {
			lastOutcome = outcomePreDispatchFailure
			lastFailure = err.Error()
			cp.Milestones[i].Status = "failed"
			break
		}
		b.runBrowserAgentEntry(ctx, subTask, step.Classification)
		subSt := subTask.snapshot()
		tel.AIInferenceLatencyMS += subSt.ElapsedMS
		tel.TotalTokens += subSt.TokenUsage.TotalTokens
		tel.PromptTokens += subSt.TokenUsage.PromptTokens
		tel.CandidateTokens += subSt.TokenUsage.CandidateTokens
		tel.EstimatedCostINR += subSt.EstimatedCostINR
		if subSt.Status != phaseCompleted {
			lastOutcome = classifyExecutionOutcome(false, true, subSt.TerminationReason, subSt.Error, nil)
			lastFailure = firstNonEmpty(subSt.Error, subSt.TerminationReason)
			cp.Milestones[i].Status = "failed"
			cp.Milestones[i].Detail = truncateUTF8(lastFailure, 80)
			break
		}
		cp.Milestones[i].Status = "verified"
		cp.Milestones[i].VerifiedAt = time.Now().UTC()
		cp.CompletedSteps = append(cp.CompletedSteps, "browser_dom:"+subSt.ExecutionBackend)
		verifiedParts = append(verifiedParts, firstNonEmpty(subSt.Reply, "Completed: "+step.RawText))
	}

	task.setCheckpoint(cp, time.Now())
	finalStatus := phaseCompleted
	if lastOutcome == outcomeCancelled {
		finalStatus = phaseCancelled
	} else if lastOutcome != outcomeVerifiedSuccess {
		if len(verifiedParts) > 0 {
			finalStatus = phasePartiallyCompleted
		} else {
			finalStatus = phaseFailed
		}
	}
	reply := strings.Join(verifiedParts, " ")
	if finalStatus != phaseCompleted && lastFailure != "" {
		if reply != "" {
			reply += " Stopped: " + lastFailure
		} else {
			reply = lastFailure
		}
	}
	_ = started
	res := buildUnifiedTaskResult(finalStatus, reply, lastFailure, lastOutcome, cp, tel)
	task.setUnifiedOutcome(res, time.Now())
	task.finish(finalStatus, truncateUTF8(res.SiriReply, 512), res.WindowsReply, truncateUTF8(lastFailure, 512), string(lastOutcome), "unified-orchestrator", tokenUsage{PromptTokens: tel.PromptTokens, CandidateTokens: tel.CandidateTokens, TotalTokens: tel.TotalTokens, ToolCallCount: tel.ToolCalls}, b.visualTasks.ttl, time.Now())
	b.notifyBrowserTask(task.deviceID, taskID, finalStatus, objective, res.SiriReply, res.WindowsReply)
	b.logVisualTask(task)
}
