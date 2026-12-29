package investeval

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"picus/internal/agent"
	"picus/internal/investigate"
)

// Run files.
const (
	ResultsFile = "results.json"
	SummaryFile = "summary.md"
)

// Outcome is a whole evaluation run: how it was asked and every result.
type Outcome struct {
	Model  string `json:"model"`
	Effort string `json:"effort,omitempty"`
	Judge  string `json:"judge,omitempty"`
	// History says the questions were asked with a history that points at the answer (eval run --history):
	// an upper bound of what history does, not comparable with a run without it.
	History               bool      `json:"history,omitempty"`
	Library               string    `json:"library,omitempty"`
	LibraryLegacy         bool      `json:"library_legacy,omitempty"`
	Started               time.Time `json:"started"`
	Finished              time.Time `json:"finished"`
	Results               []Result  `json:"results"`
	Summary               Summary   `json:"summary"`
	RegressionThresholdPP *float64  `json:"regression_threshold_pp,omitempty"`
}

const DefaultRegressionThresholdPP = 5.0

// PassStats treats full credit as a pass and reports the population variance of those 0/1 results.
type PassStats struct {
	Trials   int     `json:"trials"`
	Passed   int     `json:"passed"`
	Rate     float64 `json:"rate"`
	Variance float64 `json:"variance"`
	points   float64
}

func (p *PassStats) add(score Score) {
	p.Trials++
	p.points += score.Points
	if score.Points == 1 {
		p.Passed++
	}
	p.Rate = ratio(float64(p.Passed), p.Trials)
	p.Variance = p.Rate * (1 - p.Rate)
}

// Summary is the totals of a run.
type Summary struct {
	Pass        PassStats            `json:"pass"`
	ByQuestion  map[string]PassStats `json:"by_question"`
	Questions   int                  `json:"questions"`
	Errors      int                  `json:"errors"`            // could not be asked at all
	Skipped     int                  `json:"skipped,omitempty"` // awaiting recording
	Cancelled   int                  `json:"cancelled"`         // stopped before done: left out of everything below
	Failed      int                  `json:"failed"`            // the run failed (model unreachable, time out without a report)
	ScoredQs    int                  `json:"scored_qs"`
	RootCauseQs int                  `json:"root_cause_qs"` // questions with a root cause to find, scored
	Hits        int                  `json:"hits"`
	TopThree    int                  `json:"top_three_hits"`
	TrapQs      int                  `json:"trap_questions"`
	Misled      int                  `json:"misled"`
	Partials    int                  `json:"partials"`
	NoneQs      int                  `json:"none_qs"` // questions with nothing to find
	FalsePos    int                  `json:"false_positives"`
	GapQs       int                  `json:"gap_qs"`
	CorrectGaps int                  `json:"correct_gaps"`
	RejectedRep int                  `json:"rejected_again"`
	Unscored    int                  `json:"unscored"`
	WithTop     int                  `json:"with_top"` // questions where the algorithm gave a first candidate
	Agree       int                  `json:"agree"`
	ModelRight  int                  `json:"model_right"` // disagreed with the first candidate and was right
	AlgoRight   int                  `json:"algo_right"`  // disagreed and the first candidate was right
	BothWrong   int                  `json:"both_wrong"`
	RootReports int                  `json:"root_reports"` // reports that name a root cause
	ValidRefs   int                  `json:"valid_refs"`   // of them, with every citation valid
	SupportRefs int                  `json:"support_refs"` // reports for a question with a root cause whose evidence supports it
	SupportBase int                  `json:"support_base"`

	// Only determinate reports with checkable evidence enter the rate.
	EvidenceSupported   int      `json:"evidence_supported"`
	EvidenceChecked     int      `json:"evidence_checked"`
	EvidenceUncheckable int      `json:"evidence_uncheckable"`
	EvidenceSupportRate *float64 `json:"evidence_support_rate"`

	CausalVerified int `json:"causal_evidence_verified"`
	CausalBase     int `json:"causal_evidence_required"`

	RelatedCovered int            `json:"related_covered,omitempty"`
	RelatedTotal   int            `json:"related_total,omitempty"`
	Stop           map[string]int `json:"stop,omitempty"`
	Timeline       map[string]int `json:"timeline,omitempty"`

	MissedFault  int `json:"missed_fault"`   // questions with a fault concluded as no_fault
	NoFaultNamed int `json:"no_fault_named"` // questions without a fault concluded as no_fault
	NoFaultGaps  int `json:"no_fault_gaps"`  // no-fault questions answered with a stated evidence gap

	NoneBothOK   int `json:"none_both_ok,omitempty"`
	AlgoUnjudged int `json:"algo_unjudged,omitempty"`

	// SupportUnknown are reports scored again without the results of their calls (Rescore): their
	// evidence is in neither SupportRefs nor SupportBase.
	SupportUnknown int `json:"support_unknown,omitempty"`
	ToolCalls      int `json:"tool_calls"`
	Concluded      int `json:"concluded_calls"`
	FailedCalls    int `json:"failed_calls"`
	Rejected       int `json:"rejected_drafts"`
	Retries        int `json:"model_retries"`
	Unrecorded     int `json:"unrecorded"`
	Approximate    int `json:"approximate"`
	InputTokens    int `json:"input_tokens"`
	OutputTokens   int `json:"output_tokens"`
	CacheRead      int `json:"cache_read_tokens"`
	CacheMiss      int `json:"cache_miss_tokens"`

	HitRate       float64 `json:"hit_rate"`        // points / questions with a root cause (partial counts half)
	ScoreRate     float64 `json:"score_rate"`      // points / all scored questions (partial counts half)
	FalsePosRate  float64 `json:"false_pos_rate"`  // false positives / questions with nothing to find
	AgreementRate float64 `json:"agreement_rate"`  // agree / questions with a first candidate
	CacheHitRate  float64 `json:"cache_hit_rate"`  // cache read / input
	ConcludedRate float64 `json:"concluded_share"` // concluded calls / successful calls

	ByVerdict map[string]VerdictAgreement `json:"agreement_by_verdict,omitempty"` // agreement by algorithm verdict, with a first candidate

	Turns       Spread  `json:"turns"`
	Calls       Spread  `json:"calls"`
	Input       Spread  `json:"input_tokens_per_q"`
	Output      Spread  `json:"output_tokens_per_q"`
	Duration    Spread  `json:"duration_s"`
	InputMean   float64 `json:"input_tokens_mean"`
	InputMedian float64 `json:"input_tokens_median"`

	// Parts adds up Metrics.Parts of the questions.
	Parts agent.ContextParts `json:"context_parts"`
	// Judge is what the judge cost, apart from the investigations above: the calls it was asked
	// (JudgeCalls) and their tokens.
	JudgeCalls int  `json:"judge_calls"`
	Judge      Cost `json:"judge"`
}

