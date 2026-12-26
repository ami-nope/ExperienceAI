package main

import (
	"errors"
	"fmt"
	"math"
	"regexp"
	"strings"
)

var restrictedMediaAction = regexp.MustCompile(`(?i)\b(?:read.only|stop before|(?:never|don['’]?t|do not|without|no)\s+(?:click|press|select|search|submit|play|watch|change|interact))`)
var mediaChrome = regexp.MustCompile(`(?i)\b(?:profiles?|account|settings|manage|kids|locked|pin|add|delete|payment|buy|rent|subscribe|trailer|preview)\b`)
var protectedModalTextRe = regexp.MustCompile(`(?i)\b(?:sign\s*in|log\s*in|password|captcha|verify\s+you\s+are\s+human|payment|billing|who'?s\s+watching|manage\s+profiles|are\s+you\s+sure|confirm\s+(?:purchase|order|delete|payment))\b`)
var safeModalCloseLabelRe = regexp.MustCompile(`(?i)^(?:close|dismiss|not now|no thanks|skip|back|exit|close modal|close dialog|close preview)$`)

func isProtectedModalText(text string) bool {
	return protectedModalTextRe.MatchString(text)
}

// Compare whole titles only. Normalize punctuation and sequel numbers
// ("Dune: Part Two" == "Dune part 2"), support exact multi-word initialisms
// ("BB" == "Breaking Bad"), and tolerate a single small speech/typo edit on
// same-word-count multi-word titles without accepting extra-word titles like
// "El Camino: A Breaking Bad Movie".
var (
	mediaPunctRe = regexp.MustCompile(`[:\-–—'’!?.,]+`)
	mediaNumWord = map[string]string{
		"one": "1", "two": "2", "three": "3", "four": "4", "five": "5",
		"six": "6", "seven": "7", "eight": "8", "nine": "9", "ten": "10",
		"ii": "2", "iii": "3", "iv": "4", "v": "5", "vi": "6", "vii": "7", "viii": "8", "ix": "9",
	}
)

func mediaLabel(s string) string {
	cleaned := mediaPunctRe.ReplaceAllString(strings.ToLower(s), " ")
	fields := strings.Fields(cleaned)
	for i, w := range fields {
		if d, ok := mediaNumWord[w]; ok {
			fields[i] = d
		}
	}
	return strings.Join(fields, " ")
}

func mediaMatch(query, label string) int {
	q, l := mediaLabel(query), mediaLabel(label)
	if q == "" || l == "" {
		return 0
	}
	if q == l {
		return 2
	}
	a, b := strings.Fields(q), strings.Fields(l)
	// Exact initialism match (e.g. "BB" -> "Breaking Bad", never extra-word titles).
	if len(a) == 1 && len(a[0]) >= 2 && len(a[0]) == len(b) && len(b) >= 2 {
		matchInit := true
		for i, w := range b {
			if len(w) == 0 || w[0] != a[0][i] {
				matchInit = false
				break
			}
		}
		if matchInit {
			return 1
		}
	}
	if len(a) < 2 || len(a) != len(b) {
		return 0
	}
	changes := 0
	for i, w := range a {
		if w == b[i] {
			continue
		}
		if strings.HasSuffix(w, "in") && len(w) >= 4 && w+"g" == b[i] {
			changes++
			continue
		}
		if len(w) >= 4 && len(b[i]) >= 4 && editDistanceOne(w, b[i]) {
			changes++
			continue
		}
		return 0
	}
	if changes == 1 {
		return 1
	}
	return 0
}
func mediaCandidates(q string, controls []browserElementData) []browserElementData {
	best := 0
	var matches []browserElementData
	for _, el := range controls {
		if !el.Enabled || el.AutomationID == "" || el.Region == "chrome" || el.Kind == "profile" || strings.HasPrefix(el.Kind, "search") || el.Role == "textbox" || el.Role == "searchbox" || mediaChrome.MatchString(el.Name) {
			continue
		}
		score := mediaMatch(q, el.Name)
		if score == 0 || score < best {
			continue
		}
		if score > best {
			matches = nil
			best = score
		}
		matches = append(matches, el)
	}
	return matches
}

