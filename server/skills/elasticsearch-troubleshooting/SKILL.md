---
name: elasticsearch-troubleshooting
description: "Elasticsearch 或 OpenSearch 集群 red、yellow、分片 UNASSIGNED，或达到磁盘水位时，查分配原因、只读块和恢复进度，定位主分片或副本及对应节点。写入或搜索变慢时核对线程池 rejected、队列、GC 和熔断，索引滚动、保留或快照停滞时查 ILM、ISM、SLM 与快照仓库。"
compatibility: "elasticsearch >=7.17 <7.18 || >=8.19 <8.20 || >=1.3 <1.4 || >=2.19 <2.20"
metadata:
  category: "数据服务"
  description.en: "When Elasticsearch or OpenSearch goes red/yellow, leaves shards UNASSIGNED, or hits disk watermarks, check allocation explain, read-only blocks, and recovery. Inspect thread pool rejections, queues, GC, circuit breakers for slowness, and ILM/ISM/SLM for stalled rollover or snapshots."
  description.zh-TW: "Elasticsearch 或 OpenSearch 叢集 red、yellow、分片 UNASSIGNED，或達到磁碟水位時，查分配原因、唯讀區塊和復原進度，定位主分片或副本及對應節點。寫入或搜尋變慢時核對執行緒池 rejected、佇列、GC 和熔斷，索引滾動、保留或快照停滯時查 ILM、ISM、SLM 與快照儲存庫。"
  title: "Elasticsearch 与 OpenSearch 故障排查"
  title.zh-TW: "Elasticsearch 與 OpenSearch 故障排查"
  title.en: "Elasticsearch and OpenSearch troubleshooting"
  picus-tools: "get_metric_capabilities query_promql log_overview log_samples get_topology query_devices get_restarts"
---

## 适用场景

先确认告警对应的 Edge、实例和时间窗。两个产品均登记为 `elasticsearch`，用 `run_skill_tool` 调目录操作，必要时指定 `connection`。从 `elasticsearch.info` 核对集群和版本。

## 步骤

按症状选首个操作，只在相应证据异常时沿该分支深入。

| 症状 | 首选操作和判断 |
|---|---|
| 集群红黄、分片未分配 | `elasticsearch.cluster_health` 看主分片、未分配和延迟分配数。黄色是副本未分配，单节点有副本时通常如此。红色优先看主分片。用 `elasticsearch.unhealthy_indices` 与 `elasticsearch.cat_shards` 定位，`elasticsearch.alloc_explain` 解释服务端选中的未分配分片。全绿时返回 400 和 `there are no unassigned shards`，表示无分片可解释。 |
| 节点或磁盘压力 | `elasticsearch.cat_nodes` 查看堆、CPU、节点角色和版本，`elasticsearch.cat_allocation` 看磁盘水位，结合 `elasticsearch.cluster_settings` 和 `elasticsearch.cluster_blocks` 核对分配停用、洪水位与只读块。分配表里的 UNASSIGNED 是汇总行。高 RAM 占用可能来自页缓存。 |
| 写入慢、查询慢或拒绝 | `elasticsearch.cat_thread_pool` 按池看队列和拒绝，`elasticsearch.nodes_stats` 看旧生代 GC、熔断和 fd，`elasticsearch.nodes_stats_indices` 看索引、搜索和合并。累计拒绝、GC 时间等用两次采样的增量。确需定位 CPU 时才调用一次 `elasticsearch.hot_threads`。 |
| 恢复或集群管理积压 | `elasticsearch.cat_recovery` 查进行中的恢复，`elasticsearch.pending_tasks` 查集群状态队列，`elasticsearch.tasks` 查长任务，`elasticsearch.cat_master` 多次采样看主节点切换。空恢复列表表示采样时没有活动恢复。 |
| 索引增长、合并或滚动异常 | `elasticsearch.cat_indices` 看大小与删除数，`elasticsearch.cat_segments` 指定索引看段，`elasticsearch.cat_templates` 查旧式模板顺序，`elasticsearch.cat_aliases` 核对写别名。混合升级用 `elasticsearch.cluster_stats`、`elasticsearch.nodes_info` 和 `elasticsearch.cat_plugins` 检查版本一致性。 |
| 生命周期或快照卡住 | Elasticsearch 用 `elasticsearch.ilm_status`、`elasticsearch.ilm_explain`、`elasticsearch.slm_status`、`elasticsearch.slm_policy`，OpenSearch 用 `elasticsearch.ism_explain`。检查策略、阶段、失败步骤与原因。再用 `elasticsearch.snapshot_repos`、`elasticsearch.snapshots`（填仓库名）、`elasticsearch.snapshot_running` 看仓库、最近快照和在途状态。 |

## 诊断入口和版本差异

`elasticsearch_get` 仅发 GET 至登记的 HTTP(S) 地址。根路径 `/` 可确认版本。CAT 需带白名单的 `h`、`format=json`、`bytes=b` 和 `s`。例如 `/_cat/shards` 的 `s=state` 让 UNASSIGNED 排在最前。CAT 没有服务端行数上限，由 Edge 截断。节点和集群接口使用规定的 `filter_path`，任务使用 `detailed=false`。需要细化时可限定索引或仓库，禁止业务文档读取、映射全量和详细任务描述。

- `version.number` 与 `version.distribution` 决定版本和 `flavor`。探测不到 OpenSearch 标记的 Elasticsearch 响应使用 `elasticsearch`。OpenSearch 2.19 的主节点也能用 `elasticsearch.cat_master`，管理节点称为 cluster manager。
- Elasticsearch 7.17 的 ILM 查询默认取失败项，8.19 用指定索引的阶段信息。8.19 可先看 `elasticsearch.health_report`，再查对应子系统。OpenSearch 2.19 可用 `elasticsearch.search_backpressure` 查看搜索背压，`monitor_only` 表示监测模式。
- 401/403 核对登记的 Basic 认证和监控权限。Elasticsearch 实测账号用集群 `monitor`、`read_ilm`、`read_slm`、`monitor_snapshot` 及索引 `monitor`、`view_index_metadata`。接口不受该版本支持时换目录中的同类操作。使用 OpenSearch 安全插件或 Elasticsearch API Key 时，按登记方式核实认证和权限。

## 判断依据

- yellow 且未分配的是单节点上的副本时，结合副本数与可调度节点判断影响。
- 线程池拒绝和失败需按故障窗口做差，分配原因要与节点水位和过滤器相互印证。
- 目标集群为 green 且无未分配分片时，只记录本次分配检查正常，结束分配分支。

## 需要人来做的后续

由人核实磁盘配额、节点角色、快照存储与授权。调整分片分配、重试或更改策略前走审批。

## 参考

- [Elastic Cat API](https://www.elastic.co/guide/en/elasticsearch/reference/7.17/cat.html)、[allocation explain](https://www.elastic.co/guide/en/elasticsearch/reference/7.17/cluster-allocation-explain.html)、[Health API](https://www.elastic.co/guide/en/elasticsearch/reference/8.19/health-api.html)。
- [OpenSearch 节点统计](https://opensearch.org/docs/latest/api-reference/nodes-apis/nodes-stats/)、[ISM API](https://opensearch.org/docs/latest/im-plugin/ism/api/)。
