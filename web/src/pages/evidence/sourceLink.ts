/**
 * Recreates a cited query in Explore using the URL parameters the console supports. Pure; no network.
 */
import { deriveLogQuery, logReplayLink, parseRecordRef, recordRefExploreHref } from './logReplay';
import {
  appendWindow, asRecord, escapeRegex, makeSourceLink, parseTimestampMs, readNumber, readString, recordedText,
  resolveWindow, stripStepHeader, type ArgsRecord, type CitedCall, type SourceLink,
} from './recordedCall';

export { escapeRegex, stripStepHeader, type CitedCall, type SourceLink } from './recordedCall';
export { extractRecordRefs, parseRecordRef, recordedLogs, recordRefExploreHref } from './logReplay';
export type { LogRecordRef } from '../telemetry/logsApi';

const CITE_TAG_RE = /\[(?:m\d+:)?E\d+(?:\s*,\s*(?:m\d+:)?E\d+)*\]/g;
const KNOWLEDGE_REF_RE = /^K(\d+)(?::(\d+))?(?:@([^\s]+))?$/;
const DEVICE_PREFIX_RE = /^device:(\d+)$/;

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

    case 'query_logs':
    case 'search_logs':
    case 'get_log_record':
    case 'query_logql':
    case 'log_samples':
    case 'log_overview':
    case 'log_stats':
      return logReplayLink(call.tool, args, call.at, serviceLabel);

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
