import { formatNumber } from '../../lib/format';
import { formatSpan } from '../investigate/format';
import type { EvidenceRowData, Interpolation } from './types';

export function evidenceRowCount(row: EvidenceRowData): number {
  return row.count ?? row.refs?.length ?? 1;
}

export interface TextSegment {
  text: string;
  interpolation?: Interpolation;
}

const encoder = new TextEncoder();
const decoder = new TextDecoder();

/**
 * Splits a resolved string into plain and interpolated spans using the backend's UTF-8 byte offsets.
 * Falls back cleanly to a single plain segment if any offset is out of bounds or overlaps.
 */
export function sliceByUtf8Bytes(
  text: string,
  interpolations: Interpolation[] | undefined,
  at?: string,
): TextSegment[] {
  if (!text) return [];
  const relevant = (interpolations ?? [])
    .filter(item => !at || item.at === at)
    .sort((a, b) => a.start - b.start);
  if (relevant.length === 0) return [{ text }];

  const bytes = encoder.encode(text);
  const segments: TextSegment[] = [];
  let cursor = 0;

  for (const item of relevant) {
    if (item.start < cursor || item.end <= item.start || item.end > bytes.length) {
      return [{ text }];
    }
    if (item.start > cursor) {
      segments.push({ text: decoder.decode(bytes.subarray(cursor, item.start)) });
    }
    segments.push({
      text: decoder.decode(bytes.subarray(item.start, item.end)),
      interpolation: item,
    });
    cursor = item.end;
  }

  if (cursor < bytes.length) {
    segments.push({ text: decoder.decode(bytes.subarray(cursor)) });
  }
  return segments;
}

const inlineRefGroupPattern = /(?:\s*\[((?:E\d+|m\d+:E\d+)(?:\s*,\s*(?:E\d+|m\d+:E\d+))*)\])+/g;
const singleRefPattern = /m\d+:E\d+|E\d+/g;

/** Extracts inline `[E17][E25]` citations from legacy prose so they render as quiet hover chips. */
export function extractInlineRefs(text: string): { clean: string; refs: string[] } {
  if (!text) return { clean: '', refs: [] };
  const refs: string[] = [];
  const seen = new Set<string>();
  const clean = text
    .replace(inlineRefGroupPattern, match => {
      for (const token of match.match(singleRefPattern) ?? []) {
        if (!seen.has(token)) {
          seen.add(token);
          refs.push(token);
        }
      }
      return '';
    })
    .replace(/\s{2,}/g, ' ')
    .replace(/\s+([。；，,.;!?！？])/g, '$1')
    .trim();
  return { clean, refs };
}

const allowedLinkRoutes = new Set([
  'incidents',
  'reports',
  'investigations',
  'inspections',
  'topology',
  'services',
  'explore',
  'traces',
  'devices',
  'kube',
  'approvals',
  'knowledge',
  'workflows',
  'assistant',
]);

