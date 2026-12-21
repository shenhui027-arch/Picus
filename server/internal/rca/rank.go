package rca

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
)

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
		trafficReason, hasTrafficReason := trafficReasons[name]
		item := rankSignals(object, in.Fault, traceKind, alertSymptom, loc)
		if hasTrafficReason {
			item.candidate.Against = append(item.candidate.Against, trafficReason)
		}
		tooLate := item.timeKnown && !in.Fault.End.IsZero() && !item.firstActivity.Before(in.Fault.End)
		visible[name] = item.visible && !tooLate
		if !scope[name] {
			if item.visible && !upstream[name] {
				result.Excluded = append(result.Excluded, Excluded{Object: name, Kind: object.Kind, Rule: "unrelated",
					Reason: "不在告警对象的下游依赖路径及其主机范围内", Messages: message("excluded_unrelated", nil)})
			}
			continue
		}
		scoped = append(scoped, object)
		if !item.measured && rankTraceOnly(item, object, in, traceKind) {
			item.measured = true
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "strength", Messages: message("trace_only", nil),
				Text: "自身指标不足以判断（请求量不足或缺失），仅凭与告警同类的调用链主证据列为候选"})
		}
		if !item.measured && !slices.Contains(object.Missing, "metrics") && (len(object.Errors) > 0 || len(object.Slows) > 0 || len(object.Templates) > 0) {
			weak = append(weak, name)
		}
		if !item.visible {
			if rankBackground(object) {
				result.Excluded = append(result.Excluded, Excluded{Object: name, Kind: object.Kind, Rule: "baseline",
					Reason: "基线里已有同样常见的终止错误，未见新的指标、状态或日志变化", Messages: message("excluded_background", nil)})
			}
			continue
		}
		if tooLate {
			result.Excluded = append(result.Excluded, Excluded{Object: name, Kind: object.Kind, Rule: "too_late",
				Reason: "可见活动全部始于故障窗结束时或之后，不能解释本次症状", Messages: message("excluded_too_late", nil)})
			continue
		}
		if !item.measured && !slices.Contains(object.Missing, "metrics") {
			continue
		}
		if baseline, unknown := rankRecurringBaseline(object, in, traceKind); baseline && rankFreshChange(item, object) {
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "time", Messages: message("recurring_change", nil),
				Text: "此前它发作时告警对象没有出现同类异常；但这次同时观察到新的状态变化，不按历史排除，需要复核"})
		} else if baseline {
			visible[name] = false
			result.Excluded = append(result.Excluded, Excluded{Object: name, Kind: object.Kind, Rule: "baseline",
				Reason: "此前它发作时告警对象没有出现同类异常，解释不了这次的告警", Messages: message("excluded_recurring", nil)})
			continue
		} else if unknown {
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "time", Messages: message("sync_unknown", nil),
				Text: "告警对象当时的数据缺失，无法判断是否同步"})
		}
		if hasTrafficReason && rankTrafficCarrier(item, in.Fault) {
			result.Affected = append(result.Affected, name)
			continue
		}
		if slices.Contains(object.Missing, "metrics") {
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "strength", Messages: message("strength_unknown", nil),
				Text: "指标缺失，强度未知；调用方侧观测、调用链或日志只能提供局部归因"})
		}
		if object.Kind == KindEdge {
			client, server, _ := strings.Cut(object.Name, "→")
			if !rankServerLatencyKnown(objects[server], object) && !rankGapEvidence(object, CallEdge{Client: client, Server: server}) {
				item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "topology", Messages: message("edge_or_server", nil),
					Text: "被调方自身延迟指标未知，数据不足以区分边与被调方，二者均保留为候选，需补查服务端证据"})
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
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "strength", Messages: message("causal_only", nil),
				Text: "当前归因依赖因果类状态变化，需复核告警指标及症状起点"})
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
				result.Excluded = append(result.Excluded, Excluded{Object: item.candidate.Object, Kind: item.candidate.Kind, Rule: "symptom",
					Reason: "下游 " + cause + " 的同类异常不晚于它，终止错误也落在下游，未见本对象独立变化", Messages: message("excluded_symptom", Params{"cause": cause})})
				continue
			}
			item.symptom = true
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "topology", Messages: message("downstream_symptom", Params{"cause": cause}),
				Text: "下游 " + cause + " 的同类异常不晚于它，可能是传播的症状；证据不足以排除，暂后排"})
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
			candidate.Against = append([]Evidence{{Signal: "time", Messages: message("baseline_short", Params{"minutes": int(in.AlertHistory / time.Minute), "required": int(MinBaselineHistory / time.Minute)}),
				Text: baselineNote}}, slices.DeleteFunc(candidate.Against, isOrder)...)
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
