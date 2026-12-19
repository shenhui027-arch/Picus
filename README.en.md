<div align="center">

<img src="web/public/favicon.svg" alt="" width="72" height="72">

# Picus

English | [简体中文](README.md) | [繁體中文](README.zh-TW.md)

**When an alert fires, AI follows the topology, gathers evidence, and puts "root cause, evidence, and what is still missing" in front of you. Conclusions are confirmed manually; actions are approved manually.**

[![version](https://img.shields.io/badge/version-v0.1.3-2EA44F?style=flat)](https://github.com/shenhui027-arch/Picus/releases/tag/v0.1.3)
[![server](https://img.shields.io/badge/server-Go%201.27-00ADD8?style=flat&logo=go&logoColor=white)](server/go.mod)
[![web](https://img.shields.io/badge/web-React%2019%20%C2%B7%20TypeScript-2F74C0?style=flat&logo=react&logoColor=white)](web/package.json)
[![database](https://img.shields.io/badge/database-PostgreSQL-4169E1?style=flat&logo=postgresql&logoColor=white)](docs/蓝图.md)
[![observability](https://img.shields.io/badge/observability-Prometheus%20%C2%B7%20Loki%20%C2%B7%20Tempo-E6522C?style=flat&logo=prometheus&logoColor=white)](docs/部署.md)
[![edge](https://img.shields.io/badge/edge-systemd%20%C2%B7%20Kubernetes-326CE5?style=flat&logo=kubernetes&logoColor=white)](docs/Edge-Kubernetes.md)
[![deploy](https://img.shields.io/badge/deploy-Docker%20Compose%20%C2%B7%20offline-2496ED?style=flat&logo=docker&logoColor=white)](docs/部署.md)
[![i18n](https://img.shields.io/badge/UI-%E7%AE%80%E4%BD%93%20%C2%B7%20%E7%B9%81%E9%AB%94%20%C2%B7%20English-8A63D2?style=flat)](docs/product-tour.en.md)

[From alert to fix](#from-alert-to-fix) · [Why Picus](#why-picus) · [Features](#features) · [Screenshots](#screenshots) · [Supported components](#supported-components-and-versions) · [Quick start](#quick-start) · [Architecture](#architecture) · [Known limitations](#known-limitations) · [Documentation](#documentation) · [Roadmap](#roadmap) · [Changelog](CHANGELOG.md)

</div>

Picus is a self-hosted, air-gap-friendly AIOps platform. It plugs into the Prometheus, Loki, Tempo, Alertmanager and Grafana you already run, and **automatically weaves hosts, containers, Kubernetes, network devices, databases, middleware and services into one live topology**. When an alert arrives, AI follows the topology and the evidence and produces a **root-cause report with numbered references**. When the evidence is not enough, it says what is missing instead of inventing an answer.

![Incident detail: root-cause report, candidates, refutation attempt and numbered evidence; the top right shows duration, tool calls and tokens](docs/images/en/incident.png)

> [!NOTE]
> Picus's latest official release is **v0.1.3** (platform and Edge both at `0.1.3`, with `0.1.4-rc` development active on the main branch): real-model replay pass rate reached **95.8%** (42/42 root-cause hits), running investigations live-merge newly grouped events with an algorithm-only fallback report when models are unavailable, topology adds Architecture (with edit mode), Call-path, and Deployment views, Edge merges per machine with in-container RTT sampling, and recent releases added change-to-skill distillation, anomaly-detection rule packs (periodic baseline + slow growth), trace flame graphs, and cross-host terminal workspaces (60s reconnect and broadcast input). See the [changelog](CHANGELOG.md) and [releases](https://github.com/shenhui027-arch/Picus/releases/tag/v0.1.3). The UI comes in Simplified Chinese, Traditional Chinese and English. The product documents under `docs/` are currently in Simplified Chinese, and the report and chat text in the screenshots is model output in Chinese.

## From alert to fix

Picus splits incident handling into four stages, and every stage leaves a trail you can check.

| Discover | Correlate | Investigate | Act |
|---|---|---|---|
| **A topology that maps itself**<br>Traces, Edge, SNMP / LLDP / ARP and Kubernetes are fused into one graph. A service that goes away shows as disconnected immediately, so the blast radius is visible at a glance. No hand-drawn diagrams, no CMDB to maintain. | **One incident, one investigation**<br>Related alerts are **fused into an incident group** by topology, call dependency and shared host, and each group is investigated once. The report names the root-cause object, ranks the candidates and explains how concurrent alerts relate. | **Conclusions need evidence**<br>Every piece of evidence carries a reference number and expands to the raw result. The AI first tries to **refute** the top candidate; when evidence is insufficient it says "cannot determine" and lists the gaps. | **Every change needs manual approval**<br>Cleaning files, restarting services and remote terminals are approval requests. Terminals open in time windows with **full recording and replay**, and a terminal that asks for root can never be self-approved. |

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

### Topology: automatic discovery, disconnects shown immediately

![Topology, call-flow view: laid out left to right along call direction; the number on a link is the calls it carries, red marks the impact path, and dashed lines are disconnected](docs/images/en/topology.png)

![Topology, layer view: services, middleware and workloads grouped by host, with the components of an application placed by layer](docs/images/en/topology-layers.png)

- **Four sources, fused automatically**: the trace service graph, Edge reports (processes, listening ports, connections, LLDP, ARP, containers), SNMP and Kubernetes. When traces and the Edge see the same middleware, it becomes one node.
- **Disconnects show immediately**: a link not seen within its source's freshness window turns into a grey dashed line marked offline. When the source itself cannot be read (Edge offline, query failed) it is marked "cannot confirm", not falsely disconnected.
- **Blast radius**: look at upstream and downstream from any node; the node panel jumps to metrics, logs and traces, and links that carry traffic show the "last traffic" time.
- **Multiple views, one data set**: offers Architecture (with edit mode to drag, rename, hide, merge, and group into apps), Call-path, and Deployment views. Health has three levels (healthy, abnormal, cannot confirm), and isolated components with no calls can be folded away. Every view draws the impact path from the same computation, so switching views never gives two answers.
- **Vendor profiles**: devices found by SNMP / LLDP are classified by built-in vendor profiles, extensible on site under `catalog.d/snmp-profiles/`.

### AI investigation: alert fusion + RCA algorithm + multiple specialist agents

![Another incident's report: it locates the rejected webhook notifications and lists the numbered evidence line by line](docs/images/en/incident-2.png)

- **Algorithm first, model second**: an incoming alert does not call the model right away. The system distills logs, metrics and traces into evidence and ranks **root-cause candidates** with the RCA algorithm (including the anomaly onset and a trace error summary). The model explains, chooses and checks further on top of the candidates, and the system then **validates** the report the model submits.
- **Incident groups**: same object, adjacent in the topology, call dependency, same host, network adjacency, matching labels and close start times each add to a score; enough score joins a group. Automatic investigation works per group and first waits for related alerts to arrive. The "concurrent alerts" section states how each relates: cause, symptom of the same root cause, unrelated, or cannot tell.
- **Specialist agents**: a coordinator plus SRE, network and database specialists; every tool call is traced.
- **Uncertain means uncertain**: with an insufficient baseline, conflicting evidence or a missed candidate, the report says "the root cause is not among the algorithm candidates" or "cannot determine", lists the gaps, and leaves the next step to manual decision.
- **Manual confirmation**: reports are marked "pending confirmation"; you confirm the root cause, reject it ("Not this cause") or re-analyzes. A confirmed report can be saved as a knowledge-base case.
- **Regression-testable**: `picus eval` replays 12 built-in simulated scenarios and exported real investigations, so you can regression-test investigation quality after changing prompts or models.
- **Transport-layer evidence for latency incidents**: when a latency alert arrives, the system automatically runs the read-only script shipped with the "interface latency" skill and samples TCP RTT on the caller, the receiver or the proxy hop. The Edge records the RTT of every link each minute, and the investigation judges by **sustained deviation** from that same link's minute-by-minute history before the fault, not by a single glance; aggregates across peers or ports are only supporting evidence. When the caller is invisible inside a container, sampling moves to the receiver; a primary and its standby proxy are sampled on the same instance. In acceptance, F-07 (300 ms of MySQL network latency) was judged correctly.
- **Evidence gathering by scripts, not by prompt reminders**: diagnostic steps the model tended to skip became skill scripts that run automatically on conditions. Built-in skill scripts on the Edge are allowed by default through a SHA-256 allow-list (only built-in read-only scripts with a matching hash run); custom scripts still need `--allow-skill-scripts`.
- **Quality in numbers**: on the 17-question real-model replay the pass rate rose from 84.3% to 95.8% with 42/42 root-cause hits, and tools load on demand via `search_tools`. Time-series evidence marks data gaps and forbids inferring across a gap; alerts that join a fault group while it is being investigated are passed to the running investigation, and when models are unavailable an algorithm-only report is still produced.

### Page artifacts: a report is a page, and exporting it is paste-ready for a deck

![Report board: the title is the conclusion, followed by evidence, gaps, checks, and ranking, timeline and attribute panels](docs/images/en/report.png)

| | |
|---|---|
| ![Report gallery: investigation reports, briefs and chat-generated boards in one place, each card a page thumbnail](docs/images/en/reports.png) | ![16:9 export view: one conclusion per slide in a light theme; download offline HTML or save as PDF](docs/images/en/report-slides.png) |

- **Pain**: conclusions of an investigation are scattered over chat logs and long text; a weekly report means re-organizing them, and pasting into a deck means screenshots by hand.
- **How**: investigation reports, briefs and boards generated in chat are structured pages built from blocks. The title is the conclusion, and evidence carries real query results. Pages go into a gallery, with version diffs, subscriptions and personal templates.
- **Export**: a single panel exports as a 2x PNG or SVG; a whole page exports as 16:9 multi-page HTML or PDF in a light theme, ready to paste into a deck.
- **Difference**: pages are produced on schedule by the workflow "generate page" step and brief presets, with no manual layout; the content comes from query results, not free-form model text.

### Traceable: every claim leads back to a source

![AI assistant: a read-only skill tool queries MySQL; every figure in the answer has a reference like [E4], and a separate section lists what could not be confirmed](docs/images/en/assistant.png)

| | |
|---|---|
| ![Doc search: a keyword hits the runbook and the full section is shown on the right](docs/images/en/docsearch.png) | ![Knowledge-base answer: steps follow the runbook, facts carry [E1] references, and the assistant asks for the app name and time window](docs/images/en/assistant-kb.png) |

- **Reference numbers**: in investigation reports and chat answers, facts are followed by evidence numbers such as `[E4]` that map to the raw tool results fetched in this run and can be expanded for checking.
- **The knowledge base is reference only**: runbooks, SOPs and past cases are searchable and the matching section is read in full; the AI must check them against this incident's metrics, logs and traces, and evidence wins on conflict. Markdown, plain text, Word and PDF are supported, with offline keyword search and optional vector search.
- **Code graph and version tracing**: a code repository is a read-only source. Picus builds a code graph for Go, Python, JavaScript, TypeScript and Java, looks up definitions and references, reads source live by version, compares versions and traces when a change was introduced or fixed; reports link back by commit, file and line.
- **Postmortems become knowledge**: after recovery, write a postmortem (AI drafts, manual confirmation) and save it as a case; the next investigation can find similar history.

### Terminal requests, approval, and recorded replay

![Remote terminal: each request shows device, requester, approver, login user (root clearly marked), time window and session count](docs/images/en/terminal.png)

| | |
|---|---|
| ![Approval center: catalog actions and terminal requests are approved in one place](docs/images/en/approvals.png) | ![Recorded replay: the commands and output of a session, replayed along a timeline](docs/images/en/terminal-replay.png) |

- **Request, approval, time window**: request a time window on an Edge host that has the terminal enabled; an interactive shell opens only after approval, and upload / download can be allowed according to the Edge settings.
- **Fully recorded, replayable**: every session is recorded and can be replayed; an admin can force-end a session.
- **Special care for root**: when the login user is root or belongs to a root-equivalent group such as docker or wheel, "allow root" must be ticked explicitly and the list marks it as root. Self-approval is off by default, and a terminal that asks for root cannot be self-approved even when self-approval is enabled.
- **One approval center**: catalog actions (restart a service, clean old files, collect diagnostics), terminal requests and write calls to external MCP tools are approved in one place, expire after 24 hours, and are audited.

### Native read-only skill tools on the Edge: no client install, version-aware

![Skills: 43 built-in skills; each card lists the tools it uses and whether it is enabled](docs/images/en/skills.png)

- **No mysql, redis-cli or Kafka command line needed on the host**: the Edge process embeds native clients for Redis, the MySQL protocol, PostgreSQL, Kafka, ZooKeeper and HTTP. It works even when the component runs in a container on a minimal host.
- **Maintained by version range**: an operation is "component, operation, variant"; a variant carries a version range and traits (MySQL / MariaDB / Galera, Redis / Valkey, Kafka KRaft / ZooKeeper). The Edge probes the version once and picks the variant; the result header names the component, version and chosen variant.
- **The model may write its own queries, within boundaries the framework enforces**: every component has a diagnostic query entry; SQL allows only SELECT, listed SHOW statements and EXPLAIN without ANALYZE; HTTP allows only registered read-only paths; business data is never read, and passwords and tokens are masked. After 3 consecutive failures the gap is recorded instead of looping.
- **Registered addresses only**: the address is compared before DNS resolution; a tool sent by the platform can only name a component and a connection, never an address.
- **43 built-in skills**, loaded from directories following the Agent Skills specification, and you can upload your own skill packages.

### Host security and inspections: detect, never remediate

![Host security: findings by level and category; open one to see evidence, baseline and related topology](docs/images/en/security.png)

- The Edge scans hosts read-only by rule in four categories (security, fault, anomaly, malware), covering OOM kills, sensitive ports listening externally, end-of-life operating systems, SSH permitting direct root login and more. Every finding carries evidence and a baseline and can be marked normal, ignored or rechecked.
- Reporting thresholds and grading can be changed in the UI or under `catalog.d/host-checks/`.
- Scheduled inspections with reports, workflows (manual, event or scheduled triggers, with actions going through approval), IM bots (DingTalk, Feishu, WeCom) and MCP (connect external servers; this platform's read-only tools are also exposed as MCP).

![Workflow run: a manual trigger queries devices and incidents in parallel, then AI summarises them into a digest; each node shows its status](docs/images/en/workflow-run.png)

### Fits your environment

- **Fully offline install**: both the platform and the Edge ship offline packages; the Kubernetes Edge image (amd64 and arm64) comes with the release.
- **One Edge for many Linux systems**: the host Edge supports older systems such as CentOS 7 as well as new ones, detecting capabilities instead of relying on one distribution.
- **Reuse your existing monitoring**: professional metrics come from your Prometheus and Grafana; Picus neither bundles nor rewrites a collection suite.
- **Three-language UI**: Simplified Chinese, Traditional Chinese, English.

## Screenshots

| Home | Topology |
|---|---|
| ![Home: incidents in progress, active alerts, asset health and recent changes](docs/images/en/home.png) | ![Topology: services, middleware and links fused from several sources](docs/images/en/topology.png) |
| **Incident and report** | **AI assistant** |
| ![Root-cause report in the incident detail](docs/images/en/incident.png) | ![Chat answer with references and gaps](docs/images/en/assistant.png) |
| **Host detail** | **Service monitoring** |
| ![Host detail: metric trends, incidents, restart records, host security and recent changes](docs/images/en/host.png) | ![Service monitoring: request rate, error rate, P99 latency, and liveness for components without traces](docs/images/en/services.png) |
| **Kubernetes** | **Remote terminal** |
| ![Kubernetes overview: node readiness, Pods, workload health and recent warning events](docs/images/en/kube.png) | ![Remote terminal: approved time windows and the root marker](docs/images/en/terminal.png) |
| **Skills** | **Host security** |
| ![43 built-in skills](docs/images/en/skills.png) | ![Host security findings](docs/images/en/security.png) |
| **Traces** | **Sign-in page** |
| ![Traces: filter by service, status and duration, with a span waterfall below](docs/images/en/traces.png) | ![Sign-in page](docs/images/en/login.png) |
| **Knowledge base** | **Doc search** |
| ![Knowledge base: imported runbooks and SOPs with type, owner and index status](docs/images/en/knowledge.png) | ![Doc search: keyword hits, with the full section on the right](docs/images/en/docsearch.png) |
| **Approval center** | **Workflow run** |
| ![Approval center: pending, completed and expired actions and terminal requests](docs/images/en/approvals.png) | ![Workflow: manual trigger, parallel queries, AI summary, status on every node](docs/images/en/workflow-run.png) |
| **Terminal session** | **Recorded replay** |
| ![Terminal session: request, approval, login user and online terminals](docs/images/en/terminal-session.png) | ![Recorded replay: the session replayed along a timeline](docs/images/en/terminal-replay.png) |
| **Report gallery** | **Report board** |
| ![Report gallery: thumbnails of investigation reports, briefs and chat boards](docs/images/en/reports.png) | ![Report board: conclusion, evidence, gaps, ranking and timeline](docs/images/en/report.png) |
| **16:9 export view** | **Service APM** |
| ![16:9 export view: one conclusion per slide; download offline HTML or save as PDF](docs/images/en/report-slides.png) | ![Service APM: requests, error rate, P95 latency, Apdex, latency heatmap and endpoint rankings](docs/images/en/apm.png) |
| **Observe overview** | **Topology layer view** |
| ![Observe overview: topology, service health and data sources at a glance](docs/images/en/overview.png) | ![Topology layer view: services, middleware and workloads banded by host and layer](docs/images/en/topology-layers.png) |

Every main page is described in the [product tour](docs/product-tour.en.md). The screenshots come from a real acceptance environment with host names and IPs replaced; the console UI currently has a dark theme only, and report exports use a light theme.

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

Requirements: Linux (x86_64 or aarch64), Docker Engine 20.10+ with the compose plugin 2.24+; 4 GB of memory (2 GB without the bundled observability stack) and 20 GB free on the data disk. Managed machines need no inbound ports; they only have to reach the console address.

Download `picus-0.1.3-linux-amd64.tar.gz` from the [release](https://github.com/shenhui027-arch/Picus/releases/tag/v0.1.3), verify it with the attached `.sha256`, then:

```bash
tar xzf picus-0.1.3-linux-amd64.tar.gz && cd picus-0.1.3-linux-amd64
sudo sh install.sh install
```

**Fully offline**: copy `picus-0.1.3-linux-amd64.tar.gz`, `picus-0.1.3-images-amd64.tar.gz` and their `.sha256` files into the network, then run:

```bash
sudo sh install.sh install --bundle picus-0.1.3-images-amd64.tar.gz
```

When the install finishes, open `http://<server address>:5280` and sign in as `admin`. If `security.initial_admin_password` in `application.yaml` is left empty, the initial password is the product default `123456`, so **change it right after signing in**. Then generate a one-time token under "Settings → Edge agents" and run the install command shown on that page on each managed machine; configure a model under "Settings → Models" to enable investigations and chat.

On Kubernetes, you can deploy the Edge as a DaemonSet using the offline image `picus-edge-0.1.3-oci.tar`. See [docs/Edge-Kubernetes.md](docs/Edge-Kubernetes.md) for the steps. A node can run both the host Edge and the DaemonSet Edge: the platform shows them as one device and splits the work between them ([details](docs/部署.md#同一节点装两种-edge)). Ports, data directory, backup and restore, upgrade, uninstall, TLS and Edge install options are in [docs/部署.md](docs/部署.md) (Simplified Chinese).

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

General settings live in one `application.yaml` (in the install directory, mode 600); apply changes with `sudo sh /opt/picus/install.sh apply`. Rule-like site additions go into the `catalog.d/` directory, not into compose or `.env`.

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

These are known in the current baseline (`0.1.3+ / 0.1.4-rc`):

- The "sustained rise" verdict on link RTT needs at least 30 minutes of history on the same link before the fault; when a short-connection link has sparse history it is judged "insufficient baseline", and the investigation relies on live sampling and model reasoning.
- On-demand tool loading (`v0.1.2`) lowered average input per investigation to about 320k tokens (cached), still short of the sub-250k goal, and occasional first-pass investigations hit the token budget before reaching a conclusion (completed by follow-up investigation); `v0.1.3` trims prefetched context before turn 1 to improve this further.
- Anomaly-detection rules require at least half a day of historical data before judging; newly added services rely on static alerts until then.
- Built-in anomaly rule pack names and annotations are currently in Simplified Chinese only.
- Remediations proposed in a chat session not linked to an incident do not appear in that incident's post-mortem.
- When a disk fills up, `HostDiskSpaceCritical` fires late (in acceptance only `HostDiskSpaceLow` fired within 10 minutes), and the root cause lacks file-level detail.
- Concurrent skill-tool calls to the same host are rejected; the model retries by itself.
- P4 incidents (for example a Pod restarting continuously) do not trigger automatic investigation by default.
- Incident titles produced by host checks are currently in Chinese only.
- In Kubernetes, after the Pod of a Deployment is recreated the topology shows a new node and the old one goes offline; their history is not joined.
- Components and versions that were not tested have no native read-only operations, and outside the verified range the model falls back to a diagnostic query. Doris is not covered because the test host did not meet its requirements.
- The console UI currently has a dark theme only (report exports use a light theme).
- The product documents are currently in Simplified Chinese only; the UI and this page are available in three languages.
- The platform does not do on-call scheduling and does not bundle a metrics collection suite for managed hosts; see section 8 of [docs/蓝图.md](docs/蓝图.md).

## Documentation

| Document | For whom |
|---|---|
| [Product tour](docs/product-tour.en.md) | Want to see it first: a screenshot and a note for each main page |
| [Supported components and versions](docs/components.en.md) | Which components and versions the skill tools cover, and how many operations each has |
| [User manual](docs/使用手册.md) | Users: where things are, what you can do and which role you need (Simplified Chinese) |
| [Deployment](docs/部署.md) | Implementers and operators: install, offline install, upgrade, backup, settings, Edge options, alert rules, TLS (Simplified Chinese) |
| [Edge on Kubernetes](docs/Edge-Kubernetes.md) | Deploy the Edge as a DaemonSet (Simplified Chinese) |
| [Blueprint](docs/蓝图.md) | Positioning, architecture, milestones and status (Simplified Chinese) |
| [Writing skills](docs/技能编写.md) | Write your own skill packages (Simplified Chinese) |
| [Skill tool boundaries](docs/设计/技能工具边界.md) | Coverage list and read-only boundary design (Simplified Chinese) |
| [Troubleshooting algorithm](docs/设计/排障算法.md) | The full path from evidence to candidates to report validation (Simplified Chinese) |
| [Verification checklist](docs/验证清单.md) | Items that need a real environment, with steps (Simplified Chinese) |
| [Changelog](CHANGELOG.md) | What changed in each version |

## Roadmap

`v0.1.2` and `v0.1.3` delivered change-to-skill distillation, on-demand tool loading, Edge merge per machine with in-container RTT sampling, anomaly-detection rule packs (periodic baseline + slow growth), trace flame graphs, cross-host terminal workspaces, and automated data retention. Next directions (`0.1.4` scope, directions only, no dates):

- **Lower investigation token cost**: tighten prefetched context and tool payloads further toward under 250k average input tokens per investigation and fewer first-pass budget exhaustions.
- **Multi-language rule packs**: add Traditional Chinese and English names and annotations to the built-in anomaly rule packs.
- **Complete component container tests**: finish verified container variant runs for SQL Server, Oracle, MongoDB, etcd, RocketMQ (plus Doris qualification).
- **Platform history & MCP write integration**: record Kubernetes workload version transitions under recent changes, and support approval-gated external MCP write tools in workflows and incident investigations.
