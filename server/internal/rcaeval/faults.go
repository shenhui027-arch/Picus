package rcaeval

import (
	"math"
	"time"
)

// Fault kinds. Each changes a physical parameter; what the data shows follows from the simulation.
const (
	fError       = "error"       // a service or datastore fails a share of its requests (Mag: probability)
	fSlow        = "slow"        // processing time multiplied (Mag: factor)
	fUnavailable = "unavailable" // refuses connections: callers fail fast
	fPool        = "pool"        // connections leak from a service's pool until none is left
	fDisk        = "disk"        // a host's data disk fills up; writes fail once it is full
	fMemory      = "memory"      // a service's heap grows until the instance is killed and restarts
	fCPU         = "cpu"         // something else on a host eats CPU (Mag: added utilisation)
	fDeploy      = "deploy"      // every instance is replaced by a new build with a defect
	fNetDelay    = "net_delay"   // an edge gets slower (Mag: added seconds each way)
	fNetLoss     = "net_loss"    // an edge drops a share of the calls (Mag: probability)
	fTraffic     = "traffic"     // an entry's traffic multiplied (Mag: factor)
	fCron        = "cron"        // a scheduled job slows a service down periodically (Mag: factor)
)

// Fault is one parameter change over time.
type Fault struct {
	Kind   string
	Target string // an ID while planning, a bare object name in the scenario
	Op     string // only this operation (span name); empty for all
	Effect string // what the new build of a deploy does: "error" or "slow"
	Shape  string // step | ramp | intermittent | periodic
	Start  time.Time
	End    time.Time // zero while still on
	Ramp   time.Duration
	Bursts [][2]time.Time // intermittent: when it is on
	Period time.Duration  // periodic: every Period, for Ramp
	Mag    float64
	Root   bool // the root cause, as opposed to noise

	Environment string // the target's environment in a twin scenario

	start, end, ramp, period float64 // seconds since the scenario start; end 0 is "never"
	bursts                   [][2]float64
}

func (f *Fault) prepare(t0 time.Time) {
	sec := func(t time.Time) float64 { return t.Sub(t0).Seconds() }
	f.start = sec(f.Start)
	if !f.End.IsZero() {
		f.end = sec(f.End)
	}
	f.ramp = f.Ramp.Seconds()
	f.period = f.Period.Seconds()
	f.bursts = nil
	for _, b := range f.Bursts {
		f.bursts = append(f.bursts, [2]float64{sec(b[0]), sec(b[1])})
	}
}

// level is how far the fault has progressed at t, from 0 (off) to 1 (fully on).
func (f *Fault) level(t float64) float64 {
	if t < f.start || f.end > 0 && t >= f.end {
		return 0
	}
	switch f.Shape {
	case "ramp":
		if f.ramp <= 0 {
			return 1
		}
		return math.Min(1, (t-f.start)/f.ramp)
	case "intermittent":
		for _, b := range f.bursts {
			if t >= b[0] && t < b[1] {
				return 1
			}
		}
		return 0
	case "periodic":
		if math.Mod(t-f.start, f.period) < f.ramp {
			return 1
		}
		return 0
	}
	return 1
}

// active tells whether the fault changes anything at some point in [from, to).
func (f *Fault) active(from, to float64) bool {
	for t := from; t < to; t += 5 {
		if f.level(t) > 0 {
			return true
		}
	}
	return false
}

// faultSet indexes the faults by target.
type faultSet struct {
	byTarget map[string][]*Fault
}

func newFaultSet(faults []*Fault) *faultSet {
	s := &faultSet{byTarget: map[string][]*Fault{}}
	for _, f := range faults {
		s.byTarget[f.Target] = append(s.byTarget[f.Target], f)
	}
	return s
}

func (s *faultSet) of(target string) []*Fault { return s.byTarget[target] }