type mediaDispatch func(command, string, string) (commandReply, browserReplyData, bool, error)
type mediaPicker func(string, []browserElementData, bool) (string, *browserElementData, bool)

// mediaStepError wraps a deterministic media step failure with a Phase 2.1
// outcomeClass so the unified orchestrator knows whether recovery is safe.
type mediaStepError struct {
	Class outcomeClass
	Step  string
	Cause error
}

func (e *mediaStepError) Error() string { return e.Cause.Error() }
func (e *mediaStepError) Unwrap() error { return e.Cause }

func wrapMediaErr(cls outcomeClass, step string, err error) error {
	if err == nil {
		return nil
	}
	return &mediaStepError{Class: cls, Step: step, Cause: err}
}

// A media request has bounded, independently verifiable postconditions. Do not
// let a missing player, authorization or title trigger open-ended exploration.
func runMediaSteps(c taskClassification, w *browserWorldState, cp *taskCheckpoint, exec mediaDispatch, pick mediaPicker) (string, error) {
	stale := errors.New("The result changed again. Choose the title in the tab.")
	sameSite := func() bool { return c.TargetSite == "" || originHostMatches(w.URL, c.TargetSite) }
	if !sameSite() {
		return "", wrapMediaErr(outcomePermissionFailure, "site_check", errors.New("Requested site not verified. Check the authorized tab."))
	}
	call := func(cmd command, provider string) (browserReplyData, error) {
		rep, d, attempted, err := exec(cmd, "milestone_"+cmd.Operation, provider)
		if err != nil {
			cls := classifyExecutionOutcome(false, attempted, "", err.Error(), err)
			return d, wrapMediaErr(cls, cmd.Operation, err)
		}
		if !rep.OK {
			if rep.ErrorCode == "stale_observation" {
				return d, wrapMediaErr(outcomeStaleObservation, cmd.Operation, stale)
			}
			cls := classifyExecutionOutcome(false, true, rep.ErrorCode, rep.Message, nil)
			return d, wrapMediaErr(cls, cmd.Operation, errors.New(firstNonEmpty(rep.Message, "Browser could not verify "+cmd.Operation)))
		}
		if !sameSite() {
			return d, wrapMediaErr(outcomePermissionFailure, cmd.Operation, errors.New("Site changed during playback setup. Check the authorized tab."))
		}
		return d, nil
	}
	verified := func(op, key, detail string) {
		cp.CompletedSteps = append(cp.CompletedSteps, "browser_dom_action:"+op)
		setMilestone(cp, key, "verified", detail)
		cp.LastVerifiedState = detail
		w.Memory.addFact(detail)
	}
	leftmost := strings.EqualFold(c.ProfileName, "leftmost")
	anyProfile := strings.EqualFold(c.ProfileName, "any")
	profileOK := func() bool {
		return !leftmost && w.ActiveProfile != "" && (anyProfile || strings.EqualFold(w.ActiveProfile, c.ProfileName))
	}
	if c.ProfileName != "" && !profileOK() {
		target := c.ProfileName
		if anyProfile {
			for _, el := range w.Controls {
				if el.Enabled && el.Kind == "profile" && el.Region != "chrome" && !mediaChrome.MatchString(el.Name) && el.Name != "" {
					target = el.Name
					break
				}
			}
		}
		d, err := call(command{Operation: "select_profile", Target: target}, "none")
		if err != nil {
			return "", err
		}
		// Geometry is local to the content script. Require an explicit selection
		// result, never infer "leftmost" from DOM order or an existing profile.
		if leftmost && (d.OutcomeSummary != "Verified selected profile" || d.ActiveProfile == "" || d.ObservationID == "") ||
			!leftmost && !profileOK() {
			return "", errors.New("Profile selection unverified. Select an available profile in the tab.")
		}
		verified("select_profile", "profile_active", "Verified profile selection")
	} else if c.ProfileName != "" {
		setMilestone(cp, "profile_active", "verified", "Requested profile already active")
	}
	title := c.SearchQuery
	var detailsTitle string
	if title != "" {
		if containsCredentialKeyword(title) {
			return "", errors.New("Sensitive search blocked.")
		}
		// A verified detail page can be reused. Never infer a match from one shared word.
		onTitle := func() bool {
			if isSearchResultsPage(browserReplyData{PageTitle: w.Title, PageURL: w.URL}) {
				return false
			}
			for _, sep := range []string{" - ", " | ", " — "} {
				if mediaMatch(title, strings.SplitN(w.Title, sep, 2)[0]) > 0 {
					return true
				}
			}
			return false
		}
		if !onTitle() {
			if !isSearchResultsPage(browserReplyData{PageTitle: w.Title, PageURL: w.URL}) || !strings.EqualFold(w.ObservedQuery, title) {
				// Dismiss any stale non-sensitive preview/details modal or leave a player page before searching.
				onWatch := strings.Contains(strings.ToLower(w.URL), "/watch/")
				if w.Dialogs > 0 && !isProtectedModalText(w.DialogText) && !strings.Contains(strings.ToLower(w.DialogText), mediaLabel(title)) {
					var closeEl *browserElementData
					for i := range w.Controls {
						el := &w.Controls[i]
						if !el.Enabled || el.Layer != "dialog" || containsCredentialKeyword(el.Name) || mediaChrome.MatchString(el.Name) {
							continue
						}
						if safeModalCloseLabelRe.MatchString(strings.TrimSpace(el.Name)) {
							closeEl = el
							break
						}
					}
					if closeEl != nil {
						_, _ = call(command{Operation: "click_element", Target: closeEl.Name, ElementID: closeEl.AutomationID, ObservationID: w.ObservationID}, "none")
					} else {
						_, _ = call(command{Operation: "press_allowed_key", Key: "Escape"}, "none")
					}
					if (w.Dialogs > 0 || onWatch) && c.TargetSite != "" {
						_, _ = call(command{Operation: "navigate", URL: c.TargetSite}, "none")
					}
				} else if w.Dialogs == 0 && onWatch && c.TargetSite != "" {
					_, _ = call(command{Operation: "navigate", URL: c.TargetSite}, "none")
				}
				d, err := call(command{Operation: "search", Query: title}, "none")
				if err != nil {
					return "", err
				}
				if d.ObservedQuery != "" && !verifyObservedSearchQuery(title, d.ObservedQuery) {
					return "", errors.New("Search field does not match the requested query.")
				}
				setMilestone(cp, "search_ready", "verified", "Search field available")
				verified("search", "search_submitted", "Searched for "+title)
			} else {
				setMilestone(cp, "search_ready", "verified", "Search results available")
				setMilestone(cp, "search_submitted", "verified", "Matching query already active")
			}
			if !onTitle() {
				matches := mediaCandidates(title, w.Controls)
				if len(matches) == 0 {
					if _, err := call(command{Operation: "wait_for_condition", Condition: "control_appears", Target: title, TimeoutMs: 2800}, "none"); err != nil {
						return "", err
					}
					matches = mediaCandidates(title, w.Controls)
				}
				var target *browserElementData
				provider := "none"
				if len(matches) == 1 {
					target = &matches[0]
				} else if len(matches) > 1 && len(matches) <= 10 {
					_, target, _ = pick("Select the matching title "+title, matches, false)
					provider = "decisions"
				}
				if target == nil || w.ObservationID == "" {
					return "", wrapMediaErr(outcomeMissingTarget, "select_result", errors.New("No unique matching result. Check the title or select the result in the tab."))
				}
				title = target.Name
				before := w.URL
				tab, doc, obs, profile := w.TabID, w.DocumentID, w.ObservationID, w.ActiveProfile
				click := func(el browserElementData) (browserReplyData, error) {
					return call(command{Operation: "click_element", Target: el.Name, ElementID: el.AutomationID, ObservationID: w.ObservationID}, provider)
				}
				d, err := click(*target)
				// Only this pre-dispatch rejection proves no click was delivered.
				// Rebind once on the same results page, never after an uncertain outcome.
				if errors.Is(err, stale) {
					cp.RecoveryAttempts++
					cp.FailedActions = append(cp.FailedActions, "click_element: stale_observation")
					fresh, readErr := call(command{Operation: "wait_for_condition", Condition: "control_appears", Target: title, TimeoutMs: 2500}, "none")
					if readErr != nil {
						return "", readErr
					}
					next := mediaCandidates(title, w.Controls)
					if w.URL != before || w.TabID != tab || w.DocumentID != doc || w.ObservationID == "" || w.ObservationID == obs ||
						w.ActiveProfile != profile || fresh.ObservedQuery != "" && !strings.EqualFold(fresh.ObservedQuery, c.SearchQuery) ||
						len(next) != 1 || mediaLabel(next[0].Name) != mediaLabel(title) || next[0].Role != target.Role || next[0].Link != target.Link || next[0].Group != target.Group || next[0].Layer != target.Layer || next[0].Region != target.Region {
						return "", errors.New("The search result changed. Select the intended title in the tab.")
					}
					d, err = click(next[0])
				}
				if err != nil {
					var failure *mediaStepError
					if !errors.As(err, &failure) || (failure.Class != outcomeUnknownExecution && failure.Class != outcomePostconditionUnsatisfied) {
						return "", err
					}
					// The card may already have opened. Read once, never repeat
					// this click or let a planner try a different card.
					cp.RecoveryAttempts++
					cp.FailedActions = append(cp.FailedActions, "click_element: reconcile")
					fresh, readErr := call(command{Operation: "observe"}, "none")
					if readErr != nil {
						return "", readErr
					}
					if w.TabID != tab || w.ActiveProfile != profile || w.ObservationID == obs || w.ObservationID == "" ||
						(!onTitle() && (fresh.World == nil || fresh.World.Dialogs == 0)) {
						return "", wrapMediaErr(outcomeUnknownExecution, "click_element", errors.New("Title did not open verifiably. The click was not repeated."))
					}
					d = fresh
				}
				if (d.World != nil && d.World.Dialogs > 0) || !onTitle() {
					// A details dialog may keep the search path and document title.
					// Inspect it without repeating the card click or accepting a background player.
					details, readErr := call(command{Operation: "wait_for_condition", Condition: "media_ready", Target: title, TimeoutMs: 4200}, "none")
					if readErr != nil {
						return "", readErr
					}
					if details.OutcomeSummary != "Playback available for "+title || tab != w.TabID || profile != w.ActiveProfile {
						return "", errors.New("Could not verify a playback control for the selected title.")
					}
					detailsTitle = title
				}
				setMilestone(cp, "match_identified", "verified", title)
				verified("click_element", "destination_opened", "Opened "+title)
			}
		}
	}
	var playback *browserPlayback
	advancing := func(p *browserPlayback) bool { return p != nil && p.Playing && p.Advancing && !p.Paused }
	if c.WantsPlay {
		d, err := call(command{Operation: "play_media", Target: "Play", Query: detailsTitle}, "none")
		if err != nil {
			return "", err
		}
		playback = d.Playback
		if !advancing(playback) {
			return "", wrapMediaErr(outcomePostconditionUnsatisfied, "play_media", errors.New("Playback is not advancing. Check the player or start it manually."))
		}
		verified("play_media", "playback_started", "Playback advancing")
	}
	msg := "Playing " + firstNonEmpty(title, "media")
	if c.PlaybackRate > 0 {
		if playback == nil || math.Abs(playback.PlaybackRate-c.PlaybackRate) > .005 {
			d, err := call(command{Operation: "set_playback_rate", Rate: c.PlaybackRate}, "none")
			if err != nil {
				return "", err
			}
			playback = d.Playback
			if playback == nil || math.Abs(playback.PlaybackRate-c.PlaybackRate) > .005 || c.WantsPlay && !advancing(playback) {
				return "", wrapMediaErr(outcomePostconditionUnsatisfied, "set_playback_rate", errors.New("Requested speed not verified on the player. Check playback controls."))
			}
			verified("set_playback_rate", "playback_rate", fmt.Sprintf("Verified %gx speed", playback.PlaybackRate))
		} else {
			setMilestone(cp, "playback_rate", "verified", fmt.Sprintf("Observed %gx speed", playback.PlaybackRate))
		}
		if !c.WantsPlay {
			msg = "Playback speed set"
		}
		msg += fmt.Sprintf(" at %gx", playback.PlaybackRate)
	}
	return msg + ".", nil
}
