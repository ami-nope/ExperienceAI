package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"os"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
)

// contextScoringWeights controls deterministic BM25 + structural relevance ranking.
type contextScoringWeights struct {
	BM25Weight           float64
	ExactPhraseBonus     float64
	IdentifierBonus      float64
	NumericUnitBonus     float64
	MainRegionBonus      float64
	DialogRegionBonus    float64
	AsidePenalty         float64
	ChromePenalty        float64
	MissingFieldBonus    float64
	InteractiveBonus     float64
	ExploredPenalty      float64
	BoilerplatePenalty   float64
	NegativeCategoryPen  float64
	PositionDecayPerItem float64
}

func defaultContextScoringWeights() contextScoringWeights {
	return contextScoringWeights{
		BM25Weight:           2.6,
		ExactPhraseBonus:     4.5,
		IdentifierBonus:      5.5,
		NumericUnitBonus:     1.2,
		MainRegionBonus:      2.0,
		DialogRegionBonus:    5.0,
		AsidePenalty:         -1.8,
		ChromePenalty:        -3.2,
		MissingFieldBonus:    2.2,
		InteractiveBonus:     0.8,
		ExploredPenalty:      -2.0,
		BoilerplatePenalty:   -4.0,
		NegativeCategoryPen:  -6.5,
		PositionDecayPerItem: 0.04,
	}
}

type contextBudgetConfig struct {
	SimpleTokens   int
	RoutineTokens  int
	ResearchTokens int
	DetailTokens   int
}

func loadContextBudgetConfig() contextBudgetConfig {
	parseBounded := func(envKey string, fallback, lo, hi int) int {
		raw := strings.TrimSpace(os.Getenv(envKey))
		if raw == "" {
			return fallback
		}
		v, err := strconv.Atoi(raw)
		if err != nil {
			return fallback
		}
		if v < lo {
			return lo
		}
		if v > hi {
			return hi
		}
		return v
	}
	return contextBudgetConfig{
		SimpleTokens:   200,
		RoutineTokens:  parseBounded("BROWSER_CTX_ROUTINE_TOKENS", 450, 250, 2000),
		ResearchTokens: parseBounded("BROWSER_CTX_RESEARCH_TOKENS", 950, 450, 3200),
		DetailTokens:   parseBounded("BROWSER_CTX_DETAIL_TOKENS", 1500, 800, 4000),
	}
}

type taskIntent struct {
	RawObjective        string   `json:"raw_objective"`
	Keywords            []string `json:"keywords,omitempty"`
	ExactPhrases        []string `json:"exact_phrases,omitempty"`
	Identifiers         []string `json:"identifiers,omitempty"`
	RequiredCount       int      `json:"required_count,omitempty"`
	RequestedAttributes []string `json:"requested_attributes,omitempty"`
	IsComparison        bool     `json:"is_comparison,omitempty"`
	IsResearch          bool     `json:"is_research,omitempty"`
	IsFormTask          bool     `json:"is_form_task,omitempty"`
	WantsAccountOrCart  bool     `json:"wants_account_or_cart,omitempty"`
	CategoryInclude     []string `json:"category_include,omitempty"`
	CategoryExclude     []string `json:"category_exclude,omitempty"`
}

var (
	ctxTechIdentRe = regexp.MustCompile(`(?i)\b(?:(?:RTX|GTX|RX|Radeon|Ryzen|Core|Pixel|iPhone|Galaxy|PS|Xbox)\s*\d[\w-]*|i[3579]-\d[\w-]*|\d{1,3}\s*(?:GB|TB|MB|GHz|MHz|W)\b(?:\s*(?:GDDR\dX?|DDR\d|SSD|NVMe))?|USB-?[AC0-9.]+|Wi-?Fi\s*\d[A-Za-z]?|PCIe?\s*\d\.\d|HDMI\s*\d\.\d[a-z]?|DisplayPort\s*\d\.\d[a-z]?|DDR\d(?:-\d+)?)\b`)
	ctxQuotedRe    = regexp.MustCompile(`"([^"]{2,64})"|'([^']{2,64})'`)
	ctxWordTokRe   = regexp.MustCompile(`[a-z0-9][a-z0-9._+-]*`)
	ctxNumUnitRe   = regexp.MustCompile(`(?i)(?:₹|rs\.?|\$|€|£)\s?\d[\d,]*(?:\.\d{1,2})?|\b\d+(?:\.\d+)?\s*(?:gb|tb|mb|mhz|ghz|w|watts?|stars?|fans?|followers?|following|%|bit)\b`)
	ctxPriceRe     = regexp.MustCompile(`(?i)(?:₹|rs\.?|\$|€|£)\s?\d[\d,]*(?:\.\d{1,2})?`)
	ctxMemoryRe    = regexp.MustCompile(`(?i)\b(\d{1,2}\s*GB\s*(?:GDDR\dX?|HBM\d?|DDR\d)?)\b`)
	ctxCoolingRe   = regexp.MustCompile(`(?i)\b((?:triple|dual|single|quad|2x?|3x?|two|three|one)[-\s]*(?:fan|axial(?:\s*-?\s*tech)?(?:\s*fan)?|torx(?:\s*fan)?)|windforce\s*\d*[xX]?\s*(?:cooling|fan)|liquid\s*cool(?:ed|er|ing)|aio\s*cool(?:ed|er)|blower\s*cool(?:ed|er)|vapor\s*chamber)\b`)
	ctxSpecRe      = regexp.MustCompile(`(?i)\b((?:PCIe?\s*\d\.\d|DisplayPort\s*\d\.\d[a-z]?|HDMI\s*\d\.\d[a-z]?|\d{3,4}\s*MHz|\d{2,3}\s*W\b|128[-\s]*bit|192[-\s]*bit|256[-\s]*bit|CUDA\s*Cores?\s*[:\-]?\s*\d{3,5}|DLSS\s*\d(?:\.\d)?))\b`)
	ctxRatingRe    = regexp.MustCompile(`(?i)\b([1-5](?:\.\d)?)\s*(?:out of 5|\/\s*5|stars?\b)`)
	ctxStarsRe     = regexp.MustCompile(`(?i)\b(\d[\d.,]*\s*[kKmM]?)\s*(?:stars?|★)`)
	ctxCountWordRe = regexp.MustCompile(`(?i)\b(?:compare|list|find|show|top|best|pick|select|get|report)\s+(?:the\s+)?(two|three|four|five|six|[2-9])\b|\b(two|three|four|five|six|[2-9])\s+(?:popular\s+|top\s+|best\s+|different\s+)?(?:products?|items?|cards?|gpus?|options?|repositories|repos|articles?|laptops?|results?|phones?|monitors?)\b`)
	ctxStopwords   = map[string]bool{
		"a": true, "an": true, "the": true, "and": true, "or": true, "for": true, "of": true, "to": true,
		"in": true, "on": true, "at": true, "by": true, "with": true, "from": true, "is": true, "are": true,
		"was": true, "were": true, "be": true, "been": true, "it": true, "its": true, "this": true, "that": true,
		"these": true, "those": true, "me": true, "my": true, "your": true, "their": true, "them": true,
		"what": true, "which": true, "who": true, "how": true, "can": true, "could": true, "please": true,
		"search": true, "find": true, "open": true, "go": true, "check": true, "tell": true, "give": true,
		"show": true, "get": true, "look": true, "report": true, "about": true, "into": true, "also": true,
		"then": true, "some": true, "any": true, "all": true, "page": true, "site": true, "website": true,
	}
	ctxChromeBoilerplateRe = regexp.MustCompile(`(?i)\b(?:sign\s*in|log\s*in|create\s*account|returns?\s*&\s*orders?|shopping\s*cart|add\s*to\s*cart|cart\s*\d*|your\s*account|account\s*&\s*lists|deliver(?:ing)?\s*to|select\s*your\s*address|keyboard\s*shortcuts?|shift\s*\+\s*alt|skip\s*to\s*main|cookie\s*settings?|privacy\s*policy|terms\s*(?:of\s*use|&\s*conditions)|conditions\s*of\s*use|back\s*to\s*top|sell\s*on|become\s*an\s*affiliate|gift\s*cards?|customer\s*service|help\s*center|all\s*departments)\b`)
	ctxTrackingQueryParams = map[string]bool{
		"ref": true, "ref_": true, "qid": true, "sr": true, "sprefix": true, "dib": true, "dib_tag": true,
		"crid": true, "fbclid": true, "gclid": true, "mc_cid": true, "mc_eid": true, "tag": true,
		"linkcode": true, "camp": true, "creative": true, "creativeasin": true, "th": true, "psc": true, "spm": true,
	}
	ctxWordToNum = map[string]int{
		"two": 2, "three": 3, "four": 4, "five": 5, "six": 6,
	}
)

func canonicalizeURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || !safeHTTPURL(trimmed) {
		return ""
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	path := u.Path
	if idx := strings.Index(strings.ToLower(path), "/ref="); idx >= 0 {
		path = path[:idx]
	}
	q := url.Values{}
	for k, vals := range u.Query() {
		lk := strings.ToLower(k)
		if strings.HasPrefix(lk, "utm_") || strings.HasPrefix(lk, "pf_rd_") || strings.HasPrefix(lk, "pd_rd_") || ctxTrackingQueryParams[lk] {
			continue
		}
		if containsCredentialKeyword(k) {
			continue
		}
		for _, v := range vals {
			if len(v) <= 120 && !containsCredentialKeyword(v) {
				q.Add(k, v)
			}
		}
	}
	u.Path = strings.TrimRight(path, "/")
	if u.Path == "" {
		u.Path = "/"
	}
	u.RawQuery = q.Encode()
	u.Fragment = ""
	return u.String()
}

// tokenizePreservingIdentifiers keeps multi-word technical identifiers intact
// (e.g. "RTX 4060" -> "rtx_4060", "i7-13650HX" -> "i7-13650hx", "Wi-Fi 6" -> "wi-fi_6").
func tokenizePreservingIdentifiers(text string) []string {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	protected := ctxTechIdentRe.ReplaceAllStringFunc(text, func(m string) string {
		s := strings.ToLower(strings.TrimSpace(m))
		s = strings.Join(strings.Fields(s), "_")
		return " " + s + " "
	})
	rawToks := ctxWordTokRe.FindAllString(strings.ToLower(protected), -1)
	out := make([]string, 0, len(rawToks))
	for _, t := range rawToks {
		if len(t) < 2 || ctxStopwords[t] {
			continue
		}
		out = append(out, t)
	}
	return out
}

func parseTaskIntent(objective string) taskIntent {
	intent := taskIntent{RawObjective: strings.TrimSpace(objective)}
	lower := strings.ToLower(objective)

	seenIdent := make(map[string]bool)
	seenPhrase := make(map[string]bool)
	addIdent := func(raw string) {
		s := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
		if s == "" || containsCredentialKeyword(s) {
			return
		}
		k := strings.ToLower(s)
		if !seenIdent[k] {
			seenIdent[k] = true
			intent.Identifiers = append(intent.Identifiers, s)
		}
	}
	addPhrase := func(raw string) {
		s := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
		if len(s) < 3 || containsCredentialKeyword(s) {
			return
		}
		k := strings.ToLower(s)
		if !seenPhrase[k] {
			seenPhrase[k] = true
			intent.ExactPhrases = append(intent.ExactPhrases, s)
		}
	}

	for _, m := range ctxQuotedRe.FindAllStringSubmatch(objective, -1) {
		if m[1] != "" {
			addPhrase(m[1])
		} else if m[2] != "" {
			addPhrase(m[2])
		}
	}
	for _, m := range ctxTechIdentRe.FindAllString(objective, -1) {
		addIdent(m)
		if strings.Contains(m, " ") {
			addPhrase(m)
		}
	}

	seenKW := make(map[string]bool)
	for _, tok := range tokenizePreservingIdentifiers(objective) {
		if !seenKW[tok] {
			seenKW[tok] = true
			intent.Keywords = append(intent.Keywords, tok)
		}
	}

	// Required quantity parsing (e.g. "compare three products", "top 5 repos").
	for _, m := range ctxCountWordRe.FindAllStringSubmatch(lower, -1) {
		raw := firstNonEmpty(m[1], m[2])
		if n, ok := ctxWordToNum[raw]; ok {
			intent.RequiredCount = n
			break
		}
		if n, err := strconv.Atoi(raw); err == nil && n >= 2 && n <= 10 {
			intent.RequiredCount = n
			break
		}
	}

	// Requested attribute detection.
	attrDefs := []struct {
		key string
		re  string
	}{
		{"price", `\b(?:prices?|cost|cheapest|budget|inr|₹|\$)\b`},
		{"specifications", `\b(?:specs?|specifications?|details?|features?|vram|clock|interface|tdp|wattage)\b`},
		{"cooling", `\b(?:coolers?|cooling|fan(?:s)?|thermal|heatsink|dual[-\s]?fan|triple[-\s]?fan)\b`},
		{"memory", `\b(?:vram|memory|gddr\d|ram)\b`},
		{"rating", `\b(?:ratings?|reviews?)\b`},
		{"stars", `\bstars?\b`},
		{"summary", `\b(?:summary|summarize|overview|key points|takeaways)\b`},
		{"author", `\b(?:author|writer|publisher|byline)\b`},
		{"date", `\b(?:date|published|release\s*date|updated)\b`},
	}
	for _, ad := range attrDefs {
		if regexp.MustCompile(ad.re).MatchString(lower) {
			intent.RequestedAttributes = append(intent.RequestedAttributes, ad.key)
		}
	}

	intent.IsComparison = regexp.MustCompile(`\b(?:compare|comparison|versus|vs\.?|difference\s+between)\b`).MatchString(lower)
	intent.IsResearch = intent.IsComparison || intent.RequiredCount >= 2 ||
		regexp.MustCompile(`\b(?:research|popular|top\s+\d+|best|list\s+\w+\s+(?:products?|repos|repositories|articles?)|summarize)\b`).MatchString(lower)
	intent.IsFormTask = regexp.MustCompile(`\b(?:form|fill|submit|apply|register|sign\s*up|contact\s*us|validation|input\s*fields?)\b`).MatchString(lower)
	intent.WantsAccountOrCart = regexp.MustCompile(`\b(?:account|cart|basket|checkout|order(?:s)?|wishlist|profile|settings|sign\s*in|log\s*in|address|returns?|saved\s*items?)\b`).MatchString(lower)

	// Generic category disambiguation: desktop GPU requests should deprioritize laptops/accessories unless asked.
	if regexp.MustCompile(`\b(?:graphics?\s+cards?|gpu(?:s)?|video\s+cards?)\b`).MatchString(lower) {
		intent.CategoryInclude = append(intent.CategoryInclude, "graphics card", "gpu", "gddr", "pcie", "dual fan", "triple fan", "windforce", "twin edge")
		if !regexp.MustCompile(`\b(?:laptop|notebook|gaming\s+pc|prebuilt|desktop\s+pc|system)\b`).MatchString(lower) {
			intent.CategoryExclude = append(intent.CategoryExclude, "laptop", "notebook", "gaming laptop", "prebuilt", "all-in-one", "mini pc")
		}
		if !regexp.MustCompile(`\b(?:cable|adapter|riser|bracket|mount|holder|sticker|cover|pad|paste)\b`).MatchString(lower) {
			intent.CategoryExclude = append(intent.CategoryExclude, "riser cable", "support bracket", "gpu holder", "extension cable", "thermal pad", "sticker")
		}
	}
	if intent.IsComparison && intent.RequiredCount == 0 {
		intent.RequiredCount = 2
	}
	return intent
}

func isNegativeCategoryMatch(text string, intent taskIntent) string {
	if len(intent.CategoryExclude) == 0 {
		return ""
	}
	lower := strings.ToLower(text)
	for _, ex := range intent.CategoryExclude {
		if strings.Contains(lower, ex) {
			return "excluded_category:" + ex
		}
	}
	return ""
}

// bm25Corpus computes lightweight BM25 IDF weights over a small set of page elements.
type bm25Corpus struct {
	docs   [][]string
	avgLen float64
	idf    map[string]float64
}

func newBM25Corpus(rawTexts []string) *bm25Corpus {
	docs := make([][]string, len(rawTexts))
	df := make(map[string]int)
	totalLen := 0
	for i, txt := range rawTexts {
		toks := tokenizePreservingIdentifiers(txt)
		docs[i] = toks
		totalLen += len(toks)
		seen := make(map[string]bool, len(toks))
		for _, t := range toks {
			if !seen[t] {
				seen[t] = true
				df[t]++
			}
		}
	}
	avgLen := 1.0
	if len(docs) > 0 && totalLen > 0 {
		avgLen = float64(totalLen) / float64(len(docs))
	}
	idf := make(map[string]float64, len(df))
	n := float64(len(docs))
	for term, freq := range df {
		idf[term] = math.Log(1.0 + (n-float64(freq)+0.5)/(float64(freq)+0.5))
	}
	return &bm25Corpus{docs: docs, avgLen: avgLen, idf: idf}
}

func (c *bm25Corpus) score(docIdx int, queryTerms []string) float64 {
	if docIdx < 0 || docIdx >= len(c.docs) || len(queryTerms) == 0 {
		return 0
	}
	const k1 = 1.2
	const b = 0.75
	doc := c.docs[docIdx]
	dl := float64(len(doc))
	if dl == 0 {
		return 0
	}
	tf := make(map[string]int, len(doc))
	for _, t := range doc {
		tf[t]++
	}
	var sum float64
	for _, qt := range queryTerms {
		f := float64(tf[qt])
		if f == 0 {
			continue
		}
		idf := c.idf[qt]
		if idf <= 0 {
			idf = 0.5
		}
		denom := f + k1*(1.0-b+b*(dl/c.avgLen))
		sum += idf * (f * (k1 + 1.0)) / denom
	}
	return sum
}

