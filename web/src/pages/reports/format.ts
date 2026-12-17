import i18n from '../../i18n';
import { formatNumber, formatPercent } from '../../lib/format';
import { pickScale, type ValueScale } from './blocks/chart/reportChartTheme';
import type { ChartBlockData, EvidenceBlockData, EvidenceRowData, Interpolation, ResolvedBlock, SnapshotSource } from './types';

export { pickScale, type ValueScale };

export function positiveId(raw?: string | null) {
  if (!raw || !/^[1-9]\d*$/.test(raw)) return null;
  return Number.isSafeInteger(Number(raw)) ? Number(raw) : null;
}

const MINUS = '\u2212';

function withMinus(text: string): string {
  return text.startsWith('-') ? `${MINUS}${text.slice(1)}` : text;
}

export function evidenceRowCount(row: EvidenceRowData): number {
  return row.count ?? row.refs?.length ?? 1;
}

/** Grouped rows can represent several source records. Counts describe observations, never confidence. */
export function evidenceBreakdown(data?: EvidenceBlockData) {
  if (!data) return [];
  const rows = data.rows ?? [];
  return (['abnormal', 'error', 'empty', 'unknown', 'partial', 'normal', 'ok'] as const).flatMap(state => {
    const count = data.counts?.[state] ?? rows.reduce((n, row) => n + (row.state === state ? evidenceRowCount(row) : 0), 0);
    return count > 0 ? [{ state, count }] : [];
  });
}

/** Frozen reports store RFC 3339 dates. Preview and legacy charts use millisecond pairs. */
export function chartWindow(window: ChartBlockData['window']): [number, number] | undefined {
  if (!window) return;
  const [start, end] = Array.isArray(window) ? window : [Date.parse(window.start), Date.parse(window.end)];
  if (Number.isFinite(start) && Number.isFinite(end) && start < end) return [start, end];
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

/** Keep every delimiter and line break in a report, including grouped legacy citations. */
export function inlineReferenceParts(text: string) {
  const parts: { text: string; ref?: string }[] = [];
  let cursor = 0;
  for (const group of text.matchAll(inlineRefGroupPattern)) {
    for (const token of group[0].matchAll(singleRefPattern)) {
      const start = group.index + token.index;
      parts.push({ text: text.slice(cursor, start) }, { text: token[0], ref: token[0] });
      cursor = start + token[0].length;
    }
  }
  parts.push({ text: text.slice(cursor) });
  return parts;
}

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
  const units = ['B', 'KiB', 'MiB', 'GiB', 'TiB', 'PiB'];
  let idx = 0;
  let value = abs;
  while (value >= 1024 && idx < units.length - 1) {
    value /= 1024;
    idx += 1;
  }
  const signed = bytes < 0 ? -value : value;
  const formatted = formatNumber(signed, {
    maximumFractionDigits: idx === 0 ? 0 : 1,
    useGrouping: Math.abs(signed) >= 10_000,
  });
  return `${withMinus(formatted)} ${units[idx]}`;
}

/** Formats a number using a pre-computed axis/column scale so every tick/cell shares unit and precision (§3.7). */
export function formatScaledValue(value: number, scale: ValueScale, withUnit = false): string {
  if (!Number.isFinite(value)) return '—';
  if (scale.unit === '%') {
    const formatted = withMinus(formatPercent(value, scale.divisor === 0.01 ? 'ratio' : 'percent'));
    return withUnit ? formatted : formatted.replace(/%$/, '');
  }
  const rawScaled = value / scale.divisor;
  const scaled = Math.abs(rawScaled) < 1e-12 ? 0 : rawScaled;
  const num =
    scaled === 0
      ? '0'
      : withMinus(
          formatNumber(scaled, {
            minimumFractionDigits: scale.digits,
            maximumFractionDigits: scale.digits,
            useGrouping: Math.abs(scaled) >= 10_000,
          }),
        );
  if (!withUnit || !scale.unit) return num;
  if (scale.unit === 'K' || scale.unit === 'M' || scale.unit === 'G' || /[\u4e00-\u9fff]/.test(scale.unit)) {
    return `${num}${scale.unit}`;
  }
  return `${num} ${scale.unit}`;
}

