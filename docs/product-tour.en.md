# Picus · Product tour

[Picus](../README.en.md) · [简体中文](界面导览.md) · **English** · [繁體中文](product-tour.zh-TW.md)

Captured in a 1920 × 945 browser viewport using the `v0.1.5` console. The tour replays sanitized drill data locally and uses synthetic examples for conversations, traces, terminal sessions and host security. Some descriptions are localized.

[On-call overview](#on-call-overview) · [Observability](#observability) · [Service topology](#service-topology) · [Service performance](#service-performance) · [Trace waterfall](#trace-waterfall) · [Incident investigation](#incident-investigation) · [Report export and slide preview](#report-export-and-slide-preview) · [AI assistant](#ai-assistant) · [Knowledge center](#knowledge-center) · [Workflows](#workflows)

## On-call overview

Compare request rate, error rate and P99 latency with active incidents and asset health. The service list can flag a problem even when no incident is open.

![On-call overview](images/en/overview.png)

<details>
<summary>See the light overview (Simplified Chinese)</summary>

![See the light overview (Simplified Chinese)](images/overview-light.png)

</details>

## Observability

Use traffic peaks and service health to decide whether the change affects several services or just one.

![Observability](images/en/observe.png)

## Service topology

Select a service to inspect its dependencies and metric trends in the right sidebar. Switch to the architecture view to check shared dependencies. Check telemetry coverage before interpreting a quiet link as a failure.

![Service topology](images/en/topology.png)

[View the layered architecture](images/en/layers.png)

## Service performance

Compare throughput, errors, latency percentiles and Apdex over the same interval. Narrow the search to an endpoint or instance.

![Service performance](images/en/service.png)

## Trace waterfall

Inspect the client and server spans for one request. Of the 324 ms spent waiting for an estimate, only 0.01 ms was spent processing it in quote. Select a span to check the operation, address and response code.

![Trace waterfall](images/en/traces.png)

## Incident investigation

Read the proposed cause and check the TCP round-trip time in E22. It supports a transport delay, but more evidence is needed to locate the hop. A resolved incident can still await human review.

![Incident investigation](images/en/incident.png)

## Report export and slide preview

Open a published investigation report and choose the 16:9 preview. Check the title, time range and evidence before exporting to PPTX. This example has three incomplete blocks. The preview flags them for review before sharing.

![Report export and slide preview](images/en/slides.png)

## AI assistant

The assistant streams interactive declarative panels (GenUI) as it answers: hero summaries with KPIs, semantically colored call topologies, ECharts trends with bidirectional cross-highlighting, `ViewSwitch` / `CompareCard` comparisons, live `WhatIf` sliders, governed `ActionBar` shortcuts, and sandboxed `VisualCanvas` mechanism diagrams—all convertible into structured reports.

![AI assistant](images/en/assistant.png)

[Download the DeepSeek Flash recording](https://github.com/shenhui027-arch/Picus/raw/refs/heads/master/docs/images/picus-v0.1.5-deepseek.mp4) to see the full workflow across Overview, interactive GenUI panels, live `What-If` simulation, interactive `VisualCanvas` state toggling, structured report export, and Service Topology. The conversation is in Chinese.

## Knowledge center

See where documents came from, how the index grew and which findings became reusable cases. The index panel identifies the active retrieval mode.

![Knowledge center](images/en/knowledge.png)

## Workflows

Start with a scheduled digest or a workflow example. Review the trigger and each step. Write operations still require approval.

![Workflows](images/en/workflows.png)

[Picus](../README.en.md) · [Supported components](components.en.md) · [View the sign-in screen](images/en/login.png)