type rankedRecord struct {
	Item             browserStructuredItem
	Score            float64
	DistractorReason string
	AlreadyExplored  bool
}

type rankedControl struct {
	Control         browserElementData
	Score           float64
	MustKeep        bool
	AlreadyExplored bool
}

func rankBrowserRecords(items []browserStructuredItem, intent taskIntent, visitedURLs map[string]bool, missingFields []string, weights contextScoringWeights) []rankedRecord {
	if len(items) == 0 {
		return nil
	}
	texts := make([]string, len(items))
	for i, it := range items {
		var sb strings.Builder
		sb.WriteString(it.Title)
		sb.WriteByte(' ')
		sb.WriteString(it.Value)
		sb.WriteByte(' ')
		sb.WriteString(it.Meta)
		for k, v := range it.Attrs {
			sb.WriteByte(' ')
			sb.WriteString(k)
			sb.WriteByte(' ')
			sb.WriteString(v)
		}
		texts[i] = sb.String()
	}
	corpus := newBM25Corpus(texts)
	out := make([]rankedRecord, 0, len(items))
	for i, it := range items {
		lower := strings.ToLower(texts[i])
		score := weights.BM25Weight * corpus.score(i, intent.Keywords)
		for _, ph := range intent.ExactPhrases {
			if strings.Contains(lower, strings.ToLower(ph)) {
				score += weights.ExactPhraseBonus
			}
		}
		for _, id := range intent.Identifiers {
			if strings.Contains(lower, strings.ToLower(id)) {
				score += weights.IdentifierBonus
			}
		}
		if ctxNumUnitRe.MatchString(texts[i]) {
			score += weights.NumericUnitBonus
		}
		if it.Region == "main" || it.Region == "" {
			score += weights.MainRegionBonus
		} else if it.Region == "dialog" {
			score += weights.DialogRegionBonus
		} else if it.Region == "aside" {
			score += weights.AsidePenalty
		} else if it.Region == "chrome" && !intent.WantsAccountOrCart {
			score += weights.ChromePenalty
		}
		for _, inc := range intent.CategoryInclude {
			if strings.Contains(lower, inc) {
				score += 0.9
			}
		}
		for _, mf := range missingFields {
			if mf == "price" && (it.Attrs["price"] != "" || ctxPriceRe.MatchString(texts[i])) {
				score += weights.MissingFieldBonus
			} else if mf == "cooling" && (it.Attrs["cooling"] != "" || ctxCoolingRe.MatchString(texts[i])) {
				score += weights.MissingFieldBonus
			} else if mf == "specifications" && (it.Attrs["specs"] != "" || ctxSpecRe.MatchString(texts[i])) {
				score += weights.MissingFieldBonus
			} else if mf == "memory" && (it.Attrs["memory"] != "" || ctxMemoryRe.MatchString(texts[i])) {
				score += weights.MissingFieldBonus
			}
		}
		if it.ActionID != "" || it.URL != "" {
			score += weights.InteractiveBonus
		}
		distractor := isNegativeCategoryMatch(it.Title+" "+it.Meta, intent)
		if distractor != "" {
			score += weights.NegativeCategoryPen
		}
		if !intent.WantsAccountOrCart && ctxChromeBoilerplateRe.MatchString(it.Title) {
			score += weights.BoilerplatePenalty
		}
		explored := false
		if canon := canonicalizeURL(it.URL); canon != "" && visitedURLs[canon] {
			explored = true
			score += weights.ExploredPenalty
		}
		score -= float64(i) * weights.PositionDecayPerItem
		out = append(out, rankedRecord{
			Item:             it,
			Score:            score,
			DistractorReason: distractor,
			AlreadyExplored:  explored,
		})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}

func isPaginationLabel(name string) bool {
	return regexp.MustCompile(`(?i)^(?:next|previous|prev|load more|show more|more results|page \d+)$`).MatchString(strings.TrimSpace(name))
}

func rankBrowserControls(controls []browserElementData, intent taskIntent, exploredControls map[string]int, visitedURLs map[string]bool, weights contextScoringWeights) []rankedControl {
	return rankBrowserControlsWithFocus(controls, intent, exploredControls, visitedURLs, weights, false, "")
}

func rankBrowserControlsWithFocus(controls []browserElementData, intent taskIntent, exploredControls map[string]int, visitedURLs map[string]bool, weights contextScoringWeights, profileDone bool, activeFocus string) []rankedControl {
	if len(controls) == 0 {
		return nil
	}
	texts := make([]string, len(controls))
	for i, c := range controls {
		texts[i] = strings.Join([]string{c.Name, c.Role, c.Group, c.Description, c.Landmark}, " ")
	}
	focusLower := strings.ToLower(strings.TrimSpace(activeFocus))
	corpus := newBM25Corpus(texts)
	out := make([]rankedControl, 0, len(controls))
	for i, c := range controls {
		lower := strings.ToLower(texts[i])
		lowerName := strings.ToLower(c.Name)
		isProfileCorner := c.Kind == "profile" || ((c.Region == "chrome" || c.Landmark == "navigation" || c.Landmark == "banner") && regexp.MustCompile(`(?i)\b(profile|account|switch profile|manage profile)\b`).MatchString(c.Name))
		mustKeep := c.Layer == "dialog" || c.Region == "dialog" ||
			c.Kind == "search_input" || c.Kind == "search_trigger" ||
			(c.Kind == "profile" && !profileDone) || isPaginationLabel(c.Name)
		if intent.IsFormTask && (c.Role == "textbox" || c.Role == "combobox" || c.Role == "checkbox" || c.Role == "radio" || c.Role == "button" && c.Landmark == "form") {
			mustKeep = true
		}
		if intent.WantsAccountOrCart && regexp.MustCompile(`(?i)\b(?:account|cart|basket|orders?|sign\s*in|log\s*in|profile)\b`).MatchString(lower) {
			mustKeep = true
		}
		score := weights.BM25Weight * corpus.score(i, intent.Keywords)
		if mustKeep {
			score += weights.DialogRegionBonus
		}
		if profileDone && isProfileCorner && !intent.WantsAccountOrCart {
			score -= 4.5
		}
		if focusLower != "" && c.Region != "chrome" {
			if lowerName == focusLower {
				score += 10.0
			} else if strings.Contains(lowerName, focusLower) {
				score += 8.0
			}
		}
		for _, ph := range intent.ExactPhrases {
			if strings.Contains(lower, strings.ToLower(ph)) {
				score += weights.ExactPhraseBonus
			}
		}
		for _, id := range intent.Identifiers {
			if strings.Contains(lower, strings.ToLower(id)) {
				score += weights.IdentifierBonus
			}
		}
		if c.Region == "main" || c.Landmark == "main" {
			score += weights.MainRegionBonus
		} else if c.Region == "aside" || c.Landmark == "complementary" {
			score += weights.AsidePenalty
		} else if (c.Region == "chrome" || c.Landmark == "navigation" || c.Landmark == "banner" || c.Landmark == "contentinfo") && !mustKeep {
			score += weights.ChromePenalty
		}
		if !intent.WantsAccountOrCart && !mustKeep && ctxChromeBoilerplateRe.MatchString(c.Name) {
			score += weights.BoilerplatePenalty
		}
		if c.Kind == "search_input" && c.SearchScope == "global" {
			score += 3.0
		} else if c.SearchScope == "local_filter" && !strings.Contains(strings.ToLower(intent.RawObjective), "filter") {
			score -= 2.0
		}
		if distractor := isNegativeCategoryMatch(c.Name, intent); distractor != "" && !mustKeep {
			score += weights.NegativeCategoryPen
		}
		explored := false
		if exploredControls[c.AutomationID] > 0 || (c.Link != "" && visitedURLs[canonicalizeURL(c.Link)]) {
			explored = true
			score += weights.ExploredPenalty
		}
		score -= float64(i) * weights.PositionDecayPerItem
		out = append(out, rankedControl{
			Control:         c,
			Score:           score,
			MustKeep:        mustKeep,
			AlreadyExplored: explored,
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].MustKeep != out[j].MustKeep {
			return out[i].MustKeep
		}
		return out[i].Score > out[j].Score
	})
	return out
}

// selectControlsWithBroadening keeps high-signal controls first and progressively
// relaxes the score threshold if too few candidates survive on unfamiliar pages.
func selectControlsWithBroadening(ranked []rankedControl, minKeep, maxKeep int) []rankedControl {
	if len(ranked) <= minKeep {
		return ranked
	}
	thresholds := []float64{2.5, 0.8, -0.5, -100.0}
	for _, th := range thresholds {
		var kept []rankedControl
		for _, rc := range ranked {
			if rc.MustKeep || rc.Score >= th {
				kept = append(kept, rc)
				if len(kept) >= maxKeep {
					return kept
				}
			}
		}
		if len(kept) >= minKeep || th <= -100.0 {
			return kept
		}
	}
	if len(ranked) > maxKeep {
		return ranked[:maxKeep]
	}
	return ranked
}

type attributedFact struct {
	Value  string `json:"value"`
	Source string `json:"source,omitempty"`
}

type candidateHint struct {
	ID    string   `json:"id"`
	Title string   `json:"title"`
	URL   string   `json:"url"`
	Needs []string `json:"needs,omitempty"`
}

type researchCandidate struct {
	ID               string                      `json:"id"`
	Title            string                      `json:"title"`
	URL              string                      `json:"url,omitempty"`
	Kind             string                      `json:"kind,omitempty"`
	Score            float64                     `json:"score"`
	Relevant         bool                        `json:"relevant"`
	DistractorReason string                      `json:"distractor_reason,omitempty"`
	Investigated     bool                        `json:"investigated"`
	Facts            map[string]string           `json:"facts,omitempty"`
	Conflicts        map[string][]attributedFact `json:"conflicts,omitempty"`
	Sources          []string                    `json:"sources,omitempty"`
	MissingFields    []string                    `json:"missing_fields,omitempty"`
}

// researchTaskMemory preserves verified, deduplicated evidence independently of
// volatile page observations, tracking progress toward multi-item comparison and research tasks.
type researchTaskMemory struct {
	productTerms      []string
	maxINR            int
	Intent            taskIntent
	RequiredCount     int
	RequiredFields    []string
	Candidates        map[string]*researchCandidate
	CandidateOrder    []string
	VisitedURLs       map[string]bool
	ExploredControls  map[string]int
	FailedExtractors  map[string]int
	NextCandidates    []candidateHint
	DiscoveredCount   int
	InvestigatedCount int
	CompletedCount    int
	weights           contextScoringWeights
}

func newResearchTaskMemory(objective string) *researchTaskMemory {
	intent := parseTaskIntent(objective)
	reqFields := make([]string, 0, 4)
	seen := make(map[string]bool)
	addField := func(f string) {
		if !seen[f] {
			seen[f] = true
			reqFields = append(reqFields, f)
		}
	}
	for _, a := range intent.RequestedAttributes {
		switch a {
		case "price", "specifications", "cooling", "memory", "rating", "stars", "summary":
			addField(a)
		}
	}
	if intent.IsComparison && len(reqFields) == 0 {
		addField("price")
		addField("specifications")
	}
	var terms []string
	var limit int
	if intent.RequiredCount >= 2 && containsStr(reqFields, "price") {
		var query string
		query, limit = splitINRLimit(extractSearchQuery(objective))
		if limit > 0 || strings.Contains(strings.ToLower(objective), "amazon") {
			terms = productWords(query)
		}
	}
	return &researchTaskMemory{
		productTerms: terms, maxINR: limit,
		Intent:           intent,
		RequiredCount:    intent.RequiredCount,
		RequiredFields:   reqFields,
		Candidates:       make(map[string]*researchCandidate),
		VisitedURLs:      make(map[string]bool),
		ExploredControls: make(map[string]int),
		FailedExtractors: make(map[string]int),
		weights:          defaultContextScoringWeights(),
	}
}

func (m *researchTaskMemory) Clear() {
	if m == nil {
		return
	}
	m.Candidates = nil
	m.CandidateOrder = nil
	m.VisitedURLs = nil
	m.ExploredControls = nil
	m.FailedExtractors = nil
	m.NextCandidates = nil
}

func (m *researchTaskMemory) candidateKey(title, rawURL string) string {
	if c := canonicalizeURL(rawURL); c != "" {
		return c
	}
	return "title:" + strings.ToLower(strings.TrimSpace(truncateUTF8(title, 80)))
}

func (m *researchTaskMemory) findExistingCandidate(title, canonURL string) *researchCandidate {
	if canonURL != "" {
		if c, ok := m.Candidates[canonURL]; ok {
			return c
		}
		// Also match detail pages whose path shares Amazon ASIN or repo slug.
		for _, c := range m.Candidates {
			if c.URL != "" && sharesResourceID(c.URL, canonURL) {
				return c
			}
		}
	}
	lowTitle := strings.ToLower(strings.TrimSpace(title))
	if len(lowTitle) >= 12 {
		for _, c := range m.Candidates {
			ct := strings.ToLower(c.Title)
			if len(m.productTerms) > 0 && (ct != lowTitle || (canonURL != "" && c.URL != "")) {
				continue
			}
			if ct == lowTitle || (len(ct) >= 16 && (strings.Contains(ct, lowTitle[:min(24, len(lowTitle))]) || strings.Contains(lowTitle, ct[:min(24, len(ct))]))) {
				return c
			}
		}
	}
	return nil
}

var asinRe = regexp.MustCompile(`(?i)/dp/([a-z0-9]{10})\b`)

func sharesResourceID(u1, u2 string) bool {
	m1 := asinRe.FindStringSubmatch(u1)
	m2 := asinRe.FindStringSubmatch(u2)
	if len(m1) == 2 && len(m2) == 2 && strings.EqualFold(m1[1], m2[1]) {
		return true
	}
	return false
}

func (c *researchCandidate) setFact(key, val, source string) {
	v := sanitizeUntrustedBrowserText(val, 140)
	if key == "" || v == "" {
		return
	}
	if c.Facts == nil {
		c.Facts = make(map[string]string)
	}
	if prev, exists := c.Facts[key]; exists {
		if strings.EqualFold(prev, v) {
			return
		}
		// Preserve conflicting facts with source attribution instead of silently overwriting.
		if c.Conflicts == nil {
			c.Conflicts = make(map[string][]attributedFact)
		}
		if len(c.Conflicts[key]) == 0 {
			src := ""
			if len(c.Sources) > 0 {
				src = c.Sources[0]
			}
			c.Conflicts[key] = append(c.Conflicts[key], attributedFact{Value: prev, Source: src})
		}
		c.Conflicts[key] = append(c.Conflicts[key], attributedFact{Value: v, Source: source})
		// Prefer richer/longer specification string as primary while keeping conflict record.
		if len(v) > len(prev) && key == "specifications" {
			c.Facts[key] = v
		}
		return
	}
	c.Facts[key] = v
	if source != "" {
		found := false
		for _, s := range c.Sources {
			if s == source {
				found = true
				break
			}
		}
		if !found && len(c.Sources) < 6 {
			c.Sources = append(c.Sources, source)
		}
	}
}

func extractFactsFromText(raw string) map[string]string {
	out := make(map[string]string)
	if strings.TrimSpace(raw) == "" {
		return out
	}
	if m := ctxPriceRe.FindString(raw); m != "" {
		out["price"] = strings.TrimSpace(m)
	}
	if m := ctxMemoryRe.FindString(raw); m != "" {
		out["memory"] = strings.TrimSpace(m)
	}
	if m := ctxCoolingRe.FindString(raw); m != "" {
		out["cooling"] = strings.TrimSpace(m)
	}
	if m := ctxRatingRe.FindStringSubmatch(raw); len(m) >= 2 {
		out["rating"] = m[1] + "/5"
	} else if m := ctxStarsRe.FindStringSubmatch(raw); len(m) >= 2 {
		out["stars"] = strings.TrimSpace(m[1]) + " stars"
	}
	var specs []string
	seen := make(map[string]bool)
	if out["memory"] != "" {
		specs = append(specs, out["memory"])
		seen[strings.ToLower(out["memory"])] = true
	}
	for _, sm := range ctxSpecRe.FindAllString(raw, 8) {
		tok := strings.TrimSpace(sm)
		k := strings.ToLower(tok)
		if !seen[k] {
			seen[k] = true
			specs = append(specs, tok)
		}
	}
	if len(specs) > 0 {
		out["specifications"] = strings.Join(specs, ", ")
	}
	return out
}

func productWords(s string) []string {
	return strings.FieldsFunc(strings.ToLower(s), func(r rune) bool { return !unicode.IsLetter(r) && !unicode.IsDigit(r) })
}

func (m *researchTaskMemory) matchesProduct(title string) bool {
	if len(m.productTerms) == 0 {
		return true
	}
	label := strings.ToLower(title)
	if strings.Contains(label, "removed from") || ctxChromeBoilerplateRe.MatchString(label) {
		return false
	}
	words := productWords(label)
	for _, term := range m.productTerms {
		if !containsStr(words, term) && !containsStr(words, strings.TrimSuffix(term, "s")) {
			return false
		}
	}
	return true
}

var inrPrice = regexp.MustCompile(`(?i)^(?:₹|rs\.?|inr)\s*([0-9][0-9,]*(?:\.\d{1,2})?)$`)

func (m *researchTaskMemory) IngestObservation(pageURL, pageTitle, visibleText string, items []browserStructuredItem, isDetailPage bool) {
	if m == nil {
		return
	}
	canonPage := canonicalizeURL(pageURL)
	if canonPage != "" {
		m.VisitedURLs[canonPage] = true
	}
	// If we're on a detail page (e.g. /dp/<ASIN>), enrich the matching candidate directly from visible text.
	if isDetailPage && canonPage != "" {
		if existing := m.findExistingCandidate(pageTitle, canonPage); existing != nil {
			existing.Investigated = true
			for k, v := range extractFactsFromText(pageTitle + " " + visibleText) {
				existing.setFact(k, v, canonPage)
			}
		}
	}
	ranked := rankBrowserRecords(items, m.Intent, m.VisitedURLs, m.aggregateMissingFields(), m.weights)
	for _, rr := range ranked {
		it := rr.Item
		if it.Title == "" || !m.matchesProduct(it.Title) || it.Kind == "table" || it.Kind == "form" || it.Kind == "pagination" || it.Kind == "meta" {
			continue
		}
		canonURL := canonicalizeURL(it.URL)
		if canonURL == "" && isDetailPage {
			canonURL = canonPage
		}
		cand := m.findExistingCandidate(it.Title, canonURL)
		if cand == nil {
			if len(m.CandidateOrder) >= 36 {
				continue
			}
			key := m.candidateKey(it.Title, canonURL)
			id := it.ID
			if id == "" {
				id = fmt.Sprintf("r%d", len(m.CandidateOrder)+1)
			}
			cand = &researchCandidate{
				ID:               id,
				Title:            sanitizeUntrustedBrowserText(it.Title, 130),
				URL:              canonURL,
				Kind:             it.Kind,
				Score:            rr.Score,
				Relevant:         rr.DistractorReason == "" && rr.Score >= 0.0,
				DistractorReason: rr.DistractorReason,
				Facts:            make(map[string]string),
			}
			m.Candidates[key] = cand
			m.CandidateOrder = append(m.CandidateOrder, key)
		} else {
			if rr.Score > cand.Score {
				cand.Score = rr.Score
			}
			if cand.URL == "" && canonURL != "" {
				cand.URL = canonURL
			}
			if rr.DistractorReason == "" {
				cand.Relevant = true
				cand.DistractorReason = ""
			}
		}
		src := firstNonEmpty(canonURL, canonPage)
		if isDetailPage || (canonPage != "" && canonURL != "" && (canonPage == canonURL || sharesResourceID(canonPage, canonURL))) {
			cand.Investigated = true
		}
		for k, v := range it.Attrs {
			if k == "specs" {
				cand.setFact("specifications", v, src)
			} else {
				cand.setFact(k, v, src)
			}
		}
		if it.Value != "" {
			if it.Kind == "repo" || ctxStarsRe.MatchString(it.Value) {
				cand.setFact("stars", it.Value, src)
			} else if ctxPriceRe.MatchString(it.Value) {
				cand.setFact("price", it.Value, src)
			}
		}
		textBlob := it.Title + " " + it.Meta
		if cand.Investigated && isDetailPage && (len(m.productTerms) == 0 || canonURL == canonPage || sharesResourceID(canonPage, canonURL)) {
			textBlob += " " + visibleText
		}
		for k, v := range extractFactsFromText(textBlob) {
			cand.setFact(k, v, src)
		}
	}
	m.recomputeProgress()
}

func (m *researchTaskMemory) aggregateMissingFields() []string {
	if len(m.RequiredFields) == 0 {
		return nil
	}
	missing := make(map[string]bool)
	for _, key := range m.CandidateOrder {
		c := m.Candidates[key]
		if c == nil || !c.Relevant {
			continue
		}
		for _, f := range m.RequiredFields {
			if strings.TrimSpace(c.Facts[f]) == "" {
				missing[f] = true
			}
		}
	}
	out := make([]string, 0, len(missing))
	for _, f := range m.RequiredFields {
		if missing[f] {
			out = append(out, f)
		}
	}
	return out
}

func (m *researchTaskMemory) recomputeProgress() {
	m.DiscoveredCount = 0
	m.InvestigatedCount = 0
	m.CompletedCount = 0
	m.NextCandidates = nil

	var relevant []*researchCandidate
	for _, key := range m.CandidateOrder {
		c := m.Candidates[key]
		if c == nil || !c.Relevant {
			continue
		}
		if m.maxINR > 0 && c.Facts["price"] != "" {
			match := inrPrice.FindStringSubmatch(c.Facts["price"])
			if match == nil {
				c.Relevant = false
				continue
			}
			price, err := strconv.ParseFloat(strings.ReplaceAll(match[1], ",", ""), 64)
			if err != nil || price <= 0 || price >= float64(m.maxINR) {
				c.Relevant = false
				continue
			}
		}
		m.DiscoveredCount++
		c.MissingFields = nil
		for _, f := range m.RequiredFields {
			if strings.TrimSpace(c.Facts[f]) == "" {
				// Allow memory to partially satisfy specifications when no explicit spec string matched.
				if f == "specifications" && c.Facts["memory"] != "" {
					c.Facts["specifications"] = c.Facts["memory"]
					continue
				}
				c.MissingFields = append(c.MissingFields, f)
			}
		}
		if c.Investigated {
			m.InvestigatedCount++
		}
		if len(m.RequiredFields) > 0 && len(c.MissingFields) == 0 {
			m.CompletedCount++
		} else if len(m.RequiredFields) == 0 && c.Investigated {
			m.CompletedCount++
		}
		relevant = append(relevant, c)
	}
	sort.SliceStable(relevant, func(i, j int) bool { return relevant[i].Score > relevant[j].Score })
	for _, c := range relevant {
		if c.URL != "" && !c.Investigated && (len(c.MissingFields) > 0 || len(m.RequiredFields) == 0) {
			m.NextCandidates = append(m.NextCandidates, candidateHint{
				ID:    c.ID,
				Title: truncateUTF8(c.Title, 64),
				URL:   c.URL,
				Needs: c.MissingFields,
			})
			if len(m.NextCandidates) >= 5 {
				break
			}
		}
	}
}

func (m *researchTaskMemory) TopRelevantCandidates(limit int) []*researchCandidate {
	var out []*researchCandidate
	for _, key := range m.CandidateOrder {
		c := m.Candidates[key]
		if c == nil || !c.Relevant {
			continue
		}
		out = append(out, c)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if len(out[i].MissingFields) != len(out[j].MissingFields) {
			return len(out[i].MissingFields) < len(out[j].MissingFields)
		}
		return out[i].Score > out[j].Score
	})
	if limit > 0 && len(out) > limit {
		return out[:limit]
	}
	return out
}

