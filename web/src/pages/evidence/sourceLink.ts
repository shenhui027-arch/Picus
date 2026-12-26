/**
 * Recreates a cited query in Explore using the URL parameters the console supports. Pure; no network.
 */
import { splitQuery } from '../telemetry/logqlFacets';

/** One tool call as the evidence UI sees it: the step's name and arguments, and when it ran. */
export interface CitedCall {
  tool: string;
  args: unknown;
  /** When the call ran (RFC 3339); anchors relative windows without an explicit end. */
  at: string;
}

export interface SourceLink {
  /** A console path, always starting with "/". */
  href: string;
  /** i18n key under evidence.source.*: metrics, logs, traces, device, knowledge. */
  labelKey: 'metrics' | 'logs' | 'traces' | 'device' | 'knowledge';
  approximate: boolean;
  /** Parameters or conditions that the console could not fully reproduce. */
  dropped: string[];
}

export interface LogRecordRef {
  source: 'elasticsearch' | 'opensearch';
  index: string;
  doc_id: string;
  timestamp?: string;
  environment?: string;
}

export function parseRecordRef(value: unknown): LogRecordRef | null {
  const obj = asRecord(value);
  if (!obj) return null;
  const rawSource = structuredLogSource(obj);
  if (!rawSource) return null;
  const index = readString(obj, 'index');
  const docId = readString(obj, 'doc_id');
  if (!index || !docId) return null;
  const timestamp = readString(obj, 'timestamp') ?? undefined;
  const environment = readString(obj, 'environment') ?? undefined;
  return {
    source: rawSource,
    index,
    doc_id: docId,
    ...(timestamp ? { timestamp } : {}),
    ...(environment ? { environment } : {}),
  };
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
    const key = `${ref.source}:${ref.index}:${ref.doc_id}`;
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
        for (const listKey of ['items', 'lines', 'samples', 'records'] as const) {
          const rows = payload[listKey];
          if (!Array.isArray(rows)) continue;
          for (const row of rows) {
            const rowObj = asRecord(row);
            if (!rowObj) continue;
            push(rowObj.record_ref);
          }
        }
      }
    }
  }

  return out;
}

type ArgsRecord = Record<string, unknown>;

const STEP_HEADER_RE = /^\[(?:m\d+:)?E\d+\]\s*工具\s+\S+\s+的(?:结果|结论|调用失败)[^\n]*\r?\n/;
const CITE_TAG_RE = /\[(?:m\d+:)?E\d+(?:\s*,\s*(?:m\d+:)?E\d+)*\]/g;
const KNOWLEDGE_REF_RE = /^K(\d+)(?::(\d+))?(?:@([^\s]+))?$/;
const DEVICE_PREFIX_RE = /^device:(\d+)$/;

/** Strips the agent protocol header line (`[E4] 工具 ... 的结果...`) when present. */
export function stripStepHeader(raw: string): string {
  return raw.replace(STEP_HEADER_RE, '');
}

function asRecord(args: unknown): ArgsRecord | null {
  if (typeof args === 'string') {
    const trimmed = args.trim();
    if (!trimmed.startsWith('{')) return null;
    try {
      const parsed: unknown = JSON.parse(trimmed);
      return parsed && typeof parsed === 'object' && !Array.isArray(parsed) ? (parsed as ArgsRecord) : null;
    } catch {
      return null;
    }
  }
  if (args && typeof args === 'object' && !Array.isArray(args)) {
    return args as ArgsRecord;
  }
  return null;
}

// Do not trim a command or query when copying its recorded text.
function recordedText(record: ArgsRecord, ...keys: string[]): string | null {
  for (const key of keys) {
    const text = record[key];
    if (typeof text === 'string' && text.trim()) return text;
  }
  return null;
}

function readString(record: ArgsRecord, ...keys: string[]): string | null {
  return recordedText(record, ...keys)?.trim() ?? null;
}