export function isAllowedInternalLink(raw: string): boolean {
  if (!raw.startsWith('/') || raw.startsWith('//') || /[\\\s]/.test(raw)) return false;
  const path = raw.split(/[?#]/, 1)[0];
  const segments = path.split('/');
  if (segments.some(seg => seg === '.' || seg === '..')) return false;
  const root = segments[1] ?? '';
  return allowedLinkRoutes.has(root);
}

export type InlineToken =
  | { kind: 'text'; text: string }
  | { kind: 'bold'; text: string }
  | { kind: 'code'; text: string }
  | { kind: 'link'; label: string; to: string };

const tokenPattern = /(\*\*[^*\n]+\*\*|`[^`\n]+`|\[[^\]\r\n]+\]\([^)\r\n]+\))/g;

/** Parses the restricted Markdown dialect (`**bold**`, `` `code` ``, `[label](/internal)`). */
export function parseSafeInlineMarkdown(line: string): InlineToken[] {
  const tokens: InlineToken[] = [];
  let last = 0;
  for (const match of line.matchAll(tokenPattern)) {
    const idx = match.index ?? 0;
    if (idx > last) tokens.push({ kind: 'text', text: line.slice(last, idx) });
    const raw = match[0];
    if (raw.startsWith('**') && raw.endsWith('**')) {
      tokens.push({ kind: 'bold', text: raw.slice(2, -2) });
    } else if (raw.startsWith('`') && raw.endsWith('`')) {
      tokens.push({ kind: 'code', text: raw.slice(1, -1) });
    } else if (raw.startsWith('[')) {
      const sep = raw.indexOf('](');
      const label = raw.slice(1, sep);
      const href = raw.slice(sep + 2, -1);
      if (isAllowedInternalLink(href)) {
        tokens.push({ kind: 'link', label, to: href });
      } else {
        tokens.push({ kind: 'text', text: label });
      }
    }
    last = idx + raw.length;
  }
  if (last < line.length) tokens.push({ kind: 'text', text: line.slice(last) });
  return tokens;
}

export function formatBytes(bytes: number): string {
  const abs = Math.abs(bytes);
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB'];
  let idx = 0;
  let value = abs;
  while (value >= 1024 && idx < units.length - 1) {
    value /= 1024;
    idx += 1;
  }
  const signed = bytes < 0 ? -value : value;
  return `${formatNumber(signed, { maximumFractionDigits: idx === 0 ? 0 : 1 })} ${units[idx]}`;
}

export function formatUnitLabel(unit?: string): string {
  const u = (unit ?? '').trim();
  if (!u || u === 'count') return '';
  if (u === 'ratio') return '%';
  if (u === 'bytes') return 'B';
  return u;
}

/** Determines uniform decimal precision across a percentage/ratio table column. */
export function computeColumnPercentDigits(values: number[], isRatio: boolean): number {
  let digits = 0;
  for (const raw of values) {
    if (!Number.isFinite(raw) || raw === 0) continue;
    const pct = isRatio && Math.abs(raw) <= 1 ? raw * 100 : raw;
    if (Math.abs(pct - Math.round(pct)) >= 1e-6) {
      if (Math.abs(pct * 10 - Math.round(pct * 10)) >= 1e-6) {
        return 2;
      }
      digits = 1;
    }
  }
  return digits;
}

/** Formats a resolved scalar metric with its unit for display in stats, kv, comparison, and tables. */
export function formatMetricValue(
  value: unknown,
  unit?: string,
  empty = '—',
  opts?: { fixedFractionDigits?: number },
): string {
  if (value === null || value === undefined || value === '') return empty;
  if (typeof value === 'string') return value;
  if (typeof value === 'boolean') return value ? 'true' : 'false';
  if (typeof value !== 'number' || Number.isNaN(value)) return empty;

  const u = (unit ?? '').trim();
  if (u === 'ms') {
    if (Math.abs(value) < 1000) return `${formatNumber(value, { maximumFractionDigits: value < 10 ? 1 : 0 })} ms`;
    return formatSpan(value);
  }
  if (u === 's') {
    if (value !== 0 && Math.abs(value) < 1) {
      const ms = value * 1000;
      return `${formatNumber(ms, { maximumFractionDigits: Math.abs(ms) < 10 ? 1 : 0 })} ms`;
    }
    if (Math.abs(value) < 60) return `${formatNumber(value, { maximumFractionDigits: Math.abs(value) < 10 ? 2 : 1 })} s`;
    return formatSpan(value * 1000);
  }
  if (u === 'min') {
    return `${formatNumber(value, { maximumFractionDigits: 1 })} min`;
  }
  if (u === 'bytes' || u === 'B') {
    return formatBytes(value);
  }
  if (u === 'ratio') {
    const pct = value * 100;
    const digits = opts?.fixedFractionDigits ?? (Math.abs(pct) > 0 && Math.abs(pct) < 10 ? 2 : 1);
    const numOpts =
      opts?.fixedFractionDigits !== undefined
        ? { minimumFractionDigits: digits, maximumFractionDigits: digits }
        : { maximumFractionDigits: digits };
    return `${formatNumber(pct, numOpts)}%`;
  }
  if (u === '%') {
    const digits = opts?.fixedFractionDigits ?? (Math.abs(value) > 0 && Math.abs(value) < 10 ? 2 : 1);
    const numOpts =
      opts?.fixedFractionDigits !== undefined
        ? { minimumFractionDigits: digits, maximumFractionDigits: digits }
        : { maximumFractionDigits: digits };
    return `${formatNumber(value, numOpts)}%`;
  }
  if (u === 'pp') {
    const digits = opts?.fixedFractionDigits ?? (Math.abs(value) > 0 && Math.abs(value) < 10 ? 2 : 1);
    const numOpts =
      opts?.fixedFractionDigits !== undefined
        ? { minimumFractionDigits: digits, maximumFractionDigits: digits }
        : { maximumFractionDigits: digits };
    return `${formatNumber(value, numOpts)} pp`;
  }
  if (u === 'count') {
    return formatNumber(value, { maximumFractionDigits: 0 });
  }
  const num = formatNumber(value, { maximumFractionDigits: Math.abs(value) >= 100 ? 1 : 2 });
  return u ? `${num} ${u}` : num;
}

/** Splits a formatted metric value into its numeric core and trailing unit for KPI typography hierarchy. */
export function splitMetricValue(
  value: unknown,
  unit?: string,
  empty = '—',
): { num: string; unit: string; missing: boolean } {
  if (value === null || value === undefined || value === '' || (typeof value === 'number' && Number.isNaN(value))) {
    return { num: empty, unit: '', missing: true };
  }
  const formatted = formatMetricValue(value, unit, empty);
  if (formatted === empty) return { num: empty, unit: '', missing: true };
  if (formatted.endsWith('%')) {
    return { num: formatted.slice(0, -1), unit: '%', missing: false };
  }
  const match = /^([+\-\u2212]?[\d.,]+)\s+(.+)$/.exec(formatted);
  if (match) {
    return { num: match[1], unit: match[2], missing: false };
  }
  return { num: formatted, unit: '', missing: false };
}

/** Normalizes legacy series labels (e.g. `(ratio)` or empty label with unit) into readable names. */
export function cleanSeriesLabel(
  label: string | undefined,
  labels: Record<string, string> | undefined,
  unit: string | undefined,
  index: number,
): string {
  const raw = (label ?? '').trim().replace(/\(ratio\)/g, '(%)');
  const bareParen = /^\(([^)]+)\)$/.exec(raw);
  if (raw && !bareParen) return raw;

  const identityKeys = ['service_name', 'service', 'pod', 'instance', 'host', 'job', 'method'];
  const parts: string[] = [];
  if (labels) {
    for (const key of identityKeys) {
      const v = labels[key]?.trim();
      if (v && !parts.includes(v)) {
        parts.push(v);
        if (parts.length >= 2) break;
      }
    }
    if (parts.length === 0 && labels.__name__) {
      parts.push(labels.__name__.replaceAll('_', ' ').trim());
    }
  }
  const unitText = formatUnitLabel(unit || bareParen?.[1]);
  if (parts.length > 0) {
    return unitText ? `${parts.join(' · ')} (${unitText})` : parts.join(' · ');
  }
  return unitText ? `S${index + 1} (${unitText})` : `S${index + 1}`;
}

export function formatSignedDelta(delta: number, unit?: string): string {
  if (delta === 0) return formatMetricValue(0, unit);
  const sign = delta > 0 ? '+' : '-';
  return `${sign}${formatMetricValue(Math.abs(delta), unit)}`;
}

export function formatRelativePercent(change: number): string {
  const pct = change * 100;
  const sign = pct > 0 ? '+' : '';
  return `${sign}${formatNumber(pct, { maximumFractionDigits: 1 })}%`;
}
