package main

import (
	"encoding/json"
	"errors"
	"math"
	"os"
	"path/filepath"
	"sync"
	"time"
)

const maxUsageHistoryEntries = 50

var (
	errVisualBudgetExhausted  = errors.New("visual AI spending limit reached")
	errVisualCreditsExhausted = errors.New("AICredits wallet balance is exhausted")
)

type providerUsageTotals struct {
	Requests          int     `json:"requests"`
	InputTokens       int     `json:"input_tokens"`
	CachedInputTokens int     `json:"cached_input_tokens"`
	OutputTokens      int     `json:"output_tokens"`
	ReasoningTokens   int     `json:"reasoning_tokens"`
	CostINR           float64 `json:"cost_inr"`
	LatencyTotalMS    int64   `json:"latency_total_ms"`
	AverageLatencyMS  int64   `json:"average_latency_ms"`
	SuccessfulCalls   int     `json:"successful_calls"`
	FailedCalls       int     `json:"failed_calls"`
	FallbackEvents    int     `json:"fallback_events"`
}

type usageHistoryEntry struct {
	Timestamp         time.Time `json:"timestamp"`
	Provider          string    `json:"provider"`
	Model             string    `json:"model"`
	Event             string    `json:"event"`
	TaskID            string    `json:"task_id,omitempty"`
	RequestID         string    `json:"request_id,omitempty"`
	InputTokens       int       `json:"input_tokens"`
	CachedInputTokens int       `json:"cached_input_tokens,omitempty"`
	OutputTokens      int       `json:"output_tokens"`
	ReasoningTokens   int       `json:"reasoning_tokens,omitempty"`
	CostINR           float64   `json:"cost_inr"`
	LatencyMS         int64     `json:"latency_ms,omitempty"`
	Outcome           string    `json:"outcome"`
}

type usageRecord struct {
	Provider          string
	Model             string
	Event             string
	TaskID            string
	RequestID         string
	InputTokens       int
	CachedInputTokens int
	OutputTokens      int
	ReasoningTokens   int
	CostINR           float64
	LatencyMS         int64
	Outcome           string
}

type persistedLedger struct {
	DailyDate        string                         `json:"daily_date"`
	DailySpentINR    float64                        `json:"daily_spent_inr"`
	CreditsExhausted bool                           `json:"credits_exhausted"`
	BalanceINR       *float64                       `json:"balance_inr,omitempty"`
	BalanceUpdatedAt *time.Time                     `json:"balance_updated_at,omitempty"`
	Providers        map[string]providerUsageTotals `json:"providers"`
	Models           map[string]providerUsageTotals `json:"models"`
	History          []usageHistoryEntry            `json:"history"`
}

type costSnapshot struct {
	DailyDate        string                         `json:"daily_date"`
	DailySpentINR    float64                        `json:"daily_spent_inr"`
	DailyBudgetINR   float64                        `json:"daily_budget_inr"`
	TaskBudgetINR    float64                        `json:"task_budget_inr"`
	CreditsExhausted bool                           `json:"credits_exhausted"`
	BalanceINR       *float64                       `json:"balance_inr,omitempty"`
	BalanceUpdatedAt *time.Time                     `json:"balance_updated_at,omitempty"`
	Providers        map[string]providerUsageTotals `json:"providers"`
	Models           map[string]providerUsageTotals `json:"models"`
	History          []usageHistoryEntry            `json:"history"`
}

type costLedger struct {
	mu                      sync.Mutex
	path                    string
	dailyBudgetINR          float64
	taskBudgetINR           float64
	inputCostINRPer1M       float64
	outputCostINRPer1M      float64
	cachedInputCostINRPer1M float64
	data                    persistedLedger
}

func newCostLedger(dataDir string, cfg visualAIConfig) *costLedger {
	ledger := &costLedger{
		dailyBudgetINR:          cfg.dailyBudgetINR,
		taskBudgetINR:           cfg.taskBudgetINR,
		inputCostINRPer1M:       cfg.inputCostINRPer1M,
		outputCostINRPer1M:      cfg.outputCostINRPer1M,
		cachedInputCostINRPer1M: cfg.cachedInputCostINRPer1M,
		data: persistedLedger{
			DailyDate: utcDay(time.Now()),
			Providers: make(map[string]providerUsageTotals),
			Models:    make(map[string]providerUsageTotals),
			History:   make([]usageHistoryEntry, 0, maxUsageHistoryEntries),
		},
	}
	if dataDir != "" {
		ledger.path = filepath.Join(dataDir, "usage_ledger.json")
		ledger.loadLocked()
	}
	return ledger
}

