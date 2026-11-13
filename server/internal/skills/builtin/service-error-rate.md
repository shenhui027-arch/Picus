---
name: 服务错误率升高排查
description: "某个服务的错误率升高时，定位是哪个接口、哪个下游或哪类错误造成的。"
category: 服务
tools: [get_service_overview, query_promql, log_overview, log_samples, query_logql, query_traces, get_trace, query_incidents, get_topology, search_knowledge]
---
## 适用场景
服务的错误率告警，或用户反馈接口报错增多。先确认服务名和错误开始的大致时间。

## 步骤
1. 用 `get_service_overview` 看服务现状：请求量、错误率、P99、实例数，确认错误率确实在升。
2. 用 `query_promql` 看错误随时间的变化：`sum(rate(traces_spanmetrics_calls_total{service="<服务>",status_code="STATUS_CODE_ERROR"}[5m]))`，找到抬升的起点，再按 `by (span_name)` 拆开，看是哪个接口。
3. 用 `log_overview`（`service` 填该服务，会连同它的上下游一起看）看错误内容：哪些模板新出现、哪些突增、分别在哪个服务上、谁最先出现；排在前面的常是症状，行数少但更早出现在下游的更可能是原因。用 `log_samples` 取原文和 trace_id。
4. 用 `query_traces` 取这个时段的错误调用链，用 `get_trace` 看是本服务出错，还是调用下游时失败。
5. 如果可用，用 `get_topology` 查它的上下游，再对可疑的下游重复第 1、2 步。
6. 用 `query_incidents` 看起点前后是否有发布、告警或基础设施事件。
7. 用 `search_knowledge` 搜出现的错误信息，看是否有已知处理办法。

## 判断依据
- 错误集中在一个接口：多半是那条路径的代码、数据或依赖问题。
- 调用链里错误发生在下游 span：根因在下游，不在本服务。
- 起点与发布或告警时间吻合：以该变更为首要嫌疑。
- 错误信息、调用链都取不到：说明缺失，不要猜测原因。

## 需要人来做的后续
回滚、限流、重启实例、扩容都会改动环境，只作建议，需走审批或工单。
