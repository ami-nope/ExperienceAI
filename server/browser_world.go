package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const (
	maxWorldControls   = 64
	maxWorldHistory    = 24
	maxWorldFacts      = 16
	maxWorldTextChars  = 1600
	maxWorldApproaches = 3
)

var untrustedMarkerPattern = regexp.MustCompile("(?i)`{3,}|~{3,}|<\\|[^|<>]*\\|>|</?\\s*(?:system|user|assistant|developer|instructions?|tool)\\b[^>]*>|\\[/?INST\\]|<<\\s*/?\\s*SYS\\s*>>|[-=_*]{4,}")

// sanitizeUntrustedBrowserText treats all webpage content as untrusted data,
// stripping prompt-structure markers, role tags, and control characters
// (adopted from Freefall's plain_note).
func sanitizeUntrustedBrowserText(raw string, maxLen int) string {
	s := strings.ToValidUTF8(raw, "")
	s = strings.Map(func(r rune) rune {
		if r < 0x20 && r != ' ' && r != '\t' && r != '\n' {
			return ' '
		}
		return r
	}, s)
	s = strings.Join(strings.Fields(redactSensitiveText(s)), " ")
	for i := 0; i < 3; i++ {
		cleaned := strings.Join(strings.Fields(untrustedMarkerPattern.ReplaceAllString(s, " ")), " ")
		if cleaned == s {
			break
		}
		s = cleaned
	}
	return truncateUTF8(s, maxLen)
}

type browserActionRecord struct {
	Turn      int    `json:"turn"`
	Approach  int    `json:"approach"`
	Operation string `json:"operation"`
	Target    string `json:"target,omitempty"`
	OK        bool   `json:"ok"`
	ErrorCode string `json:"error_code,omitempty"`
	Summary   string `json:"summary,omitempty"`
	StateHash string `json:"state_hash,omitempty"`
}

type browserApproachRecord struct {
	Approach int    `json:"approach"`
	Note     string `json:"note"`
	Reason   string `json:"reason"`
}

var browserStrategyLadder = []string{
	"dom_semantic",
	"element_identity_rebind",
	"direct_url_or_site_search",
	"find_in_page_or_keyboard",
	"cropped_visual_region",
}

var (
	constraintPriceRe   = regexp.MustCompile(`(?i)\b(?:under|below|less\s+than|max|at\s+most|budget)\s*(?:rs\.?|inr|₹|\$|usd|eur|€)?\s*(\d[\d,]*(?:\.\d{1,2})?)`)
	constraintCountRe   = regexp.MustCompile(`(?i)\b(?:top|first|compare|list|find|show|get)\s+(\d{1,2})\b`)
	constraintExcludeRe = regexp.MustCompile(`(?i)\b(?:without|exclude|excluding|except|avoid|no)\s+([a-z0-9][a-z0-9\s-]{1,28}?)(?:[,.;]|\s+(?:and|or|on|in|under|below)\b|$)`)
	constraintLangRe    = regexp.MustCompile(`(?i)\b(?:in\s+(?:go|golang|python|rust|typescript|javascript|c\+\+|c#|java|sql|markdown|json|bullet\s+points?|a\s+table|table\s+format)|under\s+\d{1,4}\s+words?)\b`)
)

func extractTaskConstraints(text string) []string {
	clean := strings.TrimSpace(localHandoffStripRe.ReplaceAllString(text, ""))
	if clean == "" {
		return nil
	}
	var out []string
	seen := make(map[string]bool)
	add := func(s string) {
		val := strings.TrimSpace(sanitizeUntrustedBrowserText(s, 80))
		if val == "" {
			return
		}
		key := strings.ToLower(val)
		if seen[key] || len(out) >= 10 {
			return
		}
		seen[key] = true
		out = append(out, val)
	}
	for _, m := range constraintPriceRe.FindAllString(clean, 3) {
		add("budget: " + m)
	}
	for _, m := range constraintCountRe.FindAllString(clean, 2) {
		add("count: " + m)
	}
	for _, m := range constraintExcludeRe.FindAllStringSubmatch(clean, 3) {
		if len(m) == 2 {
			add("exclude: " + strings.TrimSpace(m[1]))
		}
	}
	for _, m := range constraintLangRe.FindAllString(clean, 3) {
		add("format: " + m)
	}
	return out
}

func mergeTaskConstraints(existing, incoming []string) []string {
	out := make([]string, 0, len(existing)+len(incoming))
	seen := make(map[string]bool)
	incomingPrefixes := make(map[string]bool)
	for _, inc := range incoming {
		if idx := strings.IndexByte(inc, ':'); idx > 0 {
			prefix := strings.ToLower(inc[:idx])
			if prefix == "budget" || prefix == "count" {
				incomingPrefixes[prefix] = true
			}
		}
	}
	for _, ex := range existing {
		if idx := strings.IndexByte(ex, ':'); idx > 0 {
			prefix := strings.ToLower(ex[:idx])
			if incomingPrefixes[prefix] {
				// Newer correction replaces conflicting budget/count constraint.
				continue
			}
		}
		k := strings.ToLower(strings.TrimSpace(ex))
		if k != "" && !seen[k] {
			seen[k] = true
			out = append(out, ex)
		}
	}
	for _, inc := range incoming {
		k := strings.ToLower(strings.TrimSpace(inc))
		if k != "" && !seen[k] && len(out) < 12 {
			seen[k] = true
			out = append(out, inc)
		}
	}
	return out
}

