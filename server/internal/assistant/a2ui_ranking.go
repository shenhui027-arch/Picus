package assistant

import (
	"fmt"
	"math"
	"reflect"
	"regexp"
	"strconv"
	"strings"
)

// A section can also contain unrelated tables. Only join an unambiguous
// service/error-rate table to its sibling ranking, never across sections.
type serviceRanking struct {
	bar, table                 map[string]any
	service, metric, rank, top int
	charts                     []string
}

var rankingTitle = regexp.MustCompile(`(?i)\btop\s*\d*|排行|排名|前\s*\d+`)
var rankingCaption = regexp.MustCompile(`(?i)服务|服務|明细|明細|详情|詳情|service|detail`)
var rankingCount = regexp.MustCompile(`(?i)(?:\btopk?\s*\(?|前|排名|排行)\s*([0-9]+)`)
var errorRateTitle = regexp.MustCompile(`(?i)错误率|錯誤率|失败率|失敗率|error[ _-]*rate`)
var rankOnly = regexp.MustCompile(`(?i)^(?:服务|服務|services?)?\s*(?:排行(?:榜)?|排名|前|top)\s*[0-9]*$`)

type rankingSection struct {
	title   string
	members []map[string]any
}

// Only static layout containers are transparent. A nested section, tab,
// modal or repeated template owns its own content, never a sibling's table.
func rankingSections(components []map[string]any) map[string]*rankingSection {
	byID := make(map[string]map[string]any, len(components))
	for _, c := range components {
		id, _ := c["id"].(string)
		byID[id] = c
	}
	sections := map[string]*rankingSection{}
	for _, section := range components {
		if section["component"] != "Section" {
			continue
		}
		scope := &rankingSection{}
		scope.title, _ = section["title"].(string)
		children, _ := section["children"].([]any)
		pending := append([]any(nil), children...)
		seen := map[string]bool{} // Historical records may predate tree validation.
		for len(pending) > 0 {
			id, _ := pending[0].(string)
			pending = pending[1:]
			if id == "" || seen[id] {
				continue
			}
			seen[id] = true
			c := byID[id]
			switch c["component"] {
			case "Grid", "Column", "Row":
				kids, _ := c["children"].([]any)
				pending = append(pending, kids...)
			case "Card":
				pending = append(pending, c["child"])
			case "BarList", "Table", "Chart":
				scope.members = append(scope.members, c)
				if c["component"] == "BarList" {
					sections[id] = scope
				}
			}
		}
	}
	return sections
}

func serviceRankings(components []map[string]any) []serviceRanking {
	sections := rankingSections(components)
	var result []serviceRanking
	for _, bar := range components {
		if bar["component"] != "BarList" {
			continue
		}
		id, _ := bar["id"].(string)
		section := sections[id]
		if section == nil {
			section = &rankingSection{}
		}
		var tables, bars int
		r := serviceRanking{bar: bar, service: -1, metric: -1, rank: -1}
		for _, c := range section.members {
			switch c["component"] {
			case "BarList":
				bars++
			case "Chart":
				title, _ := c["title"].(string)
				if c["kind"] == "bar" && errorRateTitle.MatchString(title) {
					chart, _ := c["id"].(string)
					r.charts = append(r.charts, chart)
				}
			case "Table":
				service, metric, rank := rankingColumns(c)
				if service >= 0 && metric >= 0 {
					tables++
					r.table, r.service, r.metric, r.rank = c, service, metric, rank
				}
			}
		}
		title, _ := bar["title"].(string)
		// A section heading can complete a partial title, but cannot turn
		// an explicitly different metric into a service error ranking.
		title = strings.TrimSpace(title)
		if bars == 1 && (title == "" || errorRateTitle.MatchString(title) || rankOnly.MatchString(title)) {
			title += " " + section.title
		}
		if bars != 1 || tables != 1 {
			r.table, r.service, r.metric, r.rank = nil, -1, -1, -1
			r.charts = nil
		}
		query, _ := bar["query"].(string)
		query = strings.ToLower(query)
		unit, _ := bar["unit"].(string)
		queryRank := strings.TrimSpace(unit) == "%" && strings.Contains(query, "topk") &&
			strings.Contains(query, "traces_spanmetrics_calls_total") && strings.Contains(query, "error")
		named := strings.Contains(title, "服务") || strings.Contains(title, "服務") || strings.Contains(strings.ToLower(title), "service")
		if queryRank || (r.table != nil || named) && errorRateTitle.MatchString(title) && rankingTitle.MatchString(title) {
			items, _ := bar["items"].([]any)
			r.top = len(items)
			if r.top == 0 {
				r.top = 8
			}
			if limit, ok := bar["limit"].(float64); ok {
				r.top = int(limit)
			}
			if m := rankingCount.FindStringSubmatch(title + " " + query); m != nil {
				r.top, _ = strconv.Atoi(m[1])
			}
			result = append(result, r)
		}
	}
	return result
}

