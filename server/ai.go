package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

const (
	defaultAIModel           = "gemini-3.1-flash-lite"
	defaultGeminiTemperature = 0.3
	maxAIRequestBytes        = 16 * 1024
	maxGeminiRequestBytes    = 2 * 1024 * 1024
	maxAIResponseBytes       = 128 * 1024
	maxCachedChatReplies     = 64
	idempotencyTTL           = time.Hour
	maxFunctionRounds        = 4
	maxChatReplyBytes        = 32 * 1024
	maxActionResultBytes     = 2 * 1024
	maxStoredTurnBytes       = 64 * 1024
	maxStoredSessionBytes    = 256 * 1024
	maxGeminiOutputTokens    = 512
)

var modelNamePattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
var sessionIDPattern = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)
var approvedAppIntentPattern = regexp.MustCompile(`\b(open|launch|start)\b.*\b(notepad|calculator)\b|\b(notepad|calculator)\b.*\b(open|launch|start)\b`)
var deviceProbeIntentPattern = regexp.MustCompile(`\b(ping|check (the )?(connection|status)|get status|status of (the )?(agent|device)|is (the )?(agent|device) (online|connected))\b`)
var directActionVerbs = `(?:open|launch|start|run|click|type|press|take|get|capture|share|control|use|access|check|view|browse|read|write|delete|move|copy|paste|cut|undo|redo|save|refresh|reload|close|create|execute|install|uninstall|shutdown|restart|reboot|lock|sleep|send|connect|disconnect|enable|disable|turn|snap|resize|minimize|minimise|maximize|restore|switch|mute|unmute|volume|dim|brighten|skip|resume|louder|quieter|battery|bluetooth|routine|screenshot|screen share)`
var directDesktopActionPattern = regexp.MustCompile(
	`(?i)^\s*(please\s+)?` + directActionVerbs + `\b|^\s*(can|could|would)\s+you\s+(please\s+)?` +
		directActionVerbs + `\b|^\s*i\s+(want|need)\s+you\s+to\s+` + directActionVerbs + `\b|\band\s+type\b`,
)

type aiConfig struct {
	apiKey               string
	model                string
	fallbackModel        string
	endpoint             string
	requestTimeout       time.Duration
	maxRetryWait         time.Duration
	maxOutputTokens      int
	maxConcurrent        int
	historyTurns         int
	sessionTTL           time.Duration
	maxSessions          int
	requestsPerMinute    int
	maxToolCalls         int
	maxVisualTasks       int
	maxVisualQueued      int
	maxVisualCalls       int
	maxVisualRequests    int
	maxVisualInputTokens int
	maxVisualTotalTokens int
	visualTaskTimeout    time.Duration
}

func loadAIConfig() (aiConfig, error) {
	cfg := defaultAIConfig()
	cfg.apiKey = strings.TrimSpace(os.Getenv("GOOGLE_AI_API_KEY"))
	cfg.model = envOrDefault("GOOGLE_AI_MODEL", defaultAIModel)
	cfg.fallbackModel = osEnv("GOOGLE_AI_FALLBACK_MODEL")

	var err error
	if cfg.requestTimeout, err = envSeconds("AI_REQUEST_TIMEOUT_SECONDS", 35, 5, 120); err != nil {
		return aiConfig{}, err
	}
	retryWaitMS, err := envBoundedInt("GEMINI_MAX_RETRY_WAIT_MS", 2500, 250, 15000)
	if err != nil {
		return aiConfig{}, err
	}
	cfg.maxRetryWait = time.Duration(retryWaitMS) * time.Millisecond
	if cfg.maxOutputTokens, err = envBoundedInt("AI_MAX_OUTPUT_TOKENS", 4096, 256, 8192); err != nil {
		return aiConfig{}, err
	}
	if cfg.maxConcurrent, err = envBoundedInt("AI_MAX_CONCURRENT_REQUESTS", 4, 1, 32); err != nil {
		return aiConfig{}, err
	}
	if cfg.historyTurns, err = envBoundedInt("AI_HISTORY_TURNS", 8, 1, 100); err != nil {
		return aiConfig{}, err
	}
	sessionMinutes, err := envBoundedInt("AI_SESSION_TTL_MINUTES", 60, 1, 1440)
	if err != nil {
		return aiConfig{}, err
	}
	cfg.sessionTTL = time.Duration(sessionMinutes) * time.Minute
	if cfg.maxSessions, err = envBoundedInt("AI_MAX_SESSIONS", 64, 1, 256); err != nil {
		return aiConfig{}, err
	}
	if cfg.requestsPerMinute, err = envBoundedInt("AI_RATE_LIMIT_PER_MINUTE", 20, 1, 10000); err != nil {
		return aiConfig{}, err
	}
	if cfg.maxToolCalls, err = envBoundedInt("AI_MAX_TOOL_CALLS", 8, 1, 20); err != nil {
		return aiConfig{}, err
	}
	if cfg.maxVisualTasks, err = envBoundedInt("VISUAL_MAX_ACTIVE_TASKS", 2, 1, 8); err != nil {
		return aiConfig{}, err
	}
	if cfg.maxVisualQueued, err = envBoundedInt("VISUAL_MAX_QUEUED_PER_DEVICE", 4, 1, 32); err != nil {
		return aiConfig{}, err
	}
	if cfg.maxVisualCalls, err = envBoundedInt("VISUAL_MAX_TOOL_CALLS", 25, 1, 100); err != nil {
		return aiConfig{}, err
	}
	if cfg.maxVisualRequests, err = envBoundedInt("VISUAL_MAX_MODEL_REQUESTS", 20, 1, 100); err != nil {
		return aiConfig{}, err
	}
	if cfg.maxVisualInputTokens, err = envBoundedInt("VISUAL_MAX_INPUT_TOKENS", 15000, 1, 1000000); err != nil {
		return aiConfig{}, err
	}
	if cfg.maxVisualTotalTokens, err = envBoundedInt("VISUAL_MAX_TOTAL_TOKENS", 20000, 1, 2000000); err != nil {
		return aiConfig{}, err
	}
	if cfg.maxVisualTotalTokens < cfg.maxVisualInputTokens {
		return aiConfig{}, errors.New("VISUAL_MAX_TOTAL_TOKENS must be greater than or equal to VISUAL_MAX_INPUT_TOKENS")
	}
	taskMinutes, err := envBoundedInt("VISUAL_TASK_TIMEOUT_MINUTES", 10, 1, 30)
	if err != nil {
		return aiConfig{}, err
	}
	cfg.visualTaskTimeout = time.Duration(taskMinutes) * time.Minute

	if !modelNamePattern.MatchString(cfg.model) {
		return aiConfig{}, errors.New("GOOGLE_AI_MODEL must contain 1-128 letters, digits, dots, underscores, or hyphens")
	}
	if cfg.fallbackModel != "" {
		if !modelNamePattern.MatchString(cfg.fallbackModel) || cfg.fallbackModel == cfg.model {
			return aiConfig{}, errors.New("GOOGLE_AI_FALLBACK_MODEL must be a valid model name different from GOOGLE_AI_MODEL")
		}
	}
	return cfg, nil
}

func defaultAIConfig() aiConfig {
	return aiConfig{
		apiKey:               strings.TrimSpace(os.Getenv("GOOGLE_AI_API_KEY")),
		model:                defaultAIModel,
		endpoint:             "https://generativelanguage.googleapis.com/v1beta",
		requestTimeout:       35 * time.Second,
		maxRetryWait:         2500 * time.Millisecond,
		maxOutputTokens:      4096,
		maxConcurrent:        4,
		historyTurns:         8,
		sessionTTL:           time.Hour,
		maxSessions:          64,
		requestsPerMinute:    20,
		maxToolCalls:         8,
		maxVisualTasks:       2,
		maxVisualQueued:      4,
		maxVisualCalls:       25,
		maxVisualRequests:    20,
		maxVisualInputTokens: 15000,
		maxVisualTotalTokens: 20000,
		visualTaskTimeout:    10 * time.Minute,
	}
}

func osEnv(name string) string {
	return strings.TrimSpace(os.Getenv(name))
}

func envSeconds(name string, fallback, min, max int) (time.Duration, error) {
	value, err := envBoundedInt(name, fallback, min, max)
	if err != nil {
		return 0, err
	}
	return time.Duration(value) * time.Second, nil
}

func envBoundedInt(name string, fallback, min, max int) (int, error) {
	value := os.Getenv(name)
	if value == "" {
		return fallback, nil
	}
	parsed, err := strconv.Atoi(value)
	if err != nil || parsed < min || parsed > max {
		return 0, fmt.Errorf("%s must be an integer from %d to %d", name, min, max)
	}
	return parsed, nil
}

type chatRequest struct {
	Message   string `json:"message"`
	SessionID string `json:"session_id,omitempty"`
	DeviceID  string `json:"device_id"`
	RequestID string `json:"request_id,omitempty"`
}

type tokenUsage struct {
	PromptTokens    int `json:"prompt_tokens"`
	CandidateTokens int `json:"candidate_tokens"`
	TotalTokens     int `json:"total_tokens"`
	ThoughtsTokens  int `json:"thoughts_tokens,omitempty"`
	ToolCallCount   int `json:"tool_call_count"`
}

type chatAction struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments,omitempty"`
	Outcome   string          `json:"outcome"`
	OK        *bool           `json:"ok,omitempty"`
	Result    string          `json:"result,omitempty"`
}

type chatResponse struct {
	TaskID           string            `json:"task_id,omitempty"`
	Reply            string            `json:"reply"`
	Actions          []chatAction      `json:"actions"`
	SessionID        string            `json:"session_id"`
	RequestID        string            `json:"request_id,omitempty"`
	Model            string            `json:"model"`
	LatencyMS        int64             `json:"latency_ms"`
	LatencyBreakdown *latencyBreakdown `json:"latency_breakdown,omitempty"`
	Usage            tokenUsage        `json:"token_usage"`
}

type chatTurn struct {
	Contents []geminiContent
}

type cachedChatReply struct {
	fingerprint string
	response    chatResponse
	createdAt   time.Time
}

type chatSession struct {
	mu      sync.Mutex
	touched atomic.Int64
	turns   []chatTurn
	replies map[string]cachedChatReply
}

type aiSessionStore struct {
	mu           sync.Mutex
	sessions     map[string]*chatSession
	maxSessions  int
	historyTurns int
	sessionTTL   time.Duration
}

var errSessionStoreBusy = errors.New("conversation session is busy")
var errSessionStoreFull = errors.New("conversation session capacity reached")

func newAISessionStore(maxSessions, historyTurns int, ttl time.Duration) *aiSessionStore {
	return &aiSessionStore{
		sessions:     make(map[string]*chatSession),
		maxSessions:  maxSessions,
		historyTurns: historyTurns,
		sessionTTL:   ttl,
	}
}

func (s *aiSessionStore) acquire(key string, now time.Time) (*chatSession, func(), error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	for existingKey, entry := range s.sessions {
		if now.Sub(time.Unix(0, entry.touched.Load())) > s.sessionTTL && entry.mu.TryLock() {
			delete(s.sessions, existingKey)
			entry.mu.Unlock()
		}
	}

	if entry := s.sessions[key]; entry != nil {
		if !entry.mu.TryLock() {
			return nil, nil, errSessionStoreBusy
		}
		entry.touched.Store(now.UnixNano())
		return entry, func() {
			entry.touched.Store(time.Now().UnixNano())
			entry.mu.Unlock()
		}, nil
	}

	if len(s.sessions) >= s.maxSessions {
		var oldestKey string
		var oldest *chatSession
		var oldestAt int64
		for candidateKey, candidate := range s.sessions {
			if !candidate.mu.TryLock() {
				continue
			}
			touched := candidate.touched.Load()
			candidate.mu.Unlock()
			if oldest == nil || touched < oldestAt {
				oldestKey, oldest, oldestAt = candidateKey, candidate, touched
			}
		}
		if oldest == nil {
			return nil, nil, errSessionStoreFull
		}
		delete(s.sessions, oldestKey)
	}

	entry := &chatSession{replies: make(map[string]cachedChatReply)}
	entry.mu.Lock()
	entry.touched.Store(now.UnixNano())
	s.sessions[key] = entry
	return entry, func() {
		entry.touched.Store(time.Now().UnixNano())
		entry.mu.Unlock()
	}, nil
}

