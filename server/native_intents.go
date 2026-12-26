package main

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
	"sync"
)

const maxNativeIntentCacheEntries = 512

var (
	nativeIntentCacheMu sync.RWMutex
	nativeIntentCache   = make(map[string]geminiFunctionCall, 64)
)

var nativeTypeIntent = regexp.MustCompile(`(?i)^(?:(?:hey|hi|yo|ok|okay|please|pls|kindly|can\s+you|could\s+you|would\s+you|will\s+you|just)[,\s]+)*type\s+(.+)$`)
var nativeGenerateAndTypeIntent = regexp.MustCompile(`(?i)^generate\s+(.+?)\s+and\s+type(?:\s+(?:it|that|this))?(?:\s+out)?(?:\s+(?:in|into)\s+(?:the\s+)?([A-Za-z ]+))?[.!?]*$`)
var nativeWriteInAppIntent = regexp.MustCompile(`(?i)^(?:(?:please|can\s+you|could\s+you|just)[,\s]+)*(?:write|draft|compose|generate)\s+(.+?)\s+(?:in|into|on)\s+(?:the\s+)?(notepad|word|microsoft\s+word|ms\s+word|vs\s*code|vscode)\s*[.!?]*$`)
var nativeOpenAndWriteIntent = regexp.MustCompile(`(?i)^(?:(?:please|can\s+you|could\s+you|just)[,\s]+)*(?:open|launch|start)\s+(?:the\s+)?(notepad|word|microsoft\s+word|ms\s+word|vs\s*code|vscode)\s+(?:and|then)\s+(?:write|draft|compose|generate)\s+(.+?)\s*[.!?]*$`)
var nativeSpotifyPlayOpenIntent = regexp.MustCompile(`(?i)^(?:open|launch|start)\s+spotify\s+and\s+play(?:\s+(.+))?$`)
var nativeSpotifyPlayOnIntent = regexp.MustCompile(`(?i)^play\s+(.+?)\s+(?:on|in)\s+spotify$`)
var nativeSpotifyPrefixPlayIntent = regexp.MustCompile(`(?i)^spotify\s+play\s+(.+)$`)
var nativeLeadingPolite = regexp.MustCompile(`(?i)^(?:hey|hi|yo|ok|okay|jarvis|siri|experienceai|please|pls|kindly|can\s+you|could\s+you|would\s+you|will\s+you|can\s+u|could\s+u|tell\s+me|show\s+me|check\s+if|how's|how\s+is|i\s+want\s+you\s+to|i\s+need\s+you\s+to|just|go\s+ahead\s+and|help\s+me)(?:\s*,\s*|\s+)`)
var nativePcStatusNatural = regexp.MustCompile(`(?i)^(?:(?:what(?:'s|s)\s+)?(?:my\s+)?battery(?:\s+at)?|(?:my\s+)?pc(?:\s+(?:doing|status|stats?|health|info))?|computer\s+(?:status|stats?|info)|system\s+info(?:rmation)?|check\s+(?:my\s+|the\s+)?(?:pc|laptop|computer|system)|how\s+much\s+(?:battery|charge)\s+(?:do\s+i\s+have|is\s+left)|how\s+much\s+(?:ram|memory|storage|space|disk(?:\s+space)?)\s+(?:is\s+left|do\s+i\s+have|is\s+free|free))\??$`)
var nativeNaturalVolumeIntent = regexp.MustCompile(`(?i)^(?:turn\s+(up|down)|raise|lower)\s+(?:the\s+|my\s+)?(?:volume|sound|audio)(?:\s+by\s+(\d{1,3})\s*(?:%|percent)?)?$`)
var nativeNaturalMuteIntent = regexp.MustCompile(`(?i)^(mute|unmute)\s+(?:my\s+|the\s+)?(?:pc|computer|laptop|system|sound|audio|speakers?)$`)
var nativeNaturalBrightnessIntent = regexp.MustCompile(`(?i)^make\s+(?:the\s+|my\s+)?(?:screen|display)\s+(brighter|dimmer)(?:\s+by\s+(\d{1,3})\s*(?:%|percent)?)?$`)
var nativeBringFrontIntent = regexp.MustCompile(`(?i)^(?:bring\s+(?:the\s+|my\s+)?(.+?)\s+to\s+(?:the\s+)?front|pull\s+up\s+(?:the\s+|my\s+)?(.+))$`)
var nativeTrailingPolite = regexp.MustCompile(`(?i)(?:\s*,\s*|\s+)(?:please|pls|for\s+me|right\s+now|now|thanks|thank\s+you)$`)
var nativeLaunchIntent = regexp.MustCompile(`(?i)^(?:open(?:\s+up)?|launch|start|bring\s+up|fire\s+up)\s+(?:the\s+|my\s+)?(.+)$`)
var nativeAppTrailingQualifier = regexp.MustCompile(`(?i)\s+(?:app|application|program|desktop\s+app|on\s+(?:my\s+|this\s+)?(?:windows|pc|computer|laptop|desktop))$`)
var nativeFolderIntent = regexp.MustCompile(`(?i)^open\s+(?:my\s+|the\s+)?(desktop|documents|downloads|pictures|music|videos|configured)(?:\s+folder)?$`)
var nativeOpenDocIntent = regexp.MustCompile(`(?i)^open\s+document\s+(.+)$`)
var nativeScreenshotAppIntent = regexp.MustCompile(`(?i)^(?:take\s+(?:a\s+)?)?(?:screenshot|screen\s*shot|capture)\s+(?:of\s+)?(?:the\s+|my\s+)?(.+)$`)
var nativeSearchIntent = regexp.MustCompile(`(?i)^search\s+(google|youtube)\s+for\s+(.+)$`)
var nativeSearchOnIntent = regexp.MustCompile(`(?i)^search\s+(?:for\s+)?(.+?)\s+on\s+(google|youtube)$`)
var nativeGoogleQuickIntent = regexp.MustCompile(`(?i)^google\s+(.+)$`)
var nativeSpotifySearchIntent = regexp.MustCompile(`(?i)^search\s+spotify\s+for\s+(.+)$`)
var nativeVolumeIntent = regexp.MustCompile(`(?i)^(?:set\s+(?:the\s+|my\s+)?volume\s+(?:to\s+)?|volume\s+)(\d{1,3})(?:\s*(?:%|percent|per\s+cent))?$`)
var nativeVolumeStepIntent = regexp.MustCompile(`(?i)^(?:volume\s+(up|down)|(increase|raise|turn\s+up|decrease|lower|turn\s+down)\s+(?:the\s+|my\s+)?volume)(?:\s+(?:by\s+)?(\d{1,3})(?:\s*(?:%|percent|per\s+cent))?)?$`)
var nativeBrightnessSetIntent = regexp.MustCompile(`(?i)^(?:set\s+(?:the\s+|my\s+)?(?:screen|display)?\s*brightness\s+(?:to\s+)?|(?:screen|display)?\s*brightness\s+)(\d{1,3})(?:\s*(?:%|percent|per\s+cent))?$`)
var nativeBrightnessStepIntent = regexp.MustCompile(`(?i)^(?:brightness\s+(up|down)|(increase|raise|turn\s+up|decrease|lower|turn\s+down|dim|brighten)\s+(?:the\s+|my\s+)?(?:(?:screen|display)\s+)?(?:brightness|screen|display)?)(?:\s+(?:by\s+)?(\d{1,3})(?:\s*(?:%|percent|per\s+cent))?)?$`)
var nativeSystemStatsIntent = regexp.MustCompile(`(?i)^(?:(?:what(?:'s|\s+is|\s+are)\s+)?(?:my\s+|the\s+)?|(?:check|show|get|tell\s+me)\s+(?:my\s+|the\s+)?)(?:cpu|ram|memory|battery|storage|disk|wifi|wi-fi|network)(?:\s*(?:and|&|,)\s*(?:cpu|ram|memory|battery|storage|disk|wifi|wi-fi|network))*(?:\s+(?:usage|stats?|statistics|status|level|percentage|percent|info))?\??$`)
var nativeAudioIntent = regexp.MustCompile(`(?i)^(mute|unmute|toggle)\s+(?:my\s+|the\s+)?(mic|microphone|speakers?)$`)
var nativeMediaIntent = regexp.MustCompile(`(?i)^(play|resume|pause|next|skip|previous|last)(?:\s+(?:the\s+)?(?:track|song|music))?$`)
var nativeWindowOpIntent = regexp.MustCompile(`(?i)^(focus|switch\s+to|minimize|minimise|maximize|restore|close)\s+(?:the\s+)?(.+)$`)
var nativeSnapAppIntent = regexp.MustCompile(`(?i)^snap\s+(?:the\s+)?(.+?)\s+(left|right|top|bottom|top[_\s]left|top[_\s]right|bottom[_\s]left|bottom[_\s]right|center)$`)
var nativeSnapActiveIntent = regexp.MustCompile(`(?i)^snap\s+(?:(?:the\s+)?window\s+)?(left|right|top|bottom|top[_\s]left|top[_\s]right|bottom[_\s]left|bottom[_\s]right|center)$`)
var nativeSwitchTabIntent = regexp.MustCompile(`(?i)^switch\s+to\s+tab\s+([1-9])$`)
var nativeRoutineIntent = regexp.MustCompile(`(?i)^(?:run|start)\s+routine\s+([A-Za-z0-9 _-]{1,64})$`)
var nativeDriveSpaceIntent = regexp.MustCompile(`(?i)^(?:(?:check\s+|show\s+|get\s+)?free\s+space\s+on\s+(?:the\s+)?[a-z](?:\s*:)?(?:\s+drive)?|[a-z](?:\s*:)?\s+drive\s+(?:free\s+)?space)$`)
var nativeSiteSearchIntent = regexp.MustCompile(`(?i)^search\s+([A-Za-z0-9.+()/: -]{2,48}?)\s+for\s+(.+)$`)
var nativeSiteSearchOnIntent = regexp.MustCompile(`(?i)^(?:search|find)\s+(?:for\s+)?(.+?)\s+on\s+([A-Za-z0-9.+()/: -]{2,48})$`)
var nativeSiteGoToIntent = regexp.MustCompile(`(?i)^(?:go\s+to|visit|check|show\s+my|open\s+my)\s+([A-Za-z0-9.+()/: -]{2,64})$`)
var nativeMultiStepConnector = regexp.MustCompile(`(?i)\b(?:and|then|after\s+that|open\s+the|click|select|pick|choose|play|watch|compare|read\s+the|find\s+the|section|glossary|profile)\b`)
var nativeBluetoothDisconnectIntent = regexp.MustCompile(`(?i)^disconnect\s+(?:bluetooth\s+)?(?:my\s+|the\s+)?(.+?)(?:\s+from\s+bluetooth)?$`)
var nativeBluetoothDeviceStatusIntent = regexp.MustCompile(`(?i)^(?:is\s+(?:my\s+|the\s+)?(.+?)\s+connected(?:\s+(?:to|on)\s+bluetooth)?|check\s+bluetooth\s+(?:for\s+|status\s+of\s+)?(.+))$`)

