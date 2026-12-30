<div align="center">

<img src="web/public/favicon.svg" alt="" width="72" height="72">

# Picus

English | [简体中文](README.md) | [繁體中文](README.zh-TW.md)

**Trace an alert to a slow request. Check each AI finding against metrics, logs, and traces on a live service map.**

[![Picus 0.1.7](https://img.shields.io/badge/Picus-0.1.7-2EA44F?style=flat)](https://github.com/shenhui027-arch/Picus/releases/tag/v0.1.7)
[![server](https://img.shields.io/badge/server-Go%201.27-00ADD8?style=flat&logo=go&logoColor=white)](server/go.mod)
[![web](https://img.shields.io/badge/web-React%2019%20%C2%B7%20TypeScript-2F74C0?style=flat&logo=react&logoColor=white)](web/package.json)
[![database](https://img.shields.io/badge/database-PostgreSQL-4169E1?style=flat&logo=postgresql&logoColor=white)](docs/蓝图.md)
[![observability](https://img.shields.io/badge/observability-Prometheus%20%C2%B7%20Loki%20%C2%B7%20Tempo-E6522C?style=flat&logo=prometheus&logoColor=white)](docs/部署.md)
[![edge](https://img.shields.io/badge/edge-systemd%20%C2%B7%20Kubernetes-326CE5?style=flat&logo=kubernetes&logoColor=white)](docs/Edge-Kubernetes.md)
[![deploy](https://img.shields.io/badge/deploy-Docker%20Compose%20%C2%B7%20offline-2496ED?style=flat&logo=docker&logoColor=white)](docs/部署.md)
[![i18n](https://img.shields.io/badge/UI-%E7%AE%80%E4%BD%93%20%C2%B7%20%E7%B9%81%E9%AB%94%20%C2%B7%20English-8A63D2?style=flat)](docs/product-tour.en.md)

**[Download v0.1.7](https://github.com/shenhui027-arch/Picus/releases/tag/v0.1.7)** · [From alert to fix](#from-alert-to-fix) · [Why Picus](#why-picus) · [Features](#features) · [Interactive charts](#ask-about-a-chart-interval-and-two-slow-requests-together) · [Screenshots](#screenshots) · [Supported components](#supported-components-and-versions) · [Quick start](#quick-start) · [Architecture](#architecture) · [Known limitations](#known-limitations) · [Documentation](#documentation) · [Roadmap](#roadmap) · [Changelog](CHANGELOG.md)

</div>

Picus is a self-hosted incident investigation platform that can run on a private network. It maps hosts, containers, services, and their dependencies using your existing telemetry. When an alert fires, the assistant follows those dependencies and cites the records behind each likely cause. Open the original trace, select a time range to ask a follow-up, or review what is missing before you confirm a finding or approve a change.

[![Picus live Intelligent UI generation & usage: typing a real prompt, streaming DeepSeek Flash panels, ViewSwitch -> CompareCard, dragging What-If sliders, and live-generating an interactive VisualCanvas diagram](docs/images/picus-v0.1.5-preview.gif)](https://github.com/shenhui027-arch/Picus/raw/refs/heads/master/docs/images/picus-v0.1.5-deepseek.mp4)

Why did `order-api` slow down? Watch the assistant draw the charts, compare the gateway and database, and model a change to the connection pool. Select the affected data to ask a follow-up in the same conversation.

[Download the 36-second recording · MP4 · 60 fps](https://github.com/shenhui027-arch/Picus/raw/refs/heads/master/docs/images/picus-v0.1.5-deepseek.mp4) · Live-generated in Chinese with DeepSeek Flash using synthetic data.

## What's new in v0.1.7

| Task | How it works |
| --- | --- |
| Check whether Picus can take traffic | Use `/readyz` to check the database, migrations and recovery. A `degraded` response means the core is ready but an optional data source is unavailable. |
| Check whether an incident has cleared | Compare traces from the incident window with the earlier baseline. Trend lines break at missing samples, and grouped bar charts distinguish missing values from measured zeros. |
| Decide whether to resend a notification | Inspect each delivery attempt under **Recent deliveries**. If delivery is unconfirmed, check the recipient’s records before retrying. |
| Keep a document search on site | Choose **Local only**. Picus uses keywords for this query and sends no query or candidate text to embedding or reranking services. |

## From alert to fix

Picus splits incident handling into four stages, and every stage leaves a trail you can check.

| Discover | Correlate | Investigate | Act |
|---|---|---|---|
| **A topology that maps itself**<br>Traces, Edge, SNMP / LLDP / ARP and Kubernetes are fused into one graph. Check dependency status and see which services a failure could affect. No hand-drawn diagrams, no CMDB to maintain. | **One incident, one investigation**<br>Related alerts are **fused into an incident group** by topology, call dependency and shared host, and each group is investigated once. The report names the root-cause object, ranks the candidates and explains how concurrent alerts relate. | **Conclusions need evidence**<br>Every piece of evidence carries a reference number and expands to the raw result. The AI first tries to **refute** the top candidate; when evidence is insufficient it says "cannot determine" and lists the gaps. | **Every change needs manual approval**<br>Cleaning files, restarting services and remote terminals are approval requests. Terminals open in time windows with **full recording and replay**, and a terminal that asks for root can never be self-approved. |

![Incident investigation](docs/images/en/incident.png)

## Why Picus

| Where you are today | The usual approach | What Picus does |
|---|---|---|
| One failure fires a dozen alerts, each on its own | Read the chat flood and guess which one is the cause | Alerts are **fused into incident groups** by topology and dependency, a primary incident is marked, and the group is investigated once |
| The topology map is hand-drawn or lives in a CMDB, always behind | Maintain it by hand, or use a single source such as traces | **Multi-source auto-discovery** from traces, Edge, SNMP / LLDP / ARP and Kubernetes; every link records its source and last-seen time |
| AI gives a conclusion nobody dares trust | A paragraph of natural language with no sources | Evidence is numbered; the **refutation attempt**, blind spots and gaps are in the report; the knowledge base is reference only and is checked against this incident's metrics, logs and traces |
| You want AI to query MySQL, Redis or Kafka, but the host has no client installed | Ask an operator to install a CLI, or hand the model a shell that can do anything | **Native protocol clients built into the Edge**: 33 component catalogs and 510 read-only operations, version-aware, with boundaries enforced by the framework |
| Troubleshooting means logging into servers, and nobody can say afterwards what was typed | A shared bastion account, with recording in a separate system | Terminals open in **approved time windows**, are fully recorded and replayable, and root-equivalent accounts carry a clear warning |
| Air-gapped networks cannot install or upgrade | Depend on public registries and cloud services | Platform and Edge both install **fully offline**; the Kubernetes Edge image ships with the release |

## Features

### Topology discovery and connection status

![Service topology with request rate, CPU and memory trends in the detail panel](docs/images/en/topology.png)

- **Four sources, fused automatically**: the trace service graph, Edge reports (processes, listening ports, connections, LLDP, ARP, containers), SNMP and Kubernetes. When traces and the Edge see the same middleware, it becomes one node.
- **Disconnected or unconfirmed?** A link turns grey and dashed when it ages out and the source confirms its absence. A missing record alone cannot establish a disconnect if the Edge is offline, a query failed or the relevant inventory is incomplete.
- **Blast radius**: look at upstream and downstream from any node; the node panel jumps to metrics, logs and traces, and links that carry traffic show the "last traffic" time.
- **Multiple views, one data set**: offers Architecture (with edit mode to drag, rename, hide, merge, and group into apps), Call-path, and Deployment views. Health has three levels (healthy, abnormal, cannot confirm), and isolated components with no calls can be folded away. Every view draws the impact path from the same computation, so switching views never gives two answers.
- **Vendor profiles**: devices found by SNMP / LLDP are classified by built-in vendor profiles, extensible on site under `catalog.d/snmp-profiles/`.

### AI investigation: alert fusion + RCA algorithm + multiple specialist agents

![Alerts and incidents](docs/images/en/events.png)

- **Algorithm first, model second**: an incoming alert does not call the model right away. The system distills logs, metrics and traces into evidence and ranks **root-cause candidates** with the RCA algorithm (including the anomaly onset and a trace error summary). The model explains, chooses and checks further on top of the candidates, and the system then **validates** the report the model submits.
- **Incident groups**: same object, adjacent in the topology, call dependency, same host, network adjacency, matching labels and close start times each add to a score; enough score joins a group. Automatic investigation works per group and first waits for related alerts to arrive. The "concurrent alerts" section states how each relates: cause, symptom of the same root cause, unrelated, or cannot tell.
- **Specialist agents**: a coordinator plus SRE, network and database specialists; every tool call is traced.
- **Uncertain means uncertain**: with an insufficient baseline, conflicting evidence or a missed candidate, the report says "the root cause is not among the algorithm candidates" or "cannot determine", lists the gaps, and leaves the next step to manual decision.
- **Manual confirmation**: reports are marked "pending confirmation"; you confirm the root cause, reject it ("Not this cause") or re-analyzes. A confirmed report can be saved as a knowledge-base case.
- **Regression testing**. Run built-in drills or replay exported investigations with `picus eval` to compare prompts and models.
- **Transport-layer evidence for latency incidents**: when a latency alert arrives, the system automatically runs the read-only script shipped with the "interface latency" skill and samples TCP RTT on the caller, the receiver or the proxy hop. The Edge records the RTT of every link each minute, and the investigation judges by **sustained deviation** from that same link's minute-by-minute history before the fault, not by a single glance; aggregates across peers or ports are only supporting evidence. When the caller is invisible inside a container, sampling moves to the receiver; a primary and its standby proxy are sampled on the same instance. In acceptance, F-07 (300 ms of MySQL network latency) was judged correctly.
- **Evidence gathering by scripts, not by prompt reminders**: diagnostic steps the model tended to skip became skill scripts that run automatically on conditions. Built-in skill scripts on the Edge are allowed by default through a SHA-256 allow-list (only built-in read-only scripts with a matching hash run); custom scripts still need `--allow-skill-scripts`.
- **Evidence checks**. The engine checks for missing evidence and follows up within the investigation budget. It flags gaps in time series and keeps an algorithmic report if the model is unavailable.

### Ask about a chart interval and two slow requests together

Drag across the P99 spike and Shift-click two slow requests in the table. The composer keeps both selections together, with 20 samples from the chart and two rows from the table. Remove either reference or clear both. Nothing is sent until you press Send.

![Picus with a DeepSeek response, a selected latency spike and two requests attached to an unsent question](docs/images/en/interactive-ui.png)

*Picus rendered this local demo from a real DeepSeek Flash response using synthetic latency data.*

### Page artifacts: a report is a page, and exporting it is paste-ready for a deck

![Investigation report and trends](docs/images/en/report.png)

[View the 16:9 slide preview](docs/images/en/slides.png)

| | |
|---|---|
| ![Report gallery](docs/images/en/reports.png) | ![Trace waterfall](docs/images/en/traces.png) |

- **Pain**: conclusions of an investigation are scattered over chat logs and long text; a weekly report means re-organizing them, and pasting into a deck means screenshots by hand.
- **How**: investigation reports, briefs and boards generated in chat are structured pages built from blocks. The title is the conclusion, and evidence carries real query results. Pages go into a gallery, with version diffs, subscriptions and personal templates.
- **Export**: a single panel exports as a 2x PNG or SVG; a whole page exports as 16:9 multi-page HTML or PDF in a light theme, ready to paste into a deck.
- **Difference**: pages are produced on schedule by the workflow "generate page" step and brief presets, with no manual layout; the content comes from query results, not free-form model text.

### Traceable: every claim leads back to a source

| | |
|---|---|
| ![Knowledge center](docs/images/en/knowledge.png) | ![Service APM](docs/images/en/service.png) |

- **Reference numbers**: in investigation reports and chat answers, facts are followed by evidence numbers such as `[E4]` that map to the raw tool results fetched in this run and can be expanded for checking.
- **The knowledge base is reference only**: runbooks, SOPs and past cases are searchable and the matching section is read in full; the AI must check them against this incident's metrics, logs and traces, and evidence wins on conflict. Markdown, plain text, Word and PDF are supported, with offline keyword search and optional vector search.
- **Code graph and version tracing**: a code repository is a read-only source. Picus builds a code graph for Go, Python, JavaScript, TypeScript and Java, looks up definitions and references, reads source live by version, compares versions and traces when a change was introduced or fixed; reports link back by commit, file and line.
- **Postmortems become knowledge**: after recovery, write a postmortem (AI drafts, manual confirmation) and save it as a case; the next investigation can find similar history.

### Terminal requests, approval, and recorded replay

![Remote terminal](docs/images/en/terminal.png)

- **Request, approval, time window**: request a time window on an Edge host that has the terminal enabled; an interactive shell opens only after approval, and upload / download can be allowed according to the Edge settings.
- **Fully recorded, replayable**: every session is recorded and can be replayed; an admin can force-end a session.
- **Special care for root**: when the login user is root or belongs to a root-equivalent group such as docker or wheel, "allow root" must be ticked explicitly and the list marks it as root. Self-approval is off by default, and a terminal that asks for root cannot be self-approved even when self-approval is enabled.
- **One approval center**: catalog actions (restart a service, clean old files, collect diagnostics), terminal requests and write calls to external MCP tools are approved in one place, expire after 24 hours, and are audited.

### Native read-only skill tools on the Edge: no client install, version-aware

![Troubleshooting skills](docs/images/en/skills.png)

- **No mysql, redis-cli or Kafka command line needed on the host**: the Edge process embeds native clients for Redis, the MySQL protocol, PostgreSQL, Kafka, ZooKeeper and HTTP. It works even when the component runs in a container on a minimal host.
- **Maintained by version range**: an operation is "component, operation, variant"; a variant carries a version range and traits (MySQL / MariaDB / Galera, Redis / Valkey, Kafka KRaft / ZooKeeper). The Edge probes the version once and picks the variant; the result header names the component, version and chosen variant.
- **The model may write its own queries, within boundaries the framework enforces**: every component has a diagnostic query entry; SQL allows only SELECT, listed SHOW statements and EXPLAIN without ANALYZE; HTTP allows only registered read-only paths; business data is never read, and passwords and tokens are masked. After 3 consecutive failures the gap is recorded instead of looping.
- **Registered addresses only**: the address is compared before DNS resolution; a tool sent by the platform can only name a component and a connection, never an address.
- **43 built-in skills**, loaded from directories following the Agent Skills specification, and you can upload your own skill packages.

### Host security and inspections: detect, never remediate

![Host security](docs/images/en/security.png)

- The Edge scans hosts read-only by rule in four categories (security, fault, anomaly, malware), covering OOM kills, sensitive ports listening externally, end-of-life operating systems, SSH permitting direct root login and more. Every finding carries evidence and a baseline and can be marked normal, ignored or rechecked.
- Reporting thresholds and grading can be changed in the UI or under `catalog.d/host-checks/`.
- Scheduled inspections and reports, workflows with manual, event or scheduled triggers and approval for actions, and IM bots for DingTalk, Feishu and WeCom.

![Workflows](docs/images/en/workflows.png)

### Proposals, access, and rollback

- **External MCP write tools (development build)**. The chat assistant and workflows with a predefined proposal step can request a call. Investigations need permission both to use MCP and to propose actions. Each call requires approval in the console. Admins and operators can review the arguments and reason. Viewers cannot see those details. Keep secrets out of workflow trigger inputs.
- **[Inbound MCP tokens](docs/使用手册.md#入站令牌)** default to `read_only`. Existing tokens stay read-only after upgrade. Admins can add `propose_rules` when issuing a token to let a client submit changes for review. To revoke access, delete the token and issue a read-only replacement if needed.
- **[Configuration proposals](docs/使用手册.md#配置提案)** require human review under **Alert rules → Pending proposals**. Approval (`approved`) starts execution. Only `applied` confirms the change. For `failed`, check the error. Resolve version conflicts against the latest configuration and resubmit for review. For `uncertain`, use the execution ID to verify the outcome before taking further action.
- **[Noise triage](docs/使用手册.md#噪声治理)** computes statistics in Picus by default. Choosing **Interpret with AI** (`use_ai=true`) sends the default chat model temporary numbers, firing counts, average durations, investigation and no-fault counts, and noise scores. The console includes up to 20 candidates and the API allows up to 50. Picus excludes rule names, expressions, patches and raw records from the request.
- **[Rollback checks](docs/部署.md#升级回退检查)** block the Elasticsearch / OpenSearch `Down` migration if any data source uses `api_key` or has nonempty `extra`. Compose rollback restores the pre-upgrade snapshot. Save any later writes separately first.

### Fits your environment

- **Offline installation**. The release includes Kubernetes Edge images for amd64 and arm64. Build the platform’s third-party image bundle before installing offline.
- **One Edge for many Linux systems**: the host Edge supports older systems such as CentOS 7 as well as new ones, detecting capabilities instead of relying on one distribution.
- **Reuse your existing monitoring**: professional metrics come from your Prometheus and Grafana; Picus neither bundles nor rewrites a collection suite.
- **Three-language UI**: Simplified Chinese, Traditional Chinese, English.

## Screenshots

| On-call overview (dark) | On-call overview (light, Simplified Chinese) |
|---|---|
| ![On-call overview (dark)](docs/images/en/overview.png) | ![On-call overview (light, Simplified Chinese)](docs/images/overview-light.png) |
| **Hosts and resource usage** | **Service monitoring** |
| ![Hosts and resource usage](docs/images/en/devices.png) | ![Service monitoring](docs/images/en/services.png) |

[Product tour](docs/product-tour.en.md) · Screenshots show the `v0.1.5` console in dark and light themes. The tour uses anonymized drill data and synthetic examples for sensitive scenarios.

## Supported components and versions

The Edge native read-only skill tools cover **33 component catalogs and 510 read-only operations** (including derivatives such as MariaDB, Percona, Valkey and OpenSearch). The versions below are those on which **every variant was run against a real container and passed**; components and versions that were not tested are not listed; SQL Server, Oracle, MongoDB, etcd and RocketMQ are in the catalog awaiting full container variant verification and are not in the table yet. The full list with operation counts is in [Supported components and versions](docs/components.en.md).

| Category | Component | Tested versions |
|---|---|---|
| Databases | MySQL | 5.7, 8.0, 8.4, 9.7, 26.7 |
| | MariaDB / PXC (Galera) | MariaDB 10.6, 11.4; PXC 8.0 |
| | PostgreSQL | 13, 16, 17, 18 (with a cascaded standby on 16) |
| | TiDB + PD | 7.5, 8.5 |
| | StarRocks | 3.3, 4.0 |
| | ClickHouse | 22.8, 25.8 |
| | ProxySQL / MySQL Router / Orchestrator | ProxySQL 2.7; Router 8.0.32, 8.4.10, 9.5.0; Orchestrator 3.1.4, 3.2.4 |
| Cache and messaging | Redis / Valkey | Redis 6, 7, 8 (with cluster); Valkey 8.1, 9.0 |
| | Kafka | 3.7 (ZooKeeper mode), 3.9 (KRaft), 4.1 |
| | RabbitMQ | 3.8, 3.12, 4.1 |
| | ZooKeeper (with AdminServer) | 3.9 |
| Search | Elasticsearch / OpenSearch | ES 7.17, 8.19; OpenSearch 1.3, 2.19 |
| Gateway and registry | nginx | 1.20, 1.28 |
| | HAProxy | 2.2, 3.0, 3.1 |
| | Nacos | 1.4.7, 2.4.3, 3.0.3 |
| | Eureka | eureka-core 1.10 (Boot 2.7), 2.0 (Boot 3.3) |
| | keepalived | 1.3.9, 2.2.8 |
| Scheduling | DolphinScheduler | 3.1.9, 3.2.2, 3.3.2 |
| Observability | Prometheus | 2.45, 3.5 |
| | Alertmanager | 0.25, 0.28 |
| | Grafana | 9.5, 11.0 |
| | Loki | 2.9, 3.4 |
| | Tempo | 2.3, 2.7 |
| | OpenTelemetry Collector | 0.96, 0.158 |
| Runtime | Docker | 20.10, 27.5 |

Doris has **no** native read-only operations yet; tested container versions for SQL Server, Oracle, MongoDB, etcd and RocketMQ are still to be added—see the [roadmap](#roadmap) and [Supported components and versions](docs/components.en.md).

## Quick start

**Compose requirements** · Linux (x86_64 or aarch64), Docker Engine 20.10+ with the compose plugin 2.24+, 4 GB of memory (2 GB without the bundled observability stack) and 20 GB free on the data disk. Managed machines only need outbound access to the console address.

Download the Linux amd64 platform archive and its `.sha256` file from the [v0.1.7 release](https://github.com/shenhui027-arch/Picus/releases/tag/v0.1.7). For arm64, [build the platform from source](docs/部署.md#2-拿到发布包). Online installation pulls third-party images.

```bash
sha256sum -c picus-0.1.7-linux-amd64.tar.gz.sha256
tar xzf picus-0.1.7-linux-amd64.tar.gz && cd picus-0.1.7-linux-amd64
sudo sh install.sh install
```

**Offline installation**. GitHub does not host the `images` bundle with the third-party database and observability stack. On an internet-connected machine with the same architecture as the target, verify and unpack the platform archive. Skip the online install command and run the following in the unpacked directory.

```bash
sh install.sh bundle --output ../picus-0.1.7-images-amd64.tar.gz
```

Transfer the platform archive, the generated `images` bundle and both `.sha256` files to one directory on the offline host. Run the following commands there.

```bash
sha256sum -c picus-0.1.7-linux-amd64.tar.gz.sha256
sha256sum -c picus-0.1.7-images-amd64.tar.gz.sha256
tar xzf picus-0.1.7-linux-amd64.tar.gz && cd picus-0.1.7-linux-amd64
sudo sh install.sh install --bundle ../picus-0.1.7-images-amd64.tar.gz
```

When the install finishes, open `http://<server address>:5280` and sign in as `admin`. If `security.initial_admin_password` in `application.yaml` is left empty, the initial password is the product default `123456`, so **change it right after signing in**. Then generate a one-time token under "Settings → Edge agents" and run the install command shown on that page on each managed machine; configure a model under "Settings → Models" to enable investigations and chat.

On Kubernetes, you can deploy the Edge as a DaemonSet using the offline image `picus-edge-0.1.7-oci.tar`. See [docs/Edge-Kubernetes.md](docs/Edge-Kubernetes.md) for the steps. A node can run both the host Edge and the DaemonSet Edge: the platform shows them as one device and splits the work between them ([details](docs/部署.md#同一节点装两种-edge)). Ports, data directory, backup and restore, upgrade, uninstall, TLS and Edge install options are in [docs/部署.md](docs/部署.md) (Simplified Chinese).

**Upgrading to v0.1.7 and installing natively**

Before upgrading a v0.1.6 Compose site, save the old images and configuration and verify your backups. In the unpacked v0.1.7 platform directory, run `sudo sh install.sh upgrade-check --dir /opt/picus`. This checks files and free space only. For offline upgrades, also specify `--bundle`. Follow the [upgrade and rollback guide](docs/部署.md#9-升级), then check the site with [`sudo /opt/picus/bin/picus doctor`](docs/部署.md#7-日常运维) and `/readyz`. Rollback discards writes made after the upgrade. Back up and restore external databases separately.

The [native Linux package](docs/部署.md#原生部署) supports fresh installations only. It requires systemd and a dedicated external PostgreSQL 14 or later. Vector search also needs a compatible pgvector 0.8.0 or later. The package excludes the database and observability stack. Compose backup, upgrade and rollback commands are unavailable in native mode.

Start the development stack from source:

```bash
docker compose -f deploy/compose.yaml --env-file deploy/config/dev/compose.env --profile demo up -d --build
```

The console is at `http://127.0.0.1:5280`; `--profile demo` adds demo load and simulated switches.

## Architecture

```mermaid
flowchart LR
  subgraph Managed[Managed environment]
    EH[Edge, host version<br/>systemd]
    EK[Edge, Kubernetes version<br/>DaemonSet]
    SW[Network devices<br/>SNMP / LLDP]
    APP[Business services<br/>OTLP]
  end
  subgraph Picus[Picus platform · Docker Compose]
    PS[picus<br/>API · investigation · fusion · topology · console]
    PG[(PostgreSQL)]
    OBS[Prometheus · Alertmanager<br/>Loki · Tempo · Grafana]
    OC[OTel Collector]
  end
  EH -->|outbound connection · reports and tasks| PS
  EK -->|outbound connection · reports and tasks| PS
  EH -.->|read-only collection| SW
  APP --> OC --> OBS
  OBS -->|alert webhook| PS
  PS --> PG
  PS -->|queries| OBS
  PS -->|chat and investigation| LLM[[LLM service]]
  PS --> IM[DingTalk · Feishu · WeCom]
  User[Browser / MCP client] --> PS
```

- **Platform**: a Go service that embeds the built React console and serves it on one port (5280 by default); metadata, memory and cases live in PostgreSQL.
- **Edge**: managed machines open outbound connections to the platform, so no inbound port is needed; the platform sends read-only skill tools, actions and terminals through the Edge.
- **Observability stack**: Prometheus, Alertmanager, Loki, Tempo, Grafana and an OTel Collector are bundled; skip them (`--no-observability`) to use your own.
- See [docs/蓝图.md](docs/蓝图.md) and [docs/设计/](docs/设计/) (Simplified Chinese) for details.

## Configuration essentials

On Compose sites, general settings live in one `application.yaml` (in the install directory, mode 600). Apply changes with `sudo sh /opt/picus/install.sh apply`. Rule-like site additions go into the `catalog.d/` directory, not into compose or `.env`.

| What you want | Where |
|---|---|
| Change ports, bind address, data directory, internal registry | `--port`, `--data-dir`, `--registry` and other `install.sh install` options; see section 3 of [docs/部署.md](docs/部署.md) |
| Initial admin password, alert webhook token | `security.initial_admin_password`, `security.alert_webhook_token` |
| Alert fusion scoring and thresholds | the `fusion` section; site overrides in `catalog.d/fusion/` |
| Automatic-investigation levels and waiting time | "Settings → Automatic investigation" and the `investigation` section |
| Allow self-approval | `approval.allow_self_approval` (off by default) |
| Host security master switch, event level, retention | the `host_security` section |
| Add SNMP vendor profiles, host checks, component recognition, skill operations | `catalog.d/snmp-profiles/`, `host-checks/`, `components/`, `skill-ops/` |
| Models | "Settings → Models" |

All settings are in sections 16 and 18 of [docs/部署.md](docs/部署.md).

## Known limitations

The following limitations apply to **0.1.7**.

- The "sustained rise" verdict on link RTT needs at least 30 minutes of history on the same link before the fault; when a short-connection link has sparse history it is judged "insufficient baseline", and the investigation relies on live sampling and model reasoning.
- Tools load on demand. An investigation can exhaust its budget before collecting enough evidence to identify a root cause. The report lists what is still missing.
- Anomaly-detection rules require at least half a day of historical data before judging; newly added services rely on static alerts until then.
- Built-in rule names and annotations are localized. Local overrides retain their original wording.
- Remediations proposed in a chat session not linked to an incident do not appear in that incident's post-mortem.
- When a disk fills up, `HostDiskSpaceCritical` fires late (in acceptance only `HostDiskSpaceLow` fired within 10 minutes), and the root cause lacks file-level detail.
- Concurrent skill-tool calls to the same host are rejected; the model retries by itself.
- P4 incidents (for example a Pod restarting continuously) do not trigger automatic investigation by default.
- Incident titles produced by host checks are currently in Chinese only.
- When Kubernetes recreates a Pod, the topology can associate the old and new Pods with the same workload. Check each instance separately when reviewing Pod history.
- Components and versions that were not tested have no native read-only operations, and outside the verified range the model falls back to a diagnostic query. Doris is not covered because the test host did not meet its requirements.
- The product documents are currently in Simplified Chinese only; the UI and this page are available in three languages.
- The platform does not do on-call scheduling and does not bundle a metrics collection suite for managed hosts; see [docs/蓝图.md](docs/蓝图.md).

## Documentation

| Document | For whom |
|---|---|
| [Product tour](docs/product-tour.en.md) | Want to see it first: a screenshot and a note for each main page |
| [Supported components and versions](docs/components.en.md) | Which components and versions the skill tools cover, and how many operations each has |
| [User manual](docs/使用手册.md) | Users: where things are, what you can do and which role you need (Simplified Chinese) |
| [Deployment](docs/部署.md) | Implementers and operators: install, offline install, upgrade, backup, settings, Edge options, alert rules, TLS (Simplified Chinese) |
| [Edge on Kubernetes](docs/Edge-Kubernetes.md) | Deploy the Edge as a DaemonSet (Simplified Chinese) |
| [Blueprint](docs/蓝图.md) | Architecture, investigation workflow and scope (Simplified Chinese) |
| [Writing skills](docs/技能编写.md) | Write your own skill packages (Simplified Chinese) |
| [Skill tool boundaries](docs/设计/技能工具边界.md) | Coverage list and read-only boundary design (Simplified Chinese) |
| [Troubleshooting algorithm](docs/设计/排障算法.md) | The full path from evidence to candidates to report validation (Simplified Chinese) |
| [Verification checklist](docs/验证清单.md) | Items that need a real environment, with steps (Simplified Chinese) |
| [Changelog](CHANGELOG.md) | What changed in each version |

## Roadmap

Planned work for future releases, with no dates assigned.

- **Investigation cost**. Reduce repeated context and redundant tool output to reserve more of the budget for key evidence.
- **Complete component container tests**: finish verified container variant runs for SQL Server, Oracle, MongoDB, etcd, RocketMQ (plus Doris qualification).
- **Recent changes on the home page**. Include Kubernetes workload version changes.

## License

[Apache-2.0](LICENSE)
