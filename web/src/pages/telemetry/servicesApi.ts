import { api } from '../../lib/api';
import { queryString, type TimeRange } from './common';

export type ServiceStatus = 'ok' | 'degraded' | 'down' | 'idle' | 'untraced';

export interface ServiceDependency {
  name: string;
  status: ServiceStatus;
}

export interface ServiceSummary {
  name: string;
  namespace: string;
  source: 'traces' | 'scrape' | 'logs';
  status: ServiceStatus;
  /** One sentence on why the status is what it is; empty when ok. */
  reason: string;
  /** Null when the service sends no traces. */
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
