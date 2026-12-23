package main

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

var nativeTypeIntent = regexp.MustCompile(`(?i)^type\s+(.+)$`)
var nativeGenerateAndTypeIntent = regexp.MustCompile(`(?i)^generate\s+(.+?)\s+and\s+type(?:\s+(?:it|that|this))?(?:\s+out)?(?:\s+(?:in|into)\s+(?:the\s+)?([A-Za-z ]+))?[.!?]*$`)
var nativeSpotifyPlayOpenIntent = regexp.MustCompile(`(?i)^(?:open|launch|start)\s+spotify\s+and\s+play(?:\s+(.+))?$`)
var nativeSpotifyPlayOnIntent = regexp.MustCompile(`(?i)^play\s+(.+?)\s+on\s+spotify$`)
var nativeLaunchIntent = regexp.MustCompile(`(?i)^(?:open|launch|start)\s+(?:the\s+)?(.+)$`)
var nativeFolderIntent = regexp.MustCompile(`(?i)^open\s+(?:my\s+|the\s+)?(desktop|documents|downloads|pictures|music|videos|configured)\s+folder$`)
var nativeOpenDocIntent = regexp.MustCompile(`(?i)^open\s+document\s+(.+)$`)
var nativeSearchIntent = regexp.MustCompile(`(?i)^search\s+(google|youtube)\s+for\s+(.+)$`)
var nativeSpotifySearchIntent = regexp.MustCompile(`(?i)^search\s+spotify\s+for\s+(.+)$`)
var nativeVolumeIntent = regexp.MustCompile(`(?i)^set\s+(?:the\s+)?volume\s+to\s+(\d{1,3})%?$`)
var nativeVolumeStepIntent = regexp.MustCompile(`(?i)^volume\s+(up|down)(?:\s+(?:by\s+)?(\d{1,3})%?)?$`)
var nativeBrightnessSetIntent = regexp.MustCompile(`(?i)^(?:set\s+(?:the\s+)?(?:screen|display)?\s*brightness\s+to|brightness)\s+(\d{1,3})%?$`)
var nativeBrightnessStepIntent = regexp.MustCompile(`(?i)^(?:brightness\s+(up|down)|(increase|decrease)\s+(?:the\s+)?(?:screen|display)?\s*brightness)(?:\s+(?:by\s+)?(\d{1,3})%?)?$`)
var nativeAudioIntent = regexp.MustCompile(`(?i)^(mute|unmute)\s+(microphone|speakers?)$`)
var nativeMediaIntent = regexp.MustCompile(`(?i)^(play|pause|next|previous)(?:\s+(?:track|song|music))?$`)
var nativeWindowOpIntent = regexp.MustCompile(`(?i)^(focus|switch\s+to|minimize|minimise|maximize|restore|close)\s+(?:the\s+)?(.+)$`)
var nativeSnapAppIntent = regexp.MustCompile(`(?i)^snap\s+(?:the\s+)?(.+?)\s+(left|right|top|bottom|top[_\s]left|top[_\s]right|bottom[_\s]left|bottom[_\s]right|center)$`)
var nativeSnapActiveIntent = regexp.MustCompile(`(?i)^snap\s+(left|right|top|bottom|top[_\s]left|top[_\s]right|bottom[_\s]left|bottom[_\s]right|center)$`)
var nativeSwitchTabIntent = regexp.MustCompile(`(?i)^switch\s+to\s+tab\s+([1-9])$`)
var nativeRoutineIntent = regexp.MustCompile(`(?i)^(?:run|start)\s+routine\s+([A-Za-z0-9 _-]{1,64})$`)

var nativeApplicationPhrases = map[string]string{
	"chrome": "chrome", "google chrome": "chrome",
	"brave":   "brave",
	"edge":    "edge", "microsoft edge": "edge",
	"firefox": "firefox", "mozilla firefox": "firefox",
	"valorant":    "valorant",
	"riot client": "riot_client",
	"spotify":     "spotify",
	"obs":         "obs", "obs studio": "obs",
	"discord":     "discord",
	"vs code":     "vscode", "visual studio code": "vscode",
	"antigravity": "antigravity",
	"word":        "word", "microsoft word": "word",
	"notepad":     "notepad",
	"calculator":  "calculator",
}