export function formatUnitLabel(unit?: string): string {
  const u = (unit ?? '').trim();
  if (!u || u === 'count') return '';
  if (u === 'ratio' || u === 'percent' || u === 'pct') return '%';
  if (u === 'bytes') return 'B';
  return u;
}

function formatDurationSpan(ms: number): string {
  const sign = ms < 0 ? MINUS : '';
  const seconds = Math.round(Math.abs(ms) / 1000);
  const minutes = Math.floor(seconds / 60);
  const remSec = seconds % 60;
  if (minutes < 60) {
    return `${sign}${remSec === 0 ? i18n.t('duration.minutes', { minutes }) : i18n.t('duration.minutesSeconds', { minutes, seconds: remSec })}`;
  }
  const hours = Math.floor(minutes / 60);
  const remMin = minutes % 60;
  return `${sign}${remMin === 0 ? i18n.t('duration.hours', { hours }) : i18n.t('duration.hoursMinutes', { hours, minutes: remMin })}`;
}

export function formatPercentLiteral(text: string): string {
  const match = /^([+-]?(?:\d+(?:\.\d+)?|\.\d+))\s*%$/.exec(text.trim());
  return match ? (match[1].startsWith('+') ? '+' : '') + formatPercent(Number(match[1]), 'percent') : text;
}

/** Formats a resolved scalar metric with its unit for display in stats, kv, comparison, and tables (§3.7). */
export function formatMetricValue(
  value: unknown,
  unit?: string,
  empty = '—',
): string {
  if (value === null || value === undefined || value === '') return empty;
  if (typeof value === 'string') return formatPercentLiteral(value);
  if (typeof value === 'boolean') {
    const isZh = (i18n.resolvedLanguage ?? i18n.language ?? '').startsWith('zh');
    return isZh ? (value ? '是' : '否') : (value ? 'Yes' : 'No');
  }
  if (typeof value !== 'number' || Number.isNaN(value)) return empty;

  const u = (unit ?? '').trim();
  if (u === 'ms') {
    const abs = Math.abs(value);
    if (abs < 1000) {
      const digits = abs > 0 && abs < 10 ? 1 : 0;
      return `${withMinus(formatNumber(value, { maximumFractionDigits: digits, useGrouping: abs >= 10_000 }))} ms`;
    }
    if (abs < 60_000) {
      const sec = value / 1000;
      return `${withMinus(formatNumber(sec, { maximumFractionDigits: Math.abs(sec) < 10 ? 2 : 1 }))} s`;
    }
    return formatDurationSpan(value);
  }
  if (u === 's') {
    const abs = Math.abs(value);
    if (value !== 0 && abs < 1) {
      const ms = value * 1000;
      return `${withMinus(formatNumber(ms, { maximumFractionDigits: Math.abs(ms) < 10 ? 1 : 0 }))} ms`;
    }
    if (abs < 60) {
      return `${withMinus(formatNumber(value, { maximumFractionDigits: abs < 10 ? 2 : 1 }))} s`;
    }
    return formatDurationSpan(value * 1000);
  }
  if (u === 'min') {
    if (Math.abs(value) >= 60) {
      return formatDurationSpan(value * 60_000);
    }
    const isZh = (i18n.resolvedLanguage ?? i18n.language ?? '').startsWith('zh');
    const num = withMinus(formatNumber(value, { maximumFractionDigits: 1, useGrouping: Math.abs(value) >= 10_000 }));
    return `${num} ${isZh ? '分钟' : 'min'}`;
  }
  if (u === 'bytes' || u === 'B') {
    return formatBytes(value);
  }
  if (u === 'bytes/s' || u === 'B/s') {
    return `${formatBytes(value)}/s`;
  }
  if (u === 'ratio' || u === '%' || u === 'percent' || u === 'pct') {
    return withMinus(formatPercent(value, u === 'ratio' ? 'ratio' : 'percent'));
  }
  if (u === 'pp') {
    const digits = Math.abs(value) > 0 && Math.abs(value) < 10 ? 2 : 1;
    return `${withMinus(formatNumber(value, { maximumFractionDigits: digits }))} pp`;
  }
  if (u === 'count') {
    return withMinus(formatNumber(value, { maximumFractionDigits: 0, useGrouping: Math.abs(value) >= 10_000 }));
  }
  const abs = Math.abs(value);
  const digits = abs >= 100 ? 0 : abs >= 10 ? 1 : 2;
  const num = withMinus(formatNumber(value, { maximumFractionDigits: digits, useGrouping: abs >= 10_000 }));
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
  const sign = delta > 0 ? '+' : MINUS;
  return `${sign}${formatMetricValue(Math.abs(delta), unit)}`;
}

