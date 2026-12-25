import { queryString, type TimeRange } from './common';
import { api } from '../../lib/api';

export type StructuredLogSourceKind = 'elasticsearch' | 'opensearch';

export interface LogRecordRef {
  source: StructuredLogSourceKind;
  index: string;
  doc_id: string;
  timestamp?: string;
  environment?: string;
}

export type LogCoverageStatus =
  | 'complete'
  | 'partial_shards_failed'
  | 'forbidden'
  | 'timeout'
  | 'unreachable'
  | 'cursor_expired';

export interface LogShardError {
  index?: string;
  shard: number;
  node?: string;
  type?: string;
  reason: string;
}

export interface LogCoverage {
  status: LogCoverageStatus;
  complete: boolean;
  timed_out?: boolean;
  shards_total: number;
  shards_successful: number;
  shards_skipped?: number;
  shards_failed: number;
  shard_errors?: LogShardError[];
  error_code?: string;
  error?: string;
}

export interface LogLine {
  /** Unix milliseconds, fractional. */
  time: number;
  /** Original RFC3339Nano timestamp when available (ES/OpenSearch). */
  timestamp?: string;
  /** Decimal nanosecond timestamp string. */
  ns?: string;
  line: string;
  level: string;
  service: string;
  host?: string;
  environment?: string;
  trace_id?: string;
  labels: Record<string, string>;
  record_ref?: LogRecordRef;
}

export interface LogQueryResult {
  items: LogLine[];
  total: number;
  hits_total?: number;
  source?: string;
  source_kind?: string;
  engine?: string;
  environment?: string;
  limit: number;
  /** Where the next (older) page starts; '' or missing on the last page. */
  next_cursor?: string;
  status?: LogCoverageStatus;
  coverage?: LogCoverage;
}

export interface StructuredLogFilter {
  source: StructuredLogSourceKind;
  service?: string;
  environment?: string;
  level?: string;
  trace_id?: string;
  host?: string;
  indices?: string[];
  keyword?: string;
  order?: 'desc' | 'asc';
}

export interface LogRecordResponse {
  available: boolean;
  reason?: string;
  source?: string;
  source_kind?: StructuredLogSourceKind;
  engine?: string;
  record_ref: LogRecordRef;
  item?: LogLine;
  document?: Record<string, unknown>;
  status?: LogCoverageStatus;
  coverage?: LogCoverage;
  context?: {
    anchor?: LogLine;
    before: LogLine[];
    after: LogLine[];
    window_seconds: number;
    coverage?: LogCoverage;
  };
}

export interface LogContextResponse {
  available: boolean;
  reason?: string;
  source?: string;
  source_kind?: StructuredLogSourceKind;
  engine?: string;
  record_ref: LogRecordRef;
  anchor?: LogLine;
  before?: LogLine[];
  after?: LogLine[];
  window_seconds?: number;
  status?: LogCoverageStatus;
  coverage?: LogCoverage;
}

export interface VolumeSeries {
  /** "" means the line had no level. */
  level: string;
  points: [number, number][];
}

export interface VolumeResult {
  items: VolumeSeries[];
  total: number;
  step: number;
  count: number;
}

interface FacetGroup {
  label: string;
  title: string;
  values: { value: string; count: number }[];
}

export const logLimit = 200;
export const logPageSizes = [50, 100, 200, 500];

export const fetchLogs = (query: string, range: TimeRange, page: { cursor?: string; limit?: number } = {}) =>
  api<LogQueryResult>(`/telemetry/logs/query?${queryString(range, { query, limit: page.limit ?? logLimit, cursor: page.cursor || undefined })}`);

