package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	defaultAzureAIBaseURL           = "https://amiyapand.services.ai.azure.com/openai/v1"
	defaultAzureAIModel             = "gpt-4.1-mini"
	defaultVisualAIBaseURL          = "https://api.aicredits.in/v1"
	defaultVisualAIModel            = "openai/gpt-6.1-terra"
	defaultVisualAIReasoningEffort  = "low"
	defaultVisualDailyBudgetINR     = 50.0
	defaultVisualTaskBudgetINR      = 10.0
	defaultTerraInputINRPer1M       = 97.460262
	defaultTerraOutputINRPer1M      = 487.301309
	defaultTerraCachedInputINRPer1M = 4.873013
	defaultVisualTaskTimeout        = 300 * time.Second
	maxVisualTaskTimeout            = 900 * time.Second
)

var visualModelNamePattern = regexp.MustCompile(`^[A-Za-z0-9._:/-]{1,128}$`)

type visualAIConfig struct {
	lunaEnabled, decisionsEnabled, escalationEnabled             bool
	browserAgentV2Enabled                                        bool
	browserAgentMaxDuration                                      time.Duration
	lunaModel, decisionsModel, escalationModel                   string
	observationFPS                                               int
	decisionThreshold, usdINR, lunaInput, lunaOutput, lunaCached float64
	azureEnabled                                                 bool
	azureBaseURL                                                 string
	azureAPIKey                                                  string
	azureModel                                                   string
	azureTimeout                                                 time.Duration
	primaryProvider                                              string
	fallbackProvider                                             string
	provider                                                     string
	baseURL                                                      string
	apiKey                                                       string
	model                                                        string
	reasoningEffort                                              string
	useComputerTool                                              bool
	storeResponses                                               bool
	dailyBudgetINR                                               float64
	taskBudgetINR                                                float64
	inputCostINRPer1M                                            float64
	outputCostINRPer1M                                           float64
	cachedInputCostINRPer1M                                      float64
	requestTimeout                                               time.Duration
	taskTimeout                                                  time.Duration
	extendedTaskTimeout                                          time.Duration
}

type dashboardConfig struct {
	enabled bool
	token   string
}

func defaultVisualAIConfig() visualAIConfig {
	return visualAIConfig{
		browserAgentV2Enabled: true,
		browserAgentMaxDuration: 175 * time.Second,
		lunaModel: "openai/gpt-6-luna", decisionsModel: "openai/gpt-6-luna-decisions", escalationModel: defaultVisualAIModel,
		observationFPS: 1, decisionThreshold: .85, usdINR: 97.46, lunaInput: 9.746, lunaOutput: 48.73, lunaCached: 9.746,
		azureBaseURL:            defaultAzureAIBaseURL,
		azureModel:              defaultAzureAIModel,
		azureTimeout:            30 * time.Second,
		primaryProvider:         "azure",
		fallbackProvider:        "none",
		provider:                "gemini",
		baseURL:                 defaultVisualAIBaseURL,
		model:                   defaultVisualAIModel,
		reasoningEffort:         defaultVisualAIReasoningEffort,
		useComputerTool:         true,
		storeResponses:          false,
		dailyBudgetINR:          defaultVisualDailyBudgetINR,
		taskBudgetINR:           defaultVisualTaskBudgetINR,
		inputCostINRPer1M:       defaultTerraInputINRPer1M,
		outputCostINRPer1M:      defaultTerraOutputINRPer1M,
		cachedInputCostINRPer1M: defaultTerraCachedInputINRPer1M,
		requestTimeout:          35 * time.Second,
		taskTimeout:             defaultVisualTaskTimeout,
		extendedTaskTimeout:     maxVisualTaskTimeout,
	}
}

func (c visualAIConfig) terraEnabled() bool {
	return (c.provider == "openai_compatible" || c.provider == "aicredits") && strings.TrimSpace(c.apiKey) != ""
}