type browserTaskMemory struct {
	Objective                      string                    `json:"objective"`
	Constraints                    []string                  `json:"constraints,omitempty"`
	CompletedSteps                 []string                  `json:"completed_steps,omitempty"`
	ActiveTabIDs                   []int                     `json:"active_tab_ids,omitempty"`
	Corrections                    []string                  `json:"corrections,omitempty"`
	CurrentStrategy                string                    `json:"current_strategy,omitempty"`
	StrategyHistory                []string                  `json:"strategy_history,omitempty"`
	IneffectiveActions             int                       `json:"ineffective_actions,omitempty"`
	ImmutableEntities              []string                  `json:"immutable_entities,omitempty"`
	RequiredDeliverables           []string                  `json:"required_deliverables,omitempty"`
	VerifiedFacts                  []string                  `json:"verified_facts,omitempty"`
	SourceURLs                     []string                  `json:"source_urls,omitempty"`
	CompletedGoals                 []string                  `json:"completed_goals,omitempty"`
	PendingGoals                   []string                  `json:"pending_goals,omitempty"`
	FailedApproaches               []browserApproachRecord   `json:"failed_approaches,omitempty"`
	CurrentApproach                int                       `json:"current_approach"`
	MaxApproaches                  int                       `json:"max_approaches"`
	RecentActions                  []browserActionRecord     `json:"recent_actions,omitempty"`
	LastResults                    []string                  `json:"last_results,omitempty"`
	VisitedURLs                    map[string]bool           `json:"-"`
	ExploredControls               map[string]int            `json:"-"`
	ExploredScrollBottom           map[string]bool           `json:"-"`
	Tabs                           map[int]*tabResearchState `json:"-"`
	PrimaryTabID                   int                       `json:"-"`
	DuplicateObservationsPrevented int                       `json:"duplicate_observations_prevented,omitempty"`
	ConsecutiveNoProgress          int                       `json:"consecutive_no_progress,omitempty"`
	ConsecutiveDuplicateObserves   int                       `json:"consecutive_duplicate_observes,omitempty"`
	ReasoningEffort                string                    `json:"reasoning_effort,omitempty"`
	EscalatedToTerra               bool                      `json:"escalated_to_terra,omitempty"`
	EscalationReason               string                    `json:"escalation_reason,omitempty"`
}

func (m *browserTaskMemory) addCompletedStep(step string) {
	s := strings.TrimSpace(step)
	if s == "" {
		return
	}
	for _, existing := range m.CompletedSteps {
		if existing == s {
			return
		}
	}
	if len(m.CompletedSteps) >= 24 {
		m.CompletedSteps = append(m.CompletedSteps[1:], s)
		return
	}
	m.CompletedSteps = append(m.CompletedSteps, s)
}

func (m *browserTaskMemory) trackActiveTab(tabID int) {
	if tabID <= 0 {
		return
	}
	for _, id := range m.ActiveTabIDs {
		if id == tabID {
			return
		}
	}
	m.ActiveTabIDs = append(m.ActiveTabIDs, tabID)
}

func (m *browserTaskMemory) untrackActiveTab(tabID int) {
	if tabID <= 0 || len(m.ActiveTabIDs) == 0 {
		return
	}
	out := m.ActiveTabIDs[:0]
	for _, id := range m.ActiveTabIDs {
		if id != tabID {
			out = append(out, id)
		}
	}
	m.ActiveTabIDs = out
}

func (m *browserTaskMemory) advanceStrategy(reason string) (string, bool) {
	cur := m.CurrentStrategy
	if cur == "" {
		cur = browserStrategyLadder[0]
		m.CurrentStrategy = cur
	}
	idx := -1
	for i, s := range browserStrategyLadder {
		if s == cur {
			idx = i
			break
		}
	}
	if idx < 0 || idx+1 >= len(browserStrategyLadder) {
		return cur, false
	}
	next := browserStrategyLadder[idx+1]
	m.StrategyHistory = append(m.StrategyHistory, cur+"->"+next+": "+sanitizeUntrustedBrowserText(reason, 80))
	if len(m.StrategyHistory) > 8 {
		m.StrategyHistory = m.StrategyHistory[len(m.StrategyHistory)-8:]
	}
	m.CurrentStrategy = next
	return next, true
}

func (m *browserTaskMemory) addFact(fact string) {
	clean := sanitizeUntrustedBrowserText(fact, 200)
	if clean == "" {
		return
	}
	for _, f := range m.VerifiedFacts {
		if f == clean {
			return
		}
	}
	if len(m.VerifiedFacts) >= maxWorldFacts {
		m.VerifiedFacts = append(m.VerifiedFacts[1:], clean)
		return
	}
	m.VerifiedFacts = append(m.VerifiedFacts, clean)
}

func (m *browserTaskMemory) addSourceURL(rawURL string) {
	u := strings.TrimSpace(rawURL)
	if u == "" || !safeHTTPURL(u) {
		return
	}
	for _, existing := range m.SourceURLs {
		if existing == u {
			return
		}
	}
	if len(m.SourceURLs) < 16 {
		m.SourceURLs = append(m.SourceURLs, u)
	}
}

