import { hostLogQuery } from '../telemetry/links';
import { isRedactedLogRecord, isStructuredLogSource, logRecordKey, scopedLokiQuery } from '../telemetry/logExplore';
import { splitQuery } from '../telemetry/logqlFacets';
import type { LogRecordRef, LokiLogQuery } from '../telemetry/logsApi';
import {
  appendWindow, asRecord, escapeRegex, makeSourceLink, parseTimestampMs, readString, recordedText, resolveWindow, stripStepHeader,
  type ArgsRecord, type SourceLink,
} from './recordedCall';

export { logRecordKey };

export function parseRecordRef(value: unknown): LogRecordRef | null {
  const obj = asRecord(value);
  if (!obj) return null;
  const rawSource = structuredLogSource(obj);
  if (!rawSource) return null;
  const index = readString(obj, 'index');
  const docId = readString(obj, 'doc_id');
  if (!index || !docId) return null;
  const revision = recordedText(obj, 'revision');
  const timestamp = readString(obj, 'timestamp') ?? undefined;
  const environment = readString(obj, 'environment') ?? undefined;
  const ref: LogRecordRef = {
    source: rawSource,
    index,
    doc_id: docId,
    ...(revision ? { revision } : {}),
    ...(timestamp ? { timestamp } : {}),
    ...(environment ? { environment } : {}),
  };
  return isRedactedLogRecord(ref) ? null : ref;
}

/** Builds a direct Explore logs deep-link pointing at an immutable ES/OpenSearch log record. */
export function recordRefExploreHref(
  ref: LogRecordRef,
  window?: { from: number; to: number } | null,
): string {
  const params = new URLSearchParams({
    tab: 'logs',
    source: ref.source,
    record_source: ref.source,
    record_index: ref.index,
    record_doc_id: ref.doc_id,
  });
  if (ref.environment) {
    params.set('environment', ref.environment);
    params.set('record_env', ref.environment);
  }
  if (ref.timestamp) {
    params.set('record_ts', ref.timestamp);
  }
  if (ref.revision) params.set('record_revision', ref.revision);
  if (window) {
    appendWindow(params, window);
  } else if (ref.timestamp) {
    const ms = parseTimestampMs(ref.timestamp);
    if (ms !== null) {
      const sec = Math.floor(ms / 1000);
      appendWindow(params, { from: sec - 300, to: sec + 300 });
    }
  }
  return `/explore?${params}`;
}

/** Collects deduplicated ES/OpenSearch `record_ref` entries from tool args and JSON output. */
export function extractRecordRefs(args: unknown, result?: string): LogRecordRef[] {
  const seen = new Set<string>();
  const out: LogRecordRef[] = [];
  const push = (candidate: unknown) => {
    const ref = parseRecordRef(candidate);
    if (!ref) return;
    const key = logRecordKey(ref);
    if (seen.has(key)) return;
    seen.add(key);
    out.push(ref);
  };

  const argsObj = asRecord(args);
  if (argsObj) {
    push(argsObj.record_ref);
    push(argsObj);
  }

  if (result) {
    const clean = stripStepHeader(result).trim();
    const start = clean.indexOf('{');
    const end = clean.lastIndexOf('}');
    if (start >= 0 && end > start) {
      const payload = asRecord(clean.slice(start, end + 1));
      if (payload) {
        push(payload.record_ref);
        const item = asRecord(payload.item);
        if (item) push(item.record_ref);
        const pushRows = (rows: unknown) => {
          if (Array.isArray(rows)) for (const row of rows) push(asRecord(row)?.record_ref);
        };
        for (const key of ['items', 'lines', 'samples', 'records']) pushRows(payload[key]);
        if (Array.isArray(payload.templates)) {
          for (const template of payload.templates) pushRows(asRecord(template)?.samples);
        }
      }
    }
  }

  return out;
}

function structuredLogSource(record: ArgsRecord | null): LogRecordRef['source'] | null {
  const kind = record && readString(record, 'source_kind', 'source')?.toLowerCase();
  return isStructuredLogSource(kind) ? kind : null;
}

