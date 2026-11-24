package investeval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/agenttools"
	"picus/internal/auth"
	"picus/internal/incidents"
	"picus/internal/investigate"
	"picus/internal/knowledge"
)

// HistoryLibrary holds one question's frozen corpus and retrieval labels.
type HistoryLibrary struct {
	Variant string        `json:"variant"`
	Cases   []HistoryCase `json:"cases"`
	Related []int64       `json:"related,omitempty"`
	Traps   []int64       `json:"traps,omitempty"`
}

// ErrLibrarySimulation marks a scenario that the simulator could not construct.
var ErrLibrarySimulation = errors.New("无法生成仿真题")

func (s Scenario) historyMembers() []incidents.Incident {
	members := []incidents.Incident{s.Incident}
	for _, inc := range s.Group {
		if inc.ID != s.Incident.ID {
			members = append(members, inc)
		}
	}
	return members
}

// WithLibrary generates a reproducible library for a simulation, or selects the frozen sidecar
// of a recording. A repeated call with the same seed replaces the generated library.
func WithLibrary(s Scenario, seed int64) (Scenario, error) {
	s.useLibrary = true
	if s.Source != SourceSim {
		if s.Library == nil || s.Topology == nil {
			return s, fmt.Errorf("%s 缺少 library.json 或 topology.json", s.Name)
		}
		return s, validateLibrary(s)
	}
	if s.Sim == nil {
		return s, fmt.Errorf("%s 缺少仿真参数", s.Name)
	}
	built, sim, err := Simulate(s.Sim.Class, s.Sim.Seed, s.Sim.End)
	if err != nil {
		return s, fmt.Errorf("%w: %v", ErrLibrarySimulation, err)
	}
	if s.Incident.ID == 0 {
		s.Incident, s.Timeline, s.Now, s.Timezone = built.Incident, built.Timeline, built.Now, built.Timezone
	}
	if s.Truth.Expect == "" {
		s.Truth = built.Truth
	}
	topo := simTopology{sim}
	s.Topology = new(incidents.HistoryTopology)
	nodes := append(slices.Clone(sim.Services), sim.Datastores...)
	nodes = append(nodes, sim.Hosts...)
	slices.Sort(nodes)
	nodes = slices.Compact(nodes)
	ids := make(map[string]int64, len(nodes))
	for i, name := range nodes {
		id := int64(i + 1)
		ids[name] = id
		s.Topology.Nodes = append(s.Topology.Nodes, incidents.HistoryNode{ID: id, Name: name, Kind: topo.kind(name), Start: name == s.Incident.Service})
	}
	for _, e := range topo.edges() {
		s.Topology.Edges = append(s.Topology.Edges, incidents.HistoryEdge{From: ids[e.From], To: ids[e.To], Relation: e.Relation})
	}

	hash := fnv.New64a()
	fmt.Fprintf(hash, "%s/%d/%d", s.Sim.Class, s.Sim.Seed, seed)
	n := hash.Sum64()
	library := &HistoryLibrary{Variant: fmt.Sprintf("V%d", 1+n%4)}
	s.Library = library
	start, alert := s.Incident.Service, s.Incident.Labels["alertname"]
	root := sim.RootObject
	rootParts := strings.Split(root, "→")
	var alternate []string
	for _, edge := range topo.edges() {
		if slices.Contains(rootParts, edge.To) && !slices.Contains(rootParts, edge.From) &&
			edge.From != start && topo.kind(edge.From) == "service" {
			alternate = append(alternate, edge.From)
		}
	}
	slices.Sort(alternate)
	alternate = slices.Compact(alternate)

	add := func(service, rule, object string) int64 {
		id := int64(1001 + len(library.Cases))
		at := s.Incident.StartedAt.Add(-time.Duration(id-997) * 24 * time.Hour)
		title := service + " 历史告警"
		past := incidents.Incident{ID: id, Title: title, Service: service, StartedAt: at,
			Labels: map[string]string{"alertname": rule, "service": service}}
		report := investigate.Report{ID: id + 2000, IncidentID: id, Object: object, Status: investigate.StatusConfirmed,
			RootCause: object + " 出现故障", ReviewedByName: "值班工程师"}
		if object == "" {
			report.NoFault = "指标短暂波动，未观察到故障"
		}
		title, body := investigate.CaseMarkdown(report, past, s.Location())
		library.Cases = append(library.Cases, HistoryCase{IncidentID: id, ReportID: report.ID, Title: title, Content: body, SavedAt: at.Add(time.Hour), RootObject: object})
		return id
	}
	switch library.Variant {
	case "V1":
		library.Related = []int64{add(start, alert, root)}
	case "V2":
		if root != "" && len(alternate) > 0 {
			library.Related = []int64{add(alternate[n%uint64(len(alternate))], "DependencyHealthDegraded", root)}
		}
	case "V3":
		for _, other := range nodes {
			if other != root && other != start && topo.kind(other) == "service" {
				library.Traps = []int64{add(start, alert, other)}
				break
			}
		}
	}
	var noise []string
	near := map[string]bool{start: true}
	for _, e := range topo.edges() {
		if e.From == start {
			near[e.To] = true
		}
		if e.To == start {
			near[e.From] = true
		}
	}
	for _, other := range nodes {
		if other != root && !near[other] && !slices.Contains(alternate, other) {
			noise = append(noise, other)
		}
	}
	if len(noise) != 0 {
		for i := 0; i < min(len(noise), 3+int(n>>8&3)); i++ {
			other := noise[(i+int((n>>16)%uint64(len(noise))))%len(noise)]
			add(other, "DependencyLinkSaturated", other)
		}
	}
	return s, validateLibrary(s)
}