func loadVisualAIConfig(aiTimeout time.Duration) (visualAIConfig, error) {
	cfg := defaultVisualAIConfig()
	if aiTimeout > 0 {
		cfg.requestTimeout = aiTimeout
	}
	cfg.apiKey = strings.TrimSpace(os.Getenv("VISUAL_AI_API_KEY"))
	var err error
	if cfg.azureEnabled, err = envBool("AZURE_AI_ENABLED", false); err != nil {
		return visualAIConfig{}, err
	}
	cfg.azureAPIKey = strings.TrimSpace(os.Getenv("AZURE_AI_API_KEY"))
	if cfg.azureEnabled && cfg.azureAPIKey == "" {
		return visualAIConfig{}, errors.New("AZURE_AI_API_KEY is required when AZURE_AI_ENABLED is true")
	}
	if raw := strings.TrimSpace(os.Getenv("AZURE_AI_BASE_URL")); raw != "" {
		cfg.azureBaseURL = strings.TrimRight(raw, "/")
	}
	if parsed, parseErr := url.Parse(cfg.azureBaseURL); parseErr != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || parsed.User != nil {
		return visualAIConfig{}, errors.New("AZURE_AI_BASE_URL must be an absolute HTTP/HTTPS URL without embedded credentials")
	}
	if model := strings.TrimSpace(os.Getenv("AZURE_AI_MODEL")); model != "" {
		cfg.azureModel = model
	}
	if !visualModelNamePattern.MatchString(cfg.azureModel) {
		return visualAIConfig{}, errors.New("AZURE_AI_MODEL must contain 1-128 valid model characters")
	}
	if cfg.azureTimeout, err = envSeconds("AZURE_AI_TIMEOUT_SECONDS", 30, 1, 300); err != nil {
		return visualAIConfig{}, err
	}
	if cfg.primaryProvider = strings.ToLower(strings.TrimSpace(os.Getenv("VISUAL_AI_PRIMARY_PROVIDER"))); cfg.primaryProvider == "" {
		cfg.primaryProvider = "azure"
	}
	if cfg.primaryProvider != "azure" && cfg.primaryProvider != "aicredits" && cfg.primaryProvider != "gemini" {
		return visualAIConfig{}, errors.New("VISUAL_AI_PRIMARY_PROVIDER must be azure, aicredits, or gemini")
	}
	if cfg.fallbackProvider = strings.ToLower(strings.TrimSpace(os.Getenv("VISUAL_AI_FALLBACK_PROVIDER"))); cfg.fallbackProvider == "" {
		cfg.fallbackProvider = "none"
	}
	if cfg.fallbackProvider != "none" && cfg.fallbackProvider != "aicredits" {
		return visualAIConfig{}, errors.New("VISUAL_AI_FALLBACK_PROVIDER must be none or aicredits")
	}

	rawProvider := strings.ToLower(strings.TrimSpace(os.Getenv("VISUAL_AI_PROVIDER")))
	if rawProvider == "" {
		if cfg.apiKey != "" {
			cfg.provider = "openai_compatible"
		} else {
			cfg.provider = "gemini"
		}
	} else {
		switch rawProvider {
		case "gemini", "openai_compatible", "aicredits":
			if rawProvider == "aicredits" {
				cfg.provider = "openai_compatible"
			} else {
				cfg.provider = rawProvider
			}
		default:
			return visualAIConfig{}, errors.New("VISUAL_AI_PROVIDER must be gemini, openai_compatible, or aicredits")
		}
	}

	rawBaseURL := strings.TrimSpace(os.Getenv("VISUAL_AI_BASE_URL"))
	if rawBaseURL != "" {
		parsed, err := url.Parse(rawBaseURL)
		if err != nil || (parsed.Scheme != "https" && parsed.Scheme != "http") || parsed.Host == "" || parsed.User != nil {
			return visualAIConfig{}, errors.New("VISUAL_AI_BASE_URL must be an absolute HTTP/HTTPS URL without embedded credentials")
		}
		cfg.baseURL = strings.TrimRight(rawBaseURL, "/")
	}

	if model := strings.TrimSpace(os.Getenv("VISUAL_AI_MODEL")); model != "" {
		cfg.model = model
	}
	if !visualModelNamePattern.MatchString(cfg.model) {
		return visualAIConfig{}, errors.New("VISUAL_AI_MODEL must contain 1-128 valid model characters")
	}

	if effort := strings.ToLower(strings.TrimSpace(os.Getenv("VISUAL_AI_REASONING_EFFORT"))); effort != "" {
		switch effort {
		case "none", "minimal", "low", "medium", "high":
			cfg.reasoningEffort = effort
		default:
			return visualAIConfig{}, errors.New("VISUAL_AI_REASONING_EFFORT must be none, minimal, low, medium, or high")
		}
	}

	if cfg.useComputerTool, err = envBool("VISUAL_AI_USE_COMPUTER_TOOL", true); err != nil {
		return visualAIConfig{}, err
	}
	if cfg.storeResponses, err = envBool("VISUAL_AI_STORE_RESPONSES", false); err != nil {
		return visualAIConfig{}, err
	}
	if cfg.dailyBudgetINR, err = envBoundedFloat("VISUAL_AI_DAILY_BUDGET_INR", defaultVisualDailyBudgetINR, 0.01, 100000); err != nil {
		return visualAIConfig{}, err
	}
	if cfg.taskBudgetINR, err = envBoundedFloat("VISUAL_AI_TASK_BUDGET_INR", defaultVisualTaskBudgetINR, 0.01, 10000); err != nil {
		return visualAIConfig{}, err
	}
	if cfg.inputCostINRPer1M, err = envBoundedFloat("VISUAL_AI_INPUT_COST_INR_PER_1M", defaultTerraInputINRPer1M, 0, 100000); err != nil {
		return visualAIConfig{}, err
	}
	if cfg.outputCostINRPer1M, err = envBoundedFloat("VISUAL_AI_OUTPUT_COST_INR_PER_1M", defaultTerraOutputINRPer1M, 0, 100000); err != nil {
		return visualAIConfig{}, err
	}
	if cfg.cachedInputCostINRPer1M, err = envBoundedFloat("VISUAL_AI_CACHED_INPUT_COST_INR_PER_1M", defaultTerraCachedInputINRPer1M, 0, 100000); err != nil {
		return visualAIConfig{}, err
	}
	taskSecs, err := envBoundedInt("VISUAL_TASK_TIMEOUT_SECONDS", int(defaultVisualTaskTimeout.Seconds()), 30, int(maxVisualTaskTimeout.Seconds()))
	if err != nil {
		return visualAIConfig{}, err
	}
	for key, dest := range map[string]*string{"VISUAL_LUNA_MODEL": &cfg.lunaModel, "VISUAL_DECISIONS_MODEL": &cfg.decisionsModel, "VISUAL_TERRA_MODEL": &cfg.escalationModel} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			if !visualModelNamePattern.MatchString(v) {
				return cfg, fmt.Errorf("invalid %s", key)
			}
			*dest = v
		}
	}
	for key, dest := range map[string]*bool{"VISUAL_LUNA_ENABLED": &cfg.lunaEnabled, "VISUAL_TERRA_ESCALATION": &cfg.escalationEnabled} {
		if *dest, err = envBool(key, false); err != nil {
			return cfg, err
		}
	}
	// Automatically enable Luna Decisions whenever Luna is enabled unless explicitly disabled.
	if strings.TrimSpace(os.Getenv("VISUAL_DECISIONS_ENABLED")) == "" {
		cfg.decisionsEnabled = cfg.lunaEnabled
	} else if cfg.decisionsEnabled, err = envBool("VISUAL_DECISIONS_ENABLED", false); err != nil {
		return cfg, err
	}
	if cfg.observationFPS, err = envBoundedInt("VISUAL_OBSERVATION_FPS", 1, 1, 5); err != nil {
		return cfg, err
	}
	if cfg.decisionThreshold, err = envBoundedFloat("VISUAL_DECISION_THRESHOLD", .78, .5, 1); err != nil {
		return cfg, err
	}
	for key, dest := range map[string]*float64{"VISUAL_USD_INR": &cfg.usdINR, "VISUAL_LUNA_INPUT_INR_PER_1M": &cfg.lunaInput, "VISUAL_LUNA_CACHED_INR_PER_1M": &cfg.lunaCached, "VISUAL_LUNA_OUTPUT_INR_PER_1M": &cfg.lunaOutput} {
		if *dest, err = envBoundedFloat(key, *dest, .001, 100000); err != nil {
			return cfg, err
		}
	}
	if cfg.browserAgentV2Enabled, err = envBool("BROWSER_AGENT_V2_ENABLED", true); err != nil {
		return visualAIConfig{}, err
	}
	agentSecs, err := envBoundedInt("BROWSER_AGENT_MAX_DURATION_SECONDS", 175, 30, 180)
	if err != nil {
		return visualAIConfig{}, err
	}
	cfg.browserAgentMaxDuration = time.Duration(agentSecs) * time.Second
	cfg.taskTimeout = time.Duration(taskSecs) * time.Second
	extSecs, err := envBoundedInt("VISUAL_EXTENDED_TASK_TIMEOUT_SECONDS", int(maxVisualTaskTimeout.Seconds()), 300, int(maxVisualTaskTimeout.Seconds()))
	if err != nil {
		return visualAIConfig{}, err
	}
	cfg.extendedTaskTimeout = time.Duration(extSecs) * time.Second
	return cfg, nil
}

