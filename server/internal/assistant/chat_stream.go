package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"

	"picus/internal/agent"
)

// forward turns an engine event into a stream event.
func forward(s *stream, e agent.Event) {
	switch e.Type {
	case agent.EventText:
		s.send("text", map[string]any{"delta": e.Delta, "parent_step_id": e.ParentStepID})
	case agent.EventThinking:
		s.send("thinking", map[string]any{"delta": e.Delta, "parent_step_id": e.ParentStepID})
	case agent.EventUIPreview:
		s.send(e.Type, map[string]any{"preview": e.Preview})
	case agent.EventStepStart, agent.EventStepEnd:
		step := publicStep(*e.Step)
		step.Result, step.FullResult = "", "" // fetched with the step when its row is opened
		s.send(e.Type, map[string]any{"step": step})
		if receipt, ok := pageReceipt(*e.Step); ok {
			s.send("page", receipt)
		}
	case agent.EventNotice:
		s.send("notice", map[string]string{"message": e.Message})
	case agent.EventRetry:
		s.send("retry", map[string]any{"message": e.Message, "retry": e.Retry, "parent_step_id": e.ParentStepID})
	}
}

// writeTimeout bounds one write to the stream: a browser that stops reading must not hold the run.
const writeTimeout = 10 * time.Second

// stream writes server-sent events from the agent loop and the keepalive goroutine.
// A broken connection drops subsequent events while the reply continues to its stored outcome.
type stream struct {
	mu     sync.Mutex
	ctx    context.Context
	w      http.ResponseWriter
	rc     *http.ResponseController
	broken bool
}

func newStream(ctx context.Context, w http.ResponseWriter) *stream {
	rc := http.NewResponseController(w)
	s := &stream{ctx: ctx, w: w, rc: rc}
	if ctx.Err() != nil {
		return s
	}
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	_ = rc.SetWriteDeadline(time.Now().Add(writeTimeout))
	w.WriteHeader(http.StatusOK)
	s.broken = rc.Flush() != nil
	return s
}

func (s *stream) write(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.broken || s.ctx.Err() != nil {
		return
	}
	_ = s.rc.SetWriteDeadline(time.Now().Add(writeTimeout))
	if _, err := s.w.Write([]byte(text)); err != nil {
		s.broken = true
		return
	}
	s.broken = s.rc.Flush() != nil
}

func (s *stream) send(event string, data any) {
	payload, err := json.Marshal(data)
	if err != nil {
		return
	}
	s.write("event: " + event + "\ndata: " + string(payload) + "\n\n")
}

// keepAlive sends a comment line whenever the stream has been quiet for a while. The returned
// function stops it and waits until it is really done, so nothing writes after the handler returns.
func (s *stream) keepAlive(every time.Duration) (stop func()) {
	quit := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(every)
		defer ticker.Stop()
		for {
			select {
			case <-quit:
				return
			case <-ticker.C:
				s.write(": ping\n\n")
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			close(quit)
			<-done
		})
	}
}