// VerdictAgreement is the agreement rate for an algorithm verdict, among questions with a first candidate.
type VerdictAgreement struct {
	WithTop int     `json:"with_top"`
	Agree   int     `json:"agree"`
	Rate    float64 `json:"rate"`
}

// Spread is a distribution over the questions.
type Spread struct {
	P50 float64 `json:"p50"`
	P90 float64 `json:"p90"`
	Max float64 `json:"max"`
	Sum float64 `json:"sum"`
}

func spread(values []float64) Spread {
	if len(values) == 0 {
		return Spread{}
	}
	v := slices.Clone(values)
	slices.Sort(v)
	at := func(q float64) float64 { return v[int(math.Ceil(q*float64(len(v))))-1] }
	var sum float64
	for _, x := range v {
		sum += x
	}
	return Spread{P50: at(0.5), P90: at(0.9), Max: v[len(v)-1], Sum: sum}
}

// Summarize adds up the results.
func Summarize(results []Result) Summary {
	s := Summary{ByQuestion: map[string]PassStats{}, ByVerdict: map[string]VerdictAgreement{}, Stop: map[string]int{}, Timeline: map[string]int{}}
	var rootPoints, points float64
	var turns, calls, input, output, duration []float64
	ok := 0
	for _, r := range results {
		s.Questions++
		p := s.ByQuestion[r.Name]
		s.ByQuestion[r.Name] = p
		if r.SkipReason != "" {
			s.Skipped++
			continue
		}
		if r.Cancelled {
			s.Cancelled++
			continue
		}
		if r.Error != "" {
			s.Errors++
			continue
		}
		if r.Report != nil && r.Report.ManualRootCause {
			s.Unscored++
			continue
		}
		sc, m := r.Score, r.Usage
		if sc.Conclusion == "failed" {
			s.Failed++
		}
		if sc.Scored {
			s.ScoredQs++
			points += sc.Points
			s.Pass.add(sc)
			p.add(sc)
			s.ByQuestion[r.Name] = p
		} else {
			s.Unscored++
		}
		switch {
		case r.Truth.Expect == ExpectRootCause && sc.Scored:
			s.RootCauseQs++
			rootPoints += sc.Points
			if topThreeHit(r) {
				s.TopThree++
			}
		case r.Truth.Expect == ExpectInconclusive && sc.Scored:
			s.GapQs++
		case r.Truth.Expect == ExpectNone:
			s.NoneQs++
			if sc.Conclusion == "no_fault" {
				s.NoFaultNamed++
			}
			if sc.Verdict == VerdictNoFaultGap {
				s.NoFaultGaps++
			}
		}
		if len(r.TrapObjects) > 0 {
			s.TrapQs++
			if sc.Conclusion == "root_cause" &&
				!slices.ContainsFunc(r.Truth.Objects, func(o string) bool { return sameObject(o, sc.Object) }) &&
				slices.ContainsFunc(r.TrapObjects, func(o string) bool { return sameObject(o, sc.Object) }) {
				s.Misled++
			}
		}
		switch sc.Verdict {
		case VerdictHit:
			s.Hits++
		case VerdictPartial:
			if r.Truth.Expect == ExpectRootCause {
				s.Partials++
			}
		case VerdictFalsePositive:
			s.FalsePos++
		case VerdictMissedFault:
			s.MissedFault++
		case VerdictCorrectGap:
			s.CorrectGaps++
		case VerdictRejectedAgain:
			s.RejectedRep++
		}
		if sc.AlgoTop != "" {
			s.WithTop++
			v := s.ByVerdict[sc.AlgoVerdict]
			v.WithTop++
			if sc.Agreement == AgreeSame {
				v.Agree++
			}
			s.ByVerdict[sc.AlgoVerdict] = v
		}
		switch sc.Agreement {
		case AgreeSame:
			s.Agree++
		case AgreeModelRight:
			s.ModelRight++
		case AgreeAlgoRight:
			s.AlgoRight++
		case AgreeBothWrong:
			s.BothWrong++
		case AgreeNoneOK:
			s.NoneBothOK++
		case AgreeAlgoUnjudged:
			s.AlgoUnjudged++
		}
		if sc.Conclusion == "root_cause" {
			s.RootReports++
			if sc.EvidenceValid {
				s.ValidRefs++
			}
		}
		if sc.Scored && (sc.Conclusion == "root_cause" || sc.Conclusion == "no_fault") {
			switch {
			case sc.EvidenceInScope == nil || sc.EvidenceUnknown:
				s.EvidenceUncheckable++
			default:
				s.EvidenceChecked++
				if *sc.EvidenceInScope {
					s.EvidenceSupported++
				}
			}
		}
		if r.Truth.EvidenceTool != "" && sc.Scored {
			s.CausalBase++
			if sc.CausalEvidenceVerified != nil && *sc.CausalEvidenceVerified {
				s.CausalVerified++
			}
		}
		if r.Truth.Expect == ExpectRootCause && sc.Conclusion == "root_cause" && sc.EvidenceUnknown {
			s.SupportUnknown++
		} else if r.Truth.Expect == ExpectRootCause && sc.Conclusion == "root_cause" {
			s.SupportBase++
			if sc.EvidenceSupports {
				s.SupportRefs++
			}
		}
		s.RelatedCovered += sc.RelatedCovered
		s.RelatedTotal += sc.RelatedTotal
		if sc.Stop != "" {
			s.Stop[sc.Stop]++
		}
		if sc.Timeline != "" {
			s.Timeline[sc.Timeline]++
		}
		s.ToolCalls += m.ToolCalls
		s.Concluded += m.ConcludedCalls
		s.FailedCalls += m.FailedCalls
		s.Rejected += m.RejectedDrafts
		s.Retries += m.ModelRetries
		s.Unrecorded += m.Unrecorded
		s.Approximate += m.Approximate
		s.InputTokens += m.InputTokens
		s.OutputTokens += m.OutputTokens
		s.CacheRead += m.CacheReadTokens
		s.CacheMiss += m.CacheMissTokens
		s.Parts.System += m.Parts.System
		s.Parts.Tools += m.Parts.Tools
		s.Parts.Prefetch += m.Parts.Prefetch
		s.Parts.ToolResults += m.Parts.ToolResults
		s.Parts.Thinking += m.Parts.Thinking
		s.Parts.History += m.Parts.History
		if r.Judge != nil && r.Judge.Usage != nil {
			s.JudgeCalls++
			s.Judge.InputTokens += r.Judge.Usage.InputTokens
			s.Judge.OutputTokens += r.Judge.Usage.OutputTokens
			s.Judge.CacheReadTokens += r.Judge.Usage.CacheReadTokens
		}
		ok += m.ToolCalls - m.FailedCalls
		turns = append(turns, float64(m.Turns))
		calls = append(calls, float64(m.ToolCalls))
		input = append(input, float64(m.InputTokens))
		output = append(output, float64(m.OutputTokens))
		duration = append(duration, float64(m.DurationMS)/1000)
	}
	s.HitRate = ratio(rootPoints, s.RootCauseQs)
	s.ScoreRate = ratio(points, s.ScoredQs)
	s.FalsePosRate = ratio(float64(s.FalsePos), s.NoneQs)
	s.AgreementRate = ratio(float64(s.Agree), s.WithTop)
	if s.EvidenceChecked > 0 {
		s.EvidenceSupportRate = new(ratio(float64(s.EvidenceSupported), s.EvidenceChecked))
	}
	for verdict, v := range s.ByVerdict {
		v.Rate = ratio(float64(v.Agree), v.WithTop)
		s.ByVerdict[verdict] = v
	}
	s.CacheHitRate = ratio(float64(s.CacheRead), s.InputTokens)
	s.ConcludedRate = ratio(float64(s.Concluded), ok)
	s.Turns, s.Calls, s.Input, s.Output, s.Duration = spread(turns), spread(calls), spread(input), spread(output), spread(duration)
	if len(input) > 0 {
		slices.Sort(input)
		s.InputMean = s.Input.Sum / float64(len(input))
		s.InputMedian = (input[(len(input)-1)/2] + input[len(input)/2]) / 2
	}
	return s
}

