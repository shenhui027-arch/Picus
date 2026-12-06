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
// naming one replica set or workload, a few shared labels and closeness in time. Sharing only a host
// is weak evidence for separate services. Every membership keeps why it was made.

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
	Kind     string
	Hops     int
	NodeKind string `json:"-"` // kind of the shared node for LinkSameNode and LinkCoLocated
	Host     *Link  `json:"-"` // co-location on a host at the same distance
	// Toward is 1 when the first object depends on the second, -1 the other way round, and 0 when
	// neither depends on the other. Direction follows only directed relations (running on, being
	// part of, calling, depending on, or talking to). Any network connection on the path makes it 0.
	Toward int
	Path   []string // node names from the first object to the second
}

// TopologyView is the topology as fusion reads it at one moment. Concurrent rounds share one.
type TopologyView interface {
	// Locate returns the nodes that are the object itself: kind is one of the Object kinds, name its
	// name without namespace, and scope the alert's. None when the object is
	// not in the topology or its kind is not located (a pod): its relations are then unknown.
	Locate(kind, name string, scope Scope) []int64
	// Component finds the middleware instance of a component running on one of the hosts,
	// directly or in a container. The alert instance label can tell several apart; several that
	// match it (copies of one) are narrowed to the online one. It returns none when the instance
	// is missing or still ambiguous.
	Component(hosts []int64, component, instance string) []int64
	// Link is the closest relation between any node of a and any node of b within maxHops.
	Link(a, b []int64, maxHops int) Link
	// Entry finds the closest entry service (one users or a traffic source call directly) that is one
	// of the nodes or depends on one of them, walking from the nodes to what calls, depends on or runs
	// on them, within maxHops. path runs from the node to the entry service, by name; ok is false when
	// there is none.
	Entry(nodes []int64, maxHops int) (path []string, ok bool)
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
	ID       int64
	GroupID  int64
	Source   string // its membership's source; "" before it has one
	GroupKey string
	Object   Object // what it is about; Kind empty when it merges the old way
	// ObjectKey is the object within its scope: the same name in another scope is another object.
	ObjectKey string
	Service   string
	Labels    map[string]string
	Severity  string
	Status    string     // current incident status
	StartedAt time.Time  // the start of the episode being scored
	EndedAt   *time.Time // nil while the episode is ongoing
	Flap      Flapping

	nodes     []int64 // in the topology; nil: not found there
	onHost    bool    // currently located at a host node
	hostNamed bool    // first located at a host, before looking for a component
	placed    bool    // placement was resolved for this view
}

// derive fills in what follows from the incident's object and labels.
func (it *fusionItem) derive() {
	if it.Labels == nil {
		it.Labels = map[string]string{}
	}
	it.ObjectKey = it.Object.Key()
	if it.ObjectKey != "" {
		for _, scope := range scopeLabels {
			if v := strings.ToLower(strings.TrimSpace(it.Labels[scope])); v != "" {
				it.ObjectKey += "@" + scope + "=" + v
			}
		}
	}
}

// located tells whether the incident points at anything: an object, a label naming one, or a
// service. One that points at nothing (an alert whose labels name no machine, service or other
// object) cannot be where a fault is, so it never leads a group that has one that does.
func (it *fusionItem) located() bool {
	return it.Object.Kind != "" || len(objectParts(it.Labels)) > 0 || strings.TrimSpace(it.Service) != ""
}

// sameObject is whether a and b are about one object: the same most specific object in the same
// scope, and no other kind of object both name differs (a service label an exporter puts on the
// alerts of every machine it watches does not make two machines one object).
func (it *fusionItem) sameObject(b *fusionItem) bool {
	return it.ObjectKey != "" && it.ObjectKey == b.ObjectKey && !it.conflict(b)
}

// conflict says whether a and b name the same kind of object with different values.
func (it *fusionItem) conflict(b *fusionItem) bool {
	other := map[string]string{}
	for _, p := range objectParts(b.Labels) {
		other[p.kind] = strings.ToLower(p.value)
	}
	for _, p := range objectParts(it.Labels) {
		if v, ok := other[p.kind]; ok && v != strings.ToLower(p.value) {
			return true
		}
	}
	return false
}

