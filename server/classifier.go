package main

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type taskKind string

const (
	taskKindNativeCommand   taskKind = "native_command"
	taskKindNativeRoutine   taskKind = "native_routine"
	taskKindCalculator      taskKind = "calculator"
	taskKindGeminiReasoning taskKind = "gemini_reasoning"
	taskKindComplexBrowser  taskKind = "complex_browser"
	taskKindVisualAutopilot taskKind = "visual_autopilot"
)

const (
	nativeCommandDeadline = 5 * time.Second
	nativeRoutineDeadline = 30 * time.Second
	calculatorDeadline    = 12 * time.Second
	geminiTaskDeadline    = 60 * time.Second
)

var (
	mixedIntent           = regexp.MustCompile(`(?i)\b(?:mixed[- ]mode|hybrid[- ]mode|using (?:the )?(?:buttons|controls)|on[- ]screen buttons)\b`)
	noKeys                = regexp.MustCompile(`(?i)\b(?:do not|don['\x{2019}]?t|never|avoid|without|no|must not)\s+(?:(?:use|using|the|any)\s+)*(?:keyboard|keys?|hotkeys?|shortcuts?|typing|type text)\b`)
	noPointer             = regexp.MustCompile(`(?i)\b(?:do not|don['\x{2019}]?t|never|avoid|without|no|must not)\s+(?:(?:use|using|the|any|physical)\s+)*(?:mouse|pointer|clicks?|clicking)\b`)
	noArithmetic          = regexp.MustCompile(`(?i)\b(?:do not|don['\x{2019}]?t|never|avoid|without|no|must not)\s+(?:(?:use|using|the|any)\s+)*(?:native arithmetic|calculator_action|native calculator|native calculation)\b`)
	liveRead              = regexp.MustCompile(`(?i)\b(?:read|tell|check|verify|report|what|value|number|inspect|confirm|find|identify|describe)\b`)
	noSemantic            = regexp.MustCompile(`(?i)\b(?:do not|don['\x{2019}]?t|never|avoid|without|no|must not|cannot|forbid)\b[^.;\n]{0,65}?\b(?:ui[- ]?automation|uia|accessibility|accessible controls?|semantic(?: controls?)?|element ids?)\b`)
	noVisual              = regexp.MustCompile(`(?i)\b(?:do not|don['\x{2019}]?t|never|avoid|without|no|must not)\b(?:\s+(?:use|using|take|taking|any|the|a))*\s+(?:screenshots?|screen capture|visual grounding|pixel coordinates?)\b`)
	screenshotQuery       = regexp.MustCompile(`(?i)\bscreenshots?\b`)
	calculatorReadPattern = regexp.MustCompile(`(?i)^\s*(?:read\s+(?:the\s+)?calculator|tell\s+me\s+(?:the\s+)?number\s+displayed\s+in\s+(?:the\s+)?calculator|observe\s+(?:the\s+)?calculator(?:\s+without\s+clicking\s+anything)?)\s*[.!?]*\s*$`)
	visualOnlyPattern     = regexp.MustCompile(`(?i)\b(visual[- ]only|pure\s+visual|screenshots?\s+only|using\s+screenshots?|without\s+native\s+arithmetic|visual\s+diagnostic)\b`)
	semanticOnlyPattern   = regexp.MustCompile(`(?i)\b(semantic\s+(?:controls?|interaction|calculator|mode|workflow|execution|task|steps?|grounding|elements?)|accessible\s+controls?|ui\s+automation|uia|element[_\s-]?ids?|select\s+the\s+actual\s+.+\s+controls?)\b`)
	calculatorExprPattern = regexp.MustCompile(`(?i)(?:(?:open|launch|start|use)\s+(?:the\s+)?calculator\s+(?:and|to)\s+(?:calculate|compute|solve|evaluate|type|do)\s+([0-9.]+(?:\s*(?:[+\-*/%×÷x]|into|times|multiplied\s+by|divided\s+by|plus|minus)\s*[0-9.]+)+)|(?:calculate|compute|evaluate|solve)\s+([0-9.]+(?:\s*(?:[+\-*/%×÷x]|into|times|multiplied\s+by|divided\s+by|plus|minus)\s*[0-9.]+)+)(?:\s+(?:on|in|using|with)\s+(?:the\s+)?calculator)?|(?:calculator|what(?:'s|\s+is))\s+([0-9.]+(?:\s*(?:[+\-*/%×÷x]|into|times|multiplied\s+by|divided\s+by|plus|minus)\s*[0-9.]+)+)(?:\s+(?:on|in|using|with)\s+(?:the\s+)?calculator)?|multiply\s+([0-9.]+)\s+(?:by|times|into)\s+([0-9.]+)(?:\s+(?:on|in|using|with)\s+(?:the\s+)?calculator)?)`)
	complexBrowserPattern = regexp.MustCompile(`(?i)\b(netflix|prime\s+video|disney\+|hotstar|hulu|youtube|twitch|chatgpt|wikipedia)\b.*\b(and|profile|select|pick|choose|click|play|search|watch|continue|scroll|navigate|sign|find|glossary|section|show)\b|\b(in\s+(?:chrome|edge|brave|firefox)|open\s+(?:a\s+)?(?:website|webpage|page)\s+and|go\s+to\s+\S+\s+and)\b|\bselect\s+(?:my\s+|the\s+)?(?:[A-Za-z0-9 _-]{2,24}\s+)?profile\b|\bwho'?s\s+watching\b`)
	browserReadTitle      = regexp.MustCompile(`(?i)^\s*(?:please\s+)?(?:what(?:'s|\s+is)\s+(?:the\s+)?title\s+of\s+(?:the\s+|this\s+)?(?:current\s+)?(?:webpage|web\s*page|page)|(?:read|get|show|report|tell\s+me)\s+(?:the\s+)?(?:current\s+)?(?:webpage|web\s*page|page)\s+title|current\s+page\s+title)\s*[.!?]*\s*$`)
	browserReadHeadings   = regexp.MustCompile(`(?i)\bread\s+(?:the\s+|this\s+)?(?:current\s+)?(?:webpage|web\s*page|page)\b.*\b(?:title|headings?|sections?)\b|\b(?:report|list|get)\s+(?:the\s+)?(?:page\s+)?title\s+and\s+(?:first\s+(?:one|two|three|four|five|six|seven|eight|nine|ten|\d+)\s+)?(?:section\s+)?headings?\b|^\s*(?:please\s+)?(?:read|list|show|get)\s+(?:the\s+)?(?:first\s+(?:one|two|three|four|five|six|seven|eight|nine|ten|\d+)\s+)?(?:section\s+)?headings?(?:\s+(?:of|on|in)\s+(?:the\s+|this\s+)?(?:current\s+)?(?:webpage|web\s*page|page))?\s*[.!?]*\s*$`)
	browserHeadingLimit   = regexp.MustCompile(`(?i)\bfirst\s+(one|two|three|four|five|six|seven|eight|nine|ten|\d+)\s+(?:section\s+)?headings?\b`)
	browserReadArticle    = regexp.MustCompile(`(?i)^\s*(?:please\s+)?read\s+(?:the\s+|this\s+)?(?:current\s+)?(?:article|webpage|web\s*page|page)(?:\s+text)?\s*[.!?]*\s*$`)
	browserFindSection    = regexp.MustCompile(`(?i)^\s*(?:please\s+)?(?:find|go\s+to|jump\s+to|locate)\s+(?:the\s+)?([A-Za-z0-9][A-Za-z0-9 _-]{1,48})\s+section(?:\s+(?:of|on|in)\s+(?:the\s+|this\s+)?(?:current\s+)?(?:webpage|web\s*page|page))?\s*[.!?]*\s*$`)
	browserGoBackPattern  = regexp.MustCompile(`(?i)^\s*(?:please\s+)?(?:go\s+back|navigate\s+back|back\s+(?:a\s+)?page)\s*[.!?]*\s*$`)
	browserGoFwdPattern   = regexp.MustCompile(`(?i)^\s*(?:please\s+)?(?:go\s+forward|navigate\s+forward|forward\s+(?:a\s+)?page)\s*[.!?]*\s*$`)
	browserOrdinalPattern = regexp.MustCompile(`(?i)^\s*(?:please\s+)?(?:open|click|select|pick)(?:\s+on)?\s+(?:the\s+)?(first|second|third|fourth|fifth|1st|2nd|3rd|4th|5th)\s+(?:one|item|option)\s*[.!?]*\s*$`)
	browserListTabs       = regexp.MustCompile(`(?i)^\s*(?:please\s+)?(?:list|show)\s+(?:my\s+|all\s+)?(?:open\s+|authorized\s+)?(?:browser\s+)?tabs\s*[.!?]*\s*$`)
	browserSwitchTabName  = regexp.MustCompile(`(?i)^\s*(?:please\s+)?(?:switch|go|change)\s+to\s+(?:the\s+)?([A-Za-z0-9][A-Za-z0-9 ._-]{1,64})\s+tab\s*[.!?]*\s*$`)
	browserPlayPattern          = regexp.MustCompile(`(?i)\b(?:play|watch)\s+[A-Za-z0-9]|\bstart\s+(?:playing\s+it|playback)\b|\b(?:and|then)\s+(?:play|watch)[.!?]*\s*$`)
	browserShowPattern          = regexp.MustCompile(`(?i)\b(?:show(?:'s)?\s+page|open\s+the\s+show|open\s+(?:the|that|this)\s+(?:matching\s+)?article|open\s+(?:the\s+)?first\s+result|title\s+page|details\s+page)\b`)
	explicitBrowserMediaPattern = regexp.MustCompile(`(?i)^\s*(?:please\s+)?(?:play|watch|search(?:\s+for)?|find|open|continue)\s+(.+?)\s+(?:on|in)\s+([A-Za-z0-9.+() ]{2,40}?)\s*[.!?]*\s*$`)
	complexSiteVerbPattern      = regexp.MustCompile(`(?i)\b(?:and|then|click|select|pick|choose|profile|play|watch|search|find|read|check|compare|order|add\s+to\s+cart|book|track|message|dm|dms|send|reply|post|submit|filter|sort|scroll|summarize|list|status|price|prices|score|scores|match|matches|live|deploy|deployment|logs|section|glossary|article|repo|repos|repositories|issue|issues|pull\s+request|pull\s+requests|pr|prs|latest|top|best|cheapest|unread|today|tonight|upcoming|leaderboard|stats)\b`)
	contextPlayPattern          = regexp.MustCompile(`(?i)^\s*(?:please\s+)?(?:play|watch)\s+(?:the\s+)?(.+?)\s*[.!?]*\s*$`)
	contextSearchPattern        = regexp.MustCompile(`(?i)^\s*(?:please\s+)?search(?:\s+for)?\s+(.+?)\s*[.!?]*\s*$`)
	contextProfilePattern       = regexp.MustCompile(`(?i)^\s*(?:please\s+)?(?:select|pick|choose|switch\s+to)\s+(?:my\s+|the\s+)?(?:profile\s+)?["']?([A-Za-z0-9_-]{2,24})["']?(?:\s+profile)?\s*[.!?]*\s*$`)
	leftProfilePattern = regexp.MustCompile(`(?i)\b(?:select|choose|pick)\s+(?:the\s+)?(?:leftmost\s+profile|first\s+profile(?:\s+from\s+(?:the\s+)?left)?)\b`)
	directPageAction = regexp.MustCompile(`(?i)^(?:please\s+)?(click|hover)(?:\s+(?:on|over))?\s+(?:the\s+)?["']?([\pL\pN][\pL\pN _-]{0,60}?)["']?(?:\s+(?:button|link))?(\s+(?:on|in)\s+(?:(?:the|this|current)\s+)?(?:browser|page|tab|chrome|edge|brave))?[.!?]*$`)
	directPageExclusion = regexp.MustCompile(`(?i)\b(?:then|and|after|before|without|never|except|not|if|unless|on|in|from|desktop|windows|calculator|taskbar|start menu)\b`)
	browserClickPattern         = regexp.MustCompile(`(?i)\bclick\s+(?:on\s+)?(?:the\s+)?["']?([A-Za-z0-9][A-Za-z0-9 _-]{0,60})["']?(?:\s+(?:button|link|and|then)\b|[,.!?]|$)`)
	unfamiliarBrowserPattern    = regexp.MustCompile(`(?i)\b(?:https?://[^\s]+|(?:on|in)\s+(?:the\s+|this\s+)?(?:current\s+)?(?:website|web\s*page|page|site|browser)\b.*(?:find|read|open|click|check|get|select|search|expand|navigate|fill|submit|metric|count|price|status|account|profile|menu|tab)|in\s+(?:chrome|edge|brave)\b.*(?:find|read|open|click|check|get|select|search|expand|navigate|fill|submit))`)
	browserFollowUpPattern      = regexp.MustCompile(`(?i)\b(?:that\s+(?:article|page|section|result|show|video|tab)|this\s+(?:profile|article|page|tab|result)|the\s+(?:first|second|third|next|previous|last)\s+(?:result|link|item|option|heading|section))\b`)
	explicitURLPattern          = regexp.MustCompile(`https?://[^\s"'<>]+`)
	browserSectionPattern = regexp.MustCompile(`(?i)\b(?:find|locate|go\s+to|jump\s+to|read|open)\s+(?:the\s+)?([A-Za-z0-9](?:[A-Za-z0-9_-]|\s+(?:the\s+)?){0,32}?)\s+section\b`)
	multiStepGuiPattern   = regexp.MustCompile(`(?i)^(?:open|launch|start)\s+(?:the\s+)?[a-z0-9 _.-]+\s+and\s+(?:click|press|select|choose|fill|navigate|find|read|check|verify|enter|submit|type)\b`)
	extendedTaskPattern   = regexp.MustCompile(`(?i)\b(extended|thorough|long[- ]running|keep trying|complete workflow|multi[- ]step)\b`)
	profileSelectPattern  = regexp.MustCompile(`(?i)\b(?:select|pick|choose)\s+(?:my\s+|the\s+)?(?:profile\s+)?["']?([A-Za-z0-9_-]{2,24})["']?(?:\s+profile)?\b`)
	searchQuotedPattern   = regexp.MustCompile(`(?i)\bsearch\s+(?:for\s+)?["']([^"']{1,100})["']`)
	searchQueryPattern          = regexp.MustCompile(`(?i)\bsearch\s+(?:for\s+)?((?:[^,;.\n!?]|,[0-9]{3}){1,120})`)
	searchTailPattern     = regexp.MustCompile(`(?i)\s+(?:and|then)\b.*$|\s+(?:open|click|select|choose|pick|find|locate|go\s+to|jump\s+to|play|watch|read|scroll|explain|verify|check)\s+(?:the|a|an|my|this|that|first|matching|requested|it)\b.*$|\s+(?:open|play|watch|read)\s+(?:it|this|that)\b.*$`)
	knownSiteURLs         = map[string]string{
		"netflix":     "https://www.netflix.com/",
		"prime video": "https://www.primevideo.com/",
		"disney+":     "https://www.disneyplus.com/",
		"hotstar":     "https://www.hotstar.com/",
		"hulu":        "https://www.hulu.com/",
		"youtube":     "https://www.youtube.com/",
		"twitch":      "https://www.twitch.tv/",
		"chatgpt":     "https://chatgpt.com/",
		"google":      "https://www.google.com/",
		"wikipedia":   "https://en.wikipedia.org/",
	}
)

