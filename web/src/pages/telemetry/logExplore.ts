import type { LogSourceKind, TelemetryConfig, TelemetryLogSource } from './common';
import type { LogAnalysisQuery, LogRecordRef, LokiLogQuery, StructuredLogFilter, StructuredLogSourceKind } from './logsApi';
import type { TimeRange } from './query';
import { facetValue } from './logqlFacets';

export function isStructuredLogSource(kind: unknown): kind is StructuredLogSourceKind {
  return kind === 'elasticsearch' || kind === 'opensearch';
}

export function scopedLokiQuery(query: string) {
  return { query, loki_host_scope: '1' as const };
}

/** Explicit LogQL wins over a stale host in an old link. Generated facet edits carry their own intent. */
export function exploreLokiRequest(params: URLSearchParams, query: string): LokiLogQuery {
  const scoped = params.has('q') ? params.get('loki_host_scope') === '1' : !!params.get('host');
  return scoped ? scopedLokiQuery(query) : query;
}

export function applyLokiQuery(params: URLSearchParams, applied: LokiLogQuery, input: string, keepHostScope: boolean) {
  const query = input.trim();
  const changed = query !== logQueryValue(applied) || keepHostScope !== (typeof applied !== 'string');
  const next = new URLSearchParams(params);
  if (changed || next.has('q')) next.set('q', query);
  if (keepHostScope && next.has('q')) next.set('loki_host_scope', '1');
  else next.delete('loki_host_scope');
  return { next, changed };
}

export function logQueryValue(request: LogAnalysisQuery) {
  return typeof request === 'object' && 'query' in request ? request.query : request;
}

function logSourceKind(kind: unknown): LogSourceKind | undefined {
  return kind === 'loki' || isStructuredLogSource(kind) ? kind : undefined;
}

export function sourceDisplayName(kind: LogSourceKind, source?: TelemetryLogSource): string {
  if (source?.label) return source.label;
  if (source?.name) return source.name;
  if (kind === 'elasticsearch') return 'Elasticsearch';
  if (kind === 'opensearch') return 'OpenSearch';
  return 'Loki';
}

export function logRecordKey(ref: LogRecordRef) {
  return JSON.stringify([ref.source, ref.index, ref.doc_id, ref.environment, ref.revision]);
}

export function isRedactedLogRecord(ref: LogRecordRef) {
  return [ref.index, ref.doc_id, ref.environment, ref.timestamp, ref.revision].some(
    part => typeof part === 'string' && part.includes('[REDACTED]'),
  );
}

function parseRecordRefFromParams(params: URLSearchParams): LogRecordRef | null {
  const source = params.get('record_source');
  const index = params.get('record_index');
  const docId = params.get('record_doc_id');
  if (!isStructuredLogSource(source) || !index || !docId) return null;
  const ref: LogRecordRef = {
    source,
    index,
    doc_id: docId,
    revision: params.get('record_revision') || undefined,
    environment: params.get('record_env') || params.get('environment') || undefined,
    timestamp: params.get('record_ts') || undefined,
  };
  return isRedactedLogRecord(ref) ? null : ref;
}

function parseStructuredFilter(params: URLSearchParams, source: StructuredLogSourceKind, boundEnv?: string): StructuredLogFilter {
  const rawIndices = params.get('indices') || params.get('index') || '';
  const indices = rawIndices
    .split(',')
    .map(item => item.trim())
    .filter(Boolean);
  const keyword = params.get('q') ?? params.get('keyword') ?? '';
  const order = params.get('order') === 'asc' ? 'asc' : 'desc';
  return {
    source,
    service: params.get('service') ?? '',
    environment: boundEnv || params.get('environment') || '',
    level: params.get('level') ?? '',
    trace_id: params.get('trace_id') ?? '',
    host: params.get('host') ?? '',
    indices,
    keyword,
    order,
  };
}

export function resolveLogExplore(
  params: URLSearchParams, config?: Pick<TelemetryConfig, 'log_sources' | 'default_log_source' | 'loki_service_label'>,
) {
  const record = parseRecordRefFromParams(params);
  // Old Explore links with q contain LogQL, even when a structured source is now the default.
  const kind = logSourceKind(params.get('source')) ?? record?.source
    ?? (params.has('q') ? 'loki' : logSourceKind(config?.default_log_source) ?? 'loki');
  const source = config?.log_sources?.find(item => item.kind === kind);
  const filter = isStructuredLogSource(kind) ? parseStructuredFilter(params, kind, source?.environment) : null;
  return {
    kind, source, filter,
    record: record?.source === kind ? record : null,
    missing: Array.isArray(config?.log_sources) && !source,
    serviceLabel: filter ? 'service_name' : config?.loki_service_label ?? 'service_name',
    levelLabel: 'detected_level',
  };
}

