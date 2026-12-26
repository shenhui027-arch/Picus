import { api } from '../../lib/api';
import { queryString, type TimeRange } from './common';
import type { LogCoverage, LogCoverageStatus, LogLine } from './logsApi';

export interface TraceSummary {
  trace_id: string;
  root_service: string;
  root_name: string;
  /** Unix milliseconds, fractional. */
  start: number;
  duration_ms: number;
  span_count: number;
  error_count: number;
  /** Every service with a span in the trace, by name. */
  services: string[];
}

interface TraceSearchResult {
  items: TraceSummary[];
  total: number;
  truncated: boolean;
  query: string;
  /** Where the next (older) page starts; '' or missing on the last page. */
  next_cursor?: string;
}

export interface TraceSearchFilter {
  /** Raw TraceQL query (mutually exclusive with extended structured filters). */
  query?: string;
  service?: string;
  endpoint?: string;
  root_name?: string;
  instance?: string;
  namespace?: string;
  environment?: string;
  status?: string;
  minDurationMs?: string;
  maxDurationMs?: string;
  durationScope?: 'span' | 'trace';
  tags?: string[];
}

export interface Span {
  span_id: string;
  parent_id: string;
  service: string;
  name: string;
  kind: string;
  /** Unix milliseconds, fractional. */
  start: number;
  duration_ms: number;
  status: string;
  status_message?: string;
  instrumentation?: string;
  clock_skew_ms?: number;
  attributes: Record<string, string>;
}

export interface TraceDetail {
  trace_id: string;
  environment?: string;
  /** Unix milliseconds, fractional. */
  start: number;
  duration_ms: number;
  span_count: number;
  service_count: number;
  error_count: number;
  partial: boolean;
  instrumentation?: string[];
  skewed_spans?: number;
  spans: Span[];
}

export interface TraceTagValue {
  type: string;
  value: string;
}

export interface TraceLogsResult {
  items: LogLine[];
  total: number;
  source: string;
  source_kind?: string;
  engine?: string;
  environment?: string;
  window: [number, number];
  trace_id: string;
  service?: string;
  service_error_log_count?: number;
  instrumentation?: string[];
  partial: boolean;
  truncated: boolean;
  status?: LogCoverageStatus;
  coverage?: LogCoverage;
}

export interface TraceCompareItem {
  service: string;
  name: string;
  kind: string;
  slow: Span | null;
  normal: Span | null;
  delta_ms: number | null;
}

export interface TraceCompareResult {
  items: TraceCompareItem[];
  total: number;
  matched: number;
  truncated: boolean;
  source: string;
  service: string;
  endpoint: string;
  slow_trace_id: string;
  normal_trace_id: string;
  partial?: boolean;
}

export const traceSearchLimit = 50;
export const traceSearchSizes = [20, 50, 100];

export function fetchTraceServices(range: TimeRange) {
  return api<{ items: string[] }>(`/telemetry/traces/services?${queryString(range)}`);
}

export function searchTraces(range: TimeRange, filter: TraceSearchFilter, page: { cursor?: string; limit?: number } = {}) {
  const rawQuery = filter.query?.trim();
  const qs = rawQuery
    ? queryString(range, {
      q: rawQuery,
      limit: page.limit ?? traceSearchLimit,
      cursor: page.cursor || undefined,
    })
    : queryString(range, {
      service: filter.service,
      endpoint: filter.endpoint,
      root_name: filter.root_name,
      instance: filter.instance,
      namespace: filter.namespace,
      environment: filter.environment,
      status: filter.status,
      min_duration_ms: filter.minDurationMs,
      max_duration_ms: filter.maxDurationMs,
      duration_scope: filter.durationScope && filter.durationScope !== 'trace' ? filter.durationScope : undefined,
      limit: page.limit ?? traceSearchLimit,
      cursor: page.cursor || undefined,
    });
  const params = new URLSearchParams(qs);
  if (!rawQuery) {
    for (const tag of filter.tags ?? []) {
      if (tag.trim()) params.append('tag', tag.trim());
    }
  }
  return api<TraceSearchResult>(`/telemetry/traces/search?${params}`);
}

export function fetchTrace(traceId: string) {
  return api<TraceDetail>(`/telemetry/traces/${encodeURIComponent(traceId)}`);
}

export function fetchTraceTags(range: TimeRange, service?: string) {
  return api<{ items: string[]; total: number; truncated: boolean }>(
    `/telemetry/traces/tags?${queryString(range, { service, limit: 100 })}`,
  );
}

export function fetchTraceTagValues(range: TimeRange, name: string, service?: string) {
  return api<{ items: TraceTagValue[]; total: number; truncated: boolean }>(
    `/telemetry/traces/tag-values?${queryString(range, { name, service, limit: 50 })}`,
  );
}

export function fetchTraceLogs(traceId: string, options?: { service?: string; spanId?: string; limit?: number }) {
  const params = new URLSearchParams();
  if (options?.service) params.set('service', options.service);
  if (options?.spanId) params.set('span_id', options.spanId);
  if (options?.limit) params.set('limit', String(options.limit));
  const qs = params.toString();
  return api<TraceLogsResult>(`/telemetry/traces/${encodeURIComponent(traceId)}/logs${qs ? `?${qs}` : ''}`);
}

export function compareTraces(params: {
  service: string;
  endpoint: string;
  slow_trace_id: string;
  normal_trace_id: string;
  namespace?: string;
  environment?: string;
}) {
  const qs = new URLSearchParams({
    service: params.service,
    endpoint: params.endpoint,
    slow_trace_id: params.slow_trace_id,
    normal_trace_id: params.normal_trace_id,
  });
  if (params.namespace) qs.set('namespace', params.namespace);
  if (params.environment) qs.set('environment', params.environment);
  return api<TraceCompareResult>(`/telemetry/traces/compare?${qs}`);
}