func serviceNameForURL(rawURL string) string {
	lower := strings.ToLower(strings.TrimSpace(rawURL))
	if lower == "" {
		return ""
	}
	if site, ok := lookupSiteByURL(rawURL); ok {
		return strings.ToLower(site.Name)
	}
	for name, siteURL := range knownSiteURLs {
		if originHostMatches(lower, siteURL) {
			return name
		}
	}
	return ""
}

func isComplexSiteObjective(text string, site siteEntry) bool {
	if !complexSiteVerbPattern.MatchString(text) {
		return false
	}
	lower := strings.ToLower(strings.TrimSpace(text))
	if strings.HasPrefix(lower, "open "+strings.ToLower(site.Name)) && len(strings.Fields(lower)) <= len(strings.Fields(site.Name))+1 {
		return false
	}
	// Bare "open/launch/start/check <app>" without multi-step action words should stay simple.
	if strings.HasPrefix(lower, "ping ") || strings.HasPrefix(lower, "type ") {
		return false
	}
	return true
}

func applySiteMetadata(tc *taskClassification, site siteEntry) {
	if tc.TargetSite == "" {
		tc.TargetSite = site.URL
	}
	tc.SiteName = site.Name
	tc.SiteCategory = site.Category
	tc.SiteHints = formatSiteContextHint(site)
}