func deterministicNativeIntent(message string) (geminiFunctionCall, bool) {
	rawTrimmed := strings.TrimSpace(message)
	if rawTrimmed == "" {
		return geminiFunctionCall{}, false
	}

	// Direct text input: anything starting with "type " types the exact text that follows.
	if matches := nativeTypeIntent.FindStringSubmatch(rawTrimmed); len(matches) == 2 {
		payload := matches[1]
		if len(payload) > 0 && len(payload) <= 4000 && !hasControlChar(payload) {
			return nativeCall("type_text", map[string]any{"text": payload}), true
		}
	}

	text := strings.TrimSpace(strings.TrimSuffix(rawTrimmed, "."))
	lower := strings.ToLower(text)

	switch lower {
	case "ping", "check connection":
		return nativeCall("ping", map[string]any{}), true
	case "status", "check status", "get status", "battery", "check battery", "cpu", "ram", "storage", "disk space":
		return nativeCall("get_status", map[string]any{}), true
	case "list windows", "show windows":
		return nativeCall("window_action", map[string]any{"operation": "list"}), true
	case "switch window", "next window":
		return nativeCall("window_action", map[string]any{"operation": "switch", "direction": "next"}), true
	case "previous window", "last window":
		return nativeCall("window_action", map[string]any{"operation": "switch", "direction": "previous"}), true
	case "copy", "cut", "paste", "undo", "redo", "save":
		return nativeCall("keyboard_shortcut", map[string]any{"shortcut": lower}), true
	case "select all":
		return nativeCall("keyboard_shortcut", map[string]any{"shortcut": "select_all"}), true
	case "new tab":
		return nativeCall("browser_action", map[string]any{"operation": "new_tab"}), true
	case "close tab":
		return nativeCall("browser_action", map[string]any{"operation": "close_tab"}), true
	case "reopen tab":
		return nativeCall("browser_action", map[string]any{"operation": "reopen_tab"}), true
	case "next tab":
		return nativeCall("browser_action", map[string]any{"operation": "next_tab"}), true
	case "previous tab":
		return nativeCall("browser_action", map[string]any{"operation": "previous_tab"}), true
	case "refresh", "refresh page", "refresh tab":
		return nativeCall("browser_action", map[string]any{"operation": "refresh"}), true
	case "go back":
		return nativeCall("browser_action", map[string]any{"operation": "back"}), true
	case "go forward":
		return nativeCall("browser_action", map[string]any{"operation": "forward"}), true
	case "mute":
		return nativeCall("audio_control", map[string]any{"target": "speakers", "operation": "mute"}), true
	case "unmute":
		return nativeCall("audio_control", map[string]any{"target": "speakers", "operation": "unmute"}), true
	case "list documents", "show documents":
		return nativeCall("document_action", map[string]any{"operation": "list", "folder": "configured"}), true
	case "list routines", "show routines":
		return nativeCall("list_routines", map[string]any{}), true
	case "get brightness", "check brightness", "what is my brightness", "current brightness":
		return nativeCall("display_action", map[string]any{"operation": "get_brightness", "display_index": 0}), true
	case "brighter":
		return nativeCall("display_action", map[string]any{"operation": "brightness_up", "display_index": 0}), true
	case "dimmer":
		return nativeCall("display_action", map[string]any{"operation": "brightness_down", "display_index": 0}), true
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
	if matches := nativeFolderIntent.FindStringSubmatch(text); len(matches) == 2 {
		return nativeCall("open_folder", map[string]any{"folder": strings.ToLower(matches[1]), "operation": "open"}), true
	}
	if matches := nativeOpenDocIntent.FindStringSubmatch(text); len(matches) == 2 {
		title := strings.TrimSpace(matches[1])
		if title != "" && len(title) <= 120 && !strings.ContainsAny(title, `/\:`) && !strings.Contains(title, "..") {
			return nativeCall("document_action", map[string]any{"operation": "open", "title": title, "folder": "configured"}), true
		}
	}
	if matches := nativeSnapAppIntent.FindStringSubmatch(text); len(matches) == 3 {
		appPhrase := strings.ToLower(strings.TrimSpace(matches[1]))
		if app, exists := nativeApplicationPhrases[appPhrase]; exists {
			pos := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(matches[2])), " ", "_")
			return nativeCall("window_action", map[string]any{"operation": "snap", "app": app, "position": pos}), true
		}
	}
	if matches := nativeSnapActiveIntent.FindStringSubmatch(text); len(matches) == 2 {
		pos := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(matches[1])), " ", "_")
		return nativeCall("window_action", map[string]any{"operation": "snap", "position": pos}), true
	}
	if matches := nativeWindowOpIntent.FindStringSubmatch(text); len(matches) == 3 {
		op := strings.ToLower(strings.TrimSpace(matches[1]))
		target := strings.ToLower(strings.TrimSpace(matches[2]))
		if app, exists := nativeApplicationPhrases[target]; exists {
			if strings.HasPrefix(op, "switch") {
				op = "focus"
			} else if op == "minimise" {
				op = "minimize"
			}
			return nativeCall("window_action", map[string]any{"operation": op, "app": app}), true
		}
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
	if matches := nativeLaunchIntent.FindStringSubmatch(text); len(matches) == 2 {
		rawTarget := strings.TrimSpace(matches[1])
		target := strings.ToLower(rawTarget)
		if app, exists := nativeApplicationPhrases[target]; exists {
			return nativeCall("launch_application", map[string]any{"app": app}), true
		}
		switch target {
		case "google", "youtube", "twitch", "chatgpt":
			return nativeCall("open_website", map[string]any{"target": target, "browser": "default"}), true
		}
		if !strings.Contains(target, " and ") && len(strings.Fields(rawTarget)) <= 3 && safeLaunchAppName(rawTarget) {
			return nativeCall("launch_application", map[string]any{"app": rawTarget}), true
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
			if strings.EqualFold(matches[2], "increase") {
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
	if matches := nativeVolumeStepIntent.FindStringSubmatch(text); len(matches) == 3 {
		op := "volume_" + strings.ToLower(matches[1])
		args := map[string]any{"target": "speakers", "operation": op}
		if matches[2] != "" {
			delta, err := strconv.Atoi(matches[2])
			if err != nil || delta < 1 || delta > 100 {
				return geminiFunctionCall{}, false
			}
			args["value"] = delta
		}
		return nativeCall("audio_control", args), true
	}
	if matches := nativeAudioIntent.FindStringSubmatch(text); len(matches) == 3 {
		target := strings.ToLower(matches[2])
		if target == "speaker" {
			target = "speakers"
		}
		return nativeCall("audio_control", map[string]any{
			"target": target, "operation": strings.ToLower(matches[1]),
		}), true
	}
	if matches := nativeMediaIntent.FindStringSubmatch(text); len(matches) == 2 {
		operation := strings.ToLower(matches[1])
		return nativeCall("media_control", map[string]any{"operation": operation}), true
	}
	return geminiFunctionCall{}, false
}

func parseGenerateAndTypeIntent(message string) (prompt string, app string, ok bool) {
	trimmed := strings.TrimSpace(message)
	matches := nativeGenerateAndTypeIntent.FindStringSubmatch(trimmed)
	if len(matches) != 3 {
		return "", "", false
	}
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

func nativeCall(name string, arguments map[string]any) geminiFunctionCall {
	args := make(map[string]json.RawMessage, len(arguments))
	for key, value := range arguments {
		encoded, _ := json.Marshal(value)
		args[key] = encoded
	}
	return geminiFunctionCall{Name: name, Args: args}
}
