# Northwind Cloud Runbook: Order Platform Operations

## Purpose and Scope

This runbook describes how the platform operations team at Northwind Cloud keeps the order platform healthy. It covers the services that handle checkout, payment callbacks and order status queries, along with the MySQL cluster and the Redis cache that sit behind them. It does not cover the analytics warehouse or the internal HR systems, which have their own documents.

The audience is the on-call engineer. You are expected to know how to use kubectl, read a Grafana dashboard and open an incident ticket. You are not expected to know the internals of every service, which is why each section below tries to be self-contained and states its own prerequisites.

Every command in this document targets the production cluster unless it says otherwise. Hostnames such as db-primary.example.com and addresses such as 10.20.30.11 are examples that match the layout of the staging environment, so check the inventory page before you paste anything into a terminal. When a step modifies state, it is marked with the word "changes". Steps without that word are read-only and safe to repeat.

## Alert Triage

When a page arrives, resist the urge to start fixing things immediately. The first two minutes should be spent deciding what kind of problem you are looking at, because the correct response to a bad deployment is very different from the correct response to a failing disk.

Work through the following steps in order and stop as soon as you find a clear cause:

1. Acknowledge the page in the alerting tool so that the escalation timer stops.
2. Open the service overview dashboard and note which panels turned red and at what time.
3. Check the deployment history for the affected service. If a release finished within thirty minutes before the alert, treat it as the primary suspect.
4. Check the infrastructure status page for cloud provider incidents in the region.
5. Look at the error logs for the last fifteen minutes and group them by message. A single repeated message usually points to one dependency.
6. Decide whether the incident is P1, P2 or lower using the severity table later in this document.
7. Post a short note in the incident channel with the time, the symptom and your current hypothesis.

If you cannot form a hypothesis within ten minutes, call the secondary on-call engineer. Asking for a second pair of eyes early is expected and is never held against you.

## Checking Service Health

The fastest way to see the state of the order service is to combine the Kubernetes view with a direct probe. The commands below are all read-only. They assume that your kubeconfig points at the production cluster and that the namespace is called shop.

```bash
#!/usr/bin/env bash
# Quick health snapshot for the order platform
set -u

NS=shop
APP=order-api

echo "== Pods =="
kubectl get pods -n "$NS" -l app="$APP" -o wide

echo "== Recent events =="
kubectl get events -n "$NS" --sort-by=.lastTimestamp | tail -n 15

echo "== Restart counts =="
kubectl get pods -n "$NS" -l app="$APP" \
  -o custom-columns=NAME:.metadata.name,RESTARTS:.status.containerStatuses[0].restartCount

echo "== Probe =="
curl -s -o /dev/null -w "status=%{http_code} time=%{time_total}s\n" \
  https://api.example.com/v1/orders/health
```

Read the output from top to bottom. Pods that are not Running, restart counts above three in the last hour and probe times above one second all deserve a closer look. If the probe fails but every pod looks healthy, suspect the ingress layer or the load balancer rather than the application itself.

## Database Failover

The order database runs as one primary and two replicas. Automatic failover is deliberately disabled, because past experience showed that a flapping network could cause the automation to promote a replica while the primary was still accepting writes. A human must make the decision to fail over, and this section describes how to do it safely.

Before you begin, confirm that the primary is really unavailable and not just slow. Try to connect from two different hosts. If the primary answers from one host but not the other, you are looking at a network problem and a failover would make things worse.

To promote a replica, follow these steps. Every step changes state, so read them all before running the first one.

1. Pick the replica with the smallest replication lag. Compare the executed GTID sets rather than relying on the lag number alone.
2. Stop traffic to the old primary by setting the load balancer pool to drain, or by shutting down the instance if it is reachable.
3. On the chosen replica, wait until the relay log has been fully applied.
4. Run the promotion command, which clears the replica configuration and makes the instance writable.
5. Point the remaining replica at the new primary and verify that replication resumes.
6. Update the service endpoint so that applications connect to the new primary.
7. Run the smoke test suite and watch the error rate for at least fifteen minutes.

Record the exact time of each step in the incident ticket. The old primary must not rejoin the cluster until it has been rebuilt from a fresh backup, because it may hold transactions that were never replicated.

## Cache and Queue Recovery

