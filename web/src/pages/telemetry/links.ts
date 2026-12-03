import { rangePresets, type TraceMetricNames } from './common';

/**
 * Queries and links into the monitoring pages, built in one place so every page that points at
 * metrics, logs or traces of an object asks the same question the same way.
 */

/** A label value as a PromQL / LogQL double-quoted string: JSON's escapes are ones both languages read. */
export const quoted = (value: string) => JSON.stringify(value);

/** A panel query with `$sel`, the matchers that pick its object, filled in. */
export const withSelector = (query: string, sel: string) => query.split('$sel').join(sel);

/** `label="value"`, one matcher for `$sel`. */
export const exactly = (label: string, value: string) => `${label}=${quoted(value)}`;

/** The matcher for one host on the metrics page, or for every host when none is picked. */
export const hostMatcher = (label: string, host: string) => (host ? exactly(label, host) : `${label}=~".+"`);

function withPresetRange(params: URLSearchParams, seconds?: number): URLSearchParams {
  if (seconds && rangePresets.some(preset => preset.seconds === seconds)) params.set('range', String(seconds));
  return params;
}

/** The metrics tab in Explore with this PromQL as its ad-hoc query card. `$__rate_interval` is fine: the server fills it in for every range query. */
export const metricsHref = (query: string, seconds?: number) => `/explore?${withPresetRange(new URLSearchParams({ tab: 'metrics', query }), seconds)}`;

/** The logs tab in Explore running this LogQL; `seconds` is kept only when it is one of the picker's presets (the page ignores anything else). */
export const logsHref = (query: string, seconds?: number) => `/explore?${withPresetRange(new URLSearchParams({ tab: 'logs', q: query }), seconds)}`;

export function scopedLogsHref(scope: { service?: string; host?: string }, seconds?: number): string {
  const params = new URLSearchParams({ tab: 'logs' });
  if (scope.service) params.set('service', scope.service);
  if (scope.host) params.set('host', scope.host);
  return `/explore?${withPresetRange(params, seconds)}`;
}

export function tracesHref(
  service: string,
  seconds?: number,
  extra?: {
    endpoint?: string; minDurationMs?: number; maxDurationMs?: number | null;
    scope?: 'span' | 'trace'; from?: number; to?: number; trace?: string;
    namespace?: string; environment?: string;
  },
) {
  const params = new URLSearchParams({ tab: 'traces', service });
  if (extra?.endpoint) params.set('endpoint', extra.endpoint);
  if (extra?.minDurationMs !== undefined) params.set('min', String(extra.minDurationMs));
  if (extra?.maxDurationMs != null) params.set('max', String(extra.maxDurationMs));
  if (extra?.scope) params.set('scope', extra.scope);
  if (extra?.namespace) params.set('namespace', extra.namespace);
  if (extra?.environment) params.set('environment', extra.environment);
  if (extra?.from !== undefined && extra?.to !== undefined) {
    params.set('from', String(extra.from));
    params.set('to', String(extra.to));
  } else {
    withPresetRange(params, seconds);
  }
  if (extra?.trace) params.set('trace', extra.trace);
  return `/explore?${params}`;
}

/** Every service's logs from one machine, on the logs page's own stream selector. */
export const hostLogQuery = (host: string, serviceLabel = 'service_name') => `${defaultLogQuery(serviceLabel)} | ${exactly('host_name', host)}`;

export const defaultLogQuery = (serviceLabel = 'service_name') => `{${serviceLabel}=~".+"}`;

export function exploreLogQuery(params: URLSearchParams, serviceLabel = 'service_name'): string {
  const explicit = params.get('q');
  if (explicit !== null) return explicit;
  const service = params.get('service');
  const host = params.get('host');
  const trace = params.get('trace_id');
  let query = service ? `{${exactly(serviceLabel, service)}}` : defaultLogQuery(serviceLabel);
  if (host) query += ` | ${exactly('host_name', host)}`;
  if (trace) query += ` | ${exactly('trace_id', trace)}`;
  return query;
}

/** Calls a service handled, by outcome; the span kinds are the ones the services page counts as "handled". A namespace or environment narrows it to that identity. */
export function serviceCallsQuery(metrics: TraceMetricNames, service: string, namespace = '', environment = '', byStatus = true): string {
  const identity = [namespace && `service_namespace=${quoted(namespace)}`, environment && `deployment_environment=${quoted(environment)}`].filter(Boolean).map(label => `,${label}`).join('');
  const grouping = byStatus ? ` by (${metrics.status_label})` : '';
  return `sum${grouping} (rate(${metrics.span_requests}{${exactly(metrics.service_label, service)}${identity},${metrics.inbound_matcher}}[5m]))`;
}

/** Requests into something the service graph sees as a server (a database, a cache, an external system), by caller. */
export const serverCallsQuery = (metrics: TraceMetricNames, name: string) => `sum by (client) (rate(${metrics.graph_requests}{server=${quoted(name)}}[5m]))`;

/** One name the service graph knows an instance by, and the environment of its callers and its db.system when known. */
interface ServerTarget { name: string; environment?: string; system?: string }

/** Requests into one instance, by caller: every name it goes by, each in its callers' environment. */
export function instanceCallsQuery(metrics: TraceMetricNames, targets: ServerTarget[]): string {
  const series = targets.map(target => {
    const environment = target.environment ? `,client_deployment_environment=${quoted(target.environment)}` : '';
    const system = target.system ? `,client_db_system=${quoted(target.system)}` : '';
    return `rate(${metrics.graph_requests}{server=${quoted(target.name)}${environment}${system}}[5m])`;
  });
  return `sum by (client) (${series.join(' or ')})`;
}
