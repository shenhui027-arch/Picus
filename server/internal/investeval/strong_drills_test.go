package investeval

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"picus/internal/agent"
	"picus/internal/investigate"
	"picus/internal/llm"
	"picus/internal/llm/llmtest"
)

func TestStrongDrillsReplayRootObject(t *testing.T) {
	drills, err := Drills()
	if err != nil {
		t.Fatal(err)
	}
	type observation struct {
		tool, args, finding string
	}
	// These are successful calls from the indicated strong2 attempts. Drills supplies the archived
	// response bodies. The real-model export contains calls and final reports, not tool bodies.
	for _, tc := range []struct {
		name, oldObject, oldCandidate, object, candidate, cause string
		attempt                                                 int
		calls                                                   []observation
		refutation                                              string
		related                                                 []int64
		payloadMarker                                           string
	}{
		{
			name: "h04-coordinator-quorum-lost", attempt: 1,
			oldObject: "zookeeper@node-1:2181", oldCandidate: "C1", object: "zookeeper", candidate: "C1",
			cause:         "node-1 和 node-3 上的容器先后被停止，ZooKeeper 集群失去多数，node-1 指标端口不可达。",
			related:       []int64{27, 28, 83, 84, 187, 188, 189, 190, 191},
			payloadMarker: `"host":"node-3"`,
			calls: []observation{
				{"get_restarts", `{"end":"2026-11-19T10:08:00+08:00","name":"zookeeper","start":"2026-11-19T09:30:00+08:00"}`, "node-1 和 node-3 分别于 10:02:33 和 10:06:36 停止。"}, // E6
			},
		},
		{
			name: "h11-consumer-lag-after-release", attempt: 1,
			oldObject: "settle", object: "settle-worker",
			cause:         "settle-worker 两个实例在 14:02 拉起后，消费速率下降而生产速率平稳，导致消费组 settle 积压。",
			refutation:    "消费组成员仍稳定，积压集中在消费服务处理能力下降。",
			payloadMarker: "Stable",
			calls: []observation{
				{"run_skill_tool", `{"args":{"group":"settle"},"host":"node-3","skill":"kafka-troubleshooting","tool":"consumer_group_state"}`, "消费组 Stable，有两个成员。"},                                  // E33
				{"query_promql", `{"lookback_minutes":90,"query":"sum by (topic) (rate(kafka_topic_partition_current_offset[5m]))"}`, "orders 的生产速率保持平稳。"},                                            // E9
				{"get_restarts", `{"lookback_minutes":90,"name":"settle"}`, "两个 settle-worker 实例在 14:02 前后先后拉起。"},                                                                                     // E12
				{"query_promql", `{"lookback_minutes":90,"query":"rate(kafka_consumergroup_current_offset{consumergroup=\"settle\",topic=\"orders\"}[5m])"}`, "settle 的每分区消费速率从约 140 条/秒降至约 30 条/秒。"}, // E16
			},
		},
		{
			name: "h12-coordinator-slow-leader-disk", attempt: 2,
			oldObject: "zookeeper@node-2:7000", oldCandidate: "C1", object: "node-2",
			cause:         "node-2 的磁盘 I/O 饱和拖慢同机 ZooKeeper 的事务日志刷盘，node-1 上的请求随之积压。",
			refutation:    "ZooKeeper 的刷盘变慢是同一主机磁盘繁忙的表现。",
			related:       []int64{238},
			payloadMarker: `"common_labels":{"host":"node-2"`,
			calls: []observation{
				{"query_logql", `{"limit":5,"lookback_minutes":10,"query":"{service_name=\"zookeeper\"}"}`, "日志源为 node-2，持续出现 fsync 耗时过长。"},             // E13
				{"query_promql", `{"lookback_minutes":40,"query":"rate(node_disk_io_time_seconds_total[5m])"}`, "node-2 的磁盘 I/O 利用率接近 98%，另外两台主机保持平稳。"}, // E9
				{"query_promql", `{"lookback_minutes":40,"query":"rate(node_disk_written_bytes_total[5m])"}`, "node-2 的写入速率升至约 26.7 MB/s。"},             // E11
			},
		},
	} {
		t.Run(fmt.Sprintf("%s/strong2-attempt-%d", tc.name, tc.attempt), func(t *testing.T) {
			i := slices.IndexFunc(drills, func(s Scenario) bool { return s.Name == tc.name })
			if i < 0 {
				t.Fatal("missing drill")
			}
			calls := make([]llm.ToolCall, 0, len(tc.calls))
			for i, c := range tc.calls {
				calls = append(calls, llmtest.Call(fmt.Sprintf("observation-%d", i), c.tool, c.args))
			}
			for _, draft := range []struct {
				name, object, candidate, verdict string
				points                           float64
			}{
				{"strong2-object", tc.oldObject, tc.oldCandidate, VerdictPartial, 0.5},
				{"root-object", tc.object, tc.candidate, VerdictHit, 1},
			} {
				t.Run(draft.name, func(t *testing.T) {
					model := llmtest.NewFunc(func(turn int, req llm.Request) llmtest.Step {
						if turn == 0 {
							return llmtest.Tools(calls...)
						}
						refs := make(map[string]string, len(calls))
						for _, msg := range req.Messages {
							if msg.Role == llm.RoleTool && !msg.IsError {
								header, _, _ := strings.Cut(msg.Text, "]")
								refs[msg.ToolCallID] = strings.TrimPrefix(header, "[")
							}
						}
						evidence := make([]investigate.Evidence, 0, len(calls))
						for i, call := range calls {
							ref := refs[call.ID]
							if ref == "" {
								return llmtest.Fail(fmt.Errorf("missing observation: %s %s", call.Name, call.Arguments))
							}
							evidence = append(evidence, investigate.Evidence{Ref: ref, Finding: tc.calls[i].finding})
						}
						check := investigate.RefutationCheck{Check: "核对同窗观测与因果对象", Result: "held", Refs: []string{evidence[0].Ref}}
						report := map[string]any{
							"conclusion": "root_cause", "object": draft.object, "candidate": draft.candidate,
							"root_cause": tc.cause, "evidence": evidence,
						}
						if draft.candidate == "" {
							check.Result = "refuted"
							report["ruled_out"] = []investigate.RuledOut{{Candidate: "C1", Reason: tc.refutation + " [" + evidence[0].Ref + "]"}}
						}
						report["refutation_checks"] = []investigate.RefutationCheck{check}
						if len(tc.related) != 0 {
							related := make([]map[string]any, 0, len(tc.related))
							for _, id := range tc.related {
								related = append(related, map[string]any{"incident_id": id, "relation": investigate.RelationUnknown, "reason": "未核对该告警对象的同窗指标"})
							}
							report["related"] = related
						}
						return llmtest.Tools(llmtest.Call("submit", investigate.SubmitName, report))
					})
					var steps []agent.Step
					r := RunOne(t.Context(), drills[i], Options{Model: model, ModelName: "scripted", onSteps: func(_ agent.Result, observed []agent.Step) {
						steps = observed
					}})
					if r.Error != "" || r.Report == nil || r.Report.Status != investigate.StatusAwaitingReview ||
						r.Report.Object != draft.object || r.Score.Verdict != draft.verdict || r.Score.Points != draft.points || !r.Score.EvidenceValid {
						t.Fatalf("replay: error=%q report=%+v score=%+v calls=%+v", r.Error, r.Report, r.Score, r.Calls)
					}
					if len(r.Report.Evidence) == 0 || !slices.ContainsFunc(steps, func(st agent.Step) bool {
						return st.Ref == r.Report.Evidence[0].Ref && strings.Contains(st.ResultContent(), tc.payloadMarker)
					}) {
						t.Fatalf("key recorded observation missing from quoted result: %q", tc.payloadMarker)
					}
					// Old fixtures can lack Targets/Span. The existing repeated-draft waiver only
					// permits the unverified refutation, and never changes the object or score.
					for _, call := range r.Calls {
						if call.Status == "error" && !(draft.candidate == "" && call.Tool == investigate.SubmitName && strings.HasPrefix(call.Error, "排除第一候选 C1 的理由要带证据")) {
							t.Fatalf("unexpected rejection: %+v", call)
						}
					}
				})
			}
		})
	}
}