export function formatRelativePercent(change: number): string {
  const percent = withMinus(formatPercent(change));
  return change > 0 && percent !== formatPercent(0) ? `+${percent}` : percent;
}

/** Resolves the effective timezone for exports: export tz -> snapshot tz -> site tz -> browser local tz -> 'UTC'. */
export function resolveExportTimezone(
  exportTz?: string,
  snapshotTz?: string,
  siteTz?: string,
): string {
  const browserTz =
    typeof Intl !== 'undefined'
      ? Intl.DateTimeFormat().resolvedOptions().timeZone
      : undefined;
  for (const raw of [exportTz, snapshotTz, siteTz, browserTz, 'UTC']) {
    const candidate = (raw ?? '').trim();
    if (!candidate) continue;
    try {
      new Intl.DateTimeFormat('en-CA', { timeZone: candidate });
      return candidate;
    } catch {
      // Fall through to next candidate.
    }
  }
  return 'UTC';
}

export function dateParts(input: string | number | Date, tz: string): { date: string; time: string; compactDate: string } | null {
  const d = input instanceof Date ? input : new Date(input);
  if (Number.isNaN(d.getTime())) return null;
  const parts = new Intl.DateTimeFormat('en-CA', {
    timeZone: tz,
    year: 'numeric',
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
  }).formatToParts(d);
  const map: Record<string, string> = {};
  for (const p of parts) {
    if (p.type !== 'literal') map[p.type] = p.value;
  }
  const y = map.year ?? '1970';
  const m = map.month ?? '01';
  const day = map.day ?? '01';
  const hh = map.hour === '24' ? '00' : (map.hour ?? '00');
  const mm = map.minute ?? '00';
  return {
    date: `${y}-${m}-${day}`,
    time: `${hh}:${mm}`,
    compactDate: `${y}${m}${day}`,
  };
}

export function formatAbsDateTime(input: string | number | Date | undefined, tz = 'UTC'): string {
  if (input === undefined || input === '') return '';
  const p = dateParts(input, tz);
  return p ? `${p.date} ${p.time}` : '';
}

export function referenceTopologyLabel(
  block: ResolvedBlock,
  sourceMeta: (ref: string) => SnapshotSource['meta'],
  tr: (key: string, params?: Record<string, unknown>) => string,
  timezone?: string,
): { title: string; note: string } | undefined {
  if (block.type !== 'topology') return undefined;
  for (const ref of block.refs ?? []) {
    const meta = sourceMeta(ref);
    if (meta?.kind !== 'reference') continue;
    const tz = resolveExportTimezone(timezone);
    const captured = formatAbsDateTime(meta.captured_at, tz);
    const note = tr('topology.referenceNote');
    return {
      title: tr('topology.referenceTitle'),
      note: captured ? `${note} ${tr('topology.referenceCapturedAt', { time: `${captured} (${tz})` })}` : note,
    };
  }
}
