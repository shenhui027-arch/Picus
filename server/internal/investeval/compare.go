package investeval

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// Compare is how run b fares against run a, question by question (matched by name), in Chinese.
func Compare(a, b Outcome) string {
	sa, sb := Summarize(a.Results), Summarize(b.Results)
	var out strings.Builder
	fmt.Fprintf(&out, "## 与基线对比：%s → %s\n\n", a.Model, b.Model)
	if (a.History || anyHistory(a.Results)) != (b.History || anyHistory(b.Results)) {
		return "两次运行的 --history 设置不同，请分别查看各自的汇总。\n"
	}
	if a.Library != "" && b.Library != "" && a.Library != b.Library {
		return "两次运行的案例库设置不同，请分别查看各自的汇总。\n"
	}
	out.WriteString("| 全轮观察指标 | 基线 | 本次 |\n|---|---|---|\n")
	fmt.Fprintf(&out, "| 综合得分率 | %.1f%% | %.1f%% |\n", sa.ScoreRate*100, sb.ScoreRate*100)
	fmt.Fprintf(&out, "| 根因命中率 | %s | %s |\n", pct(sa.HitRate), pct(sb.HitRate))
	fmt.Fprintf(&out, "| 证据支持率 | %s | %s |\n", sa.EvidenceRateText(), sb.EvidenceRateText())
	if sa.GapQs > 0 || sb.GapQs > 0 {
		fmt.Fprintf(&out, "| 证据不足判断正确 | %d/%d | %d/%d |\n", sa.CorrectGaps, sa.GapQs, sb.CorrectGaps, sb.GapQs)
	}
	fmt.Fprintf(&out, "| 误报率 | %s | %s |\n", falsePositives(sa), falsePositives(sb))
	fmt.Fprintf(&out, "| 有故障判成无故障 | %d | %d |\n", sa.MissedFault, sb.MissedFault)
	fmt.Fprintf(&out, "| 无故障题判为没有故障 | %d | %d |\n", sa.NoFaultNamed, sb.NoFaultNamed)
	if sa.NoneQs > 0 || sb.NoneQs > 0 {
		fmt.Fprintf(&out, "| 无故障题说明证据不足（半分） | %d | %d |\n", sa.NoFaultGaps, sb.NoFaultGaps)
	}
	fmt.Fprintf(&out, "| 与算法一致率 | %s | %s |\n", pct(sa.AgreementRate), pct(sb.AgreementRate))
	fmt.Fprintf(&out, "| 每题输入 token（P50） | %.0f | %.0f |\n", sa.Input.P50, sb.Input.P50)
	fmt.Fprintf(&out, "| 缓存命中率 | %s | %s |\n", pct(sa.CacheHitRate), pct(sb.CacheHitRate))
	fmt.Fprintf(&out, "| 每题工具调用（P50） | %.0f | %.0f |\n", sa.Calls.P50, sb.Calls.P50)
	fmt.Fprintf(&out, "| 每题耗时 P50（秒） | %.0f | %.0f |\n", sa.Duration.P50, sb.Duration.P50)
	fmt.Fprintf(&out, "| 未录制调用 | %d | %d |\n", sa.Unrecorded, sb.Unrecorded)
	fmt.Fprintf(&out, "| 近似作答 | %d | %d |\n", sa.Approximate, sb.Approximate)
	fmt.Fprintf(&out, "| 轮数合计 | %.0f | %.0f |\n", sa.Turns.Sum, sb.Turns.Sum)
	fmt.Fprintf(&out, "| 命中输入合计 | %d | %d |\n", sa.CacheRead, sb.CacheRead)
	fmt.Fprintf(&out, "| 未命中输入合计 | %d | %d |\n", sa.CacheMiss, sb.CacheMiss)
	fmt.Fprintf(&out, "| 输出合计 | %d | %d |\n", sa.OutputTokens, sb.OutputTokens)
	fmt.Fprintf(&out, "| 停止方式吻合 | %s | %s |\n", agreed(sa.Stop), agreed(sb.Stop))
	fmt.Fprintf(&out, "| 时间线吻合 | %s | %s |\n", agreed(sa.Timeline), agreed(sb.Timeline))
	fmt.Fprintf(&out, "| 同期交代 | %d/%d | %d/%d |\n", sa.RelatedCovered, sa.RelatedTotal, sb.RelatedCovered, sb.RelatedTotal)
	if sa.JudgeCalls > 0 || sb.JudgeCalls > 0 {
		fmt.Fprintf(&out, "| 评审输入 / 输出合计 | %d / %d | %d / %d |\n",
			sa.Judge.InputTokens, sa.Judge.OutputTokens, sb.Judge.InputTokens, sb.Judge.OutputTokens)
	}

	threshold := DefaultRegressionThresholdPP
	if b.RegressionThresholdPP != nil {
		threshold = *b.RegressionThresholdPP
	}
	beforeHashes, afterHashes := questionHashes(a.Results), questionHashes(b.Results)
	beforeConclusions, afterConclusions := questionValues(a.Results, describe), questionValues(b.Results, describe)
	beforeTrials, afterTrials := questionTrials(a.Results), questionTrials(b.Results)
	var rows strings.Builder
	var better, worse, changed []string
	var matched, shared int
	var beforeRate, afterRate float64
	for _, name := range slices.Sorted(maps.Keys(sb.ByQuestion)) {
		old, ok := sa.ByQuestion[name]
		if !ok {
			continue
		}
		fresh := sb.ByQuestion[name]
		shared++
		oldTrials, freshTrials := beforeTrials[name], afterTrials[name]
		var delta string
		switch {
		case oldTrials.skipped > 0 || freshTrials.skipped > 0:
			delta = "待录制（已跳过）"
		case oldTrials.planned <= 0 || freshTrials.planned <= 0:
			delta = "覆盖未知"
		case old.Trials != oldTrials.planned || fresh.Trials != freshTrials.planned:
			delta = "试次未完整"
		default:
			matched++
			beforeRate += old.Rate
			afterRate += fresh.Rate
			delta = passDelta(old.Rate, fresh.Rate, threshold)
			before, after := beforeConclusions[name], afterConclusions[name]
			line := fmt.Sprintf("%s：%s → %s", name, before, after)
			switch {
			case ratio(old.points, old.Trials) < ratio(fresh.points, fresh.Trials):
				better = append(better, line)
			case ratio(old.points, old.Trials) > ratio(fresh.points, fresh.Trials):
				worse = append(worse, line)
			case before != after:
				changed = append(changed, line)
			}
		}
		beforeHash, afterHash := hashText(beforeHashes[name]), hashText(afterHashes[name])
		if afterHash != beforeHash {
			afterHash = "**" + afterHash + "**"
		}
		fmt.Fprintf(&rows, "| %s | %s | %s | %s | %s | %s | %s | %s |\n", cell(name), old.rateText(), fresh.rateText(), delta,
			beforeHash, afterHash, oldTrials.text(old.Trials), freshTrials.text(fresh.Trials))
	}
	fmt.Fprintf(&out, "\n两侧试次完整的同名题参与通过率对比，下降超过 %g 个百分点标红。\n\n", threshold)
	total := len(sa.ByQuestion) + len(sb.ByQuestion) - shared
	fmt.Fprintf(&out, "可比题覆盖率 %.1f%%（%d/%d 题，分母为两侧题目去重总数，其中 %d 道同名题）。\n\n", 100*ratio(float64(matched), total), matched, total, shared)
	if matched > 0 {
		before, after := ratio(beforeRate, matched), ratio(afterRate, matched)
		fmt.Fprintf(&out, "同名题平均通过率（%d 题）为 %.1f%% → %.1f%%（%s）。\n\n", matched, before*100, after*100, passDelta(before, after, threshold))
	}
	out.WriteString("| 题目 | 基线通过率 | 本次通过率 | 变化 | 基线提示词与工具哈希 | 本次提示词与工具哈希 | 基线计分 / 计划 | 本次计分 / 计划 |\n|---|---|---|---|---|---|---|---|\n")
	out.WriteString(rows.String())
	for _, group := range []struct {
		title string
		items []string
	}{{"变好", better}, {"变坏", worse}, {"得分不变、结论有变", changed}} {
		fmt.Fprintf(&out, "\n**%s（%d）**\n\n", group.title, len(group.items))
		if len(group.items) == 0 {
			out.WriteString("- 无\n")
		}
		for _, item := range group.items {
			out.WriteString("- " + item + "\n")
		}
	}
	return out.String()
}

