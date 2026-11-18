package agent

import (
	"fmt"
	"time"
	"unicode/utf8"
)

// DefaultLimits gives the limits of a run of the given kind. Chat answers a person who is waiting,
// so it is held shorter; an investigation runs in the background and may dig further; a workflow
// step has at most fifteen minutes. A run also has a shared tool budget. Tool calls get up to a
// minute. Tool results are kept to a dozen KB or so because local models often
// have small context windows and a single oversized log query would otherwise crowd out everything
// else.
func DefaultLimits(kind string) Limits {
	if kind == KindWorkflow {
		return Limits{
			MaxDuration:        15 * time.Minute,
			MaxResultBytes:     12 << 10,
			ToolTimeout:        toolTimeout,
			MaxFinalRejections: DefaultFinalRejections,
		}
	}
	if kind == KindInvestigation {
		return Limits{
			MaxDuration:        15 * time.Minute,
			MaxResultBytes:     16 << 10,
			ToolTimeout:        toolTimeout,
			MaxFinalRejections: DefaultFinalRejections,
		}
	}
	return Limits{
		MaxDuration:        5 * time.Minute,
		MaxResultBytes:     12 << 10,
		ToolTimeout:        toolTimeout,
		MaxFinalRejections: DefaultFinalRejections,
	}
}

// toolTimeout is how long one tool call may take by default.
const toolTimeout = time.Minute

// Ongrid caps tool calls and HolmesGPT reserves its last model turn for an answer. Allow room
// for Picus investigations with parallel calls and specialists, with one shared cap.
const maxRunToolCalls = 96
const finalTurnReserve = time.Minute

// DefaultFinalRejections is how many calls of the final tool may be sent back unless set otherwise,
// whatever the kind. A model that can correct itself fixes what Check names (a citation that does
// not match a call, a missing field) in one or two tries; five leaves room for a few separate
// mistakes in one report, while a model that cannot fix it is stopped after a handful of turns
// instead of going round until the total time runs out.
const DefaultFinalRejections = 5

// withDefaults fills every zero (or negative) field from the defaults of the kind.
func (l Limits) withDefaults(kind string) Limits {
	d := DefaultLimits(kind)
	pickInt := func(v, def int) int {
		if v <= 0 {
			return def
		}
		return v
	}
	pickDur := func(v, def time.Duration) time.Duration {
		if v <= 0 {
			return def
		}
		return v
	}
	return Limits{
		MaxDuration:        pickDur(l.MaxDuration, d.MaxDuration),
		MaxResultBytes:     pickInt(l.MaxResultBytes, d.MaxResultBytes),
		ToolTimeout:        pickDur(l.ToolTimeout, d.ToolTimeout),
		MaxFinalRejections: pickInt(l.MaxFinalRejections, d.MaxFinalRejections),
	}
}

// truncate cuts s to at most max bytes without splitting a UTF-8 sequence.
func truncate(s string, max int) (string, bool) {
	if len(s) <= max {
		return s, false
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

// formatBytes renders a size the way the model and people read it.
func formatBytes(n int) string {
	if n < 1024 {
		return fmt.Sprintf("%d 字节", n)
	}
	return fmt.Sprintf("%.1f KB", float64(n)/1024)
}
