package main

import (
	"regexp"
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
	calculatorExprPattern = regexp.MustCompile(`(?i)(?:(?:open|launch|start|use)\s+(?:the\s+)?calculator\s+(?:and|to)\s+(?:calculate|compute|solve|evaluate|type)\s+([0-9.\s+\-*/%()x×÷]+)|(?:calculate|compute|evaluate)\s+([0-9.\s+\-*/%()x×÷]+)\s+(?:on|in|using|with)\s+(?:the\s+)?calculator)`)
	complexBrowserPattern = regexp.MustCompile(`(?i)\b(netflix|prime\s+video|disney\+|hotstar|hulu|youtube|twitch|chatgpt|wikipedia)\b.*\b(and|profile|select|pick|choose|click|play|search|watch|continue|scroll|navigate|sign|find|glossary|section|show)\b|\b(in\s+(?:chrome|edge|brave|firefox)|open\s+(?:a\s+)?(?:website|webpage|page)\s+and|go\s+to\s+\S+\s+and)\b|\bselect\s+(?:my\s+|the\s+)?(?:[A-Za-z0-9 _-]{2,24}\s+)?profile\b|\bwho'?s\s+watching\b`)
	browserReadHeadings   = regexp.MustCompile(`(?i)\bread\s+(?:the\s+|this\s+)?(?:current\s+)?(?:webpage|web\s*page|page)\b.*\b(?:title|headings?|sections?)\b|\b(?:report|list|get)\s+(?:the\s+)?(?:page\s+)?title\s+and\s+(?:first\s+(?:three|3)\s+)?(?:section\s+)?headings?\b`)
	browserReadArticle    = regexp.MustCompile(`(?i)^\s*(?:please\s+)?read\s+(?:the\s+|this\s+)?(?:current\s+)?(?:article|webpage|web\s*page|page)(?:\s+text)?\s*[.!?]*\s*$`)
	browserFindSection    = regexp.MustCompile(`(?i)^\s*(?:please\s+)?find\s+(?:the\s+)?([A-Za-z0-9][A-Za-z0-9 _-]{1,48})\s+section\s+(?:of|on|in)\s+(?:the\s+|this\s+)?(?:current\s+)?(?:webpage|web\s*page|page)\s*[.!?]*\s*$`)
	browserListTabs       = regexp.MustCompile(`(?i)^\s*(?:please\s+)?(?:list|show)\s+(?:my\s+|all\s+)?(?:open\s+|authorized\s+)?browser\s+tabs\s*[.!?]*\s*$`)
	multiStepGuiPattern   = regexp.MustCompile(`(?i)^(?:open|launch|start)\s+(?:the\s+)?[a-z0-9 _.-]+\s+and\s+(?:click|press|select|choose|fill|navigate|find|read|check|verify|enter|submit|type)\b`)
	extendedTaskPattern   = regexp.MustCompile(`(?i)\b(extended|thorough|long[- ]running|keep trying|complete workflow|multi[- ]step)\b`)
	profileSelectPattern  = regexp.MustCompile(`(?i)\b(?:select|pick|choose)\s+(?:my\s+|the\s+)?(?:profile\s+)?["']?([A-Za-z0-9_-]{2,24})["']?(?:\s+profile)?\b`)
	searchQueryPattern    = regexp.MustCompile(`(?i)\bsearch\s+(?:for\s+)?["']?([^"',;.!?]{2,80})["']?(?:\s+(?:and|then)\b|[,.!?]|$)`)
	knownSiteURLs         = map[string]string{
		"netflix":     "https://www.netflix.com/",
		"prime video": "https://www.primevideo.com/",
		"hotstar":     "https://www.hotstar.com/",
		"youtube":     "https://www.youtube.com/",
		"twitch":      "https://www.twitch.tv/",
		"chatgpt":     "https://chatgpt.com/",
		"google":      "https://www.google.com/",
		"wikipedia":   "https://en.wikipedia.org/",
	}
)

type taskClassification struct {
	Kind               taskKind
	NativeCall         geminiFunctionCall
	HasNativeCall      bool
	Cacheable          bool
	Deadline           time.Duration
	Expression         string
	TargetApp          string
	TargetSite         string
	ProfileName        string
	CompletionCriteria string
	ExecutionMode      string
}

func normalizeCalcExpression(raw string) (string, bool) {
	expr := strings.TrimSpace(raw)
	expr = strings.TrimRight(expr, "=.?!,")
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
	// 2. Deterministic current-page EXPaiBr reads (0 AI calls, verbatim result).
	if browserReadHeadings.MatchString(trimmed) {
		return taskClassification{
			Kind:          taskKindNativeCommand,
			NativeCall:    nativeCall("browser_dom_action", map[string]any{"operation": "read_headings"}),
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

	// 2b. Explicit Calculator arithmetic (0 AI calls, verified display result).
	if calculatorReadPattern.MatchString(trimmed) {
		return taskClassification{Kind: taskKindNativeCommand,
			NativeCall: nativeCall("calculator_read_display", map[string]any{}), HasNativeCall: true,
			Deadline: nativeCommandDeadline, TargetApp: "calculator"}
	}

	if matches := calculatorExprPattern.FindStringSubmatch(trimmed); len(matches) == 3 {
		rawExpr := matches[1]
		if rawExpr == "" {
			rawExpr = matches[2]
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

	// 4. Complex browser / web-app workflow (prefers semantic browser_dom_action, then Terra).
	if complexBrowserPattern.MatchString(trimmed) {
		lower := strings.ToLower(trimmed)
		site := ""
		for name, url := range knownSiteURLs {
			if strings.Contains(lower, name) {
				site = url
				break
			}
		}
		profile := ""
		if pm := profileSelectPattern.FindStringSubmatch(trimmed); len(pm) == 2 {
			candidate := strings.TrimSpace(pm[1])
			lowerCand := strings.ToLower(candidate)
			if candidate != "" && lowerCand != "netflix" && lowerCand != "youtube" && lowerCand != "wikipedia" && lowerCand != "the" && lowerCand != "this" && lowerCand != "my" {
				profile = candidate
			}
		}
		return taskClassification{
			Kind:               taskKindComplexBrowser,
			Deadline:           visualDeadline,
			TargetSite:         site,
			ProfileName:        profile,
			CompletionCriteria: "Verify the requested browser page transition or target action completed.",
		}
	}

	// 5. Visual Autopilot / multi-step desktop GUI objective (workflow memory -> native/UIA -> Terra).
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
