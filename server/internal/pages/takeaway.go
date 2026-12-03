package pages

import (
	"cmp"
	"math"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"picus/internal/redact"
)

// RuleTakeaway describes observations in a freshly resolved block.
func RuleTakeaway(block ResolvedBlock, lang string) string {
	return ruleTakeaway(block, lang, nil)
}

func ruleTakeaway(block ResolvedBlock, lang string, reportLocation *time.Location) string {
	if block.State != "ok" {
		return ""
	}
	l := summaryLanguage(lang)
	data := record(block.Data)
	items, _ := data["items"].([]map[string]any)
	var title string
	switch block.Type {
	case "chart", "sparkline":
		title = chartTakeaway(l, block, data, reportLocation)
	case "ranking":
		if _, candidate := data["verdict"]; candidate {
			title = candidateTakeaway(l, items)
		} else {
			title = rankingTakeaway(l, items)
		}
	case "timeline":
		// An omitted event could change the start or the end of the interval.
		if !block.Truncated {
			events, _ := data["events"].([]event)
			title = timelineTakeaway(l, events, reportLocation)
		}
	case "topology":
		title = topologyTakeaway(l, data)
	case "stats":
		fields, _ := data["items"].([]ResolvedField)
		title = statsTakeaway(l, block.Title, fields)
	case "action_list":
		title = actionsTakeaway(l, items)
	case "table":
		if block.TitleKey == "pages.panels.postmortemActions" && !block.Truncated {
			rows, _ := data["rows"].([]map[string]any)
			title = actionsTakeaway(l, rows)
		}
	}
	if IsProtocolText(title) {
		return ""
	}
	title, _ = redact.String(SafeText(title))
	title = strings.TrimRight(strings.Join(strings.Fields(title), " "), "。. ")
	if !short(title, takeawayLimit(l)) {
		return ""
	}
	return title
}

func takeawayLimit(l summaryLanguage) int {
	if l == "en" {
		return 120
	}
	return 48
}

// Keep the measured facts intact. Only the label may be shortened.
func namedTakeaway(l summaryLanguage, label string, endings ...string) string {
	if IsProtocolText(label) {
		return ""
	}
	label, _ = redact.String(SafeText(label))
	label = strings.Join(strings.Fields(label), " ")
	if label == "" {
		return ""
	}
	minLabel := min(utf8.RuneCountInString(label), 10)
	for _, ending := range endings {
		if room := takeawayLimit(l) - utf8.RuneCountInString(ending); room >= minLabel {
			return truncate(label, room) + ending
		}
	}
	return ""
}

func chartTakeaway(l summaryLanguage, block ResolvedBlock, data map[string]any, reportLocation *time.Location) string {
	series, _ := data["series"].([]map[string]any)
	i := slices.IndexFunc(series, func(line map[string]any) bool {
		return line["axis"] != 1 && oneOf(str(line["role"]), "", SeriesActual)
	})
	if i < 0 {
		i = slices.IndexFunc(series, func(line map[string]any) bool {
			return line["axis"] != 1 && oneOf(str(line["role"]), SeriesBaseline, SeriesPrevious)
		})
	}
	if i >= 0 {
		return seriesTakeaway(l, block, data, series[i], reportLocation)
	}
	rows, _ := data["categories"].([]map[string]any)
	if data["palette"] == "rank" {
		return rankingTakeaway(l, rows)
	}
	if len(rows) > 0 && data["stack"] != true {
		top := rows[0]
		unit := str(top["unit"])
		for _, row := range rows {
			if _, ok := numberValue(row["value"]); !ok || str(row["unit"]) != unit {
				return ""
			}
			if count(row["value"]) > count(top["value"]) {
				top = row
			}
		}
		label := strings.Join(appendRef(appendRef(nil, str(top["label"])), str(top["series"])), " · ")
		return namedTakeaway(l, label, l.format(" 的图中最高值为 %s", " 的圖中最高值為 %s", " has the highest plotted value at %s",
			formatMeasurement(count(top["value"]), unit)))
	}
	if field, ok := data["field"].(ResolvedField); ok && field.State == "ok" {
		if value, ok := numberValue(field.Value); ok {
			return l.format("观测值为 %s", "觀測值為 %s", "The observed value was %s", formatMeasurement(value, field.Unit))
		}
	}
	return ""
}