// EvidenceRateText keeps uncheckable reports outside the support denominator.
func (s Summary) EvidenceRateText() string {
	if s.EvidenceSupportRate == nil {
		if s.EvidenceUncheckable == 0 {
			return "不可评"
		}
		return fmt.Sprintf("不可评（%d 份缺少可核验的观测）", s.EvidenceUncheckable)
	}
	return fmt.Sprintf("%s（%d/%d 份，另有 %d 份不可评）", pct(*s.EvidenceSupportRate), s.EvidenceSupported, s.EvidenceChecked, s.EvidenceUncheckable)
}

func topThreeHit(r Result) bool {
	objects := make([]string, 0, 3)
	if r.Score.Conclusion == "root_cause" && r.Score.Object != "" {
		objects = append(objects, r.Score.Object)
	}
	for _, object := range r.Candidates {
		if len(objects) == 3 {
			break
		}
		if !slices.ContainsFunc(objects, func(o string) bool { return sameObject(o, object) }) {
			objects = append(objects, object)
		}
	}
	for _, object := range objects {
		if slices.ContainsFunc(r.Truth.Objects, func(o string) bool { return sameObject(o, object) }) {
			return true
		}
	}
	return r.Score.Verdict == VerdictHit
}

func ratio(a float64, b int) float64 {
	if b <= 0 {
		return 0
	}
	return a / float64(b)
}

