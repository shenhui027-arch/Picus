package pages

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"picus/internal/redact"
)

// Rule-written executive summary for periodic reports (docs/设计/报告体系重设计.md §4.2, §5.7,
// §5.8, §5.10, §5.11, §5.13, §8.1 PR-H). The platform writes these sentences from the resolved
// snapshot by fixed rules; no model is called. A sentence whose numbers are missing is left out,
// never guessed or filled with a placeholder.

const (
	SummaryRoleHeadline = "headline" // goes to ResolvedHeader.Summary (one sentence, see BuildRuleSummary for limits)
	SummaryRolePoint    = "point"    // goes to ResolvedHeader.Points (≤ headerPointsLimit, each ≤ 80 runes in Chinese or 160 in English)
)

// SummaryLine is one platform-written sentence. Refs are the snapshot sources its numbers came
// from; they gate who may read the header, exactly like the refs of an authored summary.
type SummaryLine struct {
	Role string   `json:"role"`
	Text string   `json:"text"`
	Refs []string `json:"refs,omitempty"`
}

// SummaryThreshold is the warn and fail level of a higher-is-worse metric, in Unit.
type SummaryThreshold struct {
	Warn float64
	Fail float64
	Unit string // "%"
}

// SummaryOptions carries what the rules need besides the two snapshots.
type SummaryOptions struct {
	Language string // zh-CN | zh-TW | en; anything else is treated as zh-CN (reportText)
	// Thresholds is keyed by inspection check id ("disk", "memory"), filled by the caller from
	// inspections.Checks so the summary and the inspection agree on one number.
	Thresholds map[string]SummaryThreshold
}

// SummaryFact is one number a rule reads from a resolved snapshot.
type SummaryFact struct {
	Key    string  // stable fact key: "alerts", "active_incidents", "waterline", ...
	Value  float64 // in Unit
	Unit   string  // "count", "%", "min", ...
	Object string  // label of the object for ranked facts ("db-01 · /var/lib/pg"); empty for scalars
	Ref    string  // snapshot source ref the value came from
	// Previous is the same fact in the previous issue, or a KPI's own "previous" comparison
	// (ResolvedField.Compare with Kind "previous"). Nil means there is nothing to compare with.
	Previous *float64
}

// summaryFacts holds the facts of one snapshot. Scalar keys hold one fact; ranked keys
// ("waterline", "top", "forecast", "services", "rules") hold objects sorted by value, highest first.
type summaryFacts map[string][]SummaryFact

// summaryRows holds table rows by block key, plus the table's "total" before the 20-row cap.
type summaryRows struct {
	Rows  []map[string]any
	Total int
	Refs  []string
}

// RuleSummaryTemplate reports whether a template key has summary rules.
func RuleSummaryTemplate(templateKey string) bool {
	return oneOf(MigrateTemplateKey(templateKey), "daily-health-brief", "scheduled-inspection",
		"capacity-forecast", "security-posture", "monthly-ops-review")
}

// BuildRuleSummary writes the headline and points of a periodic report. Previous issues supply
// comparisons when the same fact is present. The monthly report uses its KPIs' own comparisons.
func BuildRuleSummary(templateKey string, current Snapshot, previous *Snapshot, opts SummaryOptions) []SummaryLine {
	key := MigrateTemplateKey(templateKey)
	if !RuleSummaryTemplate(key) {
		return nil
	}
	cur, rows := extractSummaryFacts(key, current)
	word := previousPeriodWord(key, current, previous, opts.Language)
	if key == "monthly-ops-review" {
		return monthlySummary(cur, rows, word, opts)
	}

	var prev summaryFacts
	if previous != nil {
		prev, _ = extractSummaryFacts(key, *previous)
		for key, facts := range cur {
			for i := range facts {
				for _, old := range prev[key] {
					if old.Object == facts[i].Object {
						value := old.Value
						facts[i].Previous = &value
						break
					}
				}
			}
		}
	}
	switch key {
	case "daily-health-brief":
		return dailyBriefSummary(cur, word, opts)
	case "scheduled-inspection":
		return inspectionSummary(cur, rows, len(prev) > 0, word, opts)
	case "capacity-forecast":
		return capacitySummary(cur, prev, word, opts)
	case "security-posture":
		return securitySummary(cur, word, opts)
	}
	return nil
}

// ApplyRuleSummary writes the lines into an unauthored header, keeping only refs present in the snapshot.
func ApplyRuleSummary(s *Snapshot, lines []SummaryLine) {
	if len(lines) == 0 || s.Header.Summary != "" || len(s.Header.Points) > 0 {
		return
	}
	literal := strings.NewReplacer("{{", "｛｛", "}}", "｝｝")
	for _, line := range lines {
		masked, _ := redact.String(line.Text)
		text := literal.Replace(SafeText(masked))
		if strings.TrimSpace(text) == "" {
			continue
		}
		switch line.Role {
		case SummaryRoleHeadline:
			if s.Header.Summary != "" {
				continue
			}
			s.Header.Summary = text
		case SummaryRolePoint:
			if len(s.Header.Points) >= headerPointsLimit {
				continue
			}
			s.Header.Points = append(s.Header.Points, text)
		default:
			continue
		}
		s.Header.SummaryKey = ""
		for _, ref := range line.Refs {
			if slices.ContainsFunc(s.Sources, func(source Source) bool { return source.Ref == ref }) {
				s.Header.Refs = appendRef(s.Header.Refs, ref)
			}
		}
	}
}

