package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

type latencyBreakdown struct {
	IntentParseMS       int64 `json:"intent_parse_ms,omitempty"`
	WebSocketMS         int64 `json:"websocket_ms,omitempty"`
	WindowsExecutionMS  int64 `json:"windows_execution_ms,omitempty"`
	WindowActivationMS  int64 `json:"window_activation_ms,omitempty"`
	AIInferenceMS       int64 `json:"ai_inference_ms,omitempty"`
	PersonalityMS       int64 `json:"personality_ms,omitempty"`
	CloudAttempts       int   `json:"cloud_attempts,omitempty"`
	CloudRetries        int   `json:"cloud_retries,omitempty"`
	CloudRetryWaitMS    int64 `json:"cloud_retry_wait_ms,omitempty"`
	CloudLastHTTPStatus int   `json:"cloud_last_http_status,omitempty"`
	CloudFallbackUsed   bool  `json:"cloud_fallback_used,omitempty"`
}

func (l *latencyBreakdown) add(other latencyBreakdown) {
	l.IntentParseMS += other.IntentParseMS
	l.WebSocketMS += other.WebSocketMS
	l.WindowsExecutionMS += other.WindowsExecutionMS
	l.WindowActivationMS += other.WindowActivationMS
	l.AIInferenceMS += other.AIInferenceMS
	l.PersonalityMS += other.PersonalityMS
	l.CloudAttempts += other.CloudAttempts
	l.CloudRetries += other.CloudRetries
	l.CloudRetryWaitMS += other.CloudRetryWaitMS
	if other.CloudLastHTTPStatus != 0 {
		l.CloudLastHTTPStatus = other.CloudLastHTTPStatus
	}
	if other.CloudFallbackUsed {
		l.CloudFallbackUsed = true
	}
}

type logRecord struct {
	Timestamp          time.Time                  `json:"timestamp"`
	Level              string                     `json:"level"`
	Event              string                     `json:"event"`
	Command            string                     `json:"command,omitempty"`
	DeviceID           string                     `json:"device_id,omitempty"`
	RequestID          string                     `json:"request_id,omitempty"`
	TaskID             string                     `json:"task_id,omitempty"`
	OK                 *bool                      `json:"ok,omitempty"`
	Message            string                     `json:"message,omitempty"`
	Model              string                     `json:"model,omitempty"`
	Provider           string                     `json:"provider,omitempty"`
	LatencyMS          int64                      `json:"latency_ms,omitempty"`
	IntentParseMS      int64                      `json:"intent_parse_ms,omitempty"`
	WebSocketMS        int64                      `json:"websocket_ms,omitempty"`
	WindowsExecutionMS int64                      `json:"windows_execution_ms,omitempty"`
	WindowActivationMS int64                      `json:"window_activation_ms,omitempty"`
	AIInferenceMS              int64                      `json:"ai_inference_ms,omitempty"`
	PersonalityMS              int64                      `json:"personality_ms,omitempty"`
	CloudAttempts              int                        `json:"cloud_attempts,omitempty"`
	CloudRetries               int                        `json:"cloud_retries,omitempty"`
	CloudRetryWaitMS           int64                      `json:"cloud_retry_wait_ms,omitempty"`
	CloudLastHTTPStatus        int                        `json:"cloud_last_http_status,omitempty"`
	CloudFallbackUsed          bool                       `json:"cloud_fallback_used,omitempty"`
	PromptTokens       int                        `json:"prompt_tokens,omitempty"`
	CandidateTokens    int                        `json:"candidate_tokens,omitempty"`
	TotalTokens        int                        `json:"total_tokens,omitempty"`
	ToolCalls          int                        `json:"tool_calls,omitempty"`
	ToolOutcomes       string                     `json:"tool_outcomes,omitempty"`
	Outcome            string                     `json:"outcome,omitempty"`
	TerminationReason  string                     `json:"termination_reason,omitempty"`
	ExecutionBackend   string                     `json:"execution_backend,omitempty"`
	RouteReason        string                     `json:"route_reason,omitempty"`
	ExtensionConnected *bool                      `json:"extension_connected,omitempty"`
	BrowserAuthorized  *bool                      `json:"browser_authorized,omitempty"`
	Operation          string                     `json:"operation,omitempty"`
	TabID              int                        `json:"tab_id,omitempty"`
	TransportMS        int64                      `json:"transport_ms,omitempty"`
	DomExecutionMS     int64                      `json:"dom_execution_ms,omitempty"`
	PageWaitMS         int64                      `json:"page_wait_ms,omitempty"`
	VerificationMS     int64                      `json:"verification_ms,omitempty"`
	InferenceRequests   *int                       `json:"inference_requests,omitempty"`
	FallbackReason      string                     `json:"fallback_reason,omitempty"`
	DocumentID          string                     `json:"document_id,omitempty"`
	ReadinessState      string                     `json:"readiness_state,omitempty"`
	ReadinessBlocker    string                     `json:"readiness_blocker,omitempty"`
	ObservationID       string                     `json:"observation_id,omitempty"`
	SourceObservation   string                     `json:"source_observation,omitempty"`
	TargetResolution    string                     `json:"target_resolution,omitempty"`
	ExpectedOutcome     string                     `json:"expected_outcome,omitempty"`
	RecoveryAttempts    int                        `json:"recovery_attempts,omitempty"`
	ObservationOK       *bool                      `json:"observation_ok,omitempty"`
	ObservationComplete *bool                      `json:"observation_complete,omitempty"`
	HTTPStatus          int                        `json:"http_status,omitempty"`
	CompletionStatus    string                     `json:"completion_status,omitempty"`
	FinishReason        string                     `json:"finish_reason,omitempty"`
	ResponseShape       string                     `json:"response_shape,omitempty"`
	ParseOutcome        string                     `json:"parse_outcome,omitempty"`
	ProviderErrorCode   string                     `json:"provider_error_code,omitempty"`
	ProviderErrorDetail string                     `json:"provider_error_detail,omitempty"`
	PlannerAttempts            int                        `json:"planner_attempts,omitempty"`
	RawDOMElements             int                        `json:"raw_dom_elements,omitempty"`
	FilteredElements           int                        `json:"filtered_elements,omitempty"`
	RelevantRecords            int                        `json:"relevant_records,omitempty"`
	RawObservationBytes        int                        `json:"raw_observation_bytes,omitempty"`
	CompressedObservationBytes int                        `json:"compressed_observation_bytes,omitempty"`
	ToolSchemaTokens           int                        `json:"tool_schema_tokens,omitempty"`
	EstimatedInputTokens       int                        `json:"estimated_input_tokens,omitempty"`
	DuplicateActionsPrevented  int                        `json:"duplicate_actions_prevented,omitempty"`
	VisualInference            *visualInferenceDiagnostic `json:"visual_inference,omitempty"`
}