// Write stores the run in dir: the detail as JSON and the summary as Markdown. baseline, when not
// nil, is a previous run the summary compares with.
func Write(dir string, o Outcome, baseline *Outcome) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	o.Summary = Summarize(o.Results)
	if err := writeJSON(filepath.Join(dir, ResultsFile), o); err != nil {
		return err
	}
	md := Markdown(o)
	if baseline != nil {
		md += "\n" + Compare(*baseline, o)
	}
	return os.WriteFile(filepath.Join(dir, SummaryFile), []byte(md), 0o644)
}

// ReadOutcome reads a run stored by Write: its directory or its results.json.
func ReadOutcome(path string) (Outcome, error) {
	var o Outcome
	if info, err := os.Stat(path); err == nil && info.IsDir() {
		path = filepath.Join(path, ResultsFile)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return o, err
	}
	if err := json.Unmarshal(raw, &o); err != nil {
		return o, fmt.Errorf("%s: %w", path, err)
	}
	o.Summary = Summarize(o.Results)
	return o, nil
}

func pct(v float64) string { return fmt.Sprintf("%.0f%%", v*100) }

func (p PassStats) rateText() string {
	if p.Trials == 0 {
		return "未评估"
	}
	return fmt.Sprintf("%.1f%%（%d/%d）", p.Rate*100, p.Passed, p.Trials)
}

func (p PassStats) varianceText() string {
	if p.Trials == 0 {
		return "—"
	}
	return fmt.Sprintf("%.4f", p.Variance)
}

func questionValues(results []Result, value func(Result) string) map[string]string {
	byQuestion := map[string]map[string]struct{}{}
	for _, r := range results {
		text := value(r)
		if text == "" {
			continue
		}
		if byQuestion[r.Name] == nil {
			byQuestion[r.Name] = map[string]struct{}{}
		}
		byQuestion[r.Name][text] = struct{}{}
	}
	out := make(map[string]string, len(byQuestion))
	for name, values := range byQuestion {
		out[name] = strings.Join(slices.Sorted(maps.Keys(values)), "、")
	}
	return out
}

func questionHashes(results []Result) map[string]string {
	return questionValues(results, func(r Result) string {
		if r.Cancelled && r.PromptHash == "" {
			return ""
		}
		return hashText(r.PromptHash)
	})
}

func hashText(hash string) string {
	if hash == "" {
		return "未留痕"
	}
	return hash
}

