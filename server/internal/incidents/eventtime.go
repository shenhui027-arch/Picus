package incidents

import (
	"context"
	"time"

	v1 "github.com/prometheus/client_golang/api/prometheus/v1"
)

// AlertRules reads the alerting rules Prometheus has loaded (the telemetry module).
type AlertRules interface {
	AlertRules(ctx context.Context) ([]v1.RuleGroup, error)
}

// ruleDelayTTL is how long the rules' pending durations are used before they are read again.
const ruleDelayTTL = 5 * time.Minute

// ruleDelayTimeout bounds one read of the rules during fusion.
const ruleDelayTimeout = 3 * time.Second

type ruleDelays struct {
	read   time.Time
	delays map[string]time.Duration
}

// UseAlertRules lets fusion place each alert at the time its condition began: an alert fires
// only after its rule's `for` has passed, so startsAt is that much later than the event itself.
func (s *Service) UseAlertRules(r AlertRules) { s.alertRules = r }

// UseRuleDelays fixes the pending duration of each rule (tests, evaluation).
func (s *Service) UseRuleDelays(delays map[string]time.Duration) {
	s.delays.Store(&ruleDelays{read: time.Now().Add(100 * 365 * 24 * time.Hour), delays: delays})
}

// ruleDelays returns each rule's pending duration, reading Prometheus again when the last read is
// stale. A failed read keeps what was read before and is not retried before the TTL passes.
func (s *Service) ruleDelays(ctx context.Context) map[string]time.Duration {
	cached := s.delays.Load()
	if cached != nil && time.Since(cached.read) < ruleDelayTTL || s.alertRules == nil {
		if cached == nil {
			return nil
		}
		return cached.delays
	}
	ctx, cancel := context.WithTimeout(ctx, ruleDelayTimeout)
	defer cancel()
	groups, err := s.alertRules.AlertRules(ctx)
	next := &ruleDelays{read: time.Now()}
	if err != nil {
		s.log.Warn("read alert rules for event times", "error", err)
		if cached != nil {
			next.delays = cached.delays
		}
	} else {
		next.delays = delaysOf(groups)
	}
	s.delays.Store(next)
	return next.delays
}

// cachedRuleDelays is what was last read, without reading again: for callers inside a transaction.
func (s *Service) cachedRuleDelays() map[string]time.Duration {
	if cached := s.delays.Load(); cached != nil {
		return cached.delays
	}
	return nil
}

// delaysOf maps each alert name to its rule's pending duration. A name defined more than once
// takes the shortest, so an event is never placed earlier than any of its rules allows.
func delaysOf(groups []v1.RuleGroup) map[string]time.Duration {
	out := map[string]time.Duration{}
	for _, g := range groups {
		for _, raw := range g.Rules {
			rule, ok := raw.(v1.AlertingRule)
			if !ok || rule.Name == "" {
				continue
			}
			d := time.Duration(rule.Duration * float64(time.Second))
			if prev, seen := out[rule.Name]; !seen || d < prev {
				out[rule.Name] = d
			}
		}
	}
	return out
}

// eventAt is when the alert's condition began: its start less its rule's pending duration.
func (f fuser) eventAt(it *fusionItem) time.Time {
	return it.StartedAt.Add(-f.delays[ruleOf(it.Labels)])
}