// A digest or an aggregation can still identify its source and window without containing raw lines.
export function recordedLogs(tool: string, text: string, original?: unknown) {
  if (!['query_logql', 'log_samples', 'log_stats', 'log_overview'].includes(tool)) return null;
  const end = text.lastIndexOf('}');
  const record = asRecord(text.slice(0, end + 1));
  if (!record) return null;
  const args = asRecord(original);
  const source = readString(record, 'source_kind')?.toLowerCase() ?? structuredLogSource(record) ?? structuredLogSource(args);
  const lines = Array.isArray(record.lines) && record.lines.every(row => typeof row?.line === 'string')
    ? record.lines.map(row => row.line as string) : null;
  if (!lines && !source) return null;
  const window = asRecord(record.window ?? record.fault_window);
  const query = readString(record, 'query', 'logql', 'selector') ?? readString(asRecord(record.scope) ?? {}, 'selector');
  const multiple = Array.isArray(record.windows) && record.windows.length > 1;
  const start = parseTimestampMs(window?.start);
  const finish = parseTimestampMs(window?.end);
  const requestedSource = args && readString(args, 'source_kind', 'source')?.toLowerCase();
  const requestedQuery = args && readString(args, 'query');
  const conflict = source && ((requestedSource && requestedSource !== source) || (requestedQuery && requestedQuery !== query));
  let replay = source || multiple ? null : args;
  if (!conflict && !multiple && query && start !== null && finish !== null && start < finish) {
    replay = { ...args, query, start: window?.start, end: window?.end, ref: record.ref ?? args?.ref };
    if (source) replay.source_kind = source;
  }
  return {
    text: lines?.join('\n'),
    query,
    partial: asRecord(record.coverage)?.complete === false || record.status === 'partial_shards_failed'
      || record.has_more === true || record.more === true || Number(record.lines_clipped) > 0
      || Number(record.returned) > (lines?.length ?? 0) || Array.isArray(record.patterns),
    args: replay,
  };
}

export function deriveLogQuery(args: ArgsRecord, serviceLabel: string | null): string | null {
  const request = deriveLokiRequest(args, serviceLabel);
  return typeof request === 'string' ? request : request?.query ?? null;
}

function deriveLokiRequest(args: ArgsRecord, serviceLabel: string | null): LokiLogQuery | null {
  const direct = readString(args, 'query', 'logql', 'q', 'selector');
  if (direct) return direct;
  if (!serviceLabel) return null;
  const service = readString(args, 'service');
  if (service) return `{${serviceLabel}=${JSON.stringify(service)}}`;
  const rawServices = args.services;
  if (Array.isArray(rawServices)) {
    const list = rawServices
      .filter((item): item is string => typeof item === 'string' && item.trim() !== '')
      .map(item => item.trim());
    if (list.length === 1) return `{${serviceLabel}=${JSON.stringify(list[0])}}`;
    if (list.length > 1) {
      const joined = list.map(escapeRegex).join('|');
      return `{${serviceLabel}=~${JSON.stringify(joined)}}`;
    }
  }
  const host = readString(args, 'host');
  if (host) return scopedLokiQuery(hostLogQuery(host, serviceLabel));
  return args.all === true ? `{${serviceLabel}=~".+"}` : null;
}

// The structured Explore form can only express one exact value per field. Never copy
// a partial selector or turn a LogQL line filter into a match_phrase search.
const logFields: Record<string, string> = {
  service_name: 'service', service: 'service', app: 'service', application: 'service', container: 'service', job: 'service',
  deployment_environment: 'environment', deployment_environment_name: 'environment', env: 'environment', environment: 'environment',
  host: 'host', hostname: 'host', host_name: 'host', instance: 'host', node_name: 'host',
  detected_level: 'level', level: 'level', severity_text: 'level',
  trace_id: 'trace_id', traceid: 'trace_id', traceID: 'trace_id', traceId: 'trace_id',
};

function applyStructuredQuery(params: URLSearchParams, query: string): boolean {
  if (!query.startsWith('{')) {
    if (/[{}]/.test(query) || /^(?:\||!=|!~)/.test(query) || params.has('q')) return false;
    params.set('q', query);
    return true;
  }
  const { matchers, head, stages } = splitQuery(query);
  if (!matchers?.length || head.trim()) return false;
  for (const stage of stages) {
    const part = splitQuery(`{${stage.slice(1)}}`);
    if (part.matchers?.length !== 1 || part.head.trim() || part.stages.length) return false;
    const field = logFields[part.matchers[0].name];
    if (field !== 'level' && field !== 'trace_id') return false;
    matchers.push(part.matchers[0]);
  }
  const seen = new Set<string>();
  for (const { name, op, value, text } of matchers) {
    const key = logFields[name];
    if (typeof key !== 'string' || op !== '=' || !value || value.trim() !== value || seen.has(key)) return false;
    // The facet editor tolerates unknown escapes. A replay needs a lossless round trip.
    if (!text.endsWith(JSON.stringify(value)) && !text.endsWith('`' + value + '`')) return false;
    if ((key === 'level' && value.includes(',')) || (params.has(key) && params.get(key) !== value)) return false;
    params.set(key, value);
    seen.add(key);
  }
  return true;
}

