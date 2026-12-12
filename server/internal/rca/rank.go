package rca

import (
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"picus/internal/logpattern"
)

// Kinds of state change. A rise in latency or errors is a symptom; a candidate is
// an object together with the change of state that would cause it, when one was seen.
const (
	ChangeInstances   = "instances"   // the instances of a service were replaced: a release or a restart
	ChangeSaturation  = "saturation"  // a resource is running out: connections, disk, memory, CPU
	ChangeTraffic     = "traffic"     // the load on the object rose
	ChangeUnavailable = "unavailable" // calls to it are refused
	ChangeUnknown     = "unknown"     // nothing was seen; the object is a candidate without a cause
)

// Change is one change of state seen on an object.
type Change struct {
	Kind   string
	What   string // which resource or which instances, as read from the store
	At     Window // when it began, as an interval
	Detail string // one short Chinese sentence with the numbers
	Query  string // the query that shows it, so a reader can run it again
}

// MetricOnset is an onset with what it was measured on.
type MetricOnset struct {
	Metric        string // "error_rate", "p99", "rps", "client_p99", "server_p99", or a resource name
	Kind          MetricKind
	Onset         Onset
	Query         string
	Source        string   // "callers" for an aggregate observed by callers, empty for the object's own metrics
	ExtraFailures *float64 // additional failed requests per second above the baseline; nil when unknown
}

// CallEdge is one direction of calling. Errors and latency travel from Server to Client.
type CallEdge struct {
	Client, Server string
	// Metrics measured on the edge itself (client side and, where the callee reports, server side).
	// A callee that is slow for its callers and normal by its own account points between the two.
	Onsets []MetricOnset
}

// ObjectSignals is everything known about one object. A nil slice or a zero count with the
// matching Missing entry means "not known", never "nothing wrong".
type ObjectSignals struct {
	Name    string
	Kind    string
	Hosts   []string // all hosts running instances of this service; nil when not known
	Onsets  []MetricOnset
	Changes []Change
	// From the trace summary: failed traces ending at this object, slow traces whose time goes here.
	Errors []ErrorStat
	Slows  []SlowStat
	Sides  []ErrorStat // handled branch failures; retry evidence and caveats, never root-cause support
	// From the log overview: warn-and-above templates of this object that are new or surged.
	Templates []LogSignal
	Missing   []string // what could not be read for this object: "metrics", "traces", "logs"
}

// LogSignal is one template of the log overview that speaks about an object.
type LogSignal struct {
	ID        string
	Change    string // "new", "surge", … as the overview names it
	Level     string
	Lines     int
	FirstSeen time.Time
	Text      string
	Reporter  string // original writer when a dependency error is attributed to the object it names
}

// Input is one ranking problem.
type Input struct {
	Alert             string     // the object the alert names; where the search starts, not a suspect by itself
	AlertMetric       MetricKind // the triggering error-rate or latency metric; empty when unknown
	AlertAt           time.Time
	AlertHistory      time.Duration  // own metric history before Fault.Start; -1 means unknown or inapplicable
	Location          *time.Location // nil means UTC for evidence text
	Fault             Window
	Objects           []ObjectSignals
	Edges             []CallEdge
	TraceObjects      []string // objects and edges traversed by the sampled fault-window failed/slow traces
	TraceSamples      int      // complete failed/slow traces supporting absence from TraceObjects
	ErrorTraceSamples int      // sampled failed traces; only this symptom's samples enable its primary-evidence layer
	SlowTraceSamples  int      // sampled slow traces; only this symptom's samples enable its primary-evidence layer
	// What was not looked at for the whole problem: no trace store, no change data, budget ran out.
	Unchecked []string
}

// Evidence is one fact for or against a candidate, with what leads back to the raw data.
type Evidence struct {
	Signal      string  // "strength", "trace", "order", "change", "log", "topology", "time"
	Text        string  // one Chinese sentence, facts only
	Strength    float64 // within-signal support used only to preserve the strongest evidence when trimming
	TraceIDs    []string
	TemplateIDs []string
	Query       string
}

// SignalRank is where a candidate stands on one signal among all candidates. An unknown
// signal takes the middle rank, marked Neutral; even candidate counts have half ranks.
type SignalRank struct {
	Signal  string
	Rank    float64
	Tied    bool
	Neutral bool
}

// Candidate is one object that may be the root cause.
type Candidate struct {
	Object string
	Kind   string
	Change Change // Kind == ChangeUnknown when no change of state was seen
	// FirstFailure is the call where it first hurt, from the trace summary; nil when traces say nothing.
	FirstFailure *Location
	Onset        *Onset // its earliest onset; nil when metrics or baseline history are insufficient
	Ranks        []SignalRank
	Supports     []Evidence
	Against      []Evidence
}

// Excluded is an object that was looked at and set aside, with the rule that did it.
type Excluded struct {
	Object string
	Kind   string
	Rule   string // "symptom", "unrelated", "too_late", "baseline"
	Reason string // one Chinese sentence
}

// Elevated is an unhealthy error-rate baseline, not evidence of a root cause.
type Elevated struct {
	Object, Kind, Metric string
	Baseline             float64
}

// Verdicts of a ranking.
const (
	VerdictCandidates           = "candidates"
	VerdictNoAnomaly            = "no_anomaly"            // nothing in scope changed in a way the data can show
	VerdictInsufficientEvidence = "insufficient_evidence" // the alert's own observations cannot establish normality
	VerdictInsufficientBaseline = "insufficient_baseline" // observations are clues until enough history exists
)

// Result is the answer to an Input.
type Result struct {
	Verdict         string
	Candidates      []Candidate // best first, at most MaxCandidates
	Affected        []string    // objects upstream that are carried along: they should recover with the cause
	Excluded        []Excluded
	BlindSpots      []string // what was not checked or is missing, in Chinese, for the model and the report
	Note            string   // weak trace or log observations that cannot establish an anomaly
	Elevated        []Elevated
	ObservedMetrics []MetricKind // own metrics with normal observations in the fault and comparison windows
	MissingMetrics  []MetricKind // own metrics without samples sufficient to judge in both windows
}

// MaxCandidates keeps the shortlist at the five objects a reader can inspect together.
const MaxCandidates = 5

// UnhealthyErrorRate matches the platform service health verdict: error rates at or above 5% are down.
const UnhealthyErrorRate = 0.05

// Three baseline caveats keep the no-anomaly explanation brief and leave room in the tool output.
const rankElevatedLimit = 3

// A fifth of the sample must end here, or exceed its known baseline share, to explain the alert.
const rankTraceMinContrast = 0.2

// Ten samples avoid promoting a handful of examples; absence additionally requires complete fault traces.
const rankTraceMinSamples = 10

// Two distinct callers failing on the same callee at once point to their shared dependency.
const rankSharedCalleeMinCallers = 2

// About one KiB per grouped gap leaves room for evidence while naming the nearest dependencies first.
const rankBlindSpotRunes = 384

// Allow one sustained-detection interval for rate smoothing when correlating logs and onsets.
const rankLogOnsetTolerance = onsetSustain

// One detection interval tolerates rate-window smoothing without reversing which flow rose first.
const rankTrafficLeadTolerance = onsetSustain

// Propagation is nearly immediate, but rate smoothing plus one sampling step delays detection; allow at least two minutes.
const rankRecurringMinTolerance = 2 * time.Minute

// Most prior episodes must spare the alerting object before recurrence can count as unrelated baseline activity.
const rankRecurringUnsyncedShare = 0.5

