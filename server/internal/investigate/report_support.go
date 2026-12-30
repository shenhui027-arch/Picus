package investigate

import (
	"cmp"
	"regexp"
	"slices"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/incidents"
)

// EvidenceScope binds an observation to a conclusion. Unknown metadata on an
// older recording is distinct from evidence explicitly about another object
// or time. Only the original call can establish either.
type EvidenceScope struct {
	names      []string
	labels     map[string]string
	namespace  string
	start, end time.Time
	instance   string
	service    string
	hostName   *regexp.Regexp
}

func incidentScope(inc incidents.Incident) EvidenceScope {
	ns, object := evidenceObject(cmp.Or(inc.Object, inc.Service), inc.ObjectKind)
	scope := EvidenceScope{
		names: incidents.ExactObjectNames(inc.Labels, object), labels: inc.Labels,
		namespace: cmp.Or(strings.TrimSpace(inc.Labels["namespace"]), ns), start: inc.StartedAt,
	}
	if end := cmp.Or(inc.ResolvedAt, inc.ClosedAt); end != nil {
		scope.end = *end
	}
	scope.setInstance(object)
	return scope
}

func evidenceObject(name, kind string) (namespace, object string) {
	name = strings.TrimSpace(name)
	// Containers and devices have host/name display names. For namespaced
	// resources the prefix is a constraint, never an alternative object.
	if ns, bare, ok := strings.Cut(name, "/"); ok && kind != incidents.ObjectContainer && kind != incidents.ObjectDevice {
		return ns, strings.ToLower(bare)
	}
	return "", strings.ToLower(name)
}

func (s *EvidenceScope) setInstance(object string) {
	s.service, s.instance, s.hostName = "", "", nil
	service, _, ok := strings.Cut(object, "@")
	if !ok || service == "" {
		return
	}
	if at := instanceOf(object, service); at != "" {
		s.service, s.instance = service, at
		host, port, _ := strings.Cut(at, ":")
		// A legacy result can name just the host. An explicit service or
		// port must agree, including at the end of a longer endpoint.
		endpoint := `(?:` + regexp.QuoteMeta(service) + `@)?` + regexp.QuoteMeta(host) + `(?::` + cmp.Or(port, `[0-9]{1,5}`) + `)?`
		s.hostName = regexp.MustCompile(`(?i)(^|[^A-Za-z0-9._@-])` + endpoint + `($|[^A-Za-z0-9._:-]|\.[^A-Za-z0-9])`)
	}
}

// ReportEvidenceScope uses the current episode even when the draft omits its
// window. A draft may narrow that episode but cannot move it to an older one.
// An explicit root may be a dependency, while no_fault concerns the alert itself.
func (b Setup) ReportEvidenceScope(r Report, steps []agent.Step) EvidenceScope {
	scope := incidentScope(b.Incident)
	scope.start = anchor(b.Incident, b.Timeline)
	if !scope.start.IsZero() {
		scope.start = scope.start.Add(-max(b.RuleWait, 0))
	}
	if scope.end.IsZero() && !b.Started.IsZero() {
		scope.end = b.Started
		for _, step := range steps {
			if end := step.StartedAt.Add(time.Duration(step.DurationMS) * time.Millisecond); end.After(scope.end) {
				scope.end = end
			}
		}
	}
	if scope.start.IsZero() || len(scope.names) == 0 {
		// A standalone replay may have only the RCA result for context.
		// Use the same ranking as refutation, even after an empty follow-up.
		call := compareWithCandidates(submission{Conclusion: conclusionRootCause}, steps).topCall
		if call.ref == "" {
			for step := range candidateCalls(steps) {
				call = readCandidateCall(step)
				break
			}
		}
		if scope.start.IsZero() && call.window != nil {
			scope.start = call.window[0]
			if scope.end.IsZero() || call.window[1].Before(scope.end) {
				scope.end = call.window[1]
			}
		}
		if len(scope.names) == 0 {
			scope.names = incidents.ExactObjectNames(nil, call.alertService)
		}
	}
	if r.WindowStart != nil && r.WindowStart.After(scope.start) {
		scope.start = *r.WindowStart
	}
	if r.WindowEnd != nil && (scope.end.IsZero() || r.WindowEnd.Before(scope.end)) {
		scope.end = *r.WindowEnd
	}
	kind := ""
	if sameObject(r.Object, b.Incident.Object) {
		kind = b.Incident.ObjectKind
	}
	ns, object := evidenceObject(r.Object, kind)
	if object != "" && (r.NoFault == "" || len(scope.names) == 0) {
		scope.setInstance(object)
		if !slices.Contains(scope.names, object) && !slices.Contains(scope.names, scope.service) ||
			ns != "" && scope.namespace != "" && ns != scope.namespace {
			// A dependency need not share the alert's host or namespace.
			scope.labels = nil
			scope.namespace = ""
		}
		scope.namespace = cmp.Or(ns, scope.namespace)
		scope.names = incidents.ExactObjectNames(nil, object)
		if from, to, ok := strings.Cut(strings.ReplaceAll(object, "->", "→"), "→"); ok {
			scope.names = []string{strings.TrimSpace(from), strings.TrimSpace(to)}
		}
	}
	return scope
}

