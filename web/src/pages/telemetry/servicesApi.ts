import { useQueries, type QueryClient, type QueryFunctionContext } from '@tanstack/react-query';
import { api } from '../../lib/api';
import type { Coded } from '../../lib/coded';
import { serviceEntriesQuery, type MiddlewareInstance } from '../devices/api';
import type { TraceMetricNames } from './common';
import { fixedRange, parseRangeSeconds, queryString, type TimeRange } from './query';

/** Missing or unreliable measurements leave the verdict unknown. */
export type ServiceStatus = 'ok' | 'degraded' | 'down' | 'idle' | 'unknown';

export interface ServiceDependency {
  name: string;
  /** Callee identity; both empty when it cannot be matched to a known traced service. */
  namespace: string;
  environment: string;
  status: 'ok' | 'degraded' | 'down' | 'idle' | 'unknown';
}

/** A service with trace metrics: identified by namespace, environment and name together. */
export interface ServiceSummary {
  /** Overrides the page dialect when this identity reports through another collector. */
  trace_metrics?: TraceMetricNames;
  /** Topology link for this exact scope when the page resolved its nodes. */
  node_id?: number;
  name: string;
  namespace: string;
  /** `deployment.environment`; "demo" marks data from the bundled demo load. */
  environment: string;
  status: ServiceStatus;
  /** Why the status is what it is, as a code with its values; absent when ok. */
  reason_code?: string;
  reason_params?: Record<string, unknown>;
  /** Timestamp of the inbound counter sample used for freshness, not a request time. */
  last_inbound_sample?: string;
  /** Null when data is missing; a fresh idle service has rps = 0. */
  rps: number | null;
  /** Null when data is missing or there are no requests. */
  error_rate: number | null;
  p99_seconds: number | null;
  instances: number | null;
  /** Error ratio (0-1) for this identity as [unix ms, ratio]. */
  trend: [number, number][];
  dependencies: ServiceDependency[];
}

export type Liveness = 'up' | 'partial' | 'down' | 'unknown';
export type ComponentRole = 'application' | 'middleware' | 'observability' | 'system';
export type ComponentRoleCounts = Record<ComponentRole, number>;

/** A name without trace metrics: a Prometheus scrape job or a log stream's service label. */
export interface ServiceComponent {
  name: string;
  /** "demo" for the bundled demo load's logs, else "". */
  environment: string;
  /** What shows it exists: a scrape job, logs, a listening process of its name; in that order. */
  evidence: ('scrape' | 'logs' | 'process')[];
  /** `unknown` when neither a scrape nor an Edge can say. */
  liveness: Liveness;
  checks: LivenessCheck[];
  /** How its logs were collected: in a pod, a container, or from the machine (journal, syslog, files); "" when unknown. */
  runtime: 'pod' | 'container' | 'host' | '';
  /** What kind of program this component is; only `application` still needs tracing. */
  role: ComponentRole;
  /** Machines and addresses it was seen on; `device_id` is set for a machine with an Edge. */
  places: { name: string; device_id?: number }[];
  /** The middleware instance (topology node) it is, when its socket or process says so. */
  middleware: { id: number; name: string }[];
  /** For an exporter or a console: the middleware instances (and their kinds) it is about; it is not them. */
  monitors?: { id: number; name: string }[];
  monitors_kind?: string[];
}

export interface ComponentCounts {
  total: number;
  down: number;
  partial: number;
  up: number;
  unknown: number;
  roles: ComponentRoleCounts;
}

export interface LivenessCheck {
  kind: 'scrape' | 'port' | 'process';
  state: 'ok' | 'fail' | 'unknown';
  instance?: string;
  host?: string;
  port?: number;
  process?: string;
  /** Why the state is unknown, as a code. */
  reason?: 'host_unmanaged' | 'edge_stale' | 'listeners_missing' | 'edge_unavailable' | 'no_matching_process' | 'listeners_truncated' | 'loopback_only';
}

export interface ServiceTrendWindow {
  start_ms: number;
  end_ms: number;
  step_seconds: number;
}

interface ServicesResult {
  /** The exact Prometheus range, including while a previous page or snapshot is visible. */
  trend_window?: ServiceTrendWindow;
  items: ServiceSummary[];
  total: number;
  components: ServiceComponent[];
  component_counts: ComponentCounts;
  /** Length of the window rps, error rate and p99 are computed over. */
  window_seconds: number;
  requests_query: string;
  trace_metrics?: TraceMetricNames;
  /** What the page should warn about, as codes with their values. */
  warnings: Coded[];
}

export type ServiceStatusKey = ServiceStatus | 'trafficUnknown';