type jsonLineLogger struct {
	mu        sync.Mutex
	path      string
	maxBytes  int64
	backups   int
	file      *os.File
	sizeBytes int64
}

func newJSONLineLogger(path string, maxBytes int64, backups int) (*jsonLineLogger, error) {
	logger := &jsonLineLogger{path: path, maxBytes: maxBytes, backups: backups}
	if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
		return nil, fmt.Errorf("create log directory: %w", err)
	}
	if err := logger.openActive(); err != nil {
		return nil, err
	}
	return logger, nil
}

func (l *jsonLineLogger) openActive() error {
	file, err := os.OpenFile(l.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0640)
	if err != nil {
		return fmt.Errorf("open JSONL log: %w", err)
	}
	info, err := file.Stat()
	if err != nil {
		_ = file.Close()
		return fmt.Errorf("stat JSONL log: %w", err)
	}
	l.file = file
	l.sizeBytes = info.Size()
	return nil
}

func (l *jsonLineLogger) write(record logRecord) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return errors.New("JSONL log is closed")
	}

	if record.Timestamp.IsZero() {
		record.Timestamp = time.Now().UTC()
	}
	line, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("marshal JSONL log record: %w", err)
	}
	line = append(line, '\n')
	if l.sizeBytes > 0 && l.sizeBytes+int64(len(line)) > l.maxBytes {
		if err := l.rotate(); err != nil {
			return fmt.Errorf("rotate JSONL log: %w", err)
		}
	}
	if l.file == nil {
		return errors.New("JSONL log is unavailable after rotation")
	}
	written, err := l.file.Write(line)
	l.sizeBytes += int64(written)
	if err != nil {
		return fmt.Errorf("write JSONL log: %w", err)
	}
	if written != len(line) {
		return fmt.Errorf("write JSONL log: wrote %d of %d bytes", written, len(line))
	}
	return nil
}

func (l *jsonLineLogger) rotate() (rotationErr error) {
	if err := l.file.Close(); err != nil {
		return fmt.Errorf("close active log: %w", err)
	}
	l.file = nil
	defer func() {
		if err := l.openActive(); rotationErr == nil && err != nil {
			rotationErr = err
		}
	}()

	for index := l.backups; index >= 1; index-- {
		source := l.path
		if index > 1 {
			source = fmt.Sprintf("%s.%d", l.path, index-1)
		}
		destination := fmt.Sprintf("%s.%d", l.path, index)
		if _, err := os.Stat(source); errors.Is(err, os.ErrNotExist) {
			continue
		} else if err != nil {
			return fmt.Errorf("inspect backup %s: %w", source, err)
		}
		if err := os.Remove(destination); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("remove old backup %s: %w", destination, err)
		}
		if err := os.Rename(source, destination); err != nil {
			return fmt.Errorf("rename %s to %s: %w", source, destination, err)
		}
	}
	return nil
}

func (l *jsonLineLogger) close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	if err := l.file.Sync(); err != nil {
		_ = l.file.Close()
		l.file = nil
		return fmt.Errorf("sync JSONL log: %w", err)
	}
	err := l.file.Close()
	l.file = nil
	if err != nil {
		return fmt.Errorf("close JSONL log: %w", err)
	}
	return nil
}
