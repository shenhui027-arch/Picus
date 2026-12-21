import type { ChartBlockData, ResolvedBlock, VersionExport } from './types';
import { formatAbsDateTime } from './format';

export type OfficeChart = {
  kind: 'line' | 'bar';
  unit: string;
  horizontal?: boolean;
  data: { name: string; labels: string[]; values: number[] }[];
};

// Never convert a time gap into zero, space uneven samples equally, discard
// thresholds, or silently turn ratio data into percentage points.
export function editableChart(block: ResolvedBlock, zone: string): OfficeChart | undefined {
  if (block.type !== 'chart' || !block.data || block.truncated || block.state === 'missing') return;
  const d = block.data as ChartBlockData;
  if (d.stack || d.axis_units || d.annotations?.length || d.highlight || d.threshold ||
      d.thresholds?.length || d.coverage?.partial || d.scale || d.palette === 'signals') return;
  const categories = d.categories ?? [];
  const series = d.series ?? [];
  const units = new Set([...categories, ...series].map(s => s.unit || d.unit || ''));
  const unit = units.values().next().value ?? '';
  if (units.size !== 1 || unit === 'ratio' || unit === 'fraction') return;
  if (d.kind === 'bar' && !series.length && categories.length && categories.length <= 32 &&
      categories.every(c => c.label && !c.series && !c.semantic && Number.isFinite(c.value))) {
    return { kind: 'bar', horizontal: d.orientation === 'horizontal', unit, data: [{
      name: block.title || block.key, labels: categories.map(c => c.label), values: categories.map(c => c.value),
    }] };
  }
  if (d.kind !== 'line' || d.time_x === false || !series.length || series.length > 8 || categories.length) return;
  const points = series[0].points;
  if (!points || points.length < 2 || points.length > 1000) return;
  const step = points[1][0] - points[0][0];
  if (step < 1000 || !points.every(([at], i) => at === points[0][0] + step * i)) return;
  const labels = points.map(([at]) => formatAbsDateTime(at, zone));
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
  return { kind: 'line', unit, data };
}

// Deliberately contains no query arguments, raw results, or links.
export function blockQuality(b: ResolvedBlock) {
  return {
    key: b.key, refs: b.refs ?? [], state: b.state, truncated: !!b.truncated,
    partial: b.type === 'chart' && !!((b.data as ChartBlockData | undefined)?.coverage?.partial ||
      (b.data as ChartBlockData | undefined)?.series?.some(s => s.coverage?.partial)),
  };
}

export function exportPlan(data: VersionExport) {
  const blocks = data.snapshot.blocks.map(blockQuality);
  return {
    id: data.id, version: data.version, published: data.published_at, zone: data.timezone,
    blocks, affected: blocks.filter(b => b.state === 'missing' || b.truncated || b.partial),
  };
}

// Ignore the clock of export itself. A changed snapshot (including a newly
// hidden block) must never be combined with previously rendered slide DOM.
export function sameProjection(a: VersionExport, b: VersionExport) {
  return a.id === b.id && a.version === b.version && a.language === b.language &&
    a.timezone === b.timezone && a.status === b.status && a.template_key === b.template_key &&
    a.object === b.object && a.published_at === b.published_at &&
    JSON.stringify(a.snapshot) === JSON.stringify(b.snapshot);
}