func (s *aiSessionStore) canCacheReply(entry *chatSession, now time.Time) bool {
	s.pruneReplies(entry, now)
	return len(entry.replies) < maxCachedChatReplies
}

func (s *aiSessionStore) replyCacheRetryAfter(entry *chatSession, now time.Time) time.Duration {
	var earliest time.Time
	for _, cached := range entry.replies {
		expires := cached.createdAt.Add(idempotencyTTL)
		if earliest.IsZero() || expires.Before(earliest) {
			earliest = expires
		}
	}
	if earliest.IsZero() || !earliest.After(now) {
		return time.Second
	}
	return earliest.Sub(now)
}

func (s *aiSessionStore) cacheReply(entry *chatSession, requestID, fingerprint string, result chatResponse, now time.Time) {
	s.pruneReplies(entry, now)
	entry.replies[requestID] = cachedChatReply{
		fingerprint: fingerprint,
		response:    result,
		createdAt:   now,
	}
}

func (s *aiSessionStore) pruneReplies(entry *chatSession, now time.Time) {
	for key, cached := range entry.replies {
		if now.Sub(cached.createdAt) > idempotencyTTL {
			delete(entry.replies, key)
		}
	}
}

func (s *aiSessionStore) appendTurn(entry *chatSession, turn chatTurn) {
	encoded, err := json.Marshal(turn.Contents)
	if err != nil || len(encoded) > maxStoredTurnBytes {
		userMessage := ""
		if len(turn.Contents) > 0 {
			userMessage = visibleText(turn.Contents[0])
		}
		assistantMessage := ""
		for index := len(turn.Contents) - 1; index >= 0; index-- {
			if turn.Contents[index].Role == "model" {
				assistantMessage = visibleText(turn.Contents[index])
				if assistantMessage != "" {
					break
				}
			}
		}
		turn.Contents = []geminiContent{
			textContent("user", truncateUTF8(userMessage, maxChatReplyBytes)),
			textContent("model", truncateUTF8(assistantMessage, maxChatReplyBytes)),
		}
	}
	entry.turns = append(entry.turns, turn)
	for len(entry.turns) > s.historyTurns || sessionHistorySize(entry.turns) > maxStoredSessionBytes {
		if len(entry.turns) <= 1 {
			entry.turns = nil
			return
		}
		entry.turns = append([]chatTurn(nil), entry.turns[1:]...)
	}
}

func sessionHistorySize(turns []chatTurn) int {
	encoded, err := json.Marshal(turns)
	if err != nil {
		return maxStoredSessionBytes + 1
	}
	return len(encoded)
}

type rateBucket struct {
	window time.Time
	count  int
}

type aiRateLimiter struct {
	mu      sync.Mutex
	limit   int
	buckets map[string]rateBucket
}

func newAIRateLimiter(limit int) *aiRateLimiter {
	return &aiRateLimiter{limit: limit, buckets: make(map[string]rateBucket)}
}

func (l *aiRateLimiter) allow(caller string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	for key, bucket := range l.buckets {
		if now.Sub(bucket.window) >= time.Minute {
			delete(l.buckets, key)
		}
	}
	if _, exists := l.buckets[caller]; !exists && len(l.buckets) >= 1024 {
		return false
	}
	bucket := l.buckets[caller]
	if bucket.window.IsZero() || now.Sub(bucket.window) >= time.Minute {
		bucket = rateBucket{window: now}
	}
	if bucket.count >= l.limit {
		l.buckets[caller] = bucket
		return false
	}
	bucket.count++
	l.buckets[caller] = bucket
	return true
}

type geminiContent struct {
	Role  string            `json:"role,omitempty"`
	Parts []json.RawMessage `json:"parts"`
}

type geminiFunctionCall struct {
	ID   string                     `json:"id,omitempty"`
	Name string                     `json:"name"`
	Args map[string]json.RawMessage `json:"args"`
}

type geminiFunctionDeclaration struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters"`
}

type geminiToolSet struct {
	FunctionDeclarations []geminiFunctionDeclaration `json:"functionDeclarations"`
}

type geminiRequest struct {
	Contents          []geminiContent `json:"contents"`
	SystemInstruction *geminiContent  `json:"systemInstruction,omitempty"`
	Tools             []geminiToolSet `json:"tools,omitempty"`
	ToolConfig        *struct {
		FunctionCallingConfig struct {
			Mode                 string   `json:"mode"`
			AllowedFunctionNames []string `json:"allowedFunctionNames,omitempty"`
		} `json:"functionCallingConfig"`
	} `json:"toolConfig,omitempty"`
	GenerationConfig struct {
		Temperature      float64        `json:"temperature"`
		MaxOutputTokens  int            `json:"maxOutputTokens"`
		ResponseMIMEType string         `json:"responseMimeType,omitempty"`
		ResponseSchema   map[string]any `json:"responseSchema,omitempty"`
	} `json:"generationConfig"`
}

type geminiResponse struct {
	Candidates []struct {
		Content      geminiContent `json:"content"`
		FinishReason string        `json:"finishReason"`
	} `json:"candidates"`
	UsageMetadata struct {
		PromptTokenCount     int `json:"promptTokenCount"`
		CandidatesTokenCount int `json:"candidatesTokenCount"`
		TotalTokenCount      int `json:"totalTokenCount"`
		ThoughtsTokenCount   int `json:"thoughtsTokenCount"`
	} `json:"usageMetadata"`
}

type geminiClient struct {
	apiKey          string
	endpoint        string
	httpClient      *http.Client
	model           string
	fallbackModel   string
	maxOutputTokens int
	maxRetryWait    time.Duration
}

type cloudRetryStats struct {
	Attempts       int
	Retries        int
	RetryWaitMS    int64
	LastHTTPStatus int
	FallbackUsed   bool
}

type providerError struct {
	status     int
	retryAfter time.Duration
	cause      error
	code       string
	stage      string
}

type providerResponseError struct {
	status int
	cause  error
}

func (e *providerResponseError) Error() string { return e.cause.Error() }
func (e *providerResponseError) Unwrap() error { return e.cause }

func (e *providerError) Error() string {
	if e.cause != nil {
		return e.cause.Error()
	}
	return fmt.Sprintf("Gemini API returned HTTP %d", e.status)
}

func (e *providerError) Unwrap() error { return e.cause }

type toolOutcome struct {
	call       geminiFunctionCall
	action     chatAction
	result     map[string]any
	durationMS int64
}

type chatRun struct {
	turn               []geminiContent
	reply              string
	actions            []chatAction
	usage              tokenUsage
	latency            latencyBreakdown
	model              string
	finalTextFromModel bool
}

type commandExecutor func(context.Context, string, command) (commandReply, bool, error)

