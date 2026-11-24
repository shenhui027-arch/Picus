# Product tour

[README](../README.en.md)

The main pages of the Picus console. The screenshots come from a real acceptance environment (three hosts, a k3s cluster, dozens of services and middleware); host names and IPs are replaced, and the UI currently has a dark theme only. Per-page operations and permissions are in the [user manual](使用手册.md), which is currently in Simplified Chinese. Report text and chat answers in these screenshots are model output in Chinese.

## Sign in

![Sign in](images/en/login.png)

Sign in as `admin`. If the initial password is left empty it is the product default, so change it right after signing in. The language can be switched at the bottom right.

## Home

![Home](images/en/home.png)

Four blocks: incidents in progress, active alerts, asset health (hosts, Kubernetes, network devices, services), and what is waiting for you plus recent changes. Each block loads on its own; categories that are not connected show "Not connected".

## Topology

![Topology](images/en/topology.png)

Traces, Edge, SNMP / LLDP / ARP and Kubernetes are fused automatically. The number on a link is the calls or connections it carries; dashed links are disconnected. Filter by host, business system or category, and toggle "Show disconnected".

## Alerts and incidents

![Alerts and incidents](images/en/incidents.png)

Alerts are merged into incidents, one incident group per row. Filter by status and severity; other tabs hold active alerts, silences, notification policies, inhibition rules, fusion rules and investigation settings.

## Incident detail and root-cause report

![Incident detail and root-cause report](images/en/incident.png)

The result of an AI investigation: root cause, root-cause candidates, refutation attempt, blind spots, evidence and gaps. The top right shows duration, tool calls and tokens; you can confirm, reject ("Not this cause") or re-analyze.

## Another incident report

![Another incident report](images/en/incident-2.png)

Every piece of evidence has a reference number (E5, E6...) and names the tool it came from; expand it to see the raw result. When the baseline is insufficient or nothing stands out, the report says so.

## AI assistant

![AI assistant](images/en/assistant.png)

The chat page (open the drawer from any page with `Ctrl / ⌘ + I`). The assistant queries components with read-only skill tools; facts in the answer carry `[E4]`-style references and a separate section lists what could not be confirmed.

## Host detail

![Host detail](images/en/host.png)

CPU, memory, disk and network trends, container metrics, related incidents, restart records, host security and recent changes. A remote terminal can be requested from the top right.

## Service monitoring

![Service monitoring](images/en/services.png)

Request rate, error rate, P99 latency and trends. Components without traces are judged alive from Prometheus `up` plus the ports and processes the Edge reports, and the basis is listed.

## Traces

![Traces](images/en/traces.png)

Filter by service, status, duration and time; the span waterfall is shown below, with a jump to the logs of the same period.

## Kubernetes

![Kubernetes](images/en/kube.png)

Cluster overview: node readiness, namespaces, Pods, capacity, workload health, most-restarted Pods and recent warning events. Further tabs cover nodes, workloads, Pods, services and ingress, and events.

## Host security

![Host security](images/en/security.png)

Findings from the Edge read-only scans, filterable by level, category, host and rule. Open one to see evidence, baseline, related topology and concurrent alerts.

## Remote terminal

![Remote terminal](images/en/terminal.png)

The list of terminal windows: device, requester, approver, login user (root is clearly marked), time and sessions. Every session is recorded and can be replayed.

![Terminal session](images/en/terminal-session.png)

Expand a row to see each terminal's start time, duration and traffic; an admin can end the window, or force-end a single terminal.

![Recorded replay](images/en/terminal-replay.png)

Once the session has ended it can be replayed: the commands and output are replayed along a timeline, and the panel on the right lists the other terminals in the same window.

## Knowledge base

![Knowledge base](images/en/knowledge.png)

Import runbooks, SOPs, past cases and product manuals (Markdown, plain text, Word, PDF). The list shows type, service, environment, owner, update date and index status; open a document to read it, edit its properties or download the original. Without an embedding model, search is keyword-only (basic mode) and the page offers "Configure an embedding model".

![Document detail](images/en/document.png)

## Doc search

![Doc search](images/en/docsearch.png)

Filter by type, service and environment. Matching sections are highlighted and the full section is read out on the right; open the full text or download the original. You can also look for similar content by meaning and bring in linked documents.

## Knowledge-base answers

![Knowledge-base answer with references](images/en/assistant-kb.png)

Turn on "Knowledge base" in the AI assistant and the answer follows the runbook steps, with facts followed by references such as `[E1]`. When the metrics source has no such data the assistant says so and asks for the application name and time window. Anything that changes the environment is only proposed and goes through approval. The documents in these screenshots are Chinese sample documents, so the answer text is Chinese.

## Approval center

![Approval center](images/en/approvals.png)

Catalog actions (restart a service, clean old files, collect diagnostics) and terminal requests are approved in one place: Waiting for me, Waiting on others, Requested by me, and All. Self-approval is off by default, so a request you raised yourself waits for another admin.

## Workflows

![Workflow list](images/en/workflows.png)

![Workflow run](images/en/workflow-run.png)

Nodes on the canvas can be manual, event or scheduled triggers, queries, AI steps, notifications and approval actions. The run above was triggered by hand: it queries devices and incidents in parallel, then AI summarises them into a digest. Each node shows its status; open it to see input and output. The workflow's name and node titles are text entered when it was created.

## Skills

![Skills](images/en/skills.png)

39 built-in skills plus your own. Each card shows the tools it uses, whether it is enabled and how often it was used; skill packages that follow the Agent Skills specification can be uploaded.

Inspections, alert rules, MCP and settings are described in the [user manual](使用手册.md).
