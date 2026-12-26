package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type choiceQuestion struct {
	Type         string            `json:"type"`
	Instructions string            `json:"instructions"`
	Criteria     map[string]string `json:"criteria"`
}
type decisionRequest struct {
	Model     string                    `json:"model"`
	State     string                    `json:"state"`
	Questions map[string]choiceQuestion `json:"questions"`
}
type choiceAnswer struct {
	Type          string             `json:"type"`
	Choice        string             `json:"choice"`
	Probabilities map[string]float64 `json:"probabilities"`
	Confidence    float64            `json:"confidence"`
}
type decisionResponse struct {
	Answers map[string]choiceAnswer `json:"answers"`
	Usage   struct {
		Input  int     `json:"input_tokens"`
		Output int     `json:"output_tokens"`
		Cost   float64 `json:"cost"`
	} `json:"usage"`
	INR float64 `json:"-"`
}
type decisionsClient struct {
	cfg  visualAIConfig
	http *http.Client
}

var errInvalidDecision = errors.New("untrusted decision response")
var errUncertain = errors.New("decision confidence below threshold")

// Text state only. Images require a separately verified gateway contract.
func (c decisionsClient) choose(ctx context.Context, q decisionRequest) (decisionResponse, error) {
	var d decisionResponse
	if q.Model != c.cfg.decisionsModel || strings.TrimSpace(q.State) == "" || len(q.State) > 16000 || len(q.Questions) == 0 || len(q.Questions) > 8 {
		return d, errInvalidDecision
	}
	for name, item := range q.Questions {
		if name == "" || item.Type != "choice" || item.Instructions == "" || len(item.Criteria) < 2 || len(item.Criteria) > 32 {
			return d, errInvalidDecision
		}
		for k, v := range item.Criteria {
			if k == "" || v == "" {
				return d, errInvalidDecision
			}
		}
	}
	data, err := json.Marshal(q)
	if err != nil {
		return d, err
	}
	req, err := http.NewRequestWithContext(ctx, "POST", c.cfg.baseURL+"/decisions", bytes.NewReader(data))
	if err != nil {
		return d, err
	}
	req.Header.Set("Authorization", "Bearer "+c.cfg.apiKey)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return d, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 402 {
		return d, errVisualCreditsExhausted
	}
	if resp.StatusCode != 200 {
		return d, &providerError{status: resp.StatusCode, stage: "decisions"}
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 65537))
	if err != nil || len(raw) > 65536 || json.Unmarshal(raw, &d) != nil || d.Usage.Input <= 0 || d.Usage.Output < 0 || d.Usage.Cost < 0 {
		return decisionResponse{}, errInvalidDecision
	}
	d.INR = d.Usage.Cost * c.cfg.usdINR
	if price, e := strconv.ParseFloat(resp.Header.Get("X-AICredits-Cost-INR"), 64); e == nil && price >= 0 && !math.IsInf(price, 0) {
		d.INR = price
	}
	if len(d.Answers) != len(q.Questions) {
		return d, errInvalidDecision
	}
	for name, item := range q.Questions {
		a := d.Answers[name]
		if a.Type != "choice" || item.Criteria[a.Choice] == "" || a.Confidence < 0 || a.Confidence > 1 || len(a.Probabilities) != len(item.Criteria) {
			return d, errInvalidDecision
		}
		sum := 0.
		for k, p := range a.Probabilities {
			if item.Criteria[k] == "" || p < 0 || p > 1 || p > a.Probabilities[a.Choice] {
				return d, errInvalidDecision
			}
			sum += p
		}
		if math.Abs(sum-1) > .02 {
			return d, errInvalidDecision
		}
		if a.Confidence < c.cfg.decisionThreshold {
			return d, errUncertain
		}
	}
	return d, nil
}