func (m *researchTaskMemory) HasSufficientEvidence() (bool, string) {
	if m == nil || m.RequiredCount == 0 {
		return true, ""
	}
	top := m.TopRelevantCandidates(m.RequiredCount)
	if len(top) < m.RequiredCount {
		return false, fmt.Sprintf("Only %d of %d relevant items discovered so far.", len(top), m.RequiredCount)
	}
	var missing []string
	for _, c := range top {
		if len(c.MissingFields) > 0 {
			missing = append(missing, fmt.Sprintf("%s missing [%s]", c.ID, strings.Join(c.MissingFields, ",")))
		}
	}
	if len(missing) > 0 {
		return false, "Incomplete required fields on candidates: " + strings.Join(missing, "; ")
	}
	return true, ""
}

func (m *researchTaskMemory) CompactMemorySummary(maxChars int) string {
	if m == nil || (m.DiscoveredCount == 0 && m.RequiredCount == 0) {
		return ""
	}
	var sb strings.Builder
	reqCount := max(m.RequiredCount, 1)
	if m.RequiredCount > 0 || len(m.RequiredFields) > 0 {
		fmt.Fprintf(&sb, "Progress: discovered=%d investigated=%d completed=%d/%d",
			m.DiscoveredCount, m.InvestigatedCount, m.CompletedCount, reqCount)
		if len(m.RequiredFields) > 0 {
			fmt.Fprintf(&sb, " required=[%s]", strings.Join(m.RequiredFields, ","))
		}
		sb.WriteByte('\n')
	}
	top := m.TopRelevantCandidates(max(m.RequiredCount, 4))
	for _, c := range top {
		if sb.Len() >= maxChars-120 {
			break
		}
		var parts []string
		for _, k := range []string{"price", "memory", "cooling", "specifications", "rating", "stars"} {
			if v := c.Facts[k]; v != "" {
				parts = append(parts, k+"="+v)
			}
		}
		status := "seen"
		if c.Investigated {
			status = "inspected"
		}
		line := fmt.Sprintf("- [%s] %s (%s): %s", c.ID, truncateUTF8(c.Title, 72), status, strings.Join(parts, ", "))
		if len(c.MissingFields) > 0 {
			line += fmt.Sprintf(" | missing=[%s]", strings.Join(c.MissingFields, ","))
		}
		if len(c.Conflicts) > 0 {
			var ck []string
			for k := range c.Conflicts {
				ck = append(ck, k)
			}
			sort.Strings(ck)
			line += fmt.Sprintf(" | conflict=[%s]", strings.Join(ck, ","))
		}
		sb.WriteString(line + "\n")
	}
	if len(m.NextCandidates) > 0 && sb.Len() < maxChars-80 {
		sb.WriteString("Unexplored candidates (use investigate_links): ")
		for i, nc := range m.NextCandidates {
			if i >= 3 {
				break
			}
			if i > 0 {
				sb.WriteString(" | ")
			}
			fmt.Fprintf(&sb, "%s=%s", nc.ID, truncateUTF8(nc.URL, 96))
		}
		sb.WriteByte('\n')
	}
	return truncateUTF8(sb.String(), maxChars)
}

