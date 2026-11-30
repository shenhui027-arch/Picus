package investigate

import (
	"cmp"
	"slices"

	"picus/internal/agent"
	"picus/internal/agenttools"
)

func algorithmRequest(setup Setup) agent.Request {
	setup.Followup, setup.SkillRoute, setup.ProposeActions = nil, nil, false
	setup.Tools = slices.DeleteFunc(slices.Clone(setup.Tools), func(t agent.Tool) bool {
		switch t.Name {
		case overviewTool, candidatesTool, concurrentTool, agenttools.RecentChangesName:
			return false
		}
		return true
	})
	req := NewRequest(setup)
	req.PrefetchOnly, req.NoDelegation, req.Final = true, true, nil
	return req
}

func algorithmOutcome(res agent.Result, steps []agent.Step, reason string) outcome {
	text := "调查模型不可用。恢复后可以重新分析"
	if reason == "no_model" {
		text = "尚未配置调查模型。配置后可以重新分析"
	}
	out := outcome{status: StatusInconclusive, reasonCode: reason, reason: text}
	fromDraft(&out, steps)
	out.topObject, _ = ComparedCandidates(steps)
	for _, step := range steps {
		if isCandidatesCall(step) && step.Span != nil {
			out.windowStart, out.windowEnd = &step.Span.Start, &step.Span.End
		}
		if step.Kind == agent.StepTool && step.Status == agent.StepError {
			out.gaps = append(out.gaps, step.Name+"："+cmp.Or(step.Error, step.Summary))
		}
	}
	if res.Status == agent.StatusLimit {
		out.gaps = append(out.gaps, "取证达到运行上限，部分查询可能未完成")
	}
	return out
}
