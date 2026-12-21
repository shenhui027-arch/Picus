package pages

import (
	"cmp"
	"maps"
	"math"
	"slices"
	"strconv"
)

type histogramRow struct {
	bound float64
	label string
	row   map[string]any
}

// Histogram cells retain cumulative bucket observations. A multi-object result needs
// an explicit query regrouping it by le before it can populate this fixed heatmap.
func histogramRows(data map[string]any) []histogramRow {
	var rows []histogramRow
	seen := map[float64]bool{}
	var group map[string]string
	for _, entry := range list(data["series"]) {
		row := record(entry)
		labels := labelsOf(row)
		label := labels["le"]
		bound, err := strconv.ParseFloat(label, 64)
		delete(labels, "le")
		if err != nil || math.IsNaN(bound) || seen[bound] || group != nil && !maps.Equal(group, labels) {
			return nil
		}
		seen[bound], group = true, labels
		rows = append(rows, histogramRow{bound, label, row})
	}
	slices.SortFunc(rows, func(a, b histogramRow) int { return cmp.Compare(a.bound, b.bound) })
	return rows
}

func histogramCells(data map[string]any) ([]map[string]any, bool) {
	rows := histogramRows(data)
	if len(rows) < 2 {
		return nil, false
	}
	var times []float64
	seen := map[float64]bool{}
	values := make([]map[float64]float64, len(rows))
	for i, row := range rows {
		values[i] = map[float64]float64{}
		for _, sample := range samplesOf(list(row.row["samples"])) {
			if sample.value == nil {
				continue
			}
			values[i][sample.at] = *sample.value
			if !seen[sample.at] {
				times = append(times, sample.at)
				seen[sample.at] = true
			}
		}
	}
	slices.Sort(times)
	xCount, yCount := min(12, len(times)), min(10, len(rows))
	var points []map[string]any
	for x := range xCount {
		at := times[x*(len(times)-1)/max(1, xCount-1)]
		for y := range yCount {
			i := y * (len(rows) - 1) / (yCount - 1)
			if value, ok := values[i][at]; ok {
				points = append(points, map[string]any{"x": at, "y": "≤ " + rows[i].label, "value": value})
			}
		}
	}
	return points, xCount < len(times) || yCount < len(rows) || count(data["omitted_series"]) > 0
}

func chartPoints(b Block, data map[string]any) ([]map[string]any, bool) {
	points := []map[string]any{}
	raw := list(data["points"])
	xKeys, yKeys := map[string]bool{}, map[string]bool{}
	cells := map[[2]string]bool{}
	groups := map[string]int{}
	for _, item := range raw {
		row := record(item)
		if itemID(row["x"]) == "" || itemID(row["y"]) == "" {
			continue
		}
		if b.Kind == "heatmap" {
			x, y := itemID(row["x"]), itemID(row["y"])
			key := [2]string{x, y}
			if _, ok := numberValue(row["value"]); !ok || cells[key] || (!xKeys[x] && len(xKeys) >= 24) || (!yKeys[y] && len(yKeys) >= 24) {
				continue
			}
			xKeys[x], yKeys[y], cells[key] = true, true, true
		} else {
			group := str(row["series"])
			total, exists := groups[group]
			if !exists && len(groups) >= 3 || total >= min(120, cmp.Or(b.Limit, 120)) {
				continue
			}
			if _, ok := numberValue(row["x"]); !ok {
				continue
			}
			if _, ok := numberValue(row["y"]); !ok {
				continue
			}
			groups[group] = total + 1
		}
		points = append(points, choose(row, "x", "y", "value", "series", "label"))
	}
	return points, len(points) < len(raw)
}

func chartLinks(b Block, data map[string]any) ([]map[string]any, []string, bool) {
	links, nodes := []map[string]any{}, []string{}
	raw := list(data["links"])
	has := map[string]bool{}
	adj := map[string][]string{}
	wouldCycle := func(from, to string) bool {
		stack, seen := []string{to}, map[string]bool{to: true}
		for i := 0; i < len(stack); i++ {
			if stack[i] == from {
				return true
			}
			for _, next := range adj[stack[i]] {
				if !seen[next] {
					stack = append(stack, next)
					seen[next] = true
				}
			}
		}
		return false
	}
	for _, item := range raw {
		if len(links) == min(40, cmp.Or(b.Limit, 40)) {
			break
		}
		row := record(item)
		from, to, value := str(row["from"]), str(row["to"]), count(row["value"])
		if from == "" || to == "" || value <= 0 || len(nodes)+boolInt(!has[from])+boolInt(!has[to]) > 20 || wouldCycle(from, to) {
			continue
		}
		for _, node := range []string{from, to} {
			if !has[node] {
				nodes, has[node] = append(nodes, node), true
			}
		}
		links = append(links, map[string]any{"from": from, "to": to, "value": value})
		adj[from] = append(adj[from], to)
	}
	return links, nodes, len(links) < len(raw)
}