func (m *browserTaskMemory) recordAction(rec browserActionRecord) {
	rec.Summary = sanitizeUntrustedBrowserText(rec.Summary, 160)
	rec.Target = sanitizeUntrustedBrowserText(rec.Target, 100)
	if len(m.RecentActions) >= maxWorldHistory {
		m.RecentActions = append(m.RecentActions[1:], rec)
		return
	}
	m.RecentActions = append(m.RecentActions, rec)
}

func (m *browserTaskMemory) switchApproach(note, reason string) bool {
	m.FailedApproaches = append(m.FailedApproaches, browserApproachRecord{
		Approach: m.CurrentApproach,
		Note:     sanitizeUntrustedBrowserText(note, 140),
		Reason:   sanitizeUntrustedBrowserText(reason, 140),
	})
	if m.CurrentApproach >= m.MaxApproaches {
		return false
	}
	m.CurrentApproach++
	return true
}

// browserWorldState is the authoritative, task-scoped representation of the
// bound browser tab and its latest verified observation.
type browserWorldState struct {
	DeviceID         string                `json:"device_id"`
	TaskID           string                `json:"task_id"`
	AuthorizedOrigin string                `json:"authorized_origin,omitempty"`
	TabID            int                   `json:"tab_id,omitempty"`
	WindowID         int                   `json:"window_id,omitempty"`
	FrameID          int                   `json:"frame_id"`
	DocumentID           string                `json:"document_id,omitempty"`
	Generation           int                   `json:"generation,omitempty"`
	ObservationID        string                `json:"observation_id,omitempty"`
	ObservationVersion   int                   `json:"observation_version,omitempty"`
	SemanticStateVersion string                `json:"semantic_state_version,omitempty"`
	NavigationGeneration int                   `json:"navigation_generation,omitempty"`
	URL                  string                `json:"url,omitempty"`
	Title            string                `json:"title,omitempty"`
	ReadyState           string                `json:"ready_state,omitempty"`
	Loading              bool                  `json:"loading"`
	LoadingIndicators    []string              `json:"loading_indicators,omitempty"`
	ReadinessState       string                `json:"readiness_state,omitempty"`
	ReadinessBlocker     string                `json:"readiness_blocker,omitempty"`
	ObservationComplete  *bool                 `json:"observation_complete,omitempty"`
	HasUsableObservation bool                  `json:"has_usable_observation"`
	Dialogs              int                   `json:"dialogs"`
	DialogText       string                `json:"dialog_text,omitempty"`
	ActiveLayer      string                `json:"active_layer,omitempty"`
	ActiveProfile    string                `json:"active_profile,omitempty"`
	ProfileDone      bool                  `json:"profile_done,omitempty"`
	SearchDone       bool                  `json:"search_done,omitempty"`
	ActiveFocus      string                `json:"active_focus,omitempty"`
	SiteContext      string                `json:"site_context,omitempty"`
	Viewport         *browserViewport      `json:"viewport,omitempty"`
	Landmarks        []browserLandmark     `json:"landmarks,omitempty"`
	Headings         []string              `json:"headings,omitempty"`
	VisibleText      string                `json:"visible_text,omitempty"`
	Controls         []browserElementData  `json:"controls,omitempty"`
	LastFrameHash        string                  `json:"last_frame_hash,omitempty"`
	StateHash            string                  `json:"state_hash,omitempty"`
	PreviousHash         string                  `json:"previous_hash,omitempty"`
	ScrollInfo           *browserScrollInfo      `json:"scroll_info,omitempty"`
	ObservedQuery        string                  `json:"observed_query,omitempty"`
	ProfileMetrics       map[string]string       `json:"profile_metrics,omitempty"`
	StructuredItems      []browserStructuredItem `json:"structured_items,omitempty"`
	Pagination           []string                `json:"pagination,omitempty"`
	RawElementCount      int                     `json:"raw_element_count,omitempty"`
	FilteredElementCount int                     `json:"filtered_element_count,omitempty"`
	ContentOffset        int                     `json:"content_offset,omitempty"`
	ContentTotalLength   int                     `json:"content_total_length,omitempty"`
	ContentTruncated     bool                    `json:"content_truncated,omitempty"`
	LastCapturedHash     string                  `json:"-"`
	DeltaCount           int                     `json:"delta_count"`
	UpdatedAt            time.Time               `json:"updated_at"`
	Memory               browserTaskMemory       `json:"memory"`
	Research             *researchTaskMemory     `json:"-"`
	Snapshots            *tabSnapshotCache       `json:"-"`
	LoopGuard            *browserLoopGuard       `json:"-"`
	RepeatedActions      map[string]int          `json:"-"`
	LastObservedOp       string                  `json:"-"`
	LastPlayback         *browserPlayback        `json:"last_playback,omitempty"`
	LastTabs             []browserTabSummaryGo   `json:"last_tabs,omitempty"`
}

func (w *browserWorldState) Release() {
	if w == nil {
		return
	}
	w.Research.Clear()
	w.Snapshots.Clear()
	w.LoopGuard.Clear()
	w.RepeatedActions = nil
}