// Only project complete search hits. An unparseable archive must stay readable as raw text.
export function recordedTraces(tool: string, text: string) {
  if (tool !== 'query_traces') return null;
  const record = asRecord(text.slice(0, text.lastIndexOf('}') + 1));
  if (!record || !Array.isArray(record.traces) || record.returned !== record.traces.length) return null;
  const rows = [];
  for (const hit of record.traces) {
    const row = asRecord(hit);
    if (!row) return null;
    const id = readString(row, 'trace_id');
    const start = readString(row, 'start');
    const duration = readNumber(row, 'duration_ms');
    const spans = readNumber(row, 'span_count');
    const errors = readNumber(row, 'error_spans');
    if (!id || !start || !Number.isFinite(Date.parse(start)) || duration === null || duration < 0 ||
      spans === null || errors === null || !Number.isInteger(spans) || !Number.isInteger(errors) ||
      errors < 0 || errors > spans) return null;
    rows.push({ id, start, duration, spans, errors, service: readString(row, 'root_service'),
      operation: readString(row, 'root_operation') });
  }
  return { rows, source: readString(record, 'source'), note: readString(record, 'note') };
}

function structuredLogSource(record: ArgsRecord | null): LogRecordRef['source'] | null {
  const kind = record && readString(record, 'source_kind', 'source')?.toLowerCase();
  return kind === 'elasticsearch' || kind === 'opensearch' ? kind : null;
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
  let replay = source ? null : args;
  if (!conflict && !multiple && query && start !== null && finish !== null && start < finish) {
    replay = { ...args, query, start: window?.start, end: window?.end, ref: record.ref ?? args?.ref };
    if (source) replay.source_kind = source;
  }
  return {
    text: lines?.join('\n'),
    query,
    partial: record.has_more === true || record.more === true || Number(record.lines_clipped) > 0
      || Number(record.returned) > (lines?.length ?? 0) || Array.isArray(record.patterns),
    args: replay,
  };
}

function readPositiveInt(value: unknown): number | null {
  if (typeof value === 'number') {
    return Number.isSafeInteger(value) && value > 0 ? value : null;
  }
  if (typeof value === 'string') {
    const trimmed = value.trim();
    if (/^\d+$/.test(trimmed)) {
      const parsed = Number(trimmed);
      return Number.isSafeInteger(parsed) && parsed > 0 ? parsed : null;
    }
  }
  return null;
}

function readNumber(record: ArgsRecord, ...keys: string[]): number | null {
  for (const key of keys) {
    const val = record[key];
    if (typeof val === 'number' && Number.isFinite(val)) return val;
    if (typeof val === 'string' && val.trim() !== '') {
      const parsed = Number(val);
      if (Number.isFinite(parsed)) return parsed;
    }
  }
  return null;
}

function parseTimestampMs(value: unknown): number | null {
  if (typeof value === 'number' && Number.isFinite(value)) {
    if (value <= 0) return null;
    return value > 1e12 ? value : value * 1000;
  }
  if (typeof value === 'string') {
    const trimmed = value.trim();
    if (!trimmed) return null;
    if (/^\d+(?:\.\d+)?$/.test(trimmed)) {
      const num = Number(trimmed);
      if (!Number.isFinite(num) || num <= 0) return null;
      return num > 1e12 ? num : num * 1000;
    }
    const ms = Date.parse(trimmed);
    return Number.isFinite(ms) ? ms : null;
  }
  return null;
}

function resolveWindow(args: ArgsRecord, at: string, defaultMinutes: number | null): { from: number; to: number } | null {
  const startMs = parseTimestampMs(args.start ?? args.from);
  const endMs = parseTimestampMs(args.end ?? args.to) ?? parseTimestampMs(at);
  if (endMs === null) return null;
  const to = Math.floor(endMs / 1000);
  if (startMs !== null) {
    const from = Math.floor(startMs / 1000);
    return from <= to ? { from: Math.min(from, to - 1), to } : null;
  }
  const lookbackMinutes = readNumber(args, 'lookback_minutes');
  const minutes = lookbackMinutes !== null && lookbackMinutes > 0 ? lookbackMinutes : defaultMinutes;
  return minutes === null ? null : { from: to - Math.max(60, Math.round(minutes * 60)), to };
}

