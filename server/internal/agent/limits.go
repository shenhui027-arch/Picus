package agent

import (
	"fmt"
	"time"
	"unicode/utf8"
)

// DefaultLimits gives the limits of a run of the given kind. Chat answers a person who is waiting,
// so it is held shorter; an investigation runs in the background and may dig further. Workflow
// analysis has fewer turns and tool calls, with at most fifteen minutes for the step. Tool results
// are kept to a dozen KB or so because local models often have small context windows and a single
// oversized log query would otherwise crowd out everything else. MaxSteps counts the turns of the
// specialists too.
func DefaultLimits(kind string) Limits {
	if kind == KindWorkflow {
		return Limits{
			MaxSteps:               12,
			MaxToolCalls:           16,
			MaxFinalAttempts:       3,
			MaxSpecialistToolCalls: 6,
			MaxDuration:            15 * time.Minute,
			MaxResultBytes:         12 << 10,
			ToolTimeout:            30 * time.Second,
			ModelTimeout:           2 * time.Minute,
			SpecialistSteps:        6,
		}
	}
	if kind == KindInvestigation {
		return Limits{
			MaxSteps:               20,
			MaxToolCalls:           24,
			MaxFinalAttempts:       3,
			MaxSpecialistToolCalls: 6,
			MaxDuration:            15 * time.Minute,
			MaxResultBytes:         16 << 10,
			ToolTimeout:            45 * time.Second,
			ModelTimeout:           3 * time.Minute,
			SpecialistSteps:        8,
		}
	}
	return Limits{
		MaxSteps:               16,
		MaxToolCalls:           20,
		MaxFinalAttempts:       3,
		MaxSpecialistToolCalls: 6,
		MaxDuration:            5 * time.Minute,
		MaxResultBytes:         12 << 10,
		ToolTimeout:            30 * time.Second,
		ModelTimeout:           2 * time.Minute,
		SpecialistSteps:        6,
	}
}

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
		MaxSteps:               pickInt(l.MaxSteps, d.MaxSteps),
		MaxToolCalls:           pickInt(l.MaxToolCalls, d.MaxToolCalls),
		MaxFinalAttempts:       pickInt(l.MaxFinalAttempts, d.MaxFinalAttempts),
		MaxSpecialistToolCalls: pickInt(l.MaxSpecialistToolCalls, d.MaxSpecialistToolCalls),
		MaxDuration:            pickDur(l.MaxDuration, d.MaxDuration),
		MaxResultBytes:         pickInt(l.MaxResultBytes, d.MaxResultBytes),
		ToolTimeout:            pickDur(l.ToolTimeout, d.ToolTimeout),
		ModelTimeout:           pickDur(l.ModelTimeout, d.ModelTimeout),
		SpecialistSteps:        pickInt(l.SpecialistSteps, d.SpecialistSteps),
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
