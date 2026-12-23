package main

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"
)

var nativeLaunchIntent = regexp.MustCompile(`(?i)^(?:open|launch|start)\s+(?:the\s+)?(.+)$`)
var nativeSearchIntent = regexp.MustCompile(`(?i)^search\s+(google|youtube)\s+for\s+(.+)$`)
var nativeVolumeIntent = regexp.MustCompile(`(?i)^set\s+(?:the\s+)?volume\s+to\s+(\d{1,3})%?$`)
var nativeAudioIntent = regexp.MustCompile(`(?i)^(mute|unmute)\s+(microphone|speakers?)$`)
var nativeMediaIntent = regexp.MustCompile(`(?i)^(play|pause|next|previous)(?:\s+(?:track|song|music))?$`)

var nativeApplicationPhrases = map[string]string{
	"chrome": "chrome", "google chrome": "chrome",
	"brave": "brave",
	"edge":  "edge", "microsoft edge": "edge",
	"firefox": "firefox", "mozilla firefox": "firefox",
	"valorant":    "valorant",
	"riot client": "riot_client",
	"spotify":     "spotify",
	"obs":         "obs", "obs studio": "obs",
	"discord": "discord",
	"vs code": "vscode", "visual studio code": "vscode",
	"antigravity": "antigravity",
	"word":        "word", "microsoft word": "word",
	"notepad":    "notepad",
	"calculator": "calculator",
}

func deterministicNativeIntent(message string) (geminiFunctionCall, bool) {
	text := strings.TrimSpace(message)
	text = strings.TrimSuffix(text, ".")
	text = strings.TrimSpace(text)
	switch strings.ToLower(text) {
	case "ping", "check connection":
		return nativeCall("ping", map[string]any{}), true
	case "status", "check status", "get status":
		return nativeCall("get_status", map[string]any{}), true
	}
	if matches := nativeLaunchIntent.FindStringSubmatch(text); len(matches) == 2 {
		target := strings.ToLower(strings.TrimSpace(matches[1]))
		if app, exists := nativeApplicationPhrases[target]; exists {
			return nativeCall("launch_application", map[string]any{"app": app}), true
		}
		switch target {
		case "google", "youtube", "twitch", "chatgpt":
			return nativeCall("open_website", map[string]any{"target": target, "browser": "default"}), true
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
	if matches := nativeVolumeIntent.FindStringSubmatch(text); len(matches) == 2 {
		value, err := strconv.Atoi(matches[1])
		if err == nil && value <= 100 {
			return nativeCall("audio_control", map[string]any{
				"target": "speakers", "operation": "set_volume", "value": value,
			}), true
		}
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

func nativeCall(name string, arguments map[string]any) geminiFunctionCall {
	args := make(map[string]json.RawMessage, len(arguments))
	for key, value := range arguments {
		encoded, _ := json.Marshal(value)
		args[key] = encoded
	}
	return geminiFunctionCall{Name: name, Args: args}
}