export function logReplayLink(tool: string, args: ArgsRecord, at: string, serviceLabel: string | null): SourceLink | null {
  const source = structuredLogSource(args);
  if (source) {
    // The template and multi-service constraints have no equivalent in the structured form.
    if (tool === 'log_samples' || tool === 'get_log_record' || args.all === true) return null;
    const params = new URLSearchParams({ tab: 'logs', source });
    if (args.services != null && !Array.isArray(args.services)) return null;
    if (Array.isArray(args.services)) {
      if (args.services.length !== 1 || typeof args.services[0] !== 'string' || !args.services[0].trim()) return null;
      params.set('service', args.services[0].trim());
    }
    for (const key of ['service', 'environment', 'level', 'trace_id', 'host'] as const) {
      const value = readString(args, key);
      if (args[key] != null && typeof args[key] !== 'string') return null;
      if (value && params.has(key) && params.get(key) !== value) return null;
      if (value) params.set(key, value);
    }
    const keyword = readString(args, 'q', 'keyword');
    if (['q', 'keyword'].some(key => args[key] != null && readString(args, key) !== keyword)) return null;
    if (keyword) params.set('q', keyword);
    const query = readString(args, 'query', 'logql', 'selector');
    if (['query', 'logql', 'selector'].some(key => args[key] != null && readString(args, key) !== query)) return null;
    if (query && !applyStructuredQuery(params, query)) return null;
    if (!query && tool === 'query_logql' && !keyword) return null;
    if (args.order === 'asc') params.set('order', 'asc');
    const rawIndices = args.indices ?? args.index;
    if (rawIndices != null) {
      const indices = Array.isArray(rawIndices) ? rawIndices : [rawIndices];
      if (!indices.length || indices.some(value => typeof value !== 'string' || !value.trim())) return null;
      const selection = indices.map(value => value.trim()).join(',');
      if (args.index != null && args.indices != null && readString(args, 'index') !== selection) return null;
      params.set('indices', selection);
    }
    const overview = tool === 'log_overview';
    const start = args.start ?? args.from;
    const end = args.end ?? args.to;
    if ((start != null && parseTimestampMs(start) === null) || (end != null && parseTimestampMs(end) === null)) return null;
    const window = resolveWindow(args, at, overview ? 30 : 60);
    if (!window) return null;
    appendWindow(params, window);
    return makeSourceLink(`/explore?${params}`, 'logs', overview ? ['baseline_windows'] : []);
  }

  if (tool === 'query_logs' || tool === 'search_logs' || tool === 'get_log_record') return null;
  const kind = readString(args, 'source_kind', 'source')?.toLowerCase();
  if (kind && kind !== 'loki') return null;
  const request = deriveLokiRequest(args, serviceLabel);
  if (!request) return null;
  const params = new URLSearchParams({ tab: 'logs', q: typeof request === 'string' ? request : request.query });
  if (typeof request !== 'string') params.set('loki_host_scope', request.loki_host_scope);
  const dropped: string[] = [];
  // Samples use the referenced template's window and have no call-relative default.
  const defaultMinutes = tool === 'log_samples' ? null : tool === 'log_overview' ? 30 : 60;
  const window = resolveWindow(args, at, defaultMinutes);
  if (tool === 'log_overview') {
    // The backend expands a single service's dependencies and discovers the Loki environment label.
    for (const key of ['service', 'environment', 'baseline_start', 'baseline_end']) {
      if (readString(args, key)) dropped.push(key);
    }
  }
  if (tool === 'log_samples' && readString(args, 'ref')) dropped.push('ref');
  if (!window) dropped.push('window');
  appendWindow(params, window);
  return makeSourceLink(`/explore?${params}`, 'logs', dropped);
}