type taskClassification struct {
	Kind               taskKind
	NativeCall         geminiFunctionCall
	HasNativeCall      bool
	Cacheable          bool
	Deadline           time.Duration
	Expression         string
	TargetApp          string
	TargetSite         string
	SiteName           string
	SiteCategory       string
	SiteHints          string
	ProfileName        string
	SearchQuery        string
	ClickTarget        string
	WantsPlay          bool
	WantsShowPage      bool
	PlaybackRate       float64
	WantsGlossary      bool
	TargetSection      string
	CompletionCriteria string
	ExecutionMode      string
	CompoundSteps      []compoundSubtask
}

var (
	playbackRateNumRe      = regexp.MustCompile(`(?i)\b(?:in|at|with|to)?\s*(\d+(?:\.\d{1,2})?)\s*x\s*(?:speed|playback)?\b`)
	playbackRateWordRe     = regexp.MustCompile(`(?i)\b(double|half|normal|regular)\s+speed\b`)
	playbackRateBareTailRe = regexp.MustCompile(`(?i)\b(?:in|at)\s+(\d+(?:\.\d{1,2})?)(?:\s*(?:x|speed|times))?[.!?]*\s*$`)
	playbackRateTailRe     = regexp.MustCompile(`(?i)\s*(?:,\s*|\s+)(?:and\s+)?(?:then\s+)?(?:play(?:\s+it)?|watch(?:\s+it)?|at|in|on)\s+\d+(?:\.\d{1,2})?\s*x(?:\s+speed)?[.!?]*\s*$|\s*(?:in|at)\s+\d+(?:\.\d{1,2})?(?:\s*(?:x|speed|times))?[.!?]*\s*$|\s+into\s+(?:x|it|two|2x?)(?:\s+speed)?[.!?]*\s*$`)
)

