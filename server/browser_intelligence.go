package main

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

type browserScrollInfo struct {
	AtTop                bool `json:"atTop"`
	AtBottom             bool `json:"atBottom"`
	ScrollY              int  `json:"scrollY"`
	MaxScrollY           int  `json:"maxScrollY"`
	ScrollableContainers int  `json:"scrollableContainers"`
}

type browserStructuredItem struct {
	Kind  string `json:"kind"`
	Title string `json:"title"`
	Value string `json:"value,omitempty"`
	Meta  string `json:"meta,omitempty"`
	URL   string `json:"url,omitempty"`
}

type browserStructuredData struct {
	Items          []browserStructuredItem `json:"items,omitempty"`
	ProfileMetrics map[string]string       `json:"profileMetrics,omitempty"`
	Pagination     []string                `json:"pagination,omitempty"`
	Metadata       map[string]string       `json:"metadata,omitempty"`
}

type tabResearchState struct {
	TabID        int      `json:"tab_id"`
	URL          string   `json:"url,omitempty"`
	Title        string   `json:"title,omitempty"`
	Purpose      string   `json:"purpose,omitempty"`
	Source       string   `json:"source,omitempty"`
	AgentCreated bool     `json:"agent_created,omitempty"`
	LastHash     string   `json:"last_hash,omitempty"`
	Findings     []string `json:"findings,omitempty"`
}

type browserTaskSummary struct {
	SiriSummary          string   `json:"siri_summary"`
	DetailedReply        string   `json:"detailed_reply"`
	Findings             []string `json:"findings,omitempty"`
	Sources              []string `json:"sources,omitempty"`
	CompletedMilestones  []string `json:"completed_milestones,omitempty"`
	IncompleteMilestones []string `json:"incomplete_milestones,omitempty"`
	Confidence           string   `json:"confidence"`
}

type browserTaskTelemetry struct {
	TotalElapsedMS                int64   `json:"total_elapsed_ms"`
	NativeLatencyMS               int64   `json:"native_latency_ms"`
	AIInferenceLatencyMS          int64   `json:"ai_inference_latency_ms"`
	ReasoningEffort               string  `json:"reasoning_effort,omitempty"`
	ReasoningTier                 int     `json:"reasoning_tier"`
	EscalationReason              string  `json:"escalation_reason,omitempty"`
	UniquePagesVisited            int     `json:"unique_pages_visited"`
	UsefulFindingsCollected       int     `json:"useful_findings_collected"`
	DuplicateObservationsPrevented int    `json:"duplicate_observations_prevented"`
	InferenceRequests             int     `json:"inference_requests"`
	TotalTokens                   int     `json:"total_tokens"`
	EstimatedCostINR              float64 `json:"estimated_cost_inr"`
}

// geminiLiveHook reserves an integration boundary for future Gemini Live
// multimodal streaming sessions without altering current request/response behavior.
type geminiLiveHook interface {
	Enabled() bool
	NotifyObservation(ctx context.Context, taskID, summary string)
}

var (
	quotedEntityRe       = regexp.MustCompile(`"([^"]{2,60})"|'([^']{2,60})'`)
	alnumModelCodeRe     = regexp.MustCompile(`\b(?:RTX|GTX|RX|Radeon|Ryzen|Core|i[3579]|M\d|Pixel|iPhone|Galaxy|PlayStation|PS\d|Xbox|DDR\d|PCIe|USB|Wi-?Fi)\s*[A-Za-z0-9-]*\d[A-Za-z0-9-]*\b`)
	standaloneNumCodeRe  = regexp.MustCompile(`\b\d{3,6}[A-Za-z]?\b`)
	profileCountMetricRe = regexp.MustCompile(`(?i)\b(\d[\d.,]*\s*[KMBkmb]?)\s+(followers?|following|posts?|subscribers?|stars?|forks?|watching|repositories|repos|likes?)\b`)
	profileCountRevRe    = regexp.MustCompile(`(?i)\b(followers?|following|posts?|subscribers?|stars?|forks?|repositories)\s*[:\-–]?\s*(\d[\d.,]*\s*[KMBkmb]?)\b`)
	digitsOnlyRe         = regexp.MustCompile(`\d+`)
)

