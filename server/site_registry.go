package main

import (
	"encoding/json"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
)

type siteEntry struct {
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	Category          string            `json:"category"`
	URL               string            `json:"url"`
	Aliases           []string          `json:"aliases,omitempty"`
	SearchURL         string            `json:"search_url,omitempty"`
	PathSearchURL     string            `json:"path_search_url,omitempty"`
	Subroutes         map[string]string `json:"subroutes,omitempty"`
	DesktopPreferred  bool              `json:"desktop_preferred,omitempty"`
	LegacyOpenWebsite string            `json:"legacy_open_website,omitempty"`
	MediaStreaming    bool              `json:"media_streaming,omitempty"`
	Hints             string            `json:"hints,omitempty"`
}

type siteOverrideFile struct {
	Sites []siteEntry `json:"sites"`
}

type siteAliasBinding struct {
	alias string
	site  siteEntry
	re    *regexp.Regexp
}

type siteRegistry struct {
	mu       sync.RWMutex
	byID     map[string]siteEntry
	byAlias  map[string]siteEntry
	byHost   map[string]siteEntry
	aliases  []siteAliasBinding
	allSites []siteEntry
}

var (
	globalSites = newSiteRegistry(defaultSiteEntries())

	shortAliasContextPattern = regexp.MustCompile(`(?i)\b(?:on|in|to|at|from|open|launch|start|visit|check|search|find|browse|go\s+to)\s*$`)
	siteNormPunctStrip       = regexp.MustCompile(`^[` + "`" + `"'.,!?():;\s]+|[` + "`" + `"'.,!?():;\s]+$`)
)

func newSiteRegistry(entries []siteEntry) *siteRegistry {
	r := &siteRegistry{}
	r.rebuild(entries)
	return r
}

func (r *siteRegistry) rebuild(entries []siteEntry) {
	byID := make(map[string]siteEntry, len(entries))
	byAlias := make(map[string]siteEntry, len(entries)*3)
	byHost := make(map[string]siteEntry, len(entries))
	all := make([]siteEntry, 0, len(entries))

	for _, raw := range entries {
		clean := normalizeSiteEntry(raw)
		if clean.ID == "" || clean.URL == "" || !safeHTTPURL(clean.URL) {
			continue
		}
		if _, exists := byID[clean.ID]; exists {
			// Replace previous entry cleanly so overrides win.
			for i := range all {
				if all[i].ID == clean.ID {
					all[i] = clean
					break
				}
			}
		} else {
			all = append(all, clean)
		}
		byID[clean.ID] = clean
	}

	aliasSeen := make(map[string]bool, len(all)*3)
	bindings := make([]siteAliasBinding, 0, len(all)*3)
	for _, s := range all {
		if hostKey := siteHostKey(s.URL); hostKey != "" {
			if _, exists := byHost[hostKey]; !exists {
				byHost[hostKey] = s
			}
		}
		candidates := make([]string, 0, len(s.Aliases)+2)
		candidates = append(candidates, s.Name)
		candidates = append(candidates, s.Aliases...)
		for _, cand := range candidates {
			norm := normalizeSitePhrase(cand)
			if norm == "" || norm == "entry without a hostname" {
				continue
			}
			// Keep desktop-preferred web entries from claiming bare desktop app names in exact lookup.
			if s.DesktopPreferred && (norm == "spotify" || norm == "discord") {
				continue
			}
			if _, exists := byAlias[norm]; !exists {
				byAlias[norm] = s
			}
			if !aliasSeen[norm] {
				aliasSeen[norm] = true
				bindings = append(bindings, siteAliasBinding{
					alias: norm,
					site:  byAlias[norm],
					re:    compileAliasRegex(norm),
				})
			}
		}
	}

	sort.Slice(bindings, func(i, j int) bool {
		if len(bindings[i].alias) != len(bindings[j].alias) {
			return len(bindings[i].alias) > len(bindings[j].alias)
		}
		return bindings[i].alias < bindings[j].alias
	})

	r.mu.Lock()
	r.byID = byID
	r.byAlias = byAlias
	r.byHost = byHost
	r.aliases = bindings
	r.allSites = all
	r.mu.Unlock()
}

func normalizeSiteEntry(raw siteEntry) siteEntry {
	clean := raw
	clean.ID = strings.ToLower(strings.TrimSpace(raw.ID))
	clean.Name = strings.TrimSpace(raw.Name)
	clean.Category = strings.TrimSpace(raw.Category)
	clean.URL = strings.TrimSpace(raw.URL)
	clean.SearchURL = strings.TrimSpace(raw.SearchURL)
	clean.PathSearchURL = strings.TrimSpace(raw.PathSearchURL)
	clean.LegacyOpenWebsite = strings.ToLower(strings.TrimSpace(raw.LegacyOpenWebsite))
	clean.Hints = strings.TrimSpace(raw.Hints)
	if len(raw.Subroutes) > 0 {
		sub := make(map[string]string, len(raw.Subroutes))
		for k, v := range raw.Subroutes {
			nk := normalizeSitePhrase(k)
			nv := strings.TrimSpace(v)
			if nk != "" && safeHTTPURL(nv) {
				sub[nk] = nv
			}
		}
		clean.Subroutes = sub
	}
	if len(raw.Aliases) > 0 {
		aliases := make([]string, 0, len(raw.Aliases))
		for _, a := range raw.Aliases {
			if na := normalizeSitePhrase(a); na != "" {
				aliases = append(aliases, na)
			}
		}
		clean.Aliases = aliases
	}
	return clean
}

func compileAliasRegex(alias string) *regexp.Regexp {
	escaped := regexp.QuoteMeta(alias)
	return regexp.MustCompile(`(?i)(?:^|[^a-z0-9])` + escaped + `(?:$|[^a-z0-9])`)
}

func normalizeSitePhrase(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = siteNormPunctStrip.ReplaceAllString(s, "")
	s = strings.Join(strings.Fields(s), " ")
	return s
}

func siteHostKey(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Host == "" {
		return ""
	}
	host := strings.ToLower(u.Host)
	host = strings.TrimPrefix(host, "www.")
	return host
}

func resetSiteRegistryDefaults() {
	globalSites.rebuild(defaultSiteEntries())
}

func loadSiteRegistryOverrides(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	var parsed siteOverrideFile
	if err := json.Unmarshal(data, &parsed); err != nil {
		// Also accept a top-level JSON array for convenience.
		var arr []siteEntry
		if err2 := json.Unmarshal(data, &arr); err2 != nil {
			return err
		}
		parsed.Sites = arr
	}
	if len(parsed.Sites) == 0 {
		return nil
	}
	merged := append([]siteEntry(nil), defaultSiteEntries()...)
	for _, ov := range parsed.Sites {
		clean := normalizeSiteEntry(ov)
		if clean.ID == "" || clean.URL == "" || !safeHTTPURL(clean.URL) {
			continue
		}
		if strings.Contains(strings.ToLower(clean.Name), "entry without a hostname") {
			continue
		}
		replaced := false
		for i := range merged {
			if strings.EqualFold(merged[i].ID, clean.ID) {
				if clean.Name == "" {
					clean.Name = merged[i].Name
				}
				if clean.Category == "" {
					clean.Category = merged[i].Category
				}
				if len(clean.Aliases) == 0 {
					clean.Aliases = merged[i].Aliases
				}
				if clean.SearchURL == "" {
					clean.SearchURL = merged[i].SearchURL
				}
				if clean.PathSearchURL == "" {
					clean.PathSearchURL = merged[i].PathSearchURL
				}
				if len(clean.Subroutes) == 0 {
					clean.Subroutes = merged[i].Subroutes
				}
				if clean.Hints == "" {
					clean.Hints = merged[i].Hints
				}
				if !clean.MediaStreaming {
					clean.MediaStreaming = merged[i].MediaStreaming
				}
				if !clean.DesktopPreferred {
					clean.DesktopPreferred = merged[i].DesktopPreferred
				}
				if clean.LegacyOpenWebsite == "" {
					clean.LegacyOpenWebsite = merged[i].LegacyOpenWebsite
				}
				merged[i] = clean
				replaced = true
				break
			}
		}
		if !replaced {
			merged = append(merged, clean)
		}
	}
	globalSites.rebuild(merged)
	return nil
}

func lookupSite(phrase string) (siteEntry, bool) {
	norm := normalizeSitePhrase(phrase)
	if norm == "" || norm == "entry without a hostname" {
		return siteEntry{}, false
	}
	globalSites.mu.RLock()
	site, ok := globalSites.byAlias[norm]
	globalSites.mu.RUnlock()
	return site, ok
}

