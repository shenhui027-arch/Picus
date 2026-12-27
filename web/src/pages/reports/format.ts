import { formatNumber, formatPercent } from '../../lib/format';
import { formatMetricValue, formatSignedDelta } from '../../ui/chart/metricFormat';
export * from '../../ui/chart/metricFormat';
import type { ChartBlockData, EvidenceBlockData, EvidenceRowData, Interpolation, PageSnapshot, ResolvedBlock, SnapshotSource, WhatIfBlockData } from './types';

export function formatFrozenScalar(display: unknown, value: unknown, unit?: string): string {
  if (display != null && String(display).trim()) return String(display);
  if (value == null) return '—';
  if (typeof value === 'number') return Number.isFinite(value) ? formatMetricValue(value, unit, '—') : '—';
  const text = String(value).trim();
  if (!text) return '—';
  if (!unit || text.endsWith(unit)) return text;
  return unit === '%' ? `${text}%` : `${text} ${unit}`;
}

// Choose the saved scenario once for the canvas, document and slide planner.
// The compatibility table also contains a provenance row, not another metric.
export function frozenWhatIf(data: WhatIfBlockData) {
  const isUserAdjusted = data.assumption_source === 'user_adjusted';
  const active = isUserAdjusted ? data.adjusted : data.baseline;
  const controls = active?.controls ?? [];
  const metrics = active?.metrics ?? [];
  const badgeKey = isUserAdjusted ? 'frozenGenui.whatIf.userAdjustedBadge' : 'frozenGenui.whatIf.originalReplyBadge';
  const noteKey = isUserAdjusted ? 'pages.whatIf.userAdjusted' : 'pages.whatIf.originalReply';
  const detail = data.assumption_note_key === noteKey ? '' : data.assumption_note?.trim();
  return { isUserAdjusted, controls, metrics, count: controls.length + metrics.length, badgeKey, detail };
}

// Preserve the evidence and edit offsets in the frozen snapshot. Only present a
// shorter peak when the plotted value AND its timestamp identify the caption.
export function displayTakeaway(block: ResolvedBlock, snapshot?: PageSnapshot) {
  const text = block.takeaway;
  if (!text || !snapshot || !/^INC-[1-9]\d*$/.test(snapshot.header.report_no ?? '') ||
    block.state !== 'ok' || !/^metric-\d+$/.test(block.key) ||
    (block.type !== 'chart' && block.type !== 'sparkline') ||
    block.interpolations?.some(i => i.at === 'takeaway')) return text;

  const chart = block.data as ChartBlockData | undefined;
  const series = chart?.series?.filter(s => s.axis !== 1);
  if (series?.length !== 1 || chart?.threshold?.state === 'ok' || chart?.thresholds?.length) return text;
  const line = series[0];
  const unit = line.unit || chart?.unit;
  if (unit !== 'ratio' && unit !== '%') return text;
  const tokens = text.match(/[+-]?\d+(?:\.\d+)?%/g);
  if (tokens?.length !== 1 || !/\.\d{3,}%$/.test(tokens[0])) return text;

  let peak = -Infinity;
  let at = Infinity;
  for (const [time, value] of line.points ?? []) {
    if (value === null || !Number.isFinite(value) || !Number.isFinite(time)) continue;
    if (value > peak || (value === peak && time < at)) {
      peak = value;
      at = time;
    }
  }
  const percent = unit === 'ratio' ? peak * 100 : peak;
  if (!Number.isFinite(percent) || percent !== Number(tokens[0].slice(0, -1))) return text;
  // Avoid rounding a partial rate to zero or a full 100%.
  const magnitude = Math.abs(percent);
  if (magnitude < 0.005 || Math.abs(magnitude - 100) <= 0.005) return text;
  const when = formatAbsDateTime(at, resolveExportTimezone(snapshot.timezone || 'UTC')).slice(5);
  const stamp = text.slice(text.indexOf(tokens[0]) + tokens[0].length).match(/^\D{0,6}(\d\d-\d\d \d\d:\d\d)/);
  if (!when || stamp?.[1] !== when) return text;
  const plus = tokens[0].startsWith('+') ? '+' : '';
  return text.replace(tokens[0], plus + formatPercent(peak, unit === 'ratio' ? 'ratio' : 'percent'));
}

// The relative change is a percent. The difference of two rates is in
// percentage points, including legacy rate aliases emitted by older pages.
export function formatChangeAmount(delta: number, rawUnit?: string, pp = 'pp') {
  const unit = (rawUnit ?? '').trim();
  if (!['ratio', '%', 'pct', 'percent', 'pp'].includes(unit)) return formatSignedDelta(delta, unit);
  const points = unit === 'ratio' ? delta * 100 : delta;
  const magnitude = Math.abs(points);
  const sign = points > 0 ? '+' : points < 0 ? '−' : '';
  if (magnitude > 0 && magnitude < .01) return (points < 0 ? '>−' : '<+') + '0.01 ' + pp;
  const amount = formatNumber(magnitude, { minimumFractionDigits: 2, maximumFractionDigits: 2 });
  return sign + amount + ' ' + pp;
}

export function formatScore(score: number | null | undefined, missing: string) {
  return typeof score === 'number' && Number.isFinite(score)
    ? formatNumber(score, { maximumFractionDigits: 2 }) + ' / 100' : missing;
}

export function positiveId(raw?: string | null) {
  if (!raw || !/^[1-9]\d*$/.test(raw)) return null;
  return Number.isSafeInteger(Number(raw)) ? Number(raw) : null;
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

// Do not collapse adjacent samples or a short observation window to the same minute.
export function formatExportInstant(input: string | number | Date | undefined, tz: string): string {
  const minute = formatAbsDateTime(input, tz);
  if (!minute || input === undefined) return '';
  const date = input instanceof Date ? input : new Date(input);
  const second = date.getUTCSeconds();
  const ms = date.getUTCMilliseconds();
  if (!second && !ms) return minute;
  return minute + ':' + String(second).padStart(2, '0') + (ms ? '.' + String(ms).padStart(3, '0') : '');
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
