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
	provider               string
	baseURL                string
	apiKey                 string
	model                  string
	reasoningEffort        string
	useComputerTool        bool
	storeResponses         bool
	dailyBudgetINR         float64
	taskBudgetINR          float64
	inputCostINRPer1M       float64
	outputCostINRPer1M      float64
	cachedInputCostINRPer1M float64
	requestTimeout          time.Duration
	taskTimeout             time.Duration
	extendedTaskTimeout     time.Duration
}

type dashboardConfig struct {
	enabled bool
	token   string
}

func defaultVisualAIConfig() visualAIConfig {
	return visualAIConfig{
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

	var err error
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
	cfg.taskTimeout = time.Duration(taskSecs) * time.Second
	extSecs, err := envBoundedInt("VISUAL_EXTENDED_TASK_TIMEOUT_SECONDS", int(maxVisualTaskTimeout.Seconds()), 300, int(maxVisualTaskTimeout.Seconds()))
	if err != nil {
		return visualAIConfig{}, err
	}
	cfg.extendedTaskTimeout = time.Duration(extSecs) * time.Second
	return cfg, nil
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
	if err != nil || val < minVal || val > maxVal {
		return 0, fmt.Errorf("%s must be a number from %.2f to %.2f", key, minVal, maxVal)
	}
	return val, nil
}
