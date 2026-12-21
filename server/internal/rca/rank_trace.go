package rca

import (
	"fmt"
	"time"
)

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

// rankTraceKind uses the symptom detected nearest the alert, breaking ties by the alert metric or sampled trace class.
// Without a timed symptom, sample counts determine the trace class.
func rankTraceKind(in Input) MetricKind {
	sampled := MetricErrorRate
	if in.SlowTraceSamples > in.ErrorTraceSamples {
		sampled = MetricLatency
	}
	preferred := in.AlertMetric
	if preferred != MetricLatency && preferred != MetricErrorRate {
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
		primary, primaryCode, missingCode := "终止错误", "trace_primary_error", "trace_missing_error"
		if kind == MetricLatency {
			primary, primaryCode, missingCode = "自耗时上升", "trace_primary_slow", "trace_missing_slow"
		}
		if item.traceLayer {
			item.candidate.Supports = append(item.candidate.Supports, Evidence{Signal: "trace", Strength: 1, Messages: message(primaryCode, Params{"samples": samples}),
				Text: fmt.Sprintf("同类调用链主证据优先：已采样 %d 条同类调用链，%s落在本对象或其承载服务；在同一因果变化层内整体优先", samples, primary)})
		} else {
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "trace", Messages: message(missingCode, Params{"samples": samples}),
				Text: fmt.Sprintf("已采样 %d 条同类调用链，未见本对象及其承载服务的%s主证据，在同一因果变化层内排在有主证据的对象之后", samples, primary)})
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
			item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "trace", Messages: message("trace_aux_only", nil),
				Text: "仅见另一类症状的调用链辅证，未见与告警同类的终止错误或自耗时变化支持，调用链名次排在同类主证据之后"})
			continue
		}
		item.known[1], item.traceAbsent, item.values[1] = true, true, -1
		code := "trace_absent"
		text := fmt.Sprintf("已采样的 %d 条完整出错或慢调用链未经过本对象及其承载服务，未见终止错误或自耗时上升支持，调用链名次后排", in.TraceSamples)
		if present {
			code = "trace_traversed"
			text = fmt.Sprintf("已采样的 %d 条完整出错或慢调用链仅经过本对象及其承载服务，错误未终止于此且未见自耗时显著升高，与未经过同样后排", in.TraceSamples)
		}
		item.candidate.Against = append(item.candidate.Against, Evidence{Signal: "trace", Messages: message(code, Params{"samples": in.TraceSamples}),
			Text: text})
	}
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