The Redis cache stores session data and a short-lived copy of product prices. Losing the cache is painful but not catastrophic, since every entry can be rebuilt from the database. The real danger is the thundering herd that follows a restart, when thousands of requests miss the cache at once and land on the database together.

If you have to restart or replace a cache node, warm it before you let full traffic return. The warm-up job reads the hundred thousand most requested keys and writes them back in batches. Run it with a rate limit so that it does not become the cause of the next incident.

The message queue is different. Messages in the payment callback queue represent money that has already moved, so they must never be discarded. If consumers fall behind, scale them up rather than purging the queue. If a poison message blocks a consumer, move it to the dead letter queue by hand and open a ticket for the owning team to inspect it later.

## Configuration Reference

Service settings live in a ConfigMap that is rendered by the release pipeline. The following excerpt shows the settings that matter most during an incident. Do not edit the live object directly, because the next release will overwrite your change and nobody will remember why it was made.

```yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: order-api-config
  namespace: shop
data:
  APP_ENV: production
  LOG_LEVEL: warn
  DB_HOST: db-primary.example.com
  DB_PORT: "3306"
  DB_POOL_MAX: "40"
  DB_POOL_IDLE: "10"
  DB_CONNECT_TIMEOUT_MS: "500"
  CACHE_ADDR: 10.20.30.31:6379
  CACHE_TTL_SEC: "300"
  PAYMENT_ENDPOINT: https://pay.example.com/api/v2
  PAYMENT_TIMEOUT_MS: "2500"
  FEATURE_NEW_CHECKOUT: "true"
  FEATURE_COUPON_STACK: "false"
  application.yaml: |
    server:
      port: 8080
      shutdown_grace_sec: 30
    retry:
      max_attempts: 3
      backoff:
        initial: 100ms
        multiplier: 2.0
        max: 2s
    metrics:
      enabled: true
      path: /metrics
```

When you need a temporary change, for example to disable a feature flag, use the release pipeline's emergency override. It records who made the change and expires it automatically after twenty-four hours, which is long enough for the owning team to ship a proper fix.

## Severity and Response Targets

Severity is decided by customer impact, not by how alarming the dashboard looks. The table below lists the targets that the team commits to. If an incident sits between two levels, choose the higher one and downgrade later when the facts are clear.

| Level | Typical symptom | Acknowledge within | Update cadence | Who is engaged |
| --- | --- | --- | --- | --- |
| P1 | Checkout unavailable or data loss risk | 5 minutes | Every 15 minutes | On-call, secondary, duty manager |
| P2 | Checkout slow or partially failing | 15 minutes | Every 30 minutes | On-call, service owner |
| P3 | Non-critical feature degraded | 2 hours | Every 4 hours | On-call |
| P4 | Cosmetic issue or informational alert | Next business day | On resolution | Service owner |
| P1-S | Suspected security breach | 5 minutes | Every 15 minutes | On-call, security lead |
| P2-C | Certificate expiring in under 7 days | 1 hour | Daily | Platform team |
| P2-B | Backup missing for more than 50 hours | 30 minutes | Every 2 hours | Database team |
| P3-Q | Queue backlog above 100000 messages | 2 hours | Every 4 hours | Service owner |
| P3-D | Disk forecast to fill within 7 days | 4 hours | Daily | Platform team |
| P4-N | Noisy alert awaiting rule tuning | Next business day | Weekly | Alert owner |

## Closing an Incident

An incident is closed only when the service has been healthy for a full observation window, normally thirty minutes for P2 and sixty minutes for P1. Closing early is a common mistake, because many problems return as soon as the engineer who fixed them looks away.

Before closing, make sure that the following items are done:

- The customer-facing status page has been updated to show the issue as resolved.
- Any temporary changes, such as feature flags, scaled-up replicas or paused pipelines, have been either reverted or documented with an owner and an expiry date.
- The incident ticket contains a clear timeline written in the order in which things happened, not in the order in which you remember them.
- The review meeting has been scheduled within three working days for every P1 and P2 incident.

The review is blameless. The goal is to learn which signals were missing, which assumptions turned out to be wrong and which pieces of this runbook were unclear. If you stumbled over a step while following it, fix the step in the same week while the memory is fresh. A runbook that is only corrected during calm periods becomes less accurate every month.