// PreviousBriefSnapshot returns the current version of the previous published issue in the same
// workflow and publish step. On replay, the current issue bounds the lookup.
func PreviousBriefSnapshot(ctx context.Context, q pageQuerier, workflowID int64, publishStep string, runID int64) (*Snapshot, error) {
	return scanPreviousSummarySnapshot(q.QueryRow(ctx, `SELECT v.resolved FROM pages p
		JOIN page_versions v ON v.page_id = p.id AND v.version = p.current_version
		WHERE p.workflow_id = $1 AND p.publish_step = $2 AND p.deleted_at IS NULL
		  AND NOT (p.source_type = 'workflow_run' AND p.source_id = $3)
		  AND p.id < COALESCE((SELECT id FROM pages WHERE source_type = 'workflow_run' AND source_id = $3
		                     AND workflow_id = $1 AND publish_step = $2), 9223372036854775807)
		ORDER BY p.id DESC LIMIT 1`, workflowID, publishStep, runID))
}

// PreviousSourceSnapshot returns the current version of the page published for an earlier source.
func PreviousSourceSnapshot(ctx context.Context, q pageQuerier, sourceType string, sourceID int64) (*Snapshot, error) {
	if sourceID <= 0 {
		return nil, nil
	}
	return scanPreviousSummarySnapshot(q.QueryRow(ctx, `SELECT v.resolved FROM pages p
		JOIN page_versions v ON v.page_id = p.id AND v.version = p.current_version
		WHERE p.source_type = $1 AND p.source_id = $2 AND p.deleted_at IS NULL
		ORDER BY p.id DESC LIMIT 1`, sourceType, sourceID))
}

func scanPreviousSummarySnapshot(row pgx.Row) (*Snapshot, error) {
	var raw []byte
	if err := row.Scan(&raw); err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return nil, nil
		}
		return nil, err
	}
	var snapshot *Snapshot
	if json.Unmarshal(raw, &snapshot) != nil {
		return nil, nil
	}
	return snapshot, nil
}

// extractSummaryFacts reads only the registered block keys and picks for a rule. JSON normalizes
// fresh resolver data and data read back from storage to the same shape.
func extractSummaryFacts(templateKey string, s Snapshot) (summaryFacts, map[string]summaryRows) {
	var statsKey string
	var picks, charts, tables []string
	switch templateKey {
	case "daily-health-brief":
		statsKey, picks = "metrics", []string{"alerts", "active_incidents", "approvals"}
		charts = []string{"incidents", "waterline"}
	case "scheduled-inspection":
		statsKey, picks = "counts", []string{"pass", "warn", "fail", "nodata"}
		tables = []string{"changes"}
	case "capacity-forecast":
		charts = []string{"top", "forecast"}
	case "security-posture":
		statsKey, picks = "severity", []string{"critical", "high", "fixed", "scanned"}
	case "monthly-ops-review":
		statsKey, picks = "metrics", []string{"incidents", "detect_minutes", "recover_minutes", "adoption_pct"}
		charts, tables = []string{"services", "rules"}, []string{"major", "actions"}
	}

	facts, rows := summaryFacts{}, map[string]summaryRows{}
	wire, err := json.Marshal(s.Blocks)
	if err != nil {
		return facts, rows
	}
	var blocks []map[string]any
	if json.Unmarshal(wire, &blocks) != nil {
		return facts, rows
	}
	for _, block := range blocks {
		key, state, kind := str(block["key"]), str(block["state"]), str(block["type"])
		data := record(block["data"])
		var refs []string
		for _, ref := range list(block["refs"]) {
			refs = appendRef(refs, str(ref))
		}
		switch {
		case kind == "stats" && key == statsKey && state == "ok":
			for _, raw := range list(data["items"]) {
				item := record(raw)
				pick := str(item["pick"])
				value, ok := numberValue(item["value"])
				if !ok || str(item["state"]) != "ok" || !slices.Contains(picks, pick) {
					continue
				}
				unit := "count"
				switch pick {
				case "detect_minutes", "recover_minutes":
					unit = "min"
				case "adoption_pct":
					unit = "%"
				}
				fact := SummaryFact{Key: pick, Value: value, Unit: unit, Ref: str(item["ref"])}
				if templateKey == "monthly-ops-review" {
					comparison := record(item["compare"])
					if v, ok := numberValue(comparison["value"]); ok && str(comparison["kind"]) == "previous" {
						fact.Previous = &v
					}
				}
				facts[pick] = []SummaryFact{fact}
			}
		case kind == "chart" && state == "ok" && slices.Contains(charts, key):
			ref := ""
			if len(refs) > 0 {
				ref = refs[0]
			}
			categories := list(data["categories"])
			if key == "incidents" {
				if len(categories) == 0 {
					continue
				}
				if value, ok := numberValue(record(categories[len(categories)-1])["value"]); ok {
					facts["incidents_today"] = []SummaryFact{{Key: "incidents_today", Value: value, Unit: "count", Ref: ref}}
				}
				var sum float64
				var samples int
				for _, raw := range categories {
					if n, ok := numberValue(record(raw)["value"]); ok {
						sum += n
						samples++
					}
				}
				if samples >= 2 {
					facts["incidents_avg7"] = []SummaryFact{{Key: "incidents_avg7", Value: sum / float64(samples), Unit: "count", Ref: ref}}
				}
				continue
			}
			unit := "count"
			if oneOf(key, "waterline", "top", "forecast") {
				unit = "%"
			}
			for _, raw := range categories {
				category := record(raw)
				label := str(category["label"])
				value, ok := numberValue(category["value"])
				if !ok || label == "" {
					continue
				}
				if from := cmp.Or(str(category["unit"]), str(data["unit"]), unit); from != unit {
					value, ok = convertUnit(value, from, unit)
					if !ok {
						continue
					}
				}
				facts[key] = append(facts[key], SummaryFact{Key: key, Value: value, Unit: unit, Object: label, Ref: ref})
			}
			slices.SortFunc(facts[key], func(a, b SummaryFact) int {
				if n := cmp.Compare(b.Value, a.Value); n != 0 {
					return n
				}
				return strings.Compare(a.Object, b.Object)
			})
		case kind == "table" && slices.Contains(tables, key) && oneOf(state, "ok", "empty"):
			// An empty table with a reported total of zero is a measured result.
			total, ok := numberValue(data["total"])
			if !ok || total < 0 {
				continue
			}
			table := summaryRows{Total: int(total), Refs: refs}
			for _, raw := range list(data["rows"]) {
				if row := record(raw); row != nil {
					table.Rows = append(table.Rows, row)
				}
			}
			rows[key] = table
		}
	}
	return facts, rows
}