func seriesTakeaway(l summaryLanguage, block ResolvedBlock, data, line map[string]any, reportLocation *time.Location) string {
	points, _ := line["points"].([][2]any)
	var at, peak float64
	found := false
	for _, point := range points {
		value, observed := numberValue(point[1])
		when, timed := timestamp(point[0])
		if observed && timed && (!found || value > peak || value == peak && when < at) {
			at, peak, found = when, value, true
		}
	}
	if !found {
		return ""
	}
	unit := cmp.Or(str(line["unit"]), str(data["unit"]))
	display := reportUnit(unit, math.Abs(peak))
	value, ok := convertUnit(peak, unit, display)
	if !ok {
		return ""
	}
	label := str(line["label"])
	var object string
	if reportLocation != nil {
		labels, _ := line["labels"].(map[string]string)
		var subject string
		if block.Subject != nil {
			subject = block.Subject.Object
		}
		object = chartObject(labels, subject)
	}
	if oneOf(str(line["label_key"]), "pages.signals.latency", "pages.signals.quantileLatency", "pages.signals.errorRate") {
		if metric := legacyMetricSignal(label, unit, string(l)); metric != "" {
			if object != "" {
				object += " " + metric
			} else {
				params, _ := line["label_params"].(map[string]string)
				label = params["prefix"] + metric + params["suffix"]
			}
		}
	}
	label = cmp.Or(object, label, block.Title, reportText(string(l), "指标", "指標", "The series"))
	when := takeawayTime(at, reportLocation)
	switch str(line["role"]) {
	case SeriesPrevious:
		label += reportText(string(l), "（上期）", "（上期）", " (previous period)")
	case SeriesBaseline:
		label += reportText(string(l), "（基线）", "（基線）", " (baseline)")
	}
	relation := ""
	highlight := record(data["highlight"])
	start, startOK := timestamp(highlight["start"])
	end, endOK := timestamp(highlight["end"])
	if startOK && endOK && start <= end {
		window := reportText(string(l), "标记时段", "標記時段", "marked window")
		if reportLocation != nil {
			window = reportText(string(l), "故障窗", "故障窗", "fault window")
		}
		switch {
		case at < start:
			relation = l.format("，%s之前", "，%s之前", " before the %s", window)
		case at > end:
			relation = l.format("，%s之后", "，%s之後", " after the %s", window)
		default:
			relation = l.format("，在%s内", "，在%s內", " within the %s", window)
		}
	}
	limit := ""
	if field, ok := data["threshold"].(ResolvedField); ok && field.State == "ok" && oneOf(str(line["role"]), "", SeriesActual) {
		n, numeric := numberValue(field.Value)
		if threshold, compatible := convertUnit(n, cmp.Or(field.Unit, unit), display); numeric && compatible {
			text := formatMeasurement(threshold, display)
			switch {
			case value > threshold:
				limit = l.format("，高于阈值 %s", "，高於門檻 %s", ", above the %s threshold", text)
			case value < threshold:
				limit = l.format("，低于阈值 %s", "，低於門檻 %s", ", below the %s threshold", text)
			default:
				limit = l.format("，等于阈值 %s", "，等於門檻 %s", ", at the %s threshold", text)
			}
		}
	}
	ending := func(relation, limit string) string {
		return l.format(" 图中峰值 %[2]s（%[1]s%[3]s）%[4]s", " 圖中峰值 %[2]s（%[1]s%[3]s）%[4]s",
			" reached its highest plotted value of %[2]s at %[1]s%[3]s%[4]s", when, formatMeasurement(value, display), relation, limit)
	}
	return namedTakeaway(l, label, ending(relation, limit), ending(relation, ""), ending("", limit), ending("", ""))
}