func utcDay(t time.Time) string {
	return t.UTC().Format("2006-01-02")
}

func (l *costLedger) loadLocked() {
	raw, err := os.ReadFile(l.path)
	if err != nil || len(raw) > 512*1024 {
		return
	}
	var loaded persistedLedger
	if json.Unmarshal(raw, &loaded) != nil {
		return
	}
	if loaded.Providers == nil {
		loaded.Providers = make(map[string]providerUsageTotals)
	}
	if loaded.Models == nil {
		loaded.Models = make(map[string]providerUsageTotals)
	}
	if loaded.History == nil {
		loaded.History = make([]usageHistoryEntry, 0, maxUsageHistoryEntries)
	}
	if loaded.DailyDate != utcDay(time.Now()) {
		loaded.DailyDate = utcDay(time.Now())
		loaded.DailySpentINR = 0
	}
	l.data = loaded
}

func (l *costLedger) saveLocked() {
	if l.path == "" {
		return
	}
	encoded, err := json.MarshalIndent(l.data, "", "  ")
	if err != nil || len(encoded) > 512*1024 {
		return
	}
	dir := filepath.Dir(l.path)
	if os.MkdirAll(dir, 0750) != nil {
		return
	}
	tmp := l.path + ".tmp"
	if os.WriteFile(tmp, encoded, 0600) != nil {
		return
	}
	_ = os.Rename(tmp, l.path)
}

func (l *costLedger) rollDayLocked(now time.Time) {
	today := utcDay(now)
	if l.data.DailyDate != today {
		l.data.DailyDate = today
		l.data.DailySpentINR = 0
	}
}

func (l *costLedger) UpdatePricing(inputINRPer1M, outputINRPer1M, cachedINRPer1M float64) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if inputINRPer1M >= 0 {
		l.inputCostINRPer1M = inputINRPer1M
	}
	if outputINRPer1M >= 0 {
		l.outputCostINRPer1M = outputINRPer1M
	}
	if cachedINRPer1M >= 0 {
		l.cachedInputCostINRPer1M = cachedINRPer1M
	}
}

func (l *costLedger) SetBalance(balanceINR float64, exhausted bool, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := math.Round(balanceINR*10000) / 10000
	l.data.BalanceINR = &b
	ts := now.UTC()
	l.data.BalanceUpdatedAt = &ts
	l.data.CreditsExhausted = exhausted || balanceINR <= 0
	l.saveLocked()
}

func (l *costLedger) MarkCreditsExhausted(exhausted bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.data.CreditsExhausted = exhausted
	l.saveLocked()
}

func (l *costLedger) CanSpendVisual(taskSpentINR float64) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rollDayLocked(time.Now())
	if l.data.CreditsExhausted {
		return errVisualCreditsExhausted
	}
	if l.taskBudgetINR > 0 && taskSpentINR >= l.taskBudgetINR {
		return errVisualBudgetExhausted
	}
	if l.dailyBudgetINR > 0 && l.data.DailySpentINR >= l.dailyBudgetINR {
		return errVisualBudgetExhausted
	}
	return nil
}

func (l *costLedger) EstimateINR(inputTokens, cachedInputTokens, outputTokens int) float64 {
	l.mu.Lock()
	inRate := l.inputCostINRPer1M
	outRate := l.outputCostINRPer1M
	cachedRate := l.cachedInputCostINRPer1M
	l.mu.Unlock()

	if inputTokens < 0 {
		inputTokens = 0
	}
	if cachedInputTokens < 0 {
		cachedInputTokens = 0
	}
	if cachedInputTokens > inputTokens {
		cachedInputTokens = inputTokens
	}
	if outputTokens < 0 {
		outputTokens = 0
	}
	uncached := inputTokens - cachedInputTokens
	cost := (float64(uncached)*inRate + float64(cachedInputTokens)*cachedRate + float64(outputTokens)*outRate) / 1_000_000.0
	return math.Round(cost*1_000_000) / 1_000_000
}

