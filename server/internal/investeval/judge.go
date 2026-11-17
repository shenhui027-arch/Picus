package investeval

import (
	"context"
	"encoding/json"
	"fmt"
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
}

const judgePrompt = `你是事件调查报告的评审。给你一个故障场景的真值和一份调查报告，评价报告文字的合理性：结论是否与真值一致、推理是否连贯、依据是否支撑结论、有没有把症状当根因、缺口写得是否诚实。
只输出一个 JSON 对象，不要输出其它内容：{"score": 1 到 5 的整数, "comment": "一两句理由"}。5 表示结论正确且论证清楚，1 表示结论错误或论证站不住。`

// judge asks the judge model for a Judgement; a failure is recorded, not fatal.
func judge(ctx context.Context, model llm.Client, s Scenario, r investigate.Report) *Judgement {
	truth := map[string]any{"expect": s.Truth.Expect, "objects": s.Truth.Objects, "partial": s.Truth.Partial,
		"rejected": s.Truth.Rejected, "change": s.Truth.Change, "note": s.Truth.Note}
	report := map[string]any{"status": r.Status, "root_cause": r.RootCause, "no_fault": r.NoFault, "object": r.Object, "refutation": r.Refutation,
		"evidence": r.Evidence, "gaps": r.Gaps, "reason": r.Reason}
	t, _ := json.Marshal(truth)
	rep, _ := json.Marshal(report)
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	resp, err := model.Chat(ctx, llm.Request{System: judgePrompt, Messages: []llm.Message{{Role: llm.RoleUser,
		Text: fmt.Sprintf("场景：%s\n真值：%s\n报告：%s", s.Kind, t, rep)}}}, nil)
	if err != nil {
		return &Judgement{Error: err.Error()}
	}
	text := strings.TrimSpace(resp.Text)
	if i, j := strings.Index(text, "{"), strings.LastIndex(text, "}"); i >= 0 && j > i {
		text = text[i : j+1]
	}
	var out Judgement
	if err := json.Unmarshal([]byte(text), &out); err != nil || out.Score < 1 || out.Score > 5 {
		return &Judgement{Error: "评审模型的回答不是要求的 JSON：" + firstLine(resp.Text, 200)}
	}
	return &out
}