var nativeApplicationPhrases = map[string]string{
	"chrome": "chrome", "google chrome": "chrome",
	"brave": "brave",
	"edge":  "edge", "microsoft edge": "edge",
	"firefox": "firefox", "mozilla firefox": "firefox",
	"valorant":    "valorant",
	"riot client": "riot_client",
	"spotify":     "spotify",
	"obs":         "obs", "obs studio": "obs",
	"discord":     "discord",
	"vs code":     "vscode", "vscode": "vscode", "visual studio code": "vscode",
	"antigravity": "antigravity",
	"word":        "word", "microsoft word": "word", "ms word": "word",
	"notepad":    "notepad",
	"calculator": "calculator", "calc": "calculator",
	"settings": "settings", "windows settings": "settings",
	"explorer": "explorer", "file explorer": "explorer",
	"task manager": "taskmgr", "taskmgr": "taskmgr",
	"paint": "mspaint", "ms paint": "mspaint",
	"terminal": "wt", "windows terminal": "wt",
	"snipping tool": "snippingtool",
}

var nonAppTargets = map[string]bool{
	"window": true, "this window": true, "active window": true,
	"tab": true, "this tab": true, "current tab": true,
	"pc": true, "computer": true, "laptop": true, "system": true,
	"screen": true, "display": true, "desktop": true, "fullscreen": true, "full screen": true,
	"music": true, "song": true, "track": true, "media": true,
	"app": true, "application": true, "browser": true,
	"it": true, "that": true, "this": true, "everything": true,
	"entry without a hostname": true,
}

