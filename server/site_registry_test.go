package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestSiteRegistryCoversAllTenCategoriesWithValidURLs(t *testing.T) {
	mustResolve := []string{
		// 1. Social media and communication
		"Instagram", "WhatsApp Web", "X (Twitter)", "Twitter", "Google Meet", "Google Groups",
		"SaidIt", "Facebook", "Reddit", "LinkedIn", "Discord Web", "Telegram Web", "Snapchat Web", "Pinterest",
		// 2. Entertainment and streaming
		"YouTube", "YouTube Music", "Netflix", "Twitch", "NetMirror", "ReAnime", "LiveXTV", "Vegamovies",
		"StreamFree.top", "StreamFree.link", "EverythingMoe", "VidCloud", "Viewington", "AutoEmbed",
		"Spotify Web", "Prime Video", "JioHotstar", "Kick",
		// 3. AI platforms
		"ChatGPT", "Gemini", "Perplexity", "Arena AI", "Claude", "Hugging Face",
		// 4. Productivity and information
		"Google", "Gmail", "Google Drive", "Google Docs", "Google Photos", "Google Sites", "Google Accounts",
		"iCloud", "Excalidraw", "Penly", "SafePDFs", "Text to Handwriting", "Wikipedia", "Google Maps",
		"Google Calendar", "Google Translate", "Outlook", "Notion", "Canva", "Microsoft 365",
		// 5. Programming and education
		"GitHub", "Google Classroom", "FreeCodeCamp", "NeetCode", "Take U Forward", "LeetCode", "CodeChef",
		"Codeforces", "LearnCpp", "Apna College DSA", "Wokwi", "Google Summer of Code", "Hack2Skill", "Unstop",
		"MLH Global Hack Week", "KIIT Portal", "KIIT Kaya", "Open Transit Software Foundation", "Stack Overflow",
		// 6. Cloud hosting and infrastructure
		"Railway", "Render", "HostAsia", "XiteNodes", "Restream Server (Railway)", "Cloudflare",
		// 7. Gaming and esports
		"Tracker.gg", "VLR.gg", "OP.GG", "GeoGuessr", "GeoChallenges", "Tactival", "3D Aim Trainer",
		"Monkeyball Online", "VPEsports", "RIB.gg", "GRID.gg", "Tricks.gg", "Valorant Fantasy League",
		"PlayValdle", "Listdle", "FreeTP", "Top.gg", "Steam",
		// 8. Sports
		"FotMob", "SofaScore", "EpicSports",
		// 9. Shopping, food and travel
		"Amazon India", "Flipkart", "Myntra", "Robu.in", "BusWhere", "Swiggy", "Zomato", "Blinkit", "Meesho",
		"MakeMyTrip", "IRCTC",
		// 10. Other bookmarks and personal projects
		"heartiveloves.pages.dev", "banana.ovo.re", "cnvmp3.com", "fmhy.net", "tbcpl.lol", "solacc.xyz",
		"jellykit.site", "jsarraf.com", "chizkiyahu.github.io", "10.2.0.84:8080",
	}

	categories := make(map[string]bool)
	for _, name := range mustResolve {
		site, ok := lookupSite(name)
		if !ok {
			t.Fatalf("expected site %q to resolve in registry", name)
		}
		if !safeHTTPURL(site.URL) {
			t.Fatalf("site %q has unsafe URL %q", name, site.URL)
		}
		categories[site.Category] = true
	}
	if len(categories) != 10 {
		t.Fatalf("expected 10 categories, got %d: %v", len(categories), categories)
	}

	if _, ok := lookupSite("Entry without a hostname"); ok {
		t.Fatal("invalid placeholder entry without hostname must not resolve")
	}
	if call, ok := deterministicNativeIntent("open entry without a hostname"); ok {
		t.Fatalf("invalid placeholder must not launch app or site, got %#v", call)
	}
}