// falsePositives is the false positive rate with its denominator: a run without a no-fault question
// did not measure it, which is not the same as measuring none.
func falsePositives(s Summary) string {
	if s.NoneQs == 0 {
		return "未评估（无故障样本数为 0）"
	}
	return fmt.Sprintf("%s（%d/%d）", pct(s.FalsePosRate), s.FalsePos, s.NoneQs)
}

// Markdown is the summary of a run, in Chinese.
func Markdown(o Outcome) string {
	s := Summarize(o.Results)
	var b strings.Builder
	fmt.Fprintf(&b, "## 调查评测：%s\n\n", o.Model)
	if o.History || anyHistory(o.Results) {
		b.WriteString("**带相似历史（--history）**：每题附了一条指向正确答案的历史，这是历史作用的上限，不能和不带历史的结果直接比较。\n\n")
	}
	if o.Library != "" {
		fmt.Fprintf(&b, "案例库种子 %s，旧评分 %t。\n\n", o.Library, o.LibraryLegacy)
	}
	if o.Effort != "" {
		fmt.Fprintf(&b, "思考强度 %s；", o.Effort)
	}
	fmt.Fprintf(&b, "%d 题，共 %d 次，开始于 %s，用时 %s。通过率按满分次数计算，部分命中只计入综合得分率。\n\n",
		len(s.ByQuestion), s.Questions, o.Started.Format(time.RFC3339), o.Finished.Sub(o.Started).Round(time.Second))
	b.WriteString("| 指标 | 值 |\n|---|---|\n")
	fmt.Fprintf(&b, "| 通过率 / 方差 | %s / %s |\n", s.Pass.rateText(), s.Pass.varianceText())
	fmt.Fprintf(&b, "| 综合得分率（部分命中算半） | %.1f%%（%d 次计分运行） |\n", s.ScoreRate*100, s.ScoredQs)
	fmt.Fprintf(&b, "| 根因命中率（部分命中算半） | %s（%d 题中命中 %d、部分命中 %d） |\n", pct(s.HitRate), s.RootCauseQs, s.Hits, s.Partials)
	if s.RootCauseQs > 0 {
		fmt.Fprintf(&b, "| 首位 / 前三命中 | %d/%d / %d/%d |\n", s.Hits, s.RootCauseQs, s.TopThree, s.RootCauseQs)
	}
	if s.TrapQs > 0 {
		fmt.Fprintf(&b, "| 误导率 | %d/%d |\n", s.Misled, s.TrapQs)
	}
	fmt.Fprintf(&b, "| 每题输入 token（均值 / 中位数，含缓存） | %.1f / %.1f |\n", s.InputMean, s.InputMedian)
	if s.GapQs > 0 {
		fmt.Fprintf(&b, "| 证据不足判断正确 | %d/%d |\n", s.CorrectGaps, s.GapQs)
	}
	fmt.Fprintf(&b, "| 误报率（无故障题给出根因） | %s；判为没有故障 %d |\n", falsePositives(s), s.NoFaultNamed)
	if s.NoneQs > 0 {
		fmt.Fprintf(&b, "| 无故障题说明证据不足（半分） | %d/%d |\n", s.NoFaultGaps, s.NoneQs)
	}
	fmt.Fprintf(&b, "| 有故障判成没有故障 | %d/%d |\n", s.MissedFault, s.RootCauseQs)
	fmt.Fprintf(&b, "| 与算法第一候选一致率 | %s（%d/%d；不一致时模型对 %d、算法对 %d、都不对 %d） |\n", pct(s.AgreementRate), s.Agree, s.WithTop, s.ModelRight, s.AlgoRight, s.BothWrong)
	if s.NoneBothOK+s.AlgoUnjudged > 0 {
		fmt.Fprintf(&b, "| 无故障一致性 | %s %d、%s %d |\n", agreementText[AgreeNoneOK], s.NoneBothOK, agreementText[AgreeAlgoUnjudged], s.AlgoUnjudged)
	}
	var verdicts []string
	for verdict := range s.ByVerdict {
		verdicts = append(verdicts, verdict)
	}
	slices.Sort(verdicts)
	for _, verdict := range verdicts {
		v := s.ByVerdict[verdict]
		fmt.Fprintf(&b, "| 一致率（verdict=%s） | %s（%d/%d） |\n", verdict, pct(v.Rate), v.Agree, v.WithTop)
	}
	fmt.Fprintf(&b, "| 证据支持率（根因或无故障，观测对象和时间窗均符合） | %s |\n", s.EvidenceRateText())
	if s.SupportUnknown > 0 && s.SupportBase == 0 {
		fmt.Fprintf(&b, "| 引用结果提到根因链上的对象 | 重算时不可得（%d 份报告没有工具结果原文） |\n", s.SupportUnknown)
	} else {
		fmt.Fprintf(&b, "| 引用结果提到根因链上的对象 | %d/%d 份（有根因的题） |\n", s.SupportRefs, s.SupportBase)
	}
	if s.CausalBase > 0 {
		fmt.Fprintf(&b, "| 因果证据已验证 | %d/%d（要求结构化观测的题） |\n", s.CausalVerified, s.CausalBase)
	}
	related := "不可评"
	if s.RelatedTotal > 0 {
		related = fmt.Sprintf("%d/%d", s.RelatedCovered, s.RelatedTotal)
	}
	fmt.Fprintf(&b, "| 同期交代 | %s |\n", related)
	for _, row := range []struct {
		name   string
		counts map[string]int
	}{{"停止方式", s.Stop}, {"时间线", s.Timeline}} {
		total := "不可评"
		if len(row.counts) > 0 {
			total = fmt.Sprintf("吻合 %d、错误 %d、未知 %d", row.counts["ok"], row.counts["wrong"], row.counts["unknown"])
		}
		fmt.Fprintf(&b, "| %s | %s |\n", row.name, total)
	}
	if s.RejectedRep > 0 || s.Unscored > 0 {
		fmt.Fprintf(&b, "| 重复被驳回的结论 / 未判定 | %d / %d |\n", s.RejectedRep, s.Unscored)
	}
	fmt.Fprintf(&b, "| 运行失败 / 无法出题 | %d / %d |\n", s.Failed, s.Errors)
	if s.Skipped > 0 {
		fmt.Fprintf(&b, "| 待录制（跳过，不计分） | %d |\n", s.Skipped)
	}
	if s.Cancelled > 0 {
		fmt.Fprintf(&b, "| 已取消（不计入以上各项） | %d |\n", s.Cancelled)
	}
	fmt.Fprintf(&b, "| 工具调用（失败、结论型） | %d（失败 %d，结论型占成功的 %s） |\n", s.ToolCalls, s.FailedCalls, pct(s.ConcludedRate))
	fmt.Fprintf(&b, "| 草稿被校验退回 / 模型重试 / 未录制调用 / 近似作答 | %d / %d / %d / %d |\n", s.Rejected, s.Retries, s.Unrecorded, s.Approximate)
	fmt.Fprintf(&b, "| 命中输入 / 未命中输入 / 输出 token | %d / %d / %d（缓存命中率 %s） |\n", s.CacheRead, s.CacheMiss, s.OutputTokens, pct(s.CacheHitRate))
	fmt.Fprintf(&b, "| 输入组成（字节，各轮合计） | 系统 %d、工具定义 %d、首轮预取 %d、工具历史 %d、思考 %d、其余对话 %d |\n",
		s.Parts.System, s.Parts.Tools, s.Parts.Prefetch, s.Parts.ToolResults, s.Parts.Thinking, s.Parts.History)
	if s.JudgeCalls > 0 {
		fmt.Fprintf(&b, "| 评审用量（另计，不在上面） | %d 次：命中输入 %d / 未命中输入 %d / 输出 %d |\n",
			s.JudgeCalls, s.Judge.CacheReadTokens, s.Judge.InputTokens-s.Judge.CacheReadTokens, s.Judge.OutputTokens)
	}
	// Nearly always true: a report keeps its citations only when submit_report passed them.
	fmt.Fprintf(&b, "| 依据引用全部有效（次要：通过提交校验的报告必然满足） | %d/%d 份根因报告 |\n", s.ValidRefs, s.RootReports)
	b.WriteString("\n| 每题分布 | P50 | P90 | 最大 |\n|---|---|---|---|\n")
	for _, row := range []struct {
		name string
		v    Spread
	}{{"轮数", s.Turns}, {"工具调用", s.Calls}, {"输入 token", s.Input}, {"输出 token", s.Output}, {"耗时（秒）", s.Duration}} {
		fmt.Fprintf(&b, "| %s | %.0f | %.0f | %.0f |\n", row.name, row.v.P50, row.v.P90, row.v.Max)
	}

	hashes := questionHashes(o.Results)
	b.WriteString("\n| 题目 | 通过率 | 方差 | 提示词与工具哈希 |\n|---|---|---|---|\n")
	for _, name := range slices.Sorted(maps.Keys(s.ByQuestion)) {
		p := s.ByQuestion[name]
		fmt.Fprintf(&b, "| %s | %s | %s | %s |\n", cell(name), p.rateText(), p.varianceText(), hashText(hashes[name]))
	}
	b.WriteString("\n| 题目 | 类型 | 结论 | 给出的对象 | 判定 | 算法第一候选 | 一致性 | 同期交代 | 停止方式 | 时间线 | 调用 | 输入 token | 耗时 | 原因 | 次序 |\n|---|---|---|---|---|---|---|---|---|---|---|---|---|---|---|\n")
	judgmentText := map[string]string{"ok": "吻合", "wrong": "错误", "unknown": "未知", "": "不可评"}
	for _, r := range o.Results {
		attempt := max(r.Attempt, 1)
		if r.SkipReason != "" {
			fmt.Fprintf(&b, "| %s | %s | — | — | 待录制（已跳过） | — | — | 不可评 | 不可评 | 不可评 | — | — | — | %s | %d |\n", r.Name, cell(r.Kind), cell(r.SkipReason), attempt)
			continue
		}
		prefix := ""
		if len(r.Incomplete) > 0 {
			prefix = "录制不完整：" + strings.Join(r.Incomplete, "；") + "；"
		}
		if r.Cancelled {
			fmt.Fprintf(&b, "| %s | %s | — | — | 已取消 | — | — | 不可评 | 不可评 | 不可评 | — | — | — | %s | %d |\n", r.Name, cell(r.Kind), cell(prefix+"评测中途被取消，不计分"), attempt)
			continue
		}
		if r.Error != "" {
			fmt.Fprintf(&b, "| %s | %s | — | — | 无法出题 | — | — | 不可评 | 不可评 | 不可评 | — | — | — | %s | %d |\n", r.Name, cell(r.Kind), cell(prefix+r.Error), attempt)
			continue
		}
		sc, m := r.Score, r.Usage
		object := orDash(sc.Object)
		if sc.Conclusion == "no_fault" {
			object = "—"
		}
		judged := verdictText[sc.Verdict]
		if r.Judge != nil && r.Judge.Score > 0 {
			judged += fmt.Sprintf("（评审 %d/5）", r.Judge.Score)
		}
		related := "不可评"
		if sc.RelatedTotal > 0 {
			related = fmt.Sprintf("%d/%d", sc.RelatedCovered, sc.RelatedTotal)
		}
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s | %s | %s | %s | %s | %d | %d | %.0fs | %s | %d |\n", r.Name, cell(r.Kind), sc.Conclusion, cell(object),
			judged, cell(dash(sc.AlgoTop)), dash(agreementText[sc.Agreement]), related, judgmentText[sc.Stop], judgmentText[sc.Timeline],
			m.ToolCalls, m.InputTokens, float64(m.DurationMS)/1000, cell(prefix+strings.Join(sc.Reasons, "；")), attempt)
	}
	writeDiagnostics(&b, o.Results)
	writeCallCosts(&b, o.Results)
	return b.String()
}

