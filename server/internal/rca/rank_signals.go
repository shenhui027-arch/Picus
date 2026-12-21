package rca

import (
	"cmp"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"picus/internal/logpattern"
)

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
		displayMetric := cmp.Or(metric.displayMetric, metric.Metric)
		direction, directionCode := "上升", "metric_rise"
		if onset.Direction == "down" {
			direction, directionCode = "下降", "metric_fall"
		}
		candidate.Supports = append(candidate.Supports, Evidence{Signal: signal, Strength: strength, Messages: message(directionCode, Params{
			"metric": displayMetric, "baseline": EvidenceNumber(onset.Baseline, 'g', 4),
			"peak": EvidenceNumber(onset.Peak, 'g', 4), "score": EvidenceNumber(onset.Score, 'g', 3),
		}),
			Text: fmt.Sprintf("%s 出现%s变化，基线 %.4g，峰值 %.4g，稳健偏离 %.3g", metric.Metric, direction, onset.Baseline, onset.Peak, onset.Score), Query: metric.Query})
		if eligible && metric.ExtraFailures != nil && onsetFinite(*metric.ExtraFailures) {
			item.impact = max(item.impact, *metric.ExtraFailures)
		}
		if metric.ExtraFailures != nil && onsetFinite(*metric.ExtraFailures) {
			candidate.Supports = append(candidate.Supports, Evidence{Signal: "strength", Messages: message("metric_impact", Params{"metric": displayMetric, "failures": EvidenceNumber(*metric.ExtraFailures, 'g', 3)}),
				Text: fmt.Sprintf("%s 的额外失败数为 %.3g 次/秒；仅描述影响量，强度仍按稳健偏离相对判异阈值的倍数取对数", metric.Metric, *metric.ExtraFailures), Query: metric.Query})
		}
		if onset.Shape == ShapeSpike {
			candidate.Against = append(candidate.Against, Evidence{Signal: "strength", Messages: message("metric_spike", Params{"metric": displayMetric}),
				Text: metric.Metric + " 是短时尖峰，不能解释仍在持续的告警，不参与强度及起点排名", Query: metric.Query})
		}
		if onset.Direction != "up" {
			candidate.Against = append(candidate.Against, Evidence{Signal: "strength", Messages: message("metric_opposite", Params{"metric": displayMetric}),
				Text: metric.Metric + " 的变化方向与故障方向相反，不参与强度排名", Query: metric.Query})
		}
		if oldRecovered {
			candidate.Against = append(candidate.Against, Evidence{Signal: "order", Messages: message("metric_recovered", Params{"metric": displayMetric, "at": onset.RecoveredAt.In(loc).Format(time.RFC3339)}),
				Text: metric.Metric + " 在故障窗开始前已于 " + onset.RecoveredAt.In(loc).Format(time.RFC3339) + " 恢复，不参与本次强度及异常起点先后的排名", Query: metric.Query})
		} else if onset.Shape == ShapeRecovered && onset.RecoveredAt.IsZero() {
			candidate.Against = append(candidate.Against, Evidence{Signal: "strength", Messages: message("metric_recovery_unknown", Params{"metric": displayMetric}),
				Text: metric.Metric + " 的恢复时刻未知，无法确认异常与故障窗重叠，不参与强度及起点排名", Query: metric.Query})
		}
		var quality, issues []string
		if onset.Quality.Contaminated {
			quality = append(quality, "基线含离群点")
			issues = append(issues, "quality_outliers")
		}
		if onset.Quality.LowVolume {
			quality = append(quality, "请求量不足")
			issues = append(issues, "quality_volume")
		}
		if onset.Quality.MissingRatio > 0 {
			quality = append(quality, "存在缺失采样")
			issues = append(issues, "quality_missing")
		}
		if len(quality) > 0 {
			candidate.Against = append(candidate.Against, Evidence{Signal: "strength", Messages: message("metric_quality", Params{"metric": displayMetric, "issues": issues}),
				Text: metric.Metric + "：" + strings.Join(quality, "、") + "，起点和强度需结合原始查询复核", Query: metric.Query})
		}
	}
	if item.order != nil {
		item.known[2] = true
		start, end := item.order.Start.In(loc).Format(time.RFC3339), item.order.End.In(loc).Format(time.RFC3339)
		candidate.Supports = append(candidate.Supports, Evidence{Signal: "order", Messages: message("onset_interval", Params{"start": start, "end": end}),
			Text: "持续异常起点区间为 " + start + " 至 " + end})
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
		params := Params{"share": EvidenceNumber(stat.Share*100, 'f', 1), "message": stat.Message}
		parts := message("trace_error", params)
		text := fmt.Sprintf("终止错误出现在 %.1f%% 的出错调用链，故障前基线对照为 %.1f%%：%s", stat.Share*100, stat.NormalShare*100, stat.Message)
		if !stat.NormalKnown {
			parts[0].Code = "trace_error_unknown"
			text = fmt.Sprintf("终止错误出现在 %.1f%% 的出错调用链，故障前基线对照未知，无法判断是否为背景错误：%s", stat.Share*100, stat.Message)
		} else {
			params["normal"] = EvidenceNumber(stat.NormalShare*100, 'f', 1)
		}
		if traceKind != MetricErrorRate {
			parts = append(parts, Message{Code: "trace_error_aux"})
			text += "；当前为延迟类告警，终止错误仅作辅证，不参与调用链名次"
			contrast = 0 // Auxiliary evidence must not outrank the primary symptom when briefs are trimmed.
		}
		candidate.Supports = append(candidate.Supports, Evidence{Signal: "trace", Strength: contrast, Messages: parts,
			Text: text, TraceIDs: stat.TraceIDs})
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
		where, code := "自耗时", "trace_self"
		if stat.Gap {
			where, code = "调用双方之间的间隙耗时", "trace_gap"
		}
		params := Params{"median": EvidenceNumber(stat.SlowMedian.Seconds()*1000, 'g', 3), "share": EvidenceNumber(stat.Share*100, 'f', 1)}
		text := fmt.Sprintf("慢调用链中的%s中位数为 %.3g ms，故障前基线对照为 %.3g ms，占主耗时位置的 %.1f%%", where, stat.SlowMedian.Seconds()*1000, stat.NormalMedian.Seconds()*1000, stat.Share*100)
		if !stat.NormalKnown {
			code += "_unknown"
			text = fmt.Sprintf("慢调用链中的%s中位数为 %.3g ms，占主耗时位置的 %.1f%%；故障前基线对照未知，无法比较变化幅度", where, stat.SlowMedian.Seconds()*1000, stat.Share*100)
		} else {
			params["normal"] = EvidenceNumber(stat.NormalMedian.Seconds()*1000, 'g', 3)
		}
		parts := message(code, params)
		if stat.TimeEstimated {
			parts = append(parts, Message{Code: "trace_estimated"})
			text += "；时间位置为估计"
		}
		if traceKind != MetricLatency {
			parts = append(parts, Message{Code: "trace_slow_aux"})
			text += "；当前为错误类告警，自耗时仅作辅证，不参与调用链名次"
			contrast = 0
		}
		candidate.Supports = append(candidate.Supports, Evidence{Signal: "trace", Strength: contrast, Messages: parts,
			Text: text, TraceIDs: stat.TraceIDs})
	}
	for _, stat := range object.Sides {
		if stat.Traces > 0 {
			candidate.Against = append(candidate.Against, Evidence{Signal: "trace", Messages: message("trace_handled", Params{"message": stat.Message}),
				Text: "失败发生在已处理的旁支，未导致请求在此失败，不作为终止错误支持：" + stat.Message, TraceIDs: stat.TraceIDs})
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
				candidate.Against = append(candidate.Against, Evidence{Signal: "change", Messages: change.messages("change_early", false),
					Text: "状态变化早于本次回溯范围，尚不能确认与本次异常有关：" + change.Detail, Query: change.Query})
				continue
			}
			candidate.Against = append(candidate.Against, Evidence{Signal: "change", Messages: change.messages("change_lookback", false),
				Text: "状态变化早于本对象症状的回溯范围，但仍在告警症状的回溯范围内，保留证据并复核归因：" + change.Detail, Query: change.Query})
		}
		if changeOnset != nil && change.At.Start.After(changeOnset.End) {
			if !alertCausal {
				candidate.Against = append(candidate.Against, Evidence{Signal: "time", Messages: change.messages("change_late", true),
					Text: "观察到状态变化，但晚于异常起点，暂不作为最早异常的原因：" + change.What + "；" + change.Detail, Query: change.Query})
				continue
			}
			candidate.Against = append(candidate.Against, Evidence{Signal: "time", Messages: change.messages("change_after_local", true),
				Text: "状态变化晚于本对象较早症状，不能解释其最早起点；但不晚于告警症状的已知时间上界，保留为本次告警候选：" + change.What + "；" + change.Detail, Query: change.Query})
		}
		item.visible, item.measured, item.known[3], item.values[3] = true, true, true, 1
		item.alertCausal = item.alertCausal || alertCausal
		item.changes = append(item.changes, change)
		item.observe(change.At.Start)
		if candidate.Change.Kind == ChangeUnknown || rankChangeDistance(change, anchor) < rankChangeDistance(candidate.Change, anchor) {
			candidate.Change = change
		}
		candidate.Supports = append(candidate.Supports, Evidence{Signal: "change", Strength: 1, Messages: change.messages("change_seen", true),
			Text: "观察到状态变化：" + change.What + "；" + change.Detail, Query: change.Query})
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
			candidate.Against = append(candidate.Against, Evidence{Signal: "log", Messages: message("log_outside", Params{"template": template.Text}),
				Text: "日志模板首次出现不在本次异常起点附近，未作为独立证据：" + template.Text, TemplateIDs: []string{template.ID}})
			continue
		}
		item.values[4]++
		item.visible = true
		item.observe(template.FirstSeen)
		parts := message("log_new", Params{"template": template.Text})
		text := "warn 及以上日志出现新模式或突增：" + template.Text
		if template.Reporter != "" && template.Reporter != object.Name {
			parts = message("log_peer", Params{"reporter": template.Reporter, "template": template.Text})
			text = "日志由 " + template.Reporter + " 记录并指向本对象：" + template.Text
		} else if template.Change == logpattern.ChangeNew {
			item.independentLog = true
		}
		candidate.Supports = append(candidate.Supports, Evidence{Signal: "log", Strength: 1, Messages: parts,
			Text: text, TemplateIDs: []string{template.ID}})
	}
	if candidate.Change.Kind == ChangeUnknown && item.visible {
		candidate.Against = append(candidate.Against, Evidence{Signal: "change", Messages: message("cause_unknown", nil),
			Text: "尚未观察到能解释异常的状态变化，当前只能定位对象，原因未知"})
	}
	if object.Kind == KindEdge {
		for _, metric := range object.Onsets {
			if metric.Metric != "server_p99" && metric.Onset.Status == StatusAnomalous {
				candidate.Supports = append(candidate.Supports, Evidence{Signal: "topology", Messages: message("edge_client", Params{"metric": cmp.Or(metric.displayMetric, metric.Metric)}),
					Text: "调用方一侧的 " + metric.Metric + " 异常，需结合被调方服务端指标与调用链区分边与被调方；尚不能区分网络与排队", Query: metric.Query})
				break
			}
		}
	}
	return item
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
