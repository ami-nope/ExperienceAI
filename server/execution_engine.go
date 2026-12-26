package main

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"sync"
)

type parallelTabSpec struct {
	URL    string `json:"url"`
	Query  string `json:"query,omitempty"`
	Target string `json:"target,omitempty"`
	Mode   string `json:"mode,omitempty"` // "extract" | "text" | "observe"
}

type parallelOpenResult struct {
	Spec  parallelTabSpec
	TabID int
	Reply commandReply
	Data  browserReplyData
	Err   error
}

// openTabsParallel opens up to 3 independent URLs in background tabs concurrently
// (no serial loop blocking on each tab's page load).
func openTabsParallel(
	ctx context.Context,
	specs []parallelTabSpec,
	execOpen func(ctx context.Context, url string) (commandReply, browserReplyData, error),
) []parallelOpenResult {
	if len(specs) == 0 {
		return nil
	}
	if len(specs) > 3 {
		specs = specs[:3]
	}
	out := make([]parallelOpenResult, len(specs))
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for i, sp := range specs {
		wg.Add(1)
		go func(idx int, spec parallelTabSpec) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				out[idx] = parallelOpenResult{Spec: spec, Err: ctx.Err()}
				return
			}
			rep, data, err := execOpen(ctx, spec.URL)
			out[idx] = parallelOpenResult{
				Spec:  spec,
				TabID: data.TabID,
				Reply: rep,
				Data:  data,
				Err:   err,
			}
		}(i, sp)
	}
	wg.Wait()
	return out
}

// searchTabsParallel runs optional per-tab search commands concurrently using explicit TabIDs.
func searchTabsParallel(
	ctx context.Context,
	tabs []parallelOpenResult,
	execSearch func(ctx context.Context, tabID int, query string) (commandReply, browserReplyData, error),
) []parallelOpenResult {
	if len(tabs) == 0 {
		return nil
	}
	out := make([]parallelOpenResult, len(tabs))
	copy(out, tabs)
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for i, tb := range out {
		if tb.Err != nil || !tb.Reply.OK || tb.TabID <= 0 || strings.TrimSpace(tb.Spec.Query) == "" {
			continue
		}
		wg.Add(1)
		go func(idx int, item parallelOpenResult) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				out[idx].Err = ctx.Err()
				return
			}
			rep, data, err := execSearch(ctx, item.TabID, item.Spec.Query)
			out[idx].Reply = rep
			out[idx].Data = data
			out[idx].Err = err
		}(i, tb)
	}
	wg.Wait()
	return out
}

// closeTabsParallel closes up to 3 temporary agent-created tabs concurrently.
func closeTabsParallel(
	ctx context.Context,
	tabIDs []int,
	execClose func(ctx context.Context, tabID int) (commandReply, browserReplyData, error),
) {
	if len(tabIDs) == 0 {
		return
	}
	sem := make(chan struct{}, 3)
	var wg sync.WaitGroup
	for _, id := range tabIDs {
		if id <= 0 {
			continue
		}
		wg.Add(1)
		go func(tabID int) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			_, _, _ = execClose(ctx, tabID)
		}(id)
	}
	wg.Wait()
}

var (
	multiSiteOpenRe     = regexp.MustCompile(`(?i)\b(?:open|visit|launch|load|compare|check|research|search)\b`)
	multiSiteSearchRe   = regexp.MustCompile(`(?i)^\s*(?:search|find|look\s+up|compare)\s+(?:for\s+)?(.+?)\s+(?:on|across|in)\s+`)
	multiSiteResearchRe = regexp.MustCompile(`(?i)\b(?:compare|summarize|summarise|research|investigate|difference|vs\.?|versus|read|extract|check)\b`)
	multiSiteKeepOpenRe = regexp.MustCompile(`(?i)\b(?:keep\s+.*open|in\s+(?:separate\s+)?tabs|in\s+new\s+tabs)\b`)
)

