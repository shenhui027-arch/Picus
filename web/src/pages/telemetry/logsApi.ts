import { queryString, type TimeRange } from './query';
import { isStructuredLogSource, structuredParams } from './logExplore';
import { api } from '../../lib/api';

export type StructuredLogSourceKind = 'elasticsearch' | 'opensearch';

export interface LogRecordRef {
  source: StructuredLogSourceKind;
  index: string;
  doc_id: string;
  revision?: string;
  timestamp?: string;
  environment?: string;
}

export type LogCoverageStatus =
  | 'complete'
  | 'partial'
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

// Raw LogQL stays a string. The scoped form also distinguishes the two cache
// keys when the expression in the editor is identical.
export type LokiLogQuery = string | { query: string; loki_host_scope: '1' };
export type LogAnalysisQuery = LokiLogQuery | StructuredLogFilter;

interface SameTimeContext {
  /** Peers of the anchor at the index's timestamp precision, with no known relative order. */
  same_time?: LogLine[];
  same_time_truncated?: boolean;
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
  context?: SameTimeContext & {
    anchor?: LogLine;
    before: LogLine[];
    after: LogLine[];
    window_seconds: number;
    coverage?: LogCoverage;
  };
}

export interface LogContextResponse extends SameTimeContext {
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

interface LogAggregation {
  source_kind?: StructuredLogSourceKind;
  coverage?: LogCoverage;
}

export interface VolumeResult extends LogAggregation {
  items: VolumeSeries[];
  total: number;
  step: number;
  count: number;
}

// Loki points mark the ends of query-relative steps. A date histogram marks UTC-aligned
// starts, including the bucket beginning at an inclusive upper bound.
export function logVolumeGrid(volume: VolumeResult, range: TimeRange) {
  const step = Math.max(1, volume.step);
  const aligned = isStructuredLogSource(volume.source_kind);
  const start = aligned ? Math.floor(range.start / step) * step : range.start;
  const span = (range.end - start) / step;
  return {
    count: aligned ? Math.floor(span) + 1 : Math.ceil(span),
    endTime: (index: number) => (start + (index + 1) * step) * 1000,
    labelTime: (index: number) => Math.max(range.start, start + (aligned ? index : index + 1) * step) * 1000,
    indexAt: (time: number) => Math.floor((time / 1000 - start - (aligned ? 0 : step / 2)) / step),
  };
}

interface FacetGroup {
  label: string;
  title: string;
  values: { value: string; count: number }[];
}

export interface LogFacetsResult extends LogAggregation {
  items: FacetGroup[];
  total: number;
}

export const logLimit = 200;
export const logPageSizes = [50, 100, 200, 500];

function logParams(query: LogAnalysisQuery) {
  if (typeof query === 'string') return { query };
  return 'query' in query ? query : structuredParams(query);
}

export const fetchLogs = (query: LokiLogQuery, range: TimeRange, page: { cursor?: string; limit?: number } = {}) =>
  api<LogQueryResult>(`/telemetry/logs/query?${queryString(range, { ...logParams(query), limit: page.limit ?? logLimit, cursor: page.cursor || undefined })}`);

export function structuredLogsPath(
  filter: StructuredLogFilter,
  range: TimeRange,
  page: { cursor?: string; limit?: number } = {},
): string {
  return `/telemetry/logs?${queryString(range, {
    ...structuredParams(filter),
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

function logRecordParams(ref: LogRecordRef) {
  const params = new URLSearchParams({
    source: ref.source,
    index: ref.index,
    doc_id: ref.doc_id,
  });
  if (ref.environment) params.set('environment', ref.environment);
  if (ref.revision !== undefined) params.set('revision', ref.revision);
  return params;
}

export function logRecordPath(
  ref: LogRecordRef,
  options?: { context?: number; windowSeconds?: number },
): string {
  const params = logRecordParams(ref);
  if (options?.context && options.context > 0) params.set('context', String(options.context));
  if (options?.windowSeconds && options.windowSeconds > 0) params.set('window_seconds', String(options.windowSeconds));
  return `/telemetry/logs/record?${params}`;
}

export async function fetchLogRecord(
  ref: LogRecordRef,
  options?: { context?: number; windowSeconds?: number },
) {
  const { readIndexedLogDocument } = await import('./indexedLogDocument');
  return readIndexedLogDocument(logRecordPath(ref, options));
}

export function logContextPath(
  ref: LogRecordRef,
  options?: { before?: number; after?: number; windowSeconds?: number },
): string {
  const params = logRecordParams(ref);
  if (options?.before !== undefined) params.set('before', String(options.before));
  if (options?.after !== undefined) params.set('after', String(options.after));
  if (options?.windowSeconds !== undefined) params.set('window_seconds', String(options.windowSeconds));
  return `/telemetry/logs/context?${params}`;
}

export const fetchLogContext = (
  ref: LogRecordRef,
  options?: { before?: number; after?: number; windowSeconds?: number },
) => api<LogContextResponse>(logContextPath(ref, options));

export function logAnalysisPath(kind: 'volume' | 'facets' | 'stats', query: LogAnalysisQuery, range: TimeRange) {
  return `/telemetry/logs/${kind}?${queryString(range, logParams(query))}`;
}

export const fetchVolume = (query: LogAnalysisQuery, range: TimeRange) => api<VolumeResult>(logAnalysisPath('volume', query, range));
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

export interface LogStatsResult extends LogAggregation {
  service_label: string;
  total?: number;
  levels: { level: string; count: number }[];
  services: LogStatsService[];
  other_services?: { services: number; count: number };
  step: number;
  points: { time: number; counts: Record<string, number> }[];
}

export const fetchFacets = (query: LogAnalysisQuery, range: TimeRange) => api<LogFacetsResult>(logAnalysisPath('facets', query, range));
export const fetchLogStats = (query: LogAnalysisQuery, range: TimeRange) => api<LogStatsResult>(logAnalysisPath('stats', query, range));
