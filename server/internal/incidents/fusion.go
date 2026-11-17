package incidents

import (
	"cmp"
	"context"
	"slices"
	"strings"
	"time"

	"picus/internal/config"
)

// Fault groups string together the incidents of one fault. An incident stays one rule on one
// object; when a new or reopened incident is related enough to an incident that is going on or
// recovered a short while ago, it joins that incident's group. Everything here is deterministic: the
// same incidents and the same topology give the same groups.
//
// The signals are generic: the same object, how the objects relate in the topology (one runs on the
// other, calls or depends on it, both rely on one host or dependency, a network link), peer labels
// naming one cluster or replica set, a few shared labels and closeness in time. Every membership
// keeps why it was made.

// Link kinds a TopologyView reports.
const (
	LinkSameNode         = "same_node"         // both objects are one node (an instance and its host)
	LinkRunsOn           = "runs_on"           // one runs on, or is part of, the other
	LinkCalls            = "calls"             // one calls or depends on the other
	LinkCoLocated        = "co_located"        // both run on one host or container
	LinkSharedDependency = "shared_dependency" // both depend on one service or middleware
	LinkNetwork          = "network"           // linked over the network
)

// Link is how two objects relate in the topology. Kind is empty when they do not within the hops asked.
type Link struct {
	Kind string
	Hops int
	// Toward is 1 when the first object depends on the second (the second is nearer the cause), -1 the
	// other way round, 0 when neither depends on the other.
	Toward int
	Path   []string // node names from the first object to the second
}

// TopologyView is the topology as fusion reads it at one moment.
type TopologyView interface {
	// Locate returns the nodes an incident's service and labels name; none when nothing matches.
	Locate(service string, labels map[string]string) []int64
	// Link is the closest relation between any node of a and any node of b within maxHops.
	Link(a, b []int64, maxHops int) Link
}

// Topology gives fusion its view; set with UseTopology. Without it every relation is unknown.
type Topology interface {
	FusionView(ctx context.Context) (TopologyView, error)
}

// Reason is one ground of a membership or a primary, as a code and its parameters: the console
// words it in the reader's language, ReasonText for the model.
type Reason struct {
	Code   string         `json:"code"`
	Params map[string]any `json:"params,omitempty"`
}

// fusionItem is an incident as fusion weighs it.
type fusionItem struct {
	ID        int64
	GroupID   int64
	Source    string // its membership's source; "" before it has one
	GroupKey  string
	ObjectKey string
	Service   string
	Labels    map[string]string
	Severity  string
	Status    string
	StartedAt time.Time
	Flap      Flapping

	nodes []int64 // in the topology; nil: not found there
}

// Flapping is how often the incident's rule and object fired lately.
type Flapping struct {
	Count          int  `json:"count"`           // times it started within the lookback, this one included
	TypicalSeconds int  `json:"typical_seconds"` // the median of how long those that ended lasted; 0 when none ended
	Flapping       bool `json:"flapping"`
}

// fuser scores incidents against each other under one configuration and one view of the topology.
type fuser struct {
	cfg  config.Fusion
	view TopologyView // nil: the topology could not be read
}

// relation is what pair found between two incidents.
type relation struct {
	score   int
	reasons []Reason
	toward  int // as Link.Toward, from the first incident to the second
	unknown bool
}