export function structuredParams(filter: StructuredLogFilter) {
  return {
    source: filter.source,
    service: filter.service?.trim() || undefined,
    environment: filter.environment?.trim() || undefined,
    level: filter.level?.trim() || undefined,
    trace_id: filter.trace_id?.trim() || undefined,
    host: filter.host?.trim() || undefined,
    indices: filter.indices?.length ? filter.indices.join(',') : undefined,
    q: filter.keyword?.trim() || undefined,
  };
}

export function structuredExploreParams(params: URLSearchParams, filter: StructuredLogFilter, boundEnv?: string) {
  const next = new URLSearchParams(params);
  next.delete('keyword');
  next.delete('index');
  const values = {
    ...structuredParams({ ...filter, environment: boundEnv || filter.environment }),
    order: filter.order === 'asc' ? 'asc' : undefined,
  };
  for (const [key, value] of Object.entries(values)) {
    if (value) next.set(key, value);
    else next.delete(key);
  }
  return next;
}

export function clearLogRecord(params: URLSearchParams) {
  for (const key of ['record_source', 'record_index', 'record_doc_id', 'record_revision', 'record_env', 'record_ts']) params.delete(key);
}

/** Explicit LogQL overrides stale URL facets. A structured keyword never carries facets. */
export function logQueryScope(params: URLSearchParams, serviceLabel: string) {
  const query = params.get('q');
  if (query === null || isStructuredLogSource(params.get('source'))) return {
    service: params.get('service'), namespace: params.get('namespace'), environment: params.get('environment'),
    host: params.get('host'), trace_id: params.get('trace_id'), level: params.get('level'),
  };
  const exact = (label: string) => facetValue(query, label, label);
  return {
    service: exact(serviceLabel),
    namespace: exact('service_namespace'),
    environment: exact('deployment_environment_name') ?? exact('deployment_environment'),
    host: exact('host_name'),
    trace_id: exact('trace_id'),
    level: exact('detected_level'),
  };
}

/** Carry exact, shared filters only. Index allowlists, record IDs and query languages belong to a source. */
export function logSourceParams(params: URLSearchParams, current: LogSourceKind, nextKind: LogSourceKind, serviceLabel: string, boundEnv?: string) {
  const next = new URLSearchParams(params);
  next.set('source', nextKind);
  clearLogRecord(next);
  next.delete('index');
  next.delete('indices');
  next.delete('loki_host_scope');
  if (current === 'loki' && params.has('q')) {
    const filters = logQueryScope(params, serviceLabel);
    for (const [key, value] of Object.entries(filters)) {
      if (value) next.set(key, value);
      else next.delete(key);
    }
  }
  if (boundEnv) next.set('environment', boundEnv);
  if (current === 'loki' || nextKind === 'loki') {
    next.delete('q');
    next.delete('keyword');
  }
  if (nextKind === 'loki') {
    next.delete('level');
    next.delete('order');
  }
  return next;
}

export function traceLogsHref(
  trace: { trace_id: string; environment?: string }, range: TimeRange, service: string | null,
  result?: { source_kind?: string; environment?: string },
) {
  const params = new URLSearchParams({ tab: 'logs', trace_id: trace.trace_id });
  const source = logSourceKind(result?.source_kind);
  const environment = result?.environment || trace.environment;
  if (source) params.set('source', source);
  if (service) params.set('service', service);
  if (environment) params.set('environment', environment);
  params.set('from', String(range.start));
  params.set('to', String(range.end));
  return '/explore?' + params;
}

/** The structured error series includes fatal records. Loki filters one detected level at a time. */
export function volumeLevelSelection(request: LogAnalysisQuery, serviceLabel: string, levelLabel: string) {
  const query = logQueryValue(request);
  const level = typeof query === 'string' ? facetValue(query, levelLabel, serviceLabel) : query.level;
  return {
    picked: typeof query !== 'string' && level === 'error,fatal' ? 'error' : level,
    value: (next: string) => typeof query !== 'string' && next === 'error' && level !== 'error' ? 'error,fatal' : next,
  };
}
