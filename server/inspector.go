package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	maxInspectorCompleted = 200
	maxInspectorSteps     = 80
	maxInspectorAICalls   = 60
)

type inspectorStep struct {
	Label           string    `json:"label"`
	Operation       string    `json:"operation"`
	OK              bool      `json:"ok"`
	DurationMS      int64     `json:"duration_ms"`
	NetworkMS       int64     `json:"network_ms,omitempty"`
	DomMS           int64     `json:"dom_ms,omitempty"`
	PageWaitMS      int64     `json:"page_wait_ms,omitempty"`
	VerifyMS        int64     `json:"verify_ms,omitempty"`
	RouteReason     string    `json:"route_reason,omitempty"`
	FallbackReason  string    `json:"fallback_reason,omitempty"`
	ExpectedOutcome string    `json:"expected_outcome,omitempty"`
	ObservedOutcome string    `json:"observed_outcome,omitempty"`
	Repeated        bool      `json:"repeated,omitempty"`
	Timestamp       time.Time `json:"timestamp"`
}

type inspectorAICall struct {
	Provider         string    `json:"provider"`
	Model            string    `json:"model"`
	Tier             string    `json:"tier,omitempty"`
	LatencyMS        int64     `json:"latency_ms"`
	PromptTokens     int       `json:"prompt_tokens"`
	CandidateTokens  int       `json:"candidate_tokens"`
	TotalTokens      int       `json:"total_tokens"`
	EstimatedCostINR float64   `json:"estimated_cost_inr,omitempty"`
	InputSummary     string    `json:"input_summary,omitempty"`
	OutputSummary    string    `json:"output_summary,omitempty"`
	ParseOutcome     string    `json:"parse_outcome,omitempty"`
	FallbackReason   string    `json:"fallback_reason,omitempty"`
	Wasted           bool      `json:"wasted,omitempty"`
	Timestamp        time.Time `json:"timestamp"`
}

type inspectorTaskTrace struct {
	TaskID           string            `json:"task_id"`
	DeviceID         string            `json:"device_id,omitempty"`
	Version          string            `json:"version"`
	Objective        string            `json:"objective"`
	Status           string            `json:"status"` // completed | partially_completed | failed | cancelled | running
	RoutingDecision  string            `json:"routing_decision,omitempty"`
	EscalationTier   string            `json:"escalation_tier,omitempty"`
	ExecutionBackend string            `json:"execution_backend,omitempty"`
	FallbackReasons  []string          `json:"fallback_reasons,omitempty"`
	StartedAt        time.Time         `json:"started_at"`
	FinishedAt       time.Time         `json:"finished_at,omitempty"`
	DurationMS       int64             `json:"duration_ms"`
	TotalNetworkMS   int64             `json:"total_network_ms"`
	TotalOperationMS int64             `json:"total_operation_ms"`
	TotalAIMS        int64             `json:"total_ai_ms"`
	TotalAICalls     int               `json:"total_ai_calls"`
	PromptTokens     int               `json:"prompt_tokens"`
	CandidateTokens  int               `json:"candidate_tokens"`
	TotalTokens      int               `json:"total_tokens"`
	WastedTokens     int               `json:"wasted_tokens"`
	EstimatedCostINR float64           `json:"estimated_cost_inr"`
	RepeatedActions  int               `json:"repeated_actions"`
	Steps            []inspectorStep   `json:"steps"`
	AICalls          []inspectorAICall `json:"ai_calls"`
	Summary          string            `json:"summary,omitempty"`
}

type versionPerfSummary struct {
	Version            string  `json:"version"`
	Tasks              int     `json:"tasks"`
	SuccessRatePct     float64 `json:"success_rate_pct"`
	AvgDurationMS      float64 `json:"avg_duration_ms"`
	P50DurationMS      float64 `json:"p50_duration_ms"`
	AvgAICalls         float64 `json:"avg_ai_calls"`
	AvgTokens          float64 `json:"avg_tokens"`
	WastedTokenPct     float64 `json:"wasted_token_pct"`
	RepeatedActionRate float64 `json:"repeated_action_rate"`
	AvgCostINR         float64 `json:"avg_cost_inr"`
}