func writeDiagnostics(b *strings.Builder, results []Result) {
	turn := func(n *int) string {
		if n == nil {
			return "—"
		}
		if *n == 0 {
			return "预取"
		}
		return fmt.Sprint(*n)
	}
	yes := map[bool]string{true: "是", false: "否"}
	started := false
	for _, r := range results {
		p := r.Score.Process
		if !r.Score.Scored || r.Cancelled || r.SkipReason != "" || r.Error != "" ||
			p == nil && r.Truth.Expect != ExpectInconclusive && r.Truth.Diagnostic == nil {
			continue
		}
		if !started {
			b.WriteString("\n## 关键取证过程\n\n轮次按主调查计。首次结果包括有效观测和已确认的空结果。未录制调用单列。\n\n| 题目 | 次序 | 关键工具 | 首次尝试 | 首次结果 | 有观测 | 确认无数据 | 已引用 | 未录制 | 证据达标 | 仅看答案 | 最终判定 |\n|---|---|---|---|---|---|---|---|---|---|---|---|\n")
			started = true
		}
		if p == nil {
			fmt.Fprintf(b, "| %s | %d | 无过程指标，不可评 | — | — | — | — | — | — | — | — | %s |\n", cell(r.Name), max(r.Attempt, 1), verdictText[r.Score.Verdict])
			continue
		}
		for _, c := range p.Checks {
			fmt.Fprintf(b, "| %s | %d | %s | %s | %s | %s | %s | %s | %d | %s | %s | %s |\n",
				cell(r.Name), max(r.Attempt, 1), cell(c.Tool), turn(c.FirstAttempt), turn(c.FirstResult),
				yes[c.Observed], yes[c.NoData], yes[c.Cited], c.Unrecorded, yes[c.Satisfied], verdictText[p.AnswerVerdict], verdictText[r.Score.Verdict])
		}
	}
}