func (m *researchTaskMemory) BuildGroundedComparisonAnswer() string {
	if m == nil {
		return ""
	}
	limit := m.RequiredCount
	if limit <= 0 {
		limit = 3
	}
	top := m.TopRelevantCandidates(limit)
	if len(top) == 0 {
		return ""
	}
	var sb strings.Builder
	complete, _ := m.HasSufficientEvidence()
	if complete {
	fmt.Fprintf(&sb, "Comparison of %d verified item(s):\n", len(top))
	} else {
		fmt.Fprintf(&sb, "Partial comparison of %d of %d requested items:\n", len(top), m.RequiredCount)
	}
	var anyMissing []string
	for i, c := range top {
		price := firstNonEmpty(c.Facts["price"], "not listed on observed page")
		specs := firstNonEmpty(c.Facts["specifications"], firstNonEmpty(c.Facts["memory"], "not listed on observed page"))
		cooling := firstNonEmpty(c.Facts["cooling"], "not listed on observed page")
		stars := c.Facts["stars"]
		rating := c.Facts["rating"]
		fmt.Fprintf(&sb, "%d. %s\n", i+1, c.Title)
		if c.Kind == "repo" || (stars != "" && c.Facts["price"] == "") {
			fmt.Fprintf(&sb, "   - Stars: %s\n", firstNonEmpty(stars, "unknown"))
		} else {
			fmt.Fprintf(&sb, "   - Price: %s\n", price)
			fmt.Fprintf(&sb, "   - Specs: %s\n", specs)
			if containsStr(m.RequiredFields, "cooling") || c.Facts["cooling"] != "" {
				fmt.Fprintf(&sb, "   - Cooler: %s\n", cooling)
			}
			if rating != "" {
				fmt.Fprintf(&sb, "   - Rating: %s\n", rating)
			}
		}
		if c.URL != "" {
			fmt.Fprintf(&sb, "   - Source: %s\n", c.URL)
		}
		if len(c.MissingFields) > 0 {
			anyMissing = append(anyMissing, fmt.Sprintf("%s (%s)", truncateUTF8(c.Title, 40), strings.Join(c.MissingFields, ", ")))
		}
	}
	if len(anyMissing) > 0 {
		fmt.Fprintf(&sb, "Missing observed data: %s.\n", strings.Join(anyMissing, "; "))
	} else if complete {
		sb.WriteString("Conclusion: All requested attributes were verified directly from observed pages.")
	}
	return strings.TrimSpace(sb.String())
}