// Rank orders the objects of in.
//
// Candidates are the alerting object and everything it depends on, directly or not, plus the
// edges between them and the hosts they run on, when those show a change. Rules that set an
// object aside: it is a symptom (something it calls is abnormal and began no later), it has no
// path to the alerting object, its activity began only after the symptom ended, or its pattern
// repeatedly spared the alerting object while its historical metrics were known. The rest are
// ordered by combining, by rank and without weights, the strength of the anomaly, the support
// of the trace summary, the order of onsets
// (overlapping intervals tie), the change of state and the novelty of the logs. A signal that is
// unknown for a candidate takes the middle rank rather than dropping out of its mean.
//
// Causal state changes precede other candidates; within each layer, matching primary trace
// evidence comes first when enough samples exist, because investigation starts where requests
// fail or spend their time. Everything set aside is listed with its rule; everything unknown
// is listed as a blind spot.
// When signal ranks tie, investigate the object with more additional failed requests first.
// Repeated failures remain suspects unless known historical observations show that most did not affect the alerting object.
func Rank(in Input) Result {
	loc := in.Location
	if loc == nil {
		loc = time.UTC
	}
	result := Result{Verdict: VerdictInsufficientEvidence, Candidates: []Candidate{}}
	alertMetrics := rankAlertMetrics(in)
	readable, metricInsufficient := rankAlertCoverage(alertMetrics, in.AlertMetric)
	var observed []string
	for _, kind := range readable {
		observed = append(observed, rankAlertMetricName(kind))
	}
	observation := fmt.Sprintf("告警对象 %s 在已观测的%s指标中", in.Alert, strings.Join(observed, "、"))
	if in.AlertMetric == "" && len(readable) == 1 {
		observation = "告警指标类型未知。" + observation
	}
	result.ObservedMetrics = rankNormalAlertMetrics(alertMetrics)
	result.MissingMetrics = rankMissingAlertMetrics(alertMetrics, in.AlertMetric)
	// Short own history cannot establish either normality or a root-cause shortlist.
	insufficientBaseline := in.AlertHistory >= 0 && in.AlertHistory < MinBaselineHistory
	baselineNote := ""
	if insufficientBaseline {
		result.Verdict = VerdictInsufficientBaseline
		baselineNote = fmt.Sprintf("基线历史只有 %d 分钟（至少需要 %d 分钟），无法判断这些错误和日志是这次新出现的还是平时就有", int(in.AlertHistory/time.Minute), int(MinBaselineHistory/time.Minute))
		result.BlindSpots = append(result.BlindSpots, baselineNote)
	} else if in.AlertHistory >= MinBaselineHistory && len(readable) > 0 {
		result.Verdict = VerdictNoAnomaly
	}
	if in.AlertMetric != "" && len(readable) == 0 {
		reason := "缺少可用样本"
		if metricInsufficient {
			reason = "样本不足以判断"
		}
		result.BlindSpots = append(result.BlindSpots, fmt.Sprintf("告警对象 %s 的%s指标在故障窗或基线窗%s", in.Alert, rankAlertMetricName(in.AlertMetric), reason))
	}
	objects := rankObjects(in)
	traffic, trafficReasons := rankTrafficChanges(objects, in.Edges, in.Fault, loc)
	traceKind := rankTraceKind(in)
	alertSymptom := rankAlertSymptomTime(in)
	downstream := rankClosure(in.Alert, in.Edges, false)
	upstream := rankClosure(in.Alert, in.Edges, true)
	if in.Alert == "" {
		for name := range objects {
			downstream[name] = true
		}
	}
	scope := make(map[string]bool, len(downstream))
	for name := range downstream {
		scope[name] = true
		for _, host := range objects[name].Hosts {
			scope[host] = true
		}
	}
	for _, edge := range in.Edges {
		if downstream[edge.Client] && downstream[edge.Server] {
			scope[EdgeName(edge.Client, edge.Server)] = true
		}
	}
	result.BlindSpots = append(result.BlindSpots, in.Unchecked...)
	var names []string
	for name := range objects {
		names = append(names, name)
	}
	sort.Strings(names)
	var items []*rankItem
	var scoped []ObjectSignals
	var weak []string
	visible := map[string]bool{}
	for _, name := range names {
		object := objects[name]
		var changes []Change
		for _, change := range object.Changes {
			if change.Kind != ChangeTraffic {
				changes = append(changes, change)
			}
		}
		object.Changes = append(changes, traffic[name]...)
		trafficReason := trafficReasons[name]
		item := rankSignals(object, in.Fault, traceKind, alertSymptom, loc)
		if trafficReason != "" {
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "change", Text: trafficReason})
		}
		tooLate := item.timeKnown && !in.Fault.End.IsZero() && !item.firstActivity.Before(in.Fault.End)
		visible[name] = item.visible && !tooLate
		if !scope[name] {
			if item.visible && !upstream[name] {
				result.Excluded = append(result.Excluded, Excluded{name, object.Kind, "unrelated", "不在告警对象的下游依赖路径及其主机范围内"})
			}
			continue
		}
		scoped = append(scoped, object)
		if !item.measured && rankTraceOnly(item, object, in, traceKind) {
			item.measured = true
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "strength", Text: "自身指标不足以判断（请求量不足或缺失），仅凭与告警同类的调用链主证据列为候选"})
		}
		if !item.measured && !slices.Contains(object.Missing, "metrics") && (len(object.Errors) > 0 || len(object.Slows) > 0 || len(object.Templates) > 0) {
			weak = append(weak, name)
		}
		if !item.visible {
			if rankBackground(object) {
				result.Excluded = append(result.Excluded, Excluded{name, object.Kind, "baseline", "基线里已有同样常见的终止错误，未见新的指标、状态或日志变化"})
			}
			continue
		}
		if tooLate {
			result.Excluded = append(result.Excluded, Excluded{name, object.Kind, "too_late", "可见活动全部始于故障窗结束时或之后，不能解释本次症状"})
			continue
		}
		if !item.measured && !slices.Contains(object.Missing, "metrics") {
			continue
		}
		if baseline, unknown := rankRecurringBaseline(object, in, traceKind); baseline && rankFreshChange(item, object) {
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "time", Text: "此前它发作时告警对象没有出现同类异常；但这次同时观察到新的状态变化，不按历史排除，需要复核"})
		} else if baseline {
			visible[name] = false
			result.Excluded = append(result.Excluded, Excluded{name, object.Kind, "baseline", "此前它发作时告警对象没有出现同类异常，解释不了这次的告警"})
			continue
		} else if unknown {
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "time", Text: "告警对象当时的数据缺失，无法判断是否同步"})
		}
		if trafficReason != "" && rankTrafficCarrier(item, in.Fault) {
			result.Affected = append(result.Affected, name)
			continue
		}
		if slices.Contains(object.Missing, "metrics") {
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "strength", Text: "指标缺失，强度未知；调用方侧观测、调用链或日志只能提供局部归因"})
		}
		if object.Kind == KindEdge {
			client, server, _ := strings.Cut(object.Name, "→")
			if !rankServerLatencyKnown(objects[server], object) && !rankGapEvidence(object, CallEdge{Client: client, Server: server}) {
				item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "topology", Text: "被调方自身延迟指标未知，数据不足以区分边与被调方，二者均保留为候选，需补查服务端证据"})
			}
		}
		items = append(items, item)
	}
	result.BlindSpots = rankUnique(append(result.BlindSpots, rankBlindSpots(scoped, in.Alert, in.Edges)...))
	sort.Strings(result.Affected)
	if len(weak) > 0 {
		result.Note = "以下对象仅有调用链或日志信号，未见指标异常或有效状态变化，未作为候选：" + rankBriefNames(weak)
	}
	// The gate can withhold candidates even when history is unknown; the verdict still reflects coverage.
	note := ""
	if !insufficientBaseline && len(readable) > 0 {
		note = rankAlertGate(in, alertMetrics, observation)
	}
	if note != "" {
		if !rankAlertCausal(items, alertSymptom, in.Fault) {
			result.Note = note
			if result.Verdict == VerdictNoAnomaly {
				result.Elevated = rankElevated(in, objects, downstream)
			}
			return result
		}
		result.Note = observation + "未见持续异常或通过基线检验的间歇异常，但范围内存在不晚于症状、可解释本次告警的因果类状态变化，保留候选供复核"
		for _, item := range items {
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "strength", Text: "当前归因依赖因果类状态变化，需复核告警指标及症状起点"})
		}
	}
	noAnomaly := func() {
		result.Note = observation + "未找到足以解释告警的异常。" + result.Note
		result.Elevated = rankElevated(in, objects, downstream)
	}
	if len(items) == 0 {
		if result.Verdict == VerdictNoAnomaly {
			noAnomaly()
		}
		return result
	}
	rankTraceCoverage(items, objects, in)
	rankTraceLayers(items, objects, in, traceKind)
	rankCausalLayers(items, in.Edges, in.Fault, alertSymptom, traceKind)
	var kept []*rankItem
	for _, item := range items {
		if cause, certain := rankSymptom(item, items, in.Edges, in.Fault); cause != "" {
			if certain {
				result.Excluded = append(result.Excluded, Excluded{item.candidate.Object, item.candidate.Kind, "symptom", "下游 " + cause + " 的同类异常不晚于它，终止错误也落在下游，未见本对象独立变化"})
				continue
			}
			item.symptom = true
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "topology", Text: "下游 " + cause + " 的同类异常不晚于它，可能是传播的症状；证据不足以排除，暂后排"})
		}
		kept = append(kept, item)
	}
	rankSignalsTogether(kept)
	sort.SliceStable(kept, func(i, j int) bool {
		a, b := kept[i], kept[j]
		if a.causal != b.causal {
			return a.causal
		}
		if a.traceLayer != b.traceLayer {
			return a.traceLayer
		}
		if a.symptom != b.symptom {
			return !a.symptom
		}
		if a.mean != b.mean {
			return a.mean < b.mean
		}
		if a.impact != b.impact {
			return a.impact > b.impact
		}
		return a.candidate.Object < b.candidate.Object
	})
	for i, item := range kept {
		if i == MaxCandidates {
			break
		}
		candidate := item.candidate
		if insufficientBaseline {
			// Keep the ranking as clues, but insufficient history cannot establish onset order.
			candidate.Onset = nil
			isOrder := func(e Evidence) bool { return e.Signal == "order" }
			candidate.Supports = slices.DeleteFunc(candidate.Supports, isOrder)
			candidate.Against = append([]Evidence{{Signal: "time", Text: baselineNote}}, slices.DeleteFunc(candidate.Against, isOrder)...)
		}
		result.Candidates = append(result.Candidates, candidate)
	}
	if len(result.Candidates) > 0 && !insufficientBaseline {
		result.Verdict = VerdictCandidates
	}
	// Impact follows reverse call paths; independent candidates remain candidates.
	selected := map[string]bool{}
	for _, item := range kept {
		selected[item.candidate.Object] = true
	}
	affected := map[string]bool{}
	for _, name := range result.Affected {
		affected[name] = true
	}
	result.Affected = nil
	for _, candidate := range result.Candidates {
		roots := []string{candidate.Object}
		if candidate.Kind == KindEdge {
			client, _, _ := strings.Cut(candidate.Object, "→")
			roots = []string{client}
		} else if candidate.Kind == KindHost {
			roots = nil
			for _, name := range names {
				for _, host := range objects[name].Hosts {
					if host == candidate.Object {
						roots = append(roots, name)
						break
					}
				}
			}
		}
		for _, root := range roots {
			for name := range rankClosure(root, in.Edges, true) {
				if !selected[name] && visible[name] {
					affected[name] = true
				}
			}
		}
	}
	// A host's impact comes from every service placed on it, not just one chosen instance.
	for _, name := range names {
		if !affected[name] {
			continue
		}
		for _, host := range objects[name].Hosts {
			if !selected[host] {
				affected[host] = true
			}
		}
	}
	for name := range affected {
		result.Affected = append(result.Affected, name)
	}
	sort.Strings(result.Affected)
	if result.Verdict == VerdictNoAnomaly {
		noAnomaly()
	}
	return result
}

// Only own SERVER-span error rates share service health semantics; caller and edge failures also count client errors.
func rankElevated(in Input, objects map[string]ObjectSignals, downstream map[string]bool) []Elevated {
	byMetric := map[[2]string]Elevated{}
	for _, object := range in.Objects {
		name, kind := object.Name, objects[object.Name].Kind
		if !downstream[name] || kind != KindService {
			continue
		}
		for _, metric := range object.Onsets {
			baseline := metric.Onset.Baseline
			if metric.Metric != "error_rate" || metric.Kind != MetricErrorRate || metric.Source != "" || !(baseline >= UnhealthyErrorRate) {
				continue
			}
			// Duplicate own-metric rows share one entry; retain the highest measured baseline.
			key := [2]string{name, metric.Metric}
			if previous, ok := byMetric[key]; !ok || baseline > previous.Baseline {
				byMetric[key] = Elevated{Object: name, Kind: kind, Metric: metric.Metric, Baseline: baseline}
			}
		}
	}
	var elevated []Elevated
	for _, row := range byMetric {
		elevated = append(elevated, row)
	}
	sort.Slice(elevated, func(i, j int) bool {
		a, b := elevated[i], elevated[j]
		if a.Baseline != b.Baseline {
			return a.Baseline > b.Baseline
		}
		if a.Object != b.Object {
			return a.Object < b.Object
		}
		return a.Metric < b.Metric
	})
	if len(elevated) > rankElevatedLimit {
		elevated = elevated[:rankElevatedLimit]
	}
	return elevated
}

// The five signals vote by their own ranks; an unread signal takes a neutral middle rank.
var rankSignalNames = [...]string{"strength", "trace", "order", "change", "log"}

type rankItem struct {
	object         ObjectSignals
	candidate      Candidate
	values         [5]float64
	known          [5]bool
	order          *Onset
	visible        bool
	measured       bool
	symptom        bool
	causal         bool
	alertCausal    bool
	changes        []Change
	independentLog bool
	traceAbsent    bool
	traceSupported bool
	tracePrimary   bool
	traceLayer     bool
	mean           float64
	firstActivity  time.Time
	timeKnown      bool
	impact         float64
}

// rankTraceOnly keeps an unmeasurable candidate when enough matching traces show where requests fail or spend time.
func rankTraceOnly(item *rankItem, object ObjectSignals, in Input, kind MetricKind) bool {
	samples := in.ErrorTraceSamples
	if kind == MetricLatency {
		samples = in.SlowTraceSamples
	}
	if samples < rankTraceMinSamples || !item.tracePrimary {
		return false
	}
	for _, metric := range object.Onsets {
		if metric.Kind == MetricLatency && metric.Source != "callers" &&
			(metric.Onset.Status == StatusNormal || metric.Onset.Status == StatusAnomalous) {
			return false
		}
	}
	return true
}

