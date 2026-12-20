# Picus · Product tour

[Picus](../README.en.md) · [简体中文](界面导览.md) · **English** · [繁體中文](product-tour.zh-TW.md)

Captured locally with the `0.1.4-rc.42` console using sanitized drill data. Conversations and sensitive fields use examples. Some descriptions have been localized.

[On-call overview](#on-call-overview) · [Observability](#observability) · [Service topology](#service-topology) · [Service performance](#service-performance) · [Trace waterfall](#trace-waterfall) · [Incident investigation](#incident-investigation) · [AI assistant](#ai-assistant) · [Knowledge center](#knowledge-center) · [Workflows](#workflows)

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

Follow calls across services. Switch to architecture or deployment to check shared dependencies. Check telemetry coverage before interpreting a quiet link as a failure.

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

## AI assistant

This simulated conversation compares timings before and after the slowdown. Select chart data to include it in a follow-up question, then review and send it yourself.

![AI assistant](images/en/assistant.png)

## Knowledge center

See where documents came from, how the index grew and which findings became reusable cases. The index panel identifies the active retrieval mode.

![Knowledge center](images/en/knowledge.png)

## Workflows

Start with a scheduled digest or a workflow example. Review the trigger and each step. Write operations still require approval.

![Workflows](images/en/workflows.png)

[Picus](../README.en.md) · [Supported components](components.en.md) · [View the sign-in screen](images/en/login.png)
