package assistant

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
)

// A section can also contain unrelated tables. Only join an unambiguous
// service/error-rate table to its sibling ranking, never across sections.
type serviceRanking struct {
	bar, table                 map[string]any
	service, metric, rank, top int
}

var rankingTitle = regexp.MustCompile(`(?i)\btop\s*\d*|排行|排名|前\s*\d+`)
var rankingCaption = regexp.MustCompile(`(?i)服务|服務|明细|明細|详情|詳情|service|detail`)
var rankingCount = regexp.MustCompile(`(?i)(?:\btopk?\s*\(?|前|排名|排行)\s*([0-9]+)`)
var errorRateTitle = regexp.MustCompile(`(?i)错误率|錯誤率|失败率|失敗率|error[ _-]*rate`)

func serviceRankings(components []map[string]any) []serviceRanking {
	byID := make(map[string]map[string]any, len(components))
	parents := map[string]map[string]any{}
	for _, c := range components {
		id, _ := c["id"].(string)
		byID[id] = c
		if c["component"] == "Section" {
			children, _ := c["children"].([]any)
			for _, child := range children {
				key, _ := child.(string)
				parents[key] = c
			}
		}
	}
	var result []serviceRanking
	for _, bar := range components {
		if bar["component"] != "BarList" {
			continue
		}
		id, _ := bar["id"].(string)
		section := parents[id]
		children, _ := section["children"].([]any)
		var tables, bars int
		r := serviceRanking{bar: bar, service: -1, metric: -1, rank: -1}
		for _, child := range children {
			key, _ := child.(string)
			c := byID[key]
			switch c["component"] {
			case "BarList":
				bars++
			case "Table":
				service, metric, rank := rankingColumns(c)
				if service >= 0 && metric >= 0 {
					tables++
					r.table, r.service, r.metric, r.rank = c, service, metric, rank
				}
			}
		}
		title, _ := bar["title"].(string)
		if bars == 1 {
			heading, _ := section["title"].(string)
			title += " " + heading
		}
		if bars != 1 || tables != 1 {
			r.table, r.service, r.metric, r.rank = nil, -1, -1, -1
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
		if !r.matches(items) {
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