type versionComparisonReport struct {
	VersionA            versionPerfSummary `json:"version_a"`
	VersionB            versionPerfSummary `json:"version_b"`
	DeltaDurationMS     float64            `json:"delta_duration_ms"`
	DeltaTokens         float64            `json:"delta_tokens"`
	DeltaAICalls        float64            `json:"delta_ai_calls"`
	DeltaSuccessRatePct float64            `json:"delta_success_rate_pct"`
	DeltaCostINR        float64            `json:"delta_cost_inr"`
	GeneratedAt         time.Time          `json:"generated_at"`
}

var (
	inspBearerRe   = regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._\-+/=]{8,}`)
	inspApiKeyRe   = regexp.MustCompile(`\b(?:AIza[0-9A-Za-z\-_]{20,}|sk-[0-9A-Za-z\-_]{16,}|gh[pousr]_[0-9A-Za-z]{20,})\b`)
	inspPasswordRe = regexp.MustCompile(`(?i)(password|passcode|api[_-]?key|secret|token)\s*[:=]\s*["']?[^\s"',;]{3,}["']?`)
	inspEmailRe    = regexp.MustCompile(`[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}`)
	inspHexTokenRe = regexp.MustCompile(`\b[0-9a-fA-F]{32,}\b`)
	inspCardRe     = regexp.MustCompile(`\b(?:\d[ -]?){13,19}\b`)
)

func sanitizeInspectorText(s string, maxLen int) string {
	out := strings.TrimSpace(s)
	if out == "" {
		return ""
	}
	out = inspBearerRe.ReplaceAllString(out, "Bearer [redacted]")
	out = inspApiKeyRe.ReplaceAllString(out, "[redacted_key]")
	out = inspPasswordRe.ReplaceAllString(out, "$1=[redacted]")
	out = inspEmailRe.ReplaceAllString(out, "[email]")
	out = inspHexTokenRe.ReplaceAllString(out, "[token]")
	out = inspCardRe.ReplaceAllString(out, "[redacted_number]")
	out = strings.Join(strings.Fields(out), " ")
	if maxLen > 0 {
		out = truncateUTF8(out, maxLen)
	}
	return out
}

func detectServerVersion() string {
	if v := strings.TrimSpace(os.Getenv("EXPERIENCEAI_VERSION")); v != "" {
		return truncateUTF8(v, 24)
	}
	if data, err := os.ReadFile("/var/lib/experienceai-deploy/commit"); err == nil {
		sha := strings.TrimSpace(string(data))
		if len(sha) > 8 {
			sha = sha[:8]
		}
		if sha != "" {
			return sha
		}
	}
	return "dev"
}

type agentInspectorStore struct {
	mu        sync.RWMutex
	version   string
	path      string
	active    map[string]*inspectorTaskTrace
	completed []inspectorTaskTrace
}

func newAgentInspectorStore(persistPath string) *agentInspectorStore {
	s := &agentInspectorStore{
		version: detectServerVersion(),
		path:    strings.TrimSpace(persistPath),
		active:  make(map[string]*inspectorTaskTrace),
	}
	s.loadHistory()
	return s
}

func (s *agentInspectorStore) loadHistory() {
	if s.path == "" {
		return
	}
	f, err := os.Open(s.path)
	if err != nil {
		return
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 64*1024), 1024*1024)
	var loaded []inspectorTaskTrace
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var t inspectorTaskTrace
		if json.Unmarshal([]byte(line), &t) == nil && t.TaskID != "" {
			loaded = append(loaded, t)
		}
	}
	if len(loaded) > maxInspectorCompleted {
		loaded = loaded[len(loaded)-maxInspectorCompleted:]
	}
	s.completed = loaded
}

func (s *agentInspectorStore) appendPersist(t inspectorTaskTrace) {
	if s.path == "" {
		return
	}
	if dir := filepath.Dir(s.path); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o750)
	}
	f, err := os.OpenFile(s.path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o640)
	if err != nil {
		return
	}
	defer f.Close()
	if b, err := json.Marshal(t); err == nil {
		b = append(b, '\n')
		_, _ = f.Write(b)
	}
}

func (s *agentInspectorStore) beginTask(taskID, deviceID, objective, routingDecision, tier, backend string) {
	if s == nil || taskID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.active[taskID] = &inspectorTaskTrace{
		TaskID:           taskID,
		DeviceID:         deviceID,
		Version:          s.version,
		Objective:        sanitizeInspectorText(objective, 240),
		Status:           "running",
		RoutingDecision:  sanitizeInspectorText(routingDecision, 120),
		EscalationTier:   tier,
		ExecutionBackend: backend,
		StartedAt:        time.Now().UTC(),
		Steps:            []inspectorStep{},
		AICalls:          []inspectorAICall{},
	}
}

func (s *agentInspectorStore) recordStep(taskID string, step inspectorStep) {
	if s == nil || taskID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.active[taskID]
	if t == nil || len(t.Steps) >= maxInspectorSteps {
		return
	}
	if step.Timestamp.IsZero() {
		step.Timestamp = time.Now().UTC()
	}
	step.Label = sanitizeInspectorText(step.Label, 120)
	step.ObservedOutcome = sanitizeInspectorText(step.ObservedOutcome, 180)
	step.ExpectedOutcome = sanitizeInspectorText(step.ExpectedOutcome, 120)
	step.FallbackReason = sanitizeInspectorText(step.FallbackReason, 80)

	// Detect repeated actions (same operation + label + observed outcome as any prior step).
	key := strings.ToLower(step.Operation + "|" + step.Label + "|" + step.ExpectedOutcome)
	for _, prev := range t.Steps {
		prevKey := strings.ToLower(prev.Operation + "|" + prev.Label + "|" + prev.ExpectedOutcome)
		if prevKey == key && (prev.ObservedOutcome == step.ObservedOutcome || !prev.OK) {
			step.Repeated = true
			t.RepeatedActions++
			break
		}
	}
	if step.FallbackReason != "" && !containsStr(t.FallbackReasons, step.FallbackReason) {
		t.FallbackReasons = append(t.FallbackReasons, step.FallbackReason)
	}
	t.Steps = append(t.Steps, step)
}

func (s *agentInspectorStore) recordAICall(taskID string, call inspectorAICall) {
	if s == nil || taskID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t := s.active[taskID]
	if t == nil || len(t.AICalls) >= maxInspectorAICalls {
		return
	}
	if call.Timestamp.IsZero() {
		call.Timestamp = time.Now().UTC()
	}
	call.InputSummary = sanitizeInspectorText(call.InputSummary, 240)
	call.OutputSummary = sanitizeInspectorText(call.OutputSummary, 240)
	call.FallbackReason = sanitizeInspectorText(call.FallbackReason, 80)
	if !call.Wasted && ((call.ParseOutcome != "" && call.ParseOutcome != "ok") || call.FallbackReason != "") {
		call.Wasted = true
	}
	if call.FallbackReason != "" && !containsStr(t.FallbackReasons, call.FallbackReason) {
		t.FallbackReasons = append(t.FallbackReasons, call.FallbackReason)
	}
	t.AICalls = append(t.AICalls, call)
}

func (s *agentInspectorStore) finishTask(taskID, status, summary string) *inspectorTaskTrace {
	if s == nil || taskID == "" {
		return nil
	}
	s.mu.Lock()
	t := s.active[taskID]
	if t == nil {
		s.mu.Unlock()
		return nil
	}
	delete(s.active, taskID)
	t.Status = status
	t.Summary = sanitizeInspectorText(summary, 320)
	t.FinishedAt = time.Now().UTC()
	t.DurationMS = t.FinishedAt.Sub(t.StartedAt).Milliseconds()
	if t.DurationMS < 0 {
		t.DurationMS = 0
	}

	t.TotalNetworkMS = 0
	t.TotalOperationMS = 0
	for _, st := range t.Steps {
		t.TotalNetworkMS += st.NetworkMS
		t.TotalOperationMS += st.DurationMS
	}
	t.TotalAIMS = 0
	t.TotalAICalls = len(t.AICalls)
	t.PromptTokens = 0
	t.CandidateTokens = 0
	t.TotalTokens = 0
	t.WastedTokens = 0
	t.EstimatedCostINR = 0
	for _, c := range t.AICalls {
		t.TotalAIMS += c.LatencyMS
		t.PromptTokens += c.PromptTokens
		t.CandidateTokens += c.CandidateTokens
		t.TotalTokens += c.TotalTokens
		if c.Wasted {
			t.WastedTokens += c.TotalTokens
		}
		t.EstimatedCostINR += c.EstimatedCostINR
	}

	cp := *t
	cp.Steps = append([]inspectorStep(nil), t.Steps...)
	cp.AICalls = append([]inspectorAICall(nil), t.AICalls...)
	cp.FallbackReasons = append([]string(nil), t.FallbackReasons...)

	s.completed = append(s.completed, cp)
	if len(s.completed) > maxInspectorCompleted {
		s.completed = s.completed[len(s.completed)-maxInspectorCompleted:]
	}
	s.mu.Unlock()

	s.appendPersist(cp)
	return &cp
}

func (s *agentInspectorStore) list(version string, limit int) []inspectorTaskTrace {
	if s == nil {
		return nil
	}
	if limit <= 0 || limit > maxInspectorCompleted {
		limit = 50
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]inspectorTaskTrace, 0, min(limit, len(s.completed)))
	for i := len(s.completed) - 1; i >= 0 && len(out) < limit; i-- {
		t := s.completed[i]
		if version != "" && !strings.EqualFold(t.Version, version) {
			continue
		}
		out = append(out, t)
	}
	return out
}

func (s *agentInspectorStore) get(taskID string) (*inspectorTaskTrace, bool) {
	if s == nil || taskID == "" {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if act := s.active[taskID]; act != nil {
		cp := *act
		return &cp, true
	}
	for i := len(s.completed) - 1; i >= 0; i-- {
		if s.completed[i].TaskID == taskID {
			cp := s.completed[i]
			return &cp, true
		}
	}
	return nil, false
}

func summarizeVersionTraces(version string, traces []inspectorTaskTrace) versionPerfSummary {
	res := versionPerfSummary{Version: version, Tasks: len(traces)}
	if len(traces) == 0 {
		return res
	}
	durations := make([]int64, 0, len(traces))
	var sumDur, sumAI, sumTok, sumWasted, sumRep int64
	var sumCost float64
	var okCount int
	for _, t := range traces {
		durations = append(durations, t.DurationMS)
		sumDur += t.DurationMS
		sumAI += int64(t.TotalAICalls)
		sumTok += int64(t.TotalTokens)
		sumWasted += int64(t.WastedTokens)
		if t.RepeatedActions > 0 {
			sumRep++
		}
		sumCost += t.EstimatedCostINR
		if t.Status == "completed" {
			okCount++
		}
	}
	sort.Slice(durations, func(i, j int) bool { return durations[i] < durations[j] })
	n := float64(len(traces))
	res.SuccessRatePct = math.Round((float64(okCount)/n)*1000) / 10
	res.AvgDurationMS = math.Round((float64(sumDur)/n)*10) / 10
	res.P50DurationMS = float64(durations[len(durations)/2])
	res.AvgAICalls = math.Round((float64(sumAI)/n)*100) / 100
	res.AvgTokens = math.Round((float64(sumTok)/n)*10) / 10
	if sumTok > 0 {
		res.WastedTokenPct = math.Round((float64(sumWasted)/float64(sumTok))*1000) / 10
	}
	res.RepeatedActionRate = math.Round((float64(sumRep)/n)*1000) / 10
	res.AvgCostINR = math.Round((sumCost/n)*10000) / 10000
	return res
}

func (s *agentInspectorStore) compareVersions(verA, verB string) versionComparisonReport {
	s.mu.RLock()
	byVer := make(map[string][]inspectorTaskTrace)
	var order []string
	for _, t := range s.completed {
		if _, exists := byVer[t.Version]; !exists {
			order = append(order, t.Version)
		}
		byVer[t.Version] = append(byVer[t.Version], t)
	}
	s.mu.RUnlock()

	if verA == "" && verB == "" {
		if len(order) >= 2 {
			verA = order[len(order)-2]
			verB = order[len(order)-1]
		} else if len(order) == 1 {
			verA = order[0]
			verB = order[0]
		} else {
			verA = s.version
			verB = s.version
		}
	} else if verB == "" {
		verB = s.version
	}

	sumA := summarizeVersionTraces(verA, byVer[verA])
	sumB := summarizeVersionTraces(verB, byVer[verB])
	return versionComparisonReport{
		VersionA:            sumA,
		VersionB:            sumB,
		DeltaDurationMS:     math.Round((sumB.AvgDurationMS-sumA.AvgDurationMS)*10) / 10,
		DeltaTokens:         math.Round((sumB.AvgTokens-sumA.AvgTokens)*10) / 10,
		DeltaAICalls:        math.Round((sumB.AvgAICalls-sumA.AvgAICalls)*100) / 100,
		DeltaSuccessRatePct: math.Round((sumB.SuccessRatePct-sumA.SuccessRatePct)*10) / 10,
		DeltaCostINR:        math.Round((sumB.AvgCostINR-sumA.AvgCostINR)*10000) / 10000,
		GeneratedAt:         time.Now().UTC(),
	}
}

func friendlyStepLabel(op, routeReason string) string {
	switch op {
	case "list_tabs", "switch_tab":
		return "Resolve browser tab"
	case "navigate", "open_tab":
		return "Navigate page"
	case "observe", "find_controls", "find_elements":
		return "Observe page"
	case "search":
		return "Search title"
	case "click_element":
		if strings.Contains(routeReason, "play") {
			return "Start playback"
		}
		return "Select result"
	case "check_playback":
		return "Verify playback"
	case "play_media":
		return "Start playback"
	case "insert_text":
		return "Insert text"
	case "wait_for_condition":
		return "Wait for state"
	case "capture_tab":
		return "Capture tab frame"
	case "capture_region":
		return "Capture region"
	case "awareness_snapshot":
		return "Read awareness"
	case "read_content", "read_article", "read_title", "read_headings", "read_links":
		return "Read page content"
	case "extract_structured":
		return "Extract structured data"
	case "go_back":
		return "Go back"
	case "go_forward":
		return "Go forward"
	case "intent_routing":
		return "Intent routing"
	default:
		if op == "" {
			return "Step"
		}
		return strings.ReplaceAll(op, "_", " ")
	}
}

func statusDotFor(status string) string {
	switch status {
	case "completed":
		return "🟢"
	case "partially_completed", "running":
		return "🟡"
	default:
		return "🔴"
	}
}

func renderInspectorMarkdown(t inspectorTaskTrace) string {
	var sb strings.Builder
	sb.WriteString(fmt.Sprintf("## %s %s\n\n", statusDotFor(t.Status), sanitizeInspectorText(t.Objective, 240)))
	sb.WriteString("```text\n")
	sb.WriteString(fmt.Sprintf("Task ID        %s\n", t.TaskID))
	sb.WriteString(fmt.Sprintf("Version        %s\n", t.Version))
	sb.WriteString(fmt.Sprintf("Status         %s\n", t.Status))
	sb.WriteString(fmt.Sprintf("Routing        %s (tier=%s, backend=%s)\n", t.RoutingDecision, firstNonEmpty(t.EscalationTier, "-"), firstNonEmpty(t.ExecutionBackend, "-")))
	sb.WriteString(fmt.Sprintf("Duration       %.2fs (%dms | net %dms | AI %dms)\n", float64(t.DurationMS)/1000.0, t.DurationMS, t.TotalNetworkMS, t.TotalAIMS))
	sb.WriteString(fmt.Sprintf("AI calls       %d\n", t.TotalAICalls))
	sb.WriteString(fmt.Sprintf("Tokens         %d (prompt %d, output %d, wasted %d)\n", t.TotalTokens, t.PromptTokens, t.CandidateTokens, t.WastedTokens))
	sb.WriteString(fmt.Sprintf("Cost (est)     ₹%.4f\n", t.EstimatedCostINR))
	sb.WriteString(fmt.Sprintf("Repeated ops   %d\n", t.RepeatedActions))
	if len(t.FallbackReasons) > 0 {
		sb.WriteString(fmt.Sprintf("Fallbacks      %s\n", strings.Join(t.FallbackReasons, ", ")))
	}
	sb.WriteString("\n")
	for _, st := range t.Steps {
		mark := "✓"
		if !st.OK {
			mark = "✗"
		}
		flags := ""
		if st.Repeated {
			flags += " [REPEATED]"
		}
		if st.FallbackReason != "" {
			flags += " [fallback:" + st.FallbackReason + "]"
		}
		netNote := ""
		if st.NetworkMS > 0 {
			netNote = fmt.Sprintf(" (net %dms)", st.NetworkMS)
		}
		sb.WriteString(fmt.Sprintf("  %s %-24s %5dms%s%s\n", mark, st.Label, st.DurationMS, netNote, flags))
	}
	sb.WriteString("```\n\n")

	if len(t.Steps) > 0 {
		sb.WriteString("### Steps: Expected vs Observed\n\n")
		sb.WriteString("| # | Step | OK | Latency | Net | Expected | Observed | Flags |\n")
		sb.WriteString("|---:|---|---:|---:|---:|---|---|---|\n")
		for i, st := range t.Steps {
			okTxt := "✓"
			if !st.OK {
				okTxt = "✗"
			}
			var fl []string
			if st.Repeated {
				fl = append(fl, "repeated")
			}
			if st.FallbackReason != "" {
				fl = append(fl, "fallback:"+st.FallbackReason)
			}
			if st.RouteReason != "" {
				fl = append(fl, st.RouteReason)
			}
			sb.WriteString(fmt.Sprintf("| %d | %s | %s | %dms | %dms | %s | %s | %s |\n",
				i+1, mdCell(st.Label), okTxt, st.DurationMS, st.NetworkMS,
				mdCell(st.ExpectedOutcome), mdCell(st.ObservedOutcome), mdCell(strings.Join(fl, ", "))))
		}
		sb.WriteString("\n")
	}

	if len(t.AICalls) > 0 {
		sb.WriteString("### AI Calls\n\n")
		sb.WriteString("| # | Provider / Model | Latency | Tokens (in/out/tot) | Cost | Wasted | Input | Output | Outcome |\n")
		sb.WriteString("|---:|---|---:|---|---:|---:|---|---|---|\n")
		for i, c := range t.AICalls {
			w := "no"
			if c.Wasted {
				w = "YES"
			}
			sb.WriteString(fmt.Sprintf("| %d | %s / %s | %dms | %d/%d/%d | ₹%.4f | %s | %s | %s | %s |\n",
				i+1, mdCell(c.Provider), mdCell(c.Model), c.LatencyMS,
				c.PromptTokens, c.CandidateTokens, c.TotalTokens, c.EstimatedCostINR, w,
				mdCell(c.InputSummary), mdCell(c.OutputSummary), mdCell(firstNonEmpty(c.FallbackReason, c.ParseOutcome))))
		}
		sb.WriteString("\n")
	}
	return sb.String()
}