// detectMultiSiteParallelGoal recognizes deterministic requests spanning 2-3 distinct
// registered websites (e.g. "open github, wikipedia and reddit" or "search rust on github and wikipedia").
func detectMultiSiteParallelGoal(objective string) (sites []siteEntry, query string, isResearch bool, keepOpen bool, ok bool) {
	cleaned := strings.TrimSpace(localHandoffStripRe.ReplaceAllString(objective, ""))
	if cleaned == "" || !multiSiteOpenRe.MatchString(cleaned) {
		return nil, "", false, false, false
	}
	if loc := multiSiteSearchRe.FindStringSubmatchIndex(cleaned); len(loc) == 4 {
		q := strings.TrimSpace(strings.Trim(cleaned[loc[2]:loc[3]], `"'`))
		if q != "" && len(q) <= 120 && !containsCredentialKeyword(q) {
			query = q
		}
		// Extract sites only from the clause AFTER "on|across|in" so site names in the query don't false-match.
		sites = extractMentionedSites(cleaned[loc[1]:], 3)
	} else {
		stripped := quotedSpanRe.ReplaceAllString(cleaned, " ")
		stripped = searchClauseStripRe.ReplaceAllString(stripped, " ")
		sites = extractMentionedSites(stripped, 3)
	}
	if len(sites) < 2 {
		return nil, "", false, false, false
	}
	isResearch = multiSiteResearchRe.MatchString(cleaned)
	keepOpen = !isResearch || multiSiteKeepOpenRe.MatchString(cleaned)
	return sites, query, isResearch, keepOpen, true
}

func buildParallelSpecsForSites(sites []siteEntry, query string, isResearch bool) []parallelTabSpec {
	specs := make([]parallelTabSpec, 0, len(sites))
	mode := "observe"
	if isResearch {
		mode = "extract"
	}
	for _, s := range sites {
		targetURL := s.URL
		tabQuery := ""
		if query != "" {
			if searchURL, ok := buildSiteSearchURL(s, query); ok {
				targetURL = searchURL
			} else {
				tabQuery = query
			}
		}
		specs = append(specs, parallelTabSpec{
			URL:   targetURL,
			Query: tabQuery,
			Mode:  mode,
		})
	}
	return specs
}

// isIneffectiveMutation detects actions that failed with a recoverable error OR
// reported OK without changing semantic state, navigation generation, or URL.
func isIneffectiveMutation(
	op string,
	reply commandReply,
	data browserReplyData,
	prevURL, prevSemanticVer string,
	prevNavGen int,
	world *browserWorldState,
) (bool, string) {
	switch op {
	case "click_element", "search", "insert_text", "select_option", "expand_element":
	default:
		return false, ""
	}
	if !reply.OK {
		switch reply.ErrorCode {
		case "dom_element_not_found", "action_verification_failed", "stale_observation", "query_mismatch":
			return true, firstNonEmpty(reply.ErrorCode, "action_failed")
		}
		return false, ""
	}
	if world == nil {
		return false, ""
	}
	if data.Changed != nil && *data.Changed {
		return false, ""
	}
	if prevURL != "" && world.URL != "" && world.URL != prevURL {
		return false, ""
	}
	if prevNavGen > 0 && world.NavigationGeneration > 0 && world.NavigationGeneration != prevNavGen {
		return false, ""
	}
	if prevSemanticVer != "" && world.SemanticStateVersion != "" && world.SemanticStateVersion == prevSemanticVer {
		return true, "no_semantic_state_change"
	}
	return false, ""
}

func safeBuildFallbackSearchURL(c taskClassification, query string) (string, bool) {
	q := strings.TrimSpace(query)
	if q == "" || c.TargetSite == "" {
		return "", false
	}
	site, ok := lookupSiteByURL(c.TargetSite)
	if !ok {
		return "", false
	}
	return buildSiteSearchURL(site, q)
}

var (
	corrSearchRe = regexp.MustCompile(`(?i)\b(?:search|find|instead|look\s+for|switch\s+to|change\s+to|show)\b`)
	corrPlayRe   = regexp.MustCompile(`(?i)\b(?:play|pause|stop\s+playing|speed|2x|1\.5x)\b`)
	corrSiteRe   = regexp.MustCompile(`(?i)\b(?:go\s+to|open|on\s+[a-z0-9]+|different\s+site)\b`)
)