// rankServerLatencyKnown requires an actual server-side observation; insufficient P99 is not evidence of normal latency.
func rankServerLatencyKnown(callee, edge ObjectSignals) bool {
	for _, metric := range callee.Onsets {
		if metric.Source != "callers" && metric.Metric == "p99" &&
			(metric.Onset.Status == StatusNormal || metric.Onset.Status == StatusAnomalous) {
			return true
		}
	}
	for _, metric := range edge.Onsets {
		if metric.Metric == "server_p99" && (metric.Onset.Status == StatusNormal || metric.Onset.Status == StatusAnomalous) {
			return true
		}
	}
	return false
}

// rankGapEvidence locates increased client waiting outside the matched server work, which belongs between the two services.
func rankGapEvidence(object ObjectSignals, edge CallEdge) bool {
	for _, stat := range object.Slows {
		if stat.Gap && stat.Service == edge.Client && stat.Peer == edge.Server && stat.Share > 0 && stat.SlowMedian > 0 &&
			(!stat.NormalKnown || stat.SlowMedian > stat.NormalMedian) {
			return true
		}
	}
	return false
}

// rankErrorSupport requires a substantial share even without a baseline, because a rare terminal error cannot explain the alert.
func rankErrorSupport(stat ErrorStat) bool {
	if stat.Traces == 0 {
		return false
	}
	if stat.NormalKnown {
		return rankErrorContrast(stat) > 0
	}
	return stat.Share >= rankTraceMinContrast
}

// rankSlowSupport requires a substantial share without a baseline, because isolated slow locations cannot explain widespread latency.
func rankSlowSupport(stat SlowStat) bool {
	if stat.Share <= 0 || stat.SlowMedian <= 0 {
		return false
	}
	if stat.NormalKnown {
		return stat.SlowMedian > stat.NormalMedian
	}
	return stat.Share >= rankTraceMinContrast
}

// rankSharedCallee requires overlapping symptoms from distinct callers, since their common dependency is stronger evidence than separate link failures.
func rankSharedCallee(edge CallEdge, edges []CallEdge, fault Window) bool {
	symptoms := map[string][]Onset{}
	for _, call := range edges {
		if call.Server != edge.Server {
			continue
		}
		for _, metric := range call.Onsets {
			if metric.Metric == "server_p99" || (metric.Kind != MetricErrorRate && metric.Kind != MetricLatency) {
				continue
			}
			for _, onset := range rankOnsetEpisodes(metric.Onset) {
				if onset.Direction == "up" && rankOngoing(onset, fault) && rankEpisodeInFault(onset, fault) {
					symptoms[call.Client] = append(symptoms[call.Client], onset)
				}
			}
		}
	}
	for _, onset := range symptoms[edge.Client] {
		callers := map[string]bool{edge.Client: true}
		for client, onsets := range symptoms {
			if callers[client] {
				continue
			}
			for _, symptom := range onsets {
				if rankEpisodesOverlap(onset, symptom, fault) {
					callers[client] = true
					break
				}
			}
		}
		if len(callers) >= rankSharedCalleeMinCallers {
			return true
		}
	}
	return false
}

// rankObjects keeps both locations when server latency is unknown; concurrent failing callers favor the callee, while measured gaps identify the edge.
func rankObjects(in Input) map[string]ObjectSignals {
	objects := make(map[string]ObjectSignals, len(in.Objects)+len(in.Edges))
	for _, object := range in.Objects {
		if object.Kind == "" {
			object.Kind = KindService
		}
		objects[object.Name] = object
	}
	for _, object := range in.Objects {
		for _, host := range object.Hosts {
			if _, ok := objects[host]; !ok {
				objects[host] = ObjectSignals{Name: host, Kind: KindHost}
			}
		}
	}
	for _, edge := range in.Edges {
		for _, name := range []string{edge.Client, edge.Server} {
			if _, ok := objects[name]; !ok {
				objects[name] = ObjectSignals{Name: name, Kind: KindService, Missing: []string{"metrics", "traces"}}
			}
		}
	}
	// Decide from the callee's own observations before any client-side metrics are merged in.
	own := make(map[string]ObjectSignals, len(objects))
	for name, object := range objects {
		own[name] = object
	}
	for _, edge := range in.Edges {
		name := EdgeName(edge.Client, edge.Server)
		object := objects[name]
		object.Name, object.Kind = name, KindEdge
		// Make a private slice before adding graph observations to a caller-owned object.
		object.Onsets = append(append([]MetricOnset(nil), object.Onsets...), edge.Onsets...)
		independent := rankEdgeIndependent(object, own[edge.Server], in.Fault)
		shared := rankSharedCallee(edge, in.Edges, in.Fault)
		gap := rankGapEvidence(own[edge.Server], edge) || rankGapEvidence(object, edge)
		if shared {
			independent = false
		} else if own[edge.Server].Kind == KindService && gap {
			independent = true
		}
		if independent && !rankServerLatencyKnown(own[edge.Server], object) && !gap {
			callee := objects[edge.Server]
			callee.Onsets = append([]MetricOnset(nil), callee.Onsets...)
			for _, metric := range object.Onsets {
				if metric.Metric != "server_p99" && metric.Onset.Status == StatusAnomalous {
					metric.Metric = name + " 的 " + metric.Metric
					callee.Onsets = append(callee.Onsets, metric)
				}
			}
			objects[edge.Server] = callee
		}
		if independent {
			callee := own[edge.Server]
			object.Errors = append([]ErrorStat(nil), object.Errors...)
			for _, stat := range callee.Errors {
				if stat.Service == edge.Client && stat.Peer == edge.Server {
					object.Errors = append(object.Errors, stat)
				}
			}
			object.Slows = append([]SlowStat(nil), object.Slows...)
			for _, stat := range callee.Slows {
				if stat.Service == edge.Client && stat.Peer == edge.Server {
					object.Slows = append(object.Slows, stat)
				}
			}
			object.Sides = append([]ErrorStat(nil), object.Sides...)
			for _, stat := range callee.Sides {
				if stat.Service == edge.Client && stat.Peer == edge.Server {
					object.Sides = append(object.Sides, stat)
				}
			}
			objects[name] = object
			continue
		}
		callee := objects[edge.Server]
		callee.Onsets = append([]MetricOnset(nil), callee.Onsets...)
		for _, metric := range object.Onsets {
			if metric.Onset.Status == StatusAnomalous {
				metric.Metric = name + " 的 " + metric.Metric
				callee.Onsets = append(callee.Onsets, metric)
			}
		}
		// A non-nil empty observation is evidence of a completed check.
		callee.Errors = append(slices.Clone(callee.Errors), object.Errors...)
		callee.Slows = append(slices.Clone(callee.Slows), object.Slows...)
		callee.Sides = append(append([]ErrorStat(nil), callee.Sides...), object.Sides...)
		callee.Changes = append(append([]Change(nil), callee.Changes...), object.Changes...)
		callee.Templates = append(slices.Clone(callee.Templates), object.Templates...)
		objects[edge.Server] = callee
		delete(objects, name)
	}
	rankAttributeLogs(objects)
	return objects
}

// rankEdgeIndependent compares caller deterioration with the server's own work; unknown latency is resolved without excluding either location by rankObjects.
func rankEdgeIndependent(edge, callee ObjectSignals, fault Window) bool {
	if callee.Kind != KindService {
		return false
	}
	var servers []MetricOnset
	for _, metric := range callee.Onsets {
		if metric.Source == "callers" || (metric.Metric != "error_rate" && metric.Metric != "p99") {
			continue
		}
		servers = append(servers, metric)
	}
	for _, metric := range edge.Onsets {
		if metric.Metric == "server_p99" {
			servers = append(servers, metric)
		}
	}
	clientAbnormal := false
	for _, metric := range edge.Onsets {
		if metric.Metric == "server_p99" || metric.Onset.Status != StatusAnomalous || metric.Onset.Direction != "up" || (metric.Kind != MetricErrorRate && metric.Kind != MetricLatency) {
			continue
		}
		clientAbnormal = true
		for _, server := range servers {
			if server.Onset.Direction == "up" && rankPersistent(server.Onset, fault) && rankEpisodesOverlap(metric.Onset, server.Onset, fault) {
				return false
			}
		}
	}
	return clientAbnormal
}

func rankClosure(root string, edges []CallEdge, reverse bool) map[string]bool {
	seen := map[string]bool{}
	if root == "" {
		return seen
	}
	seen[root] = true
	queue := []string{root}
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		for _, edge := range edges {
			from, to := edge.Client, edge.Server
			if reverse {
				from, to = to, from
			}
			if from == name && !seen[to] {
				seen[to] = true
				queue = append(queue, to)
			}
		}
	}
	return seen
}