func takeawayTime(at float64, reportLocation *time.Location) string {
	when := time.UnixMilli(int64(at))
	if reportLocation == nil {
		return when.UTC().Format("01-02 15:04 UTC")
	}
	return when.In(reportLocation).Format("01-02 15:04")
}

// Ranking rows have already been sorted by the resolver. A top-N result has no global denominator.
func rankingTakeaway(l summaryLanguage, rows []map[string]any) string {
	if len(rows) == 0 {
		return ""
	}
	first, ok := numberValue(rows[0]["value"])
	if !ok {
		return ""
	}
	label, unit := str(rows[0]["label"]), str(rows[0]["unit"])
	text := formatMeasurement(first, unit)
	base := l.format(" 居首，为 %s", " 居首，為 %s", " ranks first at %s", text)
	if len(rows) < 2 {
		return namedTakeaway(l, label, base)
	}
	if slices.ContainsFunc(rows[1:], func(row map[string]any) bool { return str(row["unit"]) != unit }) {
		return ""
	}
	next, ok := numberValue(rows[1]["value"])
	if !ok || next > first {
		return ""
	}
	if next == first {
		return namedTakeaway(l, label, l.format(" 以 %s 并列第一", " 以 %s 並列第一", " ties for first at %s", text))
	}
	if next > 0 {
		if lead := (first - next) / next * 100; lead >= 0.05 && !math.IsInf(lead, 0) {
			return namedTakeaway(l, label, base+l.format("，领先次名 %s", "，領先次名 %s", ", %s ahead of second place",
				formatSummaryNumber(lead, "%", string(l))), base)
		}
	}
	return namedTakeaway(l, label, base+l.format("（次名 %s）", "（次名 %s）", " (second place: %s)", formatMeasurement(next, unit)), base)
}

func timelineTakeaway(l summaryLanguage, events []event, reportLocation *time.Location) string {
	var start, onset, alert, recovery *event
	for i := range events {
		e := &events[i]
		switch e.Kind {
		case "onset":
			if onset == nil {
				onset = e
			}
			if start == nil {
				start = e
			}
		case "first_alert", "alert", "alert_fired", "alert_fired_created":
			if alert == nil {
				alert = e
			}
			if start == nil {
				start = e
			}
		case "recovery", "recovered", "resolved", "auto_resolved", "marked_resolved":
			if recovery == nil && start != nil && e.sourceKind != "get_restarts" &&
				e.LabelKey != "incidents.detail.timeline.code.auto_reconciled" && e.At > start.At {
				recovery = e
			}
		}
	}
	if recovery != nil {
		duration := takeawayDuration(l, recovery.At-start.At)
		when := takeawayTime(recovery.At, reportLocation)
		if start == onset {
			return l.format("从异常到恢复用时 %s（%s 恢复）", "從異常到恢復用時 %s（%s 恢復）", "Recovery took %s from onset, ending at %s", duration, when)
		}
		return l.format("从首个告警到恢复用时 %s（%s 恢复）", "從首個告警到恢復用時 %s（%s 恢復）", "Recovery took %s from the first alert, ending at %s", duration, when)
	}
	if onset != nil && alert != nil && alert.At > onset.At {
		return l.format("告警在异常出现 %s 后触发", "告警在異常出現 %s 後觸發", "The first alert fired %s after onset", takeawayDuration(l, alert.At-onset.At))
	}
	return ""
}

func takeawayDuration(l summaryLanguage, ms float64) string {
	if ms >= 60000 && math.Mod(ms, 60000) == 0 {
		return formatSummaryNumber(ms/60000, "min", string(l))
	}
	return formatMeasurement(ms/1000, "s")
}