func clearNativeIntentCache() {
	nativeIntentCacheMu.Lock()
	nativeIntentCache = make(map[string]geminiFunctionCall, 64)
	nativeIntentCacheMu.Unlock()
}

func cloneFunctionCall(call geminiFunctionCall) geminiFunctionCall {
	cloned := geminiFunctionCall{Name: call.Name, ID: call.ID}
	if call.Args != nil {
		cloned.Args = make(map[string]json.RawMessage, len(call.Args))
		for k, v := range call.Args {
			copied := make(json.RawMessage, len(v))
			copy(copied, v)
			cloned.Args[k] = copied
		}
	}
	return cloned
}

func shouldCacheIntent(call geminiFunctionCall) bool {
	switch call.Name {
	case "type_text", "search_web", "spotify_search", "open_url":
		return false
	case "browser_dom_action":
		var op, rawURL string
		if raw, ok := call.Args["operation"]; ok {
			_ = json.Unmarshal(raw, &op)
		}
		if raw, ok := call.Args["url"]; ok {
			_ = json.Unmarshal(raw, &rawURL)
		}
		return op == "navigate" && !strings.Contains(rawURL, "?") && !strings.Contains(rawURL, "#search")
	case "spotify_play":
		_, hasQuery := call.Args["query"]
		return !hasQuery
	case "document_action":
		_, hasTitle := call.Args["title"]
		return !hasTitle
	default:
		return true
	}
}

func isDataQueryIntent(call geminiFunctionCall) bool {
	var op string
	if raw, ok := call.Args["operation"]; ok {
		_ = json.Unmarshal(raw, &op)
		op = strings.ToLower(strings.TrimSpace(op))
	}
	switch call.Name {
	case "ping", "get_status", "list_applications", "list_audio_devices", "list_routines":
		return true
	case "display_action":
		return op == "list" || op == "get_brightness"
	case "audio_control":
		return op == "get"
	case "media_control", "window_action":
		return op == "list"
	case "document_action":
		return op == "list" || op == "read"
	case "open_folder":
		return op == "list"
	case "bluetooth_action":
		return op == "status" || op == "list" || op == "device_status"
	case "browser_dom_action":
		return op == "read_visible_text" || op == "read_title" || op == "read_headings" || op == "read_article" ||
			op == "find_section" || op == "list_tabs" || op == "read_tables" || op == "read_links" ||
			op == "find_elements" || op == "check_playback"
	default:
		return false
	}
}

func normalizeIntentText(raw string) string {
	s := strings.TrimSpace(raw)
	for i := 0; i < 6; i++ {
		next := nativeLeadingPolite.ReplaceAllString(s, "")
		if next == s {
			break
		}
		s = strings.TrimSpace(next)
	}
	s = strings.TrimRight(s, ".!?,")
	s = strings.TrimSpace(s)
	for i := 0; i < 4; i++ {
		next := nativeTrailingPolite.ReplaceAllString(s, "")
		if next == s {
			break
		}
		s = strings.TrimSpace(strings.TrimRight(next, ".!?,"))
	}
	return strings.Join(strings.Fields(s), " ")
}

func deterministicNativeIntent(message string) (geminiFunctionCall, bool) {
	call, matched, _ := deterministicNativeIntentWithCache(message)
	return call, matched
}

func deterministicNativeIntentWithCache(message string) (geminiFunctionCall, bool, bool) {
	rawTrimmed := strings.TrimSpace(message)
	if rawTrimmed == "" {
		return geminiFunctionCall{}, false, false
	}

	// Direct text input: preserve exact payload after "type " (with optional polite prefix).
	if matches := nativeTypeIntent.FindStringSubmatch(rawTrimmed); len(matches) == 2 {
		payload := matches[1]
		if len(payload) > 0 && len(payload) <= 4000 && !hasControlChar(payload) {
			return nativeCall("type_text", map[string]any{"text": payload}), true, false
		}
	}

	text := normalizeIntentText(rawTrimmed)
	if text == "" {
		return geminiFunctionCall{}, false, false
	}
	lower := strings.ToLower(text)

	nativeIntentCacheMu.RLock()
	cached, found := nativeIntentCache[lower]
	nativeIntentCacheMu.RUnlock()
	if found {
		return cloneFunctionCall(cached), true, true
	}

	call, matched := resolveNormalizedIntent(text, lower)
	cacheable := matched && shouldCacheIntent(call)
	if cacheable {
		nativeIntentCacheMu.Lock()
		if len(nativeIntentCache) >= maxNativeIntentCacheEntries {
			nativeIntentCache = make(map[string]geminiFunctionCall, 64)
		}
		nativeIntentCache[lower] = cloneFunctionCall(call)
		nativeIntentCacheMu.Unlock()
	}
	return call, matched, cacheable
}