// previousPeriodWord returns an interval name only when both issues have a fetch time and the
// interval matches the cadence of the report.
func previousPeriodWord(templateKey string, current Snapshot, previous *Snapshot, language string) string {
	if templateKey == "scheduled-inspection" {
		return reportText(language, "上次", "上次", "last run")
	}
	if previous != nil && templateKey != "monthly-ops-review" {
		latestFetch := func(s Snapshot) time.Time {
			var latest time.Time
			for _, source := range s.Sources {
				if source.Meta != nil {
					at, err := time.Parse(time.RFC3339Nano, source.Meta.FetchedAt)
					if err == nil && at.After(latest) {
						latest = at
					}
				}
			}
			return latest
		}
		now, then := latestFetch(current), latestFetch(*previous)
		if !now.IsZero() && !then.IsZero() {
			switch delta := now.Sub(then); {
			case templateKey == "daily-health-brief" && delta >= 20*time.Hour && delta <= 28*time.Hour:
				return reportText(language, "昨日", "昨日", "yesterday")
			case oneOf(templateKey, "capacity-forecast", "security-posture") && delta >= 6*24*time.Hour && delta <= 8*24*time.Hour:
				return reportText(language, "上周", "上週", "last week")
			}
		}
	}
	return reportText(language, "上期", "上期", "previous period")
}

// compareClause formats a signed change, including percentage points for percent metrics.
func compareClause(fact SummaryFact, word, language string) string {
	if fact.Previous == nil {
		return ""
	}
	l := summaryLanguage(language)
	unit := fact.Unit
	if unit == "%" {
		unit = "pp"
	}
	delta := fact.Value - *fact.Previous
	value := formatSummaryNumber(delta, unit, language)
	if value == formatSummaryNumber(0, unit, language) {
		return l.format("（较%s持平）", "（較%s持平）", " (flat vs %s)", word)
	}
	if delta > 0 {
		value = "+" + value
	}
	return l.format("（较%[1]s %[2]s）", "（較%[1]s %[2]s）", " (%[2]s vs %[1]s)", word, value)
}

// formatSummaryNumber renders the number and unit. Count measure words come from the rules.
func formatSummaryNumber(v float64, unit, language string) string {
	var number, suffix string
	switch unit {
	case "count", "min":
		number = strconv.FormatFloat(math.Round(v), 'f', 0, 64)
		if unit == "min" {
			suffix = reportText(language, " 分钟", " 分鐘", " min")
		}
	case "%", "pp":
		number = strings.TrimSuffix(strconv.FormatFloat(v, 'f', 1, 64), ".0")
		suffix = "%"
		if unit == "pp" {
			suffix = reportText(language, " 个百分点", " 個百分點", " pp")
		}
	default:
		number = strconv.FormatFloat(v, 'f', -1, 64)
		if unit != "" {
			suffix = " " + unit
		}
	}
	if number == "-0" {
		number = "0"
	}
	return strings.Replace(number, "-", "−", 1) + suffix
}

// nearestThreshold picks the highest usage, with ties broken by object name, and counts objects
// at or above the warning level.
func nearestThreshold(objects []SummaryFact, t SummaryThreshold) (nearest SummaryFact, atOrAboveWarn int, ok bool) {
	if len(objects) == 0 || t.Warn == 0 && t.Fail == 0 {
		return SummaryFact{}, 0, false
	}
	nearest = objects[0]
	for _, object := range objects {
		if object.Value > nearest.Value || object.Value == nearest.Value && object.Object < nearest.Object {
			nearest = object
		}
		if object.Value >= t.Warn {
			atOrAboveWarn++
		}
	}
	return nearest, atOrAboveWarn, true
}

