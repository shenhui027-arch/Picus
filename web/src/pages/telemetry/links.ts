import { rangePresets } from './common';

/**
 * Queries and links into the monitoring pages, built in one place so every page that points at
 * metrics, logs or traces of an object asks the same question the same way.
 */

/** A label value as a PromQL / LogQL double-quoted string: JSON's escapes are ones both languages read. */
export const quoted = (value: string) => JSON.stringify(value);

/**
 * A metrics panel query with `$host` filled in. The panels match with `=~"$host"`, so the value is
 * escaped as a regular expression first (an exact match on that one host), then as a string literal.
 */
export function withHost(query: string, host: string): string {
  const pattern = host ? host.replace(/[.*+?^${}()|[\]\\]/g, '\\$&').replace(/\\/g, '\\\\').replace(/"/g, '\\"') : '.*';
  return query.split('$host').join(pattern);
}

/** The metrics page with this PromQL as its ad-hoc query card. `$__rate_interval` is fine: the server fills it in for every range query. */
export const metricsHref = (query: string) => `/metrics?${new URLSearchParams({ query })}`;

/** The logs page running this LogQL; `seconds` is kept only when it is one of the picker's presets (the page ignores anything else). */
export function logsHref(query: string, seconds?: number): string {
  const params = new URLSearchParams({ q: query });
  if (seconds && rangePresets.some(preset => preset.seconds === seconds)) params.set('range', String(seconds));
  return `/logs?${params}`;
}

export const tracesHref = (service: string) => `/traces?${new URLSearchParams({ service })}`;

/** Every service's logs from one machine, on the logs page's own stream selector. */
export const hostLogQuery = (host: string) => `{service_name=~".+"} | host_name=${quoted(host)}`;

export const serviceLogQuery = (service: string) => `{service_name=${quoted(service)}}`;

/** Calls a service handled, by outcome; the span kinds are the ones the services page counts as "handled". A namespace or environment narrows it to that identity. */
export function serviceCallsQuery(service: string, namespace = '', environment = ''): string {
  const identity = [namespace && `service_namespace=${quoted(namespace)}`, environment && `deployment_environment=${quoted(environment)}`].filter(Boolean).map(label => `,${label}`).join('');
  return `sum by (status_code) (rate(traces_spanmetrics_calls_total{service=${quoted(service)}${identity},span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER"}[5m]))`;
}

/** Requests into something the service graph sees as a server (a database, a cache, an external system), by caller. */
export const serverCallsQuery = (name: string) => `sum by (client) (rate(traces_service_graph_request_total{server=${quoted(name)}}[5m]))`;

/** One way the service graph names an instance: the server name, and the address, port and caller when known. */
export interface ServerTarget { name: string; address?: string; port?: number; client?: string }

/** Requests into one instance, by caller: every name it goes by, each narrowed to its address, port and caller when known. */
export function instanceCallsQuery(targets: ServerTarget[]): string {
  const series = targets.map(target => {
    const labels = [`server=${quoted(target.name)}`];
    if (target.address) labels.push(`client_server_address=${quoted(target.address)}`);
    if (target.port) labels.push(`client_server_port=${quoted(String(target.port))}`);
    if (target.client) labels.push(`client=${quoted(target.client)}`);
    return `rate(traces_service_graph_request_total{${labels.join(',')}}[5m])`;
  });
  return `sum by (client) (${series.join(' or ')})`;
}

/** CPU use of one machine, the way the metrics page's CPU panel measures it. */
export const hostCpuQuery = (host: string) =>
  `100 * (1 - sum by (host_name) (rate(system_cpu_time_seconds_total{state="idle",host_name=${quoted(host)}}[5m])) / sum by (host_name) (rate(system_cpu_time_seconds_total{host_name=${quoted(host)}}[5m])))`;
