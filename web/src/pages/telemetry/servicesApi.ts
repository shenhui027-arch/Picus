import { useQueries } from '@tanstack/react-query';
import { api } from '../../lib/api';
import type { Coded } from '../../lib/coded';
import type { MiddlewareInstance } from '../devices/api';
import { queryString, type TimeRange, type TraceMetricNames } from './common';

/** `unknown` = this service's trace metrics stopped updating or its request rate is missing. */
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
  name: string;
  namespace: string;
  /** `deployment.environment`; "demo" marks data from the bundled demo load. */
  environment: string;
  status: ServiceStatus;
  /** Why the status is what it is, as a code with its values; absent when ok. */
  reason_code?: string;
  reason_params?: Record<string, unknown>;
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

interface ServicesResult {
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
