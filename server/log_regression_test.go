package main

import (
	"strings"
	"testing"
)

const shoppingGoal = "Go to Amazon, search for wireless mechanical keyboards under 5000 rupees, and tell me the top 3 options with their prices and ratings."

func TestLoggedSearchRoutes(t *testing.T) {
	for _, tc := range []struct{ goal, target string }{
		{shoppingGoal, "https://www.amazon.in/s?k=wireless+mechanical+keyboards"},
		{"Open GitHub, search for browser automation repositories in Go, open the top result, and tell me its star count and what it does.", "https://github.com/search?q=browser+automation+language%3AGo"},
	} {
		c := classifyTask(tc.goal, defaultVisualAIConfig())
		if got := initialBrowserURL(c, tc.goal); got != tc.target {
			t.Errorf("got %q for query %q", got, c.SearchQuery)
		}
		if got := initialBrowserURL(c, "Do not search"); got != c.TargetSite {
			t.Errorf("restricted search %s", got)
		}
	}
	c := classifyTask("On Netflix, search for Breaking Bad, open it, and start playing it.\n[Local handoff: Foreground: ExperienceAI | OpenWindows: chrome(\"ChatGPT\")]", defaultVisualAIConfig())
	if !c.WantsPlay || c.SearchQuery != "Breaking Bad" {
		t.Fatalf("unrecognized playback %+v", c)
	}
}

func TestLoggedShoppingEvidence(t *testing.T) {
	w := newBrowserWorldState("dev", "shopping", shoppingGoal)
	m := w.Research
	w.Memory.RequiredDeliverables = []string{"prices"}
	product := func(name, price, rating string) browserStructuredItem {
		return browserStructuredItem{Kind: "product", Title: name, Value: price, Attrs: map[string]string{"price": price, "rating": rating}}
	}
	w.StructuredItems = []browserStructuredItem{product("Samsung Washing Machine", "₹36,990", "4.2"), product("Samsung Laundry", "₹32,990", "4.3"), product("was removed from Shopping Cart", "₹999", "4.7"), product("Wireless mechanical keyboard Expensive", "₹5,000", "4.9")}
	ingest := func(items []browserStructuredItem) {
		m.IngestObservation("https://www.amazon.in/s?k=keyboards", "Amazon", "", items, false)
	}
	ingest(w.StructuredItems)
	if m.DiscoveredCount != 0 || m.BuildGroundedComparisonAnswer() != "" {
		t.Fatal(m.BuildGroundedComparisonAnswer())
	}
	if ok, _, _ := checkDeliverablesSatisfied(w, taskClassification{}); ok {
		t.Fatal("raw price count passed")
	}
	if validateBrowserFinish(taskClassification{}, shoppingGoal, w, "prices", "done") == "" {
		t.Fatal("empty evidence passed")
	}
	valid := []browserStructuredItem{product("Acme Wireless Mechanical Keyboard", "₹4,999", "4.2"), product("Delta Mechanical Wireless Keyboard", "₹3,299", "4.3"), product("Alpha Wireless Mechanical Keyboard", "₹2,499", "")}
	ingest(valid)
	for _, c := range m.Candidates {
		c.Investigated = true
	}
	if ok, _ := m.HasSufficientEvidence(); ok || !strings.Contains(m.BuildGroundedComparisonAnswer(), "Partial") {
		t.Fatal(m.BuildGroundedComparisonAnswer())
	}
	valid[2].Attrs["rating"] = "4.6"
	ingest(valid)
	if ok, why := m.HasSufficientEvidence(); !ok {
		t.Fatalf("%s %s", why, m.BuildGroundedComparisonAnswer())
	}
}

func TestLoggedWrongDestination(t *testing.T) {
	goal := "Open GitHub, search for browser automation repositories in Go, open the top result, and tell me its star count and what it does."
	w := newBrowserWorldState("dev", "repository", goal)
	w.URL = "https://github.com/search?q=browser"
	w.StructuredItems = []browserStructuredItem{{Kind: "repo", Title: "one", Value: "100 stars"}, {Kind: "repo", Title: "two", Value: "200 stars"}}
	if ok, _, _ := checkDeliverablesSatisfied(w, taskClassification{}); ok || validateBrowserFinish(taskClassification{}, goal, w, "stars", "done") == "" {
		t.Fatal("accepted results list instead of repository")
	}
	w.Title = "Mindhunter - Netflix"
	w.URL = "https://www.netflix.com/watch/123"
	w.LastPlayback = &browserPlayback{Playing: true, Advancing: true}
	c := taskClassification{WantsPlay: true, SearchQuery: "Breaking Bad"}
	w.SearchDone = true
	if validateBrowserFinish(c, "play Breaking Bad", w, "advancing", "done") == "" {
		t.Fatal("accepted wrong playback")
	}
	w.Title = "Breaking Bad - Netflix"
	if reason := validateBrowserFinish(c, "play Breaking Bad", w, "advancing", "done"); reason != "" {
		t.Fatal(reason)
	}
	q, n := splitINRLimit(extractSearchQuery("search for keyboards under ₹5,000, and list three options"))
	if n != 5000 || q != "keyboards" {
		t.Fatalf("query %q limit %d", q, n)
	}
}