function appendWindow(params: URLSearchParams, window: { from: number; to: number } | null): void {
  if (!window) return;
  params.set('from', String(window.from));
  params.set('to', String(window.to));
}

function makeSourceLink(href: string, labelKey: SourceLink['labelKey'], dropped: string[] = []): SourceLink {
  return { href, labelKey, approximate: dropped.length > 0, dropped };
}

function traceSearchLink(args: ArgsRecord, at: string): SourceLink {
  const params = new URLSearchParams({ tab: 'traces' });
  const service = readString(args, 'service');
  if (service) params.set('service', service);
  for (const key of ['endpoint', 'status'] as const) {
    const value = args[key];
    if (typeof value === 'string' && value) params.set(key, value);
  }

  const dropped = new Set<string>();
  if (typeof args.root_name === 'string' && args.root_name) dropped.add('root_name');
  if (args.environment) {
    // The built-in Tempo config uses deployment.environment. Explore tags can only match one
    // attribute at a time, so this excludes spans carrying only deployment.environment.name.
    dropped.add('environment');
  }

  const tags = new Set<string>();
  for (const [key, attribute] of [
    ['environment', 'deployment.environment'],
    ['namespace', 'service.namespace'],
    ['instance', 'service.instance.id'],
  ] as const) {
    const value = args[key];
    if (typeof value !== 'string' || !value) continue;
    if (value !== value.trimEnd()) dropped.add(key);
    else tags.add(`resource.${attribute}=${value}`);
  }
  if (Array.isArray(args.tags)) {
    for (const tag of args.tags) {
      if (typeof tag !== 'string' || tag !== tag.trim()) {
        dropped.add('tags');
      } else if (tags.size >= 10 && !tags.has(tag)) {
        dropped.add('tags');
      } else {
        tags.add(tag);
      }
    }
  }
  for (const tag of tags) params.append('tag', tag);

  const min = readNumber(args, 'min_duration_ms');
  const max = readNumber(args, 'max_duration_ms');
  if ((min !== null && min > 0) || (max !== null && max >= 0)) {
    if (args.duration_scope === 'trace') {
      // Explore omits duration_scope=trace from the API request, which defaults to span.
      dropped.add('duration_scope');
      if (min !== null && min > 0) dropped.add('min_duration_ms');
      if (max !== null && max >= 0) dropped.add('max_duration_ms');
    } else {
      params.set('scope', 'span');
      if (min !== null && min > 0) params.set('min', String(min));
      if (max !== null && max >= 0) params.set('max', String(max));
    }
  }

  const window = resolveWindow(args, at, 60);
  if (!window) dropped.add('window');
  appendWindow(params, window);
  return makeSourceLink(`/explore?${params}`, 'traces', [...dropped]);
}

