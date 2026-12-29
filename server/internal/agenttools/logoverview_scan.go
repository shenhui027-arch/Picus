package agenttools

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"
	"time"

	"picus/internal/agent"
)

func (t *toolset) addUnmergedLogs(out *logOverviewOutput, resp *logRouteOverview) error {
	for _, item := range resp.Unmerged {
		entry := logUnmerged{
			Service: item.Service, Level: item.Level, Lines: item.Count, BaselineLines: item.BaselineCount,
			LogQL: item.Query, Sample: clip(singleLine(item.Sample.Line), 240),
			Note:      "这个服务这一级别的日志几乎每行都不一样，没有归并成模板，只有行数",
			rawSample: singleLine(item.Sample.Line),
		}
		for _, sample := range item.Singles {
			ns, err := strconv.ParseInt(sample.NS, 10, 64)
			if err != nil {
				return fmt.Errorf("日志单次原文的时间无效：%w", err)
			}
			line := singleLine(sample.Line)
			entry.Singles = append(entry.Singles, logOverviewSingle{
				Time: t.formatTime(time.Unix(0, ns)), Line: clip(line, 240), rawLine: line,
			})
		}
		if len(entry.Singles) > 0 {
			entry.Note = "这个服务这一级别的日志几乎每行都不一样，没有归并成模板，只有行数；singles 是故障窗里只出现过一次、基线里没有的原文（最多 5 条，像报错的优先），只出现一次的严重日志可能就是原因。"
		}
		out.Unmerged = append(out.Unmerged, entry)
	}
	return nil
}

func (t *toolset) addLogScan(out *logOverviewOutput, resp *logRouteOverview, unread int) error {
	out.Scan.LokiQueries, out.Scan.LinesRead = resp.Scan.Queries, resp.Scan.LinesRead
	out.Scan.WarnPlus, out.Scan.OtherLevels = "complete", "exact"
	out.Scan.BaselineWarnPlus, out.Scan.BaselineOtherLevels = "complete", "exact"
	out.Scan.LimitsHit = resp.Scan.LimitsHit
	var peeledPartial, hasPeeledTails bool
	peeledComplete := len(resp.Scan.Peeled) > 0
	for _, item := range resp.Scan.Peeled {
		peeled := logPeeled{
			Window: item.Window, Service: item.Service, Anchor: item.Anchor, Lines: item.Lines,
			Unshaped: item.Unshaped, rawTailLogQL: item.TailQuery,
		}
		peeledComplete = peeledComplete && item.Content == "complete"
		if item.Content == "partial" {
			peeledPartial = true
			peeled.Content, peeled.LogQL = item.Content, item.Query
		}
		isFault := item.Window == "fault"
		if item.TailLines > int64(len(item.Tails)) {
			peeled.TailLines, peeled.TailLogQL = int(item.TailLines), item.TailQuery
			if isFault {
				out.tailsUnshown += peeled.TailLines - len(item.Tails)
			}
		}
		for _, sample := range item.Tails {
			ns, err := strconv.ParseInt(sample.NS, 10, 64)
			if err != nil {
				return fmt.Errorf("剥离桶尾部原文的时间无效：%w", err)
			}
			line := singleLine(sample.Line)
			prefix := t.formatTime(time.Unix(0, ns)) + " "
			switch {
			case sample.Baseline == nil:
				prefix += logTailBaselineUnknown
				if isFault {
					out.tailsUnknown++
				}
			case *sample.Baseline == 0:
				prefix += logTailBaselineUnseen
				if isFault {
					out.tailsUnseen++
				}
			}
			peeled.rawTails = append(peeled.rawTails, prefix+line)
			if runes := []rune(line); len(runes) > 400 {
				line = string(runes[:80]) + " … " + string(runes[len(runes)-300:])
			}
			peeled.Tails = append(peeled.Tails, prefix+line)
		}
		hasPeeledTails = hasPeeledTails || len(peeled.Tails) > 0
		out.Scan.Peeled = append(out.Scan.Peeled, peeled)
	}
	out.describeScanLimits(resp, unread)
	switch {
	case peeledPartial:
		out.BlindSpots = append(out.BlindSpots, "刷屏模板的内容没有读全：scan.peeled 里 content 为 partial 的，含同一短语但和已采样模板结构不同的行（unshaped）只抽样或没有读，可用它的 logql 经 query_logql 补查。")
	case peeledComplete:
		out.BlindSpots = append(out.BlindSpots, "刷屏的模板是先在它所在的服务里用行过滤排除、再由 Loki 单独计数的（见 scan.peeled）；含同一短语但结构不同的行已另外逐行读出。")
	case len(resp.Scan.Peeled) > 0:
		out.BlindSpots = append(out.BlindSpots, "刷屏的模板是先在它所在的服务里用行过滤排除、再由 Loki 单独计数的（见 scan.peeled）；同一个服务里含有同一短语的其他日志也会被一起排除，可以用 query_logql 按该短语查。")
	}
	if hasPeeledTails {
		out.BlindSpots = append(out.BlindSpots, peeledTailsBlindSpot)
	}
	if out.tailsUnknown > 0 {
		out.BlindSpots = append(out.BlindSpots, "部分刷屏尾部的基线计数没有完成（标「基线未知」），不能判断是否新出现，可用 scan.peeled 的服务和 anchor 在基线时段补查。")
	}
	return nil
}

