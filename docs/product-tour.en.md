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

The result of an AI investigation: root cause, root-cause candidates, refutation attempt, blind spots, evidence and gaps. The top right shows duration, tool calls and tokens; a person can confirm, reject ("Not this cause") or re-analyze.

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

## Skills

![Skills](images/en/skills.png)

39 built-in skills plus your own. Each card shows the tools it uses, whether it is enabled and how often it was used; skill packages that follow the Agent Skills specification can be uploaded.

Approvals, workflows, inspections, the knowledge base, document search, alert rules, MCP and settings are described in the [user manual](使用手册.md).