// rankSignals compares sustained deterioration in one robust unit; transient or improving data cannot explain an ongoing fault.
// A causal change that can explain the alert remains evidence even when another local symptom uses a different timing anchor.
// Trace support needs a meaningful share without a baseline, and client/server gaps are never a service's own work.
func rankSignals(object ObjectSignals, fault Window, traceKind MetricKind, alertSymptom Window, loc *time.Location) *rankItem {
	item := &rankItem{object: object, candidate: Candidate{Object: object.Name, Kind: object.Kind, Change: Change{Kind: ChangeUnknown}}, timeKnown: true}
	candidate := &item.candidate
	for _, metric := range object.Onsets {
		onset := metric.Onset
		if onset.Status == StatusNormal && metric.Kind != MetricSaturation {
			item.known[0] = true
		}
		if onset.Status != StatusAnomalous {
			continue
		}
		item.visible, item.measured = true, true
		item.observe(onset.Start)
		eligible := metric.Kind != MetricSaturation && onset.Direction == "up" && rankOngoing(onset, fault)
		strength := 0.0
		if eligible && onsetFinite(onset.Score) {
			item.known[0] = true
			strength = math.Log(max(onset.Score/onsetThreshold, 1))
			item.values[0] = max(item.values[0], strength)
		}
		if candidate.Onset == nil || onset.Start.Before(candidate.Onset.Start) {
			copy := onset
			candidate.Onset = &copy
		}
		oldRecovered := !onset.RecoveredAt.IsZero() && !onset.RecoveredAt.After(fault.Start)
		if rankPersistent(onset, fault) && (item.order == nil || onset.Start.Before(item.order.Start)) {
			copy := onset
			item.order = &copy
		}
		signal := "strength"
		if metric.Kind == MetricSaturation {
			signal = "change"
		}
		candidate.Supports = append(candidate.Supports, Evidence{Signal: signal, Strength: strength, Text: fmt.Sprintf("%s 出现%s变化，基线 %.4g，峰值 %.4g，稳健偏离 %.3g", metric.Metric, rankDirection(onset.Direction), onset.Baseline, onset.Peak, onset.Score), Query: metric.Query})
		if eligible && metric.ExtraFailures != nil && onsetFinite(*metric.ExtraFailures) {
			item.impact = max(item.impact, *metric.ExtraFailures)
		}
		if metric.ExtraFailures != nil && onsetFinite(*metric.ExtraFailures) {
			candidate.Supports = append(candidate.Supports, Evidence{Signal: "strength", Text: fmt.Sprintf("%s 的额外失败数为 %.3g 次/秒；仅描述影响量，强度仍按稳健偏离相对判异阈值的倍数取对数", metric.Metric, *metric.ExtraFailures), Query: metric.Query})
		}
		if onset.Shape == ShapeSpike {
			candidate.Against = append(candidate.Against, Evidence{Signal: "strength", Text: metric.Metric + " 是短时尖峰，不能解释仍在持续的告警，不参与强度及起点排名", Query: metric.Query})
		}
		if onset.Direction != "up" {
			candidate.Against = append(candidate.Against, Evidence{Signal: "strength", Text: metric.Metric + " 的变化方向与故障方向相反，不参与强度排名", Query: metric.Query})
		}
		if oldRecovered {
			candidate.Against = append(candidate.Against, Evidence{Signal: "order", Text: metric.Metric + " 在故障窗开始前已于 " + onset.RecoveredAt.In(loc).Format(time.RFC3339) + " 恢复，不参与本次强度及异常起点先后的排名", Query: metric.Query})
		} else if onset.Shape == ShapeRecovered && onset.RecoveredAt.IsZero() {
			candidate.Against = append(candidate.Against, Evidence{Signal: "strength", Text: metric.Metric + " 的恢复时刻未知，无法确认异常与故障窗重叠，不参与强度及起点排名", Query: metric.Query})
		}
		var quality []string
		if onset.Quality.Contaminated {
			quality = append(quality, "基线含离群点")
		}
		if onset.Quality.LowVolume {
			quality = append(quality, "请求量不足")
		}
		if onset.Quality.MissingRatio > 0 {
			quality = append(quality, "存在缺失采样")
		}
		if len(quality) > 0 {
			candidate.Against = append(candidate.Against, Evidence{Signal: "strength", Text: metric.Metric + "：" + strings.Join(quality, "、") + "，起点和强度需结合原始查询复核", Query: metric.Query})
		}
	}
	if item.order != nil {
		item.known[2] = true
		candidate.Supports = append(candidate.Supports, Evidence{Signal: "order", Text: "持续异常起点区间为 " + item.order.Start.In(loc).Format(time.RFC3339) + " 至 " + item.order.End.In(loc).Format(time.RFC3339)})
	}
	bestError := 0.0
	for _, stat := range object.Errors {
		contrast := rankErrorContrast(stat)
		if traceKind == MetricErrorRate {
			item.known[1] = item.known[1] || stat.NormalKnown && stat.Traces > 0
			item.values[1] = max(item.values[1], contrast)
		}
		if !rankErrorSupport(stat) {
			continue
		}
		item.visible = true
		item.traceSupported = true
		item.tracePrimary = item.tracePrimary || traceKind == MetricErrorRate
		item.timeKnown = false // ErrorStat has no activity timestamp; absence cannot prove a late start.
		support := contrast
		if !stat.NormalKnown {
			support = stat.Share
		}
		if candidate.FirstFailure == nil || support > bestError || support == bestError && traceLocationLess(stat.Location, *candidate.FirstFailure) {
			location := stat.Location
			candidate.FirstFailure = &location
			bestError = support
		}
		text := fmt.Sprintf("终止错误出现在 %.1f%% 的出错调用链，故障前基线对照为 %.1f%%：%s", stat.Share*100, stat.NormalShare*100, stat.Message)
		if !stat.NormalKnown {
			text = fmt.Sprintf("终止错误出现在 %.1f%% 的出错调用链，故障前基线对照未知，无法判断是否为背景错误：%s", stat.Share*100, stat.Message)
		}
		if traceKind != MetricErrorRate {
			text += "；当前为延迟类告警，终止错误仅作辅证，不参与调用链名次"
			contrast = 0 // Auxiliary evidence must not outrank the primary symptom when briefs are trimmed.
		}
		candidate.Supports = append(candidate.Supports, Evidence{Signal: "trace", Strength: contrast, Text: text, TraceIDs: stat.TraceIDs})
	}
	for _, stat := range object.Slows {
		if stat.Gap && object.Kind != KindEdge {
			continue
		}
		if traceKind == MetricLatency {
			item.known[1] = item.known[1] || stat.NormalKnown && stat.SlowMedian > 0
		}
		if !rankSlowSupport(stat) {
			continue
		}
		item.visible = true
		item.traceSupported = true
		item.tracePrimary = item.tracePrimary || traceKind == MetricLatency
		item.timeKnown = false
		contrast := 0.0
		if stat.NormalKnown {
			contrast = stat.Share * float64(stat.SlowMedian-stat.NormalMedian) / float64(stat.SlowMedian)
			if traceKind == MetricLatency {
				item.values[1] = max(item.values[1], contrast)
			}
		}
		where := "自耗时"
		if stat.Gap {
			where = "调用双方之间的间隙耗时"
		}
		text := fmt.Sprintf("慢调用链中的%s中位数为 %.3g ms，故障前基线对照为 %.3g ms，占主耗时位置的 %.1f%%", where, stat.SlowMedian.Seconds()*1000, stat.NormalMedian.Seconds()*1000, stat.Share*100)
		if !stat.NormalKnown {
			text = fmt.Sprintf("慢调用链中的%s中位数为 %.3g ms，占主耗时位置的 %.1f%%；故障前基线对照未知，无法比较变化幅度", where, stat.SlowMedian.Seconds()*1000, stat.Share*100)
		}
		if stat.TimeEstimated {
			text += "；时间位置为估计"
		}
		if traceKind != MetricLatency {
			text += "；当前为错误类告警，自耗时仅作辅证，不参与调用链名次"
			contrast = 0
		}
		candidate.Supports = append(candidate.Supports, Evidence{Signal: "trace", Strength: contrast, Text: text, TraceIDs: stat.TraceIDs})
	}
	for _, stat := range object.Sides {
		if stat.Traces > 0 {
			candidate.Against = append(candidate.Against, Evidence{Signal: "trace", Text: "失败发生在已处理的旁支，未导致请求在此失败，不作为终止错误支持：" + stat.Message, TraceIDs: stat.TraceIDs})
		}
	}
	anchor := fault.Start
	changeOnset := rankSymptomOnsetKind(object, fault, traceKind)
	if changeOnset != nil {
		anchor = changeOnset.Start
	} else if item.order != nil {
		anchor = item.order.Start
	}
	for _, change := range object.Changes {
		if change.Kind == "" || change.Kind == ChangeUnknown {
			continue
		}
		alertCausal := rankAlertCausalChange(change, alertSymptom, fault)
		if !change.At.End.IsZero() && change.At.End.Before(anchor.Add(-DefaultOnsetOptions().Backtrack)) {
			if !alertCausal {
				candidate.Against = append(candidate.Against, Evidence{Signal: "change", Text: "状态变化早于本次回溯范围，尚不能确认与本次异常有关：" + change.Detail, Query: change.Query})
				continue
			}
			candidate.Against = append(candidate.Against, Evidence{Signal: "change", Text: "状态变化早于本对象症状的回溯范围，但仍在告警症状的回溯范围内，保留证据并复核归因：" + change.Detail, Query: change.Query})
		}
		if changeOnset != nil && change.At.Start.After(changeOnset.End) {
			if !alertCausal {
				candidate.Against = append(candidate.Against, Evidence{Signal: "time", Text: "观察到状态变化，但晚于异常起点，暂不作为最早异常的原因：" + change.What + "；" + change.Detail, Query: change.Query})
				continue
			}
			candidate.Against = append(candidate.Against, Evidence{Signal: "time", Text: "状态变化晚于本对象较早症状，不能解释其最早起点；但不晚于告警症状的已知时间上界，保留为本次告警候选：" + change.What + "；" + change.Detail, Query: change.Query})
		}
		item.visible, item.measured, item.known[3], item.values[3] = true, true, true, 1
		item.alertCausal = item.alertCausal || alertCausal
		item.changes = append(item.changes, change)
		item.observe(change.At.Start)
		if candidate.Change.Kind == ChangeUnknown || rankChangeDistance(change, anchor) < rankChangeDistance(candidate.Change, anchor) {
			candidate.Change = change
		}
		candidate.Supports = append(candidate.Supports, Evidence{Signal: "change", Strength: 1, Text: "观察到状态变化：" + change.What + "；" + change.Detail, Query: change.Query})
	}
	item.known[4] = object.Templates != nil && !slices.Contains(object.Missing, "logs")
	seen := map[string]bool{}
	for _, template := range object.Templates {
		item.known[4] = item.known[4] || template.Lines > 0
		if !rankNovelLog(template) {
			continue
		}
		key := template.ID
		if key == "" {
			key = template.Text
		}
		if seen[key] {
			continue
		}
		seen[key] = true
		logOnset := fault.Start
		if item.order != nil {
			logOnset = item.order.Start
		}
		if !rankLogNear(template, logOnset) {
			candidate.Against = append(candidate.Against, Evidence{Signal: "log", Text: "日志模板首次出现不在本次异常起点附近，未作为独立证据：" + template.Text, TemplateIDs: []string{template.ID}})
			continue
		}
		item.values[4]++
		item.visible = true
		item.observe(template.FirstSeen)
		text := "warn 及以上日志出现新模式或突增：" + template.Text
		if template.Reporter != "" && template.Reporter != object.Name {
			text = "日志由 " + template.Reporter + " 记录并指向本对象：" + template.Text
		} else if template.Change == logpattern.ChangeNew {
			item.independentLog = true
		}
		candidate.Supports = append(candidate.Supports, Evidence{Signal: "log", Strength: 1, Text: text, TemplateIDs: []string{template.ID}})
	}
	if candidate.Change.Kind == ChangeUnknown && item.visible {
		candidate.Against = append(candidate.Against, Evidence{Signal: "change", Text: "尚未观察到能解释异常的状态变化，当前只能定位对象，原因未知"})
	}
	if object.Kind == KindEdge {
		for _, metric := range object.Onsets {
			if metric.Metric != "server_p99" && metric.Onset.Status == StatusAnomalous {
				candidate.Supports = append(candidate.Supports, Evidence{Signal: "topology", Text: "调用方一侧的 " + metric.Metric + " 异常，需结合被调方服务端指标与调用链区分边与被调方；尚不能区分网络与排队", Query: metric.Query})
				break
			}
		}
	}
	return item
}

func rankDirection(direction string) string {
	if direction == "down" {
		return "下降"
	}
	return "上升"
}

func rankPersistent(onset Onset, fault Window) bool {
	if onset.Status != StatusAnomalous {
		return false
	}
	switch onset.Shape {
	case ShapeStep, ShapeRamp:
		return true
	case ShapeRecovered:
		return !onset.RecoveredAt.IsZero() && onset.RecoveredAt.After(fault.Start)
	default:
		return false
	}
}

