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

export type ArgsRecord = Record<string, unknown>;

const STEP_HEADER_RE = /^\[(?:m\d+:)?E\d+\]\s*工具\s+\S+\s+的(?:结果|结论|调用失败)[^\n]*\r?\n/;

/** Strips the agent protocol header line (`[E4] 工具 ... 的结果...`) when present. */
export function stripStepHeader(raw: string): string {
  return raw.replace(STEP_HEADER_RE, '');
}

export function asRecord(args: unknown): ArgsRecord | null {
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
export function recordedText(record: ArgsRecord, ...keys: string[]): string | null {
  for (const key of keys) {
    const text = record[key];
    if (typeof text === 'string' && text.trim()) return text;
  }
  return null;
}

export function readString(record: ArgsRecord, ...keys: string[]): string | null {
  return recordedText(record, ...keys)?.trim() ?? null;
}

export function readNumber(record: ArgsRecord, ...keys: string[]): number | null {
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

export function parseTimestampMs(value: unknown): number | null {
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

export function resolveWindow(args: ArgsRecord, at: string, defaultMinutes: number | null): { from: number; to: number } | null {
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

export function appendWindow(params: URLSearchParams, window: { from: number; to: number } | null): void {
  if (!window) return;
  params.set('from', String(window.from));
  params.set('to', String(window.to));
}

export function makeSourceLink(href: string, labelKey: SourceLink['labelKey'], dropped: string[] = []): SourceLink {
  return { href, labelKey, approximate: dropped.length > 0, dropped };
}

export function escapeRegex(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, '\\$&');
}
