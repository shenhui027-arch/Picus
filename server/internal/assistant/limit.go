package assistant

import (
	"context"
	"sync"

	"github.com/jackc/pgx/v5"

	"picus/internal/agent"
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
	active map[*activeReply]bool // the set of replies going on
}

// stopAll cancels every reply going on and waits until each has untracked, or until ctx is done.
func (r *replies) stopAll(ctx context.Context) {
	r.mu.Lock()
	active := make([]*activeReply, 0, len(r.active))
	for a := range r.active {
		a.cancel(nil)
		active = append(active, a)
	}
	r.mu.Unlock()
	for _, a := range active {
		select {
		case <-a.done:
		case <-ctx.Done():
			return
		}
	}
}

type activeReply struct {
	conversation int64
	message      int64
	user         int64
	cancel       context.CancelCauseFunc
	done         chan struct{}
	compacting   bool // a compaction by hand, not a reply
	// steering is opened only for a console reply that owns the conversation.
	steering *agent.Steering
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

// track records a reply before it starts, alongside any other reply of the same conversation.
func (r *replies) track(conversationID, userID int64, cancel context.CancelCauseFunc) *activeReply {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.active == nil {
		r.active = make(map[*activeReply]bool)
	}
	a := &activeReply{conversation: conversationID, user: userID, cancel: cancel, done: make(chan struct{})}
	r.active[a] = true
	return a
}

func (r *replies) trackConsole(request context.Context, conversationID, userID int64) (context.Context, *activeReply) {
	ctx, cancel := context.WithCancelCause(context.WithoutCancel(request))
	return ctx, r.track(conversationID, userID, cancel)
}

// finish returns the slot before notifying anyone waiting for the reply to end.
func (r *replies) finish(a *activeReply) {
	a.cancel(nil)
	r.release(a.user)
	r.untrack(a)
}

func (r *replies) openSteering(a *activeReply) *agent.Steering {
	r.mu.Lock()
	defer r.mu.Unlock()
	a.steering = &agent.Steering{}
	return a.steering
}

// canSteer reports whether a reply in conversation is currently accepting steers.
func (r *replies) canSteer(conversationID int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for a := range r.active {
		if a.conversation == conversationID && a.steering != nil && a.steering.Open() {
			return true
		}
	}
	return false
}

// steer passes note to the reply being written in a conversation; false when none is, or it has
// already asked the model for the last time.
func (r *replies) steer(conversationID int64, note string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for a := range r.active {
		if a.conversation == conversationID && a.steering != nil && a.steering.Add(note) {
			return true
		}
	}
	return false
}

// untrack removes this reply's own entry and signals that its outcome has been stored.
func (r *replies) untrack(a *activeReply) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.active, a)
	close(a.done)
}

func (r *replies) bind(a *activeReply, messageID int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a.message = messageID
}

// A late request from a second tab must not stop the next turn.
func (r *replies) stopMessage(conversationID, messageID int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for a := range r.active {
		if a.conversation == conversationID && a.message == messageID && messageID > 0 {
			a.cancel(agent.ErrUserCancelled)
		}
	}
}

// stop cancels every reply going on in a conversation.
func (r *replies) stop(conversationID int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for a := range r.active {
		if a.conversation == conversationID {
			a.cancel(agent.ErrUserCancelled)
		}
	}
}

// StopRepliesOf cancels the user's ongoing replies without waiting for them to finish.
func (m *Module) StopRepliesOf(ctx context.Context, tx pgx.Tx, actor string, userID int64, username string) error {
	m.replies.mu.Lock()
	defer m.replies.mu.Unlock()
	for a := range m.replies.active {
		if a.user == userID {
			a.cancel(nil)
		}
	}
	return nil
}

// tryCompact records a compaction by hand of a conversation in which nothing is going on; nil when
// a reply or another compaction is.
func (r *replies) tryCompact(conversationID, userID int64, cancel context.CancelCauseFunc) *activeReply {
	r.mu.Lock()
	defer r.mu.Unlock()
	for a := range r.active {
		if a.conversation == conversationID {
			return nil
		}
	}
	if r.active == nil {
		r.active = make(map[*activeReply]bool)
	}
	a := &activeReply{conversation: conversationID, user: userID, cancel: cancel, done: make(chan struct{}), compacting: true}
	r.active[a] = true
	return a
}

// compacting reports whether a compaction by hand of the conversation is going on.
func (r *replies) compacting(conversationID int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for a := range r.active {
		if a.conversation == conversationID && a.compacting {
			return true
		}
	}
	return false
}
