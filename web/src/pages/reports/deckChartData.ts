import { formatExportInstant } from './format';
import { chartSampling } from '../../ui/chart/seriesSampling';
import type { ChartBlockData, ResolvedBlock } from './types';

type Tone = 'ok' | 'warn' | 'danger' | 'muted' | 'info';
type Lookup = (key: string) => string | undefined;

export type OfficeChart = {
  kind: 'line' | 'area' | 'bar' | 'stacked_bar' | 'pie' | 'donut' | 'scatter';
  unit: string;
  horizontal?: boolean;
  vertical?: boolean;
  xValues?: number[];
  sliceTones?: (Tone | undefined)[];
  totalLabel?: string;
  axis?: { min: number; max: number; step: number };
  seriesOffset?: number;
  part?: { index: number; count: number };
  detailLabel?: string;
  data: { name: string; labels: string[]; values: number[]; tone?: Tone }[];
};

export function chartSliceLabel(lookup: Lookup | undefined, key?: string, label?: string) {
  const inspection = key && ['pass', 'warn', 'fail', 'nodata'].includes(key) ? lookup?.('pages.inspection.' + key) : undefined;
  return inspection || (key && lookup?.('table.values.' + key)) || label || '—';
}

function tone(key?: string): Tone | undefined {
  switch (key) {
    case 'pass': case 'passed': case 'fixed': case 'ok': return 'ok';
    case 'medium': case 'warning': case 'warn': return 'warn';
    case 'high': case 'failed': case 'fail': case 'error': case 'open': case 'bad': return 'danger';
    case 'ignored': case 'nodata': return 'muted';
    case 'low': case 'info': case 'accepted': return 'info';
  }
}

function bars(d: ChartBlockData, title: string, unit: string): OfficeChart | undefined {
  const rows = d.categories ?? [];
  if (!rows.length || rows.length > 32 * 8) return;
  const named = rows.some(c => c.series);
  const stacked = d.kind === 'stacked_bar' || d.stack;
  const labels = [...new Set(rows.map(c => c.label))];
  if (labels.length > 32) return;
  // Office uses a rectangular worksheet. Never insert a zero for a missing
  // observation, combine duplicates, or split a stack into unrelated series.
  const groups = new Map<string, { values: Map<string, number>; tone?: Tone }>();
  for (const c of rows) {
    if (!c.label?.trim() || !Number.isFinite(c.value) || (named && !c.series?.trim())) return;
    const name = c.series || title;
    const color = tone(c.semantic);
    if (c.semantic && !color) return;
    const group = groups.get(name) ?? { values: new Map<string, number>(), tone: color };
    if (group.tone !== color || group.values.has(c.label)) return;
    group.values.set(c.label, c.value);
    groups.set(name, group);
  }
  if (groups.size > 8) return;
  const data: OfficeChart['data'] = [];
  for (const [name, group] of groups) {
    if (group.values.size !== labels.length) return;
    data.push({ name, labels: [...labels], values: labels.map(l => group.values.get(l)!), tone: group.tone });
  }
  if (stacked && labels.some((_, i) => !Number.isFinite(data.reduce((sum, s) => sum + Math.abs(s.values[i]), 0)))) return;
  return { kind: stacked ? 'stacked_bar' : 'bar', unit, horizontal: d.orientation === 'horizontal' ||
    (!d.orientation && d.palette === 'rank'), vertical: d.orientation === 'vertical', data };
}

function scatter(d: ChartBlockData, title: string, unit: string): OfficeChart | undefined {
  const points = d.points ?? [];
  if (!points.length || points.length > 1000 || d.time_x) return;
  const named = points.some(p => p.series);
  const groups = new Map<string, { x: number[]; y: number[] }>();
  for (const p of points) {
    // The report renderer treats large X coordinates as Unix milliseconds.
    // A true XY chart cannot faithfully encode dates, categories or bubbles.
    if (typeof p.x !== 'number' || !Number.isFinite(p.x) || p.x > 1e11 ||
        typeof p.y !== 'number' || !Number.isFinite(p.y) || p.label || p.value != null || (named && !p.series?.trim())) return;
    const name = p.series || title;
    const group = groups.get(name) ?? { x: [] as number[], y: [] as number[] };
    group.x.push(p.x);
    group.y.push(p.y);
    groups.set(name, group);
  }
  if (groups.size > 8) return;
  const xValues = groups.values().next().value!.x;
  const data: OfficeChart['data'] = [];
  for (const [name, { x, y }] of groups) {
    // PptxGenJS has a single shared numeric X column for all Y series.
    if (x.length !== xValues.length || x.some((n, i) => n !== xValues[i])) return;
    data.push({ name, labels: x.map(String), values: y });
  }
  return { kind: 'scatter', unit, xValues, data };
}

