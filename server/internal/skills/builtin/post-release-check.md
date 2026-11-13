---
name: 发布后健康检查
description: "服务发布或变更之后，对比前后的错误率、延迟和新增错误，判断这次发布是否健康。"
category: 发布
tools: [get_service_overview, query_promql, log_overview, log_samples, query_logql, query_traces, get_trace, query_incidents, search_knowledge]
---
## 适用场景
服务刚发布、升级或改过配置，需要确认没有引入错误率、延迟或新报错的回退。需要先知道发布的服务名和大致发布时间。

## 步骤
1. 用 `get_service_overview` 看该服务现在的请求量、错误率、P99 和实例数，记下数字。
2. 用 `query_promql` 对比发布前后各 30 分钟的错误率：`sum(rate(traces_spanmetrics_calls_total{service="<服务>",status_code="STATUS_CODE_ERROR"}[5m])) / sum(rate(traces_spanmetrics_calls_total{service="<服务>"}[5m]))`。
3. 同样对比延迟：`histogram_quantile(0.99, sum by (le) (rate(traces_spanmetrics_latency_bucket{service="<服务>",span_kind="SPAN_KIND_SERVER"}[5m])))`。
4. 用 `log_overview` 找发布后才出现的新错误：`service` 填该服务，`start` 填发布时间，`baseline_start`、`baseline_end` 填发布前同样长的一段；`change` 为 new 的模板就是发布后才有的，surge 的是变多的。可疑的用 `log_samples` 取原文。
5. 用 `query_traces` 取发布后的错误调用链，用 `get_trace` 看失败发生在本服务还是下游。
6. 用 `query_incidents` 看同期是否新增了涉及该服务及其上下游的告警。
7. 用 `search_knowledge` 查本服务的发布说明或回滚手册。

## 判断依据
- 错误率或 P99 在发布时刻前后明显抬升并持续：发布有回退风险。
- 只有一个接口异常：问题限于某个改动点。
- 实例数少于预期，或新实例反复出错：启动或配置问题。
- 前后对比数据不足：说明缺失，结论写成「暂无异常迹象」而不是「健康」。

## 需要人来做的后续
回滚、扩容、调整配置都会改动环境，只作建议，需走审批或工单。