func containsStr(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

// tabSnapshotCache stores bounded per-tab structural snapshots to compute real
// element/record deltas instead of resending unchanged 64-control inventories.
type tabSnapshot struct {
	TabID       int
	DocumentID  string
	URL         string
	LastTurn    int
	ControlSigs map[string]string
	RecordSigs  map[string]string
	TextHash    string
}

type observationDelta struct {
	IsDelta            bool
	URLChanged         bool
	DocChanged         bool
	ContentChanged     bool
	AddedControls      []browserElementData
	ChangedControls    []browserElementData
	RemovedControlCnt  int
	AddedRecords       []browserStructuredItem
	ChangedRecords     []browserStructuredItem
	RemovedRecordCnt   int
}

type tabSnapshotCache struct {
	maxTabs int
	entries map[int]*tabSnapshot
	order   []int
	hits    int
}

func newTabSnapshotCache(maxTabs int) *tabSnapshotCache {
	if maxTabs <= 0 {
		maxTabs = 12
	}
	return &tabSnapshotCache{maxTabs: maxTabs, entries: make(map[int]*tabSnapshot, maxTabs)}
}

func (c *tabSnapshotCache) Clear() {
	if c == nil {
		return
	}
	c.entries = nil
	c.order = nil
}

func controlFingerprint(el browserElementData) string {
	val := ""
	exp := ""
	if el.State != nil {
		val = el.State.Value
		if el.State.Expanded != nil {
			exp = strconv.FormatBool(*el.State.Expanded)
		}
	}
	return strings.Join([]string{el.Role, strings.ToLower(el.Name), el.Region, exp, val, strconv.FormatBool(el.Enabled)}, "|")
}

func recordFingerprint(it browserStructuredItem) string {
	return strings.Join([]string{it.Kind, strings.ToLower(it.Title), it.Value, it.Attrs["cooling"], it.Attrs["specs"], it.URL}, "|")
}

func shortTextHash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:6])
}

func (c *tabSnapshotCache) ComputeAndUpdate(tabID int, docID, pageURL, visibleText string, controls []browserElementData, records []browserStructuredItem, turn int) observationDelta {
	if c == nil {
		return observationDelta{AddedControls: controls, AddedRecords: records}
	}
	if tabID <= 0 {
		tabID = 1
	}
	currCtrlSigs := make(map[string]string, min(len(controls), 64))
	for i, el := range controls {
		if i >= 64 {
			break
		}
		key := firstNonEmpty(el.AutomationID, el.Role+":"+strings.ToLower(el.Name))
		currCtrlSigs[key] = controlFingerprint(el)
	}
	currRecSigs := make(map[string]string, min(len(records), 24))
	for i, it := range records {
		if i >= 24 {
			break
		}
		key := firstNonEmpty(canonicalizeURL(it.URL), strings.ToLower(it.Title))
		currRecSigs[key] = recordFingerprint(it)
	}
	currTextHash := shortTextHash(visibleText)

	prev := c.entries[tabID]
	forceFull := prev == nil || prev.DocumentID != docID || canonicalizeURL(prev.URL) != canonicalizeURL(pageURL) || (turn-prev.LastTurn >= 4)

	delta := observationDelta{
		IsDelta:        !forceFull,
		URLChanged:     prev == nil || canonicalizeURL(prev.URL) != canonicalizeURL(pageURL),
		DocChanged:     prev == nil || prev.DocumentID != docID,
		ContentChanged: prev == nil || prev.TextHash != currTextHash,
	}
	if !forceFull {
		c.hits++
		for i, el := range controls {
			if i >= 64 {
				break
			}
			key := firstNonEmpty(el.AutomationID, el.Role+":"+strings.ToLower(el.Name))
			prevSig, ok := prev.ControlSigs[key]
			if !ok {
				delta.AddedControls = append(delta.AddedControls, el)
			} else if prevSig != currCtrlSigs[key] {
				delta.ChangedControls = append(delta.ChangedControls, el)
			}
		}
		for k := range prev.ControlSigs {
			if _, ok := currCtrlSigs[k]; !ok {
				delta.RemovedControlCnt++
			}
		}
		for i, it := range records {
			if i >= 24 {
				break
			}
			key := firstNonEmpty(canonicalizeURL(it.URL), strings.ToLower(it.Title))
			prevSig, ok := prev.RecordSigs[key]
			if !ok {
				delta.AddedRecords = append(delta.AddedRecords, it)
			} else if prevSig != currRecSigs[key] {
				delta.ChangedRecords = append(delta.ChangedRecords, it)
			}
		}
		for k := range prev.RecordSigs {
			if _, ok := currRecSigs[k]; !ok {
				delta.RemovedRecordCnt++
			}
		}
	} else {
		delta.AddedControls = controls
		delta.AddedRecords = records
	}

	if prev == nil {
		if len(c.order) >= c.maxTabs {
			evict := c.order[0]
			c.order = c.order[1:]
			delete(c.entries, evict)
		}
		c.order = append(c.order, tabID)
	}
	c.entries[tabID] = &tabSnapshot{
		TabID:       tabID,
		DocumentID:  docID,
		URL:         pageURL,
		LastTurn:    turn,
		ControlSigs: currCtrlSigs,
		RecordSigs:  currRecSigs,
		TextHash:    currTextHash,
	}
	return delta
}

