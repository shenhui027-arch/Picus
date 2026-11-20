package topology

import (
	"sort"
	"sync"
	"time"
)

const (
	handoffTTL        = 30 * time.Minute
	handoffsPerRound  = 2
	maxHandoffBackoff = 30 * time.Minute
)

type handoffResult struct {
	children []string
	at       time.Time
}

// handoffCache keeps the most recent results, including empty ones, and schedules refreshes.
type handoffCache struct {
	mu      sync.Mutex
	results map[string]handoffResult
	cursor  string // last service selected, in service name order

	skipRounds    int
	backoffRounds int
}

// due spends one round of backoff or selects up to n services from the sorted candidates.
// Expired and unseen services take priority over fresh ones, in rotation order within each group.
// The second result is the number of skipped rounds including this one, or zero when not backing off.
func (c *handoffCache) due(candidates []string, now time.Time, n int) ([]string, int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.skipRounds > 0 {
		c.skipRounds--
		return nil, c.skipRounds + 1
	}
	if n <= 0 {
		return nil, 0
	}
	start := sort.Search(len(candidates), func(i int) bool { return candidates[i] > c.cursor })
	var due, fresh []string
	for i := range candidates {
		service := candidates[(start+i)%len(candidates)]
		if result, ok := c.results[service]; ok && now.Sub(result.at) < handoffTTL {
			if len(fresh) < n {
				fresh = append(fresh, service)
			}
			continue
		}
		due = append(due, service)
		if len(due) == n {
			break
		}
	}
	due = append(due, fresh[:min(len(fresh), n-len(due))]...)
	if len(due) > 0 {
		c.cursor = due[len(due)-1]
	}
	return due, 0
}

func (c *handoffCache) record(service string, children []string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.results == nil {
		c.results = make(map[string]handoffResult)
	}
	c.results[service] = handoffResult{children: children, at: now}
	c.skipRounds, c.backoffRounds = 0, 0
}

// failed backs off after a round with an overload and reports the skip count and whether it grew.
func (c *handoffCache) failed(interval time.Duration) (int, bool) {
	if interval <= 0 {
		interval = time.Minute
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	rounds := min(max(1, 2*c.backoffRounds), int(maxHandoffBackoff/interval))
	c.skipRounds = rounds
	previous := c.backoffRounds
	c.backoffRounds = rounds
	return rounds, rounds > previous
}

type handoffEdge struct {
	client, server string
	fresh          bool
}

func (c *handoffCache) edges(now time.Time) []handoffEdge {
	c.mu.Lock()
	defer c.mu.Unlock()
	var edges []handoffEdge
	for service, result := range c.results {
		if now.Sub(result.at) >= handoffTTL {
			delete(c.results, service)
			continue
		}
		for _, child := range result.children {
			edges = append(edges, handoffEdge{client: service, server: child, fresh: result.at.Equal(now)})
		}
	}
	sort.Slice(edges, func(i, j int) bool {
		if edges[i].client == edges[j].client {
			return edges[i].server < edges[j].server
		}
		return edges[i].client < edges[j].client
	})
	return edges
}
