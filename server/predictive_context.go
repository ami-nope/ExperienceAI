package main

import (
	"context"
	"encoding/json"
	"regexp"
	"sync"
	"time"
)

type predictiveContextTab struct {
	ID     int    `json:"id"`
	Title  string `json:"title"`
	Origin string `json:"origin"`
	Active bool   `json:"active"`
}

type predictiveContextEntry struct {
	FetchedAt   time.Time
	TabsOK      bool
	TabsReply   commandReply
	TabsData    browserReplyData
	AwarenessOK bool
	Awareness   json.RawMessage
}

type predictivePrefetch struct {
	done chan struct{}
}

// predictiveContextCache prefetches lightweight browser tab and awareness
// metadata concurrently during command interpretation / classification so the
// first browser step hits a warm cache instead of paying a serial round-trip.
type predictiveContextCache struct {
	mu       sync.Mutex
	entries  map[string]predictiveContextEntry
	inFlight map[string]*predictivePrefetch
}

func newPredictiveContextCache() *predictiveContextCache {
	return &predictiveContextCache{
		entries:  make(map[string]predictiveContextEntry),
		inFlight: make(map[string]*predictivePrefetch),
	}
}

func (c *predictiveContextCache) Store(deviceID string, entry predictiveContextEntry) {
	if c == nil || deviceID == "" {
		return
	}
	if entry.FetchedAt.IsZero() {
		entry.FetchedAt = time.Now()
	}
	c.mu.Lock()
	c.entries[deviceID] = entry
	c.mu.Unlock()
}

func (c *predictiveContextCache) ConsumeFresh(deviceID string, maxAge time.Duration) (predictiveContextEntry, bool) {
	if c == nil || deviceID == "" {
		return predictiveContextEntry{}, false
	}
	if maxAge <= 0 {
		maxAge = 2 * time.Second
	}
	// If a background prefetch is currently running, wait briefly (bounded) so we reuse its result.
	c.mu.Lock()
	pf := c.inFlight[deviceID]
	c.mu.Unlock()
	if pf != nil {
		select {
		case <-pf.done:
		case <-time.After(250 * time.Millisecond):
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	entry, ok := c.entries[deviceID]
	if !ok || time.Since(entry.FetchedAt) > maxAge {
		return predictiveContextEntry{}, false
	}
	delete(c.entries, deviceID)
	return entry, true
}

func (c *predictiveContextCache) Clear(deviceID string) {
	if c == nil || deviceID == "" {
		return
	}
	c.mu.Lock()
	delete(c.entries, deviceID)
	c.mu.Unlock()
}

var browserPrefetchHintRe = regexp.MustCompile(`(?i)\b(?:open|browse|search|find|tab|tabs|page|site|website|youtube|netflix|github|google|reddit|amazon|wikipedia|compare|watch|play|click|scroll|read|url|http)\b`)

func shouldPrefetchBrowserContext(message string) bool {
	return browserPrefetchHintRe.MatchString(message)
}

// PrefetchBrowserContext kicks off a non-blocking parallel list_tabs + awareness_snapshot
// prefetch for the target device. Safe to call during command interpretation.
func (b *bridge) PrefetchBrowserContext(deviceID string) {
	if b == nil || b.predictiveCache == nil || deviceID == "" {
		return
	}
	// Skip auto-prefetch in mock unit tests unless a test calls prefetch directly.
	if b.visualExecutor != nil {
		return
	}
	b.prefetchBrowserContextNow(deviceID, b.execBrowser)
}

func (b *bridge) prefetchBrowserContextNow(
	deviceID string,
	execFn func(ctx context.Context, deviceID string, cmd command) (commandReply, bool, error),
) {
	if b == nil || b.predictiveCache == nil || deviceID == "" || execFn == nil {
		return
	}
	c := b.predictiveCache
	c.mu.Lock()
	if existing, ok := c.entries[deviceID]; ok && time.Since(existing.FetchedAt) < 1200*time.Millisecond {
		c.mu.Unlock()
		return
	}
	if c.inFlight[deviceID] != nil {
		c.mu.Unlock()
		return
	}
	pf := &predictivePrefetch{done: make(chan struct{})}
	c.inFlight[deviceID] = pf
	c.mu.Unlock()

	go func() {
		defer func() {
			c.mu.Lock()
			if c.inFlight[deviceID] == pf {
				delete(c.inFlight, deviceID)
			}
			c.mu.Unlock()
			close(pf.done)
		}()

		ctx, cancel := context.WithTimeout(context.Background(), 1500*time.Millisecond)
		defer cancel()

		var entry predictiveContextEntry
		var wg sync.WaitGroup
		wg.Add(2)

		go func() {
			defer wg.Done()
			rep, _, err := execFn(ctx, deviceID, command{Command: "browser_dom_action", Operation: "list_tabs", Browser: "default"})
			if err == nil && rep.OK {
				entry.TabsOK = true
				entry.TabsReply = rep
				entry.TabsData = parseBrowserReplyData(rep.Data)
			}
		}()

		go func() {
			defer wg.Done()
			rep, _, err := execFn(ctx, deviceID, command{Command: "browser_dom_action", Operation: "awareness_snapshot", Browser: "default"})
			if err == nil && rep.OK {
				entry.AwarenessOK = true
				entry.Awareness = rep.Data
			}
		}()

		wg.Wait()
		if entry.TabsOK || entry.AwarenessOK {
			entry.FetchedAt = time.Now()
			c.Store(deviceID, entry)
		}
	}()
}