type summaryLanguage string

func (l summaryLanguage) format(zh, tw, en string, args ...any) string {
	return fmt.Sprintf(reportText(string(l), zh, tw, en), args...)
}

func summaryPlural(n float64, singular, plural string) string {
	if n == 1 {
		return singular
	}
	return plural
}

type summaryClause struct {
	separator string
	text      string
	refs      []string
}

func summaryPart(separator, text string, refs ...string) summaryClause {
	return summaryClause{separator, text, refs}
}

// addSummaryLine keeps only whole leading clauses and their refs when the next clause would
// exceed the language's length limit.
func addSummaryLine(lines []SummaryLine, l summaryLanguage, role string, clauses ...summaryClause) []SummaryLine {
	limit, end := 80, ""
	if role == SummaryRoleHeadline {
		limit, end = 120, reportText(string(l), "。", "。", ".")
	} else if len(lines) >= headerPointsLimit && (len(lines) > headerPointsLimit || lines[0].Role != SummaryRoleHeadline) {
		return lines
	}
	if l == "en" {
		limit *= 2
	}
	line := SummaryLine{Role: role}
	for _, clause := range clauses {
		if clause.text == "" {
			continue
		}
		next := clause.text
		if line.Text != "" {
			next = line.Text + clause.separator + clause.text
		}
		if utf8.RuneCountInString(next+end) > limit || l == "en" && len(strings.Fields(next)) > 30 {
			break
		}
		line.Text = next
		for _, ref := range clause.refs {
			line.Refs = appendRef(line.Refs, ref)
		}
	}
	if line.Text == "" {
		return lines
	}
	line.Text += end
	return append(lines, line)
}

func (facts summaryFacts) first(key string) (SummaryFact, bool) {
	if values := facts[key]; len(values) > 0 {
		return values[0], true
	}
	return SummaryFact{}, false
}

// dailyBriefSummary describes the observed alert and incident counts, with disk waterlines
// judged against the inspection catalog. New incidents, disk risk and approvals are the points.
func dailyBriefSummary(cur summaryFacts, word string, opts SummaryOptions) []SummaryLine {
	l := summaryLanguage(opts.Language)
	comma := reportText(opts.Language, "，", "，", ", ")
	semicolon := reportText(opts.Language, "；", "；", "; ")
	threshold := opts.Thresholds["disk"]
	disk, near, observedDisk := nearestThreshold(cur["waterline"], threshold)
	over := observedDisk && disk.Value >= threshold.Fail
	active, observedActive := cur.first("active_incidents")
	var headline []summaryClause
	if alerts, ok := cur.first("alerts"); ok {
		text := l.format("活跃告警 %[1]d 条", "活躍告警 %[1]d 條", "%d %s",
			int(math.Round(alerts.Value)), summaryPlural(alerts.Value, "active alert", "active alerts"))
		headline = append(headline, summaryPart(comma, text+compareClause(alerts, word, opts.Language), alerts.Ref))
	}
	if observedActive {
		text := reportText(opts.Language, "无未解决事件", "無未解決事件", "no open incidents")
		if active.Value > 0 {
			text = l.format("未解决事件 %[1]d 起", "未解決事件 %[1]d 起", "%d %s",
				int(math.Round(active.Value)), summaryPlural(active.Value, "open incident", "open incidents"))
			text += compareClause(active, word, opts.Language)
		}
		headline = append(headline, summaryPart(comma, text, active.Ref))
	}
	if observedDisk {
		value := formatSummaryNumber(disk.Value, "%", opts.Language)
		warn := formatSummaryNumber(threshold.Warn, "%", opts.Language)
		fail := formatSummaryNumber(threshold.Fail, "%", opts.Language)
		var text string
		switch {
		case over:
			text = l.format("%s 磁盘 %s 已超过阈值 %s", "%s 磁碟 %s 已超過閾值 %s", "%s disk at %s is over the %s threshold", disk.Object, value, fail)
		case near == 1:
			text = l.format("%s 磁盘 %s，是唯一接近阈值的对象", "%s 磁碟 %s，是唯一接近閾值的對象",
				"%s disk at %s, the only object near its threshold", disk.Object, value)
		case near > 1:
			text = l.format("%[1]d 个对象磁盘超过 %[2]s，最高为 %[3]s %[4]s", "%[1]d 個對象磁碟超過 %[2]s，最高為 %[3]s %[4]s",
				"%[1]d objects above %[2]s disk, highest %[3]s at %[4]s", near, warn, disk.Object, value)
		default:
			text = l.format("主机磁盘均低于 %s", "主機磁碟均低於 %s", "all host disks below %s", warn)
		}
		headline = append(headline, summaryPart(semicolon, text, disk.Ref))
	}
	if len(headline) > 0 && (observedActive || observedDisk) {
		judgment := reportText(opts.Language, "今日运行平稳：", "今日運行平穩：", "Stable today: ")
		if active.Value > 0 || over {
			judgment = reportText(opts.Language, "今日需关注：", "今日需關注：", "Needs attention today: ")
		}
		headline[0].text = judgment + headline[0].text
		if observedActive {
			headline[0].refs = appendRef(headline[0].refs, active.Ref)
		}
		if observedDisk {
			headline[0].refs = appendRef(headline[0].refs, disk.Ref)
		}
	}

	lines := addSummaryLine(nil, l, SummaryRoleHeadline, headline...)
	if today, ok := cur.first("incidents_today"); ok {
		text := l.format("今日新增事件 %[1]d 起", "今日新增事件 %[1]d 起", "%d %s today",
			int(math.Round(today.Value)), summaryPlural(today.Value, "new incident", "new incidents"))
		var average summaryClause
		if avg, ok := cur.first("incidents_avg7"); ok {
			average = summaryPart("", l.format("（7 日均值 %.1f）", "（7 日均值 %.1f）", " (7-day average %.1f)", avg.Value), avg.Ref)
		}
		lines = addSummaryLine(lines, l, SummaryRolePoint, summaryPart("", text, today.Ref), average)
	}
	if observedDisk && (near > 0 || over) {
		text := l.format("需关注：%s 磁盘 %s（阈值 %s）", "需關注：%s 磁碟 %s（閾值 %s）", "Watch: %s disk at %s (threshold %s)",
			disk.Object, formatSummaryNumber(disk.Value, "%", opts.Language), formatSummaryNumber(threshold.Fail, "%", opts.Language))
		lines = addSummaryLine(lines, l, SummaryRolePoint, summaryPart("", text, disk.Ref))
	}
	if approvals, ok := cur.first("approvals"); ok && approvals.Value > 0 {
		text := l.format("待审批 %[1]d 单", "待審批 %[1]d 單", "%d %s pending",
			int(math.Round(approvals.Value)), summaryPlural(approvals.Value, "approval", "approvals"))
		lines = addSummaryLine(lines, l, SummaryRolePoint, summaryPart("", text+compareClause(approvals, word, opts.Language), approvals.Ref))
	}
	return lines
}