func resolveNormalizedIntent(text, lower string) (geminiFunctionCall, bool) {
	switch lower {
	case "ping", "check connection":
		return nativeCall("ping", map[string]any{}), true
	case "status", "check status", "get status", "system status", "system stats", "system statistics",
		"battery", "check battery", "battery percentage", "battery level", "battery status",
		"cpu", "cpu usage", "check cpu", "check cpu usage", "what is my cpu usage", "what's my cpu usage",
		"ram", "ram usage", "memory", "memory usage", "check ram", "check ram usage", "what is my ram usage", "what's my ram usage",
		"storage", "disk space", "check storage", "free space", "how much free space", "how much storage",
		"wifi status", "wi-fi status", "check wifi", "check wi-fi", "check wifi status", "check wi-fi status",
		"connection speed", "internet speed", "network status", "check network", "check internet", "internet status":
		return nativeCall("get_status", map[string]any{}), true
	case "list windows", "show windows", "list open windows", "show open windows", "list all windows",
		"show all windows", "list running windows", "list windows windows", "what windows are open",
		"which windows are open", "show open windows on windows", "list windows on windows":
		return nativeCall("window_action", map[string]any{"operation": "list"}), true
	case "list apps", "show apps", "list applications", "show applications",
		"list installed apps", "list installed applications", "show installed apps",
		"show installed applications", "what apps are installed", "list windows apps":
		return nativeCall("list_applications", map[string]any{}), true
	case "maximize", "maximize window", "maximize this window":
		return nativeCall("window_action", map[string]any{"operation": "maximize"}), true
	case "minimize", "minimise", "minimize window", "minimise window", "minimize this window":
		return nativeCall("window_action", map[string]any{"operation": "minimize"}), true
	case "restore", "restore window", "restore this window":
		return nativeCall("window_action", map[string]any{"operation": "restore"}), true
	case "close window", "close this window", "close active window":
		return nativeCall("window_action", map[string]any{"operation": "close"}), true
	case "switch window", "switch windows", "next window":
		return nativeCall("window_action", map[string]any{"operation": "switch", "direction": "next"}), true
	case "previous window", "last window":
		return nativeCall("window_action", map[string]any{"operation": "switch", "direction": "previous"}), true
	case "copy", "cut", "paste", "undo", "redo", "save", "find":
		return nativeCall("keyboard_shortcut", map[string]any{"shortcut": lower}), true
	case "select all":
		return nativeCall("keyboard_shortcut", map[string]any{"shortcut": "select_all"}), true
	case "new tab", "open new tab", "open a new tab", "chrome new tab", "open chrome new tab":
		return nativeCall("browser_action", map[string]any{"operation": "new_tab"}), true
	case "close tab", "close this tab", "close current tab":
		return nativeCall("browser_action", map[string]any{"operation": "close_tab"}), true
	case "reopen tab", "reopen closed tab":
		return nativeCall("browser_action", map[string]any{"operation": "reopen_tab"}), true
	case "next tab":
		return nativeCall("browser_action", map[string]any{"operation": "next_tab"}), true
	case "previous tab":
		return nativeCall("browser_action", map[string]any{"operation": "previous_tab"}), true
	case "refresh", "reload", "refresh page", "reload page", "refresh tab", "reload tab":
		return nativeCall("browser_action", map[string]any{"operation": "refresh"}), true
	case "go back", "back":
		return nativeCall("browser_action", map[string]any{"operation": "back"}), true
	case "go forward", "forward":
		return nativeCall("browser_action", map[string]any{"operation": "forward"}), true
	case "mute", "mute audio", "mute sound":
		return nativeCall("audio_control", map[string]any{"target": "speakers", "operation": "mute"}), true
	case "unmute", "unmute audio", "unmute sound":
		return nativeCall("audio_control", map[string]any{"target": "speakers", "operation": "unmute"}), true
	case "louder":
		return nativeCall("audio_control", map[string]any{"target": "speakers", "operation": "volume_up"}), true
	case "quieter", "softer":
		return nativeCall("audio_control", map[string]any{"target": "speakers", "operation": "volume_down"}), true
	case "check volume", "get volume", "what is my volume", "current volume":
		return nativeCall("audio_control", map[string]any{"target": "speakers", "operation": "get"}), true
	case "list documents", "show documents":
		return nativeCall("document_action", map[string]any{"operation": "list", "folder": "configured"}), true
	case "list routines", "show routines":
		return nativeCall("list_routines", map[string]any{}), true
	case "get brightness", "check brightness", "what is my brightness", "current brightness":
		return nativeCall("display_action", map[string]any{"operation": "get_brightness", "display_index": 0}), true
	case "brighter", "brighten screen", "brighten the screen", "brighten display":
		return nativeCall("display_action", map[string]any{"operation": "brightness_up", "display_index": 0}), true
	case "dimmer", "dim screen", "dim the screen", "dim display":
		return nativeCall("display_action", map[string]any{"operation": "brightness_down", "display_index": 0}), true
	case "lock", "lock pc", "lock screen", "lock computer", "lock laptop":
		return nativeCall("power_action", map[string]any{"operation": "lock"}), true
	case "sleep", "sleep pc", "sleep computer", "put pc to sleep", "put computer to sleep", "go to sleep":
		return nativeCall("power_action", map[string]any{"operation": "sleep"}), true
	case "restart", "restart pc", "restart computer", "restart laptop", "reboot", "reboot pc", "reboot computer":
		return nativeCall("power_action", map[string]any{"operation": "restart"}), true
	case "shutdown", "shut down", "shutdown pc", "shut down pc", "shut down computer", "shutdown computer", "turn off pc", "turn off computer":
		return nativeCall("power_action", map[string]any{"operation": "shutdown"}), true
	case "screenshot", "take screenshot", "take a screenshot", "capture screen", "capture screenshot",
		"take a fullscreen screenshot", "take fullscreen screenshot", "take full screenshot",
		"fullscreen screenshot", "full screenshot", "screenshot screen", "screenshot my screen",
		"take a screenshot of my screen", "take a screenshot of the screen":
		return nativeCall("take_screenshot", map[string]any{}), true
	case "bluetooth", "bluetooth status", "check bluetooth", "check bluetooth status",
		"bluetooth devices", "connected bluetooth devices", "list bluetooth", "list bluetooth devices",
		"is bluetooth on", "what is connected to bluetooth", "what's connected to bluetooth",
		"what's connected on bluetooth", "bluetooth connections", "bluetooth info":
		return nativeCall("bluetooth_action", map[string]any{"operation": "status"}), true
	case "turn on bluetooth", "enable bluetooth", "bluetooth on", "switch on bluetooth":
		return nativeCall("bluetooth_action", map[string]any{"operation": "enable"}), true
	case "turn off bluetooth", "disable bluetooth", "bluetooth off", "switch off bluetooth":
		return nativeCall("bluetooth_action", map[string]any{"operation": "disable"}), true
	}

	if matches := nativeBluetoothDisconnectIntent.FindStringSubmatch(text); len(matches) == 2 {
		target := strings.TrimSpace(matches[1])
		if target != "" && len(target) <= 128 && strings.ToLower(target) != "wifi" && strings.ToLower(target) != "wi-fi" {
			return nativeCall("bluetooth_action", map[string]any{"operation": "disconnect", "target": target}), true
		}
	}
	if matches := nativeBluetoothDeviceStatusIntent.FindStringSubmatch(text); len(matches) == 3 {
		target := strings.TrimSpace(matches[1])
		if target == "" {
			target = strings.TrimSpace(matches[2])
		}
		if target != "" && len(target) <= 128 && strings.ToLower(target) != "status" && strings.ToLower(target) != "devices" {
			return nativeCall("bluetooth_action", map[string]any{"operation": "device_status", "target": target}), true
		}
	}

	if nativeDriveSpaceIntent.MatchString(text) || nativeSystemStatsIntent.MatchString(text) || nativePcStatusNatural.MatchString(text) {
		return nativeCall("get_status", map[string]any{}), true
	}
	if matches := nativeNaturalMuteIntent.FindStringSubmatch(text); len(matches) == 2 {
		op := strings.ToLower(strings.TrimSpace(matches[1]))
		return nativeCall("audio_control", map[string]any{"target": "speakers", "operation": op}), true
	}
	if matches := nativeNaturalVolumeIntent.FindStringSubmatch(text); len(matches) == 3 {
		low := strings.ToLower(text)
		op := "volume_up"
		if strings.HasPrefix(low, "lower") || strings.EqualFold(matches[1], "down") {
			op = "volume_down"
		}
		args := map[string]any{"target": "speakers", "operation": op}
		if matches[2] != "" {
			if delta, err := strconv.Atoi(matches[2]); err == nil && delta >= 1 && delta <= 100 {
				args["value"] = delta
			}
		}
		return nativeCall("audio_control", args), true
	}
	if matches := nativeNaturalBrightnessIntent.FindStringSubmatch(text); len(matches) == 3 {
		op := "brightness_up"
		if strings.EqualFold(matches[1], "dimmer") {
			op = "brightness_down"
		}
		args := map[string]any{"operation": op, "display_index": 0}
		if matches[2] != "" {
			if delta, err := strconv.Atoi(matches[2]); err == nil && delta >= 1 && delta <= 100 {
				args["value"] = delta
			}
		}
		return nativeCall("display_action", args), true
	}
	if matches := nativeBringFrontIntent.FindStringSubmatch(text); len(matches) == 3 {
		rawTarget := strings.TrimSpace(matches[1])
		if rawTarget == "" {
			rawTarget = strings.TrimSpace(matches[2])
		}
		target := strings.ToLower(rawTarget)
		if app, exists := nativeApplicationPhrases[target]; exists {
			return nativeCall("window_action", map[string]any{"operation": "focus", "app": app}), true
		}
		if !nonAppTargets[target] && len(strings.Fields(rawTarget)) <= 3 && safeLaunchAppName(rawTarget) {
			return nativeCall("window_action", map[string]any{"operation": "focus", "app": rawTarget}), true
		}
	}
	if matches := nativeSwitchTabIntent.FindStringSubmatch(text); len(matches) == 2 {
		index, err := strconv.Atoi(matches[1])
		if err == nil && index >= 1 && index <= 9 {
			return nativeCall("browser_action", map[string]any{"operation": "switch_tab", "value": index}), true
		}
	}
	if matches := nativeRoutineIntent.FindStringSubmatch(text); len(matches) == 2 {
		name := strings.TrimSpace(matches[1])
		if name != "" {
			return nativeCall("run_routine", map[string]any{"target": name}), true
		}
	}
	// Check folders before generic launch so "open downloads" routes to open_folder.
	if matches := nativeFolderIntent.FindStringSubmatch(text); len(matches) == 2 {
		return nativeCall("open_folder", map[string]any{"folder": strings.ToLower(matches[1]), "operation": "open"}), true
	}
	if matches := nativeOpenDocIntent.FindStringSubmatch(text); len(matches) == 2 {
		title := strings.TrimSpace(matches[1])
		if title != "" && len(title) <= 120 && !strings.ContainsAny(title, `/\:`) && !strings.Contains(title, "..") {
			return nativeCall("document_action", map[string]any{"operation": "open", "title": title, "folder": "configured"}), true
		}
	}
	if matches := nativeScreenshotAppIntent.FindStringSubmatch(text); len(matches) == 2 {
		rawTarget := strings.TrimSpace(matches[1])
		target := strings.ToLower(rawTarget)
		if target == "screen" || target == "desktop" || target == "fullscreen" || target == "full screen" || target == "my screen" || target == "the screen" {
			return nativeCall("take_screenshot", map[string]any{}), true
		}
		if app, exists := nativeApplicationPhrases[target]; exists {
			return nativeCall("take_screenshot", map[string]any{"app": app}), true
		}
		if !nonAppTargets[target] && len(strings.Fields(rawTarget)) <= 3 && safeLaunchAppName(rawTarget) {
			return nativeCall("take_screenshot", map[string]any{"app": rawTarget}), true
		}
	}
	if matches := nativeSnapAppIntent.FindStringSubmatch(text); len(matches) == 3 {
		rawApp := strings.TrimSpace(matches[1])
		appPhrase := strings.ToLower(rawApp)
		pos := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(matches[2])), " ", "_")
		if app, exists := nativeApplicationPhrases[appPhrase]; exists {
			return nativeCall("window_action", map[string]any{"operation": "snap", "app": app, "position": pos}), true
		}
		if !nonAppTargets[appPhrase] && len(strings.Fields(rawApp)) <= 3 && safeLaunchAppName(rawApp) {
			return nativeCall("window_action", map[string]any{"operation": "snap", "app": rawApp, "position": pos}), true
		}
	}
	if matches := nativeSnapActiveIntent.FindStringSubmatch(text); len(matches) == 2 {
		pos := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(matches[1])), " ", "_")
		return nativeCall("window_action", map[string]any{"operation": "snap", "position": pos}), true
	}
	if matches := nativeSpotifyPlayOpenIntent.FindStringSubmatch(text); len(matches) == 2 {
		query := strings.TrimSpace(matches[1])
		args := map[string]any{}
		if query != "" && len(query) <= 512 {
			args["query"] = query
		}
		return nativeCall("spotify_play", args), true
	}
	if matches := nativeSpotifyPlayOnIntent.FindStringSubmatch(text); len(matches) == 2 {
		query := strings.TrimSpace(matches[1])
		if query != "" && len(query) <= 512 {
			return nativeCall("spotify_play", map[string]any{"query": query}), true
		}
	}
	if matches := nativeSpotifyPrefixPlayIntent.FindStringSubmatch(text); len(matches) == 2 {
		query := strings.TrimSpace(matches[1])
		if query != "" && len(query) <= 512 {
			return nativeCall("spotify_play", map[string]any{"query": query}), true
		}
	}
	if matches := nativeSpotifySearchIntent.FindStringSubmatch(text); len(matches) == 2 {
		query := strings.TrimSpace(matches[1])
		if query != "" && len(query) <= 512 {
			return nativeCall("spotify_search", map[string]any{"query": query}), true
		}
	}
	if matches := nativeSearchIntent.FindStringSubmatch(text); len(matches) == 3 {
		query := strings.TrimSpace(matches[2])
		if query != "" && len(query) <= 512 {
			return nativeCall("search_web", map[string]any{
				"engine": strings.ToLower(matches[1]), "query": query, "browser": "default",
			}), true
		}
	}
	if matches := nativeSearchOnIntent.FindStringSubmatch(text); len(matches) == 3 {
		query := strings.TrimSpace(matches[1])
		if query != "" && len(query) <= 512 {
			return nativeCall("search_web", map[string]any{
				"engine": strings.ToLower(matches[2]), "query": query, "browser": "default",
			}), true
		}
	}
	if matches := nativeGoogleQuickIntent.FindStringSubmatch(text); len(matches) == 2 {
		query := strings.TrimSpace(matches[1])
		if query != "" && len(query) <= 512 && strings.ToLower(query) != "chrome" {
			return nativeCall("search_web", map[string]any{
				"engine": "google", "query": query, "browser": "default",
			}), true
		}
	}
	if !nativeMultiStepConnector.MatchString(text) {
		if matches := nativeSiteSearchIntent.FindStringSubmatch(text); len(matches) == 3 {
			siteName := strings.TrimSpace(matches[1])
			query := strings.TrimSpace(matches[2])
			if site, ok := lookupSite(siteName); ok && site.LegacyOpenWebsite != "google" && site.LegacyOpenWebsite != "youtube" {
				if searchURL, ok := buildSiteSearchURL(site, query); ok {
					return nativeCall("browser_dom_action", map[string]any{"operation": "navigate", "url": searchURL}), true
				}
			}
		}
		if matches := nativeSiteSearchOnIntent.FindStringSubmatch(text); len(matches) == 3 {
			query := strings.TrimSpace(matches[1])
			siteName := strings.TrimSpace(matches[2])
			if site, ok := lookupSite(siteName); ok && site.LegacyOpenWebsite != "google" && site.LegacyOpenWebsite != "youtube" {
				if searchURL, ok := buildSiteSearchURL(site, query); ok {
					return nativeCall("browser_dom_action", map[string]any{"operation": "navigate", "url": searchURL}), true
				}
			}
		}
	}
	if matches := nativeSiteGoToIntent.FindStringSubmatch(text); len(matches) == 2 && !nativeMultiStepConnector.MatchString(text) {
		rawTarget := strings.TrimSpace(matches[1])
		if _, _, subURL, ok := lookupSiteSubroute(rawTarget); ok {
			return nativeCall("browser_dom_action", map[string]any{"operation": "navigate", "url": subURL}), true
		}
		if strings.HasPrefix(lower, "go to ") || strings.HasPrefix(lower, "visit ") {
			if site, ok := lookupSite(rawTarget); ok {
				if site.LegacyOpenWebsite != "" {
					return nativeCall("open_website", map[string]any{"target": site.LegacyOpenWebsite, "browser": "default"}), true
				}
				return nativeCall("browser_dom_action", map[string]any{"operation": "navigate", "url": site.URL}), true
			}
		}
	}
	if matches := nativeWindowOpIntent.FindStringSubmatch(text); len(matches) == 3 {
		op := strings.ToLower(strings.TrimSpace(matches[1]))
		rawTarget := strings.TrimSpace(matches[2])
		target := strings.ToLower(rawTarget)
		if strings.HasPrefix(op, "switch") {
			op = "focus"
		} else if op == "minimise" {
			op = "minimize"
		}
		if app, exists := nativeApplicationPhrases[target]; exists {
			return nativeCall("window_action", map[string]any{"operation": op, "app": app}), true
		}
		if !nonAppTargets[target] && len(strings.Fields(rawTarget)) <= 3 && safeLaunchAppName(rawTarget) {
			return nativeCall("window_action", map[string]any{"operation": op, "app": rawTarget}), true
		}
	}
	if matches := nativeLaunchIntent.FindStringSubmatch(text); len(matches) == 2 {
		rawTarget := strings.TrimSpace(matches[1])
		// Strip trailing desktop qualifiers ("app", "on windows") while preserving "web".
		cleanedTarget := strings.TrimSpace(nativeAppTrailingQualifier.ReplaceAllString(rawTarget, ""))
		if cleanedTarget != "" {
			rawTarget = cleanedTarget
		}
		target := strings.ToLower(rawTarget)
		if target == "entry without a hostname" {
			return geminiFunctionCall{}, false
		}
		if app, exists := nativeApplicationPhrases[target]; exists {
			return nativeCall("launch_application", map[string]any{"app": app}), true
		}
		if _, _, subURL, ok := lookupSiteSubroute(rawTarget); ok {
			return nativeCall("browser_dom_action", map[string]any{"operation": "navigate", "url": subURL}), true
		}
		if site, ok := lookupSite(rawTarget); ok {
			if site.LegacyOpenWebsite != "" {
				return nativeCall("open_website", map[string]any{"target": site.LegacyOpenWebsite, "browser": "default"}), true
			}
			return nativeCall("browser_dom_action", map[string]any{"operation": "navigate", "url": site.URL}), true
		}
		switch target {
		case "google", "youtube", "twitch", "chatgpt":
			return nativeCall("open_website", map[string]any{"target": target, "browser": "default"}), true
		case "netflix", "wikipedia", "prime video", "disney+", "hotstar", "hulu":
			return nativeCall("browser_dom_action", map[string]any{"operation": "navigate", "url": knownSiteURLs[target]}), true
		}
		// Conservative 1-edit typo fallback against known app aliases (unique match only).
		if app, ok := fuzzyMatchKnownApp(target); ok {
			return nativeCall("launch_application", map[string]any{"app": app}), true
		}
		if !nonAppTargets[target] && !strings.Contains(target, " and ") &&
			len(strings.Fields(rawTarget)) <= 3 && safeLaunchAppName(rawTarget) {
			return nativeCall("launch_application", map[string]any{"app": rawTarget}), true
		}
	}
	if matches := nativeBrightnessSetIntent.FindStringSubmatch(text); len(matches) == 2 {
		value, err := strconv.Atoi(matches[1])
		if err == nil && value <= 100 {
			return nativeCall("display_action", map[string]any{
				"operation": "set_brightness", "display_index": 0, "value": value,
			}), true
		}
	}
	if matches := nativeBrightnessStepIntent.FindStringSubmatch(text); len(matches) == 4 {
		dir := strings.ToLower(matches[1])
		if dir == "" {
			verb := strings.ToLower(matches[2])
			if verb == "increase" || verb == "raise" || strings.HasPrefix(verb, "turn up") || verb == "brighten" {
				dir = "up"
			} else {
				dir = "down"
			}
		}
		args := map[string]any{"operation": "brightness_" + dir, "display_index": 0}
		if matches[3] != "" {
			delta, err := strconv.Atoi(matches[3])
			if err != nil || delta < 1 || delta > 100 {
				return geminiFunctionCall{}, false
			}
			args["value"] = delta
		}
		return nativeCall("display_action", args), true
	}
	if matches := nativeVolumeIntent.FindStringSubmatch(text); len(matches) == 2 {
		value, err := strconv.Atoi(matches[1])
		if err == nil && value <= 100 {
			return nativeCall("audio_control", map[string]any{
				"target": "speakers", "operation": "set_volume", "value": value,
			}), true
		}
	}
	if matches := nativeVolumeStepIntent.FindStringSubmatch(text); len(matches) == 4 {
		dir := strings.ToLower(matches[1])
		if dir == "" {
			verb := strings.ToLower(matches[2])
			if verb == "increase" || verb == "raise" || strings.HasPrefix(verb, "turn up") {
				dir = "up"
			} else {
				dir = "down"
			}
		}
		args := map[string]any{"target": "speakers", "operation": "volume_" + dir}
		if matches[3] != "" {
			delta, err := strconv.Atoi(matches[3])
			if err != nil || delta < 1 || delta > 100 {
				return geminiFunctionCall{}, false
			}
			args["value"] = delta
		}
		return nativeCall("audio_control", args), true
	}
	if matches := nativeAudioIntent.FindStringSubmatch(text); len(matches) == 3 {
		op := strings.ToLower(matches[1])
		if op == "toggle" {
			op = "toggle_mute"
		}
		target := strings.ToLower(matches[2])
		if target == "mic" {
			target = "microphone"
		} else if target == "speaker" {
			target = "speakers"
		}
		return nativeCall("audio_control", map[string]any{
			"target": target, "operation": op,
		}), true
	}
	if matches := nativeMediaIntent.FindStringSubmatch(text); len(matches) == 2 {
		operation := strings.ToLower(matches[1])
		switch operation {
		case "resume":
			operation = "play"
		case "skip":
			operation = "next"
		case "last":
			operation = "previous"
		}
		return nativeCall("media_control", map[string]any{"operation": operation}), true
	}
	return geminiFunctionCall{}, false
}

