package incidents

import (
	"cmp"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

// webhookPayload is the part of an Alertmanager webhook (version 4) body this module reads.
type webhookPayload struct {
	GroupLabels       map[string]string `json:"groupLabels"`
	CommonLabels      map[string]string `json:"commonLabels"`
	CommonAnnotations map[string]string `json:"commonAnnotations"`
	Alerts            []webhookAlert    `json:"alerts"`
}

type webhookAlert struct {
	Status       string            `json:"status"` // "firing" or "resolved"
	Labels       map[string]string `json:"labels"`
	Annotations  map[string]string `json:"annotations"`
	StartsAt     time.Time         `json:"startsAt"`
	EndsAt       time.Time         `json:"endsAt"` // zero time while firing
	Fingerprint  string            `json:"fingerprint"`
	reconciledAt *time.Time
}

// clockSkew is how far ahead of Picus a sender's clock may run before its startsAt is not believed.
const clockSkew = time.Minute

// startedAt is when an incident the alert opens started: its startsAt, or the time it was received
// when startsAt lies in the future, so neither the incident nor its investigation window starts
// later than now. The reported startsAt stays on the alert (incident_alerts.starts_at).
func (a webhookAlert) startedAt(received time.Time) time.Time {
	if a.StartsAt.After(received.Add(clockSkew)) {
		return received
	}
	return a.StartsAt
}

// alertGroup is the alerts of one webhook body that merge into the same incident.
type alertGroup struct {
	key    string
	alerts []webhookAlert
	// Set when the incident is about one rule on one object (identity.go).
	rule   string
	object Object
}

// groups splits the body by group key. Business times are checked against the
// database receipt time once the group is locked.
func (p webhookPayload) groups() []alertGroup {
	var groups []alertGroup
	index := map[string]int{}
	for _, alert := range p.Alerts {
		g := alertGroup{key: p.groupKey(alert)}
		if alert.Labels["incident_key"] == "" {
			rule := ruleOf(alert.Labels)
			if identity := identityKey(rule, alert.Labels); identity != "" {
				g.key, g.rule, g.object = identity, rule, objectOf(alert.Labels)
			}
		}
		i, ok := index[g.key]
		if !ok {
			i = len(groups)
			index[g.key] = i
			groups = append(groups, g)
		}
		groups[i].alerts = append(groups[i].alerts, alert)
	}
	return groups
}

// orderReported puts every generation before later starts, including a recovery
// that is the only delivery of its generation. Unknown times and reconciler
// observations retain their position and cannot establish a gap.
func (g alertGroup) orderReported(received time.Time) {
	start := 0
	for i := 0; i <= len(g.alerts); i++ {
		if i < len(g.alerts) && g.alerts[i].reportedTimes(received) {
			continue
		}
		slices.SortStableFunc(g.alerts[start:i], func(a, b webhookAlert) int {
			if c := a.StartsAt.Truncate(time.Microsecond).Compare(b.StartsAt.Truncate(time.Microsecond)); c != 0 {
				return c
			}
			return cmp.Compare(a.Status, b.Status) // firing before resolved at the same start
		})
		start = i + 1
	}
}

func (a webhookAlert) reportedTimes(received time.Time) bool {
	return a.reconciledAt == nil && !a.StartsAt.IsZero() && !a.StartsAt.After(received.Add(clockSkew)) &&
		(a.Status != "resolved" || a.hasReportedEnd(received) && !a.EndsAt.Before(a.StartsAt))
}

// groupKey honours an explicit incident_key label; otherwise Alertmanager's group_by decides,
// through the body's groupLabels, which alerts become one incident.
func (p webhookPayload) groupKey(alert webhookAlert) string {
	if key := alert.Labels["incident_key"]; key != "" {
		return "key:" + key
	}
	if len(p.GroupLabels) > 0 {
		return joinLabels(p.GroupLabels)
	}
	return joinLabels(alert.Labels)
}

func joinLabels(labels map[string]string) string {
	encoded, _ := json.Marshal(labels)
	return string(encoded)
}

// severity maps the severity label to P1..P4; "P1" sorts before "P4", so the most severe of
// two is the smaller string.
func (a webhookAlert) severity() string { return SeverityOf(a.Labels["severity"]) }

// SeverityOf maps an alert's severity label to the incident severity P1..P4 it raises.
func SeverityOf(label string) string {
	switch strings.ToLower(label) {
	case "critical", "page", "p1":
		return "P1"
	case "error", "high", "major", "p2":
		return "P2"
	case "info", "none", "p4":
		return "P4"
	default:
		return "P3"
	}
}

func (a webhookAlert) name() string {
	if name := a.Labels["alertname"]; name != "" {
		return name
	}
	return "告警"
}

// service of the alert: its service label, else its job, else the component family an alert of the
// anomaly rule pack names (a backlog of a Kafka consumer group is about the kafka service).
func (a webhookAlert) service() string {
	return cmp.Or(a.Labels["service"], a.Labels["job"], a.Labels["component"])
}

// title of the incident the alert opens. An incident about one object takes the alert's own
// summary: the body may hold alerts about other objects too. Whitespace in the title is normalized.
func (p webhookPayload) title(g alertGroup, alert webhookAlert) string {
	s := cmp.Or(alert.Annotations["summary"], alert.name())
	if g.object.Kind == "" {
		s = cmp.Or(p.CommonAnnotations["summary"], s)
	}
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return alert.name()
	}
	return s
}

func (p webhookPayload) description(g alertGroup, alert webhookAlert) string {
	if g.object.Kind != "" {
		return alert.Annotations["description"]
	}
	return cmp.Or(p.CommonAnnotations["description"], alert.Annotations["description"])
}

// labels of the incident are shared by its alerts, or taken from the body for a group without an object.
func (p webhookPayload) labels(g alertGroup) map[string]string {
	if g.object.Kind != "" {
		return commonLabels(g.alerts)
	}
	return p.CommonLabels
}

// endedAt is when the recovered alert ended: its endsAt, or the time the recovery was received when
// endsAt is missing or lies in the future (as startedAt).
func (a webhookAlert) endedAt(received time.Time) time.Time {
	if a.hasReportedEnd(received) {
		return a.EndsAt
	}
	return received
}

func (a webhookAlert) hasReportedEnd(received time.Time) bool {
	return !a.EndsAt.IsZero() && !a.EndsAt.After(received.Add(clockSkew))
}