// resetAffectedMilestones resets ONLY milestones affected by a mid-task user
// correction, preserving unrelated already-verified progress.
func resetAffectedMilestones(cp *taskCheckpoint, correction string) {
	if cp == nil {
		return
	}
	affectSearch := corrSearchRe.MatchString(correction)
	affectPlay := corrPlayRe.MatchString(correction)
	affectSite := corrSiteRe.MatchString(correction)
	for i := range cp.Milestones {
		id := strings.ToLower(cp.Milestones[i].Name)
		switch {
		case affectSearch && (strings.Contains(id, "search") || strings.Contains(id, "match") || strings.Contains(id, "destination")):
			cp.Milestones[i].Status = "pending"
		case affectPlay && (strings.Contains(id, "play") || strings.Contains(id, "speed")):
			cp.Milestones[i].Status = "pending"
		case affectSite && (strings.Contains(id, "site") || strings.Contains(id, "destination")):
			cp.Milestones[i].Status = "pending"
		}
	}
	cp.NextGoal = truncateUTF8(correction, 200)
}

// applyMidTaskCorrections drains any queued mid-task user corrections, updates
// Working Memory constraints, resets only affected milestones, and signals the
// agent loop to abort the stale batch and replan.
func applyMidTaskCorrections(
	task *visualTask,
	world *browserWorldState,
	cp *taskCheckpoint,
	inspector *agentInspectorStore,
	taskID string,
	objective *string,
	c *taskClassification,
) bool {
	if task == nil || world == nil {
		return false
	}
	corrections := task.drainCorrections()
	if len(corrections) == 0 {
		return false
	}
	for _, corr := range corrections {
		clean := sanitizeUntrustedBrowserText(corr, 280)
		if clean == "" {
			continue
		}
		world.Memory.Corrections = append(world.Memory.Corrections, clean)
		if len(world.Memory.Corrections) > 6 {
			world.Memory.Corrections = world.Memory.Corrections[len(world.Memory.Corrections)-6:]
		}
		newConstraints := extractTaskConstraints(clean)
		if len(newConstraints) > 0 {
			world.Memory.Constraints = mergeTaskConstraints(world.Memory.Constraints, newConstraints)
		}
		if objective != nil {
			*objective = *objective + "\n[User correction]: " + clean
		}
		if c != nil {
			if corrSearchRe.MatchString(clean) {
				c.SearchQuery = ""
			}
			if newSite, ok := matchPrimarySiteInText(clean); ok && corrSiteRe.MatchString(clean) {
				c.TargetSite = newSite.URL
				c.SiteName = newSite.Name
				world.AuthorizedOrigin = originOfURL(newSite.URL)
			}
		}
		resetAffectedMilestones(cp, clean)
		world.RepeatedActions = make(map[string]int)
		world.Memory.ConsecutiveNoProgress = 0
		if inspector != nil && taskID != "" {
			inspector.recordStep(taskID, inspectorStep{
				Label:           "Mid-task correction",
				Operation:       "user_correction",
				OK:              true,
				RouteReason:     "interruption_replan",
				ExpectedOutcome: "replan_affected_steps",
				ObservedOutcome: clean,
			})
		}
	}
	return true
}

// verifyOutcomeConstraints checks that the final answer reflects explicit Working
// Memory constraints (e.g. exclusions/corrections) before reporting success.
func verifyOutcomeConstraints(world *browserWorldState, res, ev string) string {
	if world == nil {
		return ""
	}
	combined := strings.ToLower(res + " " + ev)
	// Require every mid-task user correction to be addressed with non-trivial grounded content.
	if len(world.Memory.Corrections) > 0 && len(strings.TrimSpace(res)) < 8 {
		return "Final response is too brief to confirm mid-task user correction."
	}
	for _, con := range world.Memory.Constraints {
		if strings.HasPrefix(strings.ToLower(con), "count:") {
			// Skip strict count enforcement when research memory hasn't tracked list items.
			continue
		}
		if strings.HasPrefix(strings.ToLower(con), "budget:") {
			if !strings.ContainsAny(combined, "0123456789") && (world.Research == nil || world.Research.DiscoveredCount == 0) {
				return fmt.Sprintf("Final answer lacks price/numeric evidence for constraint (%s).", con)
			}
		}
	}
	return ""
}