func extractImmutableEntities(objective string) []string {
	var out []string
	seen := make(map[string]bool)
	add := func(raw string) {
		s := strings.TrimSpace(raw)
		if s == "" || len(s) < 2 || containsCredentialKeyword(s) {
			return
		}
		key := strings.ToLower(s)
		if seen[key] {
			return
		}
		seen[key] = true
		out = append(out, s)
	}
	for _, m := range quotedEntityRe.FindAllStringSubmatch(objective, -1) {
		if m[1] != "" {
			add(m[1])
		} else if m[2] != "" {
			add(m[2])
		}
	}
	for _, m := range alnumModelCodeRe.FindAllString(objective, -1) {
		add(m)
	}
	for _, m := range standaloneNumCodeRe.FindAllString(objective, -1) {
		add(m)
	}
	return out
}

// enforceQueryIntegrity prevents exact product codes/numbers (like "RTX 4060")
// from silently degrading into corrupted queries (like "RTX 46").
func enforceQueryIntegrity(objective string, entities []string, proposedQuery string) (string, bool) {
	q := strings.TrimSpace(proposedQuery)
	if q == "" {
		return q, false
	}
	lowerQ := strings.ToLower(q)
	corrected := false
	for _, ent := range entities {
		lowerEnt := strings.ToLower(strings.TrimSpace(ent))
		if len(lowerEnt) < 3 {
			continue
		}
		if strings.Contains(lowerQ, lowerEnt) {
			continue
		}
		// Match alphanumeric model codes whose prefix matches (e.g. "RTX" in both "RTX 4060" and "RTX 46")
		// with different digits.
		entFields := strings.Fields(ent)
		if len(entFields) >= 2 && alnumModelCodeRe.MatchString(ent) {
			prefix := strings.ToLower(entFields[0])
			entDigits := strings.Join(digitsOnlyRe.FindAllString(ent, -1), "")
			if entDigits != "" && strings.Contains(lowerQ, prefix) {
				re := regexp.MustCompile(`(?i)\b` + regexp.QuoteMeta(entFields[0]) + `\s*[A-Za-z0-9-]*\d[A-Za-z0-9-]*\b`)
				if re.MatchString(q) {
					q = re.ReplaceAllString(q, ent)
					lowerQ = strings.ToLower(q)
					corrected = true
				}
			}
		} else if len(entFields) == 1 && digitsOnlyRe.MatchString(ent) && strings.Contains(strings.ToLower(objective), lowerEnt) {
			// Single significant numeric code like "4060" dropped when query shares adjacent words.
			if len(strings.Fields(q)) <= 4 && !digitsOnlyRe.MatchString(q) {
				q = strings.TrimSpace(q + " " + ent)
				lowerQ = strings.ToLower(q)
				corrected = true
			}
		}
	}
	return q, corrected
}

func verifyObservedSearchQuery(intended, observed string) bool {
	if strings.TrimSpace(intended) == "" {
		return true
	}
	if strings.TrimSpace(observed) == "" {
		return true // Page did not expose a query param or input value; don't false-fail.
	}
	lowerObs := strings.ToLower(observed)
	for _, tok := range strings.Fields(strings.ToLower(intended)) {
		if len(tok) < 2 {
			continue
		}
		if !strings.Contains(lowerObs, tok) {
			return false
		}
	}
	return true
}

func extractDeliverables(objective string) []string {
	lower := strings.ToLower(objective)
	candidates := []struct {
		key     string
		pattern string
	}{
		{"followers", `\bfollowers?\b`},
		{"following", `\bfollowing\b`},
		{"posts", `\bposts?\b`},
		{"stars", `\bstars?\b`},
		{"names", `\bnames?\b|\brepos(?:itories)?\b`},
		{"prices", `\bprices?\b|\bcost\b|\bcheapest\b`},
		{"title", `\bpage\s+title\b|\bwhat(?:'s|\s+is)\s+the\s+title\b`},
		{"headings", `\bheadings?\b`},
		{"scores", `\bscores?\b|\bmatch(?:es)?\b`},
		{"logs", `\blogs?\b|\bdeployment\b`},
		{"dms", `\bdms?\b|\bmessages?\b`},
		{"playback", `\bplay\b|\bwatch\b`},
	}
	var out []string
	for _, c := range candidates {
		if regexp.MustCompile(c.pattern).MatchString(lower) {
			out = append(out, c.key)
		}
	}
	return out
}

