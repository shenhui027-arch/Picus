/**
 * Where a cited observation can be checked again in the console: the explore pages take the same
 * query and window as URL parameters (pages/telemetry/links.ts). Pure; no network.
 */

/** One tool call as the evidence UI sees it: the step's name and arguments, and when it ran. */
export interface CitedCall {
  tool: string;
  args: unknown;
  /** When the call ran (RFC 3339); the window falls back to 15 minutes before it when args carry none. */
  at: string;
}

export interface SourceLink {
  /** A console path, always starting with "/". */
  href: string;
  /** i18n key under evidence.source.*: metrics, logs, traces, device, knowledge. */
  labelKey: 'metrics' | 'logs' | 'traces' | 'device' | 'knowledge';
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

function readString(record: ArgsRecord, ...keys: string[]): string | null {
  for (const key of keys) {
    const val = record[key];
    if (typeof val === 'string') {
      const trimmed = val.trim();
      if (trimmed !== '') return trimmed;
    }
  }
  return null;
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

function resolveWindow(args: ArgsRecord, at: string): { from: number; to: number } | null {
  const startMs = parseTimestampMs(args.start ?? args.from);
  const endMs = parseTimestampMs(args.end ?? args.to);
  if (startMs !== null && endMs !== null) {
    const from = Math.floor(startMs / 1000);
    const to = Math.ceil(endMs / 1000);
    if (from < to) return { from, to };
    if (from === to) return { from: from - 1, to };
  }

  const atMs = parseTimestampMs(at);
  const lookbackMinutes = readNumber(args, 'lookback_minutes');
  if (lookbackMinutes !== null && lookbackMinutes > 0) {
    const anchorMs = endMs ?? atMs;
    if (anchorMs !== null) {
      const to = Math.ceil(anchorMs / 1000);
      const from = to - Math.max(60, Math.round(lookbackMinutes * 60));
      return { from, to };
    }
  }

  if (startMs !== null && atMs !== null) {
    const from = Math.floor(startMs / 1000);
    const to = Math.ceil(atMs / 1000);
    if (from < to) return { from, to };
  }

  if (atMs !== null) {
    const to = Math.ceil(atMs / 1000);
    return { from: to - 900, to };
  }

  return null;
}

function appendWindow(params: URLSearchParams, window: { from: number; to: number } | null): void {
  if (!window) return;
  params.set('from', String(window.from));
  params.set('to', String(window.to));
}

function escapeRegex(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}

function deriveLogQuery(args: ArgsRecord): string | null {
  const direct = readString(args, 'query', 'logql', 'q', 'selector');
  if (direct) return direct;
  const service = readString(args, 'service');
  if (service) return `{service_name=${JSON.stringify(service)}}`;
  const rawServices = args.services;
  if (Array.isArray(rawServices)) {
    const list = rawServices
      .filter((item): item is string => typeof item === 'string' && item.trim() !== '')
      .map(item => item.trim());
    if (list.length === 1) return `{service_name=${JSON.stringify(list[0])}}`;
    if (list.length > 1) {
      const joined = list.map(escapeRegex).join('|');
      return `{service_name=~${JSON.stringify(joined)}}`;
    }
  }
  const host = readString(args, 'host');
  if (host) return `{service_name=~".+"} | host_name=${JSON.stringify(host)}`;
  return null;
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
export function sourceLinkFor(call: CitedCall): SourceLink | null {
  const args = asRecord(call.args);
  if (!args) return null;

  switch (call.tool) {
    case 'query_promql':
    case 'get_metric_series': {
      const expr = readString(args, 'query', 'expr');
      if (!expr) return null;
      const params = new URLSearchParams({ tab: 'metrics', query: expr });
      appendWindow(params, resolveWindow(args, call.at));
      return { href: `/explore?${params.toString()}`, labelKey: 'metrics' };
    }

    case 'query_logql':
    case 'log_samples':
    case 'log_overview':
    case 'log_stats': {
      const query = deriveLogQuery(args);
      if (!query) return null;
      const params = new URLSearchParams({ tab: 'logs', q: query });
      appendWindow(params, resolveWindow(args, call.at));
      return { href: `/explore?${params.toString()}`, labelKey: 'logs' };
    }

    case 'get_trace': {
      const traceId = readString(args, 'trace_id', 'trace', 'id');
      if (!traceId) return null;
      const params = new URLSearchParams({ tab: 'traces', trace: traceId });
      return { href: `/explore?${params.toString()}`, labelKey: 'traces' };
    }

    case 'query_traces': {
      const service = readString(args, 'service');
      if (!service) return null;
      const params = new URLSearchParams({ tab: 'traces', service });
      const endpoint = readString(args, 'endpoint');
      if (endpoint) params.set('endpoint', endpoint);
      const status = readString(args, 'status');
      if (status) params.set('status', status);
      const min = readNumber(args, 'min_duration_ms');
      if (min !== null && min > 0) params.set('min', String(min));
      const max = readNumber(args, 'max_duration_ms');
      if (max !== null && max > 0) params.set('max', String(max));
      appendWindow(params, resolveWindow(args, call.at));
      return { href: `/explore?${params.toString()}`, labelKey: 'traces' };
    }

    case 'query_apm': {
      const traceId = readString(args, 'trace_id');
      if (!traceId) return null;
      const params = new URLSearchParams({ tab: 'traces', trace: traceId });
      return { href: `/explore?${params.toString()}`, labelKey: 'traces' };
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
          return {
            href: `/knowledge/documents/${match[1]}${suffix ? `?${suffix}` : ''}`,
            labelKey: 'knowledge',
          };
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
        return {
          href: `/knowledge/documents/${docId}${suffix ? `?${suffix}` : ''}`,
          labelKey: 'knowledge',
        };
      }
      return null;
    }

    case 'search_knowledge': {
      const docId = readPositiveInt(args.document_id ?? args.doc_id);
      if (docId !== null) {
        return { href: `/knowledge/documents/${docId}`, labelKey: 'knowledge' };
      }
      const query = readString(args, 'query', 'q');
      if (!query) return null;
      const params = new URLSearchParams({ tab: 'search', q: query });
      for (const key of ['type', 'service', 'environment'] as const) {
        const val = readString(args, key);
        if (val) params.set(key, val);
      }
      return { href: `/knowledge?${params.toString()}`, labelKey: 'knowledge' };
    }

    default:
      break;
  }

  const deviceId = extractDeviceId(call.tool, args);
  if (deviceId !== null) {
    return { href: `/devices/hosts/${deviceId}`, labelKey: 'device' };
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
export function supportingLines(result: string, citedText: string): Set<number> {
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

  const lines = result.split(/\r?\n/);
  const lowerQuoted = [...quotedTokens];
  for (let i = 0; i < lines.length; i += 1) {
    const line = lines[i];
    if (!line) continue;
    if (numberRegexes.some(re => re.test(line))) {
      matched.add(i);
      continue;
    }
    const lowerLine = line.toLowerCase();
    if (lowerQuoted.some(token => lowerLine.includes(token))) {
      matched.add(i);
    }
  }

  return matched;
}

/** Extracts the main query or command from a tool call's arguments for preview cards and drawers. */
export function extractPrimaryQuery(tool: string, args: unknown): { kind: 'query' | 'command'; text: string } | null {
  const record = asRecord(args);
  if (!record) return null;

  if (tool === 'run_skill_tool') {
    const skill = readString(record, 'skill');
    const skillTool = readString(record, 'tool');
    const nested = asRecord(record.args);
    const cmd = nested ? readString(nested, 'command', 'cmd', 'query', 'path') : null;
    if (cmd) return { kind: 'command', text: cmd };
    if (skill && skillTool) {
      const suffix = nested ? ` ${JSON.stringify(nested)}` : '';
      return { kind: 'command', text: `${skill}/${skillTool}${suffix}` };
    }
  }

  if (tool === 'propose_action') {
    const action = readString(record, 'action');
    const params = asRecord(record.params);
    if (action) {
      const suffix = params ? ` ${JSON.stringify(params)}` : '';
      return { kind: 'command', text: `${action}${suffix}` };
    }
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

  const command = readString(record, 'command', 'cmd');
  if (command) return { kind: 'command', text: command };

  const query = readString(record, 'query', 'expr', 'logql', 'promql', 'traceql', 'sql', 'q', 'selector', 'ref', 'path');
  if (query) return { kind: 'query', text: query };

  if (tool === 'log_overview' || tool === 'log_stats') {
    const derived = deriveLogQuery(record);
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
      const hits = supportingLines(clean, citedText);
      if (hits.size > 0) {
        const firstIdx = Math.min(...hits);
        const text = (lines[firstIdx] ?? '').replace(/\s+/g, ' ').trim();
        if (text) return text;
      }
    }
    if (summary.trim()) return summary.trim();
    const firstNonEmpty = lines.map(line => line.replace(/\s+/g, ' ').trim()).find(line => line !== '' && line !== '{' && line !== '}');
    if (firstNonEmpty) return firstNonEmpty;
  }
  return summary.trim() || null;
}