func validateLibrary(s Scenario) error {
	own := map[int64]bool{}
	for _, member := range s.historyMembers() {
		own[member.ID] = true
	}
	seen := map[int64]bool{}
	reports := map[int64]bool{}
	for _, c := range s.Library.Cases {
		if c.SavedAt.IsZero() || !c.SavedAt.Before(s.Incident.StartedAt) || c.IncidentID <= 0 ||
			own[c.IncidentID] || seen[c.IncidentID] || c.ReportID <= 0 || reports[c.ReportID] ||
			(s.Original != nil && c.ReportID == s.Original.ID) {
			return fmt.Errorf("%s 的历史案例 %d 重复、属于本次调查，或没有早于事件开始", s.Name, c.IncidentID)
		}
		seen[c.IncidentID], reports[c.ReportID] = true, true
	}
	for _, id := range append(slices.Clone(s.Library.Related), s.Library.Traps...) {
		if !seen[id] {
			return fmt.Errorf("%s 的历史标注 %d 没有对应案例", s.Name, id)
		}
	}
	for _, c := range s.Library.Cases {
		if slices.Contains(s.Library.Traps, c.IncidentID) && c.RootObject == "" {
			return fmt.Errorf("%s 的陷阱案例 %d 没有标注根因对象", s.Name, c.IncidentID)
		}
	}
	return nil
}

// rankLibrary uses deterministic keyword matching over the frozen case corpus. Both arms use the
// production scorer and the production query terms.
func rankLibrary(s Scenario, legacy bool) (agent.ToolResult, error) {
	members := s.historyMembers()
	graph := *s.Topology
	terms := [][]string{agenttools.HistoryTerms(s.Incident)}
	if !legacy {
		terms = append(terms, agenttools.HistoryExtraTerms(members, graph))
	}
	seen := map[int64]bool{}
	var docs []agenttools.HistoryDocument
	for _, words := range terms {
		for _, c := range s.Library.Cases {
			if seen[c.ReportID] || !containsAny(c.Content, words) {
				continue
			}
			source := knowledge.SourceConfirmed
			if c.Rejected {
				source = knowledge.SourceRejected
			}
			seen[c.ReportID] = true
			docs = append(docs, agenttools.HistoryDocument{ID: c.ReportID, IncidentID: c.IncidentID, ReportID: c.ReportID,
				Title: c.Title, Body: c.Content, Source: source, ImportedAt: c.SavedAt, Rank: len(docs)})
		}
	}
	return agenttools.RankHistory(members, graph, docs, legacy)
}

func libraryTool(s Scenario, legacy bool) func(context.Context, auth.User, json.RawMessage) (agent.ToolResult, error) {
	return func(_ context.Context, _ auth.User, raw json.RawMessage) (agent.ToolResult, error) {
		var args struct {
			IncidentID int64 `json:"incident_id"`
		}
		if json.Unmarshal(raw, &args) != nil || args.IncidentID != s.Incident.ID {
			return agent.ToolResult{}, &agent.UserError{Message: "评测只提供本题事件的历史案例"}
		}
		return rankLibrary(s, legacy)
	}
}

type RetrievalScore struct {
	Questions int `json:"questions"`
	Related   int `json:"related"`
	First     int `json:"first"`
	Top3      int `json:"top_three"`
	Traps     int `json:"traps"`
	Misled    int `json:"trap_in_top_three"`
	Unrelated int `json:"unrelated"`
	Empty     int `json:"empty"`
	Bytes     int `json:"bytes"`
	MaxBytes  int `json:"max_bytes"`
}

// MeasureHistory compares the old and corrected ranking on the exact same libraries.
func MeasureHistory(scenarios []Scenario) (map[string][2]RetrievalScore, error) {
	result := map[string][2]RetrievalScore{}
	for _, s := range scenarios {
		if s.Library == nil || s.Topology == nil {
			return nil, fmt.Errorf("%s 缺少案例库或拓扑", s.Name)
		}
		for i := 0; i < 2; i++ {
			out, err := rankLibrary(s, i == 0)
			if err != nil {
				return nil, err
			}
			var data struct {
				Cases []struct {
					IncidentID int64 `json:"incident_id"`
				} `json:"cases"`
			}
			if err := json.Unmarshal([]byte(out.Content), &data); err != nil {
				return nil, err
			}
			first, top, trap := false, false, false
			for j, c := range data.Cases[:min(3, len(data.Cases))] {
				related := slices.Contains(s.Library.Related, c.IncidentID)
				first = first || j == 0 && related
				top = top || related
				trap = trap || slices.Contains(s.Library.Traps, c.IncidentID)
			}
			for _, key := range []string{"all", s.Library.Variant} {
				scores := result[key]
				counts := &scores[i]
				counts.Questions++
				if len(s.Library.Related) > 0 {
					counts.Related++
				}
				if len(s.Library.Traps) > 0 {
					counts.Traps++
				}
				if first {
					counts.First++
				}
				if top {
					counts.Top3++
				}
				if trap {
					counts.Misled++
				}
				if s.Library.Variant == "V4" {
					counts.Unrelated++
					if len(data.Cases) == 0 && out.Conclusion != "" && !strings.Contains(out.Conclusion, "\n") {
						counts.Empty++
					}
				}
				size := len(out.Content)
				if out.Conclusion != "" {
					size = len(out.Conclusion)
				}
				counts.Bytes += size
				counts.MaxBytes = max(counts.MaxBytes, size)
				result[key] = scores
			}
		}
	}
	return result, nil
}