export function escapeRegex(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function deriveLogQuery(args: ArgsRecord, serviceLabel: string | null): string | null {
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
  if (host) return `{${serviceLabel}=~".+"} | host_name=${JSON.stringify(host)}`;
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

function extractDeviceId(tool: string, args: ArgsRecord): number | null {
  const fromDeviceId = readPositiveInt(args.device_id);
  if (fromDeviceId !== null) return fromDeviceId;

  for (const key of ['host', 'device'] as const) {
    const raw = args[key];
    if (typeof raw === 'string') {
      const match = DEVICE_PREFIX_RE.exec(raw.trim());
      if (match) return readPositiveInt(match[1]);
    }
  }

  if (
    tool === 'query_devices' ||
    tool === 'get_device' ||
    tool === 'get_host' ||
    tool === 'inspect_device'
  ) {
    const byId = readPositiveInt(args.id);
    if (byId !== null) return byId;
    const byDevice = readPositiveInt(args.device);
    if (byDevice !== null) return byDevice;
  }

  if (tool === 'get_metric_capabilities') {
    const byDevice = readPositiveInt(args.device);
    if (byDevice !== null) return byDevice;
  }

  return null;
}

/**
 * Maps a call to the console page that shows the same data:
 *   query_promql, get_metric_series      -> /explore?tab=metrics&query=<expr>&from=&to=
 *   query_logql, log_samples, log_overview -> /explore?tab=logs&q=<query>&from=&to=
 *   get_trace                            -> /explore?tab=traces&trace=<id>
 *   query_traces                         -> /explore?tab=traces&service=&from=&to=
 *   any call whose args name a device id -> /devices/hosts/<id>
 *   knowledge search / document reads    -> the knowledge page of that document
 * Unknown tools or missing arguments: null (the drawer then shows no link).
 */
export function sourceLinkFor(call: CitedCall, serviceLabel: string | null = 'service_name'): SourceLink | null {
  const args = asRecord(call.args);
  if (!args || JSON.stringify(args).includes('[REDACTED]')) return null;

  const directRecordRef = parseRecordRef(args.record_ref) ?? parseRecordRef(args);
  if (directRecordRef) {
    const window = resolveWindow(args, call.at, null);
    return makeSourceLink(recordRefExploreHref(directRecordRef, window), 'logs');
  }

  const source = structuredLogSource(args);
  if (
    source &&
    (call.tool === 'query_logs' ||
      call.tool === 'search_logs' ||
      call.tool === 'query_logql' ||
      call.tool === 'log_samples' ||
      call.tool === 'log_overview' ||
      call.tool === 'log_stats' ||
      call.tool === 'get_log_record')
  ) {
    // The template and multi-service constraints have no equivalent in the structured form.
    if (call.tool === 'log_samples' || call.tool === 'get_log_record' || args.all === true) return null;
    const params = new URLSearchParams({ tab: 'logs', source });
    if (Array.isArray(args.services)) {
      if (args.services.length !== 1 || typeof args.services[0] !== 'string' || !args.services[0].trim()) return null;
      params.set('service', args.services[0].trim());
    }
    for (const key of ['service', 'environment', 'level', 'trace_id', 'host'] as const) {
      const value = readString(args, key);
      if (value && params.has(key) && params.get(key) !== value) return null;
      if (value) params.set(key, value);
    }
    const keyword = readString(args, 'q', 'keyword');
    if (keyword) params.set('q', keyword);
    const query = readString(args, 'query', 'logql', 'selector');
    if (['query', 'logql', 'selector'].some(key => args[key] != null && readString(args, key) !== query)) return null;
    if (query && !applyStructuredQuery(params, query)) return null;
    if (!query && call.tool === 'query_logql' && !keyword) return null;
    if (args.order === 'asc') params.set('order', 'asc');
    const rawIndices = args.indices;
    if (Array.isArray(rawIndices)) {
      const cleaned = rawIndices
        .filter((item): item is string => typeof item === 'string' && item.trim() !== '')
        .map(item => item.trim());
      if (cleaned.length > 0) params.set('indices', cleaned.join(','));
    } else {
      const singleIndex = readString(args, 'indices', 'index');
      if (singleIndex) params.set('indices', singleIndex);
    }
    const overview = call.tool === 'log_overview';
    const start = args.start ?? args.from;
    const end = args.end ?? args.to;
    if ((start != null && parseTimestampMs(start) === null) || (end != null && parseTimestampMs(end) === null)) return null;
    const window = resolveWindow(args, call.at, overview ? 30 : 60);
    if (!window) return null;
    appendWindow(params, window);
    return makeSourceLink(`/explore?${params}`, 'logs', overview ? ['baseline_windows'] : []);
  }

  switch (call.tool) {
    case 'query_promql':
    case 'get_metric_series': {
      const expr = readString(args, 'query', 'expr');
      if (!expr) return null;
      const params = new URLSearchParams({ tab: 'metrics', query: expr });
      const dropped: string[] = [];
      const instant = args.instant === true;
      const anchor = parseTimestampMs(args.end ?? args.to) ?? parseTimestampMs(call.at);
      const to = anchor === null ? null : Math.floor(anchor / 1000);
      // get_metric_series is a legacy alias without a current backend tool.
      const window = instant && to !== null ? { from: to - 1, to }
        : resolveWindow(args, call.at, call.tool === 'query_promql' ? 60 : 15);
      if (instant) dropped.push('instant');
      if (!window) dropped.push('window');
      appendWindow(params, window);
      return makeSourceLink(`/explore?${params}`, 'metrics', dropped);
    }

    case 'query_logql':
    case 'log_samples':
    case 'log_overview':
    case 'log_stats': {
      const kind = readString(args, 'source_kind', 'source')?.toLowerCase();
      if (kind && kind !== 'loki') return null;
      const query = deriveLogQuery(args, serviceLabel);
      if (!query) return null;
      const params = new URLSearchParams({ tab: 'logs', q: query });
      const dropped: string[] = [];
      // Samples use the referenced template's window and have no call-relative default.
      const defaultMinutes = call.tool === 'log_samples' ? null : call.tool === 'log_overview' ? 30 : 60;
      const window = resolveWindow(args, call.at, defaultMinutes);
      if (call.tool === 'log_overview') {
        // The backend expands a single service's dependencies and discovers the Loki environment label.
        for (const key of ['service', 'environment', 'baseline_start', 'baseline_end']) {
          if (readString(args, key)) dropped.push(key);
        }
      }
      if (call.tool === 'log_samples' && readString(args, 'ref')) dropped.push('ref');
      if (!window) dropped.push('window');
      appendWindow(params, window);
      return makeSourceLink(`/explore?${params}`, 'logs', dropped);
    }

    case 'get_trace': {
      const traceId = readString(args, 'trace_id', 'trace', 'id');
      if (!traceId) return null;
      const params = new URLSearchParams({ tab: 'traces', trace: traceId });
      return makeSourceLink(`/explore?${params}`, 'traces');
    }

    case 'query_traces':
      return traceSearchLink(args, call.at);

    case 'query_apm': {
      const traceId = readString(args, 'trace_id');
      if (!traceId) return null;
      const params = new URLSearchParams({ tab: 'traces', trace: traceId });
      return makeSourceLink(`/explore?${params}`, 'traces');
    }

    case 'read_knowledge':
    case 'get_document':
    case 'read_document':
    case 'get_knowledge_doc': {
      const ref = readString(args, 'ref');
      if (ref) {
        const match = KNOWLEDGE_REF_RE.exec(ref);
        if (match) {
          const params = new URLSearchParams();
          if (match[3]) params.set('version', match[3]);
          if (match[2]) params.set('ordinal', match[2]);
          const suffix = params.toString();
          return makeSourceLink(`/knowledge/documents/${match[1]}${suffix ? `?${suffix}` : ''}`, 'knowledge');
        }
      }
      const docId = readPositiveInt(args.document_id ?? args.doc_id ?? args.id);
      if (docId !== null) {
        const params = new URLSearchParams();
        const version = readString(args, 'version');
        if (version) params.set('version', version);
        const section = readPositiveInt(args.section);
        if (section !== null) params.set('section', String(section));
        const ordinal = readPositiveInt(args.ordinal);
        if (ordinal !== null) params.set('ordinal', String(ordinal));
        const suffix = params.toString();
        return makeSourceLink(`/knowledge/documents/${docId}${suffix ? `?${suffix}` : ''}`, 'knowledge');
      }
      return null;
    }

    case 'search_knowledge': {
      const docId = readPositiveInt(args.document_id ?? args.doc_id);
      if (docId !== null) {
        return makeSourceLink(`/knowledge/documents/${docId}`, 'knowledge');
      }
      const query = readString(args, 'query', 'q');
      if (!query) return null;
      const params = new URLSearchParams({ tab: 'search', q: query });
      for (const key of ['type', 'service', 'environment'] as const) {
        const val = readString(args, key);
        if (val) params.set(key, val);
      }
      return makeSourceLink(`/knowledge?${params}`, 'knowledge');
    }

    default:
      break;
  }

  const deviceId = extractDeviceId(call.tool, args);
  if (deviceId !== null) {
    return makeSourceLink(`/devices/hosts/${deviceId}`, 'device');
  }

  return null;
}

const NUMBER_TOKEN_RE = /(?<![A-Za-z0-9_])(?:\d+\.\d+|\d{2,})(?![0-9])/g;
const QUOTE_PATTERNS = [
  /"([^"\r\n]{2,})"/g,
  /(?<![A-Za-z0-9_])'([^'\r\n]{2,})'(?![A-Za-z0-9_])/g,
  /`([^`\r\n]{2,})`/g,
  /「([^」\r\n]{2,})」/g,
  /『([^』\r\n]{2,})』/g,
  /“([^”\r\n]{2,})”/g,
  /《([^》\r\n]{2,})》/g,
];

/**
 * Lines of a raw result that support the cited sentence: lines containing any number (2+ digits or
 * with a decimal point) or quoted token of the sentence. Used to highlight, never to filter.
 */
export function supportingLines(result: string | string[], citedText: string, firstOnly = false): Set<number> {
  const matched = new Set<number>();
  if (!result || !citedText || !citedText.trim()) return matched;

  const cleaned = citedText.replace(CITE_TAG_RE, ' ');

  const numberTokens = new Set<string>();
  NUMBER_TOKEN_RE.lastIndex = 0;
  let numMatch: RegExpExecArray | null;
  while ((numMatch = NUMBER_TOKEN_RE.exec(cleaned)) !== null) {
    numberTokens.add(numMatch[0]);
  }
  const numberRegexes = [...numberTokens].map(
    token => new RegExp(`(?<!\\d)(?<!\\d\\.)${escapeRegex(token)}(?!\\d)(?!\\.\\d)`),
  );

  const quotedTokens = new Set<string>();
  for (const pattern of QUOTE_PATTERNS) {
    pattern.lastIndex = 0;
    let qMatch: RegExpExecArray | null;
    while ((qMatch = pattern.exec(cleaned)) !== null) {
      const token = qMatch[1].trim().toLowerCase();
      if (token.length >= 2) quotedTokens.add(token);
    }
  }

  if (numberRegexes.length === 0 && quotedTokens.size === 0) return matched;

  const lines = typeof result === 'string' ? result.split(/\r?\n/) : result;
  const lowerQuoted = [...quotedTokens];
  for (let i = 0; i < lines.length; i += 1) {
    const line = lines[i];
    if (!line) continue;
    if (numberRegexes.some(re => re.test(line))) {
      matched.add(i);
      if (firstOnly) break;
      continue;
    }
    const lowerLine = line.toLowerCase();
    if (lowerQuoted.some(token => lowerLine.includes(token))) {
      matched.add(i);
      if (firstOnly) break;
    }
  }

  return matched;
}

/** Extracts the main query or command from a tool call's arguments for preview cards and drawers. */
export function extractPrimaryQuery(tool: string, args: unknown, serviceLabel: string | null = 'service_name'): { kind: 'query' | 'command'; text: string } | null {
  const record = asRecord(args);
  if (!record) return null;

  if (tool === 'run_skill_tool') {
    const nested = asRecord(record.args);
    if (!nested) return null;
    const command = recordedText(nested, 'command', 'cmd');
    if (command) return { kind: 'command', text: command };
    const query = recordedText(nested, 'query', 'path');
    return query ? { kind: 'query', text: query } : null;
  }

  // A proposed action is an approval request, never a shell command.
  if (tool === 'propose_action') return null;

  const directRef = parseRecordRef(record.record_ref) ?? parseRecordRef(record);
  if (directRef) {
    return { kind: 'query', text: `${directRef.source}:${directRef.index}/${directRef.doc_id}` };
  }

  if (tool === 'get_trace') {
    const traceId = readString(record, 'trace_id', 'trace', 'id');
    if (traceId) return { kind: 'query', text: traceId };
  }

  if (tool === 'query_traces') {
    const parts: string[] = [];
    for (const key of ['service', 'endpoint', 'status', 'root_name'] as const) {
      const val = readString(record, key);
      if (val) parts.push(`${key}=${val}`);
    }
    const min = readNumber(record, 'min_duration_ms');
    if (min !== null) parts.push(`min>=${min}ms`);
    if (parts.length > 0) return { kind: 'query', text: parts.join(' ') };
  }

  if (tool === 'read_code') {
    const repo = readString(record, 'repo');
    const path = readString(record, 'path');
    const line = readPositiveInt(record.line);
    if (path) {
      return { kind: 'query', text: `${repo ? `${repo}:` : ''}${path}${line ? `:${line}` : ''}` };
    }
  }

  const command = recordedText(record, 'command', 'cmd');
  if (command) return { kind: 'command', text: command };

  const query = recordedText(record, 'query', 'expr', 'logql', 'promql', 'traceql', 'sql', 'q', 'selector', 'ref', 'path');
  if (query) return { kind: 'query', text: query };

  if (tool === 'log_overview' || tool === 'log_stats') {
    const derived = deriveLogQuery(record, serviceLabel);
    if (derived) return { kind: 'query', text: derived };
  }

  return null;
}

/** Extracts the target host/instance/service from arguments or facts for compact display. */
export function extractTargetObject(args: unknown, facts?: { label: string; value: string }[]): string | null {
  const record = asRecord(args);
  if (record) {
    const direct = readString(record, 'host', 'instance', 'device', 'service', 'node', 'cluster', 'repo', 'object', 'target');
    if (direct) return direct;
    const deviceId = readPositiveInt(record.device_id ?? record.id);
    if (deviceId !== null) return `#${deviceId}`;
  }
  if (facts) {
    const hostFact = facts.find(fact => /device|host|设备|主机/i.test(fact.label) && fact.value.trim() !== '');
    if (hostFact) return hostFact.value.trim();
  }
  return null;
}

