package investigate

import (
	"encoding/json"
	"slices"
	"testing"
)

// gapLines is a report's gaps as text: the model's, then the platform's in words.
func gapLines(gaps []string, system []Gap) []string {
	out := slices.Clone(gaps)
	for _, g := range system {
		out = append(out, GapText(g))
	}
	return out
}

// GapText gives whoever reads a report as text (the evaluation's judge) the gaps word for word as
// they were written into gaps before they had codes, also when read back from the database.
func TestGapTextIsTheOldWording(t *testing.T) {
	fromDB := func(params map[string]any) map[string]any {
		raw, _ := json.Marshal(params)
		var out map[string]any
		_ = json.Unmarshal(raw, &out)
		return out
	}
	for _, c := range []struct {
		gap  Gap
		want string
	}{
		{Gap{Code: "tools_missing"}, "有一组工具当时不可用"},
		{Gap{Code: "group_unaccounted", Params: fromDB(map[string]any{"count": 3})}, "融合分析不完整：有 3 个故障组成员调查没有交代，已记为判断不了"},
		{Gap{Code: "outside_unaccounted", Params: map[string]any{"count": 12}}, "12 条组外同期告警未完成评估"},
		{Gap{Code: "version_trace", Params: fromDB(map[string]any{"looked": 20})}, "版本追溯：已追溯 20 个版本区间，未继续（自动调查里没有人确认）；可在控制台对话里接着追溯"},
		{Gap{Code: "draft_rejected", Params: map[string]any{"detail": "evidence[0].ref 不存在"}}, "报告草稿未通过校验：evidence[0].ref 不存在"},
		{Gap{Code: "late_clues", Params: fromDB(map[string]any{"clues": []string{"ops：看 DNS", "dev：刚发版"}})}, "调查结束后才收到、没来得及用上的补充线索：ops：看 DNS；dev：刚发版"},
	} {
		if got := GapText(c.gap); got != c.want {
			t.Errorf("%s: %q, want %q", c.gap.Code, got, c.want)
		}
	}
	for _, code := range GapCodes() {
		if GapText(Gap{Code: code}) == "" {
			t.Errorf("gap code %q has no Chinese text", code)
		}
	}
}