// rankOngoing accepts sustained shapes and baseline-checked intermittent faults even when recovery occurred inside the fault window.
func rankOngoing(onset Onset, fault Window) bool {
	return rankPersistent(onset, fault) || onset.Status == StatusAnomalous && onset.Shape == ShapeIntermittent &&
		(onset.RecoveredAt.IsZero() || onset.RecoveredAt.After(fault.Start))
}

// rankOnsetEpisodes preserves every detected stretch, since one recovered excursion cannot erase a later fault.
func rankOnsetEpisodes(onset Onset) []Onset {
	if len(onset.Episodes) > 0 {
		return onset.Episodes
	}
	return []Onset{onset}
}

// rankEpisodeInFault requires temporal overlap, since an old recovery or a later onset cannot explain this fault window.
func rankEpisodeInFault(onset Onset, fault Window) bool {
	return onset.Status == StatusAnomalous && !onset.Start.IsZero() &&
		(fault.End.IsZero() || onset.Start.Before(fault.End)) &&
		(onset.RecoveredAt.IsZero() || onset.RecoveredAt.After(fault.Start))
}

// rankAlertAnomaly uses all own-metric stretches, since the alert type follows its observed fault-window symptoms.
func rankAlertAnomaly(in Input, kind MetricKind) bool {
	for _, object := range in.Objects {
		if object.Name != in.Alert {
			continue
		}
		for _, metric := range object.Onsets {
			if metric.Source == "callers" || metric.Kind != kind {
				continue
			}
			for _, onset := range rankOnsetEpisodes(metric.Onset) {
				if onset.Direction == "up" && rankEpisodeInFault(onset, in.Fault) {
					return true
				}
			}
		}
	}
	return false
}

// rankAlertMetrics collects the alert object's own error rate and latency.
func rankAlertMetrics(in Input) []MetricOnset {
	for _, object := range in.Objects {
		if in.Alert == "" || object.Name != in.Alert {
			continue
		}
		missing := slices.Contains(object.Missing, "metrics")
		var metrics []MetricOnset
		for _, metric := range object.Onsets {
			if metric.Source != "callers" && rankAlertMetricName(metric.Kind) != "" &&
				(!missing || metric.Onset.Status == StatusMissing || metric.Onset.Status == StatusInsufficient) {
				metrics = append(metrics, metric)
			}
		}
		return metrics
	}
	return nil
}

func rankAlertMetricName(kind MetricKind) string {
	switch kind {
	case MetricErrorRate:
		return "错误率"
	case MetricLatency:
		return "延迟"
	}
	return ""
}

// Readability follows the triggering metric when known and requires usable samples in both windows.
func rankAlertCoverage(metrics []MetricOnset, alertMetric MetricKind) (readable []MetricKind, insufficient bool) {
	for _, metric := range metrics {
		if alertMetric != "" && metric.Kind != alertMetric {
			continue
		}
		switch metric.Onset.Status {
		case StatusNormal, StatusAnomalous:
			if !slices.Contains(readable, metric.Kind) {
				readable = append(readable, metric.Kind)
			}
		case StatusInsufficient:
			insufficient = true
		}
	}
	return readable, insufficient
}

func rankNormalAlertMetrics(metrics []MetricOnset) []MetricKind {
	var normal, anomalous []MetricKind
	for _, metric := range metrics {
		switch metric.Onset.Status {
		case StatusNormal:
			if !slices.Contains(normal, metric.Kind) {
				normal = append(normal, metric.Kind)
			}
		case StatusAnomalous:
			anomalous = append(anomalous, metric.Kind)
		}
	}
	return slices.DeleteFunc(normal, func(kind MetricKind) bool { return slices.Contains(anomalous, kind) })
}

func rankMissingAlertMetrics(metrics []MetricOnset, alertMetric MetricKind) []MetricKind {
	var missing []MetricKind
	for _, kind := range [...]MetricKind{MetricErrorRate, MetricLatency} {
		if readable, _ := rankAlertCoverage(metrics, kind); len(readable) > 0 {
			continue
		}
		if kind == alertMetric || slices.ContainsFunc(metrics, func(metric MetricOnset) bool {
			return metric.Kind == kind && (metric.Onset.Status == StatusMissing || metric.Onset.Status == StatusInsufficient)
		}) {
			missing = append(missing, kind)
		}
	}
	return missing
}

// rankAlertGate checks every fault-window episode, since an earlier recovered metric does not disprove a later alert.
// A fault-window episode passes when ongoing or recurrent; recurrence need not satisfy the persistence rule.
func rankAlertGate(in Input, alertMetrics []MetricOnset, observation string) string {
	for _, metric := range alertMetrics {
		if metric.Onset.Status != StatusNormal && metric.Onset.Status != StatusAnomalous {
			if in.AlertMetric == "" || metric.Kind == in.AlertMetric {
				return ""
			}
			continue
		}
		for _, onset := range rankOnsetEpisodes(metric.Onset) {
			// A recurring episode passes even when it is short and already over: an alert that fired
			// on the latest round of a failure seen before is that failure, and the investigation
			// often starts just after the round ended. Whether a recurring spike is harmless is for
			// the reader to judge; the candidate says how often it happened before.
			if onset.Direction == "up" && (rankOngoing(onset, in.Fault) || onset.Quality.Recurring) && rankEpisodeInFault(onset, in.Fault) {
				return ""
			}
		}
	}
	metrics, errors, slows, logs := 0, 0, 0, 0
	for _, object := range in.Objects {
		for _, metric := range object.Onsets {
			if metric.Onset.Status == StatusAnomalous {
				metrics++
			}
		}
		errors += len(object.Errors)
		slows += len(object.Slows)
		for _, signal := range object.Templates {
			if rankNovelLog(signal) {
				logs++
			}
		}
	}
	return fmt.Sprintf("%s未见持续上升或通过基线检验的间歇异常；另观察到 %d 条指标异常、%d 处终止错误、%d 处慢链归因、%d 个新颖日志模板，当前证据不足以给出本次告警的根因候选", observation, metrics, errors, slows, logs)
}

// rankAlertSymptomTime includes short symptoms of the alert's kind, since an unrelated error fluctuation must not veto a latency cause.
// It falls back to the alert time because weak metric persistence does not erase when an incident was observed.
func rankAlertSymptomTime(in Input) Window {
	kind := rankTraceKind(in)
	var symptom *Onset
	for _, object := range in.Objects {
		if object.Name != in.Alert {
			continue
		}
		for _, metric := range object.Onsets {
			if metric.Source == "callers" || metric.Kind != kind {
				continue
			}
			for _, onset := range rankOnsetEpisodes(metric.Onset) {
				if onset.Direction != "up" || !rankEpisodeInFault(onset, in.Fault) {
					continue
				}
				if symptom == nil || onset.Start.Before(symptom.Start) {
					copy := onset
					symptom = &copy
				}
			}
		}
	}
	if symptom == nil {
		return Window{Start: in.AlertAt, End: in.AlertAt}
	}
	end := symptom.End
	if end.IsZero() {
		end = symptom.Start
	}
	return Window{Start: symptom.Start, End: end}
}

// rankAlertCausalChange uses one recent, no-later-than-symptom rule, since a causal state change needs observed timing consistent with the alert.
func rankAlertCausalChange(change Change, symptom, fault Window) bool {
	if !rankCausalKind(change.Kind) || symptom.Start.IsZero() || symptom.End.IsZero() ||
		change.At.Start.IsZero() || change.At.Start.After(symptom.End) ||
		(!fault.End.IsZero() && !change.At.Start.Before(fault.End)) {
		return false
	}
	end := change.At.End
	if end.IsZero() {
		end = change.At.Start
	}
	return !end.Before(symptom.Start.Add(-DefaultOnsetOptions().Backtrack))
}

// rankAlertCausal checks retained candidate evidence, since an excluded raw event cannot justify promising a root-cause candidate.
func rankAlertCausal(items []*rankItem, symptom, fault Window) bool {
	for _, item := range items {
		for _, change := range item.changes {
			if rankAlertCausalChange(change, symptom, fault) {
				return true
			}
		}
	}
	return false
}

// rankTraceKind uses the symptom detected nearest the alert, since an older unrelated fluctuation need not be what triggered it.
// Without a timed symptom, the larger sampled trace class determines which evidence can explain the incident.
func rankTraceKind(in Input) MetricKind {
	sampled := MetricErrorRate
	if in.SlowTraceSamples > in.ErrorTraceSamples {
		sampled = MetricLatency
	}
	// Equal distances are common on bucketed metrics. Never let query row order decide.
	preferred := in.AlertMetric
	if preferred == "" {
		preferred = sampled
	}
	var kind MetricKind
	var nearest time.Duration
	for _, object := range in.Objects {
		if object.Name != in.Alert {
			continue
		}
		for _, metric := range object.Onsets {
			if metric.Source == "callers" || (metric.Kind != MetricErrorRate && metric.Kind != MetricLatency) {
				continue
			}
			for _, onset := range rankOnsetEpisodes(metric.Onset) {
				if onset.Direction != "up" || !rankEpisodeInFault(onset, in.Fault) || onset.DetectedAt.IsZero() {
					continue
				}
				distance := onset.DetectedAt.Sub(in.AlertAt)
				if distance < 0 {
					distance = -distance
				}
				if kind == "" || distance < nearest || (distance == nearest && metric.Kind == preferred) {
					kind, nearest = metric.Kind, distance
				}
			}
		}
	}
	if kind != "" {
		return kind
	}
	return sampled
}

// rankTraceLayers starts with matching terminal failures or self time, since operators investigate where failed requests end or latency is spent rather than merely traversed nodes.
func rankTraceLayers(items []*rankItem, objects map[string]ObjectSignals, in Input, kind MetricKind) {
	samples := in.ErrorTraceSamples
	if kind == MetricLatency {
		samples = in.SlowTraceSamples
	}
	if samples < rankTraceMinSamples || !rankAlertAnomaly(in, kind) {
		return
	}
	for _, item := range items {
		item.traceLayer = item.tracePrimary
		if item.object.Kind == KindHost {
			for _, object := range objects {
				for _, host := range object.Hosts {
					if host != item.object.Name {
						continue
					}
					if kind == MetricErrorRate {
						for _, stat := range object.Errors {
							item.traceLayer = item.traceLayer || rankErrorSupport(stat)
						}
					} else {
						for _, stat := range object.Slows {
							item.traceLayer = item.traceLayer || !stat.Gap && rankSlowSupport(stat)
						}
					}
				}
			}
		}
		primary := "终止错误"
		if kind == MetricLatency {
			primary = "自耗时上升"
		}
		if item.traceLayer {
			item.candidate.Supports = append(item.candidate.Supports, Evidence{Signal: "trace", Strength: 1, Text: fmt.Sprintf("同类调用链主证据优先：已采样 %d 条同类调用链，%s落在本对象或其承载服务；在同一因果变化层内整体优先", samples, primary)})
		} else {
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "trace", Text: fmt.Sprintf("已采样 %d 条同类调用链，未见本对象及其承载服务的%s主证据，在同一因果变化层内排在有主证据的对象之后", samples, primary)})
		}
	}
}