// Flapping is how often the incident's rule and object recovered quickly lately.
type Flapping struct {
	Count          int  `json:"count"`           // short alert-ended episodes within the lookback
	TypicalSeconds int  `json:"typical_seconds"` // median duration of those episodes; 0 when there are none
	Flapping       bool `json:"flapping"`
}

// fuser scores incidents against each other under one configuration and one view of the topology.
type fuser struct {
	cfg   config.Fusion
	view  TopologyView // nil: the topology could not be read
	rules *fusionRules
	// delays is each rule's pending duration; nil places every alert at its startsAt.
	delays map[string]time.Duration
}

func (f fuser) catalog() *fusionRules {
	if f.rules != nil {
		return f.rules
	}
	return currentFusion()
}

// relation is what pair found between two incidents.
type relation struct {
	score       int
	reasons     []Reason
	toward      int // as Link.Toward, from the first incident to the second
	unknown     bool
	delayedCall bool // the later alert is on a caller of the earlier alert's object
}

// samePeerScope is whether equal values of a peer label name one group: a replica set is named
// within its scope, so every scope label must be the same, or absent from both.
func samePeerScope(a, b map[string]string) bool {
	return ScopeOf(a) == ScopeOf(b)
}

// scopeConflict says whether both incidents name different values for any scope label.
func scopeConflict(a, b map[string]string) bool {
	for _, label := range scopeLabels {
		av, bv := strings.TrimSpace(a[label]), strings.TrimSpace(b[label])
		if av != "" && bv != "" && !strings.EqualFold(av, bv) {
			return true
		}
	}
	return false
}

func sameService(a, b string) bool {
	a = strings.TrimSpace(a)
	return a != "" && strings.EqualFold(a, strings.TrimSpace(b))
}

// hostFault identifies alerts about the host itself, even when the alert names a scrape job.
func (f fuser) hostFault(it *fusionItem) bool {
	if !it.onHost {
		return false
	}
	if it.Labels["source"] == "host_security" {
		switch it.Labels["host_security_category"] {
		case "fault", "anomaly":
			return true
		}
	}
	return f.catalog().hostRule(ruleOf(it.Labels))
}

// hostTieOnly reports weak topology evidence between a host and a separate object or between
// separate objects that meet on a host. Two alerts placed by their hosts keep their existing
// scoring after refinement to component instances.
func (f fuser) hostTieOnly(a, b *fusionItem, link Link) bool {
	if a.hostNamed && b.hostNamed {
		return false
	}
	hostTie := a.onHost != b.onHost && link.Kind != LinkSameNode ||
		link.Kind == LinkCoLocated && link.NodeKind == ObjectHost
	return hostTie && !sameService(a.Service, b.Service) && !f.hostFault(a) && !f.hostFault(b)
}

// directed reports whether a link can carry a dependency vote. Other links only support grouping,
// even if a topology view supplies a nonzero Toward.
func directed(kind string) bool {
	return kind == LinkRunsOn || kind == LinkCalls
}