func parseGenerateAndTypeIntent(message string) (prompt string, app string, ok bool) {
	trimmed := strings.TrimSpace(message)
	if matches := nativeGenerateAndTypeIntent.FindStringSubmatch(trimmed); len(matches) == 3 {
		prompt = strings.TrimSpace(matches[1])
		if prompt == "" {
			return "", "", false
		}
		appPhrase := strings.ToLower(strings.TrimSpace(matches[2]))
		if appPhrase != "" {
			resolved, exists := nativeApplicationPhrases[appPhrase]
			if !exists {
				return "", "", false
			}
			app = resolved
		}
		return prompt, app, true
	}
	if matches := nativeWriteInAppIntent.FindStringSubmatch(trimmed); len(matches) == 3 {
		prompt = strings.TrimSpace(matches[1])
		appPhrase := strings.ToLower(strings.Join(strings.Fields(matches[2]), " "))
		if resolved, exists := nativeApplicationPhrases[appPhrase]; exists && prompt != "" {
			return prompt, resolved, true
		}
	}
	if matches := nativeOpenAndWriteIntent.FindStringSubmatch(trimmed); len(matches) == 3 {
		appPhrase := strings.ToLower(strings.Join(strings.Fields(matches[1]), " "))
		prompt = strings.TrimSpace(matches[2])
		if resolved, exists := nativeApplicationPhrases[appPhrase]; exists && prompt != "" {
			return prompt, resolved, true
		}
	}
	return "", "", false
}