export interface ExtractedFact {
  key: 'device' | 'component' | 'exitCode';
  value: string;
}

/** Parses execution details (device, component version, exit code) when carried by the tool result. */
export function extractResultFacts(tool: string, result: string): ExtractedFact[] {
  const clean = stripStepHeader(result).trim();
  if (!clean) return [];
  const facts: ExtractedFact[] = [];

  if (tool === 'run_skill_tool' || clean.startsWith('主机 ')) {
    const firstLine = clean.split(/\r?\n/, 1)[0] ?? '';
    const segments = firstLine.split('，').map(s => s.trim());
    for (const seg of segments) {
      if (seg.startsWith('主机 ')) {
        const val = seg.slice(3).trim();
        if (val) facts.push({ key: 'device', value: val });
      } else if (seg.startsWith('组件 ')) {
        const val = seg.slice(3).trim();
        if (val && val !== '（版本未知）') facts.push({ key: 'component', value: val });
      } else if (seg.startsWith('退出码 ')) {
        const val = seg.slice(4).trim();
        if (val) facts.push({ key: 'exitCode', value: val });
      }
    }
    if (facts.length > 0) return facts;
  }

  if (clean.startsWith('{')) {
    try {
      const parsed = JSON.parse(clean) as unknown;
      if (parsed && typeof parsed === 'object' && !Array.isArray(parsed)) {
        const obj = parsed as ArgsRecord;
        const device = readString(obj, 'hostname', 'device', 'host', 'name');
        if (device) facts.push({ key: 'device', value: device });
        const component = readString(obj, 'edge_version', 'component_version', 'version');
        if (component) facts.push({ key: 'component', value: component });
        const exitCode = readNumber(obj, 'exit_code');
        if (exitCode !== null) facts.push({ key: 'exitCode', value: String(exitCode) });
      }
    } catch {
      // Ignore non-JSON or truncated JSON output.
    }
  }

  return facts;
}

/** Picks the first supporting line from the result (or falls back to summary / first non-empty line). */
export function firstSupportingLine(
  result: string | undefined,
  citedText: string | undefined,
  summary: string,
): string | null {
  if (result && result.trim() !== '') {
    const clean = stripStepHeader(result);
    const lines = clean.split(/\r?\n/);
    if (citedText && citedText.trim() !== '') {
      const hits = supportingLines(lines, citedText, true);
      if (hits.size > 0) {
        const firstIdx = hits.values().next().value!;
        const text = (lines[firstIdx] ?? '').replace(/\s+/g, ' ').trim();
        if (text) return text;
      }
    }
    if (summary.trim()) return summary.trim();
    for (const line of lines) {
      const preview = line.replace(/\s+/g, ' ').trim();
      if (preview && preview !== '{' && preview !== '}') return preview;
    }
  }
  return summary.trim() || null;
}