// pair scores how related a and b are. The strongest of the object, topology, service and peer signals
// counts, the shared labels and closeness in time add to it. Weak topology evidence only explains
// a relation that did not score. Topology, service and peer relations count half beyond the window,
// except for a bounded delay in an alert on a caller of an already-alerting dependency.
func (f fuser) pair(a, b *fusionItem) relation {
	w := f.cfg.Weights
	var r relation
	structural := 0
	var strongest, weak Reason
	consider := func(score int, reason Reason) bool {
		if score > structural {
			structural, strongest = score, reason
			r.delayedCall = false
			return true
		}
		return false
	}
	// Closeness is between the events themselves, not between when their rules let them fire.
	gap := f.eventAt(a).Sub(f.eventAt(b)).Abs()
	far := gap > f.cfg.Window
	weigh := func(score int) int {
		if far {
			return score / 2
		}
		return score
	}
	// A scoring host match across services needs an active candidate or overlapping episodes.
	overlap := overlapped(a, b)
	same := a.sameObject(b)
	countedSameObject := false
	if same && (overlap || !hostOnly(a, b, Link{})) {
		countedSameObject = consider(w.SameObject, Reason{Code: "same_object"})
	}
	if f.view != nil && len(a.nodes) > 0 && len(b.nodes) > 0 {
		link := f.view.Link(a.nodes, b.nodes, f.cfg.Hops)
		for _, candidate := range [...]*Link{&link, link.Host} {
			if candidate == nil || candidate.Kind == "" || (candidate.Kind == LinkSameNode && a.conflict(b)) {
				continue
			}
			if f.hostTieOnly(a, b, *candidate) {
				if weak.Code == "" {
					weak = Reason{Code: LinkCoLocated, Params: map[string]any{"hops": candidate.Hops, "path": candidate.Path, "weak": true}}
				}
				continue
			}
			if !overlap && hostOnly(a, b, *candidate) {
				continue
			}
			delayedCall := f.delayedCall(a, b, *candidate, gap)
			score := f.linkScore(*candidate)
			if !delayedCall {
				score = weigh(score)
			}
			if consider(score, Reason{Code: candidate.Kind, Params: map[string]any{"hops": candidate.Hops, "path": candidate.Path}}) {
				r.toward = 0
				r.delayedCall = delayedCall
				if directed(candidate.Kind) {
					r.toward = candidate.Toward
				}
			}
		}
	} else if !same {
		r.unknown = true
	}
	if sameService(a.Service, b.Service) && !scopeConflict(a.Labels, b.Labels) {
		objectless := a.Object.Kind == "" && len(objectParts(a.Labels)) == 0 ||
			b.Object.Kind == "" && len(objectParts(b.Labels)) == 0
		// A service can still match its component after the host placement is refined.
		serviceAndHost := a.hostNamed != b.hostNamed &&
			(!a.hostNamed && a.Object.Kind == ObjectService || !b.hostNamed && b.Object.Kind == ObjectService)
		if objectless || serviceAndHost && !a.conflict(b) {
			consider(weigh(w.SameService), Reason{Code: "same_service"})
		}
	}
	peer := "" // the peer label that counted
	if !countedSameObject {
		for _, label := range f.catalog().peerLabels {
			if v := a.Labels[label]; v != "" && v == b.Labels[label] && samePeerScope(a.Labels, b.Labels) {
				if consider(weigh(w.PeerLabel), Reason{Code: "peer_label", Params: map[string]any{"label": label, "value": v}}) {
					peer = label
				}
				break
			}
		}
	}
	if structural == 0 {
		// Shared labels and time alone never make one fault; they are not worth telling either.
		if weak.Code != "" {
			r.reasons = []Reason{weak}
		} else if r.unknown {
			r.reasons = []Reason{{Code: "topology_unknown"}}
		}
		return r
	}
	r.score = structural
	r.reasons = append(r.reasons, strongest)
	var shared []string
	for _, label := range f.catalog().sharedLabels {
		// A peer label that already counted does not count again as a shared one.
		if label == peer || slices.Contains(shared, label) {
			continue
		}
		if v := a.Labels[label]; v != "" && v == b.Labels[label] {
			shared = append(shared, label)
		}
	}
	if len(shared) > 0 {
		r.score += min(len(shared)*w.SharedLabel, w.SharedMax)
		r.reasons = append(r.reasons, Reason{Code: "shared_labels", Params: map[string]any{"labels": shared}})
	}
	if !far {
		r.score += w.CloseInTime
		r.reasons = append(r.reasons, Reason{Code: "close_in_time", Params: map[string]any{"seconds": int(gap.Seconds())}})
	}
	if r.unknown {
		r.reasons = append(r.reasons, Reason{Code: "topology_unknown"})
	}
	return r
}

// A downstream fault can alert well before its callers, especially when their alerts wait on
// slow requests to finish. Bound the exception by both the start gap and any recovery gap.
func (f fuser) delayedCall(a, b *fusionItem, link Link, gap time.Duration) bool {
	if link.Kind != LinkCalls || link.Toward == 0 || gap > 2*f.cfg.Window || scopeConflict(a.Labels, b.Labels) {
		return false
	}
	if link.Toward == -1 {
		a, b = b, a
	}
	return a.StartedAt.After(b.StartedAt) && (b.EndedAt == nil || a.StartedAt.Sub(*b.EndedAt) <= f.cfg.Window)
}

// hostOnly is the overlap guard for a scoring match across services on one host, whether the
// objects name that host themselves or the topology places them there.
func hostOnly(a, b *fusionItem, link Link) bool {
	// Topology reports discover.KindHost as "host", the value of ObjectHost.
	hostMatch := link.Kind == "" && a.Object.Kind == ObjectHost && b.Object.Kind == ObjectHost ||
		(link.Kind == LinkSameNode || link.Kind == LinkCoLocated) && link.NodeKind == ObjectHost
	return hostMatch && !strings.EqualFold(strings.TrimSpace(a.Service), strings.TrimSpace(b.Service))
}