// inspectionSummary uses counts for the report-wide totals and the changes table to describe
// where checks failed and how their status changed.
func inspectionSummary(cur summaryFacts, rows map[string]summaryRows, hasPrevious bool, word string, opts SummaryOptions) []SummaryLine {
	l := summaryLanguage(opts.Language)
	comma := reportText(opts.Language, "，", "，", ", ")
	semicolon := reportText(opts.Language, "；", "；", "; ")
	pass, passOK := cur.first("pass")
	warn, warnOK := cur.first("warn")
	fail, failOK := cur.first("fail")
	nodata, nodataOK := cur.first("nodata")
	total := pass.Value + warn.Value + fail.Value + nodata.Value
	if !passOK || !warnOK || !failOK || !nodataOK || total == 0 {
		return nil
	}

	base := l.format("本次巡检 %.0[1]f 项通过 %.0[2]f 项", "本次巡檢 %.0[1]f 項通過 %.0[2]f 項", "%.0[1]f %[3]s, %.0[2]f passed",
		total, pass.Value, summaryPlural(total, "check", "checks"))
	headline := []summaryClause{summaryPart("", base, pass.Ref, warn.Ref, fail.Ref, nodata.Ref)}
	table, hasChanges := rows["changes"]
	var added, worse, recovered, issues int
	devices, checks := map[string]bool{}, map[string]bool{}
	for _, row := range table.Rows {
		if oneOf(str(row["status"]), "fail", "warn") {
			issues++
			devices[str(row["device_name"])] = true
			checks[str(row["check_id"])] = true
		}
		switch str(row["change"]) {
		case "new":
			added++
		case "worse":
			worse++
		case "recovered":
			recovered++
		}
	}

	if fail.Value+warn.Value == 0 {
		headline = append(headline, summaryPart(comma, reportText(opts.Language, "无失败与警告", "無失敗與警告", "no failures or warnings"), fail.Ref, warn.Ref))
		if nodata.Value > 0 {
			text := l.format("%.0f 项无数据", "%.0f 項無資料", "%.0f without data", nodata.Value)
			headline = append(headline, summaryPart(comma, text, nodata.Ref))
		}
	} else {
		var counts []string
		if fail.Value > 0 {
			counts = append(counts, l.format("%.0f 项失败", "%.0f 項失敗", "%.0f failed", fail.Value))
		}
		if warn.Value > 0 {
			counts = append(counts, l.format("%.0f 项警告", "%.0f 項警告", "%.0f warned", warn.Value))
		}
		headline = append(headline, summaryPart(semicolon, strings.Join(counts, reportText(opts.Language, "、", "、", ", ")), fail.Ref, warn.Ref))
		if issues > 0 && float64(issues) == fail.Value+warn.Value {
			var device, check string
			if len(devices) == 1 {
				for name := range devices {
					device = name
				}
			}
			if len(checks) == 1 {
				for id := range checks {
					check = inspectionSummaryCheck(id, opts.Language)
				}
			}
			var where string
			switch {
			case device != "" && check != "":
				where = l.format("集中在 %s 的%s检查", "集中在 %s 的%s檢查", " on %s %s checks", device, check)
			case device != "":
				where = l.format("集中在 %s", "集中在 %s", " on %s", device)
			case check != "":
				where = l.format("集中在%s检查", "集中在%s檢查", " on %s checks", check)
			case len(devices) > 1 && !devices[""]:
				where = l.format("分布在 %d 台设备", "分布在 %d 台裝置", " across %d devices", len(devices))
			}
			headline = append(headline, summaryPart("", where, table.Refs...))
		}
		if hasPrevious && hasChanges {
			var changes []string
			if added > 0 {
				changes = append(changes, l.format("新增 %d 项", "新增 %d 項", "%d new", added))
			}
			if worse > 0 {
				changes = append(changes, l.format("恶化 %d 项", "惡化 %d 項", "%d worsened", worse))
			}
			if len(changes) == 0 && table.Total <= len(table.Rows) {
				changes = append(changes, reportText(opts.Language, "无新增问题", "無新增問題", "no new issues"))
			}
			if len(changes) > 0 {
				text := l.format("较%[1]s%[2]s", "較%[1]s%[2]s", "%[2]s since the %[1]s", word,
					strings.Join(changes, reportText(opts.Language, "、", "、", ", ")))
				headline = append(headline, summaryPart(comma, text, table.Refs...))
			}
		}
	}

	lines := addSummaryLine(nil, l, SummaryRoleHeadline, headline...)
	rate := l.format("通过率 %s", "通過率 %s", "%s passed", formatSummaryNumber(pass.Value/total*100, "%", opts.Language))
	var comparison summaryClause
	if hasPrevious && pass.Previous != nil && warn.Previous != nil && fail.Previous != nil && nodata.Previous != nil {
		oldTotal := *pass.Previous + *warn.Previous + *fail.Previous + *nodata.Previous
		if oldTotal > 0 {
			comparison = summaryPart("", l.format("（%[1]s %[2]s）", "（%[1]s %[2]s）", " (%[2]s %[1]s)",
				word, formatSummaryNumber(*pass.Previous/oldTotal*100, "%", opts.Language)))
		}
	}
	lines = addSummaryLine(lines, l, SummaryRolePoint, summaryPart("", rate, pass.Ref, warn.Ref, fail.Ref, nodata.Ref), comparison)
	if hasPrevious && recovered > 0 {
		text := l.format("较%[1]s恢复 %[2]d 项", "較%[1]s恢復 %[2]d 項", "%[2]d recovered since the %[1]s", word, recovered)
		lines = addSummaryLine(lines, l, SummaryRolePoint, summaryPart("", text, table.Refs...))
	}
	if nodata.Value > 0 {
		text := l.format("%.0f 项无数据，结论不含这些检查", "%.0f 項無資料，結論不含這些檢查", "%.0f checks without data were excluded from the conclusions", nodata.Value)
		lines = addSummaryLine(lines, l, SummaryRolePoint, summaryPart("", text, nodata.Ref))
	}
	return lines
}