func extractPlaybackRate(objective string) float64 {
	if browserPlayPattern.MatchString(objective) && spokenDoubleSpeed.MatchString(objective) {
		return 2
	}
	if m := playbackRateNumRe.FindStringSubmatch(objective); len(m) == 2 {
		var rate float64
		if _, err := fmt.Sscanf(m[1], "%f", &rate); err == nil && rate >= 0.25 && rate <= 4.0 {
			return rate
		}
	}
	if m := playbackRateWordRe.FindStringSubmatch(objective); len(m) == 2 {
		switch strings.ToLower(m[1]) {
		case "double":
			return 2.0
		case "half":
			return 0.5
		case "normal", "regular":
			return 1.0
		}
	}
	if browserPlayPattern.MatchString(objective) {
		if m := playbackRateBareTailRe.FindStringSubmatch(objective); len(m) == 2 {
			var rate float64
			if _, err := fmt.Sscanf(m[1], "%f", &rate); err == nil && rate >= 0.25 && rate <= 4.0 {
				return rate
			}
		}
	}
	return 0
}

var spokenDoubleSpeed = regexp.MustCompile(`(?i)\b(?:(?:play|watch)\s+(?:it\s+)?)?into\s+(?:x|it|two|2x?)(?:\s+speed)?[.!?]*\s*$`)
var playTargetRe = regexp.MustCompile(`(?i)\b(?:play|watch)\s+([^,;.\n!?]{1,100})`)
var playSiteTailRe = regexp.MustCompile(`(?i)\s+(?:on|in)\s+(?:netflix|prime\s+video|youtube(?:\s+music)?|hotstar|jiohotstar|hulu|disney\+|brave|chrome|edge|browser)\s*$`)

func extractPlayTarget(objective string) string {
	all := playTargetRe.FindAllStringSubmatch(objective, -1)
	if len(all) == 0 {
		return ""
	}
	raw := strings.TrimSpace(all[len(all)-1][1])
	raw = playbackRateTailRe.ReplaceAllString(raw, "")
	raw = playSiteTailRe.ReplaceAllString(raw, "")
	raw = strings.TrimSpace(strings.TrimRight(raw, ",;:.!?\"'"))
	lower := strings.ToLower(raw)
	switch lower {
	case "", "it", "this", "that", "music", "song", "track", "resume", "pause", "next", "previous", "episode", "my music", "some music":
		return ""
	}
	if strings.HasPrefix(lower, "it ") || strings.HasPrefix(lower, "this ") || containsCredentialKeyword(raw) {
		return ""
	}
	return raw
}

var inrLimit = regexp.MustCompile(`(?i)\s+(?:under|below|less than)\s+(?:(?:₹|rs\.?|inr)\s*([0-9][0-9,]*)|([0-9][0-9,]*)\s*(?:rupees|rs|inr|₹))\s*$`)

func splitINRLimit(q string) (string, int) {
	match := inrLimit.FindStringSubmatch(q)
	if match == nil {
		return q, 0
	}
	n, err := strconv.Atoi(strings.ReplaceAll(match[1]+match[2], ",", ""))
	if err != nil || n <= 0 {
		return q, 0
	}
	return strings.TrimSpace(strings.TrimSuffix(q, match[0])), n
}

func extractSearchQuery(objective string) string {
	if qm := searchQuotedPattern.FindStringSubmatch(objective); len(qm) == 2 {
		return strings.TrimSpace(qm[1])
	}
	sm := searchQueryPattern.FindStringSubmatch(objective)
	if len(sm) != 2 {
		return ""
	}
	q := strings.TrimSpace(sm[1])
	q = searchTailPattern.ReplaceAllString(q, "")
	q = playbackRateTailRe.ReplaceAllString(q, "")
	q = playSiteTailRe.ReplaceAllString(q, "")
	q = playbackRateTailRe.ReplaceAllString(q, "")
	q = strings.TrimSpace(strings.TrimRight(q, ",;:.!?\"'"))
	if idx := strings.Index(strings.ToLower(q), " for "); idx > 0 {
		prefix := strings.TrimSpace(q[:idx])
		if _, isSite := lookupSite(prefix); isSite {
			q = strings.TrimSpace(q[idx+5:])
		}
	}
	if len(q) < 2 || len(q) > 80 {
		return ""
	}
	return q
}

func extractTargetSection(objective string) string {
	// Match the tightest/last "<verb> [the] <section> section" clause so an earlier "open the article and"
	// cannot swallow the real section name.
	matches := browserSectionPattern.FindAllStringSubmatch(objective, -1)
	if len(matches) > 0 {
		for i := len(matches) - 1; i >= 0; i-- {
			sec := strings.TrimSpace(matches[i][1])
			lowerSec := strings.ToLower(sec)
			if sec == "" || containsCredentialKeyword(sec) || strings.Contains(lowerSec, " and ") || strings.Contains(lowerSec, " then ") {
				continue
			}
			return sec
		}
	}
	if re := regexp.MustCompile(`(?i)\b([A-Za-z0-9][A-Za-z0-9_-]{1,32})\s+section\b`).FindStringSubmatch(objective); len(re) == 2 {
		sec := strings.TrimSpace(re[1])
		lowerSec := strings.ToLower(sec)
		if sec != "" && lowerSec != "the" && lowerSec != "this" && lowerSec != "first" && !containsCredentialKeyword(sec) {
			return sec
		}
	}
	if strings.Contains(strings.ToLower(objective), "glossary") {
		return "glossary"
	}
	return ""
}