func overlapped(a, b *fusionItem) bool {
	if b.Status == StatusFiring || b.Status == StatusAcknowledged {
		return true
	}
	if b.EndedAt != nil && b.EndedAt.Before(a.StartedAt) {
		return false
	}
	if a.EndedAt != nil && a.Status != StatusFiring && a.Status != StatusAcknowledged {
		return !a.EndedAt.Before(b.StartedAt)
	}
	return !time.Now().Before(b.StartedAt)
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

// related is, for every group the incident is related enough to, its best relation there, the best
// first (as better orders them). An ended group is a fallback for a delayed caller, and only the
// best such group is eligible. Otherwise fuse may merge additional active groups at the merge threshold.
func (f fuser) related(inc *fusionItem, candidates []*fusionItem, groupStart map[int64]time.Time, endedGroups map[int64]bool) []choice {
	best := map[int64]choice{}
	var ended choice
	for _, c := range candidates {
		rel := f.pair(inc, c)
		if rel.score < f.cfg.Threshold {
			continue
		}
		if f.outOfTime(inc, c, rel) {
			continue
		}
		next := choice{groupID: c.GroupID, relatedTo: c.ID, rel: rel}
		if endedGroups[c.GroupID] {
			if rel.delayedCall && (ended.groupID == 0 || better(next, ended, groupStart)) {
				ended = next
			}
			continue
		}
		if prev, ok := best[c.GroupID]; !ok || better(next, prev, groupStart) {
			best[c.GroupID] = next
		}
	}
	if len(best) == 0 && ended.groupID != 0 {
		return []choice{ended}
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

// outOfTime reports an alert that would be the cause of c, its dependency or its host, but whose
// event does not fit c's: a cause cannot begin after what it caused, beyond causeLag for sampling.
// A host condition that began more than one window before c was there already and is not tied to
// it by the host alone.
func (f fuser) outOfTime(inc, c *fusionItem, rel relation) bool {
	if len(rel.reasons) == 0 {
		return false
	}
	at, effect := f.eventAt(inc), f.eventAt(c)
	if rel.toward == -1 { // c depends on inc
		return at.After(effect.Add(causeLag))
	}
	if !f.hostFault(inc) || f.hostFault(c) {
		return false
	}
	switch rel.reasons[0].Code {
	case LinkRunsOn, LinkCoLocated, LinkSameNode:
		return at.After(effect.Add(causeLag)) || at.Before(effect.Add(-f.cfg.Window))
	}
	return false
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

// causeLag is how much later than what depends on it an object's event may begin and still count
// as the cause. Events are placed before their rules' pending durations, so this only covers
// scrape and evaluation intervals and the look-back of the expressions.
const causeLag = 2 * time.Minute

// maxPairwise is the most members a group may have for its primary to be chosen by how they depend
// on each other; a larger group (an alert storm) is decided by severity and start alone.
const maxPairwise = 50

// primary ranks members by effective severity, number of dependency votes, their own severity,
// start time, and ID. Effective severity is the more severe of the member's own severity and the
// highest severity of members that depend on it, directly or through other members. Only directed
// runs-on and call/dependency links strong enough for grouping can vote. Network links, co-location,
// shared dependencies, the same node, object or service, and group labels only support grouping.
//
// With equal votes, severity comes before start time, so a P1 fault wins over a P3 symptom that
// started a few seconds earlier. A P3 member can inherit the P1 severity and win on votes when the
// P1 member depends on it along eligible links. A vote counts only when the dependency starts no
// more than causeLag after its dependent.
// A member that points at nothing can lead only when no member points at anything.
// A member whose event began more than causeLag after the earliest one cannot lead.
// A flapping member is the primary only when every eligible member flaps.
func (f fuser) primary(members []*fusionItem) (*fusionItem, Reason) {
	cause := map[int64]int{}
	var votes [][2]int64 // {on, by}
	vote := func(on, by *fusionItem) {
		cause[on.ID]++
		votes = append(votes, [2]int64{on.ID, by.ID})
	}
	if len(members) <= maxPairwise {
		for i, a := range members {
			for _, b := range members[i+1:] {
				rel := f.pair(a, b)
				if rel.score < f.cfg.Threshold {
					continue
				}
				switch rel.toward {
				case 1: // a depends on b
					if !f.eventAt(b).After(f.eventAt(a).Add(causeLag)) {
						vote(b, a)
					}
				case -1:
					if !f.eventAt(a).After(f.eventAt(b).Add(causeLag)) {
						vote(a, b)
					}
				}
			}
		}
	}
	effective := map[int64]string{}
	for _, m := range members {
		effective[m.ID] = m.Severity
	}
	// Severity flows along the votes until nothing changes: at most once per member.
	for changed := true; changed; {
		changed = false
		for _, v := range votes {
			if s := min(effective[v[0]], effective[v[1]]); s != effective[v[0]] {
				effective[v[0]], changed = s, true
			}
		}
	}
	located := slices.DeleteFunc(slices.Clone(members), func(m *fusionItem) bool { return !m.located() })
	if len(located) == 0 {
		located = members
	}
	pool := slices.DeleteFunc(slices.Clone(located), func(m *fusionItem) bool { return m.Flap.Flapping })
	if len(pool) == 0 {
		pool = slices.Clone(located)
	}
	// The cause cannot begin after the fault: a member whose event began more than causeLag after the
	// earliest one is a later development, never the primary.
	first := f.eventAt(slices.MinFunc(pool, func(a, b *fusionItem) int { return f.eventAt(a).Compare(f.eventAt(b)) }))
	pool = slices.DeleteFunc(pool, func(m *fusionItem) bool { return f.eventAt(m).After(first.Add(causeLag)) })
	slices.SortStableFunc(pool, func(a, b *fusionItem) int {
		return cmp.Or(cmp.Compare(effective[a.ID], effective[b.ID]), cmp.Compare(cause[b.ID], cause[a.ID]),
			cmp.Compare(a.Severity, b.Severity), f.eventAt(a).Compare(f.eventAt(b)), cmp.Compare(a.ID, b.ID))
	})
	top := pool[0]
	switch {
	case len(members) == 1:
		return top, Reason{Code: "primary_only"}
	case cause[top.ID] > 0:
		return top, Reason{Code: "primary_cause", Params: map[string]any{"dependents": cause[top.ID]}}
	case len(pool) > 1 && effective[pool[1].ID] != effective[top.ID]:
		return top, Reason{Code: "primary_severity"}
	}
	return top, Reason{Code: "primary_earliest"}
}

// impactMembers keeps the members linked by scoring ties to the primary or an explicit placement.
func (f fuser) impactMembers(primary *fusionItem, members []*fusionItem) []*fusionItem {
	if len(members) > maxPairwise {
		return members
	}
	reached := make([]bool, len(members))
	var pending []int
	for i, m := range members {
		if m.ID == primary.ID || m.Source == SourceManual || m.Source == SourceInvestigation {
			reached[i] = true
			pending = append(pending, i)
		}
	}
	for len(pending) > 0 {
		i := pending[0]
		pending = pending[1:]
		for j := range members {
			// Weigh each pair in member order, as primary does.
			if !reached[j] && f.pair(members[min(i, j)], members[max(i, j)]).score >= f.cfg.Threshold {
				reached[j] = true
				pending = append(pending, j)
			}
		}
	}
	var out []*fusionItem
	for i, m := range members {
		if reached[i] {
			out = append(out, m)
		}
	}
	return out
}

// flapping judges whether there were enough short episodes in the lookback.
func flapping(cfg config.Fusion, count int, typicalSeconds float64) Flapping {
	return Flapping{Count: count, TypicalSeconds: int(typicalSeconds), Flapping: count >= cfg.FlappingCount}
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
	case "same_service":
		return "同一服务"
	case "same_object":
		return "同一对象"
	case LinkSameNode:
		return "拓扑上是同一节点" + path()
	case LinkRunsOn:
		return "拓扑上一个运行于另一个之上" + path()
	case LinkCalls:
		return "拓扑上有调用或依赖关系" + path()
	case LinkCoLocated:
		if r.Params["weak"] == true {
			return "只是运行在同一台主机上（证据弱，不据此并组）" + path()
		}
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
	case EvidenceObserved:
		if ref := str(r.Params["ref"]); ref != "" {
			return "调查观测到关联（" + ref + "）"
		}
		return "调查观测到关联"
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