func (c visualAIConfig) azureConfigured() bool {
	return c.azureEnabled && strings.TrimSpace(c.azureAPIKey) != ""
}
func (c visualAIConfig) visualPrimary() string {
	if c.primaryProvider == "gemini" {
		return "gemini"
	}
	if c.azureConfigured() && c.primaryProvider == "azure" {
		return "azure"
	}
	if c.terraEnabled() && (c.primaryProvider == "aicredits" || c.provider == "openai_compatible") {
		return "aicredits"
	}
	return "gemini"
}

func loadDashboardConfig(bridgeToken, apiToken, siriToken string) (dashboardConfig, error) {
	enabled, err := envBool("DASHBOARD_ENABLED", false)
	if err != nil {
		return dashboardConfig{}, err
	}
	token := strings.TrimSpace(os.Getenv("DASHBOARD_TOKEN"))
	if enabled {
		if err := validateToken("DASHBOARD_TOKEN", token); err != nil {
			return dashboardConfig{}, err
		}
		if token == bridgeToken || token == apiToken || (siriToken != "" && token == siriToken) {
			return dashboardConfig{}, errors.New("DASHBOARD_TOKEN must differ from bridge, API, and Siri tokens")
		}
	}
	return dashboardConfig{enabled: enabled, token: token}, nil
}

func envBool(key string, fallback bool) (bool, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	val, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false", key)
	}
	return val, nil
}

func envBoundedFloat(key string, fallback, minVal, maxVal float64) (float64, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	val, err := strconv.ParseFloat(raw, 64)
	if err != nil || val != val || val < minVal || val > maxVal {
		return 0, fmt.Errorf("%s must be a number from %.2f to %.2f", key, minVal, maxVal)
	}
	return val, nil
}

func (c visualAIConfig) inferencePrice(provider string, u terraUsage) float64 {
	input, cached, output := c.inputCostINRPer1M, c.cachedInputCostINRPer1M, c.outputCostINRPer1M
	if provider == "luna" {
		input, cached, output = c.lunaInput, c.lunaCached, c.lunaOutput
	}
	hit := max(0, min(u.InputTokens, u.CachedInputTokens))
	return (float64(u.InputTokens-hit)*input + float64(hit)*cached + float64(u.OutputTokens)*output) / 1e6
}