func parseHeadingLimit(text string) int {
	m := browserHeadingLimit.FindStringSubmatch(text)
	if len(m) != 2 {
		return 0
	}
	raw := strings.ToLower(strings.TrimSpace(m[1]))
	words := map[string]int{
		"one": 1, "two": 2, "three": 3, "four": 4, "five": 5,
		"six": 6, "seven": 7, "eight": 8, "nine": 9, "ten": 10,
	}
	if n, ok := words[raw]; ok {
		return n
	}
	n := 0
	for _, r := range raw {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
	}
	if n >= 1 && n <= 50 {
		return n
	}
	return 0
}

func normalizeCalcExpression(raw string) (string, bool) {
	expr := strings.TrimSpace(raw)
	expr = strings.TrimRight(expr, "=.?!,")
	expr = regexp.MustCompile(`(?i)\bmultiplied\s+by\b`).ReplaceAllString(expr, "*")
	expr = regexp.MustCompile(`(?i)\bdivided\s+by\b`).ReplaceAllString(expr, "/")
	expr = regexp.MustCompile(`(?i)\b(?:times|into)\b`).ReplaceAllString(expr, "*")
	expr = regexp.MustCompile(`(?i)\bplus\b`).ReplaceAllString(expr, "+")
	expr = regexp.MustCompile(`(?i)\bminus\b`).ReplaceAllString(expr, "-")
	expr = strings.ReplaceAll(expr, "×", "*")
	expr = strings.ReplaceAll(expr, "÷", "/")
	expr = strings.ReplaceAll(expr, "x", "*")
	expr = strings.ReplaceAll(expr, "X", "*")
	expr = strings.TrimSpace(expr)
	if expr == "" || len(expr) > 64 {
		return "", false
	}
	hasDigit := false
	hasOperator := false
	for _, r := range expr {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case r == '+' || r == '-' || r == '*' || r == '/' || r == '%':
			hasOperator = true
		case r == '.' || r == '(' || r == ')' || r == ' ':
		default:
			return "", false
		}
	}
	if !hasDigit || !hasOperator {
		return "", false
	}
	return expr, true
}

func inferVisualTargetApp(objective string) (app string, windowTitle string) {
	lower := strings.ToLower(objective)
	candidates := []struct {
		match string
		app   string
		title string
	}{
		{"calculator", "calculator", "Calculator"},
		{"notepad", "notepad", "Notepad"},
		{"settings", "settings", "Settings"},
		{"file explorer", "explorer", "File Explorer"},
		{"explorer", "explorer", "File Explorer"},
		{"chrome", "chrome", "Chrome"},
		{"edge", "edge", "Edge"},
		{"vscode", "vscode", "Visual Studio Code"},
		{"vs code", "vscode", "Visual Studio Code"},
		{"visual studio code", "vscode", "Visual Studio Code"},
		{"obs", "obs", "OBS"},
	}
	for _, c := range candidates {
		if strings.Contains(lower, c.match) {
			return c.app, c.title
		}
	}
	return "", ""
}

func classifyTask(message string, visualCfg visualAIConfig) taskClassification {
	return classifyTaskWithContext(message, visualCfg, browserServiceContext{})
}

func classifyTaskWithContext(message string, visualCfg visualAIConfig, browserCtx browserServiceContext) taskClassification {
	if i := strings.LastIndex(message, "\n[Local handoff: Foreground:"); i >= 0 && strings.HasSuffix(strings.TrimSpace(message), "]") && !strings.Contains(message[i+1:], "\n") {
		message = strings.TrimSpace(message[:i])
	}
	if steps := parseCompoundWorkflow(message, visualCfg, browserCtx); len(steps) >= 2 {
		return taskClassification{
			Kind:               taskKindNativeRoutine,
			Deadline:           visualCfg.taskTimeout,
			CompoundSteps:      steps,
			CompletionCriteria: "Verify every desktop and browser step in the compound workflow.",
		}
	}
	return classifyTaskNoCompound(message, visualCfg, browserCtx)
}