func rankingColumns(c map[string]any) (service, metric, rank int) {
	caption, _ := c["caption"].(string)
	if caption == "" {
		caption, _ = c["title"].(string)
	}
	if strings.TrimSpace(caption) != "" && !rankingCaption.MatchString(caption) && !errorRateTitle.MatchString(caption) {
		return -1, -1, -1
	}
	service, metric, rank = -1, -1, -1
	cols, _ := c["columns"].([]any)
	for i, col := range cols {
		name, _ := col.(string)
		switch strings.ToLower(strings.TrimRight(strings.TrimSpace(name), " ()（）%％")) {
		case "服务", "服务名", "服务名称", "服務", "服務名", "服務名稱", "service", "service name", "service_name":
			service = i
		case "错误率", "失败率", "錯誤率", "失敗率", "error rate", "error_rate", "error-rate", "errorrate":
			metric = i
		case "排名", "名次", "rank", "#":
			rank = i
		}
	}
	return service, metric, rank
}

// Equality of rounded percentages does not establish identity. When a view
// is bound, the details and any bound comparisons must use the same rows,
// metric, time window and evidence reference. Keep legacy inline pairs intact.
func (r serviceRanking) sameSource(b uiBindings, saved map[string]uiServiceRanking) bool {
	id, _ := r.bar["id"].(string)
	bar, bound := b.Bindings[id]
	if table, ok := r.table["id"].(string); ok {
		detail, found := b.Bindings[table]
		if bound != found || !reflect.DeepEqual(bar, detail) {
			return false
		}
	}
	for _, chart := range r.charts {
		if other, found := b.Bindings[chart]; found && !reflect.DeepEqual(bar, other) {
			return false
		}
	}
	// A replay can carry an older ranking snapshot alongside the full frozen
	// dataset. Do not overwrite freshly projected rows with a different window.
	if snap, ok := saved[id]; ok && bar.Origin != "" {
		if snap.Ref != bar.Ref || snap.End != bar.End || snap.End-int64(snap.Seconds) != bar.Start ||
			snap.TableID != "" && snap.TableID != r.table["id"] || !snap.matches(r) {
			return false
		}
	}
	return true
}

// The conversation and its report use the same visible, sorted rows. Missing
// query evidence is handled separately, never recovered with a live read.
func rankingConflicts(groups []serviceRanking, p uiPresentation) []string {
	var conflicts []string
	for _, r := range groups {
		if r.table == nil {
			continue
		}
		id, _ := r.bar["id"].(string)
		var snap uiSnapshot
		if q, _ := r.bar["query"].(string); q != "" {
			snap = p.Snapshots[id]
			if snap.Query != strings.TrimSpace(q) || len(snap.Items) == 0 {
				continue
			}
		}
		data := frozenChart(r.bar, snap, "")
		items, _ := data["categories"].([]figureValue)
		if !r.sameSource(p.uiBindings, p.Rankings) || !r.matches(items) {
			tableID, _ := r.table["id"].(string)
			conflicts = append(conflicts, tableID)
		}
	}
	return conflicts
}

// Compare the displayed ranking after BarList sorting and truncation.
func (r serviceRanking) matches(items []figureValue) bool {
	rows, _ := r.table["rows"].([]any)
	if len(items) == 0 || len(items) != len(rows) {
		return false
	}
	cols, _ := r.table["columns"].([]any)
	allowFraction := !strings.ContainsAny(fmt.Sprint(cols[r.metric]), "%％")
	for pos, raw := range rows {
		row, _ := raw.([]any)
		if len(row) <= max(r.service, r.metric, r.rank) {
			return false
		}
		label, _ := row[r.service].(string)
		label = strings.TrimSpace(label)
		if label != strings.TrimSpace(items[pos].Label) || !rankingNumberMatches(row[r.metric], items[pos].Value, allowFraction) {
			return false
		}
		if r.rank >= 0 && strings.TrimSpace(fmt.Sprint(row[r.rank])) != strconv.Itoa(pos+1) {
			return false
		}
	}
	return true
}

func rankingNumberMatches(cell any, percent float64, allowFraction bool) bool {
	text := strings.TrimSpace(fmt.Sprint(cell))
	number := strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(text, "%"), "％"))
	value, err := strconv.ParseFloat(number, 64)
	if err != nil {
		return false
	}
	tolerance := 1e-9
	if _, formatted := cell.(string); formatted && !strings.ContainsAny(number, "eE") {
		_, decimals, _ := strings.Cut(number, ".")
		tolerance += .5 * math.Pow10(-len(decimals))
	}
	return math.Abs(value-percent) <= tolerance || allowFraction && number == text && value >= 0 && value <= 1 && math.Abs(value*100-percent) <= 1e-9
}