func (out *logOverviewOutput) describeScanLimits(resp *logRouteOverview, unread int) {
	out.Scan.FailedQueries = len(resp.Scan.Failed)
	out.BlindSpots = append(out.BlindSpots, "只看了日志；指标、调用链、变更记录没有包含在这份概览里。")
	// "flood_estimated": the flooding templates are estimated from a sample, every other line was read.
	if resp.Scan.OtherSampled {
		out.Scan.OtherLevels = "sampled_estimate"
		if resp.Scan.OtherRareComplete {
			out.Scan.OtherLevels = "flood_estimated"
		}
	}
	if resp.Scan.BaselineOtherSampled {
		out.Scan.BaselineOtherLevels = "sampled_estimate"
		if resp.Scan.BaselineOtherRareComplete {
			out.Scan.BaselineOtherLevels = "flood_estimated"
		}
	}
	if !resp.Scan.SevereComplete {
		out.Scan.WarnPlus = "incomplete"
		var reasons []string
		for _, limit := range resp.Scan.LimitsHit {
			switch limit {
			case "queries":
				reasons = append(reasons, "查询次数到上限")
			case "lines":
				reasons = append(reasons, "读取行数到上限")
			case "timeout":
				reasons = append(reasons, "超时")
			default:
				reasons = append(reasons, limit)
			}
		}
		if len(resp.Scan.Failed) > 0 {
			reasons = append(reasons, fmt.Sprintf("有 %d 次 %s 查询失败", len(resp.Scan.Failed), cmp.Or(resp.SourceKind, "Loki")))
		}
		if len(reasons) == 0 {
			reasons = append(reasons, "路由未提供原因")
		}
		out.BlindSpots = append(out.BlindSpots, "warn 及以上的日志没有读全（"+strings.Join(reasons, "、")+"），可能有模板没有列出。")
	}
	if unread > 0 {
		out.BlindSpots = append(out.BlindSpots, "故障窗没有读全：标成 unread 的模板只说明故障窗里没读到，不能说明它已经消失，count 的 0 不是确定值。")
	}
	if !resp.Scan.BaselineSevereComplete {
		out.Scan.BaselineWarnPlus = "incomplete"
		out.BlindSpots = append(out.BlindSpots, "基线里 warn 及以上的日志没有读全，所以「新出现」的判断不可靠：标成 unseen 的模板只能说明基线里没读到，不能说明它以前没有。")
	}
	faultRareMissed := resp.Scan.OtherSampled && !resp.Scan.OtherRareComplete
	baselineRareMissed := resp.Scan.BaselineOtherSampled && !resp.Scan.BaselineOtherRareComplete
	switch {
	case faultRareMissed:
		followUp := "可用 query_logql 缩小时间窗并按标签补查。"
		if resp.SupportsLineFilters() {
			followUp = "要确认就用 query_logql 按关键字精确查。"
		}
		out.BlindSpots = append(out.BlindSpots, "故障窗里 info 及以下级别只抽样，少见的行可能没有采到：概览里没有某行不能说明故障窗里没有它，"+followUp)
	case baselineRareMissed:
		out.BlindSpots = append(out.BlindSpots, "基线里 info 及以下级别只抽样，行数少的模板可能没有采到；这类模板标成 unseen 而不是 new。")
	case resp.Scan.OtherSampled || resp.Scan.BaselineOtherSampled:
		out.BlindSpots = append(out.BlindSpots, "info 及以下级别的刷屏模板是抽样估算，其余的行已全部读取，只出现一次的行也在概览里。")
	}
}

// Targets come from the full route response, including templates trimmed from the tool output.
func (out *logOverviewOutput) evidenceTargets(resp *logRouteOverview, service string) []agent.Target {
	lines := resp.Lines.Fault.Severe + resp.Lines.Fault.Other
	var targets []agent.Target
	if lines > 0 && !out.ScopeUnverified {
		for _, item := range resp.Templates {
			if item.Count > 0 {
				targets = appendTarget(targets, out.serviceLabels(item.Service, service))
			}
		}
		for _, item := range resp.Unmerged {
			if item.Count > 0 {
				targets = appendTarget(targets, out.serviceLabels(item.Service, service))
			}
		}
		if len(targets) == 0 {
			switch out.Scope.How {
			case "services", "service_dependencies":
				for _, name := range out.Scope.Services {
					targets = appendTarget(targets, out.serviceLabels(name, service))
				}
			case "selector":
				targets = logSelectorTargets(out.Scope.Selector)
				if out.Scoped != nil {
					for i := range targets {
						targets[i].Labels["deployment_environment"] = out.Scoped.Environment
					}
				}
			}
		}
	}
	return targets
}

func logUnmergedHasSignal(streams []logUnmerged) bool {
	for _, item := range streams {
		if len(item.Singles) > 0 || logWarnPlus(item.Level) && item.Lines > item.BaselineLines {
			return true
		}
	}
	return false
}