func renderVersionComparisonMarkdown(cmp versionComparisonReport) string {
	var sb strings.Builder
	sb.WriteString("# Version Performance Comparison\n\n")
	sb.WriteString("| Metric | " + mdCell(cmp.VersionA.Version) + " | " + mdCell(cmp.VersionB.Version) + " | Delta (B − A) |\n")
	sb.WriteString("|---|---:|---:|---:|\n")
	sb.WriteString(fmt.Sprintf("| Tasks | %d | %d | %+d |\n", cmp.VersionA.Tasks, cmp.VersionB.Tasks, cmp.VersionB.Tasks-cmp.VersionA.Tasks))
	sb.WriteString(fmt.Sprintf("| Success rate | %.1f%% | %.1f%% | %+.1f%% |\n", cmp.VersionA.SuccessRatePct, cmp.VersionB.SuccessRatePct, cmp.DeltaSuccessRatePct))
	sb.WriteString(fmt.Sprintf("| Avg duration | %.0fms | %.0fms | %+.0fms |\n", cmp.VersionA.AvgDurationMS, cmp.VersionB.AvgDurationMS, cmp.DeltaDurationMS))
	sb.WriteString(fmt.Sprintf("| P50 duration | %.0fms | %.0fms | %+.0fms |\n", cmp.VersionA.P50DurationMS, cmp.VersionB.P50DurationMS, cmp.VersionB.P50DurationMS-cmp.VersionA.P50DurationMS))
	sb.WriteString(fmt.Sprintf("| Avg AI calls | %.2f | %.2f | %+.2f |\n", cmp.VersionA.AvgAICalls, cmp.VersionB.AvgAICalls, cmp.DeltaAICalls))
	sb.WriteString(fmt.Sprintf("| Avg tokens | %.0f | %.0f | %+.0f |\n", cmp.VersionA.AvgTokens, cmp.VersionB.AvgTokens, cmp.DeltaTokens))
	sb.WriteString(fmt.Sprintf("| Wasted token %% | %.1f%% | %.1f%% | %+.1f%% |\n", cmp.VersionA.WastedTokenPct, cmp.VersionB.WastedTokenPct, cmp.VersionB.WastedTokenPct-cmp.VersionA.WastedTokenPct))
	sb.WriteString(fmt.Sprintf("| Repeated action %% | %.1f%% | %.1f%% | %+.1f%% |\n", cmp.VersionA.RepeatedActionRate, cmp.VersionB.RepeatedActionRate, cmp.VersionB.RepeatedActionRate-cmp.VersionA.RepeatedActionRate))
	sb.WriteString(fmt.Sprintf("| Avg cost | ₹%.4f | ₹%.4f | ₹%+.4f |\n", cmp.VersionA.AvgCostINR, cmp.VersionB.AvgCostINR, cmp.DeltaCostINR))
	return sb.String()
}