func inspectionSummaryCheck(id, language string) string {
	switch id {
	case "disk":
		return reportText(language, "磁盘", "磁碟", "disk")
	case "memory":
		return reportText(language, "内存", "記憶體", "memory")
	case "load":
		return reportText(language, "负载", "負載", "load")
	case "service":
		return reportText(language, "服务状态", "服務狀態", "service")
	case "cert":
		return reportText(language, "证书", "憑證", "certificate")
	case "time":
		return reportText(language, "时间同步", "時間同步", "clock")
	default:
		return id
	}
}

type capacityRisk struct {
	current  SummaryFact
	forecast SummaryFact
	days     int
}

// capacityRisks pairs the two rankings by object and computes the first integer day that
// crosses the threshold. An unpaired object below the threshold has no forecast.
func capacityRisks(facts summaryFacts, threshold float64) (urgent capacityRisk, crossings, paired int, refs []string) {
	forecasts := map[string]SummaryFact{}
	for _, forecast := range facts["forecast"] {
		forecasts[forecast.Object] = forecast
	}
	for _, current := range facts["top"] {
		risk := capacityRisk{current: current}
		refs = appendRef(refs, current.Ref)
		if current.Value < threshold {
			forecast, ok := forecasts[current.Object]
			if !ok {
				continue
			}
			refs = appendRef(refs, forecast.Ref)
			if forecast.Value <= threshold {
				paired++
				continue
			}
			risk.days = int(math.Ceil(14 * (threshold - current.Value) / (forecast.Value - current.Value)))
			risk.forecast = forecast
		}
		paired++
		// Current facts already sort by usage and then name. Equal days keep the first one.
		if crossings == 0 || risk.days < urgent.days {
			urgent = risk
		}
		crossings++
	}
	return urgent, crossings, paired, refs
}

