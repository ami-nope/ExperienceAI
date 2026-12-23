package main

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultSiriReplyRefreshInterval = 4 * time.Hour
	defaultSiriFreshReplyPercent    = 20
	maxDynamicSiriReplies           = 64
	siriReplyRefreshTimeout         = 10 * time.Second
	siriReplyRefreshBackoff         = 15 * time.Minute
)

var builtInFiveWordReplies = []string{
	"Done and dusted, pure cinema.",
	"Ok sure, dune, locked in.",
	"Bet, cooked that up clean.",
	"Say less, easy W chat.",
	"GG ez, handled that fast.",
	"Dusted that task, no cap.",
	"Done deal, zero diff today.",
	"Locked in, straight peak vibes.",
	"Clutch play, all set bro.",
	"Ok bet, sent that clean.",
	"Done, dusted, goated move fr.",
	"Sure thing, dune and clean.",
	"Ez clap, consider it done.",
	"Pure aura, handled that quick.",
	"No cap, that hit clean.",
	"Cooked it up, pure heat.",
	"Done fast, sixty seven energy.",
	"Say less, fully locked in.",
	"Clean execute, absolute W chat.",
	"Bet that, dusted and ready.",
	"Zero hesitation, handled like pro.",
	"Ok sure, all wrapped up.",
	"Dune and dusted, stay winning.",
	"Peak efficiency, task is cooked.",
	"Locked, loaded, and totally done.",
	"Ez win, vibes stay immaculate.",
	"Done right, no cap fr.",
	"Goated command, wrapped it up.",
	"Pure clutch, running real smooth.",
	"Dusted clean, next play chat.",
	"Big W, handled in milliseconds.",
	"Ok dune, straight diffed it.",
}

var siriFiveWordOpeners2 = []string{
	"Done dusted,",
	"Ok sure,",
	"Say less,",
	"GG ez,",
	"No cap,",
	"Bet that,",
	"Pure clutch,",
	"Ok dune,",
	"Big W,",
	"Zero diff,",
	"Locked in,",
	"Straight peak,",
}

var siriFiveWordClosers3 = []string{
	"handled that clean.",
	"all set chat.",
	"cooked it fast.",
	"pure cinema fr.",
	"dune and ready.",
	"vibes stay goated.",
	"sixty seven energy.",
	"straight up ez.",
	"absolute W bro.",
	"wrapped it up.",
	"sent it clean.",
	"clutch play done.",
}

type siriReplyPool struct {
	mu              sync.Mutex
	refreshInterval time.Duration
	lastRefreshed   time.Time
	dynamicReplies  []string
	combinedPool    []string
	cursor          int
	comboCursor     int
	lastServed      string
	counter         atomic.Uint64
	refreshing      atomic.Bool
}

func newSiriReplyPool(refreshInterval time.Duration) *siriReplyPool {
	if refreshInterval <= 0 {
		refreshInterval = defaultSiriReplyRefreshInterval
	}
	pool := &siriReplyPool{
		refreshInterval: refreshInterval,
		lastRefreshed:   time.Now(),
	}
	pool.rebuildLocked()
	return pool
}

func (p *siriReplyPool) rebuildLocked() {
	combined := make([]string, 0, len(p.dynamicReplies)+len(builtInFiveWordReplies))
	combined = append(combined, p.dynamicReplies...)
	combined = append(combined, builtInFiveWordReplies...)
	p.combinedPool = combined
	if p.cursor >= len(p.combinedPool) {
		p.cursor = 0
	}
}

func (p *siriReplyPool) NextReply() string {
	p.mu.Lock()
	defer p.mu.Unlock()

	// Alternate cleanly between pool entries and logical 5-word combinations to avoid repetition.
	var candidate string
	for attempt := 0; attempt < 6; attempt++ {
		if len(p.dynamicReplies) > 0 && attempt == 0 && (p.cursor%3 != 2) {
			candidate = p.dynamicReplies[p.cursor%len(p.dynamicReplies)]
			p.cursor++
		} else if len(p.combinedPool) > 0 && (p.cursor%2 == 0) {
			candidate = p.combinedPool[p.cursor%len(p.combinedPool)]
			p.cursor++
		} else {
			opener := siriFiveWordOpeners2[p.comboCursor%len(siriFiveWordOpeners2)]
			closerIdx := (p.comboCursor/len(siriFiveWordOpeners2) + p.comboCursor*5) % len(siriFiveWordClosers3)
			closer := siriFiveWordClosers3[closerIdx]
			p.comboCursor++
			p.cursor++
			candidate = opener + " " + closer
		}
		if candidate != p.lastServed {
			break
		}
	}
	p.lastServed = candidate
	return candidate
}