func newGeminiClient(cfg aiConfig) *geminiClient {
	return &geminiClient{
		apiKey:   cfg.apiKey,
		endpoint: strings.TrimRight(cfg.endpoint, "/"),
		httpClient: &http.Client{
			Timeout: cfg.requestTimeout,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
		model:           cfg.model,
		fallbackModel:   cfg.fallbackModel,
		maxOutputTokens: cfg.maxOutputTokens,
		maxRetryWait:    cfg.maxRetryWait,
	}
}

func (c *geminiClient) generate(ctx context.Context, model string, contents []geminiContent, tools bool) (geminiResponse, string, error) {
	return c.generateWithInstruction(ctx, model, contents, tools, defaultGeminiSystemInstruction())
}

func defaultGeminiSystemInstruction() string {
	return "You are ExperienceAI, a Windows personal assistant. Use only the typed native capabilities provided when the user explicitly requests an action. Prefer native application, window, text input, shortcut, browser, audio, media, display, document, folder, routine, and system APIs; do not use Visual Autopilot for tasks those capabilities can complete. For multi-step native workflows, prefer execute_action_plan with explicit step dependencies rather than making one inference round per simple operation. When calling type_text with generated content, pass plain single-line text without newlines, markdown, or control characters. Never invent or claim success; rely on the confirmed function response. Power actions (lock, sleep, restart, shutdown) require local approval and may be denied; ordinary native actions run automatically. Never request shell, arbitrary code execution, credentials, or unrestricted file paths. Document creation and editing are limited to the configured or default ExperienceAI folder."
}

func (c *geminiClient) generateWithInstruction(
	ctx context.Context,
	model string,
	contents []geminiContent,
	tools bool,
	instruction string,
) (geminiResponse, string, error) {
	return c.generateWithToolSet(ctx, model, contents, tools, instruction, nativeGeminiTools())
}

func (c *geminiClient) generateWithInstructionLimit(
	ctx context.Context,
	model string,
	contents []geminiContent,
	tools bool,
	instruction string,
	maxOutputTokens int,
) (geminiResponse, string, error) {
	result, usedModel, _, err := c.generateWithToolSetMeasuredLimit(
		ctx, model, contents, tools, instruction, nativeGeminiTools(), maxOutputTokens, nil, nil,
	)
	return result, usedModel, err
}

func (c *geminiClient) generateToolFree(
	ctx context.Context,
	model string,
	contents []geminiContent,
	instruction string,
	maxOutputTokens int,
	temperature float64,
) (geminiResponse, string, error) {
	result, usedModel, _, err := c.generateWithToolSetMeasuredOptions(
		ctx, model, contents, false, instruction, nil, maxOutputTokens, temperature, nil, nil,
	)
	return result, usedModel, err
}

var (
	geminiToolModeMu    sync.RWMutex
	geminiToolModeCache = make(map[string]string)
)

func (c *geminiClient) generateFunctionCall(
	ctx context.Context,
	model string,
	contents []geminiContent,
	instruction string,
	maxOutputTokens int,
	temperature float64,
	toolSet []geminiToolSet,
	forcedFunctionName string,
) (geminiResponse, string, int, error) {
	key := c.endpoint + "|" + model
	geminiToolModeMu.RLock()
	mode := geminiToolModeCache[key]
	geminiToolModeMu.RUnlock()
	if mode == "" {
		mode = "ANY"
	}
	res, status, err := c.generateOnceFunctionCall(ctx, model, contents, instruction, maxOutputTokens, temperature, toolSet, mode, forcedFunctionName)
	if err == nil {
		geminiToolModeMu.Lock()
		geminiToolModeCache[key] = mode
		geminiToolModeMu.Unlock()
		return res, model, status, nil
	}
	if status == http.StatusBadRequest && mode == "ANY" {
		geminiToolModeMu.Lock()
		geminiToolModeCache[key] = "AUTO"
		geminiToolModeMu.Unlock()
		res2, status2, err2 := c.generateOnceFunctionCall(ctx, model, contents, instruction, maxOutputTokens, temperature, toolSet, "AUTO", "")
		return res2, model, status2, err2
	}
	return res, model, status, err
}

func (c *geminiClient) generateOnceFunctionCall(
	ctx context.Context,
	model string,
	contents []geminiContent,
	instructionText string,
	maxOutputTokens int,
	temperature float64,
	toolSet []geminiToolSet,
	mode string,
	forcedFunctionName string,
) (geminiResponse, int, error) {
	instruction := textContent("", instructionText)
	requestBody := geminiRequest{Contents: contents, SystemInstruction: &instruction}
	if temperature <= 0 {
		temperature = defaultGeminiTemperature
	}
	requestBody.GenerationConfig.Temperature = temperature
	requestBody.GenerationConfig.MaxOutputTokens = maxOutputTokens
	if requestBody.GenerationConfig.MaxOutputTokens < 1 {
		requestBody.GenerationConfig.MaxOutputTokens = defaultAIConfig().maxOutputTokens
	}
	requestBody.Tools = toolSet
	requestBody.ToolConfig = &struct {
		FunctionCallingConfig struct {
			Mode                 string   `json:"mode"`
			AllowedFunctionNames []string `json:"allowedFunctionNames,omitempty"`
		} `json:"functionCallingConfig"`
	}{}
	requestBody.ToolConfig.FunctionCallingConfig.Mode = mode
	if mode == "ANY" && forcedFunctionName != "" {
		requestBody.ToolConfig.FunctionCallingConfig.AllowedFunctionNames = []string{forcedFunctionName}
	}
	body, err := json.Marshal(requestBody)
	if err != nil {
		return geminiResponse{}, 0, fmt.Errorf("encode Gemini request: %w", err)
	}
	if len(body) > maxGeminiRequestBytes {
		return geminiResponse{}, 0, errors.New("Gemini request exceeded the size limit")
	}
	target := c.endpoint + "/models/" + url.PathEscape(model) + ":generateContent"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return geminiResponse{}, 0, fmt.Errorf("create Gemini request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-goog-api-key", c.apiKey)

	response, err := c.httpClient.Do(request)
	if err != nil {
		return geminiResponse{}, 0, fmt.Errorf("Gemini API request failed: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		rawErr, _ := io.ReadAll(io.LimitReader(response.Body, 4096))
		code, detail := parseTerraProviderError(rawErr)
		return geminiResponse{}, response.StatusCode, &providerError{
			status:     response.StatusCode,
			code:       code,
			stage:      "http_response",
			retryAfter: parseRetryAfter(response.Header.Get("Retry-After"), time.Now()),
			cause:      errors.New(detail),
		}
	}
	limited := io.LimitReader(response.Body, maxAIResponseBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return geminiResponse{}, response.StatusCode, &providerResponseError{
			status: response.StatusCode, cause: fmt.Errorf("read Gemini response: %w", err),
		}
	}
	if len(data) > maxAIResponseBytes {
		return geminiResponse{}, response.StatusCode, &providerResponseError{
			status: response.StatusCode, cause: errors.New("Gemini response exceeded the size limit"),
		}
	}
	var decoded geminiResponse
	if err := json.Unmarshal(data, &decoded); err != nil {
		return geminiResponse{}, response.StatusCode, &providerResponseError{
			status: response.StatusCode, cause: fmt.Errorf("decode Gemini response: %w", err),
		}
	}
	return decoded, response.StatusCode, nil
}

func (c *geminiClient) generateStructuredJSON(
	ctx context.Context,
	model string,
	contents []geminiContent,
	instruction string,
	maxOutputTokens int,
	temperature float64,
	schema map[string]any,
) (geminiResponse, string, int, error) {
	res, status, err := c.generateOnceStructured(ctx, model, contents, instruction, maxOutputTokens, temperature, "application/json", schema)
	if err != nil && status == http.StatusBadRequest && len(schema) > 0 {
		res2, status2, err2 := c.generateOnceStructured(ctx, model, contents, instruction, maxOutputTokens, temperature, "application/json", nil)
		return res2, model, status2, err2
	}
	return res, model, status, err
}

func (c *geminiClient) generateOnceStructured(
	ctx context.Context,
	model string,
	contents []geminiContent,
	instructionText string,
	maxOutputTokens int,
	temperature float64,
	mimeType string,
	schema map[string]any,
) (geminiResponse, int, error) {
	instruction := textContent("", instructionText)
	requestBody := geminiRequest{Contents: contents, SystemInstruction: &instruction}
	if temperature <= 0 {
		temperature = defaultGeminiTemperature
	}
	requestBody.GenerationConfig.Temperature = temperature
	requestBody.GenerationConfig.MaxOutputTokens = maxOutputTokens
	if requestBody.GenerationConfig.MaxOutputTokens < 1 {
		requestBody.GenerationConfig.MaxOutputTokens = defaultAIConfig().maxOutputTokens
	}
	requestBody.GenerationConfig.ResponseMIMEType = mimeType
	requestBody.GenerationConfig.ResponseSchema = schema
	body, err := json.Marshal(requestBody)
	if err != nil {
		return geminiResponse{}, 0, fmt.Errorf("encode Gemini request: %w", err)
	}
	if len(body) > maxGeminiRequestBytes {
		return geminiResponse{}, 0, errors.New("Gemini request exceeded the size limit")
	}
	target := c.endpoint + "/models/" + url.PathEscape(model) + ":generateContent"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return geminiResponse{}, 0, fmt.Errorf("create Gemini request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-goog-api-key", c.apiKey)

	response, err := c.httpClient.Do(request)
	if err != nil {
		return geminiResponse{}, 0, fmt.Errorf("Gemini API request failed: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxAIResponseBytes))
		return geminiResponse{}, response.StatusCode, &providerError{
			status:     response.StatusCode,
			retryAfter: parseRetryAfter(response.Header.Get("Retry-After"), time.Now()),
			cause:      fmt.Errorf("Gemini API returned HTTP %d", response.StatusCode),
		}
	}
	limited := io.LimitReader(response.Body, maxAIResponseBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return geminiResponse{}, response.StatusCode, &providerResponseError{
			status: response.StatusCode, cause: fmt.Errorf("read Gemini response: %w", err),
		}
	}
	if len(data) > maxAIResponseBytes {
		return geminiResponse{}, response.StatusCode, &providerResponseError{
			status: response.StatusCode, cause: errors.New("Gemini response exceeded the size limit"),
		}
	}
	var decoded geminiResponse
	if err := json.Unmarshal(data, &decoded); err != nil {
		return geminiResponse{}, response.StatusCode, &providerResponseError{
			status: response.StatusCode, cause: fmt.Errorf("decode Gemini response: %w", err),
		}
	}
	return decoded, response.StatusCode, nil
}

func (c *geminiClient) generateTextForTyping(ctx context.Context, prompt string, detailed bool) (string, string, int64, error) {
	maxTokens := 256
	if detailed {
		maxTokens = 512
	}
	instruction := "Generate ONLY the exact plain text to type into the user's focused input field. Do not include any preamble, explanation, outro, quotes, markdown formatting, newlines, or control characters. Output one clean block of text ready to be typed directly."
	started := time.Now()
	response, usedModel, err := c.generateToolFree(
		ctx, c.model, []geminiContent{textContent("user", prompt)}, instruction, maxTokens, 0.7,
	)
	elapsedMS := time.Since(started).Milliseconds()
	if err != nil {
		return "", usedModel, elapsedMS, err
	}
	if len(response.Candidates) == 0 {
		return "", usedModel, elapsedMS, errors.New("Gemini returned no candidate text to type")
	}
	text := sanitizeGeneratedTypeText(visibleText(response.Candidates[0].Content))
	if text == "" {
		return "", usedModel, elapsedMS, errors.New("Gemini returned empty text to type")
	}
	return text, usedModel, elapsedMS, nil
}

func (c *geminiClient) generateMultilineTextForTyping(ctx context.Context, prompt string, detailed bool) (string, string, int64, error) {
	maxTokens := 384
	if detailed {
		maxTokens = 768
	}
	instruction := "Generate ONLY the exact plain text ready to type directly into the user's document or editor. Bullet lists and normal line breaks are allowed. Do not include any preamble, explanation, outro, or markdown code fences."
	started := time.Now()
	response, usedModel, err := c.generateToolFree(
		ctx, c.model, []geminiContent{textContent("user", prompt)}, instruction, maxTokens, 0.7,
	)
	elapsedMS := time.Since(started).Milliseconds()
	if err != nil {
		return "", usedModel, elapsedMS, err
	}
	if len(response.Candidates) == 0 {
		return "", usedModel, elapsedMS, errors.New("Gemini returned no candidate text to type")
	}
	text := sanitizeMultilineGeneratedText(visibleText(response.Candidates[0].Content))
	if text == "" {
		return "", usedModel, elapsedMS, errors.New("Gemini returned empty text to type")
	}
	return text, usedModel, elapsedMS, nil
}

func (c *geminiClient) generateWithToolSet(
	ctx context.Context,
	model string,
	contents []geminiContent,
	tools bool,
	instruction string,
	toolSet []geminiToolSet,
) (geminiResponse, string, error) {
	result, usedModel, _, err := c.generateWithToolSetMeasured(
		ctx, model, contents, tools, instruction, toolSet, nil, nil,
	)
	return result, usedModel, err
}

func (c *geminiClient) generateWithToolSetMeasured(
	ctx context.Context,
	model string,
	contents []geminiContent,
	tools bool,
	instruction string,
	toolSet []geminiToolSet,
	beforeRequest func(string) (int, error),
	observeRequest func(visualInferenceDiagnostic),
) (geminiResponse, string, []visualInferenceDiagnostic, error) {
	return c.generateWithToolSetMeasuredLimit(
		ctx, model, contents, tools, instruction, toolSet, c.maxOutputTokens, beforeRequest, observeRequest,
	)
}

func (c *geminiClient) generateWithToolSetMeasuredLimit(
	ctx context.Context,
	model string,
	contents []geminiContent,
	tools bool,
	instruction string,
	toolSet []geminiToolSet,
	maxOutputTokens int,
	beforeRequest func(string) (int, error),
	observeRequest func(visualInferenceDiagnostic),
) (geminiResponse, string, []visualInferenceDiagnostic, error) {
	return c.generateWithToolSetMeasuredOptions(
		ctx, model, contents, tools, instruction, toolSet, maxOutputTokens, defaultGeminiTemperature, beforeRequest, observeRequest,
	)
}

func (c *geminiClient) generateWithToolSetMeasuredOptions(
	ctx context.Context,
	model string,
	contents []geminiContent,
	tools bool,
	instruction string,
	toolSet []geminiToolSet,
	maxOutputTokens int,
	temperature float64,
	beforeRequest func(string) (int, error),
	observeRequest func(visualInferenceDiagnostic),
) (geminiResponse, string, []visualInferenceDiagnostic, error) {
	diagnostics := make([]visualInferenceDiagnostic, 0, 3)
	activeModel := model
	generate := func(requestModel string) (geminiResponse, error) {
		estimatedInput := 0
		if beforeRequest != nil {
			var err error
			estimatedInput, err = beforeRequest(requestModel)
			if err != nil {
				return geminiResponse{}, err
			}
		}
		started := time.Now()
		result, err := c.generateOnce(ctx, requestModel, contents, tools, instruction, toolSet, maxOutputTokens, temperature)
		diagnostic := visualInferenceDiagnostic{
			Model: requestModel, LatencyMS: time.Since(started).Milliseconds(),
			EstimatedInputTokens: estimatedInput,
		}
		if err == nil {
			diagnostic.ProviderHTTPStatus = http.StatusOK
			diagnostic.InputTokens = result.UsageMetadata.PromptTokenCount
			diagnostic.OutputTokens = result.UsageMetadata.CandidatesTokenCount
			diagnostic.ThoughtsTokens = result.UsageMetadata.ThoughtsTokenCount
			diagnostic.TotalTokens = result.UsageMetadata.TotalTokenCount
		} else {
			var apiErr *providerError
			if errors.As(err, &apiErr) {
				diagnostic.ProviderHTTPStatus = apiErr.status
			} else {
				var responseErr *providerResponseError
				if errors.As(err, &responseErr) {
					diagnostic.ProviderHTTPStatus = responseErr.status
				}
			}
			diagnostic.FailureReason = sanitizeVisualInferenceFailure(err)
		}
		diagnostics = append(diagnostics, diagnostic)
		if observeRequest != nil {
			observeRequest(diagnostic)
		}
		return result, err
	}

	maxWait := c.maxRetryWait
	if maxWait <= 0 {
		maxWait = 2500 * time.Millisecond
	}
	var lastRetryStats cloudRetryStats
	_ = lastRetryStats

	for attempt := 0; attempt < 2; attempt++ {
		result, err := generate(activeModel)
		lastRetryStats.Attempts++
		if err == nil {
			lastRetryStats.LastHTTPStatus = http.StatusOK
			return result, activeModel, diagnostics, nil
		}
		var apiErr *providerError
		if !errors.As(err, &apiErr) {
			return geminiResponse{}, activeModel, diagnostics, err
		}
		lastRetryStats.LastHTTPStatus = apiErr.status
		if apiErr.status != http.StatusTooManyRequests && apiErr.status != http.StatusServiceUnavailable {
			return geminiResponse{}, activeModel, diagnostics, err
		}
		if attempt == 0 {
			// If Retry-After exceeds our cap and we have a fallback model, skip waiting and fail over right away.
			if apiErr.retryAfter > maxWait && c.fallbackModel != "" && activeModel != c.fallbackModel {
				lastRetryStats.Retries++
				lastRetryStats.FallbackUsed = true
				fallbackResult, fallbackErr := generate(c.fallbackModel)
				lastRetryStats.Attempts++
				if fallbackErr == nil {
					lastRetryStats.LastHTTPStatus = http.StatusOK
					return fallbackResult, c.fallbackModel, diagnostics, nil
				}
				var fbErr *providerError
				if errors.As(fallbackErr, &fbErr) {
					lastRetryStats.LastHTTPStatus = fbErr.status
				}
				return geminiResponse{}, c.fallbackModel, diagnostics, fallbackErr
			}
			waitDelay := apiErr.retryAfter
			if waitDelay > maxWait {
				waitDelay = maxWait
			}
			lastRetryStats.Retries++
			waitStarted := time.Now()
			if waitErr := waitForRetry(ctx, waitDelay); waitErr != nil {
				lastRetryStats.RetryWaitMS += time.Since(waitStarted).Milliseconds()
				return geminiResponse{}, activeModel, diagnostics, waitErr
			}
			lastRetryStats.RetryWaitMS += time.Since(waitStarted).Milliseconds()
			continue
		}
		if c.fallbackModel != "" && activeModel != c.fallbackModel {
			lastRetryStats.FallbackUsed = true
			fallbackResult, fallbackErr := generate(c.fallbackModel)
			lastRetryStats.Attempts++
			if fallbackErr == nil {
				lastRetryStats.LastHTTPStatus = http.StatusOK
				return fallbackResult, c.fallbackModel, diagnostics, nil
			}
			var fbErr *providerError
			if errors.As(fallbackErr, &fbErr) {
				lastRetryStats.LastHTTPStatus = fbErr.status
			}
			return geminiResponse{}, c.fallbackModel, diagnostics, fallbackErr
		}
		return geminiResponse{}, activeModel, diagnostics, err
	}
	return geminiResponse{}, activeModel, diagnostics, errors.New("Gemini request did not complete")
}

func (c *geminiClient) generateOnce(
	ctx context.Context,
	model string,
	contents []geminiContent,
	useTools bool,
	instructionText string,
	toolSet []geminiToolSet,
	maxOutputTokens int,
	temperature float64,
) (geminiResponse, error) {
	instruction := textContent("", instructionText)
	requestBody := geminiRequest{Contents: contents, SystemInstruction: &instruction}
	if temperature <= 0 {
		temperature = defaultGeminiTemperature
	}
	requestBody.GenerationConfig.Temperature = temperature
	requestBody.GenerationConfig.MaxOutputTokens = maxOutputTokens
	if requestBody.GenerationConfig.MaxOutputTokens < 1 {
		requestBody.GenerationConfig.MaxOutputTokens = defaultAIConfig().maxOutputTokens
	}
	if useTools {
		requestBody.Tools = toolSet
		requestBody.ToolConfig = &struct {
			FunctionCallingConfig struct {
				Mode                 string   `json:"mode"`
				AllowedFunctionNames []string `json:"allowedFunctionNames,omitempty"`
			} `json:"functionCallingConfig"`
		}{}
		requestBody.ToolConfig.FunctionCallingConfig.Mode = "AUTO"
	}
	body, err := json.Marshal(requestBody)
	if err != nil {
		return geminiResponse{}, fmt.Errorf("encode Gemini request: %w", err)
	}
	if len(body) > maxGeminiRequestBytes {
		return geminiResponse{}, errors.New("Gemini request exceeded the size limit")
	}
	target := c.endpoint + "/models/" + url.PathEscape(model) + ":generateContent"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target, bytes.NewReader(body))
	if err != nil {
		return geminiResponse{}, fmt.Errorf("create Gemini request: %w", err)
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("x-goog-api-key", c.apiKey)

	response, err := c.httpClient.Do(request)
	if err != nil {
		return geminiResponse{}, fmt.Errorf("Gemini API request failed: %w", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxAIResponseBytes))
		return geminiResponse{}, &providerError{
			status:     response.StatusCode,
			retryAfter: parseRetryAfter(response.Header.Get("Retry-After"), time.Now()),
			cause:      fmt.Errorf("Gemini API returned HTTP %d", response.StatusCode),
		}
	}
	limited := io.LimitReader(response.Body, maxAIResponseBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return geminiResponse{}, &providerResponseError{
			status: response.StatusCode, cause: fmt.Errorf("read Gemini response: %w", err),
		}
	}
	if len(data) > maxAIResponseBytes {
		return geminiResponse{}, &providerResponseError{
			status: response.StatusCode, cause: errors.New("Gemini response exceeded the size limit"),
		}
	}
	var decoded geminiResponse
	if err := json.Unmarshal(data, &decoded); err != nil {
		return geminiResponse{}, &providerResponseError{
			status: response.StatusCode, cause: fmt.Errorf("Gemini returned malformed JSON: %w", err),
		}
	}
	if len(decoded.Candidates) == 0 || decoded.Candidates[0].Content.Role != "model" ||
		len(decoded.Candidates[0].Content.Parts) == 0 {
		return geminiResponse{}, &providerResponseError{
			status: response.StatusCode, cause: errors.New("Gemini response did not contain a model candidate"),
		}
	}
	return decoded, nil
}

func parseRetryAfter(value string, now time.Time) time.Duration {
	if value == "" {
		return time.Second
	}
	if seconds, err := strconv.ParseInt(value, 10, 64); err == nil && seconds >= 0 {
		if seconds > (1<<63-1)/int64(time.Second) {
			return time.Duration(1<<63 - 1)
		}
		return time.Duration(seconds) * time.Second
	}
	if when, err := http.ParseTime(value); err == nil && when.After(now) {
		return when.Sub(now)
	}
	return time.Second
}

func waitForRetry(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func nativeGeminiTools() []geminiToolSet {
	stringSchema := func(description string, values ...string) map[string]any {
		schema := map[string]any{"type": "STRING", "description": description}
		if len(values) > 0 {
			schema["enum"] = values
		}
		return schema
	}
	integerSchema := func(description string, minimum, maximum int) map[string]any {
		return map[string]any{"type": "INTEGER", "description": description, "minimum": minimum, "maximum": maximum}
	}
	objectSchema := func(properties map[string]any, required ...string) map[string]any {
		schema := map[string]any{"type": "OBJECT", "properties": properties}
		if len(required) > 0 {
			schema["required"] = required
		}
		return schema
	}
	apps := []string{"chrome", "brave", "edge", "firefox", "valorant", "riot_client", "spotify", "obs",
		"discord", "vscode", "antigravity", "word", "notepad", "calculator"}
	browsers := []string{"default", "chrome", "brave", "edge", "firefox"}
	declarations := []geminiFunctionDeclaration{
		{
			Name:        "ping",
			Description: "Check whether the Windows agent is connected.",
			Parameters:  objectSchema(map[string]any{}),
		},
		{
			Name:        "get_status",
			Description: "Get CPU, memory, GPU adapter, battery, network, Windows, and permission status.",
			Parameters:  objectSchema(map[string]any{}),
		},
		{
			Name:        "launch_approved_app",
			Description: "Launch one approved app on the connected Windows agent.",
			Parameters: objectSchema(map[string]any{
				"app": stringSchema("Compatibility command; use notepad or calculator.", "notepad", "calculator"),
			}, "app"),
		},
		{Name: "list_applications", Description: "List locally discovered installed applications from ExperienceAI's fixed allowlist.",
			Parameters: objectSchema(map[string]any{
				"refresh": map[string]any{"type": "BOOLEAN", "description": "Optional flag to bypass the discovery cache."},
			})},
		{Name: "launch_application", Description: "Launch an installed application by allowlisted ID or safe installed display name (e.g., obsidian, steam, telegram) and focus its window.",
			Parameters: objectSchema(map[string]any{"app": stringSchema("Allowlisted app ID or safe installed application name (1-64 chars).")}, "app")},
		{Name: "manage_application", Description: "Focus, restore, minimize, maximize, or gracefully close a permitted application.",
			Parameters: objectSchema(map[string]any{
				"app":       stringSchema("Allowlisted application ID.", apps...),
				"operation": stringSchema("Window operation.", "focus", "restore", "minimize", "minimise", "maximize", "close"),
			}, "app", "operation")},
		{Name: "window_action", Description: "List, focus, restore, minimize, maximize, close, resize, snap, or switch application windows.",
			Parameters: objectSchema(map[string]any{
				"operation":    stringSchema("Window operation.", "list", "focus", "restore", "minimize", "maximize", "close", "resize", "snap", "switch"),
				"app":          stringSchema("Optional allowlisted application ID.", apps...),
				"window_title": stringSchema("Optional window title substring."),
				"position":     stringSchema("Required for snap.", "left", "right", "top", "bottom", "top_left", "top_right", "bottom_left", "bottom_right", "center"),
				"width":        integerSchema("Required for resize (200-7680).", 200, 7680),
				"height":       integerSchema("Required for resize (150-4320).", 150, 4320),
				"direction":    stringSchema("Optional for switch.", "next", "previous"),
			}, "operation")},
		{Name: "type_text", Description: "Insert exact literal text (no Enter, tabs, or control characters) into the currently focused editable control. Blocked in password fields and terminals.",
			Parameters: objectSchema(map[string]any{
				"text":         stringSchema("Exact text to insert (1-4000 chars)."),
				"app":          stringSchema("Optional allowlisted app to focus first.", apps...),
				"window_title": stringSchema("Optional window title substring to focus first."),
			}, "text")},
		{Name: "keyboard_shortcut", Description: "Send one allowlisted editing shortcut to a safe foreground window.",
			Parameters: objectSchema(map[string]any{
				"shortcut":     stringSchema("Shortcut name.", "copy", "cut", "paste", "undo", "redo", "select_all", "save", "find", "bold", "italic", "underline", "escape"),
				"app":          stringSchema("Optional allowlisted app to focus first.", apps...),
				"window_title": stringSchema("Optional window title substring to focus first."),
			}, "shortcut")},
		{Name: "browser_action", Description: "Manage browser tabs and navigation shortcuts in a supported browser window.",
			Parameters: objectSchema(map[string]any{
				"operation": stringSchema("Browser tab operation.", "new_tab", "close_tab", "reopen_tab", "next_tab", "previous_tab", "refresh", "back", "forward", "focus_address_bar", "switch_tab"),
				"browser":   stringSchema("Optional target browser.", browsers...),
				"value":     integerSchema("Tab index 1-9 for switch_tab.", 1, 9),
			}, "operation")},
		{Name: "open_url", Description: "Open an absolute HTTP or HTTPS address in an installed browser; embedded credentials and other schemes are rejected.",
			Parameters: objectSchema(map[string]any{
				"url":     stringSchema("Absolute HTTP or HTTPS URL."),
				"browser": stringSchema("Browser to use.", browsers...),
			}, "url")},
		{Name: "search_web", Description: "Search Google or YouTube using a validated query and optional installed browser.",
			Parameters: objectSchema(map[string]any{
				"engine":  stringSchema("Search engine.", "google", "youtube"),
				"query":   stringSchema("Search phrase, up to 512 characters."),
				"browser": stringSchema("Optional browser.", browsers...),
			}, "engine", "query")},
		{Name: "open_website", Description: "Open a named website from the fixed website allowlist.",
			Parameters: objectSchema(map[string]any{
				"target":  stringSchema("Website.", "google", "youtube", "twitch", "chatgpt"),
				"browser": stringSchema("Optional browser.", browsers...),
			}, "target")},
		{Name: "spotify_search", Description: "Open a search in the installed Spotify application. Spotify handles sign-in and account restrictions.",
			Parameters: objectSchema(map[string]any{
				"query": stringSchema("Search phrase, up to 512 characters."),
			}, "query")},
		{Name: "spotify_play", Description: "Open Spotify (music only; NEVER use for video streaming services like Netflix, Prime Video, Disney+, Hotstar, Hulu, or YouTube) and play a requested song, artist, or playlist (or resume playback if query is omitted).",
			Parameters: objectSchema(map[string]any{
				"query": stringSchema("Optional song, artist, or playlist to play, up to 512 characters."),
			})},
		{Name: "list_audio_devices", Description: "List active speaker and microphone endpoints so a later audio command can target one.",
			Parameters: objectSchema(map[string]any{})},
		{Name: "audio_control", Description: "Read or change volume/mute on the default or explicitly selected audio endpoint.",
			Parameters: objectSchema(map[string]any{
				"target":      stringSchema("Audio flow.", "speakers", "microphone"),
				"operation":   stringSchema("Audio operation.", "get", "set_volume", "volume_up", "volume_down", "mute", "unmute", "toggle_mute"),
				"value":       integerSchema("Percentage 0-100 for set_volume or step 1-100 for volume_up/volume_down.", 0, 100),
				"endpoint_id": stringSchema("Optional exact ID from list_audio_devices."),
			}, "target", "operation")},
		{Name: "media_control", Description: "List or control a system media session through Windows media-session APIs.",
			Parameters: objectSchema(map[string]any{
				"operation": stringSchema("Media operation.", "list", "play", "pause", "toggle", "next", "previous"),
				"app":       stringSchema("Optional media source filter.", "spotify", "chrome", "brave", "edge", "firefox"),
			}, "operation")},
		{Name: "display_action", Description: "List displays, read brightness, set brightness, or step brightness up/down using WMI for internal displays and DDC/CI for external monitors.",
			Parameters: objectSchema(map[string]any{
				"operation":     stringSchema("Display operation.", "list", "get_brightness", "set_brightness", "brightness_up", "brightness_down"),
				"display_index": integerSchema("Display index from list (defaults to 0 for get/up/down; required for set_brightness).", 0, 15),
				"value":         integerSchema("Brightness percentage (0-100 for set_brightness; optional step 1-100 for up/down).", 0, 100),
			}, "operation")},
		{Name: "create_document", Description: "Create a text or Word-compatible document in the locally configured document folder; existing files are never overwritten.",
			Parameters: objectSchema(map[string]any{
				"title":   stringSchema("File title, without a path."),
				"content": stringSchema("Document body."),
				"format":  stringSchema("Document format.", "txt", "docx"),
				"folder":  stringSchema("Only the configured folder or the default documents folder.", "configured", "documents"),
			}, "title", "content", "format", "folder")},
		{Name: "document_action", Description: "List, read, open, append, replace, or save documents inside the authorized ExperienceAI folder.",
			Parameters: objectSchema(map[string]any{
				"operation":    stringSchema("Document operation.", "list", "read", "open", "append", "replace", "save"),
				"title":        stringSchema("Document title without extension or path."),
				"content":      stringSchema("Content for append or replace."),
				"format":       stringSchema("Document format.", "txt", "docx"),
				"folder":       stringSchema("Authorized folder alias.", "configured", "documents"),
				"app":          stringSchema("Optional app to focus for save.", apps...),
				"window_title": stringSchema("Optional window title for save."),
			}, "operation")},
		{Name: "open_folder", Description: "Open or list a supported Windows folder or the locally configured document folder.",
			Parameters: objectSchema(map[string]any{
				"folder":    stringSchema("Folder alias; no raw paths are accepted.", "desktop", "documents", "downloads", "pictures", "music", "videos", "configured"),
				"operation": stringSchema("Optional operation.", "open", "list"),
			}, "folder")},
		{Name: "list_routines", Description: "List locally configured multi-action routines.",
			Parameters: objectSchema(map[string]any{})},
		{Name: "run_routine", Description: "Run a locally configured multi-action routine by name.",
			Parameters: objectSchema(map[string]any{
				"target": stringSchema("Configured routine name."),
			}, "target")},
		{Name: "execute_action_plan", Description: "Execute 1-6 allowlisted native actions as a bounded dependency-verified plan. Independent read-only steps run concurrently.",
			Parameters: objectSchema(map[string]any{
				"steps": map[string]any{
					"type":        "ARRAY",
					"description": "Ordered list of 1-6 native steps.",
					"items": map[string]any{
						"type": "OBJECT",
						"properties": map[string]any{
							"id":         stringSchema("Unique step id (1-32 chars)."),
							"command":    stringSchema("Allowlisted native command name."),
							"args":       map[string]any{"type": "OBJECT", "description": "Typed arguments for the command."},
							"depends_on": map[string]any{"type": "ARRAY", "items": map[string]any{"type": "STRING"}, "description": "Earlier step IDs that must succeed first."},
						},
						"required": []string{"id", "command"},
					},
				},
			}, "steps")},
		{Name: "take_screenshot", Description: "Capture a fullscreen screenshot or an application window screenshot, save it as PNG in the configured Downloads/screenshots folder, and copy it to the Windows clipboard.",
			Parameters: objectSchema(map[string]any{
				"app":          stringSchema("Optional application ID or safe installed app name to capture its window area."),
				"window_title": stringSchema("Optional window title substring to capture."),
			})},
		{Name: "bluetooth_action", Description: "Inspect Windows Bluetooth radio state and connected/disconnected paired devices, toggle Bluetooth on/off, or disconnect a paired Bluetooth device.",
			Parameters: objectSchema(map[string]any{
				"operation": stringSchema("Bluetooth operation.", "status", "list", "enable", "disable", "device_status", "disconnect"),
				"target":    stringSchema("Optional paired Bluetooth device name (required for device_status and disconnect)."),
			}, "operation")},
		{Name: "calculator_action", Description: "Evaluate an arithmetic expression natively inside Windows Calculator, press Equals, and verify the displayed result.",
			Parameters: objectSchema(map[string]any{
				"expression": stringSchema("Arithmetic expression (digits, ., +, -, *, /, %, parentheses)."),
			}, "expression")},
		{Name: "browser_dom_action", Description: "Perform scoped semantic browser automation via EXPaiBr (navigate, tabs, find/click elements, select profile, search, insert text, select option, scroll, history, wait for transition, playback verification, read visible text/title/article/headings/section/tables/links) without accessing cookies or passwords.",
			Parameters: objectSchema(map[string]any{
				"operation":    stringSchema("Browser automation operation.", "navigate", "find_elements", "click_element", "select_profile", "search", "wait_transition", "read_visible_text", "read_article", "read_title", "read_headings", "find_section", "list_tabs", "switch_tab", "open_tab", "scroll", "select_option", "insert_text", "go_back", "go_forward", "read_tables", "read_links", "check_playback", "play_media", "capture_tab", "find_in_page", "observe", "find_controls", "inspect_element", "read_content", "read_section", "hover_element", "expand_element", "focus_element", "press_allowed_key", "wait_for_condition", "awareness_snapshot", "capture_region"),
				"browser":      stringSchema("Optional browser.", browsers...),
				"url":          stringSchema("HTTP/HTTPS URL for navigate or open_tab."),
				"target":       stringSchema("Profile, section, tab name, or control label."),
				"element_name": stringSchema("Optional semantic control name."),
				"query":        stringSchema("Search phrase for search."),
				"text":         stringSchema("Exact text or option value for insert_text or select_option."),
				"direction":    stringSchema("Scroll direction.", "up", "down", "top", "bottom"),
				"value":        map[string]any{"type": "INTEGER", "description": "Tab ID for switch_tab."},
				"limit":        map[string]any{"type": "INTEGER", "description": "Optional heading limit (1-50) for read_headings."},
			}, "operation")},
		{Name: "power_action", Description: "Lock, sleep, restart, or shut down Windows. Lock and sleep run automatically; restart and shutdown require explicit local approval.",
			Parameters: objectSchema(map[string]any{
				"operation": stringSchema("Power action.", "lock", "sleep", "restart", "shutdown"),
			}, "operation")},
	}
	return []geminiToolSet{{FunctionDeclarations: declarations}}
}

func (c *geminiClient) runChat(
	ctx context.Context,
	history []chatTurn,
	message string,
	deviceID string,
	maxCalls int,
	execute commandExecutor,
) (chatRun, error) {
	return c.runChatWithInstruction(
		ctx, history, message, deviceID, maxCalls, execute, c.model, c.maxOutputTokens, defaultGeminiSystemInstruction(),
	)
}

func (c *geminiClient) runChatWithInstruction(
	ctx context.Context,
	history []chatTurn,
	message string,
	deviceID string,
	maxCalls int,
	execute commandExecutor,
	model string,
	maxOutputTokens int,
	instruction string,
) (chatRun, error) {
	run := chatRun{turn: []geminiContent{textContent("user", message)}, model: model}
	seenCalls := make(map[string]toolOutcome)
	seenIDs := make(map[string]string)
	contents := flattenTurns(history)
	contents = append(contents, run.turn...)
	toolCallCount := 0
	activeModel := model

	for generation := 0; generation < maxFunctionRounds+2; generation++ {
		useTools := generation < maxFunctionRounds && toolCallCount < maxCalls
		inferStarted := time.Now()
		providerResponse, usedModel, diags, err := c.generateWithToolSetMeasuredLimit(
			ctx, activeModel, contents, useTools, instruction, nativeGeminiTools(), maxOutputTokens, nil, nil,
		)
		run.latency.AIInferenceMS += time.Since(inferStarted).Milliseconds()
		run.latency.CloudAttempts += len(diags)
		if len(diags) > 1 {
			run.latency.CloudRetries += len(diags) - 1
			var reqSum int64
			for _, d := range diags {
				reqSum += d.LatencyMS
			}
			waitMS := time.Since(inferStarted).Milliseconds() - reqSum
			if waitMS > 0 {
				run.latency.CloudRetryWaitMS += waitMS
			}
		}
		if len(diags) > 0 {
			run.latency.CloudLastHTTPStatus = diags[len(diags)-1].ProviderHTTPStatus
		}
		if usedModel != activeModel && usedModel != "" {
			run.latency.CloudFallbackUsed = true
		}
		run.model = usedModel
		activeModel = usedModel
		if err != nil {
			return run, err
		}
		usage := providerResponse.UsageMetadata
		run.usage.PromptTokens += usage.PromptTokenCount
		run.usage.CandidateTokens += usage.CandidatesTokenCount
		run.usage.TotalTokens += usage.TotalTokenCount
		run.usage.ThoughtsTokens += usage.ThoughtsTokenCount

		modelContent := providerResponse.Candidates[0].Content
		contents = append(contents, modelContent)
		run.turn = append(run.turn, modelContent)
		calls, err := functionCalls(modelContent)
		if err != nil {
			return run, err
		}
		if len(calls) == 0 {
			reply := redactThoughtSignatures(visibleText(modelContent), contents)
			if strings.TrimSpace(reply) == "" {
				return run, errors.New("Gemini response did not contain user-visible text")
			}
			run.reply = reply
			run.finalTextFromModel = true
			run.usage.ToolCallCount = toolCallCount
			return run, nil
		}

		responses := make([]json.RawMessage, 0, len(calls))
		for _, call := range calls {
			toolCallCount++
			run.usage.ToolCallCount = toolCallCount
			callKey := functionCallKey(call)
			idConflict := false
			var outcome toolOutcome
			if call.ID != "" {
				if previousKey, exists := seenIDs[call.ID]; exists && previousKey != callKey {
					outcome = rejectedToolOutcome(call, "function_call_id_conflict", "A function call ID was reused with different arguments.")
					run.actions = append(run.actions, outcome.action)
					idConflict = true
				} else {
					seenIDs[call.ID] = callKey
				}
			}
			if !idConflict {
				if previous, duplicate := seenCalls[callKey]; duplicate {
					outcome = previous
					if sameFunctionCall(outcome.call, call) {
						outcome.call = call
						action := outcome.action
						action.Outcome = "deduplicated"
						run.actions = append(run.actions, action)
					} else {
						outcome = rejectedToolOutcome(call, "function_call_id_conflict", "A function call ID was reused with different arguments.")
						run.actions = append(run.actions, outcome.action)
					}
				} else if toolCallCount > maxCalls || generation >= maxFunctionRounds {
					outcome = rejectedToolOutcome(call, "per_request_tool_limit", "The per-request tool call limit was reached.")
					run.actions = append(run.actions, outcome.action)
					seenCalls[callKey] = outcome
				} else if call.Name == "execute_action_plan" {
					planOutcome, stepActions, planLatency := executeActionPlan(ctx, deviceID, call, execute)
					outcome = planOutcome
					run.latency.add(planLatency)
					run.actions = append(run.actions, stepActions...)
					if len(stepActions) > 1 {
						toolCallCount += len(stepActions) - 1
						run.usage.ToolCallCount = toolCallCount
					}
					seenCalls[callKey] = outcome
				} else {
					var execLat latencyBreakdown
					measuredExecute := func(execCtx context.Context, devID string, cmd command) (commandReply, bool, error) {
						started := time.Now()
						reply, attempted, execErr := execute(execCtx, devID, cmd)
						roundTripMS := time.Since(started).Milliseconds()
						execLat.WindowsExecutionMS += reply.ExecutionMS
						execLat.WindowActivationMS += reply.WindowActivationMS
						wsMS := roundTripMS - reply.ExecutionMS
						if wsMS < 0 {
							wsMS = 0
						}
						execLat.WebSocketMS += wsMS
						return reply, attempted, execErr
					}
					outcome = executeFunctionCall(ctx, deviceID, call, measuredExecute)
					run.latency.add(execLat)
					run.actions = append(run.actions, outcome.action)
					seenCalls[callKey] = outcome
				}
			}
			responsePart, err := functionResponsePart(outcome)
			if err != nil {
				return run, fmt.Errorf("encode function response: %w", err)
			}
			responses = append(responses, responsePart)
		}
		responseContent := geminiContent{Role: "user", Parts: responses}
		contents = append(contents, responseContent)
		run.turn = append(run.turn, responseContent)
	}

	run.reply = summarizeActions(run.actions)
	if run.reply == "" {
		return run, errors.New("Gemini did not produce a final response")
	}
	run.usage.ToolCallCount = toolCallCount
	return run, nil
}

func flattenTurns(turns []chatTurn) []geminiContent {
	var contents []geminiContent
	for _, turn := range turns {
		contents = append(contents, turn.Contents...)
	}
	return contents
}

func textContent(role, value string) geminiContent {
	part, _ := json.Marshal(map[string]string{"text": value})
	return geminiContent{Role: role, Parts: []json.RawMessage{part}}
}

func functionCalls(content geminiContent) ([]geminiFunctionCall, error) {
	var calls []geminiFunctionCall
	for _, rawPart := range content.Parts {
		var part struct {
			FunctionCall *geminiFunctionCall `json:"functionCall"`
		}
		if err := json.Unmarshal(rawPart, &part); err != nil {
			return nil, fmt.Errorf("parse Gemini content part: %w", err)
		}
		if part.FunctionCall != nil {
			calls = append(calls, *part.FunctionCall)
		}
	}
	return calls, nil
}

func visibleText(content geminiContent) string {
	var chunks []string
	for _, rawPart := range content.Parts {
		var part struct {
			Text    string `json:"text"`
			Thought bool   `json:"thought"`
		}
		if json.Unmarshal(rawPart, &part) == nil && part.Text != "" && !part.Thought {
			chunks = append(chunks, part.Text)
		}
	}
	return truncateUTF8(strings.TrimSpace(strings.Join(chunks, "\n")), maxChatReplyBytes)
}

func redactThoughtSignatures(reply string, contents []geminiContent) string {
	for _, content := range contents {
		for _, rawPart := range content.Parts {
			var part struct {
				ThoughtSignature string `json:"thoughtSignature"`
			}
			if json.Unmarshal(rawPart, &part) == nil && part.ThoughtSignature != "" {
				reply = strings.ReplaceAll(reply, part.ThoughtSignature, "[internal signature]")
			}
		}
	}
	return reply
}

func truncateUTF8(value string, maxBytes int) string {
	if len(value) <= maxBytes {
		return value
	}
	value = value[:maxBytes]
	for len(value) > 0 && !utf8.ValidString(value) {
		value = value[:len(value)-1]
	}
	return value
}

func functionCallKey(call geminiFunctionCall) string {
	if requested, _, err := commandForFunction(call); err == nil {
		encoded, _ := json.Marshal(requested)
		sum := sha256.Sum256(encoded)
		return hex.EncodeToString(sum[:])
	}
	encoded, err := json.Marshal(struct {
		Name string                     `json:"name"`
		Args map[string]json.RawMessage `json:"args"`
	}{Name: call.Name, Args: call.Args})
	if err == nil {
		sum := sha256.Sum256(encoded)
		return hex.EncodeToString(sum[:])
	}
	sum := sha256.Sum256([]byte(call.Name))
	return hex.EncodeToString(sum[:])
}

func sameFunctionCall(left, right geminiFunctionCall) bool {
	return functionCallKey(left) == functionCallKey(right)
}

func executeFunctionCall(ctx context.Context, deviceID string, call geminiFunctionCall, execute commandExecutor) toolOutcome {
	commandToRun, argsJSON, err := commandForFunction(call)
	if err != nil {
		return rejectedToolOutcome(call, "invalid_tool_call", err.Error())
	}
	outcome := toolOutcome{
		call: call,
		action: chatAction{
			Name:      call.Name,
			Arguments: argsJSON,
		},
	}
	if !validCommand(commandToRun) {
		return rejectedToolOutcome(call, "command_not_allowlisted", "The requested command is not allowlisted.")
	}

	reply, attempted, err := execute(ctx, deviceID, commandToRun)
	if err != nil {
		if !attempted {
			outcome.action.Outcome = "not_executed"
			outcome.action.Result = "The device was unavailable before the command was sent."
			outcome.result = map[string]any{"ok": false, "error": "device_unavailable", "message": outcome.action.Result}
			return outcome
		}
		outcome.action.Outcome = "unknown"
		outcome.action.Result = "The command may have run, but the device did not confirm the result. Do not retry it automatically."
		outcome.result = map[string]any{"ok": false, "error": "execution_unknown", "message": outcome.action.Result}
		return outcome
	}

	ok := reply.OK
	outcome.action.OK = &ok
	outcome.action.Result = truncateUTF8(reply.Message, maxActionResultBytes)
	if reply.OK {
		outcome.action.Outcome = "executed"
	} else {
		outcome.action.Outcome = "failed"
	}
	outcome.result = map[string]any{"ok": reply.OK, "message": outcome.action.Result}
	if len(reply.Data) > 0 && len(reply.Data) <= 4096 {
		var parsed any
		if json.Unmarshal(reply.Data, &parsed) == nil {
			outcome.result["data"] = parsed
		}
	}
	return outcome
}

func commandForFunction(call geminiFunctionCall) (command, json.RawMessage, error) {
	args, err := json.Marshal(call.Args)
	if err != nil {
		return command{}, nil, errors.New("function arguments are malformed")
	}
	if call.Args == nil {
		args = []byte("{}")
	}
	readRawString := func(name string) (string, error) {
		var value string
		if err := json.Unmarshal(call.Args[name], &value); err != nil {
			return "", fmt.Errorf("%s must be a string", name)
		}
		return value, nil
	}
	readString := func(name string) (string, error) {
		value, err := readRawString(name)
		return strings.TrimSpace(value), err
	}
	readInteger := func(name string) (int, error) {
		var value int
		if err := json.Unmarshal(call.Args[name], &value); err != nil {
			return 0, fmt.Errorf("%s must be an integer", name)
		}
		return value, nil
	}
	validateKeys := func(required []string, optional ...string) error {
		allowed := make(map[string]bool, len(required)+len(optional))
		for _, name := range required {
			allowed[name] = true
			if _, exists := call.Args[name]; !exists {
				return fmt.Errorf("%s is required", name)
			}
		}
		for _, name := range optional {
			allowed[name] = true
		}
		for name := range call.Args {
			if !allowed[name] {
				return fmt.Errorf("%s is not an allowed argument", name)
			}
		}
		return nil
	}
	stringValue := func(name string, allowed ...string) (string, error) {
		value, err := readString(name)
		if err != nil {
			return "", err
		}
		if len(allowed) > 0 && !oneOf(value, allowed...) {
			return "", fmt.Errorf("%s has an unsupported value", name)
		}
		return value, nil
	}
	switch call.Name {
	case "ping", "get_status":
		if err := validateKeys(nil); err != nil {
			return command{}, args, errors.New("this function accepts no arguments")
		}
		return command{Command: call.Name}, args, nil
	case "launch_approved_app":
		if err := validateKeys([]string{"app"}); err != nil {
			return command{}, args, err
		}
		app, err := readString("app")
		app = strings.ToLower(app)
		if err != nil || !approvedApps[app] {
			return command{}, args, errors.New("app must be notepad or calculator")
		}
		return command{Command: "launch_approved_app", App: app}, args, nil
	case "list_applications":
		if err := validateKeys(nil, "refresh"); err != nil {
			return command{}, args, errors.New("list_applications accepts only optional refresh")
		}
		requested := command{Command: call.Name}
		if rawRefresh, exists := call.Args["refresh"]; exists {
			var refresh bool
			if err := json.Unmarshal(rawRefresh, &refresh); err != nil {
				return command{}, args, errors.New("refresh must be a boolean")
			}
			requested.Refresh = refresh
		}
		return requested, args, nil
	case "list_audio_devices", "list_routines":
		if err := validateKeys(nil); err != nil {
			return command{}, args, errors.New("this function accepts no arguments")
		}
		return command{Command: call.Name}, args, nil
	case "launch_application":
		if err := validateKeys([]string{"app"}); err != nil {
			return command{}, args, err
		}
		app, err := readString("app")
		if err != nil || !safeLaunchAppName(app) {
			return command{}, args, errors.New("app must be a safe installed application name")
		}
		if nativeApps[strings.ToLower(app)] {
			app = strings.ToLower(app)
		}
		return command{Command: call.Name, App: app}, args, nil
	case "manage_application":
		if err := validateKeys([]string{"app", "operation"}); err != nil {
			return command{}, args, err
		}
		app, appErr := readString("app")
		operation, operationErr := stringValue("operation", "focus", "restore", "minimize", "minimise", "maximize", "close")
		if appErr != nil || !safeLaunchAppName(app) || operationErr != nil {
			return command{}, args, errors.New("app or operation is not allowlisted")
		}
		if nativeApps[strings.ToLower(app)] {
			app = strings.ToLower(app)
		}
		return command{Command: call.Name, App: app, Operation: operation}, args, nil
	case "window_action":
		if err := validateKeys([]string{"operation"}, "app", "window_title", "position", "width", "height", "direction"); err != nil {
			return command{}, args, err
		}
		operation, err := stringValue("operation", "list", "focus", "restore", "minimize", "minimise", "maximize", "close", "resize", "snap", "switch")
		if err != nil {
			return command{}, args, errors.New("window operation is not allowlisted")
		}
		requested := command{Command: call.Name, Operation: operation}
		if _, exists := call.Args["app"]; exists {
			requested.App, err = readString("app")
			if err != nil || !safeLaunchAppName(requested.App) {
				return command{}, args, errors.New("app is not allowlisted")
			}
			if nativeApps[strings.ToLower(requested.App)] {
				requested.App = strings.ToLower(requested.App)
			}
		}
		if _, exists := call.Args["window_title"]; exists {
			requested.WindowTitle, err = stringValue("window_title")
			if err != nil || len(requested.WindowTitle) > 256 {
				return command{}, args, errors.New("window_title is invalid")
			}
		}
		if _, exists := call.Args["position"]; exists {
			requested.Position, err = stringValue("position",
				"left", "right", "top", "bottom", "top_left", "top_right", "bottom_left", "bottom_right", "center")
			if err != nil {
				return command{}, args, errors.New("position is invalid")
			}
		}
		if _, exists := call.Args["width"]; exists {
			requested.Width, err = readInteger("width")
			if err != nil {
				return command{}, args, errors.New("width must be an integer")
			}
		}
		if _, exists := call.Args["height"]; exists {
			requested.Height, err = readInteger("height")
			if err != nil {
				return command{}, args, errors.New("height must be an integer")
			}
		}
		if _, exists := call.Args["direction"]; exists {
			requested.Direction, err = stringValue("direction", "next", "previous")
			if err != nil {
				return command{}, args, errors.New("direction must be next or previous")
			}
		}
		if !validCommand(requested) {
			return command{}, args, errors.New("window_action arguments failed validation")
		}
		return requested, args, nil
	case "type_text":
		if err := validateKeys([]string{"text"}, "app", "window_title", "operation"); err != nil {
			return command{}, args, err
		}
		var op string
		if _, exists := call.Args["operation"]; exists {
			op, err = stringValue("operation", "multiline")
			if err != nil {
				return command{}, args, err
			}
		}
		text, err := readRawString("text")
		invalidCtrl := hasControlChar(text)
		if op == "multiline" {
			invalidCtrl = false
			for _, ch := range text {
				if ch < 0x20 && ch != '\n' {
					invalidCtrl = true
					break
				}
			}
		}
		if err != nil || text == "" || len(text) > 4000 || invalidCtrl {
			return command{}, args, errors.New("text must be 1-4000 characters without control characters")
		}
		requested := command{Command: call.Name, Text: text, Operation: op}
		if _, exists := call.Args["app"]; exists {
			requested.App, err = stringValue("app", mapKeys(nativeApps)...)
			if err != nil {
				return command{}, args, errors.New("app is not allowlisted")
			}
		}
		if _, exists := call.Args["window_title"]; exists {
			requested.WindowTitle, err = stringValue("window_title")
			if err != nil || len(requested.WindowTitle) > 256 {
				return command{}, args, errors.New("window_title is invalid")
			}
		}
		return requested, args, nil
	case "keyboard_shortcut":
		if err := validateKeys([]string{"shortcut"}, "app", "window_title"); err != nil {
			return command{}, args, err
		}
		shortcut, err := stringValue("shortcut",
			"copy", "cut", "paste", "undo", "redo", "select_all", "save", "find", "bold", "italic", "underline", "escape")
		if err != nil {
			return command{}, args, errors.New("shortcut is not allowlisted")
		}
		requested := command{Command: call.Name, Shortcut: shortcut}
		if _, exists := call.Args["app"]; exists {
			requested.App, err = stringValue("app", mapKeys(nativeApps)...)
			if err != nil {
				return command{}, args, errors.New("app is not allowlisted")
			}
		}
		if _, exists := call.Args["window_title"]; exists {
			requested.WindowTitle, err = stringValue("window_title")
			if err != nil || len(requested.WindowTitle) > 256 {
				return command{}, args, errors.New("window_title is invalid")
			}
		}
		return requested, args, nil
	case "browser_action":
		if err := validateKeys([]string{"operation"}, "browser", "value"); err != nil {
			return command{}, args, err
		}
		operation, err := stringValue("operation",
			"new_tab", "close_tab", "reopen_tab", "next_tab", "previous_tab", "refresh", "back", "forward", "focus_address_bar", "switch_tab")
		if err != nil {
			return command{}, args, errors.New("browser operation is not allowlisted")
		}
		requested := command{Command: call.Name, Operation: operation}
		if _, exists := call.Args["browser"]; exists {
			requested.Browser, err = stringValue("browser", "default", "chrome", "brave", "edge", "firefox")
			if err != nil {
				return command{}, args, errors.New("browser is not allowlisted")
			}
		}
		if _, exists := call.Args["value"]; exists {
			requested.Value, err = readInteger("value")
			if err != nil {
				return command{}, args, errors.New("value must be an integer")
			}
		}
		if !validCommand(requested) {
			return command{}, args, errors.New("browser_action arguments failed validation")
		}
		return requested, args, nil
	case "document_action":
		if err := validateKeys([]string{"operation"}, "title", "content", "format", "folder", "app", "window_title"); err != nil {
			return command{}, args, err
		}
		operation, err := stringValue("operation", "list", "read", "open", "append", "replace", "save")
		if err != nil {
			return command{}, args, errors.New("document operation is not allowlisted")
		}
		requested := command{Command: call.Name, Operation: operation}
		if _, exists := call.Args["title"]; exists {
			requested.Title, err = stringValue("title")
			if err != nil {
				return command{}, args, errors.New("title must be a string")
			}
		}
		if _, exists := call.Args["content"]; exists {
			requested.Content, err = readRawString("content")
			if err != nil {
				return command{}, args, errors.New("content must be a string")
			}
		}
		if _, exists := call.Args["format"]; exists {
			requested.Format, err = stringValue("format", "txt", "docx")
			if err != nil {
				return command{}, args, errors.New("format must be txt or docx")
			}
		}
		if _, exists := call.Args["folder"]; exists {
			requested.Folder, err = stringValue("folder", "configured", "documents")
			if err != nil {
				return command{}, args, errors.New("folder must be configured or documents")
			}
		}
		if _, exists := call.Args["app"]; exists {
			requested.App, err = stringValue("app", mapKeys(nativeApps)...)
			if err != nil {
				return command{}, args, errors.New("app is not allowlisted")
			}
		}
		if _, exists := call.Args["window_title"]; exists {
			requested.WindowTitle, err = stringValue("window_title")
			if err != nil || len(requested.WindowTitle) > 256 {
				return command{}, args, errors.New("window_title is invalid")
			}
		}
		if !validCommand(requested) {
			return command{}, args, errors.New("document_action arguments failed validation")
		}
		return requested, args, nil
	case "run_routine":
		if err := validateKeys([]string{"target"}); err != nil {
			return command{}, args, err
		}
		target, err := stringValue("target")
		if err != nil || target == "" || len(target) > 64 {
			return command{}, args, errors.New("target must name a configured routine")
		}
		return command{Command: call.Name, Target: target}, args, nil
	case "open_url":
		if err := validateKeys([]string{"url"}, "browser"); err != nil {
			return command{}, args, err
		}
		address, err := stringValue("url")
		if err != nil || !safeHTTPURL(address) {
			return command{}, args, errors.New("url must be an absolute HTTP or HTTPS address without embedded credentials")
		}
		browser := "default"
		if _, exists := call.Args["browser"]; exists {
			browser, err = stringValue("browser", "default", "chrome", "brave", "edge", "firefox")
			if err != nil {
				return command{}, args, errors.New("browser is not allowlisted")
			}
		}
		return command{Command: call.Name, URL: address, Browser: browser}, args, nil
	case "search_web":
		if err := validateKeys([]string{"engine", "query"}, "browser"); err != nil {
			return command{}, args, err
		}
		engine, engineErr := stringValue("engine", "google", "youtube")
		query, queryErr := stringValue("query")
		if engineErr != nil || queryErr != nil || query == "" || len(query) > 512 {
			return command{}, args, errors.New("engine or query is invalid")
		}
		browser := "default"
		if _, exists := call.Args["browser"]; exists {
			browser, err = stringValue("browser", "default", "chrome", "brave", "edge", "firefox")
			if err != nil {
				return command{}, args, errors.New("browser is not allowlisted")
			}
		}
		return command{Command: call.Name, Engine: engine, Query: query, Browser: browser}, args, nil
	case "open_website":
		if err := validateKeys([]string{"target"}, "browser"); err != nil {
			return command{}, args, err
		}
		target, err := stringValue("target", "google", "youtube", "twitch", "chatgpt")
		if err != nil {
			return command{}, args, errors.New("target is not an allowlisted website")
		}
		browser := "default"
		if _, exists := call.Args["browser"]; exists {
			browser, err = stringValue("browser", "default", "chrome", "brave", "edge", "firefox")
			if err != nil {
				return command{}, args, errors.New("browser is not allowlisted")
			}
		}
		return command{Command: call.Name, Target: target, Browser: browser}, args, nil
	case "spotify_search":
		if err := validateKeys([]string{"query"}); err != nil {
			return command{}, args, err
		}
		query, err := stringValue("query")
		if err != nil || query == "" || len(query) > 512 {
			return command{}, args, errors.New("query must contain 1-512 characters")
		}
		return command{Command: call.Name, Query: query}, args, nil
	case "spotify_play":
		if err := validateKeys(nil, "query"); err != nil {
			return command{}, args, err
		}
		requested := command{Command: call.Name}
		if _, exists := call.Args["query"]; exists {
			query, err := readString("query")
			if err != nil || len(query) > 512 {
				return command{}, args, errors.New("query must contain at most 512 characters")
			}
			requested.Query = query
		}
		return requested, args, nil
	case "audio_control":
		if err := validateKeys([]string{"target", "operation"}, "value", "endpoint_id"); err != nil {
			return command{}, args, err
		}
		target, targetErr := stringValue("target", "speakers", "microphone")
		operation, operationErr := stringValue("operation", "get", "set_volume", "volume_up", "volume_down", "mute", "unmute", "toggle_mute")
		if targetErr != nil || operationErr != nil {
			return command{}, args, errors.New("target or audio operation is invalid")
		}
		requested := command{Command: call.Name, Target: target, Operation: operation}
		if _, exists := call.Args["value"]; exists {
			requested.Value, err = readInteger("value")
			if err != nil || requested.Value < 0 || requested.Value > 100 {
				return command{}, args, errors.New("value must be an integer from 0 to 100")
			}
		} else if operation == "set_volume" {
			return command{}, args, errors.New("value is required for set_volume")
		}
		if _, exists := call.Args["endpoint_id"]; exists {
			requested.EndpointID, err = stringValue("endpoint_id")
			if err != nil || len(requested.EndpointID) > 512 {
				return command{}, args, errors.New("endpoint_id is invalid")
			}
		}
		if !validCommand(requested) {
			return command{}, args, errors.New("audio arguments failed local allowlist validation")
		}
		return requested, args, nil
	case "media_control":
		if err := validateKeys([]string{"operation"}, "app"); err != nil {
			return command{}, args, err
		}
		operation, err := stringValue("operation", "list", "play", "pause", "toggle", "next", "previous")
		if err != nil {
			return command{}, args, errors.New("media operation is invalid")
		}
		requested := command{Command: call.Name, Operation: operation}
		if _, exists := call.Args["app"]; exists {
			requested.App, err = stringValue("app", "spotify", "chrome", "brave", "edge", "firefox")
			if err != nil {
				return command{}, args, errors.New("media source is invalid")
			}
		}
		return requested, args, nil
	case "display_action":
		if err := validateKeys([]string{"operation"}, "display_index", "value"); err != nil {
			return command{}, args, err
		}
		operation, err := stringValue("operation", "list", "get_brightness", "set_brightness", "brightness_up", "brightness_down")
		if err != nil {
			return command{}, args, errors.New("display operation is invalid")
		}
		requested := command{Command: call.Name, Operation: operation}
		if operation == "set_brightness" {
			if _, exists := call.Args["display_index"]; !exists {
				return command{}, args, errors.New("display_index is required for set_brightness")
			}
			if _, exists := call.Args["value"]; !exists {
				return command{}, args, errors.New("value is required for set_brightness")
			}
			requested.DisplayIdx, err = readInteger("display_index")
			if err != nil {
				return command{}, args, errors.New("display_index must be an integer")
			}
			requested.Value, err = readInteger("value")
			if err != nil {
				return command{}, args, errors.New("value must be an integer")
			}
		} else if operation == "list" {
			if len(call.Args) != 1 {
				return command{}, args, errors.New("list does not accept display_index or value")
			}
		} else {
			if _, exists := call.Args["display_index"]; exists {
				requested.DisplayIdx, err = readInteger("display_index")
				if err != nil {
					return command{}, args, errors.New("display_index must be an integer")
				}
			}
			if _, exists := call.Args["value"]; exists {
				if operation == "get_brightness" {
					return command{}, args, errors.New("get_brightness does not accept value")
				}
				requested.Value, err = readInteger("value")
				if err != nil {
					return command{}, args, errors.New("value must be an integer")
				}
			}
		}
		if !validCommand(requested) {
			return command{}, args, errors.New("display arguments failed local allowlist validation")
		}
		return requested, args, nil
	case "create_document":
		if err := validateKeys([]string{"title", "content", "format", "folder"}); err != nil {
			return command{}, args, err
		}
		title, titleErr := stringValue("title")
		content, contentErr := readRawString("content")
		format, formatErr := stringValue("format", "txt", "docx")
		folder, folderErr := stringValue("folder", "configured", "documents")
		if titleErr != nil || contentErr != nil || formatErr != nil || folderErr != nil {
			return command{}, args, errors.New("document arguments are invalid")
		}
		requested := command{Command: call.Name, Title: title, Content: content, Format: format, Folder: folder}
		if !validCommand(requested) {
			return command{}, args, errors.New("document arguments failed local allowlist validation")
		}
		return requested, args, nil
	case "open_folder":
		if err := validateKeys([]string{"folder"}, "operation"); err != nil {
			return command{}, args, err
		}
		folder, err := stringValue("folder", "desktop", "documents", "downloads", "pictures", "music", "videos", "configured")
		if err != nil {
			return command{}, args, errors.New("folder is not allowlisted")
		}
		requested := command{Command: call.Name, Folder: folder}
		if _, exists := call.Args["operation"]; exists {
			requested.Operation, err = stringValue("operation", "open", "list")
			if err != nil {
				return command{}, args, errors.New("operation must be open or list")
			}
		}
		return requested, args, nil
	case "take_screenshot":
		if err := validateKeys(nil, "app", "window_title"); err != nil {
			return command{}, args, err
		}
		requested := command{Command: call.Name}
		if _, exists := call.Args["app"]; exists {
			requested.App, err = readString("app")
			if err != nil || !safeLaunchAppName(requested.App) {
				return command{}, args, errors.New("app must be a safe application name")
			}
			if nativeApps[strings.ToLower(requested.App)] {
				requested.App = strings.ToLower(requested.App)
			}
		}
		if _, exists := call.Args["window_title"]; exists {
			requested.WindowTitle, err = stringValue("window_title")
			if err != nil || len(requested.WindowTitle) > 256 {
				return command{}, args, errors.New("window_title is invalid")
			}
		}
		return requested, args, nil
	case "bluetooth_action":
		if err := validateKeys([]string{"operation"}, "target"); err != nil {
			return command{}, args, err
		}
		operation, err := stringValue("operation", "status", "list", "enable", "disable", "device_status", "disconnect")
		if err != nil {
			return command{}, args, errors.New("bluetooth operation is not allowlisted")
		}
		requested := command{Command: call.Name, Operation: operation}
		if _, exists := call.Args["target"]; exists {
			requested.Target, err = stringValue("target")
			if err != nil || len(requested.Target) > 128 {
				return command{}, args, errors.New("target must be a device name of at most 128 characters")
			}
		}
		if !validCommand(requested) {
			return command{}, args, errors.New("bluetooth_action arguments failed validation")
		}
		return requested, args, nil
	case "calculator_action":
		if err := validateKeys([]string{"expression"}); err != nil {
			return command{}, args, err
		}
		expr, err := stringValue("expression")
		if err != nil {
			return command{}, args, errors.New("expression must be a string")
		}
		normalized, ok := normalizeCalcExpression(expr)
		if !ok {
			return command{}, args, errors.New("expression must contain only safe arithmetic characters")
		}
		return command{Command: call.Name, Query: normalized}, args, nil
	case "calculator_read_display":
		if err := validateKeys([]string{}); err != nil {
			return command{}, args, err
		}
		return command{Command: call.Name}, args, nil
	case "browser_dom_action":
		if err := validateKeys([]string{"operation"}, "browser", "url", "target", "element_name", "query", "text", "direction", "value", "limit"); err != nil {
			return command{}, args, err
		}
		operation, err := stringValue("operation",
			"navigate", "find_elements", "click_element", "select_profile", "search", "wait_transition", "read_visible_text",
			"read_article", "read_title", "read_headings", "find_section", "list_tabs", "switch_tab", "open_tab",
			"scroll", "select_option", "insert_text", "go_back", "go_forward", "read_tables", "read_links",
			"check_playback", "play_media", "capture_tab", "find_in_page", "observe", "find_controls", "inspect_element", "read_content", "read_section", "hover_element", "expand_element", "focus_element", "press_allowed_key", "wait_for_condition", "awareness_snapshot", "capture_region")
		if err != nil {
			return command{}, args, errors.New("browser_dom_action operation is not allowlisted")
		}
		requested := command{Command: call.Name, Operation: operation}
		if _, exists := call.Args["browser"]; exists {
			requested.Browser, err = stringValue("browser", "default", "chrome", "brave", "edge", "firefox")
			if err != nil {
				return command{}, args, errors.New("browser is not allowlisted")
			}
		}
		if _, exists := call.Args["url"]; exists {
			requested.URL, err = stringValue("url")
			if err != nil {
				return command{}, args, errors.New("url must be a string")
			}
		}
		if _, exists := call.Args["target"]; exists {
			requested.Target, err = stringValue("target")
			if err != nil {
				return command{}, args, errors.New("target must be a string")
			}
		}
		if _, exists := call.Args["element_name"]; exists {
			requested.ElementName, err = stringValue("element_name")
			if err != nil {
				return command{}, args, errors.New("element_name must be a string")
			}
		}
		if _, exists := call.Args["query"]; exists {
			requested.Query, err = stringValue("query")
			if err != nil {
				return command{}, args, errors.New("query must be a string")
			}
		}
		if _, exists := call.Args["text"]; exists {
			requested.Text, err = stringValue("text")
			if err != nil {
				return command{}, args, errors.New("text must be a string")
			}
		}
		if _, exists := call.Args["direction"]; exists {
			requested.Direction, err = stringValue("direction", "up", "down", "top", "bottom")
			if err != nil {
				return command{}, args, errors.New("direction must be up, down, top, or bottom")
			}
		}
		if _, exists := call.Args["value"]; exists {
			if err := json.Unmarshal(call.Args["value"], &requested.Value); err != nil {
				return command{}, args, errors.New("value must be an integer")
			}
		}
		if _, exists := call.Args["limit"]; exists {
			if err := json.Unmarshal(call.Args["limit"], &requested.Limit); err != nil {
				return command{}, args, errors.New("limit must be an integer")
			}
		}
		if !validCommand(requested) {
			return command{}, args, errors.New("browser_dom_action arguments failed validation")
		}
		return requested, args, nil
	case "power_action":
		if err := validateKeys([]string{"operation"}); err != nil {
			return command{}, args, err
		}
		operation, err := stringValue("operation", "lock", "sleep", "restart", "shutdown")
		if err != nil {
			return command{}, args, errors.New("power operation is not allowlisted")
		}
		return command{Command: call.Name, Operation: operation}, args, nil
	default:
		return command{}, args, errors.New("function name is not allowlisted")
	}
}

func mapKeys(values map[string]bool) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func rejectedToolOutcome(call geminiFunctionCall, code, message string) toolOutcome {
	return toolOutcome{
		call: call,
		action: chatAction{
			Name:    truncateUTF8(call.Name, 128),
			Outcome: "rejected",
			Result:  message,
		},
		result: map[string]any{"ok": false, "error": code, "message": message},
	}
}

func functionResponsePart(outcome toolOutcome) (json.RawMessage, error) {
	response := struct {
		FunctionResponse struct {
			Name     string         `json:"name"`
			ID       string         `json:"id,omitempty"`
			Response map[string]any `json:"response"`
		} `json:"functionResponse"`
	}{}
	response.FunctionResponse.Name = outcome.call.Name
	response.FunctionResponse.ID = outcome.call.ID
	response.FunctionResponse.Response = outcome.result
	return json.Marshal(response)
}

func summarizeActions(actions []chatAction) string {
	if len(actions) == 0 {
		return ""
	}
	var lines []string
	for _, action := range actions {
		switch action.Outcome {
		case "executed":
			lines = append(lines, fmt.Sprintf("%s confirmed: %s", action.Name, action.Result))
		case "unknown":
			lines = append(lines, fmt.Sprintf("%s may have run, but its result was not confirmed. It was not retried.", action.Name))
		case "not_executed":
			lines = append(lines, fmt.Sprintf("%s was not executed because the device was unavailable.", action.Name))
		case "failed", "rejected":
			lines = append(lines, fmt.Sprintf("%s did not succeed: %s", action.Name, action.Result))
		case "skipped":
			lines = append(lines, fmt.Sprintf("%s skipped: %s", action.Name, action.Result))
		case "deduplicated":
			lines = append(lines, fmt.Sprintf("%s was not run again; the earlier result was reused.", action.Name))
		}
	}
	return strings.Join(lines, " ")
}

func hasUnconfirmedAction(actions []chatAction) bool {
	for _, action := range actions {
		if action.OK == nil || !*action.OK ||
			(action.Outcome != "executed" && action.Outcome != "deduplicated") {
			return true
		}
	}
	return false
}

func isReadOnlyActionName(name string) bool {
	switch strings.ToLower(name) {
	case "ping", "get_status", "list_applications", "list_audio_devices", "list_routines":
		return true
	default:
		return false
	}
}

func hasExecutedMutatingAction(actions []chatAction) bool {
	for _, action := range actions {
		if action.OK != nil && *action.OK &&
			(action.Outcome == "executed" || action.Outcome == "deduplicated") &&
			!isReadOnlyActionName(action.Name) {
			return true
		}
	}
	return false
}

func requestsMutatingAction(message string) bool {
	lower := strings.ToLower(strings.TrimSpace(message))
	if strings.HasPrefix(lower, "list ") || strings.HasPrefix(lower, "show ") ||
		strings.HasPrefix(lower, "check ") || strings.HasPrefix(lower, "get ") ||
		strings.HasPrefix(lower, "what ") || strings.HasPrefix(lower, "how ") ||
		strings.HasPrefix(lower, "is ") || strings.HasPrefix(lower, "explain ") {
		return false
	}
	return approvedAppIntentPattern.MatchString(lower) || directDesktopActionPattern.MatchString(lower)
}

func requestsSupportedAction(message string) bool {
	message = strings.ToLower(message)
	return approvedAppIntentPattern.MatchString(message) ||
		deviceProbeIntentPattern.MatchString(message) ||
		directDesktopActionPattern.MatchString(message)
}

func fingerprintChatRequest(message, deviceID, sessionID string) string {
	sum := sha256.Sum256([]byte(deviceID + "\x00" + sessionID + "\x00" + message))
	return hex.EncodeToString(sum[:])
}

func callerFingerprint(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

func canonicalActionNames(actions []chatAction) string {
	names := make([]string, 0, len(actions))
	for _, action := range actions {
		name := action.Name
		switch name {
		case "ping", "get_status", "launch_approved_app", "list_applications", "launch_application",
			"manage_application", "window_action", "type_text", "keyboard_shortcut", "browser_action",
			"open_url", "search_web", "open_website", "spotify_search", "spotify_play",
			"list_audio_devices", "audio_control", "media_control", "display_action",
			"create_document", "document_action", "open_folder", "list_routines", "run_routine",
			"execute_action_plan", "take_screenshot", "bluetooth_action", "calculator_action",
			"browser_dom_action", "power_action":
		default:
			name = "unallowlisted"
		}
		outcome := action.Outcome
		switch outcome {
		case "executed", "failed", "rejected", "skipped", "unknown", "not_executed", "deduplicated":
		default:
			outcome = "unknown"
		}
		names = append(names, name+":"+outcome)
	}
	sort.Strings(names)
	return strings.Join(names, ",")
}

func isTimeoutError(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}