func lookupSiteSubroute(phrase string) (siteEntry, string, string, bool) {
	norm := normalizeSitePhrase(phrase)
	if norm == "" {
		return siteEntry{}, "", "", false
	}
	globalSites.mu.RLock()
	bindings := globalSites.aliases
	globalSites.mu.RUnlock()

	// Pattern 1: "<site> <subroute>" (e.g., "gmail inbox", "amazon india orders", "github pull requests").
	for _, b := range bindings {
		if len(b.site.Subroutes) == 0 {
			continue
		}
		prefix := b.alias + " "
		if strings.HasPrefix(norm, prefix) {
			rest := strings.TrimSpace(strings.TrimPrefix(norm, prefix))
			rest = strings.TrimPrefix(rest, "my ")
			rest = strings.TrimPrefix(rest, "the ")
			if targetURL, ok := b.site.Subroutes[rest]; ok {
				return b.site, rest, targetURL, true
			}
		}
	}

	// Pattern 2: "<subroute> on/in <site>" (e.g., "orders on amazon india", "notifications on github").
	for _, sep := range []string{" on ", " in ", " for "} {
		if idx := strings.LastIndex(norm, sep); idx > 0 {
			sub := strings.TrimSpace(norm[:idx])
			sub = strings.TrimPrefix(sub, "my ")
			sub = strings.TrimPrefix(sub, "the ")
			sitePart := strings.TrimSpace(norm[idx+len(sep):])
			if site, ok := lookupSite(sitePart); ok && len(site.Subroutes) > 0 {
				if targetURL, found := site.Subroutes[sub]; found {
					return site, sub, targetURL, true
				}
			}
		}
	}

	return siteEntry{}, "", "", false
}

func lookupSiteByURL(rawURL string) (siteEntry, bool) {
	hostKey := siteHostKey(rawURL)
	if hostKey == "" {
		return siteEntry{}, false
	}
	globalSites.mu.RLock()
	defer globalSites.mu.RUnlock()
	if site, ok := globalSites.byHost[hostKey]; ok {
		return site, true
	}
	// Strip portless hostname fallback for subdomains like mail.google.com vs google.com.
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return siteEntry{}, false
	}
	bareHost := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	if site, ok := globalSites.byHost[bareHost]; ok {
		return site, true
	}
	bestLen := 0
	var best siteEntry
	found := false
	for h, s := range globalSites.byHost {
		if strings.HasSuffix(bareHost, "."+h) && len(h) > bestLen {
			bestLen = len(h)
			best = s
			found = true
		}
	}
	return best, found
}

var (
	localHandoffStripRe = regexp.MustCompile(`(?s)\s*\[Local handoff:.*$`)
	primaryOpenPrefixRe = regexp.MustCompile(`(?i)^\s*(?:please\s+)?(?:open|launch|start|go\s+to|visit|use)\s+(?:the\s+)?([^,;]+?)(?:\s*[,;]|\s+(?:and|then|to|for|search|select|click|play|watch)\b|$)`)
	primaryOnClauseRe   = regexp.MustCompile(`(?i)\b(?:on|in)\s+([a-z0-9.+() ]{2,40}?)(?:\s*$|\s*[,.!?]|\s+(?:and|then|to|report|list|show)\b)`)
	quotedSpanRe        = regexp.MustCompile(`"[^"]*"|'[^']*'`)
	searchClauseStripRe = regexp.MustCompile(`(?i)\bsearch\s+(?:for\s+)?[^,;.\n!?]+`)
)

// matchPrimarySiteInText resolves the explicitly requested target website while
// ignoring incidental site names mentioned inside search queries (e.g. "Open GitHub
// and search for youtube downloader" -> GitHub, NOT YouTube).
func matchPrimarySiteInText(text string) (siteEntry, bool) {
	trimmed := strings.TrimSpace(localHandoffStripRe.ReplaceAllString(text, ""))
	if trimmed == "" {
		return siteEntry{}, false
	}
	// 1. Explicit leading open/visit/go-to clause takes top priority.
	if m := primaryOpenPrefixRe.FindStringSubmatch(trimmed); len(m) == 2 {
		target := strings.TrimSpace(m[1])
		if site, ok := lookupSite(target); ok {
			return site, true
		}
		if site, ok := matchSiteInText(target); ok {
			return site, true
		}
	}
	// 2. Explicit prepositional "on/in <site>" clause (outside quotes/search queries).
	stripped := quotedSpanRe.ReplaceAllString(trimmed, " ")
	stripped = searchClauseStripRe.ReplaceAllString(stripped, " ")
	for _, m := range primaryOnClauseRe.FindAllStringSubmatch(stripped, -1) {
		if len(m) == 2 {
			if site, ok := lookupSite(strings.TrimSpace(m[1])); ok {
				return site, true
			}
		}
	}
	// 3. Earliest registered site mention outside quoted strings and search query clauses.
	if site, ok := matchSiteInText(stripped); ok {
		return site, true
	}
	return matchSiteInText(trimmed)
}

func matchSiteInText(text string) (siteEntry, bool) {
	lower := strings.ToLower(strings.TrimSpace(text))
	if lower == "" {
		return siteEntry{}, false
	}
	globalSites.mu.RLock()
	bindings := globalSites.aliases
	globalSites.mu.RUnlock()

	bestPos := len(lower) + 1
	bestLen := -1
	var bestSite siteEntry
	found := false

	consider := func(pos, aliasLen int, site siteEntry) {
		if pos < bestPos || (pos == bestPos && aliasLen > bestLen) {
			bestPos = pos
			bestLen = aliasLen
			bestSite = site
			found = true
		}
	}

	aliasStart := func(rawStart int) int {
		if rawStart < len(lower) && (lower[rawStart] < 'a' || lower[rawStart] > 'z') && (lower[rawStart] < '0' || lower[rawStart] > '9') {
			return rawStart + 1
		}
		return rawStart
	}

	for _, b := range bindings {
		// Short aliases (1-2 chars) require a leading preposition/verb so English words ("so", "x") never false-match.
		if len(b.alias) <= 2 {
			locs := b.re.FindAllStringIndex(lower, -1)
			for _, loc := range locs {
				before := strings.TrimSpace(lower[:loc[0]])
				if shortAliasContextPattern.MatchString(before) {
					consider(aliasStart(loc[0]), len(b.alias), b.site)
					break
				}
			}
			continue
		}
		loc := b.re.FindStringIndex(lower)
		if loc != nil {
			// Avoid matching "spotify" or "discord" desktop references unless "web" is explicitly present.
			if b.site.DesktopPreferred && !strings.Contains(lower, b.alias) {
				continue
			}
			consider(aliasStart(loc[0]), len(b.alias), b.site)
		}
	}
	return bestSite, found
}

// extractMentionedSites returns distinct registered sites mentioned in text,
// ordered by first appearance (up to maxCount). Useful for parallel multi-tab workflows.
func extractMentionedSites(text string, maxCount int) []siteEntry {
	cleaned := strings.TrimSpace(localHandoffStripRe.ReplaceAllString(text, ""))
	if cleaned == "" || maxCount <= 0 {
		return nil
	}
	lower := strings.ToLower(cleaned)
	globalSites.mu.RLock()
	bindings := globalSites.aliases
	globalSites.mu.RUnlock()

	type siteHit struct {
		pos  int
		site siteEntry
	}
	seen := make(map[string]bool)
	var hits []siteHit
	for _, b := range bindings {
		if seen[b.site.ID] {
			continue
		}
		// Skip short 1-2 char aliases in multi-site scan to avoid false positives like "in"/"x".
		if len(b.alias) <= 2 {
			continue
		}
		if b.site.DesktopPreferred && !strings.Contains(lower, b.alias) {
			continue
		}
		loc := b.re.FindStringIndex(lower)
		if loc == nil {
			continue
		}
		seen[b.site.ID] = true
		pos := loc[0]
		if pos < len(lower) && (lower[pos] < 'a' || lower[pos] > 'z') && (lower[pos] < '0' || lower[pos] > '9') {
			pos++
		}
		hits = append(hits, siteHit{pos: pos, site: b.site})
	}
	sort.Slice(hits, func(i, j int) bool { return hits[i].pos < hits[j].pos })
	if len(hits) > maxCount {
		hits = hits[:maxCount]
	}
	out := make([]siteEntry, len(hits))
	for i, h := range hits {
		out[i] = h.site
	}
	return out
}

func buildSiteSearchURL(site siteEntry, query string) (string, bool) {
	q := strings.TrimSpace(query)
	if q == "" || len(q) > 200 || containsCredentialKeyword(q) {
		return "", false
	}
	if site.SearchURL != "" {
		target := strings.Replace(site.SearchURL, "%s", url.QueryEscape(q), 1)
		if safeHTTPURL(target) {
			return target, true
		}
	}
	if site.PathSearchURL != "" {
		slug := strings.ToLower(strings.Join(strings.Fields(q), "-"))
		target := strings.Replace(site.PathSearchURL, "%s", url.PathEscape(slug), 1)
		if safeHTTPURL(target) {
			return target, true
		}
	}
	return "", false
}