func (s EvidenceScope) overlaps(span *agent.Span) bool {
	if !s.end.IsZero() && s.end.Before(s.start) {
		return false
	}
	return span == nil || !span.End.Before(span.Start) &&
		(s.end.IsZero() || !span.Start.After(s.end)) &&
		!span.End.Before(s.start)
}

// Supports returns whether the source can support the conclusion and whether
// this is checkable. Missing metadata can preserve an older observation, but
// cannot count as a verified match in evaluation.
func (s EvidenceScope) Supports(source agent.Step) (compatible, known bool) {
	if !source.Citable() || !observes(source) || !s.overlaps(source.Span) {
		return false, true
	}
	if len(source.Targets) == 0 || len(s.names) == 0 {
		// An instance still needs a witness in this very citation, never an
		// unrelated call, an argument, a candidate list or a page heading.
		if s.hostName != nil && !s.hostName.MatchString(cmp.Or(source.ResultContent(), source.Result)) {
			return false, true
		}
		return true, false
	}
	matched, scoped := s.matchTargets(source.Targets)
	if !matched {
		return false, true
	}
	return true, scoped && source.Span != nil && !s.start.IsZero() && !s.end.IsZero()
}

func (s EvidenceScope) matches(targets []agent.Target) bool {
	matched, _ := s.matchTargets(targets)
	return matched
}

// All required dimensions must belong to the same matching object. A missing
// key is unknown, while a present key (including "") is an exact constraint.
func (s EvidenceScope) matchTargets(targets []agent.Target) (matched, scoped bool) {
	expected := make(map[string]string)
	for key, value := range s.labels {
		// OTel's service instance is independent of the Prometheus scrape target.
		if (incidents.IsScopeLabel(key) || key == "service_instance_id") && strings.TrimSpace(value) != "" {
			expected[key] = strings.TrimSpace(value)
		}
	}
	if s.namespace != "" {
		expected["namespace"] = s.namespace
	}
nextTarget:
	for _, target := range targets {
		complete := true
		for key, want := range expected {
			got, present := target.Labels[key]
			if !present {
				complete = false
			} else if strings.TrimSpace(got) != want {
				continue nextTarget
			}
		}
		if s.matchesObject(target.Labels) {
			if complete {
				return true, true
			}
			matched = true
		}
	}
	return matched, false
}

func (s EvidenceScope) matchesObject(labels map[string]string) bool {
	names := incidents.ExactObjectNames(labels, "")
	observedService := strings.TrimSpace(cmp.Or(labels["service"], labels["service_name"]))
	expectedService := strings.TrimSpace(cmp.Or(s.service, s.labels["service"], s.labels["service_name"]))
	if observedService != "" && expectedService != "" && !strings.EqualFold(observedService, expectedService) &&
		(s.instance == "" || !strings.EqualFold(observedService, expectedService+"@"+s.instance)) {
		return false
	}
	// A shared service cannot hide a different instance, even when the
	// original alert and the observation use different label aliases.
	host := func(m map[string]string) string {
		at, _, _ := strings.Cut(m["instance"], ":")
		return cmp.Or(m["host"], m["hostname"], m["host_name"], m["nodename"], m["node"], at)
	}
	conflict := func(got, want string) bool {
		got, want = strings.TrimSpace(got), strings.TrimSpace(want)
		return got != "" && want != "" && !strings.EqualFold(got, want)
	}
	if conflict(host(labels), host(s.labels)) || conflict(labels["instance"], s.labels["instance"]) ||
		conflict(cmp.Or(labels["pod"], labels["pod_name"]), cmp.Or(s.labels["pod"], s.labels["pod_name"])) {
		return false
	}
	if s.instance != "" {
		wantHost, _, hasPort := strings.Cut(s.instance, ":")
		at := strings.ToLower(strings.TrimSpace(labels["instance"]))
		if conflict(host(labels), wantHost) || hasPort && strings.HasPrefix(at, wantHost+":") && at != s.instance {
			return false
		}
		return slices.Contains(names, wantHost) || slices.Contains(names, s.service+"@"+s.instance)
	}
	return slices.ContainsFunc(names, func(name string) bool { return slices.Contains(s.names, name) })
}
