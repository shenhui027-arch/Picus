package rca

import (
	"time"
)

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
				item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "time", Messages: message("change_after_dependent", Params{"what": change.What}),
					Text: "状态变化晚于依赖它的对象的持续症状起点，不能进入因果变化优先层：" + change.What, Query: change.Query})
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
				item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "change", Messages: message("saturation_secondary", Params{"cause": secondary}),
					Text: "下游 " + secondary + " 更早出现持续异常，资源饱和可能是次生压力，不能进入因果变化优先层", Query: change.Query})
				continue
			}
			if !item.causal || rankChangeDistance(change, symptom.Start) < rankChangeDistance(item.candidate.Change, symptom.Start) {
				item.candidate.Change = change
			}
			item.causal = true
		}
		if item.causal {
			code := "layer_change"
			text := "状态变化优先：观察到实例更替、资源饱和或不可用，且不晚于依赖它的对象出现症状，排在只有症状的候选之前"
			if alertFallback {
				code = "layer_change_fallback"
				text = "状态变化优先：观察到实例更替、资源饱和或不可用，且不晚于告警；症状的持续起点未知，时间先后需要复核"
			}
			item.candidate.Supports = append(item.candidate.Supports, Evidence{Signal: "change", Strength: 1, Messages: message(code, nil),
				Text: text})
		} else {
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "change", Messages: message("layer_no_change", nil),
				Text: "未见状态变化：没有观察到能在时间上解释症状的实例更替、资源饱和或不可用（流量上升不算），排在有状态变化的候选之后"})
		}
	}
}