func sanitizeMultilineGeneratedText(raw string) string {
	clean := strings.ToValidUTF8(raw, "")
	clean = strings.ReplaceAll(clean, "\r\n", "\n")
	clean = strings.ReplaceAll(clean, "\r", "\n")
	// Drop markdown code fence lines if the model ever wraps output.
	rawLines := strings.Split(clean, "\n")
	lines := make([]string, 0, len(rawLines))
	for _, line := range rawLines {
		t := strings.TrimSpace(line)
		if strings.HasPrefix(t, "```") {
			continue
		}
		var b strings.Builder
		b.Grow(len(line))
		for _, r := range line {
			if r == '\t' {
				b.WriteRune(' ')
			} else if r >= 0x20 {
				b.WriteRune(r)
			}
		}
		lines = append(lines, strings.TrimRight(b.String(), " "))
	}
	for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	return truncateUTF8(strings.Join(lines, "\n"), 4000)
}

func sanitizeGeneratedTypeText(raw string) string {
	clean := strings.ToValidUTF8(raw, "")
	var b strings.Builder
	b.Grow(len(clean))
	for _, r := range clean {
		if r < 0x20 {
			b.WriteRune(' ')
		} else {
			b.WriteRune(r)
		}
	}
	normalized := strings.Join(strings.Fields(b.String()), " ")
	return truncateUTF8(normalized, 4000)
}