// Only project plots whose original measurements and visual meaning can be
// represented in a native chart. Keep the static renderer for all others.
export function editableChart(block: ResolvedBlock, zone: string, lookup?: Lookup): OfficeChart | undefined {
  if (block.type !== 'chart' || !block.data || block.state === 'missing' || block.state === 'hidden') return;
  const d = block.data as ChartBlockData;
  const kind = d.kind ?? 'line';
  // The visible top N in a frozen BarList is a complete set of plotted bars.
  // Keep those rows editable, with the original truncation flag and source line.
  if (block.truncated && !(kind === 'bar' && d.orientation === 'horizontal' && !d.stack &&
    block.refs?.length === 1 && block.refs[0].startsWith('display:'))) return;
  const bar = kind === 'bar' || kind === 'stacked_bar';
  if ((!bar && d.stack) || d.axis_units || d.annotations?.length || d.highlight || d.threshold ||
      d.thresholds?.length || d.coverage?.partial || d.scale || d.palette === 'signals') return;
  const categories = d.categories ?? [];
  const series = d.series ?? [];
  const slices = d.slices ?? [];
  if ([categories, series, slices, d.points].filter(items => items?.length).length !== 1) return;
  const units = new Set([...categories, ...series, ...slices].map(s => s.unit || d.unit || ''));
  const unit = units.values().next().value ?? d.unit ?? '';
  if (units.size > 1 || unit === 'ratio' || unit === 'fraction') return;
  const title = block.title || block.key;
  if (bar) return bars(d, title, unit);
  if (kind === 'scatter') return scatter(d, title, unit);
  if (kind === 'pie' || kind === 'donut') {
    if (!slices.length || slices.length > 8 ||
        slices.some(s => !Number.isFinite(s.value) || s.value < 0 || (!s.label?.trim() && !tone(s.key)))) return;
    const total = slices.reduce((sum, s) => sum + s.value, 0);
    if (!(total > 0) || !Number.isFinite(total)) return;
    const labels = slices.map(s => chartSliceLabel(lookup, s.key, s.label || s.key));
    // Only counts of the displayed slices are additive. Never imply
    // a population total for a partial window, a rate or a duration.
    const counts = block.state === 'ok' && ['count', 'requests', '次', '条', '个'].includes(unit) &&
      slices.every(s => Number.isSafeInteger(s.value)) && Number.isSafeInteger(total);
    return { kind, unit, sliceTones: slices.map(s => tone(s.key)),
      totalLabel: counts ? lookup?.('deck.plottedTotal') : undefined,
      data: [{ name: title, labels, values: slices.map(s => s.value) }] };
  }
  if ((kind !== 'line' && kind !== 'area') || d.time_x === false || !series.length || series.length > 8) return;
  const points = series[0].points;
  if (!points || points.length < 2 || points.length > 1000) return;
  // Native Office lines connect every worksheet row. Never bridge a source
  // gap or turn two legacy observations into a continuous interval.
  const sampling = chartSampling(d);
  if (sampling.notice === 'gaps' || sampling.series.some(s => s.breakAfter.size)) return;
  const step = points[1][0] - points[0][0];
  if (step < 1000 || !points.every(([at], i) => at === points[0][0] + step * i)) return;
  const labels = points.map(([at]) => formatExportInstant(at, zone));
  if (labels.includes('') || new Set(labels).size !== labels.length) return;
  const data: OfficeChart['data'] = [];
  for (const s of series) {
    if (!s.label || s.axis || s.semantic || s.coverage?.partial || s.points?.length !== points.length) return;
    const values: number[] = [];
    for (const [i, [at, value]] of s.points.entries()) {
      if (at !== points[i][0] || value == null || !Number.isFinite(value)) return;
      values.push(value);
    }
    data.push({ name: s.label, labels: [...labels], values });
  }
  return { kind, unit, data };
}
