package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

const maxMessageBytes = 1024 * 1024
const maxAPIRequestBytes = 4 * 1024
const commandTimeout = 15 * time.Second
const browserCommandTimeout = 45 * time.Second
const visualCommandTimeout = 2 * time.Minute

var deviceIDPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
var safeAppNamePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 ._-]{0,63}$`)
var approvedApps = map[string]bool{"notepad": true, "calculator": true}
var blockedLaunchApps = map[string]bool{
	"cmd": true, "cmd.exe": true,
	"powershell": true, "powershell.exe": true,
	"pwsh": true, "pwsh.exe": true,
	"terminal": true, "windows terminal": true, "windowsterminal": true, "windowsterminal.exe": true,
	"wt": true, "wt.exe": true,
	"conhost": true, "conhost.exe": true,
	"bash": true, "bash.exe": true,
	"wsl": true, "wsl.exe": true,
	"regedit": true, "regedit.exe": true,
	"mmc": true, "mmc.exe": true,
	"taskmgr": true, "taskmgr.exe": true, "task manager": true,
	"mshta": true, "mshta.exe": true,
	"wscript": true, "wscript.exe": true,
	"cscript": true, "cscript.exe": true,
	"rundll32": true, "rundll32.exe": true,
	"msiexec": true, "msiexec.exe": true,
	"ssh": true, "ssh.exe": true,
	"control": true, "control panel": true,
	"shutdown": true, "restart": true, "format": true, "diskpart": true,
}

func safeLaunchAppName(name string) bool {
	trimmed := strings.TrimSpace(name)
	if trimmed == "" || len(trimmed) > 64 {
		return false
	}
	lower := strings.ToLower(trimmed)
	if blockedLaunchApps[lower] {
		return false
	}
	if nativeApps[lower] {
		return true
	}
	return safeAppNamePattern.MatchString(trimmed)
}

var nativeApps = map[string]bool{
	"chrome": true, "brave": true, "edge": true, "firefox": true, "valorant": true,
	"riot_client": true, "spotify": true, "obs": true, "discord": true, "vscode": true,
	"antigravity": true, "word": true, "notepad": true, "calculator": true,
}

type agentRegistration struct {
	Type     string `json:"type"`
	DeviceID string `json:"device_id"`
}

type config struct {
	addr            string
	token           string
	apiToken        string
	logDir          string
	maxLogBytes     int64
	maxLogBackups   int
	ai              aiConfig
	visualAI        visualAIConfig
	dashboard       dashboardConfig
	dataDir         string
	siriEnabled     bool
	siriToken       string
	siriDeviceID    string
	siriPersonality siriPersonalityConfig
}

type commandRequest struct {
	Command string `json:"command"`
	App     string `json:"app,omitempty"`
}

func loadConfig() (config, error) {
	cfg := config{
		addr:         envOrDefault("BRIDGE_ADDR", "127.0.0.1:8080"),
		token:        os.Getenv("BRIDGE_TOKEN"),
		apiToken:     os.Getenv("BRIDGE_API_TOKEN"),
		logDir:       envOrDefault("BRIDGE_LOG_DIR", "./logs"),
		dataDir:      envOrDefault("BRIDGE_DATA_DIR", "./data"),
		siriToken:    os.Getenv("SIRI_API_TOKEN"),
		siriDeviceID: os.Getenv("SIRI_DEFAULT_DEVICE_ID"),
	}
	var err error
	cfg.siriEnabled, err = strconv.ParseBool(envOrDefault("SIRI_ENABLED", "false"))
	if err != nil {
		return config{}, errors.New("SIRI_ENABLED must be true or false")
	}
	cfg.siriPersonality, err = loadSiriPersonalityConfig()
	if err != nil {
		return config{}, err
	}
	if err := validateToken("BRIDGE_TOKEN", cfg.token); err != nil {
		return config{}, err
	}
	if err := validateToken("BRIDGE_API_TOKEN", cfg.apiToken); err != nil {
		return config{}, err
	}
	if subtle.ConstantTimeCompare([]byte(cfg.token), []byte(cfg.apiToken)) == 1 {
		return config{}, errors.New("BRIDGE_API_TOKEN must differ from BRIDGE_TOKEN")
	}

	cfg.maxLogBytes, err = envInt64("BRIDGE_LOG_MAX_BYTES", 10*1024*1024)
	if err != nil || cfg.maxLogBytes < 1024 {
		return config{}, errors.New("BRIDGE_LOG_MAX_BYTES must be an integer of at least 1024")
	}
	cfg.maxLogBackups, err = envInt("BRIDGE_LOG_BACKUPS", 5)
	if err != nil || cfg.maxLogBackups < 1 || cfg.maxLogBackups > 100 {
		return config{}, errors.New("BRIDGE_LOG_BACKUPS must be an integer from 1 to 100")
	}
	cfg.ai, err = loadAIConfig()
	if err != nil {
		return config{}, err
	}
	cfg.visualAI, err = loadVisualAIConfig(cfg.ai.requestTimeout)
	if err != nil {
		return config{}, err
	}
	cfg.dashboard, err = loadDashboardConfig(cfg.token, cfg.apiToken, cfg.siriToken)
	if err != nil {
		return config{}, err
	}
	if cfg.siriEnabled {
		if err := validateToken("SIRI_API_TOKEN", cfg.siriToken); err != nil {
			return config{}, err
		}
		if subtle.ConstantTimeCompare([]byte(cfg.siriToken), []byte(cfg.token)) == 1 ||
			subtle.ConstantTimeCompare([]byte(cfg.siriToken), []byte(cfg.apiToken)) == 1 {
			return config{}, errors.New("SIRI_API_TOKEN must differ from bridge credentials")
		}
		if !deviceIDPattern.MatchString(cfg.siriDeviceID) {
			return config{}, errors.New("SIRI_DEFAULT_DEVICE_ID must be a UUID when Siri is enabled")
		}
	}
	return cfg, nil
}

func validateToken(name, token string) error {
	if len(token) < 32 || strings.TrimSpace(token) != token {
		return fmt.Errorf("%s must be at least 32 non-whitespace characters", name)
	}
	for _, char := range token {
		if char < '!' || char > '~' {
			return fmt.Errorf("%s must contain printable non-space ASCII characters", name)
		}
	}
	return nil
}

func envOrDefault(key, fallback string) string {
	if value := os.Getenv(key); value != "" {
		return value
	}
	return fallback
}

func envInt64(key string, fallback int64) (int64, error) {
	value := os.Getenv(key)
	if value == "" {
		return fallback, nil
	}
	return strconv.ParseInt(value, 10, 64)
}

func envInt(key string, fallback int) (int, error) {
	value := os.Getenv(key)
	if value == "" {
		return fallback, nil
	}
	return strconv.Atoi(value)
}

type command struct {
	ID            string `json:"id"`
	Command       string `json:"command"`
	App           string `json:"app,omitempty"`
	Operation     string `json:"operation,omitempty"`
	Browser       string `json:"browser,omitempty"`
	URL           string `json:"url,omitempty"`
	Engine        string `json:"engine,omitempty"`
	Query         string `json:"query,omitempty"`
	Target        string `json:"target,omitempty"`
	Value         int    `json:"value"`
	EndpointID    string `json:"endpoint_id,omitempty"`
	DisplayIdx    int    `json:"display_index"`
	Folder        string `json:"folder,omitempty"`
	Title         string `json:"title,omitempty"`
	Content       string `json:"content,omitempty"`
	Format        string `json:"format,omitempty"`
	TaskID        string `json:"task_id,omitempty"`
	Objective     string `json:"objective,omitempty"`
	Progress      string `json:"progress,omitempty"`
	Action        string `json:"action,omitempty"`
	X             int    `json:"x,omitempty"`
	Y             int    `json:"y,omitempty"`
	ToX           int    `json:"to_x,omitempty"`
	ToY           int    `json:"to_y,omitempty"`
	ScrollX       int    `json:"scroll_x,omitempty"`
	ScrollY       int    `json:"scroll_y,omitempty"`
	Text          string `json:"text,omitempty"`
	Key           string `json:"key,omitempty"`
	WindowTitle   string `json:"window_title,omitempty"`
	ElementName   string `json:"element_name,omitempty"`
	ControlType   string `json:"control_type,omitempty"`
	AutomationID  string `json:"automation_id,omitempty"`
	ElementID     string `json:"element_id,omitempty"`
	ExpectedLabel string `json:"expected_label,omitempty"`
	CaptureID            string `json:"capture_id,omitempty"`
	ObservationID        string `json:"observation_id,omitempty"`
	ElementIdentity      string `json:"element_identity,omitempty"`
	SemanticStateVersion string `json:"semantic_state_version,omitempty"`
	NavigationGeneration int    `json:"navigation_generation,omitempty"`
	Interaction          string `json:"interaction,omitempty"`
	Annotate      bool   `json:"annotate,omitempty"`
	Position      string `json:"position,omitempty"`
	Width         int    `json:"width,omitempty"`
	Height        int    `json:"height,omitempty"`
	Direction     string `json:"direction,omitempty"`
	Shortcut            string `json:"shortcut,omitempty"`
	Refresh             bool   `json:"refresh,omitempty"`
	Limit               int     `json:"limit,omitempty"`
	Offset              int     `json:"offset,omitempty"`
	Rate                float64 `json:"rate,omitempty"`
	Group               string  `json:"group,omitempty"`
	Condition           string `json:"condition,omitempty"`
	TimeoutMs           int    `json:"timeout_ms,omitempty"`
	TabID               int    `json:"tab_id,omitempty"`
	AllowLegacyFallback bool   `json:"allow_legacy_fallback,omitempty"`

	// Only the bridge may derive this selector from the current UIA observation.
	ResultAutomationID string `json:"result_automation_id,omitempty"`
}

type commandReply struct {
	BrowserEvent       *browserEvent   `json:"expaibr,omitempty"`
	AppTask            *appTaskRequest `json:"app_task,omitempty"`
	ID                 string          `json:"id"`
	OK                 bool            `json:"ok"`
	Message            string          `json:"message"`
	Data               json.RawMessage `json:"data,omitempty"`
	ErrorCode          string          `json:"error_code,omitempty"`
	ExecutionMS        int64           `json:"execution_ms,omitempty"`
	WindowActivationMS int64           `json:"window_activation_ms,omitempty"`
}

type bridge struct {
	token            string
	apiToken         string
	logger           *jsonLineLogger
	upgrader         websocket.Upgrader
	sessions         map[string]*deviceSession
	sessionsM        sync.RWMutex
	browserCtxMu     sync.RWMutex
	browserCtx       map[string]browserServiceContext
	ai               *geminiClient
	aiConfig         aiConfig
	visualAICfg      visualAIConfig
	terra            *terraClient
	costLedger       *costLedger
	workflows        *workflowStore
	memoryTiers      *memoryTierStore
	inspector        *agentInspectorStore
	predictiveCache  *predictiveContextCache
	dashboardEnabled bool
	dashboardToken   string
	aiSessions       *aiSessionStore
	aiSemaphore      chan struct{}
	aiLimiter        *aiRateLimiter
	aiExecutor       commandExecutor
	visualExecutor   visualCommandExecutor
	visualTasks      *visualTaskManager
	visualSem        chan struct{}
	siriEnabled      bool
	siriToken        string
	siriDeviceID     string
	siriPersonality  siriPersonalityConfig
	siriReplies      *siriReplyPool
	siriLimiter      *aiRateLimiter
	siriRequests     *siriRequestStore
}

type pendingCommand struct {
	command command
	reply   chan commandReply
}

type deviceSession struct {
	browserMu        sync.Mutex
	browserState     string
	browserMode      string
	browserConnected bool
	browserArmed     bool
	browserAutopilot bool
	browserUpdatedAt time.Time
	browserRun       *browserRun
	browserID        string
	cancelBrowser    func()
	deviceID         string
	connection    *websocket.Conn
	writeMu       sync.Mutex
	commandMu     sync.Mutex
	pendingMu     sync.Mutex
	pending       map[string]pendingCommand
	done          chan struct{}
	stopOnce      sync.Once
}

func newDeviceSession(deviceID string, connection *websocket.Conn) *deviceSession {
	return &deviceSession{
		deviceID:   deviceID,
		connection: connection,
		pending:    make(map[string]pendingCommand),
		done:       make(chan struct{}),
	}
}

func newBridge(token, apiToken string, logger *jsonLineLogger) *bridge {
	return newBridgeWithConfig(token, apiToken, logger, defaultAIConfig())
}

func newBridgeWithConfig(token, apiToken string, logger *jsonLineLogger, aiCfg aiConfig) *bridge {
	b := &bridge{
		token:           token,
		apiToken:        apiToken,
		logger:          logger,
		sessions:        make(map[string]*deviceSession),
		browserCtx:      make(map[string]browserServiceContext),
		ai:              newGeminiClient(aiCfg),
		aiConfig:        aiCfg,
		visualAICfg:     defaultVisualAIConfig(),
		costLedger:      newCostLedger("", defaultVisualAIConfig()),
		workflows:       newWorkflowStore(""),
		memoryTiers:     newMemoryTierStore(""),
		inspector:       newAgentInspectorStore(""),
		predictiveCache: newPredictiveContextCache(),
		aiSessions:      newAISessionStore(aiCfg.maxSessions, aiCfg.historyTurns, aiCfg.sessionTTL),
		aiSemaphore:     make(chan struct{}, aiCfg.maxConcurrent),
		aiLimiter:       newAIRateLimiter(aiCfg.requestsPerMinute),
		visualTasks:     newVisualTaskManager(aiCfg.maxVisualQueued, 128, 24*time.Hour, aiCfg.visualTaskTimeout),
		visualSem:       make(chan struct{}, aiCfg.maxVisualTasks),
		siriLimiter:     newAIRateLimiter(aiCfg.requestsPerMinute),
		siriRequests:    newSiriRequestStore(256, idempotencyTTL),
		siriPersonality: defaultSiriPersonalityConfig(),
		siriReplies:     newSiriReplyPool(defaultSiriReplyRefreshInterval),
		upgrader: websocket.Upgrader{
			CheckOrigin: func(request *http.Request) bool {
				return request.Header.Get("Origin") == ""
			},
		},
	}
	b.aiExecutor = b.executeCommand
	return b
}

func configuredBridge(cfg config, logger *jsonLineLogger) *bridge {
	b := newBridgeWithConfig(cfg.token, cfg.apiToken, logger, cfg.ai)
	b.visualAICfg = cfg.visualAI
	if cfg.visualAI.terraEnabled() || cfg.visualAI.azureConfigured() {
		providerCfg := cfg.visualAI
		if cfg.visualAI.visualPrimary() != "azure" {
			providerCfg.azureEnabled = false
		}
		if cfg.visualAI.visualPrimary() == "azure" {
			providerCfg.model = cfg.visualAI.azureModel
			providerCfg.requestTimeout = cfg.visualAI.azureTimeout
			providerCfg.storeResponses = false
			providerCfg.reasoningEffort = ""
			providerCfg.useComputerTool = false
		}
		b.terra = newTerraClient(providerCfg)
	}
	b.costLedger = newCostLedger(cfg.dataDir, cfg.visualAI)
	b.workflows = newWorkflowStore(cfg.dataDir)
	if cfg.dataDir != "" {
		_ = loadSiteRegistryOverrides(cfg.dataDir + "/sites.json")
		b.inspector = newAgentInspectorStore(cfg.dataDir + "/inspector_traces.jsonl")
	}
	if customPath := envOrDefault("EXPERIENCE_SITES_PATH", ""); customPath != "" {
		_ = loadSiteRegistryOverrides(customPath)
	}
	b.dashboardEnabled = cfg.dashboard.enabled
	b.dashboardToken = cfg.dashboard.token
	b.siriEnabled = cfg.siriEnabled
	b.siriToken = cfg.siriToken
	b.siriDeviceID = cfg.siriDeviceID
	b.siriPersonality = cfg.siriPersonality
	b.siriReplies = newSiriReplyPool(cfg.siriPersonality.refreshInterval)
	return b
}

func (b *bridge) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", b.health)
	mux.HandleFunc("/ws", b.websocket)
	mux.HandleFunc("GET /dashboard", b.dashboardPage)
	mux.HandleFunc("GET /api/v1/dashboard/overview", b.dashboardOverview)
	mux.HandleFunc("POST /api/v1/devices/{deviceID}/commands", b.apiCommand)
	mux.HandleFunc("POST /api/v1/devices/{deviceID}/voice", b.voiceCommand)
	mux.HandleFunc("POST /api/v1/chat", b.chat)
	mux.HandleFunc("POST /api/v1/siri", b.siri)
	mux.HandleFunc("POST /api/v1/tasks", b.startVisualTask)
	mux.HandleFunc("GET /api/v1/tasks", b.listVisualTasks)
	mux.HandleFunc("GET /api/v1/tasks/{taskID}", b.getVisualTask)
	mux.HandleFunc("POST /api/v1/tasks/{taskID}/pause", b.pauseVisualTask)
	mux.HandleFunc("POST /api/v1/tasks/{taskID}/resume", b.resumeVisualTask)
	mux.HandleFunc("POST /api/v1/tasks/{taskID}/correct", b.correctVisualTask)
	mux.HandleFunc("DELETE /api/v1/tasks/{taskID}", b.cancelVisualTask)
	mux.HandleFunc("GET /api/v1/workflows", b.listWorkflows)
	mux.HandleFunc("PATCH /api/v1/workflows/{workflowID}", b.updateWorkflow)
	mux.HandleFunc("DELETE /api/v1/workflows/{workflowID}", b.deleteWorkflow)
	mux.HandleFunc("GET /api/v1/inspector/tasks", b.inspectorListTasks)
	mux.HandleFunc("GET /api/v1/inspector/tasks/{taskID}", b.inspectorGetTask)
	mux.HandleFunc("GET /api/v1/inspector/tasks/{taskID}/export.md", b.inspectorExportMarkdown)
	mux.HandleFunc("GET /api/v1/inspector/compare", b.inspectorCompare)
	return mux
}

func (b *bridge) health(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		http.Error(response, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	response.Header().Set("Content-Type", "application/json")
	_, _ = response.Write([]byte("{\"status\":\"ok\"}\n"))
}

func (b *bridge) websocket(response http.ResponseWriter, request *http.Request) {
	if request.Method != http.MethodGet {
		http.Error(response, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !b.authorized(response, request, b.token) {
		return
	}

	connection, err := b.upgrader.Upgrade(response, request, nil)
	if err != nil {
		return
	}
	defer connection.Close()
	connection.SetReadLimit(maxMessageBytes)
	if err := connection.SetReadDeadline(time.Now().Add(20 * time.Second)); err != nil {
		return
	}
	var registration agentRegistration
	if err := connection.ReadJSON(&registration); err != nil ||
		registration.Type != "register" || !deviceIDPattern.MatchString(registration.DeviceID) {
		_ = connection.WriteControl(websocket.CloseMessage,
			websocket.FormatCloseMessage(websocket.ClosePolicyViolation, "invalid device registration"),
			time.Now().Add(time.Second))
		return
	}
	if err := connection.SetReadDeadline(time.Time{}); err != nil {
		return
	}

	deviceID := registration.DeviceID
	session := newDeviceSession(deviceID, connection)
	b.register(session)
	defer b.unregister(session, nil)

	if err := b.logger.write(logRecord{Level: "info", Event: "connected", DeviceID: deviceID}); err != nil {
		log.Printf("write connection log: %v", err)
		_ = connection.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseInternalServerErr, "logging unavailable"), time.Now().Add(time.Second))
		return
	}
	go b.readMessages(session)

	requestID, err := newRequestID()
	if err != nil {
		log.Printf("create ping request id: %v", err)
		_ = connection.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseInternalServerErr, "could not create request id"), time.Now().Add(time.Second))
		return
	}
	ping := command{ID: requestID, Command: "ping"}
	ctx, cancel := context.WithTimeout(request.Context(), commandTimeout)
	_, err = session.send(ctx, ping)
	cancel()
	if err != nil {
		log.Printf("initial ping to device %s failed: %v", deviceID, err)
		b.unregister(session, err)
		return
	}
	<-session.done
}

func (b *bridge) apiCommand(response http.ResponseWriter, request *http.Request) {
	if !b.authorized(response, request, b.apiToken) {
		return
	}
	deviceID := request.PathValue("deviceID")
	if !deviceIDPattern.MatchString(deviceID) {
		writeAPIError(response, http.StatusBadRequest, "a UUID device ID is required")
		return
	}
	var body commandRequest
	if !decodeJSONRequest(response, request, &body) {
		return
	}
	requested := command{Command: body.Command, App: body.App}
	if !validCommand(requested) {
		writeAPIError(response, http.StatusBadRequest, "command is not allowlisted")
		return
	}
	b.dispatch(response, request, deviceID, requested)
}

func (b *bridge) voiceCommand(response http.ResponseWriter, request *http.Request) {
	if !b.authorized(response, request, b.apiToken) {
		return
	}
	deviceID := request.PathValue("deviceID")
	if !deviceIDPattern.MatchString(deviceID) {
		writeAPIError(response, http.StatusBadRequest, "a UUID device ID is required")
		return
	}
	var transcript struct {
		Text string `json:"text"`
	}
	if !decodeJSONRequest(response, request, &transcript) {
		return
	}
	requested, ok := commandFromTranscript(transcript.Text)
	if !ok {
		writeAPIError(response, http.StatusBadRequest, "voice phrase is not allowlisted")
		return
	}
	b.dispatch(response, request, deviceID, requested)
}

func (b *bridge) dispatch(response http.ResponseWriter, request *http.Request, deviceID string, requested command) {
	reply, _, err := b.executeCommand(request.Context(), deviceID, requested)
	if err != nil {
		if errors.Is(err, errDeviceNotConnected) {
			writeAPIError(response, http.StatusNotFound, "device is not connected")
		} else if errors.Is(err, context.DeadlineExceeded) {
			writeAPIError(response, http.StatusGatewayTimeout, "device did not reply in time")
		} else if errors.Is(err, errSessionClosed) {
			writeAPIError(response, http.StatusConflict, "device connection closed")
		} else {
			log.Printf("dispatch command to device %s failed: %v", deviceID, err)
			writeAPIError(response, http.StatusBadGateway, "could not deliver command")
		}
		return
	}
	response.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(response).Encode(reply); err != nil {
		log.Printf("write API response: %v", err)
	}
}

var errDeviceNotConnected = errors.New("device is not connected")

func (b *bridge) executeCommand(ctx context.Context, deviceID string, requested command) (commandReply, bool, error) {
	if !validCommand(requested) {
		return commandReply{}, false, errors.New("command is not allowlisted")
	}
	return b.sendCommandWithMode(ctx, deviceID, requested, commandTimeout, !isConcurrentReadOnlyCommand(requested))
}

func isConcurrentReadOnlyCommand(requested command) bool {
	name := strings.ToLower(requested.Command)
	op := strings.ToLower(requested.Operation)
	switch name {
	case "ping", "get_status", "list_applications", "list_audio_devices", "list_routines":
		return true
	case "display_action":
		return op == "list" || op == "get_brightness"
	case "audio_control":
		return op == "get"
	case "media_control":
		return op == "list"
	case "window_action":
		return op == "list"
	case "document_action":
		return op == "list"
	case "open_folder":
		return op == "list"
	case "browser_dom_action":
		switch op {
		case "read_tab", "list_tabs", "observe", "extract_structured",
			"read_content", "read_visible_text", "read_article", "read_title",
			"read_headings", "read_links", "read_tables", "read_section", "find_section",
			"find_controls", "find_elements", "inspect_element", "awareness_snapshot",
			"check_playback", "capture_region", "capture_tab", "wait_transition", "wait_for_condition":
			return true
		default:
			return false
		}
	default:
		return false
	}
}

func isParallelBrowserCommand(requested command) bool {
	if !strings.EqualFold(requested.Command, "browser_dom_action") {
		return false
	}
	if isConcurrentReadOnlyCommand(requested) {
		return true
	}
	op := strings.ToLower(requested.Operation)
	return requested.TabID > 0 || op == "open_tab" || op == "close_tab"
}

func (b *bridge) executeVisualCommand(ctx context.Context, deviceID string, requested command) (commandReply, bool, error) {
	if !validVisualTaskCommand(requested) {
		return commandReply{}, false, errors.New("visual task command is not allowlisted")
	}
	return b.sendCommand(ctx, deviceID, requested, visualCommandTimeout)
}

func (b *bridge) executeVisualCancellation(ctx context.Context, deviceID string, requested command) (commandReply, bool, error) {
	if requested.Command != "visual_task_cancel" || !validVisualTaskCommand(requested) {
		return commandReply{}, false, errors.New("visual cancellation command is not allowlisted")
	}
	return b.sendCommandInterrupt(ctx, deviceID, requested, 5*time.Second)
}

func (b *bridge) executeNativeCancel(ctx context.Context, deviceID, taskID string) (commandReply, bool, error) {
	cmd := command{Command: "native_action_cancel", TaskID: taskID}
	if b.visualExecutor != nil {
		return b.visualExecutor(ctx, deviceID, cmd)
	}
	return b.sendCommandInterrupt(ctx, deviceID, cmd, 3*time.Second)
}

func (b *bridge) sendCommand(ctx context.Context, deviceID string, requested command, timeout time.Duration) (commandReply, bool, error) {
	return b.sendCommandWithMode(ctx, deviceID, requested, timeout, true)
}

func (b *bridge) sendCommandInterrupt(ctx context.Context, deviceID string, requested command, timeout time.Duration) (commandReply, bool, error) {
	return b.sendCommandWithMode(ctx, deviceID, requested, timeout, false)
}

func (b *bridge) sendCommandWithMode(
	ctx context.Context,
	deviceID string,
	requested command,
	timeout time.Duration,
	serialize bool,
) (commandReply, bool, error) {
	b.sessionsM.RLock()
	session := b.sessions[deviceID]
	b.sessionsM.RUnlock()
	if session == nil {
		return commandReply{}, false, errDeviceNotConnected
	}

	requestID, err := newRequestID()
	if err != nil {
		return commandReply{}, false, fmt.Errorf("create API request id: %w", err)
	}
	requested.ID = requestID
	commandCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	reply, attempted, err := session.sendWithMode(commandCtx, requested, serialize)
	if err != nil {
		return commandReply{}, attempted, err
	}
	return reply, attempted, nil
}

var errSessionClosed = errors.New("device session closed")

func (s *deviceSession) send(ctx context.Context, requested command) (commandReply, error) {
	reply, _, err := s.sendWithAttempt(ctx, requested)
	return reply, err
}

func (s *deviceSession) sendWithAttempt(ctx context.Context, requested command) (commandReply, bool, error) {
	return s.sendWithMode(ctx, requested, true)
}

func (s *deviceSession) sendWithMode(ctx context.Context, requested command, serialize bool) (commandReply, bool, error) {
	if serialize {
		s.commandMu.Lock()
		defer s.commandMu.Unlock()
	}
	if err := ctx.Err(); err != nil {
		return commandReply{}, false, err
	}
	select {
	case <-s.done:
		return commandReply{}, false, errSessionClosed
	default:
	}

	pending := pendingCommand{command: requested, reply: make(chan commandReply, 1)}
	s.pendingMu.Lock()
	s.pending[requested.ID] = pending
	s.pendingMu.Unlock()

	s.writeMu.Lock()
	err := s.connection.WriteJSON(requested)
	s.writeMu.Unlock()
	if err != nil {
		s.removePending(requested.ID)
		return commandReply{}, true, err
	}

	select {
	case reply := <-pending.reply:
		return reply, true, nil
	case <-s.done:
		s.removePending(requested.ID)
		return commandReply{}, true, errSessionClosed
	case <-ctx.Done():
		s.removePending(requested.ID)
		return commandReply{}, true, ctx.Err()
	}
}

func (s *deviceSession) removePending(requestID string) {
	s.pendingMu.Lock()
	delete(s.pending, requestID)
	s.pendingMu.Unlock()
}

func (b *bridge) register(session *deviceSession) {
	b.sessionsM.Lock()
	previous := b.sessions[session.deviceID]
	b.sessions[session.deviceID] = session
	b.sessionsM.Unlock()
	if previous != nil {
		b.unregister(previous, errors.New("replaced by a newer connection"))
	}
}

func (b *bridge) unregister(session *deviceSession, cause error) {
	session.stopOnce.Do(func() {
		b.sessionsM.Lock()
		if b.sessions[session.deviceID] == session {
			delete(b.sessions, session.deviceID)
		}
		b.sessionsM.Unlock()
		close(session.done)
		_ = session.connection.Close()
		b.logDisconnected(session.deviceID, cause)
	})
}

func (b *bridge) readMessages(session *deviceSession) {
	for {
		var reply commandReply
		if err := session.connection.ReadJSON(&reply); err != nil {
			b.unregister(session, err)
			return
		}
		if reply.BrowserEvent != nil {
			b.handleBrowser(session, *reply.BrowserEvent)
			continue
		}
		if reply.AppTask != nil {
			go b.handleAppTask(session, *reply.AppTask)
			continue
		}
		session.pendingMu.Lock()
		pending, exists := session.pending[reply.ID]
		if exists {
			delete(session.pending, reply.ID)
		}
		session.pendingMu.Unlock()
		if !exists {
			if err := b.logger.write(logRecord{Level: "warn", Event: "unexpected_reply", DeviceID: session.deviceID, RequestID: reply.ID}); err != nil {
				log.Printf("write unexpected reply log: %v", err)
			}
			continue
		}
		event := "command_reply"
		if pending.command.Command == "ping" {
			event = "ping_reply"
		}
		if err := b.logger.write(logRecord{
			Level:     "info",
			Event:     event,
			Command:   pending.command.Command,
			DeviceID:  session.deviceID,
			RequestID: reply.ID,
			OK:        &reply.OK,
			Message:   reply.Message,
		}); err != nil {
			log.Printf("write command reply log: %v", err)
		}
		pending.reply <- reply
	}
}

func (b *bridge) authorized(response http.ResponseWriter, request *http.Request, token string) bool {
	const prefix = "Bearer "
	header := request.Header.Get("Authorization")
	if !strings.HasPrefix(header, prefix) {
		response.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(response, "unauthorized", http.StatusUnauthorized)
		return false
	}
	provided := strings.TrimPrefix(header, prefix)
	if len(provided) != len(token) || subtle.ConstantTimeCompare([]byte(provided), []byte(token)) != 1 {
		response.Header().Set("WWW-Authenticate", "Bearer")
		http.Error(response, "unauthorized", http.StatusUnauthorized)
		return false
	}
	return true
}

func decodeJSONRequest(response http.ResponseWriter, request *http.Request, destination any) bool {
	return decodeJSONRequestLimit(response, request, destination, maxAPIRequestBytes)
}

func decodeJSONRequestLimit(response http.ResponseWriter, request *http.Request, destination any, maxBytes int64) bool {
	mediaType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeAPIError(response, http.StatusUnsupportedMediaType, "Content-Type must be application/json")
		return false
	}
	request.Body = http.MaxBytesReader(response, request.Body, maxBytes)
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		writeAPIError(response, http.StatusBadRequest, "invalid JSON request")
		return false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		writeAPIError(response, http.StatusBadRequest, "request must contain one JSON object")
		return false
	}
	return true
}

func validCommand(requested command) bool {
	switch strings.ToLower(requested.Command) {
	case "ping", "get_status":
		return requested.App == "" && requested.Operation == "" && requested.URL == "" &&
			requested.Query == "" && requested.Title == "" && requested.Content == ""
	case "launch_approved_app":
		return approvedApps[strings.ToLower(requested.App)]
	case "list_applications", "list_audio_devices":
		return requested.App == "" && requested.Operation == "" && requested.URL == "" &&
			requested.Query == "" && requested.Title == "" && requested.Content == ""
	case "launch_application":
		return safeLaunchAppName(requested.App)
	case "manage_application":
		return safeLaunchAppName(requested.App) &&
			oneOf(strings.ToLower(requested.Operation), "focus", "restore", "minimize", "minimise", "maximize", "close")
	case "window_action":
		op := strings.ToLower(requested.Operation)
		if !oneOf(op, "list", "focus", "restore", "minimize", "minimise", "maximize", "close", "resize", "snap", "switch") {
			return false
		}
		if requested.App != "" && !safeLaunchAppName(requested.App) {
			return false
		}
		if op == "resize" {
			return requested.Width >= 200 && requested.Width <= 7680 && requested.Height >= 150 && requested.Height <= 4320
		}
		if op == "snap" {
			return oneOf(strings.ToLower(requested.Position),
				"left", "right", "top", "bottom", "top_left", "top_right", "bottom_left", "bottom_right", "center")
		}
		if op == "switch" && requested.Direction != "" {
			return oneOf(strings.ToLower(requested.Direction), "next", "previous")
		}
		return true
	case "type_text":
		if requested.Text == "" || len(requested.Text) > 4000 {
			return false
		}
		allowMultiline := strings.EqualFold(requested.Operation, "multiline")
		if requested.Operation != "" && !allowMultiline {
			return false
		}
		for _, ch := range requested.Text {
			if ch < 0x20 && !(allowMultiline && ch == '\n') {
				return false
			}
		}
		return requested.App == "" || nativeApps[strings.ToLower(requested.App)]
	case "keyboard_shortcut":
		return oneOf(strings.ToLower(requested.Shortcut),
			"copy", "cut", "paste", "undo", "redo", "select_all", "save", "find", "bold", "italic", "underline", "escape") &&
			(requested.App == "" || nativeApps[strings.ToLower(requested.App)])
	case "browser_action":
		op := strings.ToLower(requested.Operation)
		if !oneOf(op, "new_tab", "close_tab", "reopen_tab", "next_tab", "previous_tab",
			"refresh", "back", "forward", "focus_address_bar", "switch_tab") {
			return false
		}
		if !oneOf(strings.ToLower(requested.Browser), "", "default", "chrome", "brave", "edge", "firefox") {
			return false
		}
		if op == "switch_tab" {
			return requested.Value >= 1 && requested.Value <= 9
		}
		return true
	case "document_action":
		op := strings.ToLower(requested.Operation)
		if !oneOf(op, "list", "read", "open", "append", "replace", "save") {
			return false
		}
		if op == "save" {
			return requested.App == "" || nativeApps[strings.ToLower(requested.App)]
		}
		if !oneOf(strings.ToLower(requested.Folder), "", "configured", "documents") {
			return false
		}
		if op == "list" {
			return true
		}
		if strings.TrimSpace(requested.Title) == "" || len(requested.Title) > 120 ||
			strings.ContainsAny(requested.Title, `/\:`) || strings.Contains(requested.Title, "..") ||
			!oneOf(strings.ToLower(requested.Format), "", "txt", "docx") {
			return false
		}
		if op == "append" || op == "replace" {
			return len(requested.Content) > 0 && len(requested.Content) <= 30_000
		}
		return true
	case "list_routines":
		return requested.App == "" && requested.Operation == "" && requested.URL == ""
	case "run_routine":
		return strings.TrimSpace(requested.Target) != "" && len(requested.Target) <= 64
	case "native_action_cancel":
		return true
	case "open_url":
		return safeHTTPURL(requested.URL) &&
			oneOf(strings.ToLower(requested.Browser), "", "default", "chrome", "brave", "edge", "firefox")
	case "search_web":
		return oneOf(strings.ToLower(requested.Engine), "google", "youtube") &&
			strings.TrimSpace(requested.Query) != "" && len(requested.Query) <= 512 &&
			oneOf(strings.ToLower(requested.Browser), "", "default", "chrome", "brave", "edge", "firefox")
	case "open_website":
		return oneOf(strings.ToLower(requested.Target), "google", "youtube", "twitch", "chatgpt") &&
			oneOf(strings.ToLower(requested.Browser), "", "default", "chrome", "brave", "edge", "firefox")
	case "spotify_search":
		return strings.TrimSpace(requested.Query) != "" && len(requested.Query) <= 512
	case "spotify_play":
		return len(requested.Query) <= 512
	case "audio_control":
		op := strings.ToLower(requested.Operation)
		if !oneOf(strings.ToLower(requested.Target), "speakers", "microphone") ||
			!oneOf(op, "get", "set_volume", "volume_up", "volume_down", "mute", "unmute", "toggle_mute") ||
			len(requested.EndpointID) > 512 {
			return false
		}
		if op == "volume_up" || op == "volume_down" {
			return requested.Value == 0 || (requested.Value >= 1 && requested.Value <= 100)
		}
		return op != "set_volume" || requested.Value >= 0 && requested.Value <= 100
	case "media_control":
		return oneOf(strings.ToLower(requested.Operation), "list", "play", "pause", "toggle", "next", "previous") &&
			oneOf(strings.ToLower(requested.App), "", "spotify", "chrome", "brave", "edge", "firefox")
	case "display_action":
		op := strings.ToLower(requested.Operation)
		if op == "list" {
			return true
		}
		if op == "get_brightness" {
			return requested.DisplayIdx >= 0 && requested.DisplayIdx < 16
		}
		if op == "brightness_up" || op == "brightness_down" {
			return requested.DisplayIdx >= 0 && requested.DisplayIdx < 16 &&
				(requested.Value == 0 || (requested.Value >= 1 && requested.Value <= 100))
		}
		return op == "set_brightness" &&
			requested.DisplayIdx >= 0 && requested.DisplayIdx < 16 && requested.Value >= 0 && requested.Value <= 100
	case "create_document":
		return strings.TrimSpace(requested.Title) != "" && len(requested.Title) <= 120 &&
			strings.TrimSpace(requested.Content) != "" && len(requested.Content) <= 30_000 &&
			oneOf(strings.ToLower(requested.Format), "txt", "docx") &&
			oneOf(strings.ToLower(requested.Folder), "configured", "documents")
	case "open_folder":
		return oneOf(strings.ToLower(requested.Folder), "desktop", "documents", "downloads",
			"pictures", "music", "videos", "configured") &&
			oneOf(strings.ToLower(requested.Operation), "", "open", "list")
	case "take_screenshot":
		return (requested.App == "" || safeLaunchAppName(requested.App)) && len(requested.WindowTitle) <= 256
	case "bluetooth_action":
		op := strings.ToLower(requested.Operation)
		if !oneOf(op, "status", "list", "enable", "disable", "device_status", "disconnect") {
			return false
		}
		if len(requested.Target) > 128 {
			return false
		}
		if op == "device_status" || op == "disconnect" {
			return strings.TrimSpace(requested.Target) != ""
		}
		return true
	case "calculator_action":
		expr := strings.TrimSpace(requested.Query)
		if expr == "" {
			expr = strings.TrimSpace(requested.Text)
		}
		_, ok := normalizeCalcExpression(expr)
		return ok
	case "calculator_read_display":
		return requested.App == "" && requested.Operation == "" && requested.Query == "" && requested.Text == ""
	case "browser_dom_action":
		op := strings.ToLower(requested.Operation)
		if !oneOf(op,
			"navigate", "find_elements", "click_element", "select_profile", "search", "wait_transition", "read_visible_text",
			"read_article", "read_title", "read_headings", "find_section", "list_tabs", "switch_tab", "open_tab",
			"scroll", "select_option", "insert_text", "go_back", "go_forward", "read_tables", "read_links",
			"check_playback", "play_media", "set_playback_rate", "capture_tab", "find_in_page",
			"observe", "find_controls", "inspect_element", "read_content", "read_section",
			"hover_element", "expand_element", "focus_element", "press_allowed_key", "wait_for_condition",
			"extract_structured", "scroll_to", "read_tab", "close_tab", "awareness_snapshot", "capture_region") {
			return false
		}
		if !oneOf(strings.ToLower(requested.Browser), "", "default", "chrome", "brave", "edge", "vivaldi", "opera", "chromium", "arc", "firefox") {
			return false
		}
		if requested.Rate < 0 || requested.Rate > 4 {
			return false
		}
		if requested.Limit < 0 || requested.Limit > 4000 {
			return false
		}
		if requested.Offset < 0 || requested.Offset > 50000 {
			return false
		}
		if requested.TimeoutMs < 0 || requested.TimeoutMs > 12000 {
			return false
		}
		if requested.TabID < 0 {
			return false
		}
		switch op {
		case "navigate", "open_tab":
			return safeHTTPURL(requested.URL)
		case "search", "find_in_page":
			q := strings.TrimSpace(requested.Query)
			if q == "" && op == "find_in_page" {
				q = strings.TrimSpace(requested.Target)
			}
			return q != "" && len(q) <= 512 && !containsCredentialKeyword(q)
		case "click_element", "select_profile", "find_section", "read_section", "hover_element", "expand_element", "focus_element", "inspect_element":
			if strings.TrimSpace(requested.ElementID) != "" {
				return len(requested.ElementID) <= 160 && !containsCredentialKeyword(requested.ElementID)
			}
			label := strings.TrimSpace(requested.Target)
			if label == "" {
				label = strings.TrimSpace(requested.ElementName)
			}
			return label != "" && len(label) <= 160 && !containsCredentialKeyword(label)
		case "press_allowed_key":
			return oneOf(requested.Key, "Enter", "Escape", "Tab", "ArrowDown", "ArrowUp", "ArrowLeft", "ArrowRight", "Space", "PageDown", "PageUp", "Home", "End")
		case "wait_for_condition":
			return oneOf(requested.Condition, "", "settled", "url_changed", "text_appears", "control_appears", "dialog_closed","media_ready")
		case "play_media":
			label := strings.TrimSpace(firstNonEmpty(requested.Target, requested.ElementName))
			return label == "" || (len(label) <= 160 && !containsCredentialKeyword(label))
		case "select_option", "insert_text":
			hasElemID := strings.TrimSpace(requested.ElementID) != ""
			label := strings.TrimSpace(requested.Target)
			if label == "" {
				label = strings.TrimSpace(requested.ElementName)
			}
			val := strings.TrimSpace(requested.Text)
			if val == "" {
				val = strings.TrimSpace(requested.Query)
			}
			return (hasElemID || (label != "" && len(label) <= 160 && !containsCredentialKeyword(label))) &&
				val != "" && len(val) <= 512 && !containsCredentialKeyword(val)
		case "scroll":
			dir := strings.ToLower(strings.TrimSpace(firstNonEmpty(requested.Direction, firstNonEmpty(requested.Target, requested.Query))))
			return oneOf(dir, "", "up", "down", "top", "bottom")
		case "switch_tab":
			if requested.Value > 0 {
				return true
			}
			label := strings.TrimSpace(firstNonEmpty(requested.Target, requested.ElementName))
			return label != "" && len(label) <= 160 && !containsCredentialKeyword(label)
		default:
			return true
		}
	case "power_action":
		return oneOf(strings.ToLower(requested.Operation), "lock", "sleep", "restart", "shutdown")
	default:
		return false
	}
}

func oneOf(value string, allowed ...string) bool {
	for _, candidate := range allowed {
		if value == candidate {
			return true
		}
	}
	return false
}

func safeHTTPURL(value string) bool {
	if len(value) == 0 || len(value) > 2048 {
		return false
	}
	parsed, err := url.ParseRequestURI(value)
	return err == nil && parsed.IsAbs() && parsed.Host != "" &&
		(parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.User == nil
}

func commandFromTranscript(text string) (command, bool) {
	switch strings.ToLower(strings.TrimSpace(text)) {
	case "ping", "check connection":
		return command{Command: "ping"}, true
	case "status", "check status":
		return command{Command: "get_status"}, true
	case "open notepad":
		return command{Command: "launch_approved_app", App: "notepad"}, true
	case "open calculator":
		return command{Command: "launch_approved_app", App: "calculator"}, true
	default:
		return command{}, false
	}
}

func writeAPIError(response http.ResponseWriter, status int, message string) {
	response.Header().Set("Content-Type", "application/json")
	response.WriteHeader(status)
	if err := json.NewEncoder(response).Encode(map[string]string{"error": message}); err != nil {
		log.Printf("write API error response: %v", err)
	}
}

func (b *bridge) logDisconnected(deviceID string, cause error) {
	message := "connection closed"
	if cause != nil && !websocket.IsCloseError(cause, websocket.CloseNormalClosure, websocket.CloseGoingAway) {
		message = cause.Error()
		if errors.Is(cause, errSessionClosed) {
			message = "connection replaced or closed"
		}
	}
	if err := b.logger.write(logRecord{Level: "info", Event: "disconnected", DeviceID: deviceID, Message: message}); err != nil {
		log.Printf("write disconnect log: %v", err)
	}
}

func newRequestID() (string, error) {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", bytes[:]), nil
}

func main() {
	cfg, err := loadConfig()
	if err != nil {
		log.Fatal(err)
	}
	logger, err := newJSONLineLogger(filepath.Join(cfg.logDir, "bridge.jsonl"), cfg.maxLogBytes, cfg.maxLogBackups)
	if err != nil {
		log.Fatal(err)
	}
	defer func() {
		if err := logger.close(); err != nil {
			log.Printf("close JSONL log: %v", err)
		}
	}()

	server := &http.Server{
		Addr:              cfg.addr,
		Handler:           configuredBridge(cfg, logger).routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("ExperienceAI bridge listening on %s", cfg.addr)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatal(err)
	}
}
