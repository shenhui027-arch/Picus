import { rangePresets } from './common';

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

export function tracesHref(
  service: string,
  seconds?: number,
  extra?: { endpoint?: string; minDurationMs?: number; from?: number; to?: number; trace?: string },
) {
  const params = new URLSearchParams({ tab: 'traces', service });
  if (extra?.endpoint) params.set('endpoint', extra.endpoint);
  if (extra?.minDurationMs) params.set('min', String(extra.minDurationMs));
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
export const hostLogQuery = (host: string) => `{service_name=~".+"} | host_name=${quoted(host)}`;

export const serviceLogQuery = (service: string) => `{service_name=${quoted(service)}}`;

export const defaultLogQuery = '{service_name=~".+"}';

export function exploreLogQuery(params: URLSearchParams): string {
  const explicit = params.get('q');
  if (explicit !== null) return explicit;
  const service = params.get('service');
  const host = params.get('host');
  if (!service) return host ? hostLogQuery(host) : defaultLogQuery;
  const selector = serviceLogQuery(service);
  return host ? `${selector} | ${exactly('host_name', host)}` : selector;
}

/** Calls a service handled, by outcome; the span kinds are the ones the services page counts as "handled". A namespace or environment narrows it to that identity. */
export function serviceCallsQuery(service: string, namespace = '', environment = ''): string {
  const identity = [namespace && `service_namespace=${quoted(namespace)}`, environment && `deployment_environment=${quoted(environment)}`].filter(Boolean).map(label => `,${label}`).join('');
  return `sum by (status_code) (rate(traces_spanmetrics_calls_total{service=${quoted(service)}${identity},span_kind=~"SPAN_KIND_SERVER|SPAN_KIND_CONSUMER"}[5m]))`;
}

/** Requests into something the service graph sees as a server (a database, a cache, an external system), by caller. */
export const serverCallsQuery = (name: string) => `sum by (client) (rate(traces_service_graph_request_total{server=${quoted(name)}}[5m]))`;

/** One name the service graph knows an instance by, and the environment of its callers and its db.system when known. */
interface ServerTarget { name: string; environment?: string; system?: string }

/** Requests into one instance, by caller: every name it goes by, each in its callers' environment. */
export function instanceCallsQuery(targets: ServerTarget[]): string {
  const series = targets.map(target => {
    const environment = target.environment ? `,client_deployment_environment=${quoted(target.environment)}` : '';
    const system = target.system ? `,client_db_system=${quoted(target.system)}` : '';
    return `rate(traces_service_graph_request_total{server=${quoted(target.name)}${environment}${system}}[5m])`;
  });
  return `sum by (client) (${series.join(' or ')})`;
}
