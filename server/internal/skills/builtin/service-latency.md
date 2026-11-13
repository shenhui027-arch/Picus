---
name: 接口延迟升高排查
description: "服务响应变慢时，找出是哪个接口、哪个下游或哪台实例拖慢了延迟。"
category: 服务
tools: [get_service_overview, query_promql, log_overview, log_samples, query_logql, query_traces, get_trace, query_devices, get_topology, search_knowledge]
---
## 适用场景
服务 P99 或平均延迟升高、用户感觉变慢，但不一定伴随报错。

## 步骤
1. 用 `get_service_overview` 看 P99、请求量和实例数，判断是延迟升了，还是请求量猛增。
2. 用 `query_promql` 看 P99 随时间变化：`histogram_quantile(0.99, sum by (le) (rate(traces_spanmetrics_latency_bucket{service="<服务>",span_kind="SPAN_KIND_SERVER"}[5m])))`，再加 `by (le, span_name)` 找最慢的接口。
3. 对比请求量：`sum(rate(traces_spanmetrics_calls_total{service="<服务>",span_kind="SPAN_KIND_SERVER"}[5m]))`，量涨延迟涨多半是容量不足。
4. 用 `query_traces` 取最慢的调用链，用 `get_trace` 看耗时花在哪个 span：本服务自身、数据库，还是某个下游。
5. 用 `query_devices` 查服务所在主机，再用 `query_promql` 看 `node_load5` 和 `1 - node_memory_MemAvailable_bytes / node_memory_MemTotal_bytes`，排除资源饱和。
6. 用 `log_overview`（`service` 填该服务）看它和上下游有没有新出现或突增的超时、重试、连接池耗尽类模板——延迟问题的线索常是 warn 而不是 error；按关键字找时用 `query_logql`：`{service_name="<服务>"} |~ "(?i)timeout|retry|pool"`。
7. 如果可用，用 `get_topology` 看下游，对最慢的下游重复第 2 步。

## 判断依据
- 慢在某个下游 span：根因在下游或网络。
- 慢在本服务自身且主机负载高：资源饱和或代码热点。
- 只有个别实例慢：该实例所在主机或配置有问题。

## 需要人来做的后续
扩容、重启、调整超时与连接池、回滚都会改动环境，只作建议，需走审批或工单。
