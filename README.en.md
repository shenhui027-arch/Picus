# Picus

**Self-hosted AI for incident investigation.** Follow an alert to the affected services, inspect the queries behind each finding, and review a proposed cause before accepting it.

[简体中文](README.md) · **English** · [繁體中文](README.zh-TW.md)

[Product tour](docs/product-tour.en.md) · [Quick start](#quick-start) · [Supported components](docs/components.en.md) · [Deployment guide](docs/部署.md) · [Changelog](CHANGELOG.md) · [Apache-2.0](LICENSE)

![Dark overview with request and failure rates, incidents, services and asset health](docs/images/en/overview.png)

**Release target 0.1.4** · The tour shows `0.1.4-rc.42`. The final release is pending. The console supports dark and [light](docs/images/overview-light.png) themes.

## One slow request, three pieces of evidence

An estimate used to take about 5 ms. Now it takes 324 ms and still returns HTTP 200. An error-rate chart alone would miss the slowdown.

1. **Follow the dependency.** Trace the call from `estimate` to `quote` and check where both run. Deployment and recent traffic are separate signals.
2. **Open the trace.** The client waited 324 ms while the server spent only 0.01 ms handling the same request. [View the waterfall](docs/images/en/traces.png)
3. **Check the evidence.** TCP round-trip time reached 160.5 ms with no observed retransmissions. The measurements point to a transport delay. The exact hop remains unknown, and the incident records that gap for review.

![An AI investigation with a proposed cause, missing evidence, tool results and incident history](docs/images/en/incident.png)

This example comes from a sanitized latency drill. The [full tour](docs/product-tour.en.md) follows the operator from service charts to an investigation, a follow-up question and a reusable case.

## Quick start

Run the following command from the repository root in an isolated development environment with Docker and the Compose plugin. The first build downloads dependencies and images.

```bash
docker compose -f deploy/compose.yaml --env-file deploy/config/dev/compose.env --profile demo up -d --build
```

Open the [local console](http://127.0.0.1:5280). Follow section 5 of the [deployment guide](docs/部署.md) to sign in and change the initial password immediately. The demo profile generates synthetic traffic. The default port may be reachable from your LAN. Use the deployment guide for production, offline installation, upgrades and rollback.

## Connecting your stack

| Component | Role |
| --- | --- |
| Platform | A Go service embeds the React console. PostgreSQL stores incidents, reports and configuration. |
| Telemetry | Use the bundled Prometheus, Alertmanager, Loki, Tempo, Grafana and OpenTelemetry Collector, or connect your existing data sources. |
| Edge | An outbound connection carries resource samples and dependency information. Managed hosts need no inbound port for Edge. |
| AI and approvals | Select a model in Settings. Review which query results may be sent to the provider before enabling it. Write operations require approval and are audited. |

## Known limitations

- A lack of recent trace samples can leave traffic unknown. Check the host heartbeat and collector health before declaring a service offline.
- Without a baseline, metrics or a matching connection, an investigation may remain inconclusive. A person reviews the proposed cause.
- Native read-only tools depend on [verified component versions](docs/components.en.md). The UI supports three languages. Some built-in rules and operations guides remain in Simplified Chinese.

## Documentation

[Operator guide](docs/使用手册.md) · [Deployment and backups](docs/部署.md) · [Edge on Kubernetes](docs/Edge-Kubernetes.md) · [Writing skills](docs/技能编写.md) · [Evidence collection](docs/设计/RC42调查取证.md) · [Development guide](docs/开发约定.md)

Picus is licensed under the [Apache License 2.0](LICENSE). Third-party dependencies and bundled data retain their own licenses.
