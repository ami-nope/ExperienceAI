package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

const maxServerSessionActions = 20

type sessionCommandRecord struct {
	At      time.Time          `json:"at"`
	Prompt  string             `json:"prompt"`
	Call    geminiFunctionCall `json:"call"`
	OK      bool               `json:"ok"`
	Summary string             `json:"summary"`
}

// memoryTierStore provides lightweight server-side Session Memory ("do that again")
// and Preference Memory (explicitly saved user preferences).
type memoryTierStore struct {
	mu          sync.RWMutex
	sessions    map[string][]sessionCommandRecord
	preferences map[string]map[string]string // deviceID -> key -> value
	prefFile    string
}

var (
	serverRepeatRe  = regexp.MustCompile(`(?i)^\s*(?:please\s+)?(?:do\s+that\s+again|repeat\s+that|repeat\s+last(?:\s+command|\s+action)?|run\s+that\s+again|same\s+again)\s*[.!?]*\s*$`)
	serverSetPrefRe = regexp.MustCompile(`(?i)^\s*(?:please\s+)?(?:remember\s+(?:that\s+)?(?:my\s+)?(?:preferred\s+)?|set\s+(?:my\s+)?preferred\s+)([a-z0-9 _-]{2,32}?)\s+(?:is|to|=)\s+(.{1,80}?)\s*[.!?]*\s*$`)
	serverGetPrefRe = regexp.MustCompile(`(?i)^\s*(?:please\s+)?(?:what(?:'s|\s+is)\s+(?:my\s+)?preferred\s+|get\s+(?:my\s+)?preferred\s+)([a-z0-9 _-]{2,32}?)\s*[.!?]*\s*$`)
)

func newMemoryTierStore(prefFile string) *memoryTierStore {
	m := &memoryTierStore{
		sessions:    make(map[string][]sessionCommandRecord),
		preferences: make(map[string]map[string]string),
		prefFile:    strings.TrimSpace(prefFile),
	}
	m.loadPreferences()
	return m
}

func isRepeatableServerCall(call geminiFunctionCall) bool {
	if call.Name == "" {
		return false
	}
	switch call.Name {
	case "power_action", "take_screenshot", "native_action_cancel":
		return false
	}
	if rawOp, ok := call.Args["operation"]; ok {
		var op string
		if json.Unmarshal(rawOp, &op) == nil {
			switch strings.ToLower(strings.TrimSpace(op)) {
			case "close", "close_tab", "delete", "shutdown", "restart", "sleep", "lock", "logoff":
				return false
			}
		}
	}
	return true
}

func (m *memoryTierStore) recordAction(deviceID, prompt string, call geminiFunctionCall, ok bool, summary string) {
	if m == nil || deviceID == "" || call.Name == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	list := append(m.sessions[deviceID], sessionCommandRecord{
		At:      time.Now().UTC(),
		Prompt:  prompt,
		Call:    call,
		OK:      ok,
		Summary: truncateUTF8(summary, 200),
	})
	if len(list) > maxServerSessionActions {
		list = list[len(list)-maxServerSessionActions:]
	}
	m.sessions[deviceID] = list
}

func (m *memoryTierStore) lastRepeatable(deviceID string) (sessionCommandRecord, bool) {
	if m == nil || deviceID == "" {
		return sessionCommandRecord{}, false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	list := m.sessions[deviceID]
	for i := len(list) - 1; i >= 0; i-- {
		if list[i].OK && isRepeatableServerCall(list[i].Call) {
			return list[i], true
		}
	}
	return sessionCommandRecord{}, false
}

func (m *memoryTierStore) setPreference(deviceID, key, value string) {
	if m == nil || deviceID == "" {
		return
	}
	normKey := normalizePrefKey(key)
	if normKey == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.preferences[deviceID] == nil {
		m.preferences[deviceID] = make(map[string]string)
	}
	m.preferences[deviceID][normKey] = strings.TrimSpace(value)
	m.savePreferencesLocked()
}

func (m *memoryTierStore) getPreference(deviceID, key string) (string, bool) {
	if m == nil || deviceID == "" {
		return "", false
	}
	normKey := normalizePrefKey(key)
	if normKey == "" {
		return "", false
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	v, ok := m.preferences[deviceID][normKey]
	return v, ok
}

func normalizePrefKey(raw string) string {
	return strings.ToLower(strings.Join(strings.Fields(strings.TrimSpace(raw)), " "))
}

func (m *memoryTierStore) loadPreferences() {
	if m.prefFile == "" {
		return
	}
	data, err := os.ReadFile(m.prefFile)
	if err != nil {
		return
	}
	var parsed map[string]map[string]string
	if json.Unmarshal(data, &parsed) == nil && parsed != nil {
		m.preferences = parsed
	}
}

func (m *memoryTierStore) savePreferencesLocked() {
	if m.prefFile == "" {
		return
	}
	if dir := filepath.Dir(m.prefFile); dir != "" && dir != "." {
		_ = os.MkdirAll(dir, 0o700)
	}
	data, err := json.Marshal(m.preferences)
	if err != nil {
		return
	}
	tmp := m.prefFile + ".tmp"
	if os.WriteFile(tmp, data, 0o600) == nil {
		_ = os.Rename(tmp, m.prefFile)
	}
}

func parseServerSetPreference(text string) (key, value string, ok bool) {
	m := serverSetPrefRe.FindStringSubmatch(strings.TrimSpace(text))
	if len(m) != 3 {
		return "", "", false
	}
	k := strings.TrimSpace(m[1])
	v := strings.TrimSpace(m[2])
	if len(k) < 2 || v == "" {
		return "", "", false
	}
	return k, v, true
}

func parseServerGetPreference(text string) (key string, ok bool) {
	m := serverGetPrefRe.FindStringSubmatch(strings.TrimSpace(text))
	if len(m) != 2 {
		return "", false
	}
	k := strings.TrimSpace(m[1])
	if len(k) < 2 {
		return "", false
	}
	return k, true
}