func TestSiteRegistryDeterministicFastPaths(t *testing.T) {
	// Desktop apps stay desktop; web versions route to browser.
	for _, tc := range []struct {
		prompt   string
		wantName string
		wantArg  string
		wantVal  string
	}{
		{"open spotify", "launch_application", "app", "spotify"},
		{"open discord", "launch_application", "app", "discord"},
		{"open spotify web", "browser_dom_action", "url", "https://open.spotify.com/"},
		{"open discord web", "browser_dom_action", "url", "https://discord.com/app"},
		// Legacy open_website compatibility
		{"open twitch", "open_website", "target", "twitch"},
		{"open google", "open_website", "target", "google"},
		{"open youtube", "open_website", "target", "youtube"},
		{"open chatgpt", "open_website", "target", "chatgpt"},
		// Special bookmark: Chrome new tab
		{"chrome new tab", "browser_action", "operation", "new_tab"},
		{"open chrome new tab", "browser_action", "operation", "new_tab"},
		// Local IP project
		{"open 10.2.0.84:8080", "browser_dom_action", "url", "http://10.2.0.84:8080/"},
		// Deterministic subroutes (0 AI calls)
		{"open gmail inbox", "browser_dom_action", "url", "https://mail.google.com/mail/u/0/#inbox"},
		{"open github notifications", "browser_dom_action", "url", "https://github.com/notifications"},
		{"open amazon orders", "browser_dom_action", "url", "https://www.amazon.in/gp/css/order-history"},
		{"open youtube subscriptions", "browser_dom_action", "url", "https://www.youtube.com/feed/subscriptions"},
		{"open google docs new", "browser_dom_action", "url", "https://docs.new/"},
		{"open instagram dms", "browser_dom_action", "url", "https://www.instagram.com/direct/inbox/"},
		{"open leetcode problems", "browser_dom_action", "url", "https://leetcode.com/problemset/"},
		{"open makemytrip flights", "browser_dom_action", "url", "https://www.makemytrip.com/flights/"},
		{"check github pull requests", "browser_dom_action", "url", "https://github.com/pulls"},
		// Deterministic URL-template searches (0 AI calls)
		{"search mechanical keyboard on amazon india", "browser_dom_action", "url", "https://www.amazon.in/s?k=mechanical+keyboard"},
		{"search flipkart for pixel", "browser_dom_action", "url", "https://www.flipkart.com/search?q=pixel"},
		{"search github for golang websocket", "browser_dom_action", "url", "https://github.com/search?q=golang+websocket"},
		{"find golang on github", "browser_dom_action", "url", "https://github.com/search?q=golang"},
		{"search vlr.gg for sentinels", "browser_dom_action", "url", "https://www.vlr.gg/search/?q=sentinels"},
		{"search swiggy for biryani", "browser_dom_action", "url", "https://www.swiggy.com/search?query=biryani"},
		{"search fotmob for arsenal", "browser_dom_action", "url", "https://www.fotmob.com/search?q=arsenal"},
		{"search stack overflow for mutex", "browser_dom_action", "url", "https://stackoverflow.com/search?q=mutex"},
		{"search google for cats", "search_web", "engine", "google"},
	} {
		call, ok := deterministicNativeIntent(tc.prompt)
		if !ok {
			t.Fatalf("%q: expected deterministic intent, got none", tc.prompt)
		}
		if call.Name != tc.wantName {
			t.Fatalf("%q: got tool %q, want %q", tc.prompt, call.Name, tc.wantName)
		}
		var got string
		_ = json.Unmarshal(call.Args[tc.wantArg], &got)
		if got != tc.wantVal {
			t.Fatalf("%q: got %s=%q, want %q", tc.prompt, tc.wantArg, got, tc.wantVal)
		}
	}
}

func TestSiteRegistryNoShortAliasFalsePositives(t *testing.T) {
	if call, ok := deterministicNativeIntent("so what is my cpu usage"); ok && call.Name == "browser_dom_action" {
		t.Fatalf("ordinary 'so' must not route to Stack Overflow: %#v", call)
	}
	c := classifyTask("so what is my cpu usage", defaultVisualAIConfig())
	if c.Kind == taskKindComplexBrowser {
		t.Fatalf("ordinary 'so' must not classify as complex browser: %#v", c)
	}
	tCall, ok := deterministicNativeIntent("type x + y")
	if !ok || tCall.Name != "type_text" {
		t.Fatalf("expected type_text for 'type x + y', got ok=%t call=%#v", ok, tCall)
	}
}