type trialCoverage struct {
	planned, skipped, cancelled, errors, unscored int
}

func questionTrials(results []Result) map[string]trialCoverage {
	out := make(map[string]trialCoverage)
	for _, r := range results {
		stats, seen := out[r.Name]
		if !seen {
			stats.planned = r.PlannedTrials
		} else if stats.planned != r.PlannedTrials {
			stats.planned = 0
		}
		switch {
		case r.SkipReason != "":
			stats.skipped++
		case r.Cancelled:
			stats.cancelled++
		case r.Error != "":
			stats.errors++
		case !r.Score.Scored:
			stats.unscored++
		}
		out[r.Name] = stats
	}
	return out
}

func (s trialCoverage) text(scored int) string {
	planned := "未知"
	if s.planned > 0 {
		planned = fmt.Sprint(s.planned)
	}
	if s.skipped > 0 {
		return fmt.Sprintf("%d/%s（待录制，跳过 %d）", scored, planned, s.skipped)
	}
	return fmt.Sprintf("%d/%s（取消 %d、出题错误 %d、不可评分 %d）", scored, planned, s.cancelled, s.errors, s.unscored)
}

func passDelta(before, after, threshold float64) string {
	delta := (after - before) * 100
	text := fmt.Sprintf("%+.1f pp", delta)
	if -delta > threshold+1e-9 {
		return "🟥 **" + text + "**"
	}
	return text
}

func agreed(counts map[string]int) string {
	ok := counts["ok"]
	total := ok + counts["wrong"] + counts["unknown"]
	if total == 0 {
		return "不可评"
	}
	return fmt.Sprintf("%d/%d", ok, total)
}

func describe(r Result) string {
	if r.Cancelled {
		return "已取消"
	}
	if r.Error != "" {
		return "无法出题"
	}
	return fmt.Sprintf("%s %s", verdictText[r.Score.Verdict], orDash(r.Score.Object))
}
