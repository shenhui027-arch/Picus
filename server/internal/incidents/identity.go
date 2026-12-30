package incidents

import (
	"cmp"
	"encoding/json"
	"maps"
	"net"
	"net/url"
	"slices"
	"strings"
	"unicode/utf8"
)

// An incident is one rule firing on one object: Picus works the object out of the alert's labels
// itself rather than leaving it to the sender's group_by, which may lump different objects into one
// group (group_by: [alertname]) or split one object's alerts apart (every label). An explicit
// incident_key label still wins; an alert whose object cannot be told merges the old way.

// Object kinds, most specific first. The first kind whose label an alert carries is its object.
const (
	ObjectPod       = "pod"
	ObjectWorkload  = "workload"
	ObjectService   = "service"
	ObjectContainer = "container"
	ObjectProcess   = "process"
	ObjectUnit      = "unit"
	ObjectHost      = "host"
	ObjectInstance  = "instance"
	ObjectDevice    = "device"
)

// objectLabels lists, in order, the labels that name each kind of object. "job" is not among them:
// it names a scrape job, a group of targets, not one object.
var objectLabels = []struct {
	kind       string
	labels     []string
	scoped     bool // the name is unique within a namespace only
	hostScoped bool // the name is unique within a host only
}{
	{ObjectPod, []string{"pod", "pod_name"}, true, false},
	{ObjectWorkload, []string{"deployment", "statefulset", "daemonset"}, true, false},
	{ObjectService, []string{"service", "service_name"}, true, false},
	{ObjectContainer, []string{"container"}, true, true},
	{ObjectProcess, []string{"groupname"}, false, true},
	{ObjectUnit, []string{"unit"}, false, true},
	{ObjectHost, []string{"host", "hostname", "host_name", "nodename", "node"}, false, false},
	{ObjectInstance, []string{"instance"}, false, false},
	{ObjectDevice, []string{"device"}, false, false},
}

const (
	clusterLabel               = "cluster"
	namespaceLabel             = "namespace"
	serviceNamespaceLabel      = "service_namespace"
	deploymentEnvironmentLabel = "deployment_environment"
)

// scopeLabels scope an object's name: the same name in another of any of them is another object.
var scopeLabels = []string{clusterLabel, namespaceLabel, serviceNamespaceLabel, deploymentEnvironmentLabel}

// IsObjectLabel reports whether label names an object included in ObjectNames.
func IsObjectLabel(label string) bool {
	for _, k := range objectLabels {
		if k.kind != ObjectDevice && slices.Contains(k.labels, label) {
			return true
		}
	}
	return false
}

// IsScopeLabel reports whether label scopes an object name.
func IsScopeLabel(label string) bool { return slices.Contains(scopeLabels, label) }

// Scope is where an object lives, from the scope labels an alert carries ("" when it carries none).
type Scope struct {
	Cluster, Namespace, ServiceNamespace, Environment string
}

// ScopeOf reads the scope labels carried by an alert.
func ScopeOf(labels map[string]string) Scope {
	return Scope{
		Cluster:          strings.TrimSpace(labels[clusterLabel]),
		Namespace:        strings.TrimSpace(labels[namespaceLabel]),
		ServiceNamespace: strings.TrimSpace(labels[serviceNamespaceLabel]),
		Environment:      strings.TrimSpace(labels[deploymentEnvironmentLabel]),
	}
}

// ServiceLabels returns the nonempty service scope labels.
func (s Scope) ServiceLabels() map[string]string {
	labels := map[string]string{}
	if s.ServiceNamespace != "" {
		labels[serviceNamespaceLabel] = s.ServiceNamespace
	}
	if s.Environment != "" {
		labels[deploymentEnvironmentLabel] = s.Environment
	}
	return labels
}

// Object is what an alert points at.
type Object struct {
	Kind string `json:"kind"` // one of the Object kinds
	Name string `json:"name"` // label name with its host and namespace when scoped
}

// Key identifies the object across alerts: kind and name, the name lower case.
func (o Object) Key() string {
	if o.Kind == "" {
		return ""
	}
	return o.Kind + ":" + strings.ToLower(o.Name)
}

// objectPart is one kind of object an alert names, by the first label of that kind it carries.
type objectPart struct {
	kind  string
	value string // label name with its host when scoped, without any namespace
}

