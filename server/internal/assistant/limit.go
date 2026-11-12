package assistant

import "sync"

const (
	maxRepliesPerUser = 2
	maxRepliesTotal   = 8
)

// replies counts the replies being generated, per user and in total. It lives in memory: one process serves the console.
type replies struct {
	mu     sync.Mutex
	byUser map[int64]int
	total  int
}

// acquire takes one slot for the user; false when the user or the server is at its limit.
func (r *replies) acquire(userID int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.byUser == nil {
		r.byUser = make(map[int64]int)
	}
	if r.byUser[userID] >= maxRepliesPerUser || r.total >= maxRepliesTotal {
		return false
	}
	r.byUser[userID]++
	r.total++
	return true
}

// release gives back the slot acquire took.
func (r *replies) release(userID int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byUser[userID]--
	r.total--
	if r.byUser[userID] == 0 {
		delete(r.byUser, userID)
	}
}