func topologyTakeaway(l summaryLanguage, data map[string]any) string {
	nodes, _ := data["nodes"].([]map[string]any)
	edges, _ := data["edges"].([]map[string]string)
	center := str(data["center"])
	unhealthy := make(map[string]bool, len(nodes))
	var label string
	for _, node := range nodes {
		id := itemID(node["id"])
		unhealthy[id] = oneOf(str(node["status"]), "bad", "offline", "degraded", "down")
		if id == center && unhealthy[id] {
			label = str(node["name"])
		}
	}
	if label == "" {
		return ""
	}
	upstream, downstream := map[string][]string{}, map[string][]string{}
	for _, edge := range edges {
		if oneOf(edge["relation"], "calls", "depends_on") && edge["state"] != "pending" {
			from, to := edge["from"], edge["to"]
			upstream[to] = append(upstream[to], from)
			downstream[from] = append(downstream[from], to)
		}
	}
	if len(upstream[center])+len(downstream[center]) == 0 {
		return ""
	}
	countAbnormal := func(graph map[string][]string) string {
		seen := map[string]bool{center: true}
		queue := []string{center}
		n := 0
		for i := 0; i < len(queue); i++ {
			for _, id := range graph[queue[i]] {
				if !seen[id] {
					seen[id] = true
					queue = append(queue, id)
					n += boolInt(unhealthy[id])
				}
			}
		}
		return formatMeasurement(float64(n), "count")
	}
	return namedTakeaway(l, label, l.format(" 异常，图中另有上游 %s 个、下游 %s 个异常", " 異常，圖中另有上游 %s 個、下游 %s 個異常",
		" is unhealthy, with %s upstream and %s downstream nodes also unhealthy in the graph", countAbnormal(upstream), countAbnormal(downstream)))
}

func candidateTakeaway(l summaryLanguage, rows []map[string]any) string {
	var first, adopted map[string]any
	excluded := 0
	for _, row := range rows {
		switch str(row["status"]) {
		case "excluded":
			excluded++
			continue
		case "adopted":
			if adopted == nil {
				adopted = row
			}
		}
		if first == nil {
			first = row
		}
	}
	excludedText := formatMeasurement(float64(excluded), "count")
	if first == nil {
		if excluded == 0 {
			return ""
		}
		return l.format("已排除 %[1]s 个根因候选", "已排除 %[1]s 個根因候選", "%s root-cause %s ruled out",
			excludedText, summaryPlural(float64(excluded), "candidate was", "candidates were"))
	}
	base := reportText(string(l), " 是首选根因候选", " 是首選根因候選", " is the leading root-cause candidate")
	if adopted != nil {
		first = adopted
		base = reportText(string(l), " 是调查采纳的候选", " 是調查採納的候選", " is the candidate selected by the investigation")
	}
	detail := ""
	if n := len(list(first["supports"])); n > 0 {
		detail = l.format("，有 %[1]s 条支持依据", "，有 %[1]s 條支持依據", " with %s supporting %s",
			formatMeasurement(float64(n), "count"), summaryPlural(float64(n), "finding", "findings"))
	} else if refs, _ := first["refs"].([]string); len(refs) > 0 {
		detail = l.format("，引用 %[1]s 条依据", "，引用 %[1]s 條依據", ", citing %s %s",
			formatMeasurement(float64(len(refs)), "count"), summaryPlural(float64(len(refs)), "source", "sources"))
	}
	ruledOut := ""
	if excluded > 0 {
		ruledOut = l.format("，已排除 %s 个", "，已排除 %s 個", ", with %s ruled out", excludedText)
	}
	return namedTakeaway(l, str(first["object"]), base+detail+ruledOut, base+detail, base+ruledOut, base)
}