// browserLoopGuard prevents repeated searches, duplicate observes, navigation
// ping-pong cycles, bottom-of-page scrolling, and repeated failed clicks/extractors.
type browserLoopGuard struct {
	searches       map[string]int // origin|normalizedQuery -> result count
	actionCounts   map[string]int
	failedActions  map[string]int
	recentURLs     []string
	scrollAtBottom map[string]bool
	suppressed     int
}

func newBrowserLoopGuard() *browserLoopGuard {
	return &browserLoopGuard{
		searches:       make(map[string]int),
		actionCounts:   make(map[string]int),
		failedActions:  make(map[string]int),
		scrollAtBottom: make(map[string]bool),
	}
}

func (g *browserLoopGuard) Clear() {
	if g == nil {
		return
	}
	g.searches = nil
	g.actionCounts = nil
	g.failedActions = nil
	g.recentURLs = nil
	g.scrollAtBottom = nil
}

func (g *browserLoopGuard) RecordNavigation(rawURL string) {
	u := canonicalizeURL(rawURL)
	if u == "" {
		return
	}
	if len(g.recentURLs) > 0 && g.recentURLs[len(g.recentURLs)-1] == u {
		return
	}
	g.recentURLs = append(g.recentURLs, u)
	if len(g.recentURLs) > 8 {
		g.recentURLs = g.recentURLs[1:]
	}
}

func (g *browserLoopGuard) RecordSearch(origin, query string, relevantItems int) {
	key := strings.ToLower(origin) + "|" + strings.Join(strings.Fields(strings.ToLower(query)), " ")
	if prev, ok := g.searches[key]; !ok || relevantItems > prev {
		g.searches[key] = relevantItems
	}
}

func (g *browserLoopGuard) RecordOutcome(op, target, docID, stateHash string, ok bool) {
	key := strings.Join([]string{op, strings.ToLower(strings.TrimSpace(target)), docID, stateHash}, "|")
	g.actionCounts[key]++
	if !ok {
		g.failedActions[key]++
	}
}

func (g *browserLoopGuard) Check(op, target, query, rawURL, origin, docID, stateHash string, scrollBottom bool) (block bool, reason string) {
	if g == nil {
		return false, ""
	}
	switch op {
	case "search":
		qKey := strings.ToLower(origin) + "|" + strings.Join(strings.Fields(strings.ToLower(query)), " ")
		if prevCount, seen := g.searches[qKey]; seen {
			g.suppressed++
			return true, fmt.Sprintf("Already searched %q on this site (%d item(s) collected). Do not repeat identical searches — investigate discovered candidate links or scroll/paginate instead.", query, prevCount)
		}
	case "scroll":
		if scrollBottom && (strings.EqualFold(target, "down") || strings.EqualFold(target, "bottom") || target == "") {
			if g.scrollAtBottom[canonicalizeURL(rawURL)] {
				g.suppressed++
				return true, "Page is already at the bottom and scrolling produced no new items. Inspect candidates or paginate instead."
			}
			g.scrollAtBottom[canonicalizeURL(rawURL)] = true
		}
	case "navigate":
		dest := canonicalizeURL(rawURL)
		if dest != "" && len(g.recentURLs) >= 3 && g.recentURLs[len(g.recentURLs)-2] == dest && g.recentURLs[len(g.recentURLs)-3] != dest {
			// Detect A -> B -> A -> B ping-pong cycle
			count := 0
			for _, u := range g.recentURLs {
				if u == dest {
					count++
				}
			}
			if count >= 1 {
				g.suppressed++
				return true, "Navigation ping-pong detected (" + dest + " visited repeatedly). Choose a different candidate or finish with verified findings."
			}
		}
	}
	key := strings.Join([]string{op, strings.ToLower(strings.TrimSpace(target)), docID, stateHash}, "|")
	if g.failedActions[key] >= 2 {
		g.suppressed++
		return true, fmt.Sprintf("Action %s on %q already failed twice on this page state. Switch extraction/navigation strategy.", op, target)
	}
	if op != "observe" && op != "wait_for_condition" && op != "read_content" && g.actionCounts[key] >= 2 {
		g.suppressed++
		return true, fmt.Sprintf("Repeated %s on %q produced no new progress. Try another control or strategy.", op, target)
	}
	return false, ""
}

func estimateSerializedPlannerTokens(systemPrompt, userText string, toolSchema any) int {
	toolToks := 0
	if toolSchema != nil {
		if b, err := json.Marshal(toolSchema); err == nil {
			toolToks = (len(b) + 3) / 4
		}
	}
	return estimateTextTokens(systemPrompt) + estimateTextTokens(userText) + toolToks
}

func phaseTokenBudget(world *browserWorldState, cfg contextBudgetConfig, isDetailRead bool) int {
	if isDetailRead {
		return cfg.DetailTokens
	}
	if world != nil && world.Research != nil {
		if world.Research.Intent.IsComparison || world.Research.Intent.IsResearch || world.Research.RequiredCount >= 2 {
			return cfg.ResearchTokens
		}
	}
	return cfg.RoutineTokens
}

type contextPromptStats struct {
	RawDOMElements             int
	FilteredElements           int
	RelevantRecords            int
	RawObservationBytes        int
	CompressedObservationBytes int
	ToolSchemaTokens           int
	EstimatedInputTokens       int
	CacheHit                   bool
}

