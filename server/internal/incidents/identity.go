package incidents

import (
	"encoding/json"
	"strings"
)

// An incident is one rule firing on one object: Picus works the object out of the alert's labels
// itself rather than leaving it to the sender's group_by, which may lump different objects into one
// group (group_by: [alertname]) or split one object's alerts apart (every label). An explicit
// incident_key label still wins; an alert whose object cannot be told merges the old way.

// Object kinds, most specific first. The first kind whose label an alert carries is its object.
const (
	ObjectPod      = "pod"
	ObjectWorkload = "workload"
	ObjectService  = "service"
	ObjectHost     = "host"
	ObjectInstance = "instance"
	ObjectDevice   = "device"
)

// objectLabels lists, in order, the labels that name each kind of object. "job" is not among them:
// it names a scrape job, a group of targets, not one object.
var objectLabels = []struct {
	kind   string
	labels []string
	scoped bool // the name is unique within a namespace only
}{
	{ObjectPod, []string{"pod", "pod_name"}, true},
	{ObjectWorkload, []string{"deployment", "statefulset", "daemonset"}, true},
	{ObjectService, []string{"service", "service_name"}, false},
	{ObjectHost, []string{"host", "hostname", "host_name", "nodename", "node"}, false},
	{ObjectInstance, []string{"instance"}, false},
	{ObjectDevice, []string{"device"}, false},
}

// Object is what an alert points at.
type Object struct {
	Kind string `json:"kind"` // one of the Object kinds
	Name string `json:"name"` // as the label gives it (with its namespace for a scoped kind)
}

// Key identifies the object across alerts: kind and name, the name lower case.
func (o Object) Key() string {
	if o.Kind == "" {
		return ""
	}
	return o.Kind + ":" + strings.ToLower(o.Name)
}

// objectOf works out what the labels point at; Kind is empty when nothing tells.
func objectOf(labels map[string]string) Object {
	for _, k := range objectLabels {
		for _, label := range k.labels {
			value := strings.TrimSpace(labels[label])
			if value == "" {
				continue
			}
			if k.scoped {
				if ns := strings.TrimSpace(labels["namespace"]); ns != "" {
					value = ns + "/" + value
				}
			}
			return Object{Kind: k.kind, Name: value}
		}
	}
	return Object{}
}

// ruleOf names the alert rule; empty when the alert carries no name.
func ruleOf(labels map[string]string) string { return strings.TrimSpace(labels["alertname"]) }

// identityKey is the group key of an incident about one rule on one object; empty when either is unknown.
func identityKey(rule string, object Object) string {
	if rule == "" || object.Kind == "" {
		return ""
	}
	encoded, _ := json.Marshal([]string{rule, object.Key()})
	return "obj:" + string(encoded)
}

// commonLabels are the labels every alert carries with the same value.
func commonLabels(alerts []webhookAlert) map[string]string {
	out := map[string]string{}
	for i, alert := range alerts {
		if i == 0 {
			for k, v := range alert.Labels {
				out[k] = v
			}
			continue
		}
		for k, v := range out {
			if alert.Labels[k] != v {
				delete(out, k)
			}
		}
	}
	return out
}