func statsTakeaway(l summaryLanguage, title string, fields []ResolvedField) string {
	best, result := -1.0, ""
	for _, field := range fields {
		value, numeric := numberValue(field.Value)
		if field.State != "ok" || !numeric || field.Compare == nil {
			continue
		}
		c := field.Compare
		score := 0.0
		if c.Value != 0 {
			score = math.Abs(c.Delta / c.Value)
		} else if value != 0 {
			score = 1
		}
		if score <= best {
			continue
		}
		var reference string
		switch c.Kind {
		case "threshold":
			reference = reportText(string(l), "阈值", "門檻", "threshold")
		case "baseline":
			reference = reportText(string(l), "基线", "基線", "baseline")
		case "previous":
			reference = reportText(string(l), "上期", "上期", "previous period")
		case "target":
			reference = reportText(string(l), "目标", "目標", "target")
		default:
			continue
		}
		label := cmp.Or(field.Label, statsTakeawayLabel(l, field), title)
		if label == "" && len(fields) == 1 {
			label = reportText(string(l), "观测值", "觀測值", "The observed value")
		}
		unit := reportUnit(field.Unit, max(math.Abs(value), math.Abs(c.Value)))
		current, currentOK := convertUnit(value, field.Unit, unit)
		other, otherOK := convertUnit(c.Value, cmp.Or(c.Unit, field.Unit), unit)
		if !currentOK || !otherOK {
			continue
		}
		ending := l.format(" 为 %s（%s %s）", " 為 %s（%s %s）", " was %s (%s: %s)",
			formatMeasurement(current, unit), reference, formatMeasurement(other, unit))
		if text := namedTakeaway(l, label, ending); text != "" {
			best, result = score, text
		}
	}
	return result
}

func statsTakeawayLabel(l summaryLanguage, field ResolvedField) string {
	switch field.LabelKey {
	case "pages.metrics.incident_peak":
		return reportText(string(l), "故障窗峰值", "故障窗峰值", "Incident peak")
	case "pages.metrics.latest_alert_value":
		return reportText(string(l), "最近告警值", "最近告警值", "Latest alert value")
	case "pages.briefSlots.monthIncidents":
		return reportText(string(l), "事件数", "事件數", "Incident count")
	case "pages.briefSlots.monthDetect":
		return reportText(string(l), "平均发现用时", "平均發現用時", "Mean detection time")
	case "pages.briefSlots.monthRecover":
		return reportText(string(l), "平均恢复用时", "平均恢復用時", "Mean recovery time")
	case "pages.briefSlots.monthAdoption":
		return reportText(string(l), "定位采纳率", "定位採納率", "Diagnosis adoption rate")
	case "pages.slots.error_rate":
		return reportText(string(l), "错误率", "錯誤率", "Error rate")
	case "pages.slots.memory":
		return reportText(string(l), "内存用量", "記憶體用量", "Memory usage")
	case "pages.slots.p50", "pages.slots.p95", "pages.slots.p99":
		return strings.ToUpper(strings.TrimPrefix(field.LabelKey, "pages.slots.")) + reportText(string(l), " 延迟", " 延遲", " latency")
	}
	return cmp.Or(legacyMetricSignal(field.metric, field.Unit, string(l)), field.Labels["__name__"])
}

func actionsTakeaway(l summaryLanguage, items []map[string]any) string {
	if len(items) == 0 {
		return ""
	}
	pending, unknown := 0, 0
	for _, item := range items {
		switch str(item["status"]) {
		case "open", "pending", "approved":
			pending++
		case "done", "running", "succeeded", "failed", "rejected", "expired", "cancelled":
		default:
			if item["status"] == nil && oneOf(str(item["kind"]), "manual", "read_only") {
				// These items are proposals, with no linked execution.
				pending++
			} else {
				unknown++
			}
		}
	}
	total := formatMeasurement(float64(len(items)), "count")
	todo := formatMeasurement(float64(pending), "count")
	item := summaryPlural(float64(len(items)), "item", "items")
	if unknown == 0 {
		return l.format("共 %[1]s 项行动，%[2]s 项待办", "共 %[1]s 項行動，%[2]s 項待辦", "%[1]s action %[3]s, %[2]s pending", total, todo, item)
	}
	if pending > 0 {
		return l.format("共 %[1]s 项行动，至少 %[2]s 项待办", "共 %[1]s 項行動，至少 %[2]s 項待辦", "%[1]s action %[3]s, at least %[2]s pending", total, todo, item)
	}
	return l.format("列出 %[1]s 项行动", "列出 %[1]s 項行動", "%s action %s listed", total, item)
}