// rankTraceCoverage requires a terminal failure or increased self time: merely traversing a node does not implicate it.
func rankTraceCoverage(items []*rankItem, objects map[string]ObjectSignals, in Input) {
	if in.Alert == "" || in.TraceSamples < rankTraceMinSamples || in.TraceObjects == nil {
		return
	}
	traversed := map[string]bool{}
	for _, name := range in.TraceObjects {
		traversed[name] = true
	}
	for _, item := range items {
		present := traversed[item.object.Name]
		supported := item.traceSupported
		if item.object.Kind == KindHost {
			for _, object := range objects {
				for _, host := range object.Hosts {
					if host != item.object.Name {
						continue
					}
					present = present || traversed[object.Name]
					for _, stat := range object.Errors {
						supported = supported || rankErrorSupport(stat)
					}
					for _, stat := range object.Slows {
						supported = supported || !stat.Gap && rankSlowSupport(stat)
					}
				}
			}
		}
		if supported && (item.tracePrimary || item.object.Kind == KindHost) {
			continue
		}
		if supported {
			item.known[1], item.values[1] = true, 0
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "trace", Text: "仅见另一类症状的调用链辅证，未见与告警同类的终止错误或自耗时变化支持，调用链名次排在同类主证据之后"})
			continue
		}
		item.known[1], item.traceAbsent, item.values[1] = true, true, -1
		text := fmt.Sprintf("已采样的 %d 条完整出错或慢调用链未经过本对象及其承载服务，未见终止错误或自耗时上升支持，调用链名次后排", in.TraceSamples)
		if present {
			text = fmt.Sprintf("已采样的 %d 条完整出错或慢调用链仅经过本对象及其承载服务，错误未终止于此且未见自耗时显著升高，与未经过同样后排", in.TraceSamples)
		}
		item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "trace", Text: text})
	}
}

func rankChangeDistance(change Change, anchor time.Time) time.Duration {
	if change.At.Start.IsZero() {
		return time.Duration(1<<63 - 1)
	}
	distance := change.At.Start.Sub(anchor)
	if distance < 0 {
		return -distance
	}
	return distance
}

func rankNovelLog(signal LogSignal) bool {
	return signal.Lines > 0 && (signal.Change == logpattern.ChangeNew || signal.Change == logpattern.ChangeSurge) && logpattern.Severe(logpattern.NormalizeLevel(signal.Level))
}

// rankFreshChange reports a causal state change that passed this fault's timing checks and is not itself the
// recurring pattern: what recurred harmlessly before does not rule out an object that also changed this time.
func rankFreshChange(item *rankItem, object ObjectSignals) bool {
	for _, change := range item.changes {
		if !rankCausalKind(change.Kind) {
			continue
		}
		recurring := false
		if change.Kind == ChangeSaturation {
			for _, metric := range object.Onsets {
				recurring = recurring || metric.Metric == change.What && metric.Onset.Quality.Recurring
			}
		}
		if !recurring {
			return true
		}
	}
	return false
}

// rankRecurringBaseline requires known historical non-coincidence: prior failures that spared the alert cannot explain it now.
// Missing history is unknown, and an independent new anomaly must not be erased by another metric's routine recurrence.
// Otherwise immediate propagation can appear late by one rate window and one coarser sampling step.
func rankRecurringBaseline(object ObjectSignals, in Input, kind MetricKind) (bool, bool) {
	if in.Alert == "" || object.Name == in.Alert {
		return false, false
	}
	var alert ObjectSignals
	for _, candidate := range in.Objects {
		if candidate.Name == in.Alert {
			alert = candidate
			break
		}
	}
	recurring, baseline, unknown := false, true, false
	for _, metric := range object.Onsets {
		onset := metric.Onset
		if !rankEpisodeInFault(onset, in.Fault) {
			continue
		}
		if !onset.Quality.Recurring {
			baseline = false
			continue
		}
		recurring = true
		unsynced := 0
		for _, at := range onset.Earlier {
			synchronous, known := false, false
			for _, observed := range alert.Onsets {
				if observed.Source == "callers" || observed.Kind != kind {
					continue
				}
				tolerance := max(rankRecurringMinTolerance,
					max(onset.RateWindow, observed.Onset.RateWindow)+max(onset.Step, observed.Onset.Step))
				observedKnown := false
				for _, coverage := range observed.Onset.Known {
					if !at.Add(-tolerance).Before(coverage.Start) && at.Add(tolerance).Before(coverage.End) {
						observedKnown = true
						break
					}
				}
				if !observedKnown {
					continue
				}
				known = true
				for _, episode := range rankOnsetEpisodes(observed.Onset) {
					if episode.Status != StatusAnomalous || episode.Direction != "up" {
						continue
					}
					end := episode.End
					if !episode.RecoveredAt.IsZero() {
						end = episode.RecoveredAt
					} else if !in.Fault.End.IsZero() {
						end = in.Fault.End
					}
					if !at.Before(episode.Start.Add(-tolerance)) && !at.After(end.Add(tolerance)) {
						synchronous = true
					}
					for _, earlier := range episode.Earlier {
						if !at.Before(earlier.Add(-tolerance)) && !at.After(earlier.Add(tolerance)) {
							synchronous = true
						}
					}
				}
			}
			if !known {
				unknown = true
			} else if !synchronous {
				unsynced++
			}
		}
		if float64(unsynced) <= float64(len(onset.Earlier))*rankRecurringUnsyncedShare {
			baseline = false
		}
	}
	return recurring && baseline && !unknown, unknown
}

// rankBackground excludes ordinary terminal failures only when the baseline already explains their frequency.
func rankBackground(object ObjectSignals) bool {
	for _, stat := range object.Errors {
		if stat.NormalKnown && stat.Traces > 0 && stat.Share <= stat.NormalShare {
			return true
		}
	}
	return false
}

func rankErrorContrast(stat ErrorStat) float64 {
	contrast := stat.Share - stat.NormalShare
	if !stat.NormalKnown || stat.Traces == 0 || contrast < rankTraceMinContrast {
		return 0
	}
	return contrast
}

func rankCausalKind(kind string) bool {
	return kind == ChangeInstances || kind == ChangeSaturation || kind == ChangeUnavailable
}

// rankSymptomOnset uses every overlapping symptom, since propagation can carry either errors or latency.
func rankSymptomOnset(object ObjectSignals, fault Window) *Onset {
	return rankSymptomOnsetKind(object, fault, "")
}

// rankSymptomOnsetKind restricts causal timing to the symptom being explained; unrelated metric changes cannot disprove that cause.
func rankSymptomOnsetKind(object ObjectSignals, fault Window, kind MetricKind) *Onset {
	var first *Onset
	for _, metric := range object.Onsets {
		if (metric.Kind != MetricErrorRate && metric.Kind != MetricLatency) || (kind != "" && metric.Kind != kind) {
			continue
		}
		for _, onset := range rankOnsetEpisodes(metric.Onset) {
			if onset.Direction != "up" || !rankOngoing(onset, fault) || !rankEpisodeInFault(onset, fault) {
				continue
			}
			if first == nil || onset.Start.Before(first.Start) {
				copy := onset
				first = &copy
			}
		}
	}
	return first
}

// rankCausalLayers shares the alert timing when persistent symptoms are unavailable, since a known incident time can constrain a cause without inventing a metric onset.
// Cause timing and secondary pressure use only the alert's symptom kind, because a cause must precede the symptom it explains.
func rankCausalLayers(items []*rankItem, edges []CallEdge, fault Window, alertSymptom Window, kind MetricKind) {
	for _, item := range items {
		root := item.object.Name
		dependents := rankClosure(root, edges, true)
		dependencies := rankClosure(root, edges, false)
		delete(dependents, root)
		delete(dependencies, root)
		if item.object.Kind == KindHost {
			for _, service := range items {
				for _, host := range service.object.Hosts {
					if host == root {
						for name := range rankClosure(service.object.Name, edges, true) {
							dependents[name] = true
						}
						for name := range rankClosure(service.object.Name, edges, false) {
							dependencies[name] = true
						}
						break
					}
				}
			}
		}
		var symptom *Onset
		for _, other := range items {
			if !dependents[other.object.Name] {
				continue
			}
			if onset := rankSymptomOnsetKind(other.object, fault, kind); onset != nil && (symptom == nil || onset.Start.Before(symptom.Start)) {
				symptom = onset
			}
		}
		if symptom == nil {
			symptom = rankSymptomOnsetKind(item.object, fault, kind)
		}
		alertFallback := symptom == nil
		if alertFallback {
			symptom = &Onset{Start: alertSymptom.Start, End: alertSymptom.End}
		}
		for _, change := range item.changes {
			if !rankCausalKind(change.Kind) || change.At.Start.IsZero() ||
				(alertFallback && !rankAlertCausalChange(change, alertSymptom, fault)) {
				continue
			}
			if change.At.Start.After(symptom.End) {
				item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "time", Text: "状态变化晚于依赖它的对象的持续症状起点，不能进入因果变化优先层：" + change.What, Query: change.Query})
				continue
			}
			secondary := ""
			if change.Kind == ChangeSaturation {
				for _, other := range items {
					if !dependencies[other.object.Name] || other.object.Name == root || rankClosure(other.object.Name, edges, false)[root] {
						continue
					}
					if onset := rankSymptomOnsetKind(other.object, fault, kind); onset != nil && onset.End.Before(change.At.Start) {
						secondary = other.object.Name
						break
					}
				}
			}
			if secondary != "" {
				item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "change", Text: "下游 " + secondary + " 更早出现持续异常，资源饱和可能是次生压力，不能进入因果变化优先层", Query: change.Query})
				continue
			}
			if !item.causal || rankChangeDistance(change, symptom.Start) < rankChangeDistance(item.candidate.Change, symptom.Start) {
				item.candidate.Change = change
			}
			item.causal = true
		}
		if item.causal {
			text := "状态变化优先：观察到实例更替、资源饱和或不可用，且不晚于依赖它的对象出现症状，排在只有症状的候选之前"
			if alertFallback {
				text = "状态变化优先：观察到实例更替、资源饱和或不可用，且不晚于告警；症状的持续起点未知，时间先后需要复核"
			}
			item.candidate.Supports = append(item.candidate.Supports, Evidence{Signal: "change", Strength: 1, Text: text})
		} else {
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "change", Text: "未见状态变化：没有观察到能在时间上解释症状的实例更替、资源饱和或不可用（流量上升不算），排在有状态变化的候选之后"})
		}
	}
}