func (p *siriReplyPool) AddFresh(reply string) {
	cleaned := sanitizeSiriPersonalityText(reply, siriMaxReplyBytes)
	words := strings.Fields(cleaned)
	if len(words) < 4 || len(words) > 6 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, existing := range p.dynamicReplies {
		if strings.EqualFold(existing, cleaned) {
			return
		}
	}
	p.dynamicReplies = append([]string{cleaned}, p.dynamicReplies...)
	if len(p.dynamicReplies) > maxDynamicSiriReplies {
		p.dynamicReplies = p.dynamicReplies[:maxDynamicSiriReplies]
	}
	p.rebuildLocked()
}

// ShouldGenerateFresh returns true for roughly freshPercent% of calls (exact for 20% = 1 in 5).
func (p *siriReplyPool) ShouldGenerateFresh(freshPercent int) bool {
	if freshPercent <= 0 {
		return false
	}
	if freshPercent >= 100 {
		return true
	}
	count := p.counter.Add(1)
	fp := uint64(freshPercent)
	return (count*fp)/100 > ((count-1)*fp)/100
}

func (p *siriReplyPool) needsRefresh(now time.Time) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return now.Sub(p.lastRefreshed) >= p.refreshInterval
}

func (p *siriReplyPool) MaybeRefreshAsync(b *bridge) {
	if b == nil || !b.siriPersonality.enabled || b.ai == nil || b.ai.apiKey == "" {
		return
	}
	if !p.needsRefresh(time.Now()) {
		return
	}
	if !p.refreshing.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer p.refreshing.Store(false)
		p.refreshNow(b)
	}()
}

func (p *siriReplyPool) refreshNow(b *bridge) {
	ctx, cancel := context.WithTimeout(context.Background(), siriReplyRefreshTimeout)
	defer cancel()

	instruction := "Return ONLY a JSON array of 16 unique, logical, natural-sounding 5-word action confirmation sentences in American Gen Z gamer/streamer voice. Mix words like done, dusted, ok, sure, dune, bet, locked in, gg, ez, clutch, cooked, say less, no cap, goated, vibes, diffed, 67, W, fr, chat, peak, clean. Plain spoken text only, no markdown, no emojis, no explanations, no claims of any specific app or number."
	prompt := `Generate 16 fresh generic 5-word confirmation one-liners as a JSON string array.`

	response, _, err := b.ai.generateToolFree(
		ctx,
		b.siriPersonality.model,
		[]geminiContent{textContent("user", prompt)},
		instruction,
		256,
		0.9,
	)
	if err != nil || len(response.Candidates) == 0 {
		p.backoffRefresh(time.Now())
		return
	}
	replies := parseRefreshedReplies(visibleText(response.Candidates[0].Content))
	if len(replies) == 0 {
		p.backoffRefresh(time.Now())
		return
	}
	p.mu.Lock()
	p.dynamicReplies = replies
	if len(p.dynamicReplies) > maxDynamicSiriReplies {
		p.dynamicReplies = p.dynamicReplies[:maxDynamicSiriReplies]
	}
	p.lastRefreshed = time.Now()
	p.rebuildLocked()
	p.mu.Unlock()
}

func (p *siriReplyPool) backoffRefresh(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	retryAt := now.Add(-p.refreshInterval + siriReplyRefreshBackoff)
	p.lastRefreshed = retryAt
}

func parseRefreshedReplies(raw string) []string {
	text := strings.TrimSpace(raw)
	if start := strings.Index(text, "["); start >= 0 {
		if end := strings.LastIndex(text, "]"); end > start {
			text = text[start : end+1]
		}
	}
	var items []string
	if err := json.Unmarshal([]byte(text), &items); err != nil {
		return nil
	}
	out := make([]string, 0, len(items))
	seen := make(map[string]bool, len(items))
	for _, item := range items {
		cleaned := sanitizeSiriPersonalityText(item, 120)
		words := strings.Fields(cleaned)
		if len(words) < 4 || len(words) > 6 {
			continue
		}
		key := strings.ToLower(cleaned)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, cleaned)
		if len(out) >= maxDynamicSiriReplies {
			break
		}
	}
	return out
}