func TestComplexRegisteredSiteClassificationAndHints(t *testing.T) {
	cases := []struct {
		prompt   string
		wantSite string
	}{
		{"open instagram and check my latest dms", "https://www.instagram.com/"},
		{"open github, go to my repositories and read the open issues", "https://github.com/"},
		{"open amazon india, search for rtx 4070 and compare the top three prices", "https://www.amazon.in/"},
		{"open vlr.gg and check today's live valorant matches", "https://www.vlr.gg/"},
		{"open railway and check deployment logs", "https://railway.com/dashboard"},
		{"open swiggy and find top rated biryani near me", "https://www.swiggy.com/"},
		{"open jiohotstar and play live cricket", "https://www.hotstar.com/"},
		{"play live cricket on jiohotstar", "https://www.hotstar.com/"},
		{"Open Wikipedia, search for artificial intelligence, open the article and find the history section", "https://en.wikipedia.org/"},
		{"Open Netflix, select AMIYA, search for Breaking Bad and play it", "https://www.netflix.com/"},
		// Incidental site names inside search queries must NOT override the requested target site.
		{"Open GitHub and search for youtube downloader", "https://github.com/"},
		{"Open Amazon India and search for Google Pixel", "https://www.amazon.in/"},
		{"Open Wikipedia and search for Instagram history", "https://en.wikipedia.org/"},
		{"Find three popular browser automation repositories on GitHub and report names and stars", "https://github.com/"},
	}
	for _, tc := range cases {
		c := classifyTask(tc.prompt, defaultVisualAIConfig())
		if c.Kind != taskKindComplexBrowser {
			t.Fatalf("%q: got kind %q, want %q", tc.prompt, c.Kind, taskKindComplexBrowser)
		}
		if c.TargetSite != tc.wantSite {
			t.Fatalf("%q: got target site %q, want %q", tc.prompt, c.TargetSite, tc.wantSite)
		}
		if c.SiteHints == "" {
			t.Fatalf("%q: expected SiteHints to be populated", tc.prompt)
		}
	}
}

func TestSiteRegistryOverridesJSON(t *testing.T) {
	defer resetSiteRegistryDefaults()
	dir := t.TempDir()
	path := filepath.Join(dir, "sites.json")
	content := `{
		"sites": [
			{"id": "restream_railway", "url": "https://restream-prod.up.railway.app/"},
			{"id": "bad_no_host", "name": "Entry without a hostname", "url": "not-a-url"},
			{"id": "custom_lab", "name": "My Homelab", "category": "Other bookmarks and personal projects", "url": "http://10.2.0.99:3000/", "aliases": ["homelab"]}
		]
	}`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := loadSiteRegistryOverrides(path); err != nil {
		t.Fatal(err)
	}
	restream, ok := lookupSite("Restream Server (Railway)")
	if !ok || restream.URL != "https://restream-prod.up.railway.app/" {
		t.Fatalf("expected override URL for restream, got ok=%t site=%#v", ok, restream)
	}
	lab, ok := lookupSite("homelab")
	if !ok || lab.URL != "http://10.2.0.99:3000/" {
		t.Fatalf("expected custom override site, got ok=%t site=%#v", ok, lab)
	}
	if _, ok := lookupSite("Entry without a hostname"); ok {
		t.Fatal("malformed override entry must be ignored")
	}
}