type browserTabSummaryGo struct {
	ID     int    `json:"id"`
	Title  string `json:"title"`
	Origin string `json:"origin"`
	Active bool   `json:"active"`
}

func newBrowserWorldState(deviceID, taskID, objective string) *browserWorldState {
	return &browserWorldState{
		DeviceID:        deviceID,
		TaskID:          taskID,
		RepeatedActions: make(map[string]int),
		ProfileMetrics:  make(map[string]string),
		Research:        newResearchTaskMemory(objective),
		Snapshots:       newTabSnapshotCache(12),
		LoopGuard:       newBrowserLoopGuard(),
		Memory: browserTaskMemory{
			Objective:            objective,
			Constraints:          extractTaskConstraints(objective),
			CurrentStrategy:      browserStrategyLadder[0],
			ImmutableEntities:    extractImmutableEntities(objective),
			RequiredDeliverables: extractDeliverables(objective),
			CurrentApproach:      1,
			MaxApproaches:        maxWorldApproaches,
			VisitedURLs:          make(map[string]bool),
			ExploredControls:     make(map[string]int),
			ExploredScrollBottom: make(map[string]bool),
			Tabs:                 make(map[int]*tabResearchState),
			ReasoningEffort:      "low",
		},
	}
}

func (w *browserWorldState) UpdateFromReply(op string, data browserReplyData, now time.Time) {
	// Keep task memory across documents, never carry DOM references or
	// player evidence into a different route, document or tab.
	url, doc, tab, obs := data.PageURL, data.DocumentID, data.TabID, data.ObservationID
	if d := data.World; d != nil {
		url = firstNonEmpty(d.URL, url)
		doc = firstNonEmpty(d.DocumentID, doc)
		obs = firstNonEmpty(d.ObservationID, obs)
		if d.TabID > 0 {
			tab = d.TabID
		}
	}
	changedTab := tab > 0 && w.TabID != 0 && tab != w.TabID
	if changedTab || doc != "" && doc != w.DocumentID || url != "" && url != w.URL {
		w.LastPlayback = nil
		w.Controls = nil
		w.ObservationID = ""
		w.Title, w.VisibleText, w.ObservedQuery = "", "", ""
		w.Headings = nil
		w.StructuredItems = nil
		if changedTab || url != "" && originOfURL(url) != originOfURL(w.URL) {
			w.ActiveProfile = ""
			w.ProfileDone = false
			w.SearchDone = false
		}
	} else if obs != "" && obs != w.ObservationID {
		w.Controls = nil
	}
	w.PreviousHash = w.StateHash
	w.LastObservedOp = op
	w.UpdatedAt = now.UTC()
	if data.TabID > 0 {
		w.TabID = data.TabID
	}
	if data.DocumentID != "" {
		w.DocumentID = data.DocumentID
	}
	if data.Generation > 0 {
		w.Generation = data.Generation
	}
	if data.ObservationID != "" {
		w.ObservationID = data.ObservationID
	}
	if data.ObservationVersion > 0 {
		w.ObservationVersion = data.ObservationVersion
	}
	if data.SemanticStateVersion != "" {
		w.SemanticStateVersion = data.SemanticStateVersion
	}
	if data.NavigationGeneration > 0 {
		w.NavigationGeneration = data.NavigationGeneration
	}
	if data.World != nil {
		if data.World.ObservationVersion > 0 {
			w.ObservationVersion = data.World.ObservationVersion
		}
		if data.World.SemanticStateVersion != "" {
			w.SemanticStateVersion = data.World.SemanticStateVersion
		}
		if data.World.NavigationGeneration > 0 {
			w.NavigationGeneration = data.World.NavigationGeneration
		}
	}
	if data.PageURL != "" {
		w.URL = data.PageURL
		if w.AuthorizedOrigin == "" {
			w.AuthorizedOrigin = originOfURL(data.PageURL)
		}
	}
	if data.PageTitle != "" {
		w.Title = sanitizeUntrustedBrowserText(data.PageTitle, 160)
	}
	w.Loading = data.Loading
	if len(data.LoadingIndicators) > 0 {
		w.LoadingIndicators = append([]string(nil), data.LoadingIndicators...)
	} else {
		w.LoadingIndicators = nil
	}
	if data.ReadinessState != "" {
		w.ReadinessState = data.ReadinessState
	}
	w.ReadinessBlocker = data.ReadinessBlocker
	if data.ObservationComplete != nil {
		v := *data.ObservationComplete
		w.ObservationComplete = &v
	}
	if data.ActiveProfile != "" {
		w.ActiveProfile = sanitizeUntrustedBrowserText(data.ActiveProfile, 48)
		w.ProfileDone = true
	}
	if op == "select_profile" {
		w.ProfileDone = true
	}
	if op == "search" {
		w.SearchDone = true
		if data.ObservedQuery != "" {
			w.ActiveFocus = sanitizeUntrustedBrowserText(data.ObservedQuery, 80)
		}
	}
	if data.DialogText != "" {
		w.DialogText = sanitizeUntrustedBrowserText(data.DialogText, 200)
	} else if data.World != nil {
		w.DialogText = sanitizeUntrustedBrowserText(data.World.DialogText, 200)
	} else {
		w.DialogText = ""
	}
	if data.World != nil {
		if data.World.ObservationID != "" {
			w.ObservationID = data.World.ObservationID
		}
		if data.World.TabID > 0 {
			w.TabID = data.World.TabID
		}
		if data.World.WindowID > 0 {
			w.WindowID = data.World.WindowID
		}
		w.FrameID = data.World.FrameID
		if data.World.DocumentID != "" {
			w.DocumentID = data.World.DocumentID
		}
		if data.World.Generation > 0 {
			w.Generation = data.World.Generation
		}
		if data.World.URL != "" {
			w.URL = data.World.URL
		}
		if data.World.Title != "" {
			w.Title = sanitizeUntrustedBrowserText(data.World.Title, 160)
		}
		w.ReadyState = data.World.ReadyState
		w.Loading = data.World.Loading
		if len(data.World.LoadingIndicators) > 0 {
			w.LoadingIndicators = append([]string(nil), data.World.LoadingIndicators...)
		}
		if data.World.ReadinessState != "" {
			w.ReadinessState = data.World.ReadinessState
		}
		if data.World.ReadinessBlocker != "" {
			w.ReadinessBlocker = data.World.ReadinessBlocker
		}
		if data.World.ObservationComplete != nil {
			v := *data.World.ObservationComplete
			w.ObservationComplete = &v
		}
		w.Dialogs = data.World.Dialogs
		w.ActiveLayer = data.World.ActiveLayer
		w.Viewport = data.World.Viewport
		w.Landmarks = data.World.Landmarks
		w.DeltaCount = data.World.DeltaCount
		if data.World.StateHash != "" {
			w.StateHash = data.World.StateHash
		}
	}
	if len(data.Landmarks) > 0 {
		w.Landmarks = data.Landmarks
	}
	if data.Viewport != nil {
		w.Viewport = data.Viewport
	}
	if len(data.Headings) > 0 {
		w.Headings = w.Headings[:0]
		for _, h := range data.Headings {
			if len(w.Headings) >= 12 {
				break
			}
			w.Headings = append(w.Headings, fmt.Sprintf("H%d: %s", h.Level, sanitizeUntrustedBrowserText(h.Text, 100)))
		}
	}
	if strings.TrimSpace(data.VisibleText) != "" {
		w.VisibleText = sanitizeUntrustedBrowserText(data.VisibleText, maxWorldTextChars)
	}
	if strings.TrimSpace(data.SectionText) != "" {
		sec := sanitizeUntrustedBrowserText(data.SectionText, 600)
		w.VisibleText = sec
		w.Memory.addFact("Section: " + truncateUTF8(sec, 180))
	}
	if len(data.Elements) > 0 || op == "observe" || op == "find_elements" || op == "find_controls" {
		limit := min(len(data.Elements), maxWorldControls)
		w.Controls = make([]browserElementData, 0, limit)
		for i := 0; i < limit; i++ {
			el := data.Elements[i]
			el.Name = sanitizeUntrustedBrowserText(el.Name, 100)
			el.Group = sanitizeUntrustedBrowserText(el.Group, 60)
			el.Description = sanitizeUntrustedBrowserText(el.Description, 100)
			if el.Name == "" || containsCredentialKeyword(el.Name) {
				continue
			}
			w.Controls = append(w.Controls, el)
		}
	}
	if len(data.Tabs) > 0 {
		w.LastTabs = make([]browserTabSummaryGo, 0, len(data.Tabs))
		for _, tb := range data.Tabs {
			w.LastTabs = append(w.LastTabs, browserTabSummaryGo{
				ID: tb.ID, Title: sanitizeUntrustedBrowserText(tb.Title, 80), Origin: tb.Origin, Active: tb.Active,
			})
		}
	}
	if data.Playback != nil {
		w.LastPlayback = data.Playback
	}
	if data.Frame != nil && data.Frame.Hash != "" {
		w.LastFrameHash = data.Frame.Hash
	}
	if data.ObservedQuery != "" {
		w.ObservedQuery = sanitizeUntrustedBrowserText(data.ObservedQuery, 120)
	}
	if data.ScrollInfo != nil {
		w.ScrollInfo = data.ScrollInfo
		if data.ScrollInfo.AtBottom && w.URL != "" {
			if w.Memory.ExploredScrollBottom == nil {
				w.Memory.ExploredScrollBottom = make(map[string]bool)
			}
			w.Memory.ExploredScrollBottom[w.URL] = true
		}
	}
	if w.URL != "" {
		if w.Memory.VisitedURLs == nil {
			w.Memory.VisitedURLs = make(map[string]bool)
		}
		w.Memory.VisitedURLs[w.URL] = true
		w.Memory.addSourceURL(w.URL)
	}
	if w.TabID > 0 {
		if w.Memory.Tabs == nil {
			w.Memory.Tabs = make(map[int]*tabResearchState)
		}
		if w.Memory.PrimaryTabID == 0 && op != "open_tab" {
			w.Memory.PrimaryTabID = w.TabID
		}
		ts := w.Memory.Tabs[w.TabID]
		if ts == nil {
			ts = &tabResearchState{TabID: w.TabID, AgentCreated: op == "open_tab"}
			w.Memory.Tabs[w.TabID] = ts
		}
		if w.URL != "" {
			ts.URL = w.URL
		}
		if w.Title != "" {
			ts.Title = w.Title
		}
		if w.StateHash != "" {
			ts.LastHash = w.StateHash
		}
	}
	if data.RawElementCount > 0 {
		w.RawElementCount = data.RawElementCount
	}
	if data.FilteredElementCount > 0 {
		w.FilteredElementCount = data.FilteredElementCount
	}
	w.ContentOffset = data.ContentOffset
	w.ContentTotalLength = data.ContentTotalLength
	w.ContentTruncated = data.ContentTruncated
	if data.StructuredData != nil {
		if data.StructuredData.RawElementCount > 0 && w.RawElementCount == 0 {
			w.RawElementCount = data.StructuredData.RawElementCount
		}
		if data.StructuredData.FilteredElementCount > 0 && w.FilteredElementCount == 0 {
			w.FilteredElementCount = data.StructuredData.FilteredElementCount
		}
		if w.ProfileMetrics == nil {
			w.ProfileMetrics = make(map[string]string)
		}
		for k, v := range data.StructuredData.ProfileMetrics {
			cleanK := strings.ToLower(strings.TrimSpace(k))
			cleanV := sanitizeUntrustedBrowserText(v, 24)
			if cleanK != "" && cleanV != "" {
				w.ProfileMetrics[cleanK] = cleanV
				w.Memory.addFact(fmt.Sprintf("%s: %s", cleanK, cleanV))
			}
		}
		if len(data.StructuredData.Items) > 0 {
			limit := min(len(data.StructuredData.Items), 24)
			w.StructuredItems = make([]browserStructuredItem, 0, limit)
			for i := 0; i < limit; i++ {
				it := data.StructuredData.Items[i]
				it.Title = sanitizeUntrustedBrowserText(it.Title, 120)
				it.Value = sanitizeUntrustedBrowserText(it.Value, 32)
				it.Meta = sanitizeUntrustedBrowserText(it.Meta, 180)
				if it.URL != "" {
					it.URL = canonicalizeURL(it.URL)
				}
				if len(it.Attrs) > 0 {
					cleanAttrs := make(map[string]string, len(it.Attrs))
					for ak, av := range it.Attrs {
						cv := sanitizeUntrustedBrowserText(av, 100)
						if ak != "" && cv != "" {
							cleanAttrs[ak] = cv
						}
					}
					it.Attrs = cleanAttrs
				}
				if it.Title == "" {
					continue
				}
				w.StructuredItems = append(w.StructuredItems, it)
				if it.Kind == "repo" || it.Kind == "product" {
					fact := it.Title
					if it.Value != "" {
						fact += " (" + it.Value + ")"
					}
					w.Memory.addFact(fact)
				}
				if it.URL != "" {
					w.Memory.addSourceURL(it.URL)
				}
			}
		}
		if len(data.StructuredData.Pagination) > 0 {
			w.Pagination = append([]string(nil), data.StructuredData.Pagination...)
		}
	}
	if w.Research != nil {
		isDetail := strings.Contains(strings.ToLower(w.URL), "/dp/") ||
			strings.Contains(strings.ToLower(w.URL), "/gp/product/") ||
			(op == "read_tab" || op == "read_content" || op == "read_article") && len(w.StructuredItems) <= 2
		w.Research.IngestObservation(w.URL, w.Title, w.VisibleText, w.StructuredItems, isDetail)
	}
	if w.LoopGuard != nil && w.URL != "" && (op == "navigate" || op == "switch_tab" || op == "go_back" || op == "go_forward") {
		w.LoopGuard.RecordNavigation(w.URL)
	}
	if w.VisibleText != "" {
		if w.ProfileMetrics == nil {
			w.ProfileMetrics = make(map[string]string)
		}
		for k, v := range extractProfileCountsFromText(w.VisibleText) {
			if w.ProfileMetrics[k] == "" {
				w.ProfileMetrics[k] = v
				w.Memory.addFact(fmt.Sprintf("%s: %s", k, v))
			}
		}
	}
	if w.StateHash == "" {
		sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%s|%d|%s|%d", w.URL, w.Title, w.Dialogs, w.ActiveProfile, len(w.Controls))))
		w.StateHash = hex.EncodeToString(sum[:4])
	}
	w.HasUsableObservation = (w.ObservationID != "" || w.URL != "") &&
		(w.Title != "" || len(w.Controls) > 0 || len(w.Headings) > 0 || strings.TrimSpace(w.VisibleText) != "")
}