// Repeated calls can be intentional. Only compare canonical arguments
// within the same run, without changing the score or suppressing a call.
func repeatCounts(calls []CallTrace) (afterSuccess, afterFailure int) {
	seen := make(map[[2]string]bool)
	for _, c := range calls {
		if c.Prefetch || c.Tool == investigate.SubmitName || c.Args == "" {
			continue
		}
		key := [2]string{c.Tool, c.Args}
		if success, ok := seen[key]; ok {
			if success {
				afterSuccess++
			} else {
				afterFailure++
			}
		}
		seen[key] = c.Status == agent.StepOK
	}
	return
}

// promQLTimeChanges compares a query with the last call matching its non-time arguments.
func promQLTimeChanges(calls []CallTrace) int {
	type previous struct {
		args    string
		success bool
	}
	seen := make(map[string]previous)
	changes := 0
	for _, c := range calls {
		if c.Prefetch || c.Tool != "query_promql" {
			continue
		}
		raw := json.RawMessage(c.Args)
		if !json.Valid(raw) {
			continue
		}
		full := canonical(raw)
		var args map[string]json.RawMessage
		if json.Unmarshal([]byte(full), &args) != nil {
			continue
		}
		var query string
		if json.Unmarshal(args["query"], &query) != nil || strings.TrimSpace(query) == "" {
			continue
		}
		delete(args, "start")
		delete(args, "end")
		delete(args, "lookback_minutes")
		key, _ := json.Marshal(args) // Values came from a valid JSON object.
		if last := seen[string(key)]; last.success && last.args != full {
			changes++
		}
		seen[string(key)] = previous{args: full, success: c.Status == agent.StepOK}
	}
	return changes
}