// capacitySummary reports the first crossing and the 14-day outlook supported by the paired data.
func capacitySummary(cur, prev summaryFacts, word string, opts SummaryOptions) []SummaryLine {
	l := summaryLanguage(opts.Language)
	threshold := opts.Thresholds["disk"].Fail
	top, ok := cur.first("top")
	if threshold == 0 || !ok {
		return nil
	}
	limit := formatSummaryNumber(threshold, "%", opts.Language)
	urgent, crossings, paired, refs := capacityRisks(cur, threshold)
	complete := paired == len(cur["top"])
	semicolon := reportText(opts.Language, "；", "；", "; ")
	var headline []summaryClause
	if crossings > 0 {
		var text string
		if urgent.days == 0 {
			text = l.format("%s 当前 %s，已超过 %s", "%s 目前 %s，已超過 %s", "%s is at %s, over %s",
				urgent.current.Object, formatSummaryNumber(urgent.current.Value, "%", opts.Language), limit)
		} else {
			text = l.format("%[1]s 预计 %[2]d 天后达到 %[3]s", "%[1]s 預計 %[2]d 天後達到 %[3]s",
				"%[1]s is projected to reach %[3]s in %[2]d %[4]s",
				urgent.current.Object, urgent.days, limit, summaryPlural(float64(urgent.days), "day", "days"))
		}
		headline = append(headline, summaryPart("", text, urgent.current.Ref, urgent.forecast.Ref))
		if complete && paired > 1 {
			switch {
			case crossings == 1:
				text = l.format("其余 %[1]d 个对象 14 天内不会达到阈值", "其餘 %[1]d 個對象 14 天內不會達到閾值",
					"the other %d %s below it for 14 days", paired-1,
					summaryPlural(float64(paired-1), "object stays", "objects stay"))
			case urgent.days == 0:
				text = l.format("其余 %d 个对象中 %d 个 14 天内将达到 %s", "其餘 %d 個對象中 %d 個 14 天內將達到 %s",
					"%[2]d of the other %[1]d reach %[3]s within 14 days", paired-1, crossings-1, limit)
			default:
				text = l.format("另有 %d 个对象 14 天内将达到 %s", "另有 %d 個對象 14 天內將達到 %s",
					"%d more reach %s within 14 days", crossings-1, limit)
			}
			headline = append(headline, summaryPart(semicolon, text, refs...))
		}
	} else if complete {
		text := l.format("%[1]d 个对象 14 天内均不会达到 %[2]s", "%[1]d 個對象 14 天內均不會達到 %[2]s",
			"%d %s below %s for 14 days", paired, summaryPlural(float64(paired), "object stays", "objects stay"), limit)
		highest := l.format("当前最高为 %s %s", "目前最高為 %s %s", "highest now is %s at %s",
			top.Object, formatSummaryNumber(top.Value, "%", opts.Language))
		headline = append(headline, summaryPart("", text, refs...), summaryPart(reportText(opts.Language, "，", "，", ", "), highest, top.Ref))
	}
	lines := addSummaryLine(nil, l, SummaryRoleHeadline, headline...)
	if complete {
		text := l.format("14 日内将越线 %[1]d 个", "14 日內將越線 %[1]d 個", "%d %s at or over the threshold within 14 days", crossings,
			summaryPlural(float64(crossings), "object", "objects"))
		var comparison summaryClause
		if len(prev["top"]) > 0 {
			_, oldCrossings, oldPaired, _ := capacityRisks(prev, threshold)
			if oldPaired == len(prev["top"]) {
				comparison = summaryPart("", l.format("（%[1]s %[2]d 个）", "（%[1]s %[2]d 個）", " (%[2]d %[1]s)", word, oldCrossings))
			}
		}
		lines = addSummaryLine(lines, l, SummaryRolePoint, summaryPart("", text, refs...), comparison)
	}
	return lines
}

// securitySummary reports observed critical and high findings, weekly fixes and scan coverage.
func securitySummary(cur summaryFacts, word string, opts SummaryOptions) []SummaryLine {
	l := summaryLanguage(opts.Language)
	critical, criticalOK := cur.first("critical")
	high, highOK := cur.first("high")
	fixed, fixedOK := cur.first("fixed")
	if !criticalOK && !highOK && !fixedOK {
		return nil
	}

	comma := reportText(opts.Language, "，", "，", ", ")
	var headline []summaryClause
	if criticalOK && critical.Value > 0 {
		text := l.format("未处理严重 %.0[1]f 项", "未處理嚴重 %.0[1]f 項", "%.0f %s",
			critical.Value, summaryPlural(critical.Value, "open critical finding", "open critical findings"))
		headline = append(headline, summaryPart("", text, critical.Ref))
	}
	if highOK {
		text := l.format("未处理高危 %.0[1]f 项", "未處理高危 %.0[1]f 項", "%.0f %s",
			high.Value, summaryPlural(high.Value, "open high finding", "open high findings"))
		if len(headline) > 0 {
			text = l.format("高危 %.0[1]f 项", "高危 %.0[1]f 項", "%.0f %s",
				high.Value, summaryPlural(high.Value, "high finding", "high findings"))
		}
		headline = append(headline, summaryPart(reportText(opts.Language, "、", "、", ", "),
			text+compareClause(high, word, opts.Language), high.Ref))
	}
	if criticalOK && critical.Value == 0 {
		text := reportText(opts.Language, "无严重项", "無嚴重項", "no critical")
		if !highOK {
			text = reportText(opts.Language, "无未处理严重项", "無未處理嚴重項", "No open critical findings")
		}
		headline = append(headline, summaryPart(comma, text, critical.Ref))
	}
	if fixedOK {
		text := l.format("本周修复 %.0f 项", "本週修復 %.0f 項", "%.0f fixed this week", fixed.Value)
		headline = append(headline, summaryPart(reportText(opts.Language, "；", "；", "; "), text, fixed.Ref))
	}
	lines := addSummaryLine(nil, l, SummaryRoleHeadline, headline...)
	if scanned, ok := cur.first("scanned"); ok {
		text := l.format("本周已扫描 %.0[1]f 台主机", "本週已掃描 %.0[1]f 台主機", "%.0f %s scanned this week",
			scanned.Value, summaryPlural(scanned.Value, "host", "hosts"))
		lines = addSummaryLine(lines, l, SummaryRolePoint, summaryPart("", text, scanned.Ref))
	}
	return lines
}