export interface ServicePage extends ServicesResult {
  /** Missing means the topology lookup still needs to run independently. */
  nodes_resolved?: boolean;
  snapshot?: string;
  page: number;
  page_size: number;
  service_count: number;
  namespaces: string[];
  service_names?: string[];
  /** Both aggregates include the text and namespace filters but precede the status filter. */
  status_counts: Partial<Record<ServiceStatusKey, number>>;
  stats: {
    count: number;
    rps: number | null;
    error_rate: number | null;
    busiest: string;
    worst: string;
    worst_error_rate: number | null;
    slowest: string;
    p99_seconds: number | null;
  };
}

const serviceSortKeys = ['status', 'name', 'rps', 'error_rate', 'p99_seconds', 'instances'] as const;
export type ServiceSortKey = typeof serviceSortKeys[number];
export const serviceStatusKeys: ServiceStatusKey[] = ['down', 'degraded', 'ok', 'idle', 'trafficUnknown', 'unknown'];

export function serviceStatusKey(service: Pick<ServiceSummary, 'reason_code' | 'status'>): ServiceStatusKey {
  return service.reason_code === 'no_recent_samples' || service.reason_code === 'no_inbound_requests' ? 'trafficUnknown' : service.status;
}

/** Normalize shared links, including the home page's abnormal shortcut, before sending a page request. */
export function serviceFilters(params: URLSearchParams) {
  const asked = new Set(params.get('status')?.split(',').map(value => value.trim()));
  if (asked.has('abnormal')) {
    asked.add('down');
    asked.add('degraded');
  }
  const statuses = serviceStatusKeys.filter(status => asked.has(status));
  const page = Number(params.get('page'));
  return {
    page: Number.isSafeInteger(page) && page > 0 ? page : 1,
    page_size: 25,
    sort: serviceSortKeys.find(key => key === params.get('sort')) ?? 'status',
    order: params.get('order') === 'asc' ? 'asc' : 'desc',
    q: params.get('q')?.trim() ?? '',
    namespace: params.get('namespace') ?? '',
    statuses,
  };
}

export { ServiceRangeEnd } from './serviceRangeEnd';

export function servicePageQuery(range: TimeRange, filters: ReturnType<typeof serviceFilters>, refreshSeq = 0, snapshot?: string) {
  return {
    queryKey: ['telemetry', 'services', 'page', range.start, range.end, refreshSeq, filters, snapshot],
    queryFn: async ({ client, queryKey }: QueryFunctionContext) => {
      const { statuses, ...rest } = filters;
      const page = await api<ServicePage>(`/telemetry/services?${queryString(range, { ...rest, status: statuses.join(','), snapshot, include_nodes: 1 })}`);
      // A filter, page change or refresh has no route preload. Start the lookup before
      // React builds the table, and skip requests whose page has already been left.
      if (!page.nodes_resolved && page.items?.length && client.getQueryCache().find({ queryKey })?.isActive()) {
        void client.prefetchQuery(serviceEntriesQuery(page.items.map(identityKey)));
      }
      return page;
    },
    staleTime: 30_000,
    ...(snapshot ? { gcTime: 0, refetchOnWindowFocus: false } : {}),
    retry: false,
    retryOnMount: false,
  };
}

/** The identity a service row and a topology service node share. */
export const identityKey = ({ environment, namespace, name }: Pick<ServiceSummary, 'environment' | 'namespace' | 'name'>) =>
  JSON.stringify([environment, namespace, name]);

/** Fall back to a separate lookup if the topology did not finish alongside the metrics. */
export function preloadServicePage(client: QueryClient, search: string, end: number) {
  const params = new URLSearchParams(search);
  const range = fixedRange(params.get('from'), params.get('to')) ?? { start: end - parseRangeSeconds(params.get('range')), end };
  let active = true;
  void client.fetchQuery(servicePageQuery(range, serviceFilters(params))).then(data => {
    if (active && !document.hidden && !data.nodes_resolved && data.items?.length) void client.prefetchQuery(serviceEntriesQuery(data.items.map(identityKey)));
  }, () => { /* The page displays the cached query error and its retry action. */ });
  return () => { active = false; };
}

export async function fetchServiceNames(range: TimeRange) {
  const result = await api<ServicePage>(`/telemetry/services?${queryString(range, { page: 1, page_size: 1, include_names: 1 })}`);
  return result.service_names ?? [];
}

export function fetchServices(range: TimeRange) {
  return api<ServicesResult>(`/telemetry/services?${queryString(range)}`);
}

/** Service links carry only a name and ID. Share the asset detail cache when resolving their identities. */
export function useComponentInstanceDetails(instances: readonly ServiceComponent['middleware'][number][]) {
  return useQueries({
    queries: instances.map(({ id }) => ({
      queryKey: ['assets', 'middleware', id],
      queryFn: () => api<{ instance: MiddlewareInstance; now: string }>(`/assets/middleware/${id}`),
      retry: false,
    })),
  });
}