// RetryTraffic requires a failing caller with known unchanged ingress, since more attempts alone do not establish retries.
func RetryTraffic(traffic Onset, caller ObjectSignals, fault Window) bool {
	if traffic.Status != StatusAnomalous || traffic.Direction != "up" || slices.Contains(caller.Missing, "metrics") {
		return false
	}
	entryKnown, failing := false, false
	for _, metric := range caller.Onsets {
		if metric.Source == "callers" {
			continue
		}
		if metric.Metric == "rps" {
			if metric.Onset.Status == StatusNormal || metric.Onset.Status == StatusAnomalous {
				entryKnown = true
			}
			if metric.Onset.Status == StatusAnomalous && metric.Onset.Direction == "up" && rankEpisodesOverlap(traffic, metric.Onset, fault) {
				return false
			}
		}
		active := rankOngoing(metric.Onset, fault)
		if active && metric.Onset.Direction == "up" && rankEpisodesOverlap(traffic, metric.Onset, fault) {
			failing = failing || metric.Metric == "error_rate"
		}
	}
	for _, stat := range caller.Errors {
		failing = failing || rankErrorSupport(stat)
	}
	return entryKnown && failing
}

func rankEpisodesOverlap(a, b Onset, fault Window) bool {
	if a.Status != StatusAnomalous || b.Status != StatusAnomalous {
		return false
	}
	end := func(onset Onset) time.Time {
		if !onset.RecoveredAt.IsZero() {
			return onset.RecoveredAt
		}
		return fault.End
	}
	aEnd, bEnd := end(a), end(b)
	return (aEnd.IsZero() || b.Start.Before(aEnd)) && (bEnd.IsZero() || a.Start.Before(bEnd))
}

// TrafficChanges keeps the traffic origin and attributes its load to the deepest observed bottlenecks, since capacity is treated where requests stall.
func TrafficChanges(objects []ObjectSignals, edges []CallEdge, fault Window) map[string][]Change {
	byName := make(map[string]ObjectSignals, len(objects))
	for _, object := range objects {
		if object.Kind == "" {
			object.Kind = KindService
		}
		byName[object.Name] = object
	}
	changes, _ := rankTrafficChanges(byName, edges, fault, fault.Start.Location())
	return changes
}

// rankTrafficChanges separates transmitted load from local changes; a shared upstream surge is an inducement rather than a change at every hop.
func rankTrafficChanges(objects map[string]ObjectSignals, edges []CallEdge, fault Window, loc *time.Location) (map[string][]Change, map[string]string) {
	rises := map[string]MetricOnset{}
	var names []string
	for name, object := range objects {
		if object.Kind != KindService && object.Kind != KindDatastore {
			continue
		}
		for _, metric := range object.Onsets {
			if metric.Metric != "rps" || metric.Onset.Direction != "up" || !rankOngoing(metric.Onset, fault) {
				continue
			}
			previous, ok := rises[name]
			if !ok || previous.Source == "callers" && metric.Source != "callers" {
				rises[name] = metric
			}
		}
		if _, ok := rises[name]; ok {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	reasons := map[string]string{}
	var origins []string
	for _, name := range names {
		metric := rises[name]
		var propagated, retried []string
		for _, edge := range edges {
			if edge.Server != name {
				continue
			}
			caller := objects[edge.Client]
			caller.Errors = append([]ErrorStat(nil), caller.Errors...)
			remote := objects[name]
			for _, stat := range append(append([]ErrorStat(nil), remote.Errors...), remote.Sides...) {
				if stat.Service == edge.Client && stat.Peer == name {
					caller.Errors = append(caller.Errors, stat)
				}
			}
			call := objects[EdgeName(edge.Client, name)]
			for _, stat := range append(append([]ErrorStat(nil), call.Errors...), call.Sides...) {
				if stat.Service == edge.Client && stat.Peer == name {
					caller.Errors = append(caller.Errors, stat)
				}
			}
			if callerTraffic, ok := rises[edge.Client]; ok && rankEpisodesOverlap(metric.Onset, callerTraffic.Onset, fault) &&
				!callerTraffic.Onset.Start.After(metric.Onset.End.Add(rankTrafficLeadTolerance)) {
				propagated = append(propagated, edge.Client)
			} else if RetryTraffic(metric.Onset, caller, fault) {
				retried = append(retried, edge.Client)
			}
		}
		sort.Strings(propagated)
		sort.Strings(retried)
		switch {
		case len(propagated) > 0:
			reasons[name] = "负载随上游 " + strings.Join(rankUnique(propagated), "、") + " 同期上升，不记为本对象独立的流量状态变化"
		case len(retried) > 0:
			reasons[name] = "流量上升可由调用方 " + strings.Join(rankUnique(retried), "、") + " 的重试解释：调用方同期失败，自己的入口流量未同步上升，不记为状态变化"
		case metric.Source == "callers":
			reasons[name] = "流量来自调用方侧汇总，尚未观察到独立的入口流量源头"
		default:
			origins = append(origins, name)
		}
	}
	changes := map[string][]Change{}
	for _, origin := range origins {
		metric := rises[origin]
		onset := metric.Onset
		load := "从近零基线升至 " + fmt.Sprintf("%.3g 次/秒", onset.Peak)
		if onset.Baseline > 0 {
			load = fmt.Sprintf("上升 %.3g 倍（%.3g→%.3g 次/秒）", onset.Peak/onset.Baseline, onset.Baseline, onset.Peak)
		}
		change := Change{Kind: ChangeTraffic, What: "负载上升，源头为 " + origin, At: Window{onset.Start, onset.End},
			Detail: "上游流量源头 " + origin + " 自 " + onset.Start.In(loc).Format(time.RFC3339) + " " + load, Query: metric.Query}
		changes[origin] = append(changes[origin], change)
		reasons[origin] = "本对象是流量上升的源头；若未见自身延迟、资源压力或终止失败，不将流量诱因作为待处理的瓶颈"
		path, flow := rankTrafficPath(origin, rises, edges, fault)
		var stressed []string
		for name := range path {
			if rankTrafficStress(objects[name], onset, fault) {
				stressed = append(stressed, name)
			}
		}
		sort.Strings(stressed)
		reachable := make(map[string]map[string]bool, len(stressed))
		for _, name := range stressed {
			reachable[name] = rankClosure(name, flow, false)
		}
		var deepest []string
		for _, name := range stressed {
			leaf := true
			for _, other := range stressed {
				// A call cycle has no deepest member, so preserve its equally plausible locations.
				if other != name && reachable[name][other] && !reachable[other][name] {
					leaf = false
					break
				}
			}
			if !leaf {
				continue
			}
			deepest = append(deepest, name)
			if name != origin {
				bottleneck := change
				bottleneck.Detail += "；本对象是该路径上有自身延迟、资源压力或远端调用终止失败证据的最深位置"
				changes[name] = append(changes[name], bottleneck)
			}
		}
		if len(deepest) > 0 && !(len(deepest) == 1 && deepest[0] == origin) {
			reasons[origin] = "本对象是流量上升的源头，流量传至下游瓶颈 " + strings.Join(deepest, "、") + "；仅承载突增流量时列入受影响范围，优先检查瓶颈容量"
		}
	}
	return changes, reasons
}

// rankTrafficPath follows observed concurrent load on nodes or call edges, since topology alone cannot prove that a surge reached every branch.
func rankTrafficPath(origin string, rises map[string]MetricOnset, edges []CallEdge, fault Window) (map[string]bool, []CallEdge) {
	seen := map[string]bool{origin: true}
	queue := []string{origin}
	var flow []CallEdge
	traffic := rises[origin].Onset
	for len(queue) > 0 {
		name := queue[0]
		queue = queue[1:]
		for _, edge := range edges {
			if edge.Client != name {
				continue
			}
			var observed []Onset
			if metric, ok := rises[edge.Server]; ok {
				observed = append(observed, metric.Onset)
			}
			for _, metric := range edge.Onsets {
				if metric.Kind == MetricTraffic && metric.Onset.Direction == "up" && rankOngoing(metric.Onset, fault) {
					observed = append(observed, metric.Onset)
				}
			}
			for _, onset := range observed {
				if rankEpisodesOverlap(traffic, onset, fault) && !onset.End.Add(rankTrafficLeadTolerance).Before(traffic.Start) {
					flow = append(flow, edge)
					if !seen[edge.Server] {
						seen[edge.Server] = true
						queue = append(queue, edge.Server)
					}
					break
				}
			}
		}
	}
	return seen, flow
}

// rankTrafficStress requires local pressure or a failed remote call ending here; higher throughput alone does not identify a capacity bottleneck.
func rankTrafficStress(object ObjectSignals, traffic Onset, fault Window) bool {
	if object.Kind != KindService && object.Kind != KindDatastore {
		return false
	}
	for _, metric := range object.Onsets {
		ownLatency := metric.Kind == MetricLatency && metric.Source != "callers" && metric.Metric == "p99"
		if ownLatency && metric.Onset.Direction == "up" && rankOngoing(metric.Onset, fault) &&
			!metric.Onset.End.Before(traffic.Start) && rankEpisodesOverlap(metric.Onset, traffic, fault) {
			return true
		}
	}
	for _, change := range object.Changes {
		if change.Kind == ChangeSaturation && !change.At.Start.IsZero() && !change.At.End.Before(traffic.Start) &&
			(fault.End.IsZero() || change.At.Start.Before(fault.End)) {
			return true
		}
	}
	for _, stat := range object.Errors {
		if stat.Peer == object.Name && rankErrorSupport(stat) {
			return true
		}
	}
	for _, stat := range object.Slows {
		if !stat.Gap && stat.NormalKnown && stat.Share > 0 && stat.SlowMedian >= stat.NormalMedian*traceSlowRatio && stat.SlowMedian-stat.NormalMedian >= traceSlowMinIncrease {
			return true
		}
	}
	return false
}

// rankTrafficCarrier keeps load-only transmitters among affected objects, because throughput without local deterioration is not a bottleneck.
func rankTrafficCarrier(item *rankItem, fault Window) bool {
	if item.traceSupported {
		return false
	}
	for _, change := range item.changes {
		if change.Kind != ChangeTraffic {
			return false
		}
	}
	for _, metric := range item.object.Onsets {
		if metric.Kind != MetricTraffic && metric.Onset.Direction == "up" && rankOngoing(metric.Onset, fault) {
			return false
		}
	}
	return true
}

// rankLogPeer matches observed object identities instead of wording, since dependency errors use many log formats.
func rankLogPeer(message string, names []string, reporter string) []string {
	var peers []string
	word := func(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' }
	for _, name := range names {
		if name == "" || name == reporter || strings.Contains(name, "→") {
			continue
		}
		for offset := 0; offset < len(message); {
			index := strings.Index(message[offset:], name)
			if index < 0 {
				break
			}
			start := offset + index
			end := start + len(name)
			left, right := false, false
			if start > 0 {
				r, _ := utf8.DecodeLastRuneInString(message[:start])
				left = word(r)
				if r == '.' && start > 1 {
					previous, _ := utf8.DecodeLastRuneInString(message[:start-1])
					left = word(previous)
				}
			}
			if end < len(message) {
				r, _ := utf8.DecodeRuneInString(message[end:])
				right = word(r)
				if r == '.' && end+1 < len(message) {
					next, _ := utf8.DecodeRuneInString(message[end+1:])
					right = word(next)
				}
			}
			if !left && !right {
				peers = append(peers, name)
				break
			}
			offset = end
		}
	}
	return peers
}

func rankAttributeLogs(objects map[string]ObjectSignals) {
	var names []string
	var identities []string
	for name := range objects {
		names = append(names, name)
		if objects[name].Kind == KindService || objects[name].Kind == KindDatastore || objects[name].Kind == KindHost {
			identities = append(identities, name)
		}
	}
	sort.Strings(names)
	sort.Strings(identities)
	templates := map[string][]LogSignal{}
	for _, name := range names {
		object := objects[name]
		if object.Templates != nil && templates[name] == nil {
			templates[name] = []LogSignal{}
		}
		for _, signal := range object.Templates {
			reporter := signal.Reporter
			if reporter == "" {
				reporter = name
			}
			targets := rankLogPeer(signal.Text, identities, reporter)
			if len(targets) == 0 {
				targets = []string{reporter}
			}
			for _, target := range targets {
				attributed := signal
				if target != reporter {
					attributed.Reporter = reporter
				}
				templates[target] = append(templates[target], attributed)
			}
		}
	}
	for _, name := range names {
		object := objects[name]
		object.Templates = templates[name]
		objects[name] = object
	}
}

// rankLogNear requires a new template within one detection interval, since a broad history window does not establish an independent local change.
func rankLogNear(signal LogSignal, onset time.Time) bool {
	if signal.FirstSeen.IsZero() || onset.IsZero() {
		return false
	}
	return !signal.FirstSeen.Before(onset.Add(-rankLogOnsetTolerance)) && !signal.FirstSeen.After(onset.Add(rankLogOnsetTolerance))
}

func (item *rankItem) observe(at time.Time) {
	if at.IsZero() {
		item.timeKnown = false
		return
	}
	if item.firstActivity.IsZero() || at.Before(item.firstActivity) {
		item.firstActivity = at
	}
}

// rankSymptom compares all plausible downstream causes, so the decision is independent of name order.
// Exclusion requires a downstream terminal error and no independent evidence on the object.
func rankSymptom(item *rankItem, items []*rankItem, edges []CallEdge, fault Window) (string, bool) {
	ownOnset := rankSymptomOnset(item.object, fault)
	if item.candidate.Kind == KindHost || item.candidate.Kind == KindEdge || ownOnset == nil {
		return "", false
	}
	root := item.candidate.Object
	dependencies := rankClosure(root, edges, false)
	delete(dependencies, root)
	type downstreamSymptom struct {
		name      string
		explained bool
		terminal  bool
		start     time.Time
	}
	hasTerminal := func(stat ErrorStat) bool { return rankErrorContrast(stat) > 0 }
	var candidates []downstreamSymptom
	for _, other := range items {
		if !dependencies[other.candidate.Object] {
			continue
		}
		belowOnset := rankSymptomOnset(other.object, fault)
		if belowOnset == nil {
			continue
		}
		// Mutual reachability establishes no propagation direction inside a call cycle.
		if rankClosure(other.candidate.Object, edges, false)[root] {
			continue
		}
		if belowOnset.Start.After(ownOnset.End) {
			continue
		}
		explained, possible := true, false
		for _, own := range item.object.Onsets {
			if !rankPersistent(own.Onset, fault) || own.Onset.Direction != "up" || (own.Kind != MetricErrorRate && own.Kind != MetricLatency) {
				continue
			}
			matched := false
			for _, below := range other.object.Onsets {
				if below.Kind == own.Kind && rankPersistent(below.Onset, fault) && below.Onset.Direction == "up" && !below.Onset.Start.After(own.Onset.End) {
					matched = true
					break
				}
			}
			possible = possible || matched
			explained = explained && matched
		}
		if !possible {
			continue
		}
		candidates = append(candidates, downstreamSymptom{
			name:      other.candidate.Object,
			explained: explained,
			terminal:  slices.ContainsFunc(other.object.Errors, hasTerminal),
			start:     belowOnset.Start,
		})
	}
	if len(candidates) == 0 {
		return "", false
	}
	best := slices.MinFunc(candidates, func(a, b downstreamSymptom) int {
		if a.explained != b.explained {
			if a.explained {
				return -1
			}
			return 1
		}
		if a.terminal != b.terminal {
			if a.terminal {
				return -1
			}
			return 1
		}
		if order := a.start.Compare(b.start); order != 0 {
			return order
		}
		return strings.Compare(a.name, b.name)
	})
	if item.causal || item.alertCausal || item.traceLayer || item.independentLog || slices.ContainsFunc(item.object.Errors, hasTerminal) {
		item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "topology", Text: "下游 " + best.name + " 可能解释部分症状，但本对象还有独立证据，不能仅凭依赖关系后排"})
		return "", false
	}
	if !best.explained {
		item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "topology", Text: "下游 " + best.name + " 只能解释部分症状，不能仅凭依赖关系后排"})
		return "", false
	}
	certain := best.terminal && item.object.Errors != nil && !slices.Contains(item.object.Missing, "traces")
	return best.name, certain
}