// monthlySummary uses the KPIs' own previous-period values and the observed rankings and tables.
func monthlySummary(cur summaryFacts, rows map[string]summaryRows, word string, opts SummaryOptions) []SummaryLine {
	l := summaryLanguage(opts.Language)
	var lines []SummaryLine
	if incidents, ok := cur.first("incidents"); ok {
		head := l.format("本期事件 %.0[1]f 起", "本期事件 %.0[1]f 起", "%.0f %s this period",
			incidents.Value, summaryPlural(incidents.Value, "incident", "incidents"))
		if incidents.Previous != nil {
			head += l.format("（%[1]s %.0[2]f 起）", "（%[1]s %.0[2]f 起）", " (%.0[2]f before)", word, *incidents.Previous)
		}
		headline := []summaryClause{summaryPart("", head, incidents.Ref)}
		if recover, ok := cur.first("recover_minutes"); ok {
			value := formatSummaryNumber(recover.Value, "min", opts.Language)
			text := l.format("平均恢复 %s", "平均恢復 %s", "mean recovery %s", value)
			if incidents.Value == 1 {
				text = l.format("恢复用时 %s", "恢復用時 %s", "recovery took %s", value)
			}
			if recover.Previous != nil {
				text += l.format("（%[1]s %[2]s）", "（%[1]s %[2]s）", " (%[2]s before)",
					word, formatSummaryNumber(*recover.Previous, "min", opts.Language))
			}
			headline = append(headline, summaryPart(reportText(opts.Language, "，", "，", ", "), text, recover.Ref))
		}
		var rulesClause string
		var ruleRefs []string
		rules := cur["rules"]
		if len(rules) == 1 {
			rulesClause = l.format("告警集中在规则 %[1]s（%.0[2]f 次）", "告警集中在規則 %[1]s（%.0[2]f 次）", "alerts concentrate on rule %s (%.0f %s)",
				rules[0].Object, rules[0].Value, summaryPlural(rules[0].Value, "trigger", "triggers"))
			ruleRefs = appendRef(ruleRefs, rules[0].Ref)
		} else if len(rules) > 1 {
			var total, top float64
			for _, rule := range rules {
				total += rule.Value
				ruleRefs = appendRef(ruleRefs, rule.Ref)
			}
			for i, rule := range rules[:min(3, len(rules))] {
				top += rule.Value
				if total > 0 && top >= total/2 {
					rulesClause = l.format("重复告警集中在 %[1]d 条规则", "重複告警集中在 %[1]d 條規則", "repeated alerts concentrate on %d %s",
						i+1, summaryPlural(float64(i+1), "rule", "rules"))
					break
				}
			}
		}
		headline = append(headline, summaryPart(reportText(opts.Language, "；", "；", "; "), rulesClause, ruleRefs...))
		lines = addSummaryLine(lines, l, SummaryRoleHeadline, headline...)
	}

	if service, ok := cur.first("services"); ok {
		text := l.format("问题最集中的服务：%[1]s（%.0[2]f 起）", "問題最集中的服務：%[1]s（%.0[2]f 起）", "Most affected service: %s (%.0f %s)",
			service.Object, service.Value, summaryPlural(service.Value, "incident", "incidents"))
		lines = addSummaryLine(lines, l, SummaryRolePoint, summaryPart("", text, service.Ref))
	}
	if major, ok := rows["major"]; ok {
		text := reportText(opts.Language, "无 P1/P2 事件", "無 P1/P2 事件", "No P1/P2 incidents")
		if major.Total > 0 {
			text = l.format("P1/P2 事件 %[1]d 起", "P1/P2 事件 %[1]d 起", "%d P1/P2 %s",
				major.Total, summaryPlural(float64(major.Total), "incident", "incidents"))
		}
		lines = addSummaryLine(lines, l, SummaryRolePoint, summaryPart("", text, major.Refs...))
	}
	if actions, ok := rows["actions"]; ok && actions.Total > 0 && len(actions.Rows) > 0 {
		open := 0
		for _, row := range actions.Rows {
			if str(row["status"]) == "open" {
				open++
			}
		}
		var text string
		switch {
		case open == len(actions.Rows) && actions.Total > open:
			text = l.format("至少 %[1]d 项改进措施未完成", "至少 %[1]d 項改進措施未完成", "At least %d %s open",
				open, summaryPlural(float64(open), "action item remains", "action items remain"))
		case open > 0:
			text = l.format("改进措施 %[1]d 项未完成", "改進措施 %[1]d 項未完成", "%d %s open",
				open, summaryPlural(float64(open), "action item remains", "action items remain"))
		default:
			text = reportText(opts.Language, "改进措施已全部完成", "改進措施已全部完成", "All action items completed")
		}
		lines = addSummaryLine(lines, l, SummaryRolePoint, summaryPart("", text, actions.Refs...))
	}
	return lines
}