func (l *costLedger) RecordUsage(rec usageRecord) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now().UTC()
	l.rollDayLocked(now)

	provider := rec.Provider
	if provider == "" {
		provider = "unknown"
	}
	model := rec.Model
	if model == "" {
		model = "unknown"
	}
	cost := rec.CostINR
	if cost < 0 {
		cost = 0
	}

	pTotals := l.data.Providers[provider]
	if rec.Event == "provider_fallback" {
		pTotals.FallbackEvents++
	} else {
		pTotals.Requests++
	}
	pTotals.InputTokens += rec.InputTokens
	pTotals.CachedInputTokens += rec.CachedInputTokens
	pTotals.OutputTokens += rec.OutputTokens
	pTotals.ReasoningTokens += rec.ReasoningTokens
	pTotals.CostINR = math.Round((pTotals.CostINR+cost)*1_000_000) / 1_000_000
	pTotals.LatencyTotalMS += rec.LatencyMS
	if rec.Outcome == "ok" {
		pTotals.SuccessfulCalls++
	} else if rec.Outcome == "failed" {
		pTotals.FailedCalls++
	}
	if pTotals.Requests > 0 {
		pTotals.AverageLatencyMS = pTotals.LatencyTotalMS / int64(pTotals.Requests)
	}
	l.data.Providers[provider] = pTotals

	mKey := provider + ":" + model
	mTotals := l.data.Models[mKey]
	if rec.Event == "provider_fallback" {
		mTotals.FallbackEvents++
	} else {
		mTotals.Requests++
	}
	mTotals.InputTokens += rec.InputTokens
	mTotals.CachedInputTokens += rec.CachedInputTokens
	mTotals.OutputTokens += rec.OutputTokens
	mTotals.ReasoningTokens += rec.ReasoningTokens
	mTotals.CostINR = math.Round((mTotals.CostINR+cost)*1_000_000) / 1_000_000
	mTotals.LatencyTotalMS += rec.LatencyMS
	if rec.Outcome == "ok" {
		mTotals.SuccessfulCalls++
	} else if rec.Outcome == "failed" {
		mTotals.FailedCalls++
	}
	if mTotals.Requests > 0 {
		mTotals.AverageLatencyMS = mTotals.LatencyTotalMS / int64(mTotals.Requests)
	}
	l.data.Models[mKey] = mTotals

	if (provider == "aicredits" || provider == "luna" || provider == "decisions" || provider == "terra") && cost > 0 {
		l.data.DailySpentINR = math.Round((l.data.DailySpentINR+cost)*1_000_000) / 1_000_000
		if l.data.BalanceINR != nil {
			updated := *l.data.BalanceINR - cost
			if updated < 0 {
				updated = 0
			}
			updated = math.Round(updated*10000) / 10000
			l.data.BalanceINR = &updated
		}
	}

	entry := usageHistoryEntry{
		Timestamp:         now,
		Provider:          truncateUTF8(provider, 32),
		Model:             truncateUTF8(model, 128),
		Event:             truncateUTF8(rec.Event, 48),
		TaskID:            truncateUTF8(rec.TaskID, 64),
		RequestID:         truncateUTF8(rec.RequestID, 64),
		InputTokens:       rec.InputTokens,
		CachedInputTokens: rec.CachedInputTokens,
		OutputTokens:      rec.OutputTokens,
		ReasoningTokens:   rec.ReasoningTokens,
		CostINR:           cost,
		LatencyMS:         rec.LatencyMS,
		Outcome:           truncateUTF8(rec.Outcome, 32),
	}
	l.data.History = append([]usageHistoryEntry{entry}, l.data.History...)
	if len(l.data.History) > maxUsageHistoryEntries {
		l.data.History = l.data.History[:maxUsageHistoryEntries]
	}
	l.saveLocked()
}

func (l *costLedger) Snapshot() costSnapshot {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.rollDayLocked(time.Now())

	providers := make(map[string]providerUsageTotals, len(l.data.Providers))
	for k, v := range l.data.Providers {
		providers[k] = v
	}
	models := make(map[string]providerUsageTotals, len(l.data.Models))
	for k, v := range l.data.Models {
		models[k] = v
	}
	history := make([]usageHistoryEntry, len(l.data.History))
	copy(history, l.data.History)

	var balance *float64
	if l.data.BalanceINR != nil {
		b := *l.data.BalanceINR
		balance = &b
	}
	var balUpdated *time.Time
	if l.data.BalanceUpdatedAt != nil {
		t := *l.data.BalanceUpdatedAt
		balUpdated = &t
	}
	return costSnapshot{
		DailyDate:        l.data.DailyDate,
		DailySpentINR:    l.data.DailySpentINR,
		DailyBudgetINR:   l.dailyBudgetINR,
		TaskBudgetINR:    l.taskBudgetINR,
		CreditsExhausted: l.data.CreditsExhausted,
		BalanceINR:       balance,
		BalanceUpdatedAt: balUpdated,
		Providers:        providers,
		Models:           models,
		History:          history,
	}
}