func mdCell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", "")
	if s == "" {
		return "—"
	}
	return s
}

func writeInspectorJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (b *bridge) inspectorListTasks(w http.ResponseWriter, r *http.Request) {
	if !b.authorizedAPIOrDashboard(w, r) {
		return
	}
	ver := strings.TrimSpace(r.URL.Query().Get("version"))
	limit := 50
	if raw := r.URL.Query().Get("limit"); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	writeInspectorJSON(w, http.StatusOK, map[string]any{
		"version": b.inspector.version,
		"tasks":   b.inspector.list(ver, limit),
	})
}

func (b *bridge) inspectorGetTask(w http.ResponseWriter, r *http.Request) {
	if !b.authorizedAPIOrDashboard(w, r) {
		return
	}
	taskID := r.PathValue("taskID")
	t, ok := b.inspector.get(taskID)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "inspector trace not found")
		return
	}
	writeInspectorJSON(w, http.StatusOK, t)
}

func (b *bridge) inspectorExportMarkdown(w http.ResponseWriter, r *http.Request) {
	if !b.authorizedAPIOrDashboard(w, r) {
		return
	}
	taskID := r.PathValue("taskID")
	t, ok := b.inspector.get(taskID)
	if !ok {
		writeAPIError(w, http.StatusNotFound, "inspector trace not found")
		return
	}
	md := "# ExperienceAI Agent Inspector Export\n\n" + renderInspectorMarkdown(*t)
	w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="inspector-`+sanitizeInspectorText(taskID, 32)+`.md"`)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(md))
}

func (b *bridge) inspectorCompare(w http.ResponseWriter, r *http.Request) {
	if !b.authorizedAPIOrDashboard(w, r) {
		return
	}
	cmp := b.inspector.compareVersions(
		strings.TrimSpace(r.URL.Query().Get("a")),
		strings.TrimSpace(r.URL.Query().Get("b")),
	)
	if strings.EqualFold(r.URL.Query().Get("format"), "md") {
		w.Header().Set("Content-Type", "text/markdown; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(renderVersionComparisonMarkdown(cmp)))
		return
	}
	writeInspectorJSON(w, http.StatusOK, cmp)
}
