import { api } from '../../lib/api';
import { queryString, type TimeRange } from './common';

/** `unknown` = the trace metrics stopped updating, so the numbers cannot be trusted. */
export type ServiceStatus = 'ok' | 'degraded' | 'down' | 'idle' | 'unknown' | 'untraced';

export interface ServiceDependency {
  name: string;
  status: 'ok' | 'degraded' | 'down' | 'idle' | 'unknown';
}

export interface ServiceSummary {
  name: string;
  namespace: string;
  /** `deployment.environment`; "demo" marks data from the bundled demo load. */
  environment: string;
  source: 'traces' | 'scrape' | 'logs';
  status: ServiceStatus;
  /** One sentence on why the status is what it is; empty when ok. */
  reason: string;
  /** Null when the service sends no traces, and also for a traced one whose data is missing or idle. */
  rps: number | null;
  error_rate: number | null;
  p99_seconds: number | null;
  instances: number | null;
  /** Error ratio (0-1) over time as [unix ms, ratio]; empty when not traced. */
  trend: [number, number][];
  dependencies: ServiceDependency[];
  /** Only meaningful when source is scrape. */
  liveness: 'up' | 'down' | '';
}

export interface ServicesResult {
  items: ServiceSummary[];
  total: number;
  /** Length of the window rps, error rate and p99 are computed over. */
  window_seconds: number;
  warnings: string[];
}

export function fetchServices(range: TimeRange) {
  return api<ServicesResult>(`/telemetry/services?${queryString(range)}`);
}
