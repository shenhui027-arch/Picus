package incidents

import (
	"encoding/json"
	"sort"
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
	Status      string            `json:"status"` // "firing" or "resolved"
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	StartsAt    time.Time         `json:"startsAt"`
	EndsAt      time.Time         `json:"endsAt"` // zero time while firing
	Fingerprint string            `json:"fingerprint"`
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
	key       string
	legacyKey string
	alerts    []webhookAlert
	// Set when the incident is about one rule on one object (identity.go).
	rule   string
	object Object
	// identity is the rule-and-object key of a group routed to an incident opened under an older key
	// (key): it goes there only while that incident is still going on.
	identity string
}

// router finds, for an alert about a known object, the incident opened before the identity upgrade
// that still holds it, firing, under one of the older keys; "" when there is none.
type router func(alert webhookAlert, olderKeys []string) (string, error)

// groups splits the body by group key, keeping the order alerts arrived in. An alert about a known
// object goes by its rule and object; route sends it to an older incident that still holds it, so
// incidents opened before the upgrade finish under their old key.
func (p webhookPayload) groups(route router) ([]alertGroup, error) {
	var groups []alertGroup
	index := map[string]int{}
	for _, alert := range p.Alerts {
		g := alertGroup{key: p.groupKey(alert), legacyKey: p.legacyGroupKey(alert)}
		if alert.Labels["incident_key"] == "" {
			rule := ruleOf(alert.Labels)
			if identity := identityKey(rule, alert.Labels); identity != "" {
				older := []string{g.key, g.legacyKey}
				g.key, g.legacyKey, g.rule, g.object = identity, identity, rule, objectOf(alert.Labels)
				if route != nil {
					key, err := route(alert, older)
					if err != nil {
						return nil, err
					}
					if key != "" {
						g.key, g.legacyKey, g.identity = key, older[1], identity
					}
				}
			}
		}
		// Alerts about different objects routed to one older incident stay apart: should that incident
		// be gone by the time they are applied, each goes by its own rule and object.
		at := g.key
		if g.identity != "" {
			at += "\x00" + g.identity
		}
		i, ok := index[at]
		if !ok {
			i = len(groups)
			index[at] = i
			groups = append(groups, g)
		}
		groups[i].alerts = append(groups[i].alerts, alert)
	}
	return groups, nil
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

// legacyGroupKey is only a fallback for unclosed incidents opened before the key encoding upgrade.
func (p webhookPayload) legacyGroupKey(alert webhookAlert) string {
	key := alert.Labels["incident_key"]
	if key == "" {
		labels := p.GroupLabels
		if len(labels) == 0 {
			labels = alert.Labels
		}
		names := make([]string, 0, len(labels))
		for name := range labels {
			names = append(names, name)
		}
		sort.Strings(names)
		parts := make([]string, len(names))
		for i, name := range names {
			parts[i] = name + "=" + labels[name]
		}
		key = strings.Join(parts, ",")
	}
	// Disable legacy fallback when the old key could match an incident created with the new encoding.
	if strings.HasPrefix(key, "key:") || strings.HasPrefix(key, "{") {
		return p.groupKey(alert)
	}
	return key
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

func (a webhookAlert) service() string {
	if service := a.Labels["service"]; service != "" {
		return service
	}
	return a.Labels["job"]
}

// title of the incident the alert opens. An incident about one object takes the alert's own
// summary: the body may hold alerts about other objects too.
func (p webhookPayload) title(g alertGroup, alert webhookAlert) string {
	if g.object.Kind != "" {
		return firstNonEmpty(alert.Annotations["summary"], alert.name())
	}
	return firstNonEmpty(p.CommonAnnotations["summary"], alert.Annotations["summary"], alert.name())
}

func (p webhookPayload) description(g alertGroup, alert webhookAlert) string {
	if g.object.Kind != "" {
		return alert.Annotations["description"]
	}
	return firstNonEmpty(p.CommonAnnotations["description"], alert.Annotations["description"])
}

// labels of the incident: those its alerts share; the body's common labels when merging the old way.
func (p webhookPayload) labels(g alertGroup) map[string]string {
	if g.object.Kind != "" {
		return commonLabels(g.alerts)
	}
	return p.CommonLabels
}

// firedText is the timeline line for an alert that starts firing.
func (a webhookAlert) firedText() string {
	if summary := a.Annotations["summary"]; summary != "" {
		return a.name() + " 触发：" + summary
	}
	return a.name() + " 触发"
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}
