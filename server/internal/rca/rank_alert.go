package rca

import (
	"fmt"
	"slices"
	"sort"
)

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
