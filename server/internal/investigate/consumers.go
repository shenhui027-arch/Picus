package investigate

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"

	"picus/internal/agent"
	"picus/internal/auth"
)

// ConsumerCheckName is the recorded name of the prefetch that looks for Kafka consumer groups that
// lost every member during the fault: the downstream a stopped consumer leaves behind (its backlog
// grows, the data it carries goes unprocessed), which neither traces nor the topology show.
const ConsumerCheckName = "consumer_group_check"

// consumerLagQuery is the backlog of each consumer group while it has no member, for the groups that
// had one within the hour before: a consumer that went away, not a group long out of use.
const consumerLagQuery = `sum by (consumergroup, topic) (kafka_consumergroup_lag_sum)` +
	` and on (consumergroup) (max by (consumergroup) (kafka_consumergroup_members) == 0)` +
	` and on (consumergroup) (max by (consumergroup) (max_over_time(kafka_consumergroup_members[1h])) > 0)`

// consumerPrefetch runs consumerLagQuery with the run's query_promql over the fault window; nil when
// the run has no query_promql.
func consumerPrefetch(tools []agent.Tool, window map[string]any) *agent.Prefetch {
	i := slices.IndexFunc(tools, func(t agent.Tool) bool { return t.Name == "query_promql" })
	if i < 0 {
		return nil
	}
	promql := tools[i]
	tool := &agent.Tool{
		Name: ConsumerCheckName, Category: "指标", Tags: []string{"Kafka", "消费组", "下游", "consumer group"},
		MinRole: promql.MinRole, ReadOnly: true, Schema: json.RawMessage(`{"type":"object"}`),
	}
	tool.Run = func(ctx context.Context, user auth.User, raw json.RawMessage) (agent.ToolResult, error) {
		var args map[string]any
		if err := json.Unmarshal(raw, &args); err != nil {
			return agent.ToolResult{}, err
		}
		args["query"] = consumerLagQuery
		inner, _ := json.Marshal(args)
		out, err := promql.Run(ctx, user, inner)
		if err != nil {
			return out, err
		}
		if out.Conclusion != "" {
			// Nothing found: one line for the model, the query's detail kept for people.
			out.Conclusion = fmt.Sprintf("消费组检查：%v 至 %v 没有 Kafka 消费组在这段时间掉光成员（也可能没有采集 kafka_exporter 的消费组指标），未见下游消费中断。",
				args["start"], args["end"])
			out.Summary = "没有消费组掉光成员"
			return out, nil
		}
		out.Content = "以下 Kafka 消费组在故障窗口内一度没有任何成员，序列是它们在无成员期间各主题的积压（条）：只有无成员的时刻才有点，序列开始之前没有点是因为那时还有成员，不是数据缺失。消费方离开后积压的增长就是下游受影响的范围，报告里应交代。\n" + out.Content
		return out, nil
	}
	raw, _ := json.Marshal(window)
	return &agent.Prefetch{Name: tool.Name, Arguments: raw, Tool: tool}
}