func extractProfileCountsFromText(text string) map[string]string {
	out := make(map[string]string)
	for _, m := range profileCountMetricRe.FindAllStringSubmatch(text, -1) {
		key := strings.ToLower(m[2])
		if key == "repos" {
			key = "repositories"
		} else if !strings.HasSuffix(key, "s") && key != "following" {
			key += "s"
		}
		if out[key] == "" {
			out[key] = strings.TrimSpace(m[1])
		}
	}
	for _, m := range profileCountRevRe.FindAllStringSubmatch(text, -1) {
		key := strings.ToLower(m[1])
		if !strings.HasSuffix(key, "s") && key != "following" {
			key += "s"
		}
		if out[key] == "" {
			out[key] = strings.TrimSpace(m[2])
		}
	}
	return out
}

// checkDeliverablesSatisfied detects when all required facts for the objective
// are already verified in working memory so the agent can finalize immediately
// instead of burning turns re-observing.
func checkDeliverablesSatisfied(world *browserWorldState, c taskClassification) (bool, []string, []string) {
	if world == nil || len(world.Memory.RequiredDeliverables) == 0 {
		return false, nil, nil
	}
	// Collect all observed profile metrics + text into searchable maps.
	metrics := make(map[string]string)
	for k, v := range world.ProfileMetrics {
		metrics[strings.ToLower(k)] = v
	}
	for k, v := range extractProfileCountsFromText(world.VisibleText + "\n" + strings.Join(world.Memory.VerifiedFacts, "\n")) {
		if metrics[k] == "" {
			metrics[k] = v
		}
	}

	var matched []string
	var pending []string
	for _, d := range world.Memory.RequiredDeliverables {
		switch d {
		case "followers", "following", "posts":
			if val := metrics[d]; val != "" {
				matched = append(matched, fmt.Sprintf("%s: %s", d, val))
			} else {
				pending = append(pending, d)
			}
		case "stars":
			starItems := 0
			for _, it := range world.StructuredItems {
				if it.Kind == "repo" && it.Value != "" {
					starItems++
					matched = append(matched, fmt.Sprintf("%s (%s)", it.Title, it.Value))
				}
			}
			if starItems >= 2 {
				// Exact structured repo+star items collected.
			} else if metrics["stars"] != "" && len(world.Memory.RequiredDeliverables) == 1 {
				matched = append(matched, fmt.Sprintf("stars: %s", metrics["stars"]))
			} else {
				pending = append(pending, d)
			}
		case "names":
			nameItems := 0
			for _, it := range world.StructuredItems {
				if (it.Kind == "repo" || it.Kind == "product") && it.Title != "" {
					nameItems++
					if it.Value != "" {
						matched = append(matched, fmt.Sprintf("%s (%s)", it.Title, it.Value))
					} else {
						matched = append(matched, it.Title)
					}
				}
			}
			if nameItems >= 2 && (strings.Contains(strings.ToLower(world.URL), "search") || strings.Contains(strings.ToLower(world.Title), "search")) {
				// Exact structured item names collected.
			} else {
				pending = append(pending, d)
			}
		case "prices":
			priceCount := 0
			for _, it := range world.StructuredItems {
				if it.Kind == "product" && it.Value != "" {
					priceCount++
					matched = append(matched, fmt.Sprintf("%s (%s)", it.Title, it.Value))
				}
			}
			if priceCount < 2 {
				pending = append(pending, d)
			}
		case "title":
			if strings.TrimSpace(world.Title) != "" {
				matched = append(matched, "title: "+world.Title)
			} else {
				pending = append(pending, d)
			}
		case "playback":
			if world.LastPlayback != nil && world.LastPlayback.Playing && world.LastPlayback.Advancing {
				matched = append(matched, "playback advancing")
			} else {
				pending = append(pending, d)
			}
		default:
			pending = append(pending, d)
		}
	}
	return len(pending) == 0 && len(matched) > 0, matched, pending
}

