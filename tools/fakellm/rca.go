package main

import (
	"encoding/json"
	"fmt"
	"strings"
)

type rcaBrief struct {
	Verdict string `json:"verdict"`
	Window  struct {
		Start string `json:"start"`
		End   string `json:"end"`
	} `json:"window"`
	Candidates []rcaCandidate `json:"candidates"`
	BlindSpots []string       `json:"blind_spots"`
}

type rcaCandidate struct {
	ID     string `json:"id"`
	Object string `json:"object"`
	Change struct {
		Kind   string `json:"kind"`
		What   string `json:"what"`
		Detail string `json:"detail"`
	} `json:"change"`
	FirstFailure *struct {
		Service   string `json:"service"`
		Operation string `json:"operation"`
		Peer      string `json:"peer"`
	} `json:"first_failure"`
	Supports []struct {
		TraceIDs    []string `json:"trace_ids"`
		TemplateIDs []string `json:"template_ids"`
		SampleRefs  []string `json:"sample_refs"`
	} `json:"supports"`
	Against []string `json:"against"`
}

func parseRCACandidates(content string) (rcaBrief, bool) {
	var brief rcaBrief
	v, ok := parseJSON(content)
	if !ok {
		return brief, false
	}
	raw, _ := json.Marshal(v)
	err := json.Unmarshal(raw, &brief)
	return brief, err == nil && (brief.Verdict == "candidates" || brief.Verdict == "no_anomaly" || brief.Verdict == "insufficient_baseline")
}

func successfulRCACandidates(results []result) (rcaBrief, bool) {
	for _, r := range results {
		if r.Name == toolRCACandidates && r.ok() {
			if brief, ok := parseRCACandidates(r.Content); ok {
				return brief, true
			}
		}
	}
	return rcaBrief{}, false
}

// cause words the candidate as a root cause in l: its object, the change seen and the first
// failing call. The values themselves are quoted as the tool gave them.
func (c rcaCandidate) cause(l lang) string {
	parts := []string{c.Object}
	var change []string
	kind := c.Change.Kind
	if kind == "unknown" { // the candidate says no change of state was seen: not a cause to quote
		kind = ""
	}
	for _, s := range []string{kind, c.Change.What, c.Change.Detail} {
		if s != "" {
			change = append(change, s)
		}
	}
	if len(change) > 0 {
		parts = append(parts, l.f("change")+strings.Join(change, l.comma()))
	}
	if f := c.FirstFailure; f != nil {
		location := strings.TrimSpace(f.Service + " " + f.Operation)
		if f.Peer != "" {
			location += " → " + f.Peer
		}
		parts = append(parts, l.f("firstFailure")+location)
	}
	return strings.Join(parts, l.sep()) + l.stop()
}

// refutation says, in l, which further results were checked against the top candidate.
func refutation(results []result, l lang) string {
	var checks []string
	for _, r := range results {
		switch r.Name {
		case toolTraceSummary, "get_trace", toolLogSamples:
			if r.Ref != "" {
				state := l.f("viewed")
				if !r.ok() {
					state = l.f("callFailed")
				}
				name := label(r.Name)
				if l == langEn {
					name = r.Name
				}
				checks = append(checks, l.f("check", name, r.Ref, state))
			}
		}
	}
	if len(checks) == 0 {
		return l.f("noRefutation")
	}
	return l.f("refuted", l.list(checks))
}

func serviceAnomaliesFinding(content string) string {
	v, ok := parseJSON(content)
	if !ok {
		return ""
	}
	root, _ := v.(map[string]any)
	services, ok := root["services"].([]any)
	if !ok {
		return ""
	}
	text := fmt.Sprintf("返回 %d 个服务的指标状态", len(services))
	if len(services) == 0 {
		return text
	}
	first, _ := services[0].(map[string]any)
	service, _ := first["service"].(string)
	text += "；第一项：" + service + "，" + renderScalars(first)
	metrics, _ := first["metrics"].([]any)
	if len(metrics) > 0 {
		metric, _ := metrics[0].(map[string]any)
		name, _ := metric["metric"].(string)
		text += "；首个指标 " + name + "：" + renderScalars(metric)
		start, _ := metric["onset_start"].(string)
		end, _ := metric["onset_end"].(string)
		if start != "" && end != "" {
			text += "，异常起点区间 " + start + " 至 " + end
		}
	}
	return truncate(text, 499)
}

func traceSummaryFinding(content string) string {
	v, ok := parseJSON(content)
	if !ok {
		return ""
	}
	root, _ := v.(map[string]any)
	locations, hasLocations := root["locations"].([]any)
	slows, hasSlows := root["slow"].([]any)
	if !hasLocations && !hasSlows {
		return ""
	}
	text := fmt.Sprintf("本次抽样返回 %d 处终止错误、%d 处慢调用位置", len(locations), len(slows))
	if len(locations) > 0 {
		first, _ := locations[0].(map[string]any)
		text += "；首个终止错误：" + renderScalars(first)
	} else if len(slows) > 0 {
		first, _ := slows[0].(map[string]any)
		text += "；首个慢调用位置：" + renderScalars(first)
	}
	missing, _ := root["missing"].([]any)
	incomplete, _ := root["incomplete"].([]any)
	text += fmt.Sprintf("；缺失项 %d 项，未完成项 %d 项", len(missing), len(incomplete))
	return truncate(text, 499)
}