// buildTaskAwareBrowserPrompt constructs a compact, task-filtered, delta-aware
// prompt fitting within budgetTokens while preserving verified evidence, dialogs,
// errors, missing requirements, and actionable candidate IDs.
func buildTaskAwareBrowserPrompt(
	world *browserWorldState,
	turn int,
	budgetTokens int,
	toolSchema any,
) (string, contextPromptStats) {
	if world == nil {
		return "", contextPromptStats{}
	}
	if budgetTokens <= 0 {
		budgetTokens = 1200
	}
	maxChars := budgetTokens * 4
	rawObsBytes := len(world.VisibleText)
	for _, c := range world.Controls {
		rawObsBytes += len(c.Name) + len(c.Role) + len(c.Group) + len(c.Description) + len(c.Link) + 24
	}
	for _, it := range world.StructuredItems {
		rawObsBytes += len(it.Title) + len(it.Meta) + len(it.Value) + len(it.URL) + 24
	}

	var intent taskIntent
	var visited map[string]bool
	var explored map[string]int
	var missing []string
	if world.Research != nil {
		intent = world.Research.Intent
		visited = world.Research.VisitedURLs
		explored = world.Research.ExploredControls
		missing = world.Research.aggregateMissingFields()
	} else {
		intent = parseTaskIntent(world.Memory.Objective)
	}
	weights := defaultContextScoringWeights()
	rankedRecs := rankBrowserRecords(world.StructuredItems, intent, visited, missing, weights)
	rankedCtrls := rankBrowserControlsWithFocus(world.Controls, intent, explored, visited, weights, world.ProfileDone || world.ActiveProfile != "", world.ActiveFocus)
	maxCtrlKeep := 14
	if intent.IsResearch || intent.IsComparison {
		maxCtrlKeep = 20
	}
	filteredCtrls := selectControlsWithBroadening(rankedCtrls, 6, maxCtrlKeep)

	var delta observationDelta
	if world.Snapshots != nil {
		keepCtrlList := make([]browserElementData, 0, len(filteredCtrls))
		for _, rc := range filteredCtrls {
			keepCtrlList = append(keepCtrlList, rc.Control)
		}
		keepRecList := make([]browserStructuredItem, 0, len(rankedRecs))
		for _, rr := range rankedRecs {
			if rr.DistractorReason == "" || len(keepRecList) < 3 {
				keepRecList = append(keepRecList, rr.Item)
			}
		}
		delta = world.Snapshots.ComputeAndUpdate(world.TabID, world.DocumentID, world.URL, world.VisibleText, keepCtrlList, keepRecList, turn)
	} else {
		for _, rc := range filteredCtrls {
			delta.AddedControls = append(delta.AddedControls, rc.Control)
		}
		for _, rr := range rankedRecs {
			delta.AddedRecords = append(delta.AddedRecords, rr.Item)
		}
	}

	var sb strings.Builder
	// 1. Header identity + critical blockers (ALWAYS preserved)
	fmt.Fprintf(&sb, "Objective: %s\n", world.Memory.Objective)
	fmt.Fprintf(&sb, "Page: %s | Title: %s | Tab: %d | Obs: %s | Ready: %s\n",
		truncateUTF8(world.URL, 140), truncateUTF8(world.Title, 100), world.TabID,
		truncateUTF8(world.ObservationID, 12), firstNonEmpty(world.ReadyState, "unknown"))
	if world.ActiveProfile != "" {
		fmt.Fprintf(&sb, "Active profile: %s\n", world.ActiveProfile)
	}
	if world.Dialogs > 0 || world.DialogText != "" {
		fmt.Fprintf(&sb, "OPEN MODAL (%d): %s\n", world.Dialogs, world.DialogText)
	}
	if world.ReadinessBlocker != "" && world.ReadinessBlocker != "none" {
		fmt.Fprintf(&sb, "Readiness blocker: %s\n", world.ReadinessBlocker)
	}
	if world.ObservedQuery != "" {
		fmt.Fprintf(&sb, "Observed query: %q\n", world.ObservedQuery)
	}
	if len(world.Memory.ImmutableEntities) > 0 {
		fmt.Fprintf(&sb, "Exact entities: %s\n", strings.Join(world.Memory.ImmutableEntities, ", "))
	}
	if world.ScrollInfo != nil {
		fmt.Fprintf(&sb, "Scroll: atTop=%t atBottom=%t\n", world.ScrollInfo.AtTop, world.ScrollInfo.AtBottom)
	}
	if len(world.Pagination) > 0 {
		fmt.Fprintf(&sb, "Pagination: %s\n", strings.Join(world.Pagination, ", "))
	}
	if world.ContentTruncated {
		fmt.Fprintf(&sb, "Content chunk: offset=%d/%d (more available via read_content offset=%d)\n",
			world.ContentOffset, world.ContentTotalLength, world.ContentOffset+len(world.VisibleText))
	}

	// 2. Structured Research Task Memory (survives tab switches and noise!)
	if world.Research != nil {
		if memStr := world.Research.CompactMemorySummary(min(maxChars/3, 1400)); memStr != "" {
			sb.WriteString("Task memory:\n" + memStr)
		}
	}

	// 3. Structured Records (ranked, deduplicated, cleaned — never omitted!)
	relevantRecCount := 0
	recBudget := max(400, (maxChars-sb.Len())/2)
	recList := delta.AddedRecords
	if len(delta.ChangedRecords) > 0 {
		recList = append(append([]browserStructuredItem(nil), delta.ChangedRecords...), recList...)
	}
	if len(recList) > 0 && sb.Len() < maxChars-200 {
		if delta.IsDelta {
			sb.WriteString("Record delta:\n")
		} else {
			sb.WriteString("Records (ranked):\n")
		}
		written := 0
		for _, it := range recList {
			if written >= recBudget || sb.Len() >= maxChars-180 {
				break
			}
			line := formatCompactRecord(it)
			sb.WriteString(line + "\n")
			written += len(line) + 1
			relevantRecCount++
		}
		if delta.RemovedRecordCnt > 0 {
			fmt.Fprintf(&sb, "(%d old records removed)\n", delta.RemovedRecordCnt)
		}
	} else if delta.IsDelta && len(rankedRecs) > 0 {
		relevantRecCount = len(rankedRecs)
		fmt.Fprintf(&sb, "Records unchanged (%d tracked).\n", len(rankedRecs))
	}

	// 4. Ranked / Delta Controls (filtered of nav/cart/shortcut noise)
	ctrlList := delta.AddedControls
	if len(delta.ChangedControls) > 0 {
		ctrlList = append(append([]browserElementData(nil), delta.ChangedControls...), ctrlList...)
	}
	if delta.IsDelta && len(ctrlList) == 0 && delta.RemovedControlCnt == 0 {
		fmt.Fprintf(&sb, "Controls unchanged (%d active).\n", len(filteredCtrls))
		// Planner requests are stateless. Keep a tiny actionable shortlist
		// with fresh references even if labels have not changed.
		for _, rc := range filteredCtrls[:min(3, len(filteredCtrls))] {
			c := rc.Control
			if c.Enabled && c.AutomationID != "" && sb.Len() < maxChars-160 {
				fmt.Fprintf(&sb, "%s %s\n", c.AutomationID, truncateUTF8(c.Name, 48))
			}
		}
	} else if len(ctrlList) > 0 && sb.Len() < maxChars-160 {
		if delta.IsDelta {
			sb.WriteString("Control delta:\n")
		} else {
			sb.WriteString("Controls:\n")
		}
		for i, c := range ctrlList {
			if i >= 20 || sb.Len() >= maxChars-140 {
				break
			}
			line := formatCompactControl(c)
			sb.WriteString(line + "\n")
		}
		if delta.RemovedControlCnt > 0 {
			fmt.Fprintf(&sb, "(%d controls removed)\n", delta.RemovedControlCnt)
		}
	}

	// 5. Concise main-content excerpt only when needed (omit on routine turns with enough controls/records to cut tokens).
	wantsTextRead := intent.IsResearch || intent.IsComparison || world.ContentTruncated ||
		regexp.MustCompile(`(?i)\b(?:read|summarize|summary|glossary|section|article|what\s+does|explain|tell\s+me)\b`).MatchString(intent.RawObjective)
	needText := wantsTextRead || (len(rankedRecs) < 3 && len(filteredCtrls) < 3)
	if needText && world.VisibleText != "" && (!delta.IsDelta || delta.ContentChanged) && sb.Len() < maxChars-160 {
		avail := min(500, maxChars-sb.Len()-120)
		if avail >= 80 {
			fmt.Fprintf(&sb, "Text: %s\n", truncateUTF8(world.VisibleText, avail))
		}
	}

	// 6. Recent actions + non-duplicated facts + approach status
	if len(world.Memory.VerifiedFacts) > 0 && (world.Research == nil || world.Research.DiscoveredCount == 0) && sb.Len() < maxChars-100 {
		sb.WriteString("Facts: " + truncateUTF8(strings.Join(world.Memory.VerifiedFacts, " ; "), min(320, maxChars-sb.Len()-60)) + "\n")
	}
	if len(world.Memory.RecentActions) > 0 && sb.Len() < maxChars-80 {
		start := max(0, len(world.Memory.RecentActions)-4)
		sb.WriteString("Recent:\n")
		for _, a := range world.Memory.RecentActions[start:] {
			st := "OK"
			if !a.OK {
				st = "FAIL:" + a.ErrorCode
			}
			fmt.Fprintf(&sb, "- T%d %s %s -> %s (%s)\n", a.Turn, a.Operation, truncateUTF8(a.Target, 40), st, truncateUTF8(a.Summary, 90))
		}
	}
	fmt.Fprintf(&sb, "Approach: %d/%d\n", world.Memory.CurrentApproach, world.Memory.MaxApproaches)

	prompt := sb.String()
	rawElems := world.RawElementCount
	if rawElems == 0 {
		rawElems = len(world.Controls) + len(world.StructuredItems)
	}
	filteredElems := world.FilteredElementCount
	if filteredElems == 0 {
		filteredElems = max(0, len(world.Controls)-len(filteredCtrls))
	}
	toolToks := 0
	if toolSchema != nil {
		if b, err := json.Marshal(toolSchema); err == nil {
			toolToks = (len(b) + 3) / 4
		}
	}
	stats := contextPromptStats{
		RawDOMElements:             rawElems,
		FilteredElements:           filteredElems,
		RelevantRecords:            relevantRecCount,
		RawObservationBytes:        rawObsBytes,
		CompressedObservationBytes: len(prompt),
		ToolSchemaTokens:           toolToks,
		EstimatedInputTokens:       estimateTextTokens(prompt) + toolToks,
		CacheHit:                   delta.IsDelta,
	}
	return prompt, stats
}

func formatCompactRecord(it browserStructuredItem) string {
	var parts []string
	id := firstNonEmpty(it.ID, it.Kind)
	header := fmt.Sprintf("[%s] %s", id, truncateUTF8(it.Title, 90))
	if it.Value != "" {
		header += " (" + truncateUTF8(it.Value, 28) + ")"
	}
	for _, k := range []string{"memory", "cooling", "specs", "rating", "stars", "fields"} {
		if v := it.Attrs[k]; v != "" {
			parts = append(parts, k+"="+truncateUTF8(v, 48))
		}
	}
	if len(parts) > 0 {
		header += " {" + strings.Join(parts, ", ") + "}"
	}
	if it.ActionID != "" {
		header += " act=" + it.ActionID
	}
	if it.URL != "" {
		header += " " + truncateUTF8(canonicalizeURL(it.URL), 110)
	}
	return header
}

func formatCompactControl(c browserElementData) string {
	var tags []string
	if c.Layer != "" {
		tags = append(tags, "in "+c.Layer)
	}
	if c.Kind != "" {
		tags = append(tags, c.Kind)
	}
	if c.SearchScope != "" {
		tags = append(tags, "scope="+c.SearchScope)
	}
	if c.Group != "" {
		tags = append(tags, "grp="+truncateUTF8(c.Group, 24))
	}
	if c.State != nil {
		if c.State.Expanded != nil {
			tags = append(tags, fmt.Sprintf("exp=%t", *c.State.Expanded))
		}
		if c.State.Value != "" {
			tags = append(tags, "val="+truncateUTF8(c.State.Value, 24))
		}
	}
	meta := ""
	if len(tags) > 0 {
		meta = " (" + strings.Join(tags, ",") + ")"
	}
	return fmt.Sprintf("[%s] %s %q%s", c.AutomationID, c.Role, truncateUTF8(c.Name, 64), meta)
}
