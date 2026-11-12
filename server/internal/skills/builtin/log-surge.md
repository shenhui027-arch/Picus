---
name: 日志突增分析
description: "日志量或错误日志突然增多时，找出是哪个服务、哪类信息，以及它从什么时候开始。"
category: 日志
tools: [query_logql, query_promql, query_traces, query_incidents, search_knowledge]
---
## 适用场景
日志存储增长异常、错误日志告警，或发现某段时间日志量明显高于平时。

## 步骤
1. 用 `query_logql` 按服务看日志速率：`sum by (service_name) (rate({service_name=~".+"}[5m]))`，找出突增的服务和起点。
2. 对该服务只看错误：`sum(rate({service_name="<服务>"} | detected_level="error" [5m]))`，判断增的是错误，还是普通信息日志。
3. 取样内容：`{service_name="<服务>"} | detected_level="error"`，归纳最多的两三种信息，注意是否是同一个异常在循环重试。
4. 用 `query_promql` 对照同一服务的错误率：`sum(rate(traces_spanmetrics_calls_total{service="<服务>",status_code="STATUS_CODE_ERROR"}[5m]))`，看日志突增是否伴随业务错误。
5. 有需要时用 `query_traces` 取一两条出错的调用链，确认触发点。
6. 用 `query_incidents` 看起点前后的发布与告警，并用 `search_knowledge` 搜这些错误信息。

## 判断依据
- 错误日志与错误率同时上升：真实故障，转入服务错误率排查。
- 只有日志量涨、错误率平稳：调试日志未关，或某处循环打印。
- 日志中同一异常反复出现：重试风暴，要找它依赖的下游。
- 数据缺失时说明缺失，不推断原因。

## 需要人来做的后续
调整日志级别、限流日志、清理存储都会改动环境，只作建议，需走审批或工单。
