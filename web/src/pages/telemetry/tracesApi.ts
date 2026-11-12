import { api } from '../../lib/api';
import { queryString, type TimeRange } from './common';

export interface TraceSummary {
  trace_id: string;
  root_service: string;
  root_name: string;
  /** Unix milliseconds. */
  start: number;
  duration_ms: number;
  span_count: number;
  error_count: number;
  services: string[];
}

export interface TraceSearchResult {
  items: TraceSummary[];
  total: number;
  /** The TraceQL the server actually sent to Tempo; the Grafana link reuses it. */
  query: string;
}

export interface TraceSearchFilter {
  service: string;
  status: string;
  minDurationMs: string;
}

export interface Span {
  span_id: string;
  parent_id: string;
  service: string;
  name: string;
  kind: 'server' | 'client' | 'internal' | 'producer' | 'consumer' | 'unspecified';
  start: number;
  duration_ms: number;
  status: 'ok' | 'error' | 'unset';
  status_message: string;
  attributes: Record<string, string>;
}

export interface TraceDetail {
  trace_id: string;
  start: number;
  duration_ms: number;
  span_count: number;
  service_count: number;
  error_count: number;
  /** True when Tempo returned only some of the spans. */
  partial: boolean;
  /** `deployment.environment` of the root span; "demo" marks the bundled demo load. */
  environment: string;
  spans: Span[];
}

export const traceSearchLimit = 20;

export function fetchTraceServices(range: TimeRange) {
  return api<{ items: string[] }>(`/telemetry/traces/services?${queryString(range)}`);
}

export function searchTraces(range: TimeRange, filter: TraceSearchFilter) {
  const query = queryString(range, { service: filter.service, status: filter.status, min_duration_ms: filter.minDurationMs, limit: traceSearchLimit });
  return api<TraceSearchResult>(`/telemetry/traces/search?${query}`);
}

export function fetchTrace(id: string) {
  return api<TraceDetail>(`/telemetry/traces/${encodeURIComponent(id)}`);
}