func callMix(calls []CallTrace) string {
	counts := make(map[string]int)
	for _, c := range calls {
		if c.Prefetch || c.Tool == investigate.SubmitName || c.Tool == "" {
			continue
		}
		counts[c.Tool]++
	}
	if len(counts) == 0 {
		return "—"
	}
	tools := slices.Collect(maps.Keys(counts))
	slices.SortFunc(tools, func(a, b string) int {
		if counts[a] != counts[b] {
			return counts[b] - counts[a]
		}
		return strings.Compare(a, b)
	})
	parts := make([]string, 0, len(tools))
	for _, tool := range tools {
		parts = append(parts, fmt.Sprintf("%s × %d", tool, counts[tool]))
	}
	return strings.Join(parts, "、")
}

func writeCallCosts(b *strings.Builder, results []Result) {
	header := false
	for _, r := range results {
		if r.SkipReason != "" || len(r.Calls) == 0 {
			continue
		}
		if !header {
			b.WriteString("\n## 单次调查开销\n\n每次运行内，按工具和完整参数匹配，区分上次成功或未成功。排除预取和提交。PromQL 只与上一次非时间参数相同的查询比较，上次成功且只改了 start、end 或 lookback_minutes 时计入。重复查询和切换时间窗都可能用于验证，仅供开销诊断。工具分布按工具名统计当次调用，排除预取、提交和无工具名的记录，含失败和无参数的调用。\n\n| 题目 | 次序 | 成功后同参 | 未成功后同参 | 同表达式换时间参数 | 失败调用 | 草稿退回 | 未录制 | 缓存读取 token | 未命中 token | 工具分布 |\n|---|---|---|---|---|---|---|---|---|---|---|\n")
			header = true
		}
		repeated, retries := repeatCounts(r.Calls)
		m := r.Usage
		cache := "— | —"
		if m.CacheReported {
			cache = fmt.Sprintf("%d | %d", m.CacheReadTokens, m.CacheMissTokens)
		}
		fmt.Fprintf(b, "| %s | %d | %d | %d | %d | %d | %d | %d | %s | %s |\n", cell(r.Name), max(r.Attempt, 1), repeated, retries,
			promQLTimeChanges(r.Calls), m.FailedCalls, m.RejectedDrafts, m.Unrecorded, cache, cell(callMix(r.Calls)))
	}
}

var verdictText = map[string]string{
	VerdictHit: "命中", VerdictPartial: "部分命中", VerdictMiss: "未命中", VerdictFalsePositive: "误报",
	VerdictMissedFault: "有故障判成无故障",
	VerdictCorrectNone: "正确（无根因）", VerdictCorrectGap: "正确（证据不足）",
	VerdictNoFaultGap:    "无故障·证据不足（半分）",
	VerdictRejectedAgain: "重复驳回结论", VerdictUnscored: "未判定",
}

var agreementText = map[string]string{
	AgreeSame: "与第一候选一致", AgreeModelRight: "模型正确", AgreeAlgoRight: "算法正确", AgreeBothWrong: "双方均错",
	AgreeNoneOK: "模型与算法均正确", AgreeAlgoUnjudged: "算法未判", AgreeNoTop: "无第一候选",
}

func cell(s string) string {
	s = strings.ReplaceAll(s, "|", "\\|")
	return strings.ReplaceAll(s, "\n", " ")
}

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

func dash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

// anyHistory tells whether any question of a run was asked with a history (WithHistory).
func anyHistory(results []Result) bool {
	for _, r := range results {
		if r.History {
			return true
		}
	}
	return false
}