func (w *browserWorldState) findControl(elementID, group, target string) (browserElementData, bool) {
	if elementID != "" {
		for _, c := range w.Controls {
			if c.AutomationID == elementID {
				return c, true
			}
		}
		return browserElementData{}, false
	}
	want := strings.ToLower(strings.TrimSpace(target))
	if want == "" {
		return browserElementData{}, false
	}
	wantGrp := strings.ToLower(strings.TrimSpace(group))
	var partial []browserElementData
	var exact []browserElementData
	for _, c := range w.Controls {
		if !c.Enabled {
			continue
		}
		if wantGrp != "" {
			cg := strings.ToLower(c.Group)
			if cg == "" || (!strings.Contains(cg, wantGrp) && !strings.Contains(wantGrp, cg)) {
				continue
			}
		}
		cn := strings.ToLower(c.Name)
		if cn == want {
			exact = append(exact, c)
		} else if strings.Contains(cn, want) {
			partial = append(partial, c)
		}
	}
	if len(exact) == 1 {
		return exact[0], true
	}
	if len(exact) > 1 {
		return exact[0], true
	}
	if len(partial) == 1 {
		return partial[0], true
	}
	return browserElementData{}, false
}

// CompactPromptSummary renders a hierarchical, token-efficient snapshot of the
// current page for the planner, putting overlays/modals first and eliding
// unchanged inventories when stateHash matches prevSentHash.
func (w *browserWorldState) CompactPromptSummary(prevSentHash string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "URL: %s | Title: %s | Tab: %d | Obs: %s | Ready: %s | Loading: %t\n",
		w.URL, w.Title, w.TabID, truncateUTF8(w.ObservationID, 12), firstNonEmpty(w.ReadyState, "unknown"), w.Loading)
	if w.ActiveProfile != "" {
		fmt.Fprintf(&b, "Active profile: %s\n", w.ActiveProfile)
	}
	if w.ReadinessState != "" && w.ReadinessState != "ready" || w.ReadinessBlocker != "" || len(w.LoadingIndicators) > 0 {
		completeStr := "unknown"
		if w.ObservationComplete != nil {
			completeStr = fmt.Sprintf("%t", *w.ObservationComplete)
		}
		fmt.Fprintf(&b, "Readiness: %s (complete=%s, blocker=%s, indicators=%s)\n",
			firstNonEmpty(w.ReadinessState, "unknown"), completeStr, firstNonEmpty(w.ReadinessBlocker, "none"), strings.Join(w.LoadingIndicators, ","))
	}
	if w.SiteContext != "" {
		fmt.Fprintf(&b, "Site context: %s\n", w.SiteContext)
	}
	if w.Dialogs > 0 || w.DialogText != "" {
		fmt.Fprintf(&b, "OPEN MODAL (%d): %s\n", w.Dialogs, w.DialogText)
	}
	if w.Viewport != nil {
		fmt.Fprintf(&b, "Viewport: %dx%d scroll=(%d,%d)/%dx%d\n",
			w.Viewport.Width, w.Viewport.Height, w.Viewport.ScrollX, w.Viewport.ScrollY, w.Viewport.PageWidth, w.Viewport.PageHeight)
	}
	if w.ScrollInfo != nil {
		fmt.Fprintf(&b, "Scroll: atTop=%t atBottom=%t nestedContainers=%d\n",
			w.ScrollInfo.AtTop, w.ScrollInfo.AtBottom, w.ScrollInfo.ScrollableContainers)
	}
	if w.ObservedQuery != "" {
		fmt.Fprintf(&b, "Observed query: %q\n", w.ObservedQuery)
	}
	if len(w.Memory.Constraints) > 0 || len(w.Memory.CompletedSteps) > 0 || len(w.Memory.Corrections) > 0 || len(w.Memory.ActiveTabIDs) > 1 {
		b.WriteString("[Working Memory]\n")
		if len(w.Memory.Constraints) > 0 {
			fmt.Fprintf(&b, "Constraints: %s\n", strings.Join(w.Memory.Constraints, " | "))
		}
		if len(w.Memory.CompletedSteps) > 0 {
			fmt.Fprintf(&b, "Completed steps: %s\n", strings.Join(w.Memory.CompletedSteps, " -> "))
		}
		if len(w.Memory.ActiveTabIDs) > 0 {
			fmt.Fprintf(&b, "Active tabs: %v\n", w.Memory.ActiveTabIDs)
		}
		if len(w.Memory.Corrections) > 0 {
			fmt.Fprintf(&b, "User corrections (MUST HONOR): %s\n", strings.Join(w.Memory.Corrections, " | "))
		}
		if w.Memory.CurrentStrategy != "" {
			fmt.Fprintf(&b, "Strategy: %s (ineffective=%d)\n", w.Memory.CurrentStrategy, w.Memory.IneffectiveActions)
		}
	}
	if len(w.Memory.ImmutableEntities) > 0 {
		fmt.Fprintf(&b, "Exact entities (preserve verbatim): %s\n", strings.Join(w.Memory.ImmutableEntities, ", "))
	}
	if len(w.Memory.RequiredDeliverables) > 0 {
		fmt.Fprintf(&b, "Deliverables: %s\n", strings.Join(w.Memory.RequiredDeliverables, ", "))
	}
	if len(w.Pagination) > 0 {
		fmt.Fprintf(&b, "Pagination controls: %s\n", strings.Join(w.Pagination, ", "))
	}
	if len(w.LastTabs) > 1 {
		b.WriteString("Tabs: ")
		for i, tb := range w.LastTabs {
			if i > 0 {
				b.WriteString(" | ")
			}
			mark := ""
			if tb.Active {
				mark = "*"
			}
			fmt.Fprintf(&b, "%s[%d] %s (%s)", mark, tb.ID, tb.Title, tb.Origin)
		}
		b.WriteByte('\n')
	}
	if len(w.StructuredItems) > 0 {
		intent := parseTaskIntent(w.Memory.Objective)
		var visited map[string]bool
		var missing []string
		if w.Research != nil {
			intent = w.Research.Intent
			visited = w.Research.VisitedURLs
			missing = w.Research.aggregateMissingFields()
		}
		ranked := rankBrowserRecords(w.StructuredItems, intent, visited, missing, defaultContextScoringWeights())
		b.WriteString("Structured records (ranked):\n")
		for i, rr := range ranked {
			if i >= 10 {
				break
			}
			b.WriteString(formatCompactRecord(rr.Item) + "\n")
		}
	}
	if w.Research != nil && w.Research.DiscoveredCount > 0 {
		if memStr := w.Research.CompactMemorySummary(900); memStr != "" {
			b.WriteString("Research memory:\n" + memStr)
		}
	}
	if prevSentHash != "" && prevSentHash == w.StateHash && len(w.Controls) > 0 {
		fmt.Fprintf(&b, "State unchanged (hash=%s, %d controls previously listed).\n", w.StateHash, len(w.Controls))
	} else {
		if len(w.Landmarks) > 0 {
			b.WriteString("Landmarks: ")
			for i, lm := range w.Landmarks {
				if i >= 10 {
					break
				}
				if i > 0 {
					b.WriteString(", ")
				}
				if lm.Label != "" {
					fmt.Fprintf(&b, "%s(%q:%d)", lm.Role, lm.Label, lm.Count)
				} else {
					fmt.Fprintf(&b, "%s(:%d)", lm.Role, lm.Count)
				}
			}
			b.WriteByte('\n')
		}
		if len(w.Headings) > 0 {
			b.WriteString("Headings: ")
			b.WriteString(strings.Join(w.Headings, " | "))
			b.WriteByte('\n')
		}
		if len(w.Controls) > 0 {
			b.WriteString("Controls (*=new, [id] role \"name\" context):\n")
			for _, c := range w.Controls {
				star := ""
				if c.IsNew {
					star = "*"
				}
				var tags []string
				if c.Layer != "" {
					tags = append(tags, "in "+c.Layer)
				}
				if c.Group != "" {
					tags = append(tags, "group="+c.Group)
				}
				if c.Landmark != "" {
					tags = append(tags, "lm="+c.Landmark)
				}
				if c.Kind != "" {
					tags = append(tags, "kind="+c.Kind)
				}
				if c.SearchScope != "" {
					tags = append(tags, "scope="+c.SearchScope)
				}
				if c.State != nil {
					if c.State.Expanded != nil {
						tags = append(tags, fmt.Sprintf("expanded=%t", *c.State.Expanded))
					}
					if c.State.Selected != nil && *c.State.Selected {
						tags = append(tags, "selected")
					}
					if c.State.Checked != nil {
						tags = append(tags, fmt.Sprintf("checked=%t", *c.State.Checked))
					}
					if c.State.Value != "" {
						tags = append(tags, "val="+truncateUTF8(c.State.Value, 32))
					}
				}
				if c.Description != "" {
					tags = append(tags, "desc="+truncateUTF8(c.Description, 40))
				}
				meta := ""
				if len(tags) > 0 {
					meta = " (" + strings.Join(tags, ", ") + ")"
				}
				fmt.Fprintf(&b, "%s[%s] %s %q%s\n", star, c.AutomationID, c.Role, c.Name, meta)
			}
		}
		if w.VisibleText != "" {
			fmt.Fprintf(&b, "Visible text: %s\n", truncateUTF8(w.VisibleText, 900))
		}
	}
	if w.LastPlayback != nil {
		fmt.Fprintf(&b, "Playback: playing=%t paused=%t readyState=%d time=%.1fs advancing=%t\n",
			w.LastPlayback.Playing, w.LastPlayback.Paused, w.LastPlayback.ReadyState, w.LastPlayback.CurrentTime, w.LastPlayback.Advancing)
	}
	if len(w.Memory.VerifiedFacts) > 0 {
		b.WriteString("Verified facts: " + strings.Join(w.Memory.VerifiedFacts, " ; ") + "\n")
	}
	if len(w.Memory.FailedApproaches) > 0 {
		b.WriteString("Failed approaches: ")
		for i, fa := range w.Memory.FailedApproaches {
			if i > 0 {
				b.WriteString(" | ")
			}
			fmt.Fprintf(&b, "#%d %s (%s)", fa.Approach, fa.Note, fa.Reason)
		}
		b.WriteByte('\n')
	}
	if len(w.Memory.RecentActions) > 0 {
		start := max(0, len(w.Memory.RecentActions)-6)
		b.WriteString("Recent actions:\n")
		for _, a := range w.Memory.RecentActions[start:] {
			status := "OK"
			if !a.OK {
				status = "FAIL:" + a.ErrorCode
			}
			fmt.Fprintf(&b, "- T%d/A%d %s %s -> %s (%s)\n", a.Turn, a.Approach, a.Operation, a.Target, status, a.Summary)
		}
	}
	fmt.Fprintf(&b, "Approach: %d/%d\n", w.Memory.CurrentApproach, w.Memory.MaxApproaches)
	return b.String()
}

func originOfURL(raw string) string {
	idx := strings.Index(raw, "://")
	if idx < 0 {
		return ""
	}
	rest := raw[idx+3:]
	if slash := strings.IndexByte(rest, '/'); slash >= 0 {
		return raw[:idx+3+slash]
	}
	return raw
}
