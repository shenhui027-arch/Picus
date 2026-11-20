package agent

import (
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"
)

// memoryRecord keeps the record of runs in the process instead of the database, for an Engine that
// runs without one (an evaluation run from the command line). It keeps what the database would:
// the steps as they are begun and updated, with the same IDs, sequence numbers and refs.
type memoryRecord struct {
	mu       sync.Mutex
	nextRun  int64
	nextStep int64
	steps    map[int64][]Step // by run, in the order they were begun
}

// errMemory is what an Engine without a database (NewMemory) answers what only the database keeps.
var errMemory = errors.New("agent: an engine without a database (NewMemory) keeps only the steps of its runs")

// NewMemory returns an Engine that keeps the record of its runs in memory only: nothing is written
// to a database, and Steps and Step read back what this process recorded. Only Run, Steps and Step
// are meant for it; it is for evaluations, which must not leave runs in the product's record.
func NewMemory(log *slog.Logger) *Engine {
	e := New(nil, log)
	e.mem = &memoryRecord{steps: map[int64][]Step{}}
	return e
}

func (m *memoryRecord) insertRun() int64 {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextRun++
	return m.nextRun
}

func (m *memoryRecord) insertStep(s *Step) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextStep++
	s.ID = m.nextStep
	m.steps[s.RunID] = append(m.steps[s.RunID], *s)
}

func (m *memoryRecord) updateStep(s Step) {
	m.mu.Lock()
	defer m.mu.Unlock()
	steps := m.steps[s.RunID]
	for i := range steps {
		if steps[i].ID == s.ID {
			if s.Usage != nil {
				u := *s.Usage
				s.Usage = &u
			}
			if s.Reasoning != nil {
				r := *s.Reasoning
				s.Reasoning = &r
			}
			if s.Span != nil {
				span := *s.Span
				s.Span = &span
			}
			s.Targets = cloneTargets(s.Targets)
			steps[i] = s
			return
		}
	}
}

func cloneTargets(targets []Target) []Target {
	targets = slices.Clone(targets)
	for i := range targets {
		targets[i].Labels = maps.Clone(targets[i].Labels)
	}
	return targets
}

// list returns the steps of a run as the database lists them: the whole result only for a
// concluded step, and no reasoning.
func (m *memoryRecord) list(runID int64) []Step {
	m.mu.Lock()
	defer m.mu.Unlock()
	steps := slices.Clone(m.steps[runID])
	slices.SortFunc(steps, func(a, b Step) int { return a.Seq - b.Seq })
	for i := range steps {
		if !steps[i].Concluded {
			steps[i].FullResult = ""
		}
		steps[i].Targets = cloneTargets(steps[i].Targets)
		steps[i].Reasoning = nil
	}
	return steps
}

func (m *memoryRecord) step(id int64) (Step, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, steps := range m.steps {
		for _, s := range steps {
			if s.ID == id {
				s.Targets = cloneTargets(s.Targets)
				return s, true
			}
		}
	}
	return Step{}, false
}

// Forget drops what the memory record holds of a run; nothing for an Engine with a database.
func (e *Engine) Forget(runID int64) {
	if e.mem == nil {
		return
	}
	e.mem.mu.Lock()
	delete(e.mem.steps, runID)
	e.mem.mu.Unlock()
}
