import { api } from '../../lib/api';
import { queryString, type TimeRange } from './common';

/** `unknown` = this service's trace metrics stopped updating or its request rate is missing. */
export type ServiceStatus = 'ok' | 'degraded' | 'down' | 'idle' | 'unknown' | 'untraced';

export interface ServiceDependency {
  name: string;
  /** Callee identity; both empty when it cannot be matched to a known traced service. */
  namespace: string;
  environment: string;
  status: 'ok' | 'degraded' | 'down' | 'idle' | 'unknown';
}

export interface ServiceSummary {
  /** A traced service is identified by namespace, environment and name together. */
  name: string;
  namespace: string;
  /** `deployment.environment`; "demo" marks data from the bundled demo load. */
  environment: string;
  source: 'traces' | 'scrape' | 'logs';
  status: ServiceStatus;
  /** Why the status is what it is, as a code with its values; absent when ok. `reason` is the server's own sentence, the fallback. */
  reason: string;
  reason_code?: string;
  reason_params?: Record<string, unknown>;
  /** Null without trace metrics or when data is missing; a fresh idle service has rps = 0. */
  rps: number | null;
  /** Null when data is missing or there are no requests. */
  error_rate: number | null;
  p99_seconds: number | null;
  instances: number | null;
  /** Error ratio (0-1) for this identity as [unix ms, ratio]; empty when not traced. */
  trend: [number, number][];
  dependencies: ServiceDependency[];
  /** Only for services without traces; `unknown` when neither a scrape nor an Edge can say. */
  liveness: 'up' | 'partial' | 'down' | 'unknown' | '';
  /** The evidence behind liveness; empty for traced services. */
  checks: LivenessCheck[];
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

export interface ServicesResult {
  items: ServiceSummary[];
  total: number;
  /** Length of the window rps, error rate and p99 are computed over. */
  window_seconds: number;
  /** What the page should warn about, as codes with their values; `warnings` holds the server's own sentences, in the same order. */
  warnings: string[];
  warning_details: { code: string; params?: Record<string, unknown> }[];
}

export function fetchServices(range: TimeRange) {
  return api<ServicesResult>(`/telemetry/services?${queryString(range)}`);
}
