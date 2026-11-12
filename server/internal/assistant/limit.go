package assistant

import (
	"context"
	"sync"
)

const (
	maxRepliesPerUser = 2
	maxRepliesTotal   = 8
)

// replies counts the replies being generated, per user and in total, and keeps a way to cancel
// each by its conversation. It lives in memory: one process serves the console.
type replies struct {
	mu     sync.Mutex
	byUser map[int64]int
	total  int
	active map[int64]*activeReply // by conversation id
}

type activeReply struct{ cancel context.CancelFunc }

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

// track records how to cancel the reply going on in a conversation.
func (r *replies) track(conversationID int64, cancel context.CancelFunc) *activeReply {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active == nil {
		r.active = make(map[int64]*activeReply)
	}
	a := &activeReply{cancel: cancel}
	r.active[conversationID] = a
	return a
}

// untrack forgets a reply that has ended. The next reply of the conversation may have started by
// then (once this one is saved), so only this reply's own entry is removed.
func (r *replies) untrack(conversationID int64, a *activeReply) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active[conversationID] == a {
		delete(r.active, conversationID)
	}
}

// stop cancels the reply going on in a conversation, if any.
func (r *replies) stop(conversationID int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a := r.active[conversationID]; a != nil {
		a.cancel()
	}
}