// objectParts lists every kind of object the labels name, most specific first.
func objectParts(labels map[string]string) []objectPart {
	var out []objectPart
	instanceIsEndpoint := false
	for _, k := range objectLabels {
		if k.kind == ObjectInstance && instanceIsEndpoint {
			continue
		}
		// A container in a pod is part of that pod's alert, not a separate object.
		if k.kind == ObjectContainer && len(out) > 0 && out[0].kind == ObjectPod {
			continue
		}
		for _, label := range k.labels {
			if value := strings.TrimSpace(labels[label]); value != "" {
				if k.hostScoped {
					host := cmp.Or(strings.TrimSpace(labels["instance"]), strings.TrimSpace(labels["host_name"]), strings.TrimSpace(labels["node"]))
					if host != "" {
						value = url.PathEscape(host) + "/" + value
					}
				}
				out = append(out, objectPart{kind: k.kind, value: value})
				if k.kind == ObjectPod || k.kind == ObjectWorkload || k.kind == ObjectHost {
					instanceIsEndpoint = true
				}
				break
			}
		}
	}
	return out
}

// ObjectNames lists the names that identify what the labels point at, for telling whether a tool's
// result names the object: the first value of each kind of object label (device excepted: its names,
// like sda or eth0, recur on every machine), the host of an instance given as host:port, and the
// segments of object (the display name, "host/name" for a host-scoped object). Names shorter than
// three characters are left out, as a short name is found by chance in text; lower case, each once,
// in that order.
func ObjectNames(labels map[string]string, object string) []string {
	return objectNames(labels, object, 3)
}

// ExactObjectNames is ObjectNames with short names kept (db, ab), for comparing names one to one
// rather than finding them in text.
func ExactObjectNames(labels map[string]string, object string) []string {
	return objectNames(labels, object, 1)
}

func objectNames(labels map[string]string, object string, minRunes int) []string {
	var names []string
	seen := map[string]bool{}
	add := func(name string) {
		name = strings.ToLower(strings.TrimSpace(name))
		if utf8.RuneCountInString(name) >= minRunes && !seen[name] {
			names = append(names, name)
			seen[name] = true
		}
	}
	for _, k := range objectLabels {
		if k.kind == ObjectDevice {
			continue
		}
		for _, label := range k.labels {
			if value := strings.TrimSpace(labels[label]); value != "" {
				add(value)
				if k.kind == ObjectInstance {
					if host, _, err := net.SplitHostPort(value); err == nil {
						add(host)
					}
				}
				break
			}
		}
	}
	for _, segment := range strings.Split(object, "/") {
		add(segment)
	}
	return names
}

func scopedKind(kind string) bool {
	for _, k := range objectLabels {
		if k.kind == kind {
			return k.scoped
		}
	}
	return false
}

// objectOf works out what the labels point at: the most specific object they name. Kind is empty
// when nothing tells.
func objectOf(labels map[string]string) Object {
	parts := objectParts(labels)
	if len(parts) == 0 {
		return Object{}
	}
	value := parts[0].value
	if scopedKind(parts[0].kind) {
		if ns := strings.TrimSpace(labels[namespaceLabel]); ns != "" {
			value = ns + "/" + value
		}
	}
	return Object{Kind: parts[0].kind, Name: value}
}

// bareName is the object's name without the namespace objectOf put in front of it.
func bareName(o Object, labels map[string]string) string {
	if ns := strings.TrimSpace(labels[namespaceLabel]); ns != "" && scopedKind(o.Kind) {
		return strings.TrimPrefix(o.Name, ns+"/")
	}
	return o.Name
}

// ruleOf names the alert rule; empty when the alert carries no name.
func ruleOf(labels map[string]string) string { return strings.TrimSpace(labels["alertname"]) }

// identityKey is the group key of an incident about one rule on one object; empty when either is
// unknown. It holds the scope the alert is in and every kind of object it names, not
// only the most specific: a coarse label (an exporter's own service label, say) shared by alerts
// about different machines must not make them one incident.
func identityKey(rule string, labels map[string]string) string {
	parts := objectParts(labels)
	if rule == "" || len(parts) == 0 {
		return ""
	}
	fields := []string{rule}
	for _, scope := range scopeLabels {
		if v := strings.TrimSpace(labels[scope]); v != "" {
			fields = append(fields, scope+"="+strings.ToLower(v))
		}
	}
	for _, p := range parts {
		fields = append(fields, p.kind+"="+strings.ToLower(p.value))
	}
	encoded, _ := json.Marshal(fields)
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

// Severity is a routing label, not part of the object's identity. Seed it from the
// accepted opening alert, even if a mixed batch has no common severity. countFiring
// then keeps the raw label of the highest severity accepted in this round.
func openingLabels(shared map[string]string, alert webhookAlert) map[string]string {
	labels := orEmpty(maps.Clone(shared))
	if severity := alert.Labels["severity"]; severity != "" {
		labels["severity"] = severity
	} else {
		delete(labels, "severity")
	}
	return labels
}