func rankSignalsTogether(items []*rankItem) {
	middle := float64(len(items)+1) / 2
	for _, item := range items {
		for _, signal := range rankSignalNames {
			item.candidate.Ranks = append(item.candidate.Ranks, SignalRank{Signal: signal, Rank: middle, Neutral: true})
		}
	}
	for signal := range rankSignalNames {
		var known []*rankItem
		for _, item := range items {
			if item.known[signal] {
				known = append(known, item)
			}
		}
		if signal == 2 {
			windows := make([]Window, len(known))
			for i, item := range known {
				windows[i] = Window{Start: item.order.Start, End: item.order.End}
			}
			ranks := rankOnsetOrder(windows)
			counts := make([]int, len(known)+1)
			for _, rank := range ranks {
				counts[rank]++
			}
			for i, item := range known {
				rank := ranks[i]
				item.candidate.Ranks[signal] = SignalRank{Signal: rankSignalNames[signal], Rank: float64(rank), Tied: counts[rank] > 1}
			}
			continue
		}
		sort.SliceStable(known, func(i, j int) bool {
			if known[i].values[signal] != known[j].values[signal] {
				return known[i].values[signal] > known[j].values[signal]
			}
			return known[i].candidate.Object < known[j].candidate.Object
		})
		for start := 0; start < len(known); {
			end := start + 1
			for end < len(known) && known[end].values[signal] == known[start].values[signal] {
				end++
			}
			for _, item := range known[start:end] {
				item.candidate.Ranks[signal].Rank = float64(start + 1)
				if signal == 1 && item.traceAbsent {
					item.candidate.Ranks[signal].Rank = float64(len(items))
				}
				item.candidate.Ranks[signal].Tied = end-start > 1
				item.candidate.Ranks[signal].Neutral = false
			}
			start = end
		}
	}
	for _, item := range items {
		for _, rank := range item.candidate.Ranks {
			item.mean += rank.Rank
		}
		item.mean /= float64(len(rankSignalNames))
	}
}

// rankOnsetOrder gives each window the number of windows that certainly ended before it began, plus one.
func rankOnsetOrder(windows []Window) []int {
	ends := make([]time.Time, len(windows))
	for i, window := range windows {
		ends[i] = window.End
	}
	slices.SortFunc(ends, time.Time.Compare)
	ranks := make([]int, len(windows))
	for i, window := range windows {
		ranks[i] = 1 + sort.Search(len(ends), func(j int) bool { return !ends[j].Before(window.Start) })
	}
	return ranks
}

func rankBlindSpots(objects []ObjectSignals, alert string, edges []CallEdge) []string {
	groups := map[string][]string{}
	distances := map[string]int{}
	if alert != "" {
		distances[alert] = 0
		queue := []string{alert}
		for len(queue) > 0 {
			name := queue[0]
			queue = queue[1:]
			for _, edge := range edges {
				if _, seen := distances[edge.Server]; edge.Client == name && !seen {
					distances[edge.Server] = distances[name] + 1
					queue = append(queue, edge.Server)
				}
			}
		}
	}
	hosts, knownHosts := 0, 0
	for _, object := range objects {
		if object.Kind == KindHost {
			hosts++
			for _, metric := range object.Onsets {
				if metric.Onset.Status == StatusNormal || metric.Onset.Status == StatusAnomalous {
					knownHosts++
					break
				}
			}
		}
		if distance, ok := distances[object.Name]; ok {
			for _, host := range object.Hosts {
				if previous, seen := distances[host]; !seen || distance+1 < previous {
					distances[host] = distance + 1
				}
			}
		}
	}
	for _, object := range objects {
		if object.Kind == KindHost && knownHosts == 0 {
			continue
		}
		missing := map[string]bool{}
		for _, what := range object.Missing {
			if what == "metrics" || what == "traces" || what == "logs" {
				missing[what] = true
			}
		}
		if object.Kind == KindDatastore {
			// Datastores expose client-side aggregates, not their own spans or application logs.
			delete(missing, "traces")
			delete(missing, "logs")
		} else {
			missing["metrics"] = missing["metrics"] || object.Onsets == nil
			if object.Kind == KindService {
				missing["traces"] = missing["traces"] || object.Errors == nil && object.Slows == nil
				missing["logs"] = missing["logs"] || object.Templates == nil
			}
		}
		for _, metric := range object.Onsets {
			if metric.Onset.Status == StatusMissing || metric.Onset.Status == StatusInsufficient {
				missing["metrics"] = true
			}
		}
		for what, absent := range missing {
			if absent {
				groups[what] = append(groups[what], object.Name)
			}
		}
	}
	var missing []string
	if hosts > 0 && knownHosts == 0 {
		missing = append(missing, "主机资源指标整体缺失，主机资源强度未知")
	}
	for _, category := range []struct{ key, title string }{{"metrics", "指标"}, {"traces", "调用链"}, {"logs", "日志"}} {
		if len(groups[category.key]) > 0 {
			sort.Slice(groups[category.key], func(i, j int) bool {
				a, aKnown := distances[groups[category.key][i]]
				b, bKnown := distances[groups[category.key][j]]
				if aKnown != bKnown {
					return aKnown
				}
				if a != b {
					return a < b
				}
				return groups[category.key][i] < groups[category.key][j]
			})
			missing = append(missing, category.title+"数据缺失或不足："+rankBriefNames(groups[category.key])+"，该类信号未知")
		}
	}
	return missing
}

func rankBriefNames(names []string) string {
	names = rankUnique(names)
	length := 0
	for i, name := range names {
		length += len([]rune(name)) + 1
		if i > 0 && length > rankBlindSpotRunes {
			return strings.Join(names[:i], "、") + fmt.Sprintf("等 %d 个对象", len(names))
		}
	}
	return strings.Join(names, "、")
}

func rankUnique(values []string) []string {
	seen := map[string]bool{}
	var unique []string
	for _, value := range values {
		if value != "" && !seen[value] {
			seen[value] = true
			unique = append(unique, value)
		}
	}
	return unique
}