// pair scores how related a and b are. The strongest of the object, topology and peer signals
// counts, the shared labels and closeness in time add to it.
func (f fuser) pair(a, b *fusionItem) relation {
	w := f.cfg.Weights
	var r relation
	structural := 0
	var strongest Reason
	consider := func(score int, reason Reason) {
		if score > structural {
			structural, strongest = score, reason
		}
	}
	if a.ObjectKey != "" && a.ObjectKey == b.ObjectKey {
		consider(w.SameObject, Reason{Code: "same_object"})
	}
	if f.view != nil && len(a.nodes) > 0 && len(b.nodes) > 0 {
		if link := f.view.Link(a.nodes, b.nodes, f.cfg.Hops); link.Kind != "" {
			score := f.linkScore(link)
			if score > structural {
				r.toward = link.Toward
			}
			consider(score, Reason{Code: link.Kind, Params: map[string]any{"hops": link.Hops, "path": link.Path}})
		}
	} else if a.ObjectKey == "" || a.ObjectKey != b.ObjectKey {
		r.unknown = true
	}
	if a.ObjectKey != b.ObjectKey || a.ObjectKey == "" {
		for _, label := range f.cfg.PeerLabels {
			if v := a.Labels[label]; v != "" && v == b.Labels[label] {
				consider(w.PeerLabel, Reason{Code: "peer_label", Params: map[string]any{"label": label, "value": v}})
				break
			}
		}
	}
	if structural == 0 {
		// Shared labels and time alone never make one fault; they are not worth telling either.
		if r.unknown {
			r.reasons = []Reason{{Code: "topology_unknown"}}
		}
		return r
	}
	r.score = structural
	r.reasons = append(r.reasons, strongest)
	var shared []string
	for _, label := range f.cfg.SharedLabels {
		if v := a.Labels[label]; v != "" && v == b.Labels[label] && !slices.Contains(shared, label) {
			shared = append(shared, label)
		}
	}
	if len(shared) > 0 {
		r.score += min(len(shared)*w.SharedLabel, w.SharedMax)
		r.reasons = append(r.reasons, Reason{Code: "shared_labels", Params: map[string]any{"labels": shared}})
	}
	if gap := a.StartedAt.Sub(b.StartedAt).Abs(); gap <= f.cfg.Window {
		r.score += w.CloseInTime
		r.reasons = append(r.reasons, Reason{Code: "close_in_time", Params: map[string]any{"seconds": int(gap.Seconds())}})
	}
	if r.unknown {
		r.reasons = append(r.reasons, Reason{Code: "topology_unknown"})
	}
	return r
}

func (f fuser) linkScore(link Link) int {
	w := f.cfg.Weights
	extra := max(link.Hops-1, 0) * w.PerHop
	switch link.Kind {
	case LinkSameNode:
		return w.SameNode
	case LinkRunsOn:
		return w.RunsOn - extra
	case LinkCalls:
		return w.Calls - extra
	case LinkCoLocated, LinkSharedDependency:
		return w.CoLocated - max(link.Hops-2, 0)*w.PerHop
	case LinkNetwork:
		return w.Network - extra
	}
	return 0
}

// choice is the group an incident is to join, the member it is most related to and why.
type choice struct {
	groupID   int64
	relatedTo int64
	rel       relation
}

// choose picks the group of the candidate the incident is most related to, at the threshold or
// above; ok is false when none is related enough. Equal scores go to the group that started first,
// then to the smaller ids, so the outcome does not depend on the order candidates come in.
func (f fuser) choose(inc *fusionItem, candidates []*fusionItem, groupStart map[int64]time.Time) (choice, bool) {
	all := f.related(inc, candidates, groupStart)
	if len(all) == 0 {
		return choice{}, false
	}
	return all[0], true
}

// related is, for every group the incident is related enough to, its best relation there: the group
// it joins first, then the others it ties to that group (they merge, so that the order alerts
// arrive in does not decide which of them end up together).
func (f fuser) related(inc *fusionItem, candidates []*fusionItem, groupStart map[int64]time.Time) []choice {
	best := map[int64]choice{}
	for _, c := range candidates {
		rel := f.pair(inc, c)
		if rel.score < f.cfg.Threshold {
			continue
		}
		next := choice{groupID: c.GroupID, relatedTo: c.ID, rel: rel}
		if prev, ok := best[c.GroupID]; !ok || better(next, prev, groupStart) {
			best[c.GroupID] = next
		}
	}
	out := make([]choice, 0, len(best))
	for _, c := range best {
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b choice) int {
		if better(a, b, groupStart) {
			return -1
		}
		return 1
	})
	return out
}

func better(a, b choice, groupStart map[int64]time.Time) bool {
	if a.rel.score != b.rel.score {
		return a.rel.score > b.rel.score
	}
	if sa, sb := groupStart[a.groupID], groupStart[b.groupID]; !sa.Equal(sb) {
		return sa.Before(sb)
	}
	if a.groupID != b.groupID {
		return a.groupID < b.groupID
	}
	return a.relatedTo < b.relatedTo
}

