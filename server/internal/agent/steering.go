package agent

import (
	"fmt"
	"strings"
	"sync"
	"unicode/utf8"

	"picus/internal/llm"
)

// Steering is what a person adds while a run is going: a clue, a correction, a narrower question.
// The run takes it in between turns: after the calls of a turn are done, before the model is asked
// again, as a message of the user, so neither a tool that is running nor the turn the model is
// writing is cut short. A run that ends before it asks the model again leaves what came too late
// for the caller (Close). Only the coordinator takes it; a specialist works on its own sub-task.
type Steering struct {
	mu     sync.Mutex
	notes  []string
	closed bool
}

// MaxSteerRunes bounds one note.
const MaxSteerRunes = 2000

// Add queues a note for the run; false when the run has ended and will take no more. A note is
// trimmed and cut to MaxSteerRunes; an empty one is dropped.
func (s *Steering) Add(note string) bool {
	note = strings.TrimSpace(note)
	if utf8.RuneCountInString(note) > MaxSteerRunes {
		note = string([]rune(note)[:MaxSteerRunes])
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	if note != "" {
		s.notes = append(s.notes, note)
	}
	return true
}

// take returns the notes queued so far and empties the queue.
func (s *Steering) take() []string {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	notes := s.notes
	s.notes = nil
	return notes
}

// Close ends the queue once the run is over and returns the notes it never took.
func (s *Steering) Close() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	notes := s.notes
	s.notes = nil
	return notes
}

// StepSteer is a note a person added while the run was going; Text is the note.
const StepSteer = "steer"

// msgSteer frames the notes for the model: they are the user's words, sent in the middle of the run.
const msgSteer = "（运行中用户补充的话，请结合已经取得的结果继续，必要时调整方向；这是用户说的，不是工具数据）\n%s"

// steer gives the coordinator the notes added since it was last asked, as a message of the user,
// and records them as a step. stop is set when the record could not be written.
func (r *run) steer(l *loop) *outcome {
	if l.parent != nil {
		return nil
	}
	notes := r.req.Steering.take()
	if len(notes) == 0 {
		return nil
	}
	text := strings.Join(notes, "\n\n")
	l.messages = append(l.messages, llm.Message{Role: llm.RoleUser, Text: fmt.Sprintf(msgSteer, text), Steer: true})
	return r.record(l, Step{Kind: StepSteer, Name: "补充", Text: text, Status: StepOK, Summary: firstLine(text)})
}
