package investeval

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"picus/internal/investigate"
	"picus/internal/llm"
)

// RulesModel is the name of the rule baseline: a stand-in for a model that adopts the algorithm's
// first candidate as it is, without any further query. It needs no service and costs nothing, so it
// is what an evaluation runs without a model key, and the baseline a model is compared with: a
// model that does worse than it adds nothing to the algorithm.
const RulesModel = "rules"

// NewRules returns the rule baseline as a model client.
func NewRules() llm.Client { return rules{} }

type rules struct{}

var candidatesHeader = regexp.MustCompile(`工具 get_rca_candidates 的(结果|结论)（引用号 (E[0-9]+)；[^）]*）：\n`)

// Chat answers the first turn with a submit_report built from the prefetched candidates, and any
// later turn (the report was sent back) with an inconclusive report.
func (rules) Chat(ctx context.Context, req llm.Request, _ func(string)) (llm.Response, error) {
	if err := ctx.Err(); err != nil {
		return llm.Response{}, err
	}
	var all strings.Builder
	for _, m := range req.Messages {
		all.WriteString(m.Text)
		all.WriteByte('\n')
	}
	text := all.String()
	last := req.Messages[len(req.Messages)-1]
	report := map[string]any{"conclusion": "inconclusive", "gaps": []string{"规则基线：算法没有给出可采用的候选"}}
	if last.Role == llm.RoleTool && last.IsError {
		report["gaps"] = []string{"规则基线：提交的报告未通过校验"}
	} else if loc := lastMatch(candidatesHeader, text); loc != nil {
		form, ref := text[loc[2]:loc[3]], text[loc[4]:loc[5]]
		var out struct {
			Verdict    string `json:"verdict"`
			Candidates []struct {
				ID     string `json:"id"`
				Object string `json:"object"`
			} `json:"candidates"`
		}
		if form == "结果" {
			_ = json.NewDecoder(strings.NewReader(text[loc[1]:])).Decode(&out)
		}
		switch {
		case out.Verdict == "candidates" && len(out.Candidates) > 0:
			top := out.Candidates[0]
			var ruledOut []map[string]string
			for _, c := range out.Candidates[1:min(len(out.Candidates), 5)] {
				ruledOut = append(ruledOut, map[string]string{"candidate": c.ID, "reason": "规则基线只采用排第一的候选"})
			}
			report = map[string]any{
				"conclusion": "root_cause", "candidate": top.ID,
				"root_cause": fmt.Sprintf("%s 是根因候选里排第一的对象", top.Object),
				"refutation": fmt.Sprintf("规则基线没有另做查询，没有推翻排第一的候选 %s", top.ID),
				"ruled_out":  ruledOut,
				"evidence":   []map[string]string{{"ref": ref, "finding": fmt.Sprintf("根因候选把 %s 排在第一（%s）", top.Object, top.ID)}},
				"gaps":       []string{"规则基线没有核对候选的证据"},
			}
		case out.Verdict != "":
			report["gaps"] = []string{fmt.Sprintf("规则基线：根因候选的判定是 %s，没有可采用的候选", out.Verdict)}
		}
	}
	args, _ := json.Marshal(report)
	return llm.Response{
		ToolCalls:  []llm.ToolCall{{ID: fmt.Sprintf("rules_%d", len(req.Messages)), Name: investigate.SubmitName, Arguments: args}},
		StopReason: llm.StopToolUse,
	}, nil
}

func lastMatch(re *regexp.Regexp, text string) []int {
	all := re.FindAllStringSubmatchIndex(text, -1)
	if len(all) == 0 {
		return nil
	}
	return all[len(all)-1]
}