func (b *bridge) decide(ctx context.Context, t *visualTask, budget *visualTokenBudget, run *visualTaskRun, state string, questions map[string]choiceQuestion) (map[string]choiceAnswer, error) {
	cfg := b.visualAICfg
	if !cfg.decisionsEnabled || !cfg.terraEnabled() {
		t.metrics(func(m *hybridMetrics) { m.DecisionReason = "Decisions disabled or AICredits unavailable" })
		return nil, errUncertain
	}
	if err := t.waitIfPaused(ctx); err != nil {
		return nil, err
	}
	status := t.snapshot()
	if b.costLedger != nil {
		if err := b.costLedger.CanSpendVisual(status.EstimatedCostINR); err != nil {
			return nil, err
		}
	}
	q := decisionRequest{cfg.decisionsModel, state, questions}
	raw, _ := json.Marshal(q)
	estimate := estimateByteTokens(len(raw))
	if err := budget.reserve(estimate, 0); err != nil {
		return nil, err
	}
	t.metrics(func(m *hybridMetrics) { m.DecisionRequests++; m.DecisionReason = "interpretation requested" })
	t.setProvider("decisions", time.Now())
	started := time.Now()
	d, err := (decisionsClient{cfg, &http.Client{Timeout: cfg.requestTimeout}}).choose(ctx, q)
	latencyMS := time.Since(started).Milliseconds()
	rec := usageRecord{TaskID: status.TaskID, Provider: "decisions", Model: q.Model, Event: "decision", InputTokens: d.Usage.Input, OutputTokens: d.Usage.Output, CostINR: d.INR, LatencyMS: latencyMS, Outcome: "ok"}
	if err != nil {
		rec.Outcome = "failed"
	}
	if b.costLedger != nil {
		b.costLedger.RecordUsage(rec)
	}
	if b.logger != nil {
		okVal := err == nil
		errDetail := ""
		errCode := ""
		if err != nil {
			errCode = "decision_failed"
			errDetail = truncateUTF8(redactSensitiveText(err.Error()), 160)
		}
		_ = b.logger.write(logRecord{
			Level:               "info",
			Event:               "browser_decision_attempt",
			DeviceID:            t.deviceID,
			TaskID:              status.TaskID,
			OK:                  &okVal,
			Provider:            "decisions",
			Model:               q.Model,
			PromptTokens:        d.Usage.Input,
			CandidateTokens:     d.Usage.Output,
			TotalTokens:         d.Usage.Input + d.Usage.Output,
			LatencyMS:           latencyMS,
			ProviderErrorCode:   errCode,
			ProviderErrorDetail: errDetail,
		})
		outText := fmt.Sprintf("answers=%d", len(d.Answers))
		if err != nil {
			outText = errDetail
		} else {
			for k, ans := range d.Answers {
				outText = fmt.Sprintf("%s=%s (%.2f)", k, ans.Choice, ans.Confidence)
				break
			}
		}
		b.inspector.recordAICall(status.TaskID, inspectorAICall{
			Provider:         "decisions",
			Model:            q.Model,
			Tier:             "L2",
			LatencyMS:        latencyMS,
			PromptTokens:     d.Usage.Input,
			CandidateTokens:  d.Usage.Output,
			TotalTokens:      d.Usage.Input + d.Usage.Output,
			EstimatedCostINR: d.INR,
			InputSummary:     truncateUTF8(q.State, 180),
			OutputSummary:    outText,
			ParseOutcome:     func() string { if err != nil { return "decision_failed" }; return "ok" }(),
			FallbackReason:   errCode,
			Wasted:           err != nil,
		})
	}
	t.addCostINR(d.INR, time.Now())
	usage := tokenUsage{PromptTokens: d.Usage.Input, CandidateTokens: d.Usage.Output, TotalTokens: d.Usage.Input + d.Usage.Output}
	run.usage.PromptTokens += usage.PromptTokens
	run.usage.CandidateTokens += usage.CandidateTokens
	run.usage.TotalTokens += usage.TotalTokens
	budget.reconcile(estimate, usage)
	if e := budget.exceeded(); e != nil {
		return nil, e
	}
	if len(d.Answers) > 0 {
		confidence := 1.
		for _, a := range d.Answers {
			confidence = min(confidence, a.Confidence)
		}
		t.metrics(func(m *hybridMetrics) { m.Confidence = confidence })
	}
	if err != nil {
		return nil, err
	}
	return d.Answers, nil
}