func hasControlChar(value string) bool {
	for _, ch := range value {
		if ch < 0x20 {
			return true
		}
	}
	return false
}

func editDistanceOne(a, b string) bool {
	if a == b {
		return false
	}
	la, lb := len(a), len(b)
	diff := la - lb
	if diff < -1 || diff > 1 {
		return false
	}
	// Check single transposition (e.g. "discrod" -> "discord").
	if la == lb {
		mismatches := 0
		var pos [2]int
		for i := 0; i < la; i++ {
			if a[i] != b[i] {
				if mismatches >= 2 {
					return false
				}
				pos[mismatches] = i
				mismatches++
			}
		}
		if mismatches == 1 {
			return true
		}
		return mismatches == 2 && pos[1] == pos[0]+1 && a[pos[0]] == b[pos[1]] && a[pos[1]] == b[pos[0]]
	}
	// Check single insertion/deletion.
	if la > lb {
		a, b = b, a
		la, lb = lb, la
	}
	i, j, skips := 0, 0, 0
	for i < la && j < lb {
		if a[i] == b[j] {
			i++
			j++
			continue
		}
		skips++
		if skips > 1 {
			return false
		}
		j++
	}
	return true
}

func fuzzyMatchKnownApp(target string) (string, bool) {
	if len(target) < 5 || strings.Contains(target, " ") {
		return "", false
	}
	matchedApp := ""
	for alias, canonical := range nativeApplicationPhrases {
		if len(alias) < 5 || strings.Contains(alias, " ") {
			continue
		}
		if editDistanceOne(target, alias) {
			if matchedApp != "" && matchedApp != canonical {
				return "", false // ambiguous tie — never substitute unrelated app
			}
			matchedApp = canonical
		}
	}
	return matchedApp, matchedApp != ""
}

func nativeCall(name string, arguments map[string]any) geminiFunctionCall {
	args := make(map[string]json.RawMessage, len(arguments))
	for key, value := range arguments {
		encoded, _ := json.Marshal(value)
		args[key] = encoded
	}
	return geminiFunctionCall{Name: name, Args: args}
}