func TestAppTaskWebSocketNativeAndBrowserUpdates(t *testing.T) {
	logger, err := newJSONLineLogger(filepath.Join(t.TempDir(), "app-task.jsonl"), 1<<20, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = logger.close() }()
	b := newBridge("secret-ws", "secret-api", logger)
	srv := httptest.NewServer(b.routes())
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	hdr := http.Header{}
	hdr.Set("Authorization", "Bearer secret-ws")
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, hdr)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer conn.Close()

	deviceID := "11111111-1111-1111-1111-111111111111"
	if err := conn.WriteJSON(map[string]any{"type": "register", "device_id": deviceID}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		b.sessionsM.RLock()
		ready := b.sessions[deviceID] != nil
		b.sessionsM.RUnlock()
		if ready {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Send an in-app deterministic command; server should send browser_dom_action command,
	// we reply OK, and server returns app_task_reply.
	if err := conn.WriteJSON(map[string]any{
		"app_task": map[string]any{
			"request_id": "req-1",
			"action":     "run",
			"message":    "open amazon orders",
		},
	}); err != nil {
		t.Fatal(err)
	}

	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	var gotReply *appTaskReply
	var gotCmd command
	for i := 0; i < 4 && gotReply == nil; i++ {
		var raw map[string]json.RawMessage
		if err := conn.ReadJSON(&raw); err != nil {
			t.Fatalf("read ws frame: %v", err)
		}
		if rBytes, ok := raw["app_task_reply"]; ok {
			var ar appTaskReply
			if err := json.Unmarshal(rBytes, &ar); err != nil {
				t.Fatal(err)
			}
			gotReply = &ar
			continue
		}
		if cmdBytes, ok := raw["command"]; ok && len(cmdBytes) > 0 {
			var c command
			if err := json.Unmarshal(mustMarshal(raw), &c); err != nil {
				t.Fatal(err)
			}
			gotCmd = c
			if err := conn.WriteJSON(commandReply{ID: c.ID, OK: true, Message: "Navigated to Amazon orders."}); err != nil {
				t.Fatal(err)
			}
		}
	}
	if gotCmd.Command != "browser_dom_action" || gotCmd.URL != "https://www.amazon.in/gp/css/order-history" {
		t.Fatalf("unexpected dispatched command: %#v", gotCmd)
	}
	if gotReply == nil || !gotReply.OK || gotReply.RequestID != "req-1" || gotReply.Backend != "native" {
		t.Fatalf("unexpected app_task_reply: %#v", gotReply)
	}

	// Verify notifyBrowserTask delivers app_task_update over the live WebSocket session.
	b.notifyBrowserTask(deviceID, "task-42", "running", "open github and check issues", "Browser: observe", "")
	var raw map[string]json.RawMessage
	if err := conn.ReadJSON(&raw); err != nil {
		t.Fatalf("read app_task_update: %v", err)
	}
	uBytes, ok := raw["app_task_update"]
	if !ok {
		t.Fatalf("expected app_task_update envelope, got %v", raw)
	}
	var upd appTaskUpdate
	if err := json.Unmarshal(uBytes, &upd); err != nil {
		t.Fatal(err)
	}
	if upd.TaskID != "task-42" || upd.Phase != "running" || upd.Backend != "expaibr_dom" {
		t.Fatalf("unexpected app_task_update: %#v", upd)
	}
}

func TestLocalHandoffContextDoesNotHijackTargetSite(t *testing.T) {
	handoff := "\n[Local handoff: Foreground: ExperienceAI | OpenWindows: chrome(\"ChatGPT\")]"
	cases := []struct {
		prompt   string
		wantSite string
	}{
		{"On Netflix, search for Breaking Bad, open it, and start playing it.", "https://www.netflix.com/"},
		{"Open GitHub, search for browser automation repositories in Go, open the top result, and tell me its star count and what it does.", "https://github.com/"},
		{"Go to Amazon, search for wireless mechanical keyboards under 5000 rupees, and tell me the top 3 options with their prices and ratings.", "https://www.amazon.in/"},
	}
	for _, tc := range cases {
		for _, p := range []string{tc.prompt, tc.prompt + handoff} {
			c := classifyTask(p, defaultVisualAIConfig())
			if c.Kind != taskKindComplexBrowser {
				t.Fatalf("%q: got kind %q, want %q", p, c.Kind, taskKindComplexBrowser)
			}
			if c.TargetSite != tc.wantSite {
				t.Fatalf("%q: got target site %q, want %q", p, c.TargetSite, tc.wantSite)
			}
		}
	}

	// matchSiteInText must prefer the earliest site mention, not alphabetical length tie-break.
	if s, ok := matchSiteInText("check github before chatgpt"); !ok || s.URL != "https://github.com/" {
		t.Fatalf("expected github before chatgpt, got ok=%t site=%#v", ok, s)
	}
	if s, ok := matchSiteInText("check netflix then chatgpt"); !ok || s.URL != "https://www.netflix.com/" {
		t.Fatalf("expected netflix before chatgpt, got ok=%t site=%#v", ok, s)
	}

	// Desktop task with ChatGPT in OpenWindows handoff must never classify as chatgpt.com.
	desktop := "Check my PC's CPU, RAM, and free disk space, then open Notepad and write a quick system health report" + handoff
	dc := classifyTask(desktop, defaultVisualAIConfig())
	if dc.TargetSite == "https://chatgpt.com/" {
		t.Fatalf("desktop task hijacked to chatgpt.com: %+v", dc)
	}
}
