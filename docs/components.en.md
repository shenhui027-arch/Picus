# Supported components and versions

[README](../README.en.md)

Edge ships with 33 component catalogs and 510 read-only operations. The table lists the 28 catalogs and 371 operations with complete container test records (including derivatives such as MariaDB, Percona, Valkey and OpenSearch). "Tested versions" are the versions on which every variant of every catalog operation was run against a real container and passed; versions that were not tested are not listed, and outside the verified range the model falls back to a diagnostic query (which is subject to the same read-only policy). The full coverage list, sources and exclusions are in [Skill tool boundaries](设计/技能工具边界.md) (Simplified Chinese).

| Component | Operations | Tested versions | Coverage and boundary |
|---|--:|---|---|
| MySQL / MariaDB / Percona / Galera | 20 | MySQL 5.7, 8.0, 8.4, 9.7, 26.7; MariaDB 10.6, 11.4; PXC 8.0; MySQL 8.4 Group Replication (single member) | connections, slow queries and sessions, lock waits and deadlocks, replication, buffer pool, tablespaces, key settings; Galera cluster state |
| PostgreSQL | 20 | 13, 16 (with cascaded standby), 17, 18 | connections, locks, replication (primary and standby variants), slow statements, bloat and vacuum |
| TiDB | 11 | 7.5, 8.5 | cluster state, hotspots, deadlocks, slow queries |
| TiDB PD | 8 | 7.5, 8.5 | stores, regions, schedulers, hotspots (path allow-list) |
| StarRocks | 13 | 3.3, 4.0 | query queue and running queries, loads, tablets, node state |
| ClickHouse | 29 | 22.8, 25.8 | allow-listed system tables: queries, merges, replication queue, disks, metrics (server-side readonly is unreliable, so Picus enforces the boundary with a SQL allow-list) |
| ProxySQL | 4 | 2.7 | allow-listed stats / monitor tables; credential and reset tables are refused |
| MySQL Router (REST) | 16 | 8.0.32, 8.4.10, 9.5.0 | process, routes, metadata, connection pools |
| Orchestrator | 38 | 3.1.4, 3.2.4 | topology, replication, recovery state; GET paths that mutate state are excluded |
| Redis / Valkey | 22 | Redis 6, 7, 8 (with cluster); Valkey 8.1, 9.0 | memory and eviction, slow commands, clients, replication, persistence, ACL log; commands that read business keys are refused |
| Kafka | 13 | 3.7 (ZooKeeper mode), 3.9 (KRaft), 4.1 | brokers, controller, topics and partitions, ISR, consumer-group lag; only fixed read-only admin requests, no request that reads messages |
| RabbitMQ | 25 | 3.8, 3.12, 4.1 | nodes, queues, connections, alarms and health checks; messages are never fetched |
| ZooKeeper | 2 | 3.9 | four-letter-word status |
| ZooKeeper AdminServer | 2 | 3.9 | fallback when only srvr is enabled |
| Elasticsearch / OpenSearch | 34 | ES 7.17, 8.19; OpenSearch 1.3, 2.19 | _cat, _cluster and _nodes admin routes with enforced column projection; _search is not allowed |
| nginx | 1 | 1.20, 1.28 | stub_status (including server_tokens off) |
| HAProxy | 3 | 2.2, 3.0, 3.1 | version header and stats page |
| Nacos | 18 | 1.4.7, 2.4.3, 3.0.3 | services, instances, clusters and health; configuration content is not read |
| Eureka | 9 | eureka-core 1.10 (Boot 2.7), 2.0 (Boot 3.3) | application and instance registration state (JSON / XML) |
| keepalived | 4 | 1.3.9, 2.2.8 | local read-only; no signals, no file writes; auth_pass and notify script arguments are masked |
| DolphinScheduler | 12 | 3.1.9, 3.2.2, 3.3.2 | workflows, task instances, worker heartbeats |
| Prometheus | 12 | 2.45, 3.5 | targets, rules, TSDB state, configuration (masked) |
| Alertmanager | 7 | 0.25, 0.28 | alerts, silence state, cluster members, notification failures; no silence writes, no reload |
| Grafana | 10 | 9.5, 11.0 | data source and dashboard metadata; data source proxy and credentials are not read |
| Loki | 9 | 2.9, 3.4 | readiness, rings, metrics and labels |
| Tempo | 9 | 2.3, 2.7 | readiness, rings, status and metrics |
| OpenTelemetry Collector | 6 | 0.96, 0.158 | own metrics and health |
| Docker | 14 | 20.10, 27.5 | local socket, GET allow-list; no exec, attach or environment variables, container details are projected through an allow-list |
| **Total** | **371** | | |

## Common boundaries

- Registered addresses only: the address is compared before DNS resolution, and a tool sent by the platform can only name a component and a connection.
- Read-only: SQL allows only SELECT, listed SHOW statements and EXPLAIN without ANALYZE; HTTP allows only registered read-only paths (GET does not imply read-only); anything that resets counters or changes state is refused.
- No business data; passwords, tokens and keys are masked; every call has timeout, row and byte limits.
- Every result carries the component, version and chosen variant; "empty result" is kept apart from "data source not enabled, cannot tell".
- After 3 consecutive failures on the same connection in one investigation, the gap is recorded instead of retrying.

## Not covered yet

- Doris: the test host does not meet the kernel parameter the BE needs, so the operations were not verified and are left out under the admission rule.
- The remaining 139 operations are in the catalog. Full container verification of their variants is pending. SQL Server (42), Oracle (42), MongoDB (16), etcd (10), RocketMQ (29).
- Per-component "not covered" details (for example Grafana 9.x data source health probes, Tempo overrides before 2.7, Loki 2.9 index traffic, keepalived journald) are in [Skill tool boundaries](设计/技能工具边界.md).

## Site additions

The operation catalog can be extended under `catalog.d/skill-ops/` in the same format as the built-in one; an invalid variant is reported with its file name and field at load time. See sections 17 and 18 of [Deployment](部署.md) and [Writing skills](技能编写.md) (Simplified Chinese).
