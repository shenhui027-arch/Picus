package rca

import (
	"fmt"
	"sort"
	"strings"
)

func rankBlindSpots(objects []ObjectSignals, alert string, edges []CallEdge) []string {
	groups := map[string][]string{}
	distances := map[string]int{}
	if alert != "" {
		distances[alert] = 0
		queue := []string{alert}
		for len(queue) > 0 {
			name := queue[0]
			queue = queue[1:]
			for _, edge := range edges {
				if _, seen := distances[edge.Server]; edge.Client == name && !seen {
					distances[edge.Server] = distances[name] + 1
					queue = append(queue, edge.Server)
				}
			}
		}
	}
	hosts, knownHosts := 0, 0
	for _, object := range objects {
		if object.Kind == KindHost {
			hosts++
			for _, metric := range object.Onsets {
				if metric.Onset.Status == StatusNormal || metric.Onset.Status == StatusAnomalous {
					knownHosts++
					break
				}
			}
		}
		if distance, ok := distances[object.Name]; ok {
			for _, host := range object.Hosts {
				if previous, seen := distances[host]; !seen || distance+1 < previous {
					distances[host] = distance + 1
				}
			}
		}
	}
	for _, object := range objects {
		if object.Kind == KindHost && knownHosts == 0 {
			continue
		}
		missing := map[string]bool{}
		for _, what := range object.Missing {
			if what == "metrics" || what == "traces" || what == "logs" {
				missing[what] = true
			}
		}
		if object.Kind == KindDatastore {
			// Datastores expose client-side aggregates, not their own spans or application logs.
			delete(missing, "traces")
			delete(missing, "logs")
		} else {
			missing["metrics"] = missing["metrics"] || object.Onsets == nil
			if object.Kind == KindService {
				missing["traces"] = missing["traces"] || object.Errors == nil && object.Slows == nil
				missing["logs"] = missing["logs"] || object.Templates == nil
			}
		}
		for _, metric := range object.Onsets {
			if metric.Onset.Status == StatusMissing || metric.Onset.Status == StatusInsufficient {
				missing["metrics"] = true
			}
		}
		for what, absent := range missing {
			if absent {
				groups[what] = append(groups[what], object.Name)
			}
		}
	}
	var missing []string
	if hosts > 0 && knownHosts == 0 {
		missing = append(missing, "主机资源指标整体缺失，主机资源强度未知")
	}
	for _, category := range []struct{ key, title string }{{"metrics", "指标"}, {"traces", "调用链"}, {"logs", "日志"}} {
		if len(groups[category.key]) > 0 {
			sort.Slice(groups[category.key], func(i, j int) bool {
				a, aKnown := distances[groups[category.key][i]]
				b, bKnown := distances[groups[category.key][j]]
				if aKnown != bKnown {
					return aKnown
				}
				if a != b {
					return a < b
				}
				return groups[category.key][i] < groups[category.key][j]
			})
			missing = append(missing, category.title+"数据缺失或不足："+rankBriefNames(groups[category.key])+"，该类信号未知")
		}
	}
	return missing
}

func rankBriefNames(names []string) string {
	names = rankUnique(names)
	length := 0
	for i, name := range names {
		length += len([]rune(name)) + 1
		if i > 0 && length > rankBlindSpotRunes {
			return strings.Join(names[:i], "、") + fmt.Sprintf("等 %d 个对象", len(names))
		}
	}
	return strings.Join(names, "、")
}

func rankUnique(values []string) []string {
	seen := map[string]bool{}
	var unique []string
	for _, value := range values {
		if value != "" && !seen[value] {
			seen[value] = true
			unique = append(unique, value)
		}
	}
	return unique
}