func classifyTaskNoCompound(message string, visualCfg visualAIConfig, browserCtx browserServiceContext) taskClassification {
	trimmed := strings.TrimSpace(message)
	if trimmed == "" {
		return taskClassification{Kind: taskKindGeminiReasoning, Deadline: geminiTaskDeadline}
	}

	// 1. Explicit visual-only / semantic diagnostic modes MUST NOT substitute native arithmetic.
	visualDeadline := visualCfg.taskTimeout
	if visualDeadline <= 0 {
		visualDeadline = defaultVisualTaskTimeout
	}
	if extendedTaskPattern.MatchString(trimmed) && visualCfg.extendedTaskTimeout > visualDeadline {
		visualDeadline = visualCfg.extendedTaskTimeout
	}
	if visualDeadline > maxVisualTaskTimeout {
		visualDeadline = maxVisualTaskTimeout
	}
	if noSemantic.MatchString(trimmed) || noArithmetic.MatchString(trimmed) && !semanticOnlyPattern.MatchString(trimmed) && !noVisual.MatchString(trimmed) || (!noVisual.MatchString(trimmed) && (visualOnlyPattern.MatchString(trimmed) || screenshotQuery.MatchString(trimmed) && liveRead.MatchString(trimmed))) {
		app, _ := inferVisualTargetApp(trimmed)
		return taskClassification{
			Kind:               taskKindVisualAutopilot,
			ExecutionMode:      "visual_only",
			TargetApp:          app,
			Deadline:           visualDeadline,
			CompletionCriteria: "Verify the final requested UI state from screenshots without native arithmetic.",
		}
	}
	if noVisual.MatchString(trimmed) || semanticOnlyPattern.MatchString(trimmed) {
		app, _ := inferVisualTargetApp(trimmed)
		return taskClassification{
			Kind:               taskKindVisualAutopilot,
			ExecutionMode:      "semantic",
			TargetApp:          app,
			Deadline:           visualDeadline,
			CompletionCriteria: "Verify the final requested UI state using semantic UI Automation controls.",
		}
	}

	if labels := controlList(trimmed); len(labels) > 0 {
		if app, _ := inferVisualTargetApp(trimmed); app != "" || !complexBrowserPattern.MatchString(trimmed) {
			return taskClassification{Kind: taskKindVisualAutopilot, ExecutionMode: "semantic", TargetApp: app, Deadline: visualDeadline, CompletionCriteria: "Verify requested controls and fresh display"}
		}
	}
	// Single current-tab actions use the same authorized EXPaiBr command as a
	// planned click. Keep app-specific instructions and compound goals out.
	if m := directPageAction.FindStringSubmatch(trimmed); len(m) == 4 {
		label := strings.TrimSpace(m[2])
		pointed := strings.EqualFold(label, "this") || strings.EqualFold(label, "that")
		if (m[3] != "" || browserCtx.SiteURL != "" || pointed) && !directPageExclusion.MatchString(label) && !containsCredentialKeyword(label) {
			op := "click_element"
			if strings.EqualFold(m[1], "hover") {
				op = "hover_element"
			}
			if !pointed || op == "click_element" {
				return taskClassification{Kind: taskKindNativeCommand, NativeCall: nativeCall("browser_dom_action", map[string]any{"operation": op, "target": label}), HasNativeCall: true, Deadline: nativeRoutineDeadline}
			}
		}
	}
	// 2. Deterministic current-page EXPaiBr reads & tab switching (0 AI calls, verbatim result).
	if browserCtx.SiteURL != "" {
		if browserGoBackPattern.MatchString(trimmed) {
			return taskClassification{
				Kind:          taskKindNativeCommand,
				NativeCall:    nativeCall("browser_dom_action", map[string]any{"operation": "go_back"}),
				HasNativeCall: true,
				Cacheable:     false,
				Deadline:      nativeRoutineDeadline,
			}
		}
		if browserGoFwdPattern.MatchString(trimmed) {
			return taskClassification{
				Kind:          taskKindNativeCommand,
				NativeCall:    nativeCall("browser_dom_action", map[string]any{"operation": "go_forward"}),
				HasNativeCall: true,
				Cacheable:     false,
				Deadline:      nativeRoutineDeadline,
			}
		}
		if om := browserOrdinalPattern.FindStringSubmatch(trimmed); len(om) == 2 {
			idx := 0
			switch strings.ToLower(om[1]) {
			case "first", "1st":
				idx = 1
			case "second", "2nd":
				idx = 2
			case "third", "3rd":
				idx = 3
			case "fourth", "4th":
				idx = 4
			case "fifth", "5th":
				idx = 5
			}
			if idx > 0 {
				return taskClassification{
					Kind:          taskKindNativeCommand,
					NativeCall:    nativeCall("browser_dom_action", map[string]any{"operation": "click_element", "target": fmt.Sprintf("ordinal:%d", idx)}),
					HasNativeCall: true,
					Cacheable:     false,
					Deadline:      nativeRoutineDeadline,
				}
			}
		}
	}
	if browserReadTitle.MatchString(trimmed) {
		return taskClassification{
			Kind:          taskKindNativeCommand,
			NativeCall:    nativeCall("browser_dom_action", map[string]any{"operation": "read_title"}),
			HasNativeCall: true,
			Cacheable:     false,
			Deadline:      nativeRoutineDeadline,
		}
	}
	if browserReadHeadings.MatchString(trimmed) {
		args := map[string]any{"operation": "read_headings"}
		if lim := parseHeadingLimit(trimmed); lim > 0 {
			args["limit"] = lim
		}
		return taskClassification{
			Kind:          taskKindNativeCommand,
			NativeCall:    nativeCall("browser_dom_action", args),
			HasNativeCall: true,
			Cacheable:     false,
			Deadline:      nativeRoutineDeadline,
		}
	}
	if fm := browserFindSection.FindStringSubmatch(trimmed); len(fm) == 2 {
		section := strings.TrimSpace(fm[1])
		return taskClassification{
			Kind:          taskKindNativeCommand,
			NativeCall:    nativeCall("browser_dom_action", map[string]any{"operation": "find_section", "target": section}),
			HasNativeCall: true,
			Cacheable:     false,
			Deadline:      nativeRoutineDeadline,
		}
	}
	if browserReadArticle.MatchString(trimmed) {
		return taskClassification{
			Kind:          taskKindNativeCommand,
			NativeCall:    nativeCall("browser_dom_action", map[string]any{"operation": "read_article"}),
			HasNativeCall: true,
			Cacheable:     false,
			Deadline:      nativeRoutineDeadline,
		}
	}
	if browserListTabs.MatchString(trimmed) {
		return taskClassification{
			Kind:          taskKindNativeCommand,
			NativeCall:    nativeCall("browser_dom_action", map[string]any{"operation": "list_tabs"}),
			HasNativeCall: true,
			Cacheable:     false,
			Deadline:      nativeRoutineDeadline,
		}
	}
	if sm := browserSwitchTabName.FindStringSubmatch(trimmed); len(sm) == 2 {
		tabName := strings.TrimSpace(sm[1])
		lowerTab := strings.ToLower(tabName)
		if lowerTab != "next" && lowerTab != "previous" && lowerTab != "last" && lowerTab != "first" && lowerTab != "new" && !containsCredentialKeyword(tabName) {
			return taskClassification{
				Kind:          taskKindNativeCommand,
				NativeCall:    nativeCall("browser_dom_action", map[string]any{"operation": "switch_tab", "target": tabName}),
				HasNativeCall: true,
				Cacheable:     false,
				Deadline:      nativeRoutineDeadline,
			}
		}
	}

	// 2b. Explicit Calculator arithmetic (0 AI calls, verified display result).
	if calculatorReadPattern.MatchString(trimmed) {
		return taskClassification{Kind: taskKindNativeCommand,
			NativeCall: nativeCall("calculator_read_display", map[string]any{}), HasNativeCall: true,
			Deadline: nativeCommandDeadline, TargetApp: "calculator"}
	}

	if !mixedIntent.MatchString(trimmed) && !noArithmetic.MatchString(trimmed) && len(controlList(trimmed)) == 0 {
		if matches := calculatorExprPattern.FindStringSubmatch(trimmed); len(matches) >= 3 {
			rawExpr := ""
			if matches[1] != "" {
				rawExpr = matches[1]
			} else if matches[2] != "" {
				rawExpr = matches[2]
			} else if len(matches) > 3 && matches[3] != "" {
				rawExpr = matches[3]
			} else if len(matches) > 5 && matches[4] != "" && matches[5] != "" {
				rawExpr = matches[4] + " * " + matches[5]
			}
			if expr, ok := normalizeCalcExpression(rawExpr); ok {
				return taskClassification{
					Kind:               taskKindCalculator,
					NativeCall:         nativeCall("calculator_action", map[string]any{"expression": expr}),
					HasNativeCall:      true,
					Cacheable:          false,
					Deadline:           calculatorDeadline,
					Expression:         expr,
					TargetApp:          "calculator",
					CompletionCriteria: "Calculator displays the verified result for " + expr,
				}
			}
		}
	}

	// 2c. Explicit service-qualified browser media commands override generic media routing (e.g. "Play Breaking Bad on Netflix", "Play live cricket on JioHotstar").
	if em := explicitBrowserMediaPattern.FindStringSubmatch(trimmed); len(em) == 3 {
		query := strings.TrimSpace(em[1])
		query = playbackRateTailRe.ReplaceAllString(query, "")
		query = playSiteTailRe.ReplaceAllString(query, "")
		query = playbackRateTailRe.ReplaceAllString(query, "")
		query = strings.TrimSpace(strings.TrimRight(query, ",;:.!?\"'"))
		service := strings.Join(strings.Fields(strings.ToLower(strings.TrimSpace(em[2]))), " ")
		if site, ok := lookupSite(service); ok && (site.MediaStreaming || site.ID == "wikipedia") && query != "" && !containsCredentialKeyword(query) {
			lowerVerb := strings.ToLower(trimmed)
			wantsPlay := strings.HasPrefix(lowerVerb, "play ") || strings.HasPrefix(lowerVerb, "watch ") || strings.HasPrefix(lowerVerb, "continue ") || strings.Contains(lowerVerb, "please play ") || strings.Contains(lowerVerb, "please watch ")
			tc := taskClassification{
				Kind:               taskKindComplexBrowser,
				Deadline:           visualDeadline,
				TargetSite:         site.URL,
				SearchQuery:        query,
				WantsPlay:          wantsPlay,
				WantsShowPage:      wantsPlay,
				PlaybackRate:       extractPlaybackRate(trimmed),
				CompletionCriteria: "Verify the requested browser media workflow completed.",
			}
			applySiteMetadata(&tc, site)
			return tc
		}
	}

	// 2d. Active browser service context overrides generic media/search/profile routing (unless Spotify or another app/site is explicitly named).
	lowerTrimmed := strings.ToLower(trimmed)
	_, hasExplicitSite := matchPrimarySiteInText(trimmed)
	if browserCtx.SiteURL != "" && !hasExplicitSite && !strings.Contains(lowerTrimmed, "spotify") && !complexBrowserPattern.MatchString(trimmed) {
		if pm := contextPlayPattern.FindStringSubmatch(trimmed); len(pm) == 2 {
			mediaTitle := playbackRateTailRe.ReplaceAllString(pm[1], "")
			mediaTitle = playSiteTailRe.ReplaceAllString(mediaTitle, "")
			mediaTitle = playbackRateTailRe.ReplaceAllString(mediaTitle, "")
			mediaTitle = strings.TrimSpace(strings.TrimRight(mediaTitle, ",;:.!?\"'"))
			lowerTitle := strings.ToLower(mediaTitle)
			isBareTransport := lowerTitle == "" || lowerTitle == "it" || lowerTitle == "this" || lowerTitle == "music" ||
				lowerTitle == "song" || lowerTitle == "track" || lowerTitle == "resume" || lowerTitle == "pause" ||
				lowerTitle == "next" || lowerTitle == "previous" || lowerTitle == "my music" || lowerTitle == "some music"
			if !isBareTransport && !containsCredentialKeyword(mediaTitle) && !strings.Contains(lowerTitle, " on ") && !strings.Contains(lowerTitle, " in ") {
				return taskClassification{
					Kind:               taskKindComplexBrowser,
					Deadline:           visualDeadline,
					TargetSite:         browserCtx.SiteURL,
					SearchQuery:        mediaTitle,
					PlaybackRate:       extractPlaybackRate(trimmed),
					WantsPlay:          true,
					WantsShowPage:      true,
					CompletionCriteria: "Search, open, and verify playback for " + mediaTitle + ".",
				}
			}
		}
		if sm := contextSearchPattern.FindStringSubmatch(trimmed); len(sm) == 2 {
			q := extractSearchQuery(trimmed)
			if q != "" && !strings.HasPrefix(strings.ToLower(q), "google ") && !strings.HasPrefix(strings.ToLower(q), "youtube ") && !strings.HasPrefix(strings.ToLower(q), "spotify ") {
				return taskClassification{
					Kind:               taskKindComplexBrowser,
					Deadline:           visualDeadline,
					TargetSite:         browserCtx.SiteURL,
					SearchQuery:        q,
					WantsPlay:          browserPlayPattern.MatchString(trimmed),
					PlaybackRate:       extractPlaybackRate(trimmed),
					CompletionCriteria: "Search for " + q + " in the active browser service.",
				}
			}
		}
		if prm := contextProfilePattern.FindStringSubmatch(trimmed); len(prm) == 2 && strings.Contains(lowerTrimmed, "profile") {
			prof := strings.TrimSpace(prm[1])
			if prof != "" && !containsCredentialKeyword(prof) {
				return taskClassification{
					Kind:               taskKindComplexBrowser,
					Deadline:           visualDeadline,
					TargetSite:         browserCtx.SiteURL,
					ProfileName:        prof,
					CompletionCriteria: "Select and verify active profile " + prof + ".",
				}
			}
		}
	}

	// 2e. Conversational browser follow-up when active browser context exists (before generic app launch!).
	if browserCtx.SiteURL != "" && !hasExplicitSite && browserFollowUpPattern.MatchString(trimmed) && !strings.Contains(lowerTrimmed, "spotify") {
		targetURL := browserCtx.SiteURL
		if m := explicitURLPattern.FindString(trimmed); m != "" && safeHTTPURL(m) {
			targetURL = m
		}
		return taskClassification{
			Kind:               taskKindComplexBrowser,
			Deadline:           visualDeadline,
			TargetSite:         targetURL,
			SearchQuery:        extractSearchQuery(trimmed),
			TargetSection:      extractTargetSection(trimmed),
			CompletionCriteria: "Verify the requested follow-up browser outcome using observed evidence.",
		}
	}

	// 3. Single deterministic native commands & routines (0 AI calls, 0 Terra credits).
	if call, matched, cacheable := deterministicNativeIntentWithCache(trimmed); matched {
		if call.Name == "run_routine" {
			return taskClassification{
				Kind:          taskKindNativeRoutine,
				NativeCall:    call,
				HasNativeCall: true,
				Cacheable:     cacheable,
				Deadline:      nativeRoutineDeadline,
			}
		}
		return taskClassification{
			Kind:          taskKindNativeCommand,
			NativeCall:    call,
			HasNativeCall: true,
			Cacheable:     cacheable,
			Deadline:      nativeCommandDeadline,
		}
	}

	// 4. Complex browser / web-app workflow (dedicated EXPaiBr browser-native executor).
	matchedSite, hasMatchedSite := matchPrimarySiteInText(trimmed)
	if complexBrowserPattern.MatchString(trimmed) || (hasMatchedSite && isComplexSiteObjective(trimmed, matchedSite)) {
		site := ""
		var resolvedSite siteEntry
		hasResolvedSite := false
		if hasMatchedSite {
			site = matchedSite.URL
			resolvedSite = matchedSite
			hasResolvedSite = true
		}
		profile := ""
		if pm := profileSelectPattern.FindStringSubmatch(trimmed); len(pm) == 2 {
			candidate := strings.TrimSpace(pm[1])
			lowerCand := strings.ToLower(candidate)
			if candidate != "" && lowerCand != "netflix" && lowerCand != "youtube" && lowerCand != "wikipedia" && lowerCand != "the" && lowerCand != "this" && lowerCand != "my" {
				profile = candidate
			}
		}
		if leftProfilePattern.MatchString(trimmed) {
			profile = "leftmost"
		}
		searchQuery := extractSearchQuery(trimmed)
		wantsPlay := browserPlayPattern.MatchString(trimmed)
		if wantsPlay && searchQuery == "" {
			searchQuery = extractPlayTarget(trimmed)
		}
		wantsShow := browserShowPattern.MatchString(trimmed) || wantsPlay
		playbackRate := extractPlaybackRate(trimmed)
		targetSection := extractTargetSection(trimmed)
		wantsGlossary := strings.EqualFold(targetSection, "glossary")
		clickTarget := ""
		if cm := browserClickPattern.FindStringSubmatch(trimmed); len(cm) == 2 {
			cand := strings.TrimSpace(cm[1])
			if cand != "" && !containsCredentialKeyword(cand) && strings.ToLower(cand) != "profile" {
				clickTarget = cand
			}
		}
		tc := taskClassification{
			Kind:               taskKindComplexBrowser,
			Deadline:           visualDeadline,
			TargetSite:         site,
			ProfileName:        profile,
			SearchQuery:        searchQuery,
			ClickTarget:        clickTarget,
			WantsPlay:          wantsPlay,
			WantsShowPage:      wantsShow,
			PlaybackRate:       playbackRate,
			WantsGlossary:      wantsGlossary,
			TargetSection:      targetSection,
			CompletionCriteria: "Verify the requested browser page transition or target action completed.",
		}
		if hasResolvedSite {
			applySiteMetadata(&tc, resolvedSite)
		}
		return tc
	}

	// 5. Unfamiliar website or conversational browser follow-up (unified browser agent, no hardcoded site list needed).
	if unfamiliarBrowserPattern.MatchString(trimmed) || (browserCtx.SiteURL != "" && browserFollowUpPattern.MatchString(trimmed)) {
		targetURL := browserCtx.SiteURL
		if m := explicitURLPattern.FindString(trimmed); m != "" && safeHTTPURL(m) {
			targetURL = m
		}
		return taskClassification{
			Kind:               taskKindComplexBrowser,
			Deadline:           visualDeadline,
			TargetSite:         targetURL,
			SearchQuery:        extractSearchQuery(trimmed),
			TargetSection:      extractTargetSection(trimmed),
			CompletionCriteria: "Verify the requested browser outcome using observed evidence.",
		}
	}

	// 6. Visual Autopilot / multi-step desktop GUI objective (workflow memory -> native/UIA -> Terra).
	if visualOrchestrationPattern.MatchString(trimmed) || multiStepGuiPattern.MatchString(trimmed) || mixedIntent.MatchString(trimmed) && actionVerb.MatchString(trimmed) {
		app, _ := inferVisualTargetApp(trimmed)
		return taskClassification{
			Kind:               taskKindVisualAutopilot,
			TargetApp:          app,
			Deadline:           visualDeadline,
			CompletionCriteria: "Verify the final requested UI state before reporting completion.",
		}
	}

	// 6. Ordinary Gemini reasoning, explanations, Q&A, content generation (0 Terra credits).
	return taskClassification{
		Kind:     taskKindGeminiReasoning,
		Deadline: geminiTaskDeadline,
	}
}