func formatSiteContextHint(site siteEntry) string {
	var parts []string
	parts = append(parts, site.Name+" ("+site.Category+")")
	if site.URL != "" {
		parts = append(parts, site.URL)
	}
	if site.Hints != "" {
		parts = append(parts, site.Hints)
	}
	if len(site.Subroutes) > 0 {
		keys := make([]string, 0, len(site.Subroutes))
		for k := range site.Subroutes {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if len(keys) > 6 {
			keys = keys[:6]
		}
		parts = append(parts, "shortcuts: "+strings.Join(keys, ", "))
	}
	return strings.Join(parts, " | ")
}

func defaultSiteEntries() []siteEntry {
	return []siteEntry{
		// 1. Social media and communication
		{
			ID:        "instagram",
			Name:      "Instagram",
			Category:  "Social media and communication",
			URL:       "https://www.instagram.com/",
			Aliases:   []string{"instagram", "insta", "ig"},
			SearchURL: "https://www.instagram.com/explore/tags/%s/",
			Subroutes: map[string]string{
				"dms":           "https://www.instagram.com/direct/inbox/",
				"dm":            "https://www.instagram.com/direct/inbox/",
				"messages":      "https://www.instagram.com/direct/inbox/",
				"inbox":         "https://www.instagram.com/direct/inbox/",
				"reels":         "https://www.instagram.com/reels/",
				"explore":       "https://www.instagram.com/explore/",
				"notifications": "https://www.instagram.com/accounts/activity/",
			},
			Hints: "SPA social network; direct messages, reels, explore, notifications",
		},
		{
			ID:       "whatsapp_web",
			Name:     "WhatsApp Web",
			Category: "Social media and communication",
			URL:      "https://web.whatsapp.com/",
			Aliases:  []string{"whatsapp web", "whatsapp"},
			Hints:    "web messaging client; chats and unread conversations",
		},
		{
			ID:        "x_twitter",
			Name:      "X (Twitter)",
			Category:  "Social media and communication",
			URL:       "https://x.com/",
			Aliases:   []string{"x", "twitter", "x (twitter)", "x twitter"},
			SearchURL: "https://x.com/search?q=%s",
			Subroutes: map[string]string{
				"home":          "https://x.com/home",
				"explore":       "https://x.com/explore",
				"notifications": "https://x.com/notifications",
				"messages":      "https://x.com/messages",
				"dms":           "https://x.com/messages",
				"bookmarks":     "https://x.com/i/bookmarks",
				"compose":       "https://x.com/compose/post",
				"post":          "https://x.com/compose/post",
			},
			Hints: "social feed; search, home, notifications, DMs, bookmarks",
		},
		{
			ID:       "google_meet",
			Name:     "Google Meet",
			Category: "Social media and communication",
			URL:      "https://meet.google.com/",
			Aliases:  []string{"google meet", "gmeet", "meet"},
			Subroutes: map[string]string{
				"new":         "https://meet.google.com/new",
				"new meeting": "https://meet.google.com/new",
			},
			Hints: "video meetings; join or create a meeting",
		},
		{
			ID:        "google_groups",
			Name:      "Google Groups",
			Category:  "Social media and communication",
			URL:       "https://groups.google.com/",
			Aliases:   []string{"google groups"},
			SearchURL: "https://groups.google.com/search?q=%s",
			Hints:     "mailing lists and group discussions",
		},
		{
			ID:        "saidit",
			Name:      "SaidIt",
			Category:  "Social media and communication",
			URL:       "https://saidit.net/",
			Aliases:   []string{"saidit"},
			SearchURL: "https://saidit.net/search?q=%s",
			Hints:     "community forum and discussions",
		},
		{
			ID:        "facebook",
			Name:      "Facebook",
			Category:  "Social media and communication",
			URL:       "https://www.facebook.com/",
			Aliases:   []string{"facebook", "fb"},
			SearchURL: "https://www.facebook.com/search/top?q=%s",
			Subroutes: map[string]string{
				"messages":      "https://www.facebook.com/messages/",
				"messenger":     "https://www.facebook.com/messages/",
				"marketplace":   "https://www.facebook.com/marketplace/",
				"notifications": "https://www.facebook.com/notifications/",
				"reels":         "https://www.facebook.com/reel/",
			},
			Hints: "social network; feed, messages, marketplace, notifications",
		},
		{
			ID:        "reddit",
			Name:      "Reddit",
			Category:  "Social media and communication",
			URL:       "https://www.reddit.com/",
			Aliases:   []string{"reddit"},
			SearchURL: "https://www.reddit.com/search/?q=%s",
			Subroutes: map[string]string{
				"popular":       "https://www.reddit.com/r/popular/",
				"messages":      "https://www.reddit.com/message/inbox/",
				"inbox":         "https://www.reddit.com/message/inbox/",
				"notifications": "https://www.reddit.com/notifications",
				"saved":         "https://www.reddit.com/user/me/saved/",
			},
			Hints: "forum/subreddits; search posts, comments, popular, inbox",
		},
		{
			ID:        "linkedin",
			Name:      "LinkedIn",
			Category:  "Social media and communication",
			URL:       "https://www.linkedin.com/",
			Aliases:   []string{"linkedin"},
			SearchURL: "https://www.linkedin.com/search/results/all/?keywords=%s",
			Subroutes: map[string]string{
				"jobs":          "https://www.linkedin.com/jobs/",
				"messages":      "https://www.linkedin.com/messaging/",
				"messaging":     "https://www.linkedin.com/messaging/",
				"notifications": "https://www.linkedin.com/notifications/",
				"network":       "https://www.linkedin.com/mynetwork/",
				"feed":          "https://www.linkedin.com/feed/",
			},
			Hints: "professional network; jobs, messages, notifications, network",
		},
		{
			ID:               "discord_web",
			Name:             "Discord Web",
			Category:         "Social media and communication",
			URL:              "https://discord.com/app",
			Aliases:          []string{"discord web"},
			DesktopPreferred: true,
			Subroutes: map[string]string{
				"dms":      "https://discord.com/channels/@me",
				"channels": "https://discord.com/channels/@me",
				"friends":  "https://discord.com/channels/@me",
			},
			Hints: "web chat client; servers, channels, and direct messages",
		},
		{
			ID:       "telegram_web",
			Name:     "Telegram Web",
			Category: "Social media and communication",
			URL:      "https://web.telegram.org/",
			Aliases:  []string{"telegram web", "telegram"},
			Hints:    "web messaging client; chats, groups, and channels",
		},
		{
			ID:       "snapchat_web",
			Name:     "Snapchat Web",
			Category: "Social media and communication",
			URL:      "https://web.snapchat.com/",
			Aliases:  []string{"snapchat web", "snapchat", "snap"},
			Hints:    "web messaging client; snaps and chats",
		},
		{
			ID:        "pinterest",
			Name:      "Pinterest",
			Category:  "Social media and communication",
			URL:       "https://www.pinterest.com/",
			Aliases:   []string{"pinterest"},
			SearchURL: "https://www.pinterest.com/search/pins/?q=%s",
			Hints:     "visual discovery; search pins and boards",
		},

		// 2. Entertainment and streaming
		{
			ID:                "youtube",
			Name:              "YouTube",
			Category:          "Entertainment and streaming",
			URL:               "https://www.youtube.com/",
			Aliases:           []string{"youtube", "yt"},
			LegacyOpenWebsite: "youtube",
			MediaStreaming:    true,
			Subroutes: map[string]string{
				"subscriptions": "https://www.youtube.com/feed/subscriptions",
				"subs":          "https://www.youtube.com/feed/subscriptions",
				"history":       "https://www.youtube.com/feed/history",
				"watch later":   "https://www.youtube.com/playlist?list=WL",
				"liked":         "https://www.youtube.com/playlist?list=LL",
				"liked videos":  "https://www.youtube.com/playlist?list=LL",
				"shorts":        "https://www.youtube.com/shorts",
				"library":       "https://www.youtube.com/feed/you",
			},
			Hints: "video streaming; subscriptions, watch later, history, video playback",
		},
		{
			ID:             "youtube_music",
			Name:           "YouTube Music",
			Category:       "Entertainment and streaming",
			URL:            "https://music.youtube.com/",
			Aliases:        []string{"youtube music", "yt music", "ytm"},
			SearchURL:      "https://music.youtube.com/search?q=%s",
			MediaStreaming: true,
			Subroutes: map[string]string{
				"library": "https://music.youtube.com/library",
				"explore": "https://music.youtube.com/explore",
				"liked":   "https://music.youtube.com/playlist?list=LM",
			},
			Hints: "music streaming; search songs, albums, playlists, library",
		},
		{
			ID:             "netflix",
			Name:           "Netflix",
			Category:       "Entertainment and streaming",
			URL:            "https://www.netflix.com/",
			Aliases:        []string{"netflix"},
			MediaStreaming: true,
			Subroutes: map[string]string{
				"my list":   "https://www.netflix.com/browse/my-list",
				"watchlist": "https://www.netflix.com/browse/my-list",
			},
			Hints: "streaming SPA; profile picker, expandable search icon, video playback",
		},
		{
			ID:                "twitch",
			Name:              "Twitch",
			Category:          "Entertainment and streaming",
			URL:               "https://www.twitch.tv/",
			Aliases:           []string{"twitch"},
			SearchURL:         "https://www.twitch.tv/search?term=%s",
			LegacyOpenWebsite: "twitch",
			MediaStreaming:    true,
			Subroutes: map[string]string{
				"following": "https://www.twitch.tv/directory/following",
				"browse":    "https://www.twitch.tv/directory",
			},
			Hints: "live streaming; channels, following, categories",
		},
		{
			ID:             "netmirror",
			Name:           "NetMirror",
			Category:       "Entertainment and streaming",
			URL:            "https://netmirror.app/",
			Aliases:        []string{"netmirror", "net mirror"},
			MediaStreaming: true,
			Hints:          "streaming site; browse and play titles",
		},
		{
			ID:             "reanime",
			Name:           "ReAnime",
			Category:       "Entertainment and streaming",
			URL:            "https://reanime.to/",
			Aliases:        []string{"reanime", "re anime"},
			MediaStreaming: true,
			Hints:          "anime streaming; search and watch episodes",
		},
		{
			ID:             "livextv",
			Name:           "LiveXTV",
			Category:       "Entertainment and streaming",
			URL:            "https://livextv.com/",
			Aliases:        []string{"livextv", "live x tv"},
			MediaStreaming: true,
			Hints:          "live TV streaming",
		},
		{
			ID:             "vegamovies",
			Name:           "Vegamovies",
			Category:       "Entertainment and streaming",
			URL:            "https://vegamovies.nl/",
			Aliases:        []string{"vegamovies", "vega movies"},
			MediaStreaming: true,
			Hints:          "movie catalog and search",
		},
		{
			ID:             "streamfree_top",
			Name:           "StreamFree.top",
			Category:       "Entertainment and streaming",
			URL:            "https://streamfree.top/",
			Aliases:        []string{"streamfree.top", "streamfree top", "streamfree"},
			MediaStreaming: true,
			Hints:          "streaming site",
		},
		{
			ID:             "streamfree_link",
			Name:           "StreamFree.link",
			Category:       "Entertainment and streaming",
			URL:            "https://streamfree.link/",
			Aliases:        []string{"streamfree.link", "streamfree link"},
			MediaStreaming: true,
			Hints:          "streaming site mirror",
		},
		{
			ID:             "everythingmoe",
			Name:           "EverythingMoe",
			Category:       "Entertainment and streaming",
			URL:            "https://everythingmoe.com/",
			Aliases:        []string{"everythingmoe", "everything moe"},
			MediaStreaming: true,
			Hints:          "anime & manga site index",
		},
		{
			ID:             "vidcloud",
			Name:           "VidCloud",
			Category:       "Entertainment and streaming",
			URL:            "https://vidcloud.co/",
			Aliases:        []string{"vidcloud", "vid cloud"},
			MediaStreaming: true,
			Hints:          "video streaming host",
		},
		{
			ID:             "viewington",
			Name:           "Viewington",
			Category:       "Entertainment and streaming",
			URL:            "https://viewington.com/",
			Aliases:        []string{"viewington"},
			MediaStreaming: true,
			Hints:          "streaming site",
		},
		{
			ID:             "autoembed",
			Name:           "AutoEmbed",
			Category:       "Entertainment and streaming",
			URL:            "https://autoembed.cc/",
			Aliases:        []string{"autoembed", "auto embed"},
			MediaStreaming: true,
			Hints:          "media embed player",
		},
		{
			ID:               "spotify_web",
			Name:             "Spotify Web",
			Category:         "Entertainment and streaming",
			URL:              "https://open.spotify.com/",
			Aliases:          []string{"spotify web"},
			SearchURL:        "https://open.spotify.com/search/%s",
			DesktopPreferred: true,
			MediaStreaming:   true,
			Subroutes: map[string]string{
				"liked":       "https://open.spotify.com/collection/tracks",
				"liked songs": "https://open.spotify.com/collection/tracks",
				"library":     "https://open.spotify.com/collection",
			},
			Hints: "web music player; search tracks, albums, liked songs",
		},
		{
			ID:             "prime_video",
			Name:           "Prime Video",
			Category:       "Entertainment and streaming",
			URL:            "https://www.primevideo.com/",
			Aliases:        []string{"prime video", "amazon prime video", "primevideo"},
			SearchURL:      "https://www.primevideo.com/search/ref=atv_nb_sr?phrase=%s",
			MediaStreaming: true,
			Subroutes: map[string]string{
				"watchlist": "https://www.primevideo.com/mystuff",
				"my stuff":  "https://www.primevideo.com/mystuff",
			},
			Hints: "video streaming; search, watchlist, play titles",
		},
		{
			ID:             "jiohotstar",
			Name:           "JioHotstar",
			Category:       "Entertainment and streaming",
			URL:            "https://www.hotstar.com/",
			Aliases:        []string{"jiohotstar", "jio hotstar", "hotstar", "disney+ hotstar"},
			SearchURL:      "https://www.hotstar.com/in/explore?search_query=%s",
			MediaStreaming: true,
			Subroutes: map[string]string{
				"sports": "https://www.hotstar.com/in/sports",
				"movies": "https://www.hotstar.com/in/movies",
				"shows":  "https://www.hotstar.com/in/shows",
			},
			Hints: "streaming SPA; live sports, movies, shows, playback",
		},
		{
			ID:             "kick",
			Name:           "Kick",
			Category:       "Entertainment and streaming",
			URL:            "https://kick.com/",
			Aliases:        []string{"kick", "kick.com"},
			SearchURL:      "https://kick.com/search?query=%s",
			MediaStreaming: true,
			Subroutes: map[string]string{
				"following": "https://kick.com/following",
				"browse":    "https://kick.com/browse",
			},
			Hints: "live streaming; channels, following, browse",
		},
		{
			ID:             "disney_plus",
			Name:           "Disney+",
			Category:       "Entertainment and streaming",
			URL:            "https://www.disneyplus.com/",
			Aliases:        []string{"disney+", "disney plus"},
			MediaStreaming: true,
			Hints:          "streaming SPA",
		},
		{
			ID:             "hulu",
			Name:           "Hulu",
			Category:       "Entertainment and streaming",
			URL:            "https://www.hulu.com/",
			Aliases:        []string{"hulu"},
			MediaStreaming: true,
			Hints:          "streaming SPA",
		},

		// 3. AI platforms
		{
			ID:                "chatgpt",
			Name:              "ChatGPT",
			Category:          "AI platforms",
			URL:               "https://chatgpt.com/",
			Aliases:           []string{"chatgpt", "chat gpt"},
			LegacyOpenWebsite: "chatgpt",
			Subroutes: map[string]string{
				"new":      "https://chatgpt.com/",
				"new chat": "https://chatgpt.com/",
			},
			Hints: "AI assistant web interface",
		},
		{
			ID:       "gemini",
			Name:     "Gemini",
			Category: "AI platforms",
			URL:      "https://gemini.google.com/",
			Aliases:  []string{"gemini", "google gemini"},
			Subroutes: map[string]string{
				"new":      "https://gemini.google.com/app",
				"new chat": "https://gemini.google.com/app",
			},
			Hints: "Google AI assistant web interface",
		},
		{
			ID:        "perplexity",
			Name:      "Perplexity",
			Category:  "AI platforms",
			URL:       "https://www.perplexity.ai/",
			Aliases:   []string{"perplexity", "perplexity ai"},
			SearchURL: "https://www.perplexity.ai/search?q=%s",
			Subroutes: map[string]string{
				"discover": "https://www.perplexity.ai/discover",
				"library":  "https://www.perplexity.ai/library",
			},
			Hints: "AI answer engine; search, discover, library",
		},
		{
			ID:       "arena_ai",
			Name:     "Arena AI",
			Category: "AI platforms",
			URL:      "https://lmarena.ai/",
			Aliases:  []string{"arena ai", "lmarena", "chatbot arena"},
			Hints:    "LLM comparison arena",
		},
		{
			ID:       "claude",
			Name:     "Claude",
			Category: "AI platforms",
			URL:      "https://claude.ai/",
			Aliases:  []string{"claude", "claude ai"},
			Subroutes: map[string]string{
				"new":      "https://claude.ai/new",
				"new chat": "https://claude.ai/new",
			},
			Hints: "Anthropic AI assistant web interface",
		},
		{
			ID:        "huggingface",
			Name:      "Hugging Face",
			Category:  "AI platforms",
			URL:       "https://huggingface.co/",
			Aliases:   []string{"hugging face", "huggingface", "hf"},
			SearchURL: "https://huggingface.co/search/full-text?q=%s",
			Subroutes: map[string]string{
				"models":   "https://huggingface.co/models",
				"datasets": "https://huggingface.co/datasets",
				"spaces":   "https://huggingface.co/spaces",
			},
			Hints: "ML hub; models, datasets, spaces, search",
		},

		// 4. Productivity and information
		{
			ID:                "google",
			Name:              "Google",
			Category:          "Productivity and information",
			URL:               "https://www.google.com/",
			Aliases:           []string{"google"},
			SearchURL:         "https://www.google.com/search?q=%s",
			LegacyOpenWebsite: "google",
			Hints:             "web search engine",
		},
		{
			ID:        "gmail",
			Name:      "Gmail",
			Category:  "Productivity and information",
			URL:       "https://mail.google.com/",
			Aliases:   []string{"gmail", "google mail"},
			SearchURL: "https://mail.google.com/mail/u/0/#search/%s",
			Subroutes: map[string]string{
				"inbox":   "https://mail.google.com/mail/u/0/#inbox",
				"sent":    "https://mail.google.com/mail/u/0/#sent",
				"drafts":  "https://mail.google.com/mail/u/0/#drafts",
				"starred": "https://mail.google.com/mail/u/0/#starred",
				"compose": "https://mail.google.com/mail/u/0/#inbox?compose=new",
			},
			Hints: "email client; inbox, sent, drafts, search, compose",
		},
		{
			ID:        "google_drive",
			Name:      "Google Drive",
			Category:  "Productivity and information",
			URL:       "https://drive.google.com/",
			Aliases:   []string{"google drive", "gdrive", "drive"},
			SearchURL: "https://drive.google.com/drive/search?q=%s",
			Subroutes: map[string]string{
				"recent":  "https://drive.google.com/drive/recent",
				"shared":  "https://drive.google.com/drive/shared-with-me",
				"starred": "https://drive.google.com/drive/starred",
				"trash":   "https://drive.google.com/drive/trash",
			},
			Hints: "cloud storage; files, search, recent, shared",
		},
		{
			ID:       "google_docs",
			Name:     "Google Docs",
			Category: "Productivity and information",
			URL:      "https://docs.google.com/",
			Aliases:  []string{"google docs", "gdocs", "docs"},
			Subroutes: map[string]string{
				"new":          "https://docs.new/",
				"new doc":      "https://docs.new/",
				"new document": "https://docs.new/",
			},
			Hints: "document editor; create or open documents",
		},
		{
			ID:        "google_photos",
			Name:      "Google Photos",
			Category:  "Productivity and information",
			URL:       "https://photos.google.com/",
			Aliases:   []string{"google photos", "gphotos"},
			SearchURL: "https://photos.google.com/search/%s",
			Subroutes: map[string]string{
				"albums":    "https://photos.google.com/albums",
				"favorites": "https://photos.google.com/search/_tra_",
			},
			Hints: "photo library; albums, search",
		},
		{
			ID:       "google_sites",
			Name:     "Google Sites",
			Category: "Productivity and information",
			URL:      "https://sites.google.com/",
			Aliases:  []string{"google sites"},
			Subroutes: map[string]string{
				"new": "https://sites.new/",
			},
			Hints: "website builder",
		},
		{
			ID:       "google_accounts",
			Name:     "Google Accounts",
			Category: "Productivity and information",
			URL:      "https://myaccount.google.com/",
			Aliases:  []string{"google accounts", "google account", "my google account"},
			Hints:    "Google account settings portal",
		},
		{
			ID:       "icloud",
			Name:     "iCloud",
			Category: "Productivity and information",
			URL:      "https://www.icloud.com/",
			Aliases:  []string{"icloud", "icloud web"},
			Subroutes: map[string]string{
				"mail":   "https://www.icloud.com/mail",
				"photos": "https://www.icloud.com/photos",
				"drive":  "https://www.icloud.com/iclouddrive",
				"notes":  "https://www.icloud.com/notes",
			},
			Hints: "Apple web suite; mail, photos, drive, notes",
		},
		{
			ID:       "excalidraw",
			Name:     "Excalidraw",
			Category: "Productivity and information",
			URL:      "https://excalidraw.com/",
			Aliases:  []string{"excalidraw"},
			Hints:    "virtual whiteboard and diagramming tool",
		},
		{
			ID:       "penly",
			Name:     "Penly",
			Category: "Productivity and information",
			URL:      "https://penly.net/",
			Aliases:  []string{"penly"},
			Hints:    "digital notes and PDF planner site",
		},
		{
			ID:       "safepdfs",
			Name:     "SafePDFs",
			Category: "Productivity and information",
			URL:      "https://safepdfs.com/",
			Aliases:  []string{"safepdfs", "safe pdfs"},
			Hints:    "PDF tools web app",
		},
		{
			ID:       "text_to_handwriting",
			Name:     "Text to Handwriting",
			Category: "Productivity and information",
			URL:      "https://saurabhdaware.github.io/text-to-handwriting/",
			Aliases:  []string{"text to handwriting", "handwriting"},
			Hints:    "text to handwriting generator",
		},
		{
			ID:        "wikipedia",
			Name:      "Wikipedia",
			Category:  "Productivity and information",
			URL:       "https://en.wikipedia.org/",
			Aliases:   []string{"wikipedia", "wiki"},
			SearchURL: "https://en.wikipedia.org/w/index.php?search=%s",
			Hints:     "encyclopedia; articles, sections, glossary, tables",
		},
		{
			ID:        "google_maps",
			Name:      "Google Maps",
			Category:  "Productivity and information",
			URL:       "https://maps.google.com/",
			Aliases:   []string{"google maps", "gmaps", "maps"},
			SearchURL: "https://www.google.com/maps/search/%s",
			Hints:     "maps and navigation; place search and directions",
		},
		{
			ID:       "google_calendar",
			Name:     "Google Calendar",
			Category: "Productivity and information",
			URL:      "https://calendar.google.com/",
			Aliases:  []string{"google calendar", "gcal", "calendar"},
			Subroutes: map[string]string{
				"new":       "https://cal.new/",
				"new event": "https://cal.new/",
			},
			Hints: "calendar schedule and event creation",
		},
		{
			ID:        "google_translate",
			Name:      "Google Translate",
			Category:  "Productivity and information",
			URL:       "https://translate.google.com/",
			Aliases:   []string{"google translate", "translate"},
			SearchURL: "https://translate.google.com/?text=%s",
			Hints:     "language translation tool",
		},
		{
			ID:       "outlook",
			Name:     "Outlook",
			Category: "Productivity and information",
			URL:      "https://outlook.live.com/mail/",
			Aliases:  []string{"outlook", "outlook web", "hotmail"},
			Subroutes: map[string]string{
				"calendar": "https://outlook.live.com/calendar/",
				"sent":     "https://outlook.live.com/mail/0/sentitems",
			},
			Hints: "Microsoft web email and calendar",
		},
		{
			ID:       "notion",
			Name:     "Notion",
			Category: "Productivity and information",
			URL:      "https://www.notion.so/",
			Aliases:  []string{"notion"},
			Hints:    "workspace notes, docs, and databases",
		},
		{
			ID:        "canva",
			Name:      "Canva",
			Category:  "Productivity and information",
			URL:       "https://www.canva.com/",
			Aliases:   []string{"canva"},
			SearchURL: "https://www.canva.com/search?q=%s",
			Subroutes: map[string]string{
				"projects": "https://www.canva.com/projects",
			},
			Hints: "graphic design editor; templates and projects",
		},
		{
			ID:       "microsoft_365",
			Name:     "Microsoft 365",
			Category: "Productivity and information",
			URL:      "https://www.microsoft365.com/",
			Aliases:  []string{"microsoft 365", "m365", "office 365", "office"},
			Hints:    "Microsoft web office suite",
		},

		// 5. Programming and education
		{
			ID:        "github",
			Name:      "GitHub",
			Category:  "Programming and education",
			URL:       "https://github.com/",
			Aliases:   []string{"github", "gh"},
			SearchURL: "https://github.com/search?q=%s",
			Subroutes: map[string]string{
				"notifications": "https://github.com/notifications",
				"repos":         "https://github.com/?tab=repositories",
				"repositories":  "https://github.com/?tab=repositories",
				"pulls":         "https://github.com/pulls",
				"prs":           "https://github.com/pulls",
				"pull requests": "https://github.com/pulls",
				"issues":        "https://github.com/issues",
				"new":           "https://github.com/new",
				"new repo":      "https://github.com/new",
				"explore":       "https://github.com/explore",
			},
			Hints: "code hosting; repos, issues, pull requests, notifications, search",
		},
		{
			ID:       "google_classroom",
			Name:     "Google Classroom",
			Category: "Programming and education",
			URL:      "https://classroom.google.com/",
			Aliases:  []string{"google classroom", "classroom"},
			Subroutes: map[string]string{
				"todo":     "https://classroom.google.com/a/not-turned-in/all",
				"to do":    "https://classroom.google.com/a/not-turned-in/all",
				"calendar": "https://classroom.google.com/calendar/this-week/course/all",
			},
			Hints: "courses and assignments",
		},
		{
			ID:        "freecodecamp",
			Name:      "FreeCodeCamp",
			Category:  "Programming and education",
			URL:       "https://www.freecodecamp.org/",
			Aliases:   []string{"freecodecamp", "free code camp", "fcc"},
			SearchURL: "https://www.freecodecamp.org/news/search/?query=%s",
			Subroutes: map[string]string{
				"learn": "https://www.freecodecamp.org/learn",
			},
			Hints: "coding curriculum and news",
		},
		{
			ID:       "neetcode",
			Name:     "NeetCode",
			Category: "Programming and education",
			URL:      "https://neetcode.io/",
			Aliases:  []string{"neetcode", "neet code"},
			Subroutes: map[string]string{
				"roadmap":  "https://neetcode.io/roadmap",
				"practice": "https://neetcode.io/practice",
				"courses":  "https://neetcode.io/courses",
			},
			Hints: "DSA practice roadmap and problem lists",
		},
		{
			ID:       "takeuforward",
			Name:     "Take U Forward",
			Category: "Programming and education",
			URL:      "https://takeuforward.org/",
			Aliases:  []string{"take u forward", "takeuforward", "tuf", "striver"},
			Subroutes: map[string]string{
				"sheet": "https://takeuforward.org/strivers-a2z-dsa-course/strivers-a2z-dsa-course-sheet-2/",
				"a2z":   "https://takeuforward.org/strivers-a2z-dsa-course/strivers-a2z-dsa-course-sheet-2/",
				"dsa":   "https://takeuforward.org/strivers-a2z-dsa-course/strivers-a2z-dsa-course-sheet-2/",
			},
			Hints: "Striver DSA sheets and tutorials",
		},
		{
			ID:        "leetcode",
			Name:      "LeetCode",
			Category:  "Programming and education",
			URL:       "https://leetcode.com/",
			Aliases:   []string{"leetcode", "leet code", "lc"},
			SearchURL: "https://leetcode.com/problemset/?search=%s",
			Subroutes: map[string]string{
				"problems":    "https://leetcode.com/problemset/",
				"problemset":  "https://leetcode.com/problemset/",
				"contest":     "https://leetcode.com/contest/",
				"contests":    "https://leetcode.com/contest/",
				"discuss":     "https://leetcode.com/discuss/",
				"submissions": "https://leetcode.com/submissions/",
			},
			Hints: "coding practice; problems, contests, discuss, submissions",
		},
		{
			ID:        "codechef",
			Name:      "CodeChef",
			Category:  "Programming and education",
			URL:       "https://www.codechef.com/",
			Aliases:   []string{"codechef", "code chef"},
			SearchURL: "https://www.codechef.com/practice?search=%s",
			Subroutes: map[string]string{
				"contests": "https://www.codechef.com/contests",
				"practice": "https://www.codechef.com/practice",
			},
			Hints: "competitive programming; contests and practice",
		},
		{
			ID:        "codeforces",
			Name:      "Codeforces",
			Category:  "Programming and education",
			URL:       "https://codeforces.com/",
			Aliases:   []string{"codeforces", "code forces", "cf"},
			SearchURL: "https://codeforces.com/search?query=%s",
			Subroutes: map[string]string{
				"contests":   "https://codeforces.com/contests",
				"problemset": "https://codeforces.com/problemset",
				"problems":   "https://codeforces.com/problemset",
				"gym":        "https://codeforces.com/gyms",
			},
			Hints: "competitive programming; contests, problemset, gym",
		},
		{
			ID:       "learncpp",
			Name:     "LearnCpp",
			Category: "Programming and education",
			URL:      "https://www.learncpp.com/",
			Aliases:  []string{"learncpp", "learn cpp", "learn c++"},
			Hints:    "C++ tutorial documentation",
		},
		{
			ID:       "apna_college_dsa",
			Name:     "Apna College DSA",
			Category: "Programming and education",
			URL:      "https://www.apnacollege.in/",
			Aliases:  []string{"apna college dsa", "apna college", "apnacollege"},
			Hints:    "DSA course platform",
		},
		{
			ID:       "wokwi",
			Name:     "Wokwi",
			Category: "Programming and education",
			URL:      "https://wokwi.com/",
			Aliases:  []string{"wokwi"},
			Hints:    "embedded electronics and Arduino/ESP32 simulator",
		},
		{
			ID:       "gsoc",
			Name:     "Google Summer of Code",
			Category: "Programming and education",
			URL:      "https://summerofcode.withgoogle.com/",
			Aliases:  []string{"google summer of code", "gsoc"},
			Subroutes: map[string]string{
				"programs":      "https://summerofcode.withgoogle.com/programs",
				"orgs":          "https://summerofcode.withgoogle.com/programs",
				"organizations": "https://summerofcode.withgoogle.com/programs",
			},
			Hints: "open source mentorship program and organizations",
		},
		{
			ID:       "hack2skill",
			Name:     "Hack2Skill",
			Category: "Programming and education",
			URL:      "https://hack2skill.com/",
			Aliases:  []string{"hack2skill", "hack 2 skill"},
			Hints:    "hackathons and developer challenges",
		},
		{
			ID:        "unstop",
			Name:      "Unstop",
			Category:  "Programming and education",
			URL:       "https://unstop.com/",
			Aliases:   []string{"unstop"},
			SearchURL: "https://unstop.com/search?searchTerm=%s",
			Subroutes: map[string]string{
				"hackathons":   "https://unstop.com/hackathons",
				"competitions": "https://unstop.com/competitions",
				"internships":  "https://unstop.com/internships",
			},
			Hints: "hackathons, competitions, internships",
		},
		{
			ID:       "mlh_ghw",
			Name:     "MLH Global Hack Week",
			Category: "Programming and education",
			URL:      "https://ghw.mlh.io/",
			Aliases:  []string{"mlh global hack week", "global hack week", "mlh ghw", "mlh"},
			Hints:    "Major League Hacking Global Hack Week portal",
		},
		{
			ID:       "kiit_portal",
			Name:     "KIIT Portal",
			Category: "Programming and education",
			URL:      "https://kiitportal.kiituniversity.net/",
			Aliases:  []string{"kiit portal", "kiit sap", "kiit"},
			Hints:    "university student portal (override URL in data/sites.json if needed)",
		},
		{
			ID:       "kiit_kaya",
			Name:     "KIIT Kaya",
			Category: "Programming and education",
			URL:      "https://kaya.kiit.ac.in/",
			Aliases:  []string{"kiit kaya", "kaya"},
			Hints:    "university portal (override URL in data/sites.json if needed)",
		},
		{
			ID:       "otsf",
			Name:     "Open Transit Software Foundation",
			Category: "Programming and education",
			URL:      "https://opentransitsoftwarefoundation.org/",
			Aliases:  []string{"open transit software foundation", "otsf"},
			Hints:    "open transit software organization site",
		},
		{
			ID:        "stackoverflow",
			Name:      "Stack Overflow",
			Category:  "Programming and education",
			URL:       "https://stackoverflow.com/",
			Aliases:   []string{"stack overflow", "stackoverflow", "so"},
			SearchURL: "https://stackoverflow.com/search?q=%s",
			Subroutes: map[string]string{
				"questions": "https://stackoverflow.com/questions",
			},
			Hints: "developer Q&A; search questions and answers",
		},

		// 6. Cloud hosting and infrastructure
		{
			ID:       "railway",
			Name:     "Railway",
			Category: "Cloud hosting and infrastructure",
			URL:      "https://railway.com/dashboard",
			Aliases:  []string{"railway", "railway app", "railway.app"},
			Hints:    "cloud deployment dashboard; projects, services, deployments, logs",
		},
		{
			ID:       "render",
			Name:     "Render",
			Category: "Cloud hosting and infrastructure",
			URL:      "https://dashboard.render.com/",
			Aliases:  []string{"render", "render dashboard", "render.com"},
			Hints:    "cloud hosting dashboard; services, builds, logs",
		},
		{
			ID:       "hostasia",
			Name:     "HostAsia",
			Category: "Cloud hosting and infrastructure",
			URL:      "https://hostasia.in/",
			Aliases:  []string{"hostasia", "host asia"},
			Hints:    "web hosting provider dashboard",
		},
		{
			ID:       "xitenodes",
			Name:     "XiteNodes",
			Category: "Cloud hosting and infrastructure",
			URL:      "https://xitenodes.com/",
			Aliases:  []string{"xitenodes", "xite nodes"},
			Hints:    "game/server hosting dashboard",
		},
		{
			ID:       "restream_railway",
			Name:     "Restream Server (Railway)",
			Category: "Cloud hosting and infrastructure",
			URL:      "https://railway.com/dashboard",
			Aliases:  []string{"restream server (railway)", "restream server railway", "restream server", "restream"},
			Hints:    "custom Railway restream service (set exact URL in data/sites.json)",
		},
		{
			ID:       "cloudflare",
			Name:     "Cloudflare",
			Category: "Cloud hosting and infrastructure",
			URL:      "https://dash.cloudflare.com/",
			Aliases:  []string{"cloudflare", "cloudflare dashboard", "cf dash"},
			Hints:    "DNS, workers, pages, and security dashboard",
		},

		// 7. Gaming and esports
		{
			ID:        "tracker_gg",
			Name:      "Tracker.gg",
			Category:  "Gaming and esports",
			URL:       "https://tracker.gg/",
			Aliases:   []string{"tracker.gg", "tracker gg", "valorant tracker"},
			SearchURL: "https://tracker.gg/search?q=%s",
			Subroutes: map[string]string{
				"valorant": "https://tracker.gg/valorant",
				"cs2":      "https://tracker.gg/cs2",
				"apex":     "https://tracker.gg/apex",
			},
			Hints: "player stats tracker for Valorant, CS2, Apex",
		},
		{
			ID:        "vlr_gg",
			Name:      "VLR.gg",
			Category:  "Gaming and esports",
			URL:       "https://www.vlr.gg/",
			Aliases:   []string{"vlr.gg", "vlr gg", "vlr"},
			SearchURL: "https://www.vlr.gg/search/?q=%s",
			Subroutes: map[string]string{
				"matches":  "https://www.vlr.gg/matches",
				"results":  "https://www.vlr.gg/matches/results",
				"events":   "https://www.vlr.gg/events",
				"rankings": "https://www.vlr.gg/rankings",
				"stats":    "https://www.vlr.gg/stats",
			},
			Hints: "Valorant esports scores, matches, results, events, rankings",
		},
		{
			ID:        "op_gg",
			Name:      "OP.GG",
			Category:  "Gaming and esports",
			URL:       "https://www.op.gg/",
			Aliases:   []string{"op.gg", "op gg", "opgg"},
			SearchURL: "https://www.op.gg/summoners/search?q=%s",
			Hints:     "game stats and summoner lookup",
		},
		{
			ID:       "geoguessr",
			Name:     "GeoGuessr",
			Category: "Gaming and esports",
			URL:      "https://www.geoguessr.com/",
			Aliases:  []string{"geoguessr", "geo guessr"},
			Hints:    "geography guessing game",
		},
		{
			ID:       "geochallenges",
			Name:     "GeoChallenges",
			Category: "Gaming and esports",
			URL:      "https://geochallenges.me/",
			Aliases:  []string{"geochallenges", "geo challenges"},
			Hints:    "geography challenges game",
		},
		{
			ID:       "tactival",
			Name:     "Tactival",
			Category: "Gaming and esports",
			URL:      "https://tactival.gg/",
			Aliases:  []string{"tactival", "tactival.gg"},
			Hints:    "esports/Valorant tactical platform",
		},
		{
			ID:       "3d_aim_trainer",
			Name:     "3D Aim Trainer",
			Category: "Gaming and esports",
			URL:      "https://www.3daimtrainer.com/",
			Aliases:  []string{"3d aim trainer", "aim trainer", "3daimtrainer"},
			Hints:    "browser aim training app",
		},
		{
			ID:       "monkeyball_online",
			Name:     "Monkeyball Online",
			Category: "Gaming and esports",
			URL:      "https://monkeyball.online/",
			Aliases:  []string{"monkeyball online", "monkeyball"},
			Hints:    "browser game",
		},
		{
			ID:       "vpesports",
			Name:     "VPEsports",
			Category: "Gaming and esports",
			URL:      "https://www.vpesports.com/",
			Aliases:  []string{"vpesports", "vp esports"},
			Hints:    "esports news and coverage",
		},
		{
			ID:       "rib_gg",
			Name:     "RIB.gg",
			Category: "Gaming and esports",
			URL:      "https://www.rib.gg/",
			Aliases:  []string{"rib.gg", "rib gg", "rib"},
			Subroutes: map[string]string{
				"matches":   "https://www.rib.gg/matches",
				"events":    "https://www.rib.gg/events",
				"analytics": "https://www.rib.gg/analytics",
			},
			Hints: "Valorant esports stats and matches",
		},
		{
			ID:       "grid_gg",
			Name:     "GRID.gg",
			Category: "Gaming and esports",
			URL:      "https://grid.gg/",
			Aliases:  []string{"grid.gg", "grid gg", "grid esports"},
			Hints:    "esports data platform",
		},
		{
			ID:       "tricks_gg",
			Name:     "Tricks.gg",
			Category: "Gaming and esports",
			URL:      "https://tricks.gg/",
			Aliases:  []string{"tricks.gg", "tricks gg"},
			Hints:    "gaming guides and lineups",
		},
		{
			ID:       "valorant_fantasy_league",
			Name:     "Valorant Fantasy League",
			Category: "Gaming and esports",
			URL:      "https://valorantfantasyleague.com/",
			Aliases:  []string{"valorant fantasy league", "vfl"},
			Hints:    "Valorant fantasy esports league",
		},
		{
			ID:       "playvaldle",
			Name:     "PlayValdle",
			Category: "Gaming and esports",
			URL:      "https://playvaldle.com/",
			Aliases:  []string{"playvaldle", "valdle"},
			Hints:    "Valorant daily guessing game",
		},
		{
			ID:       "listdle",
			Name:     "Listdle",
			Category: "Gaming and esports",
			URL:      "https://listdle.com/",
			Aliases:  []string{"listdle"},
			Hints:    "daily list guessing game",
		},
		{
			ID:       "freetp",
			Name:     "FreeTP",
			Category: "Gaming and esports",
			URL:      "https://freetp.org/",
			Aliases:  []string{"freetp", "free tp"},
			Hints:    "gaming site",
		},
		{
			ID:        "top_gg",
			Name:      "Top.gg",
			Category:  "Gaming and esports",
			URL:       "https://top.gg/",
			Aliases:   []string{"top.gg", "top gg"},
			SearchURL: "https://top.gg/search?q=%s",
			Hints:     "Discord bots and servers directory",
		},
		{
			ID:        "steam",
			Name:      "Steam",
			Category:  "Gaming and esports",
			URL:       "https://store.steampowered.com/",
			Aliases:   []string{"steam", "steam store"},
			SearchURL: "https://store.steampowered.com/search/?term=%s",
			Subroutes: map[string]string{
				"wishlist": "https://store.steampowered.com/wishlist/",
				"cart":     "https://store.steampowered.com/cart/",
				"specials": "https://store.steampowered.com/specials/",
				"sales":    "https://store.steampowered.com/specials/",
			},
			Hints: "PC gaming store; search games, prices, deals, wishlist",
		},

		// 8. Sports
		{
			ID:        "fotmob",
			Name:      "FotMob",
			Category:  "Sports",
			URL:       "https://www.fotmob.com/",
			Aliases:   []string{"fotmob", "fot mob"},
			SearchURL: "https://www.fotmob.com/search?q=%s",
			Subroutes: map[string]string{
				"matches":   "https://www.fotmob.com/matches",
				"scores":    "https://www.fotmob.com/matches",
				"news":      "https://www.fotmob.com/news",
				"transfers": "https://www.fotmob.com/transfers",
			},
			Hints: "football live scores, matches, lineups, news, transfers",
		},
		{
			ID:        "sofascore",
			Name:      "SofaScore",
			Category:  "Sports",
			URL:       "https://www.sofascore.com/",
			Aliases:   []string{"sofascore", "sofa score"},
			SearchURL: "https://www.sofascore.com/search?q=%s",
			Subroutes: map[string]string{
				"football": "https://www.sofascore.com/football",
				"soccer":   "https://www.sofascore.com/football",
				"cricket":  "https://www.sofascore.com/cricket",
			},
			Hints: "multi-sport live scores and statistics",
		},
		{
			ID:       "epicsports",
			Name:     "EpicSports",
			Category: "Sports",
			URL:      "https://epicsports.me/",
			Aliases:  []string{"epicsports", "epic sports"},
			Hints:    "sports streams and schedule site",
		},

		// 9. Shopping, food and travel
		{
			ID:        "amazon_india",
			Name:      "Amazon India",
			Category:  "Shopping, food and travel",
			URL:       "https://www.amazon.in/",
			Aliases:   []string{"amazon india", "amazon.in", "amazon"},
			SearchURL: "https://www.amazon.in/s?k=%s",
			Subroutes: map[string]string{
				"orders":   "https://www.amazon.in/gp/css/order-history",
				"cart":     "https://www.amazon.in/gp/cart/view.html",
				"deals":    "https://www.amazon.in/deals",
				"wishlist": "https://www.amazon.in/hz/wishlist/ls",
			},
			Hints: "e-commerce; search products, compare prices, orders, cart, deals",
		},
		{
			ID:        "flipkart",
			Name:      "Flipkart",
			Category:  "Shopping, food and travel",
			URL:       "https://www.flipkart.com/",
			Aliases:   []string{"flipkart"},
			SearchURL: "https://www.flipkart.com/search?q=%s",
			Subroutes: map[string]string{
				"orders":   "https://www.flipkart.com/account/orders",
				"cart":     "https://www.flipkart.com/viewcart",
				"wishlist": "https://www.flipkart.com/wishlist",
			},
			Hints: "e-commerce; search products, prices, orders, cart",
		},
		{
			ID:            "myntra",
			Name:          "Myntra",
			Category:      "Shopping, food and travel",
			URL:           "https://www.myntra.com/",
			Aliases:       []string{"myntra"},
			PathSearchURL: "https://www.myntra.com/%s",
			Subroutes: map[string]string{
				"orders":   "https://www.myntra.com/my/orders",
				"bag":      "https://www.myntra.com/checkout/cart",
				"cart":     "https://www.myntra.com/checkout/cart",
				"wishlist": "https://www.myntra.com/wishlist",
			},
			Hints: "fashion e-commerce; search apparel, bag, orders, wishlist",
		},
		{
			ID:        "robu_in",
			Name:      "Robu.in",
			Category:  "Shopping, food and travel",
			URL:       "https://robu.in/",
			Aliases:   []string{"robu.in", "robu"},
			SearchURL: "https://robu.in/?s=%s&post_type=product",
			Subroutes: map[string]string{
				"cart":   "https://robu.in/cart/",
				"orders": "https://robu.in/my-account/orders/",
			},
			Hints: "electronics & robotics components store",
		},
		{
			ID:       "buswhere",
			Name:     "BusWhere",
			Category: "Shopping, food and travel",
			URL:      "https://buswhere.com/",
			Aliases:  []string{"buswhere", "bus where"},
			Hints:    "bus tracking and routes",
		},
		{
			ID:        "swiggy",
			Name:      "Swiggy",
			Category:  "Shopping, food and travel",
			URL:       "https://www.swiggy.com/",
			Aliases:   []string{"swiggy"},
			SearchURL: "https://www.swiggy.com/search?query=%s",
			Subroutes: map[string]string{
				"instamart": "https://www.swiggy.com/instamart",
				"dineout":   "https://www.swiggy.com/dineout",
				"cart":      "https://www.swiggy.com/checkout",
				"checkout":  "https://www.swiggy.com/checkout",
				"orders":    "https://www.swiggy.com/my-account/orders",
			},
			Hints: "food & grocery delivery; search restaurants/items, instamart, orders",
		},
		{
			ID:        "zomato",
			Name:      "Zomato",
			Category:  "Shopping, food and travel",
			URL:       "https://www.zomato.com/",
			Aliases:   []string{"zomato"},
			SearchURL: "https://www.zomato.com/search?q=%s",
			Hints:     "food discovery and restaurant search",
		},
		{
			ID:        "blinkit",
			Name:      "Blinkit",
			Category:  "Shopping, food and travel",
			URL:       "https://blinkit.com/",
			Aliases:   []string{"blinkit"},
			SearchURL: "https://blinkit.com/s/?q=%s",
			Hints:     "instant grocery delivery; search items and cart",
		},
		{
			ID:        "meesho",
			Name:      "Meesho",
			Category:  "Shopping, food and travel",
			URL:       "https://www.meesho.com/",
			Aliases:   []string{"meesho"},
			SearchURL: "https://www.meesho.com/search?q=%s",
			Subroutes: map[string]string{
				"orders": "https://www.meesho.com/orders",
				"cart":   "https://www.meesho.com/cart",
			},
			Hints: "shopping marketplace; search products, orders, cart",
		},
		{
			ID:       "makemytrip",
			Name:     "MakeMyTrip",
			Category: "Shopping, food and travel",
			URL:      "https://www.makemytrip.com/",
			Aliases:  []string{"makemytrip", "make my trip", "mmt"},
			Subroutes: map[string]string{
				"flights":  "https://www.makemytrip.com/flights/",
				"hotels":   "https://www.makemytrip.com/hotels/",
				"trains":   "https://www.makemytrip.com/railways/",
				"buses":    "https://www.makemytrip.com/bus-tickets/",
				"trips":    "https://www.makemytrip.com/myTrips/",
				"bookings": "https://www.makemytrip.com/myTrips/",
			},
			Hints: "travel booking; flights, hotels, trains, buses, bookings",
		},
		{
			ID:       "irctc",
			Name:     "IRCTC",
			Category: "Shopping, food and travel",
			URL:      "https://www.irctc.co.in/nget/train-search",
			Aliases:  []string{"irctc"},
			Subroutes: map[string]string{
				"pnr":      "https://www.indianrail.gov.in/enquiry/PNR/PnrEnquiry.html",
				"bookings": "https://www.irctc.co.in/nget/booking/booking-history",
			},
			Hints: "Indian Railways train search, PNR status, bookings",
		},

		// 10. Other bookmarks and personal projects
		{
			ID:       "heartiveloves",
			Name:     "heartiveloves.pages.dev",
			Category: "Other bookmarks and personal projects",
			URL:      "https://heartiveloves.pages.dev/",
			Aliases:  []string{"heartiveloves.pages.dev", "heartiveloves"},
			Hints:    "personal project hosted on Cloudflare Pages",
		},
		{
			ID:       "banana_ovo_re",
			Name:     "banana.ovo.re",
			Category: "Other bookmarks and personal projects",
			URL:      "https://banana.ovo.re/",
			Aliases:  []string{"banana.ovo.re", "banana ovo"},
			Hints:    "personal bookmark site",
		},
		{
			ID:       "cnvmp3",
			Name:     "cnvmp3.com",
			Category: "Other bookmarks and personal projects",
			URL:      "https://cnvmp3.com/",
			Aliases:  []string{"cnvmp3.com", "cnvmp3"},
			Hints:    "media converter tool",
		},
		{
			ID:        "fmhy",
			Name:      "fmhy.net",
			Category:  "Other bookmarks and personal projects",
			URL:       "https://fmhy.net/",
			Aliases:   []string{"fmhy.net", "fmhy"},
			SearchURL: "https://fmhy.net/search?q=%s",
			Hints:     "curated web resources index",
		},
		{
			ID:       "tbcpl",
			Name:     "tbcpl.lol",
			Category: "Other bookmarks and personal projects",
			URL:      "https://tbcpl.lol/",
			Aliases:  []string{"tbcpl.lol", "tbcpl"},
			Hints:    "curated streaming directory bookmark",
		},
		{
			ID:       "solacc",
			Name:     "solacc.xyz",
			Category: "Other bookmarks and personal projects",
			URL:      "https://solacc.xyz/",
			Aliases:  []string{"solacc.xyz", "solacc"},
			Hints:    "bookmark site",
		},
		{
			ID:       "jellykit",
			Name:     "jellykit.site",
			Category: "Other bookmarks and personal projects",
			URL:      "https://jellykit.site/",
			Aliases:  []string{"jellykit.site", "jellykit"},
			Hints:    "personal bookmark site",
		},
		{
			ID:       "jsarraf",
			Name:     "jsarraf.com",
			Category: "Other bookmarks and personal projects",
			URL:      "https://jsarraf.com/",
			Aliases:  []string{"jsarraf.com", "jsarraf"},
			Hints:    "personal site",
		},
		{
			ID:       "chizkiyahu_github_io",
			Name:     "chizkiyahu.github.io",
			Category: "Other bookmarks and personal projects",
			URL:      "https://chizkiyahu.github.io/",
			Aliases:  []string{"chizkiyahu.github.io", "chizkiyahu"},
			Hints:    "GitHub Pages site",
		},
		{
			ID:       "local_server_8080",
			Name:     "10.2.0.84:8080",
			Category: "Other bookmarks and personal projects",
			URL:      "http://10.2.0.84:8080/",
			Aliases:  []string{"10.2.0.84:8080", "10.2.0.84"},
			Hints:    "local/LAN web server on port 8080",
		},
	}
}