// causeLag is how much later than what depends on it an object may start alerting and still count
// as the cause: alert rules wait for their condition to hold a while, and not all for as long.
const causeLag = 2 * time.Minute

// primary picks the member most likely to be the cause: the one the most other members depend on
// (and that did not start alerting clearly after them), then the most severe, then the earliest.
// A flapping member is the primary only when every member flaps.
func (f fuser) primary(members []*fusionItem) (*fusionItem, Reason) {
	cause := map[int64]int{}
	for i, a := range members {
		for _, b := range members[i+1:] {
			switch rel := f.pair(a, b); rel.toward {
			case 1: // a depends on b
				if !b.StartedAt.After(a.StartedAt.Add(causeLag)) {
					cause[b.ID]++
				}
			case -1:
				if !a.StartedAt.After(b.StartedAt.Add(causeLag)) {
					cause[a.ID]++
				}
			}
		}
	}
	pool := slices.DeleteFunc(slices.Clone(members), func(m *fusionItem) bool { return m.Flap.Flapping })
	if len(pool) == 0 {
		pool = slices.Clone(members)
	}
	slices.SortStableFunc(pool, func(a, b *fusionItem) int {
		return cmp.Or(cmp.Compare(cause[b.ID], cause[a.ID]), cmp.Compare(a.Severity, b.Severity),
			a.StartedAt.Compare(b.StartedAt), cmp.Compare(a.ID, b.ID))
	})
	top := pool[0]
	switch {
	case len(members) == 1:
		return top, Reason{Code: "primary_only"}
	case cause[top.ID] > 0:
		return top, Reason{Code: "primary_cause", Params: map[string]any{"dependents": cause[top.ID]}}
	case len(pool) > 1 && pool[1].Severity != top.Severity:
		return top, Reason{Code: "primary_severity"}
	}
	return top, Reason{Code: "primary_earliest"}
}

// flapping judges counts of the lookback: often enough, and typically over quickly.
func flapping(cfg config.Fusion, count int, typical time.Duration, ended bool) Flapping {
	return Flapping{Count: count, TypicalSeconds: int(typical.Seconds()),
		Flapping: count >= cfg.FlappingCount && ended && typical <= cfg.FlappingDuration}
}

// ReasonText words a reason for the model, in Chinese like the rest of what the system tells it.
func ReasonText(r Reason) string {
	path := func() string {
		names, _ := r.Params["path"].([]string)
		if len(names) == 0 {
			if raw, ok := r.Params["path"].([]any); ok {
				for _, n := range raw {
					if s, ok := n.(string); ok {
						names = append(names, s)
					}
				}
			}
		}
		if len(names) == 0 {
			return ""
		}
		return "（" + strings.Join(names, " → ") + "）"
	}
	switch r.Code {
	case "same_object":
		return "同一对象"
	case LinkSameNode:
		return "拓扑上是同一节点" + path()
	case LinkRunsOn:
		return "拓扑上一个运行于另一个之上" + path()
	case LinkCalls:
		return "拓扑上有调用或依赖关系" + path()
	case LinkCoLocated:
		return "运行在同一台主机或容器上" + path()
	case LinkSharedDependency:
		return "依赖同一个服务或中间件" + path()
	case LinkNetwork:
		return "网络上相连" + path()
	case "peer_label":
		return "同属一组（标签 " + str(r.Params["label"]) + "=" + str(r.Params["value"]) + "）"
	case "shared_labels":
		return "有相同的标签"
	case "close_in_time":
		return "开始时间相近"
	case "topology_unknown":
		return "拓扑里找不到对象，关系未知"
	case "manual":
		return "人工归入"
	case "investigation":
		return "调查判断相关"
	case "bridged":
		return "经由另一个事件与本组相关，随原来的组并入"
	case "primary_only":
		return "组内唯一事件"
	case "primary_cause":
		return "组内其他事件依赖它，最可能是起因"
	case "primary_severity":
		return "组内级别最高"
	case "primary_earliest":
		return "组内最早开始"
	case "primary_manual":
		return "人工指定"
	}
	return r.Code
}

func str(v any) string {
	s, _ := v.(string)
	return s
}