export function structuredLogsPath(
  filter: StructuredLogFilter,
  range: TimeRange,
  page: { cursor?: string; limit?: number } = {},
): string {
  return `/telemetry/logs?${queryString(range, {
    source: filter.source,
    service: filter.service?.trim() || undefined,
    environment: filter.environment?.trim() || undefined,
    level: filter.level?.trim() || undefined,
    trace_id: filter.trace_id?.trim() || undefined,
    host: filter.host?.trim() || undefined,
    indices: filter.indices?.length ? filter.indices.join(',') : undefined,
    q: filter.keyword?.trim() || undefined,
    order: filter.order && filter.order !== 'desc' ? filter.order : undefined,
    limit: page.limit ?? logLimit,
    cursor: page.cursor || undefined,
  })}`;
}

export const fetchStructuredLogs = (
  filter: StructuredLogFilter,
  range: TimeRange,
  page: { cursor?: string; limit?: number } = {},
) => api<LogQueryResult>(structuredLogsPath(filter, range, page));

export function logRecordPath(
  ref: Pick<LogRecordRef, 'source' | 'index' | 'doc_id' | 'environment'>,
  options?: { context?: number; windowSeconds?: number },
): string {
  const params = new URLSearchParams({
    source: ref.source,
    index: ref.index,
    doc_id: ref.doc_id,
  });
  if (ref.environment) params.set('environment', ref.environment);
  if (options?.context && options.context > 0) params.set('context', String(options.context));
  if (options?.windowSeconds && options.windowSeconds > 0) params.set('window_seconds', String(options.windowSeconds));
  return `/telemetry/logs/record?${params}`;
}

export const fetchLogRecord = (
  ref: Pick<LogRecordRef, 'source' | 'index' | 'doc_id' | 'environment'>,
  options?: { context?: number; windowSeconds?: number },
) => api<LogRecordResponse>(logRecordPath(ref, options));

export function logContextPath(
  ref: Pick<LogRecordRef, 'source' | 'index' | 'doc_id' | 'environment'>,
  options?: { before?: number; after?: number; windowSeconds?: number },
): string {
  const params = new URLSearchParams({
    source: ref.source,
    index: ref.index,
    doc_id: ref.doc_id,
  });
  if (ref.environment) params.set('environment', ref.environment);
  if (options?.before !== undefined) params.set('before', String(options.before));
  if (options?.after !== undefined) params.set('after', String(options.after));
  if (options?.windowSeconds !== undefined) params.set('window_seconds', String(options.windowSeconds));
  return `/telemetry/logs/context?${params}`;
}

export const fetchLogContext = (
  ref: Pick<LogRecordRef, 'source' | 'index' | 'doc_id' | 'environment'>,
  options?: { before?: number; after?: number; windowSeconds?: number },
) => api<LogContextResponse>(logContextPath(ref, options));

export const fetchVolume = (query: string, range: TimeRange) => api<VolumeResult>(`/telemetry/logs/volume?${queryString(range, { query })}`);
/** Where one Loki label's values are probed; `selector` limits them to the streams it matches (one service's). */
export const logLabelPath = (label: string, range: TimeRange, selector?: string) => `/telemetry/logs/labels?${queryString(range, { label, query: selector })}`;
/** The values one Loki label takes in the window; empty when no matching stream carries it. */
export const fetchLogLabelValues = (label: string, range: TimeRange, selector?: string) =>
  api<{ items: { name: string; values: string[] | null }[] }>(logLabelPath(label, range, selector)).then(result => result.items[0]?.values ?? []);

export interface LogStatsService {
  service: string;
  count: number;
  levels: Record<string, number>;
}

export interface LogStatsResult {
  service_label: string;
  total: number;
  levels: { level: string; count: number }[];
  services: LogStatsService[];
  other_services?: { services: number; count: number };
  step: number;
  points: { time: number; counts: Record<string, number> }[];
}

export const fetchFacets = (query: string, range: TimeRange) => api<{ items: FacetGroup[]; total: number }>(`/telemetry/logs/facets?${queryString(range, { query })}`);
export const fetchLogStats = (query: string, range: TimeRange) => api<LogStatsResult>(`/telemetry/logs/stats?${queryString(range, { query })}`);
