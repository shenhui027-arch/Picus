import type { TraceMetricNames } from './common';
import { fixedRange, parseRangeSeconds, rangePresets } from './query';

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
export function metricsHref(query: string, seconds?: number, scope?: ServiceIdentity & FixedWindow & { service?: string }) {
  const params = new URLSearchParams({ tab: 'metrics', query });
  if (scope?.service) params.set('service', scope.service);
  if (scope?.namespace) params.set('namespace', scope.namespace);
  if (scope?.environment) params.set('environment', scope.environment);
  return `/explore?${withWindow(params, scope, seconds)}`;
}

/** The logs tab in Explore running this LogQL; `seconds` is kept only when it is one of the picker's presets (the page ignores anything else). */
export const logsHref = (query: string, seconds?: number) => `/explore?${withPresetRange(new URLSearchParams({ tab: 'logs', q: query }), seconds)}`;

interface ServiceIdentity { namespace?: string; environment?: string }
interface FixedWindow { from?: number; to?: number }

/** Preserve an exact selection before falling back to a rolling preset. */
export function observationWindow(params: URLSearchParams) {
  const fixed = fixedRange(params.get('from'), params.get('to'));
  if (fixed) return { interval: { from: fixed.start, to: fixed.end } };
  return { seconds: params.has('range') ? parseRangeSeconds(params.get('range')) : undefined };
}

function withWindow(params: URLSearchParams, window: FixedWindow | undefined, seconds?: number): URLSearchParams {
  if (window?.from !== undefined && window.to !== undefined) {
    params.set('from', String(window.from));
    params.set('to', String(window.to));
  } else {
    withPresetRange(params, seconds);
  }
  return params;
}

/** Open the operational map in the incident's observation window, not the report selector's scope. */
export function incidentTopologyHref(incidentId: number | string, search: URLSearchParams) {
  const { interval, seconds } = observationWindow(search);
  return `/topology?${withWindow(new URLSearchParams({ incident: String(incidentId) }), interval, seconds)}`;
}

export function scopedLogsHref(scope: ServiceIdentity & FixedWindow & { service?: string; host?: string }, seconds?: number): string {
  const params = new URLSearchParams({ tab: 'logs' });
  if (scope.service) params.set('service', scope.service);
  if (scope.host) params.set('host', scope.host);
  if (scope.namespace) params.set('namespace', scope.namespace);
  if (scope.environment) params.set('environment', scope.environment);
  return `/explore?${withWindow(params, scope, seconds)}`;
}

export function tracesHref(
  service: string,
  seconds?: number,
  extra?: ServiceIdentity & FixedWindow & {
    endpoint?: string; instance?: string; minDurationMs?: number; maxDurationMs?: number | null;
    scope?: 'span' | 'trace'; trace?: string; serviceScope?: boolean;
  },
) {
  const params = new URLSearchParams({ tab: 'traces', service });
  if (extra?.endpoint) params.set('endpoint', extra.endpoint);
  if (extra?.instance) params.set('instance', extra.instance);
  if (extra?.minDurationMs !== undefined) params.set('min', String(extra.minDurationMs));
  if (extra?.maxDurationMs != null) params.set('max', String(extra.maxDurationMs));
  if (extra?.scope) params.set('scope', extra.scope);
  if (extra?.namespace) params.set('namespace', extra.namespace);
  if (extra?.environment) params.set('environment', extra.environment);
  if (extra?.serviceScope) params.set('service_scope', '1');
  if (extra?.trace) params.set('trace', extra.trace);
  return `/explore?${withWindow(params, extra, seconds)}`;
}

/** Every service's logs from one machine, on the logs page's own stream selector. */
export const hostLogQuery = (host: string, serviceLabel = 'service_name') => `${defaultLogQuery(serviceLabel)} | ${exactly('host_name', host)}`;

export const defaultLogQuery = (serviceLabel = 'service_name') => `{${serviceLabel}=~".+"}`;

/** The stream selector for one service's logs, which also scopes the label probes to that service. */
export const logServiceSelector = (serviceLabel: string, service: string) => `{${exactly(serviceLabel, service)}}`;

export const logIdentityLabels = ['service_namespace', 'deployment_environment_name', 'deployment_environment'] as const;
type LogIdentityLabel = (typeof logIdentityLabels)[number];

export function logServiceScope(params: URLSearchParams, values: Partial<Record<LogIdentityLabel, string[]>> = {}) {
  const namespace = values.service_namespace?.length === 0 ? '' : params.get('namespace') ?? '';
  const requested = params.get('environment') ?? '';
  const aliases = ['deployment_environment_name', 'deployment_environment'] as const;
  const environmentLabel = aliases.find(label => values[label]?.includes(requested))
    ?? aliases.find(label => values[label]?.length)
    ?? aliases.find(label => values[label] === undefined);
  return { namespace, environment: environmentLabel ? requested : '', environmentLabel };
}

export function traceServiceScope(namespace: string, environment: string, tags?: { items: string[]; truncated: boolean }) {
  if (!tags || tags.truncated) return { namespace, environment };
  return {
    namespace: tags.items.includes('resource.service.namespace') ? namespace : '',
    environment: tags.items.some(tag => tag === 'resource.deployment.environment' || tag === 'resource.deployment.environment.name') ? environment : '',
  };
}

export function exploreLogQuery(params: URLSearchParams, serviceLabel = 'service_name', scope = logServiceScope(params)): string {
  const explicit = params.get('q');
  if (explicit !== null) return explicit;
  const service = params.get('service');
  const host = params.get('host');
  const trace = params.get('trace_id');
  const keyword = params.get('source') === 'loki' ? params.get('keyword') : null;
  let query = defaultLogQuery(serviceLabel);
  if (service || scope.environment) {
    const matchers = [hostMatcher(serviceLabel, service ?? '')];
    if (service && scope.namespace) matchers.push(exactly('service_namespace', scope.namespace));
    if (scope.environment && scope.environmentLabel) matchers.push(exactly(scope.environmentLabel, scope.environment));
    query = `{${matchers.join(',')}}`;
  }
  if (host) query += ` | ${exactly('host_name', host)}`;
  if (trace) query += ` | ${exactly('trace_id', trace)}`;
  if (keyword) query += ' |= ' + quoted(keyword);
  return query;
}

/** Inspect sample presence across span kinds, including counters whose rate cannot be calculated. */
export function serviceSamplesQuery(metrics: TraceMetricNames, service: string, namespace: string, environment: string) {
  const identity = [exactly(metrics.service_label, service), exactly('service_namespace', namespace), exactly('deployment_environment', environment)];
  return `count by (span_kind) (${metrics.span_requests}{${identity.join(',')}})`;
}

/** Calls a service handled, by outcome; the span kinds are the ones the services page counts as "handled". A namespace or environment narrows it to that identity. */
export function serviceCallsQuery(metrics: TraceMetricNames, service: string, namespace?: string, environment?: string, byStatus = true): string {
  const identity = [exactly(metrics.service_label, service)];
  if (namespace !== undefined) identity.push(exactly('service_namespace', namespace));
  if (environment !== undefined) identity.push(exactly('deployment_environment', environment));
  const grouping = byStatus ? ` by (${metrics.status_label})` : '';
  return `sum${grouping} (rate(${metrics.span_requests}{${identity.join(',')},${metrics.inbound_matcher}}[5m]))`;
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
