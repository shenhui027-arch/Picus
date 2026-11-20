package investeval

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"picus/internal/investigate"
	"picus/internal/llm"
)

// Judgement is what a model judging the report said of its wording: a supplement to the
// deterministic score, never part of it.
type Judgement struct {
	Score   int    `json:"score"` // 1 (unfounded or misleading) to 5 (sound and clearly argued); 0 when the judge failed
	Comment string `json:"comment"`
	Error   string `json:"error,omitempty"`
	// Usage is what the call of the judge cost, as the service reported it; nil when it failed
	// before answering.
	Usage *Cost `json:"usage,omitempty"`
}

// Cost is the token use of one model call.
type Cost struct {
	InputTokens     int `json:"input_tokens"` // cached input included
	OutputTokens    int `json:"output_tokens"`
	CacheReadTokens int `json:"cache_read_tokens"`
}

func cost(resp llm.Response) *Cost {
	c := &Cost{InputTokens: resp.Usage.InputTokens, OutputTokens: resp.Usage.OutputTokens}
	if resp.Usage.CacheRead != nil {
		c.CacheReadTokens = *resp.Usage.CacheRead
	}
	return c
}

const judgePrompt = `你是事件调查报告的评审。给你一个故障场景的真值和一份调查报告，评价报告文字的合理性：结论是否与真值一致、推理是否连贯、依据是否支撑结论、有没有把症状当根因、缺口写得是否诚实。
只输出一个 JSON 对象，不要输出其它内容：{"score": 1 到 5 的整数, "comment": "一两句理由"}。5 表示结论正确且论证清楚，1 表示结论错误或论证站不住。`

// judge asks the judge model for a Judgement; a failure is recorded, not fatal.
func judge(ctx context.Context, model llm.Client, s Scenario, r investigate.Report, sc *Score) *Judgement {
	truth := map[string]any{"expect": s.Truth.Expect, "objects": s.Truth.Objects, "partial": s.Truth.Partial,
		"rejected": s.Truth.Rejected, "change": s.Truth.Change, "note": s.Truth.Note}
	gaps := slices.Clone(r.Gaps)
	for _, gap := range r.SystemGaps {
		text := investigate.GapText(gap)
		if gap.Code == "tools_missing" {
			gaps = append([]string{text}, gaps...)
		} else {
			gaps = append(gaps, text)
		}
	}
	report := map[string]any{"status": r.Status, "root_cause": r.RootCause, "no_fault": r.NoFault, "object": r.Object, "refutation": r.Refutation,
		"evidence": r.Evidence, "gaps": gaps, "reason": r.Reason}
	prompt := judgePrompt
	if s.Truth.Stop != "" {
		truth["stop"] = s.Truth.Stop
		prompt += `
真值含 stop 时，在同一个 JSON 对象里加 "stop"。只判断根因对象的停止方式：manual 指人或工具主动停掉，abnormal 指对象非预期退出，例如意外信号终止或因内存不足退出。人或工具发起的停机即使用了信号也算 manual。报告判断与真值吻合写 "ok"，明确判断不符写 "wrong"，没有判断或写明未知写 "unknown"。`
	}
	hasTimeline := !s.Truth.Down.IsZero() || !s.Truth.Up.IsZero()
	if hasTimeline {
		if !s.Truth.Down.IsZero() {
			truth["down"] = s.Truth.Down
		}
		if !s.Truth.Up.IsZero() {
			truth["up"] = s.Truth.Up
		}
		truth["now"] = s.Now.In(s.Location())
		report["window_start"], report["window_end"] = r.WindowStart, r.WindowEnd
		prompt += `
真值含 down 或 up 时，在同一个 JSON 对象里加 "timeline"。只核对真值给出的故障起止时间，把时间转成同一时区比较。以报告对根因对象故障起止的陈述为准，问题时间窗只有明确表示故障起止时才算。每处相差不超过 2 分钟算吻合，任一处明确超出写 "wrong"。缺少应核对的时间或报告写未确认时写 "unknown"。如果 up 晚于开查时刻 now，未写恢复时间或写恢复未确认可略过该项。其余应核对项都吻合时写 "ok"。`
	}
	t, _ := json.Marshal(truth)
	rep, _ := json.Marshal(report)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	resp, err := model.Chat(ctx, llm.Request{System: prompt, Messages: []llm.Message{{Role: llm.RoleUser,
		Text: fmt.Sprintf("场景：%s\n真值：%s\n报告：%s", s.Kind, t, rep)}}}, nil)
	if err != nil {
		return &Judgement{Error: err.Error()}
	}
	text := strings.TrimSpace(resp.Text)
	if i, j := strings.Index(text, "{"), strings.LastIndex(text, "}"); i >= 0 && j > i {
		text = text[i : j+1]
	}
	var out struct {
		Judgement
		Stop     string `json:"stop"`
		Timeline string `json:"timeline"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil || out.Score < 1 || out.Score > 5 {
		return &Judgement{Error: "评审模型的回答不是要求的 JSON：" + firstLine(resp.Text, 200), Usage: cost(resp)}
	}
	// A judgment the judge left out or garbled counts as unknown, so that a run is not the better for it.
	judged := func(v string) string {
		if v == "ok" || v == "wrong" {
			return v
		}
		return "unknown"
	}
	if s.Truth.Stop != "" {
		sc.Stop = judged(out.Stop)
	}
	if hasTimeline {
		sc.Timeline = judged(out.Timeline)
	}
	out.Usage = cost(resp)
	return &out.Judgement
}