// selectBrowserReasoningAndProvider chooses the adaptive reasoning tier (Level 1-3)
// and reasoning effort ("low" | "medium") based on task complexity and progress.
func selectBrowserReasoningAndProvider(turn int, world *browserWorldState, c taskClassification, cfg visualAIConfig) (tier int, provider string, effort string, reason string) {
	effort = "low"
	tier = 2
	provider = "luna"
	reason = "routine_browser_action"

	isResearch := len(world.Memory.RequiredDeliverables) >= 2 ||
		strings.Contains(strings.ToLower(world.Memory.Objective), "compare") ||
		strings.Contains(strings.ToLower(world.Memory.Objective), "popular") ||
		strings.Contains(strings.ToLower(world.Memory.Objective), "research")
	if isResearch && turn >= 2 {
		effort = "medium"
		reason = "research_synthesis"
	}
	if world.Memory.ConsecutiveNoProgress >= 1 || world.Memory.ConsecutiveDuplicateObserves >= 1 {
		effort = "medium"
		reason = "no_progress_escalation"
	}
	if cfg.escalationEnabled && cfg.terraEnabled() &&
		(world.Memory.ConsecutiveNoProgress >= 2 || world.Memory.CurrentApproach >= 2) {
		tier = 3
		provider = "terra"
		effort = "medium"
		reason = "terra_recovery_escalation"
		return tier, provider, effort, reason
	}
	if !cfg.lunaEnabled || !cfg.terraEnabled() {
		provider = "gemini"
	}
	return tier, provider, effort, reason
}

func buildStructuredBrowserSummary(
	objective string,
	world *browserWorldState,
	cp *taskCheckpoint,
	rawReply string,
	confidence string,
) browserTaskSummary {
	var completed []string
	var incomplete []string
	if cp != nil {
		for _, m := range cp.Milestones {
			if m.Status == "verified" {
				completed = append(completed, m.Name)
			} else {
				incomplete = append(incomplete, m.Name)
			}
		}
	}
	siri := truncateUTF8(strings.TrimSpace(rawReply), 220)
	if siri == "" {
		siri = "Finished checking the page."
	}
	var findings []string
	if world != nil {
		for k, v := range world.ProfileMetrics {
			findings = append(findings, fmt.Sprintf("%s: %s", k, v))
		}
		for _, f := range world.Memory.VerifiedFacts {
			if len(findings) >= 10 {
				break
			}
			findings = append(findings, f)
		}
	}
	var sources []string
	if world != nil {
		for _, u := range world.Memory.SourceURLs {
			if len(sources) >= 8 {
				break
			}
			sources = append(sources, u)
		}
		if len(sources) == 0 && world.URL != "" {
			sources = append(sources, world.URL)
		}
	}
	if confidence == "" {
		confidence = "medium"
		if len(incomplete) == 0 && len(findings) > 0 {
			confidence = "high"
		} else if len(findings) == 0 {
			confidence = "low"
		}
	}
	return browserTaskSummary{
		SiriSummary:          siri,
		DetailedReply:        strings.TrimSpace(rawReply),
		Findings:             findings,
		Sources:              sources,
		CompletedMilestones:  completed,
		IncompleteMilestones: incomplete,
		Confidence:           confidence,
	}
}

type parallelTabResult struct {
	TabID int
	Reply commandReply
	Data  browserReplyData
	Err   error
}

// extractBackgroundTabsParallel runs bounded (max 3 concurrent) read-only read_tab
// extractions across background research tabs without disturbing the active tab.
func extractBackgroundTabsParallel(
	ctx context.Context,
	tabIDs []int,
	execReadTab func(ctx context.Context, tabID int) (commandReply, browserReplyData, error),
) []parallelTabResult {
	if len(tabIDs) == 0 {
		return nil
	}
	out := make([]parallelTabResult, len(tabIDs))
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for i, id := range tabIDs {
		wg.Add(1)
		go func(idx, tabID int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				out[idx] = parallelTabResult{TabID: tabID, Err: ctx.Err()}
				return
			}
			reply, data, err := execReadTab(ctx, tabID)
			out[idx] = parallelTabResult{TabID: tabID, Reply: reply, Data: data, Err: err}
		}(i, id)
	}
	wg.Wait()
	return out
}
