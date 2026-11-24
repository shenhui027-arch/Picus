package agenttools

import (
	"slices"
	"strings"
	"time"

	"picus/internal/incidents"
)

// HistoryDocument is a candidate with the rank from the text search (zero first).
type HistoryDocument struct {
	ID         int64     `json:"id"`
	IncidentID int64     `json:"incident_id"`
	ReportID   int64     `json:"report_id"`
	Title      string    `json:"title"`
	Body       string    `json:"body"`
	ImportedAt time.Time `json:"imported_at"`
	Source     string    `json:"-"`
	Rank       int       `json:"-"`
}

func HistoryTerms(inc incidents.Incident) []string {
	return historyTerms(append([]string{inc.Labels["alertname"], inc.Service}, strings.Fields(inc.Title)...))
}

func HistoryExtraTerms(members []incidents.Incident, graph incidents.HistoryTopology) []string {
	base := HistoryTerms(members[0])
	extra := slices.Clone(base)
	for _, member := range members {
		extra = append(extra, historyAlert(member))
	}
	hops := historyDistances(graph)
	for _, node := range graph.Nodes {
		if hops[node.ID] > 0 {
			extra = append(extra, node.Name)
		}
	}
	return historyTerms(extra)[len(base):]
}

func historyTerms(terms []string) []string {
	var out []string
	for _, term := range terms {
		if term = strings.TrimSpace(term); term != "" && !slices.Contains(out, term) {
			out = append(out, term)
		}
	}
	return out
}

func historyAlert(inc incidents.Incident) string {
	if name := inc.Labels["alertname"]; name != "" {
		return name
	}
	return inc.Rule
}

type historyProfile struct {
	alerts   map[string]bool
	objects  map[string]int // direct object 2, one-hop neighbor 1
	services map[string]bool
	breadth  map[string]int
}

func historyDistances(graph incidents.HistoryTopology) map[int64]int {
	hops := map[int64]int{}
	starts := map[int64]bool{}
	for _, n := range graph.Nodes {
		if n.Start {
			starts[n.ID], hops[n.ID] = true, 2
		}
	}
	for _, e := range graph.Edges {
		if starts[e.From] {
			hops[e.To] = max(hops[e.To], 1)
		}
		if starts[e.To] {
			hops[e.From] = max(hops[e.From], 1)
		}
	}
	return hops
}

func newHistoryProfile(members []incidents.Incident, graph incidents.HistoryTopology, docs []HistoryDocument) historyProfile {
	p := historyProfile{map[string]bool{}, map[string]int{}, map[string]bool{}, map[string]int{}}
	services := map[string]map[string]bool{}
	add := func(alert, service string) {
		if alert == "" || service == "" || service == "未写" || service == "缺失" {
			return
		}
		if services[alert] == nil {
			services[alert] = map[string]bool{}
		}
		services[alert][strings.ToLower(service)] = true
	}
	for _, inc := range members {
		alert := historyAlert(inc)
		if alert != "" {
			p.alerts[alert] = true
		}
		object := inc.Object
		if object == inc.Service && (inc.ObjectKind == "service" || inc.ObjectKind == "") {
			object = ""
		}
		if object != "" {
			p.objects[strings.ToLower(object)] = 2
		}
		if inc.Service != inc.Labels["job"] || inc.Service == inc.Labels["service"] || inc.Service == inc.Labels["service_name"] {
			add(alert, inc.Service)
		}
	}
	hops := historyDistances(graph)
	scopeCount := map[string]int{}
	for _, n := range graph.Nodes {
		if n.Kind == "service" || n.Kind == "host" {
			scopeCount[n.Kind]++
		}
		if h := hops[n.ID]; h > 0 {
			for _, name := range append([]string{n.Name}, n.Aliases...) {
				name = strings.ToLower(name)
				p.objects[name] = max(p.objects[name], h)
				if n.Kind == "service" {
					p.services[name] = true
				}
			}
		}
	}
	own := map[int64]bool{}
	for _, member := range members {
		own[member.ID] = true
	}
	for _, doc := range docs {
		if own[doc.IncidentID] || (!doc.ImportedAt.IsZero() && !members[0].StartedAt.IsZero() && !doc.ImportedAt.Before(members[0].StartedAt)) {
			continue
		}
		fields := caseFields(doc.Body)
		if pairs := splitList(fields["标签"]); slices.Contains(pairs, "job="+fields["服务"]) &&
			!slices.Contains(pairs, "service="+fields["服务"]) && !slices.Contains(pairs, "service_name="+fields["服务"]) {
			continue
		}
		for _, service := range splitList(fields["服务"]) {
			add(fields["告警名"], service)
		}
	}
	for alert := range p.alerts {
		p.breadth[alert] = max(1, len(services[alert]), scopeCount[incidents.HistoryAlertScope(alert)])
	}
	return p
}

func (p historyProfile) score(inc incidents.Incident, fields map[string]string, legacy bool, score int) ([]string, int) {
	var matched []string
	alert := fields["告警名"]
	services := splitList(fields["服务"])
	labels := splitList(fields["标签"])
	switch {
	case legacy:
		if alert != "" && inc.Labels["alertname"] == alert {
			matched, score = append(matched, "告警名 "+alert), score+20
		}
		if inc.Service != "" && slices.Contains(services, inc.Service) {
			matched, score = append(matched, "服务 "+inc.Service), score+10
		}
	default:
		root, rootWeight := "", 0
		for _, object := range strings.FieldsFunc(fields["根因对象"], func(r rune) bool {
			return r == '→' || r == '、' || r == ',' || r == '，'
		}) {
			name := strings.ToLower(strings.TrimSpace(object))
			if w := p.objects[name]; w > rootWeight {
				root, rootWeight = strings.TrimSpace(object), w
			}
		}
		if rootWeight > 0 {
			score += 26 + 6*rootWeight
		}
		for _, service := range services {
			if p.services[strings.ToLower(service)] &&
				(!slices.Contains(labels, "job="+service) || slices.Contains(labels, "service="+service) || slices.Contains(labels, "service_name="+service)) {
				matched, score = append(matched, "服务 "+service), score+10
				break
			}
		}
		caseLabels := map[string]string{}
		for _, pair := range labels {
			if key, value, ok := strings.Cut(pair, "="); ok && incidents.IsObjectLabel(key) {
				caseLabels[key] = value
			}
		}
		delete(caseLabels, "service")
		delete(caseLabels, "service_name")
		objectWeight := 0
		objectName := ""
		for _, object := range incidents.ExactObjectNames(caseLabels, "") {
			if w := p.objects[object]; w > objectWeight {
				objectName, objectWeight = object, w
			}
		}
		if objectWeight > 0 {
			if len(matched) == 0 {
				matched = append(matched, "对象 "+objectName)
			}
			score += 5 * objectWeight
		}
		if p.alerts[alert] {
			matched, score = append(matched, "告警名 "+alert), score+max(1, 20/p.breadth[alert])
		}
		if rootWeight > 0 && len(matched) == 0 {
			matched = append(matched, "对象 "+root)
		}
	}
	keys := make([]string, 0, len(inc.Labels))
	for k := range inc.Labels {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if k == "alertname" || k == "service" || (!legacy && (k == "service_name" || k == "job" || k == "severity")) {
			continue
		}
		if pair := k + "=" + inc.Labels[k]; slices.Contains(labels, pair) {
			matched, score = append(matched, "标签 "+pair), score+3
		}
	}
	return matched, score
}
