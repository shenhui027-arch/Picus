import type { TFunction } from 'i18next';
import { formatMetricValue, formatRelativePercent, formatChangeAmount } from './format';
import type {
  BlockChange,
  ChartBlockData,
  ChartSeries,
  ComparisonBlockData,
  HeaderDiff,
  Interpolation,
  KvBlockData,
  RankingBlockData,
  ResolvedBlock,
  ResolvedField,
  ScorecardBlockData,
  StatsBlockData,
  TableBlockData,
  ValueRankingItem,
  VersionDiff,
} from './types';

export type MetricPolarity = 'lower_better' | 'higher_better' | 'neutral';
export type MetricDeltaKind = 'added' | 'removed' | 'changed';
export type MetricDeltaTone = 'ok' | 'bad' | 'warn' | 'info' | 'neutral';

export interface MetricDelta {
  key: string;
  label: string;
  beforeText: string;
  afterText: string;
  deltaText?: string;
  percentText?: string;
  direction: 'up' | 'down' | 'flat' | 'changed';
  kind: MetricDeltaKind;
  tone: MetricDeltaTone;
}

interface UnitScale {
  dimension: string;
  factor: number;
}

// Mirrors server/internal/pages/numbers.go unitScales so cross-unit version diffs convert cleanly.
const unitScales: Record<string, UnitScale> = {
  count: { dimension: 'count', factor: 1 },
  次: { dimension: 'count', factor: 1 },
  条: { dimension: 'count', factor: 1 },
  个: { dimension: 'count', factor: 1 },
  ratio: { dimension: 'ratio', factor: 1 },
  '%': { dimension: 'ratio', factor: 0.01 },
  pct: { dimension: 'ratio', factor: 0.01 },
  percent: { dimension: 'ratio', factor: 0.01 },
  ns: { dimension: 'time', factor: 1e-9 },
  'µs': { dimension: 'time', factor: 1e-6 },
  us: { dimension: 'time', factor: 1e-6 },
  ms: { dimension: 'time', factor: 0.001 },
  毫秒: { dimension: 'time', factor: 0.001 },
  s: { dimension: 'time', factor: 1 },
  秒: { dimension: 'time', factor: 1 },
  min: { dimension: 'time', factor: 60 },
  分钟: { dimension: 'time', factor: 60 },
  h: { dimension: 'time', factor: 3600 },
  小时: { dimension: 'time', factor: 3600 },
  d: { dimension: 'time', factor: 86400 },
  天: { dimension: 'time', factor: 86400 },
  B: { dimension: 'bytes', factor: 1 },
  bytes: { dimension: 'bytes', factor: 1 },
  字节: { dimension: 'bytes', factor: 1 },
  kB: { dimension: 'bytes', factor: 1000 },
  KB: { dimension: 'bytes', factor: 1000 },
  MB: { dimension: 'bytes', factor: 1e6 },
  GB: { dimension: 'bytes', factor: 1e9 },
  TB: { dimension: 'bytes', factor: 1e12 },
  KiB: { dimension: 'bytes', factor: 1024 },
  MiB: { dimension: 'bytes', factor: 1024 ** 2 },
  GiB: { dimension: 'bytes', factor: 1024 ** 3 },
  TiB: { dimension: 'bytes', factor: 1024 ** 4 },
  QPS: { dimension: 'rate', factor: 1 },
  qps: { dimension: 'rate', factor: 1 },
  rps: { dimension: 'rate', factor: 1 },
  '/s': { dimension: 'rate', factor: 1 },
  'req/s': { dimension: 'rate', factor: 1 },
  'B/s': { dimension: 'byterate', factor: 1 },
  'bytes/s': { dimension: 'byterate', factor: 1 },
  'KiB/s': { dimension: 'byterate', factor: 1024 },
  'MiB/s': { dimension: 'byterate', factor: 1024 ** 2 },
  'GiB/s': { dimension: 'byterate', factor: 1024 ** 3 },
};

function normalizePolarity(raw?: string): MetricPolarity {
  if (raw === 'lower_better' || raw === 'higher_better') return raw;
  return 'neutral';
}

function deltaToneForDirection(delta: number, polarity: MetricPolarity): MetricDeltaTone {
  if (polarity === 'lower_better') return delta < 0 ? 'ok' : 'bad';
  if (polarity === 'higher_better') return delta > 0 ? 'ok' : 'bad';
  return delta > 0 ? 'warn' : 'info';
}

function convertToTargetUnit(
  value: number,
  sourceUnit: string | undefined,
  targetUnit: string | undefined,
): { value: number; unit?: string; comparable: boolean } {
  const s = (sourceUnit ?? '').trim();
  const t = (targetUnit ?? '').trim();
  if (!s && !t) return { value, unit: undefined, comparable: true };
  if (s === t) return { value, unit: t || undefined, comparable: true };
  if (!s || !t) return { value, unit: t || s, comparable: false };
  const from = unitScales[s];
  const to = unitScales[t];
  if (from && to && from.dimension === to.dimension) {
    return { value: value * (from.factor / to.factor), unit: t, comparable: true };
  }
  return { value, unit: t, comparable: false };
}

type MetricField = Pick<ResolvedField, 'value' | 'unit' | 'original_value' | 'original_unit'> & { state?: string };

// Export projections and older snapshots may only carry the displayed pair.
function numericFromField(field: MetricField | undefined, fallbackUnit?: string): { value: number | null; unit?: string } {
  if (!field || field.state === 'missing' || field.value == null) return { value: null };
  if (field.original_unit && typeof field.original_value === 'number' && Number.isFinite(field.original_value)) {
    return { value: field.original_value, unit: field.original_unit };
  }
  const value = typeof field.value === 'number' && Number.isFinite(field.value) ? field.value : null;
  return { value, unit: field.unit || fallbackUnit };
}

function compareNumericValues(
  beforeVal: number | null,
  beforeUnit: string | undefined,
  afterVal: number | null,
  afterUnit: string | undefined,
  polarity: MetricPolarity = 'neutral',
): Omit<MetricDelta, 'key' | 'label'> | null {
  if (beforeVal === null && afterVal === null) return null;
  const beforeText = beforeVal === null ? '—' : formatMetricValue(beforeVal, beforeUnit);
  const afterText = afterVal === null ? '—' : formatMetricValue(afterVal, afterUnit);

  if (beforeVal === null) {
    return {
      beforeText,
      afterText,
      deltaText: `+${afterText}`,
      direction: 'up',
      kind: 'added',
      tone: 'ok',
    };
  }

  if (afterVal === null) {
    return {
      beforeText,
      afterText,
      deltaText: `\u2212${beforeText}`,
      direction: 'down',
      kind: 'removed',
      tone: 'bad',
    };
  }

  const targetUnit = afterUnit?.trim() || undefined;
  const conv = convertToTargetUnit(beforeVal, beforeUnit, targetUnit);
  const delta = afterVal - conv.value;
  if (!conv.comparable || !Number.isFinite(delta)) {
    return {
      beforeText,
      afterText,
      direction: 'changed',
      kind: 'changed',
      tone: 'warn',
    };
  }

  const eps = Math.max(Math.abs(conv.value), Math.abs(afterVal), 1) * 1e-9;
  if (Math.abs(delta) <= eps) {
    return null;
  }

  const deltaText = formatChangeAmount(delta, targetUnit);

  const percentText =
    Math.abs(conv.value) > eps ? formatRelativePercent(delta / Math.abs(conv.value)) : undefined;

  return {
    beforeText,
    afterText,
    deltaText,
    percentText,
    direction: delta > 0 ? 'up' : delta < 0 ? 'down' : 'flat',
    kind: 'changed',
    tone: deltaToneForDirection(delta, polarity),
  };
}

function compareFields(
  key: string,
  label: string,
  before: ResolvedField | undefined,
  after: ResolvedField | undefined,
  fallbackPolarity: MetricPolarity = 'neutral',
): MetricDelta | null {
  const b = numericFromField(before);
  const a = numericFromField(after);
  const polarity = normalizePolarity(after?.polarity ?? before?.polarity ?? fallbackPolarity);
  const diff = compareNumericValues(b.value, b.unit, a.value, a.unit, polarity);
  if (!diff) return null;
  return { key, label, ...diff };
}

type ResolveLabelFn = (key?: string, fallback?: string, params?: Record<string, unknown>) => string;

export function extractHeaderMetricDeltas(
  header: HeaderDiff,
  resolveLabel: ResolveLabelFn,
): MetricDelta[] {
  const beforeBadges = header.before.badges ?? [];
  const afterBadges = header.after.badges ?? [];
  if (beforeBadges.length === 0 && afterBadges.length === 0) return [];

  const keyOf = (b: ResolvedField, idx: number) => b.label_key || b.label || `${b.pick}-${idx}`;
  const beforeMap = new Map(beforeBadges.map((b, idx) => [keyOf(b, idx), b]));
  const afterMap = new Map(afterBadges.map((b, idx) => [keyOf(b, idx), b]));
  const keys = [...new Set([...beforeMap.keys(), ...afterMap.keys()])];

  const deltas: MetricDelta[] = [];
  for (const key of keys) {
    const b = beforeMap.get(key);
    const a = afterMap.get(key);
    const label = resolveLabel(a?.label_key ?? b?.label_key, a?.label ?? b?.label) || a?.pick || b?.pick || key;
    const d = compareFields(key, label, b, a);
    if (d) deltas.push(d);
  }
  return deltas.slice(0, 8);
}

function seriesUnit(series: ChartSeries, chart: ChartBlockData) {
  return series.unit || chart.axis_units?.[series.axis ?? 0] || chart.unit;
}

function seriesByLabel(chart: ChartBlockData) {
  return new Map((chart.series ?? []).map((series, index) => {
    const label = series.label || String(index);
    // Older dual-axis charts append the current display unit to the label.
    const suffix = chart.axis_units && ' (' + seriesUnit(series, chart) + ')';
    const name = suffix && label.endsWith(suffix) ? label.slice(0, -suffix.length) : label;
    return [`${series.axis ?? 0}:${name}`, series] as const;
  }));
}

function latestSeriesPoint(series: ChartSeries | undefined, chart: ChartBlockData) {
  if (!series?.points) return { value: null };
  for (let i = series.points.length - 1; i >= 0; i -= 1) {
    const point = series.points[i];
    if (!Number.isFinite(point?.[1])) continue;
    const raw = series.original_points?.[i];
    return numericFromField({
      value: point[1], unit: seriesUnit(series, chart),
      original_value: raw?.[0] === point[0] ? raw[1] : undefined, original_unit: series.original_unit,
    });
  }
  return { value: null };
}

function extractInterpolationDeltas(
  before: ResolvedBlock,
  after: ResolvedBlock,
  t: TFunction<'reports'>,
): MetricDelta[] {
  const bList = before.interpolations ?? [];
  const aList = after.interpolations ?? [];
  if (bList.length === 0 && aList.length === 0) return [];

  const keyOf = (item: Interpolation, idx: number) => item.at || `${item.ref}:${item.pick}:${idx}`;
  const bMap = new Map(bList.map((item, idx) => [keyOf(item, idx), item]));
  const aMap = new Map(aList.map((item, idx) => [keyOf(item, idx), item]));
  const deltas: MetricDelta[] = [];

  for (const key of new Set([...bMap.keys(), ...aMap.keys()])) {
    const b = bMap.get(key);
    const a = aMap.get(key);
    const diff = compareNumericValues(
      b ? b.value : null,
      b?.unit,
      a ? a.value : null,
      a?.unit,
    );
    if (!diff) continue;
    const pick = a?.pick || b?.pick || '';
    const label = t(`pages.metrics.${pick.replace('series.', '')}`, { defaultValue: pick || key });
    deltas.push({ key, label, ...diff });
  }
  return deltas;
}

export function extractBlockMetricDeltas(
  before: ResolvedBlock,
  after: ResolvedBlock,
  resolveLabel: ResolveLabelFn,
  t: TFunction<'reports'>,
): MetricDelta[] {
  const deltas: MetricDelta[] = [];

  if (before.type === 'stats' && after.type === 'stats') {
    const bItems = ((before.data ?? {}) as StatsBlockData).items ?? [];
    const aItems = ((after.data ?? {}) as StatsBlockData).items ?? [];
    const keyOf = (f: ResolvedField, idx: number) => {
      if (f.label_key && f.label_params && f.label) return `${f.label_key}:${f.label}`;
      return f.label_key || f.label || `${f.pick}-${idx}`;
    };
    const bMap = new Map(bItems.map((f, idx) => [keyOf(f, idx), f]));
    const aMap = new Map(aItems.map((f, idx) => [keyOf(f, idx), f]));
    for (const key of new Set([...bMap.keys(), ...aMap.keys()])) {
      const b = bMap.get(key);
      const a = aMap.get(key);
      const label = resolveLabel(
        a?.label_key ?? b?.label_key,
        a?.label ?? b?.label,
        a?.label_params ?? b?.label_params,
      ) || a?.pick || b?.pick || key;
      const d = compareFields(key, label, b, a);
      if (d) deltas.push(d);
    }
  } else if (before.type === 'scorecard' && after.type === 'scorecard') {
    const bData = (before.data ?? {}) as ScorecardBlockData;
    const aData = (after.data ?? {}) as ScorecardBlockData;
    const totalDiff = compareNumericValues(
      typeof bData.score === 'number' ? bData.score : null,
      'count',
      typeof aData.score === 'number' ? aData.score : null,
      'count',
      'higher_better',
    );
    if (totalDiff) {
      deltas.push({ key: 'score', label: t('blocks.defaultTitle.scorecard'), ...totalDiff });
    }
    const bDims = new Map((bData.dimensions ?? []).map(d => [d.key, d]));
    const aDims = new Map((aData.dimensions ?? []).map(d => [d.key, d]));
    for (const key of new Set([...bDims.keys(), ...aDims.keys()])) {
      const b = bDims.get(key);
      const a = aDims.get(key);
      const diff = compareNumericValues(
        typeof b?.score === 'number' ? b.score : null,
        '%',
        typeof a?.score === 'number' ? a.score : null,
        '%',
        'higher_better',
      );
      if (diff) {
        deltas.push({
          key: `dim-${key}`,
          label: t(`scorecard.dimensions.${key}`, { defaultValue: key }),
          ...diff,
        });
      }
    }
  } else if (before.type === 'comparison' && after.type === 'comparison') {
    const bItems = ((before.data ?? {}) as ComparisonBlockData).items ?? [];
    const aItems = ((after.data ?? {}) as ComparisonBlockData).items ?? [];
    const keyOf = (item: NonNullable<ComparisonBlockData['items']>[number], idx: number) =>
      item.label_key || item.label || String(idx);
    const bMap = new Map(bItems.map((item, idx) => [keyOf(item, idx), item]));
    const aMap = new Map(aItems.map((item, idx) => [keyOf(item, idx), item]));
    for (const key of new Set([...bMap.keys(), ...aMap.keys()])) {
      const b = bMap.get(key);
      const a = aMap.get(key);
      const label = resolveLabel(a?.label_key ?? b?.label_key, a?.label ?? b?.label) || key;
      const d = compareFields(key, label, b?.after, a?.after, normalizePolarity(a?.direction ?? b?.direction));
      if (d) deltas.push(d);
    }
  } else if (before.type === 'kv' && after.type === 'kv') {
    const bPairs = ((before.data ?? {}) as KvBlockData).pairs ?? [];
    const aPairs = ((after.data ?? {}) as KvBlockData).pairs ?? [];
    const keyOf = (p: NonNullable<KvBlockData['pairs']>[number], idx: number) =>
      p.label_key || p.key || String(idx);
    const bMap = new Map(bPairs.map((p, idx) => [keyOf(p, idx), p]));
    const aMap = new Map(aPairs.map((p, idx) => [keyOf(p, idx), p]));
    for (const key of new Set([...bMap.keys(), ...aMap.keys()])) {
      const b = bMap.get(key);
      const a = aMap.get(key);
      const label = resolveLabel(a?.label_key ?? b?.label_key, a?.key ?? b?.key) || key;
      const d = compareFields(key, label, b?.field, a?.field);
      if (d) deltas.push(d);
    }
  } else if (before.type === 'ranking' && after.type === 'ranking') {
    const bItems = (((before.data ?? {}) as RankingBlockData).items ?? []).filter(
      (item): item is ValueRankingItem => 'value' in item && typeof item.value === 'number',
    );
    const aItems = (((after.data ?? {}) as RankingBlockData).items ?? []).filter(
      (item): item is ValueRankingItem => 'value' in item && typeof item.value === 'number',
    );
    const bMap = new Map(bItems.map(item => [item.id || item.label, item]));
    const aMap = new Map(aItems.map(item => [item.id || item.label, item]));
    for (const key of new Set([...bMap.keys(), ...aMap.keys()])) {
      const b = bMap.get(key);
      const a = aMap.get(key);
      const diff = compareNumericValues(
        b ? b.value : null,
        b?.unit,
        a ? a.value : null,
        a?.unit,
      );
      if (diff) deltas.push({ key, label: a?.label || b?.label || key, ...diff });
    }
  } else if (
    (before.type === 'chart' || before.type === 'sparkline') &&
    (after.type === 'chart' || after.type === 'sparkline')
  ) {
    const bData = (before.data ?? {}) as ChartBlockData;
    const aData = (after.data ?? {}) as ChartBlockData;
    if (bData.field || aData.field) {
      const d = compareFields('field', t('chart.table.current'), bData.field, aData.field);
      if (d) deltas.push(d);
    }
    if ((bData.categories?.length ?? 0) > 0 || (aData.categories?.length ?? 0) > 0) {
      const keyOf = (c: NonNullable<ChartBlockData['categories']>[number]) =>
        `${c.key || c.label}::${c.series || ''}`;
      const bMap = new Map((bData.categories ?? []).map(c => [keyOf(c), c]));
      const aMap = new Map((aData.categories ?? []).map(c => [keyOf(c), c]));
      for (const key of new Set([...bMap.keys(), ...aMap.keys()])) {
        const b = bMap.get(key);
        const a = aMap.get(key);
        const left = numericFromField(b, bData.unit);
        const right = numericFromField(a, aData.unit);
        const diff = compareNumericValues(left.value, left.unit, right.value, right.unit);
        if (diff) {
          const label = a?.series ? `${a.label} (${a.series})` : a?.label || b?.label || key;
          deltas.push({ key, label, ...diff });
        }
      }
    }
    if ((bData.slices?.length ?? 0) > 0 || (aData.slices?.length ?? 0) > 0) {
      const keyOf = (s: NonNullable<ChartBlockData['slices']>[number], idx: number) =>
        s.key || s.label || String(idx);
      const bMap = new Map((bData.slices ?? []).map((s, idx) => [keyOf(s, idx), s]));
      const aMap = new Map((aData.slices ?? []).map((s, idx) => [keyOf(s, idx), s]));
      for (const key of new Set([...bMap.keys(), ...aMap.keys()])) {
        const b = bMap.get(key);
        const a = aMap.get(key);
        const left = numericFromField(b, bData.unit);
        const right = numericFromField(a, aData.unit);
        const diff = compareNumericValues(left.value, left.unit, right.value, right.unit);
        if (diff) {
          const sliceKey = a?.key || b?.key;
          const label = sliceKey
            ? t(`table.values.${sliceKey}`, { defaultValue: a?.label || b?.label || sliceKey })
            : a?.label || b?.label || key;
          deltas.push({ key, label, ...diff });
        }
      }
    }
    if ((bData.series?.length ?? 0) > 0 || (aData.series?.length ?? 0) > 0) {
      const bMap = seriesByLabel(bData);
      const aMap = seriesByLabel(aData);
      for (const key of new Set([...bMap.keys(), ...aMap.keys()])) {
        const b = bMap.get(key);
        const a = aMap.get(key);
        const left = latestSeriesPoint(b, bData);
        const right = latestSeriesPoint(a, aData);
        const diff = compareNumericValues(
          left.value, left.unit, right.value, right.unit,
          normalizePolarity(a?.polarity ?? b?.polarity),
        );
        if (diff) deltas.push({ key: `series-${key}`, label: a?.label || b?.label || key, ...diff });
      }
    }
  } else if (before.type === 'table' && after.type === 'table') {
    const bTable = (before.data ?? {}) as TableBlockData;
    const aTable = (after.data ?? {}) as TableBlockData;
    const cols = aTable.columns ?? bTable.columns ?? [];
    const bRows = bTable.rows ?? [];
    const aRows = aTable.rows ?? [];
    const idCol = cols.find(c =>
      ['device_name', 'host', 'service', 'name', 'label', 'object', 'id', 'mount', 'check_id'].includes(c.key),
    ) ?? cols[0];
    if (idCol) {
      const bByRow = new Map(bRows.map((r, idx) => [String(r[idCol.key] ?? idx), r]));
      const aByRow = new Map(aRows.map((r, idx) => [String(r[idCol.key] ?? idx), r]));
      const numericCols = cols.filter(
        c =>
          c.key !== idCol.key &&
          (bRows.some(r => typeof r[c.key] === 'number') || aRows.some(r => typeof r[c.key] === 'number')),
      );
      for (const rowKey of new Set([...bByRow.keys(), ...aByRow.keys()])) {
        const br = bByRow.get(rowKey);
        const ar = aByRow.get(rowKey);
        for (const col of numericCols) {
          const bv = br && typeof br[col.key] === 'number' ? (br[col.key] as number) : null;
          const av = ar && typeof ar[col.key] === 'number' ? (ar[col.key] as number) : null;
          const unit = col.key === 'error_rate' ? ((av ?? bv ?? 0) > 1 ? '%' : 'ratio') : col.key === 'p99_seconds' ? 's' : undefined;
          const polarity: MetricPolarity =
            col.key === 'error_rate' || col.key === 'p99_seconds' ? 'lower_better' : 'neutral';
          const diff = compareNumericValues(bv, unit, av, unit, polarity);
          if (diff) {
            const colTitle = col.label || t(`table.columns.${col.key}`, { defaultValue: col.key });
            deltas.push({
              key: `${rowKey}::${col.key}`,
              label: `${rowKey} · ${colTitle}`,
              ...diff,
            });
          }
        }
      }
    }
  }

  if (deltas.length === 0) {
    return extractInterpolationDeltas(before, after, t).slice(0, 12);
  }
  return deltas.slice(0, 12);
}

export function isMovedOnlyChange(change: BlockChange): boolean {
  return change.changes.length === 1 && change.changes[0] === 'moved';
}

export function isEmptyDiff(diff: VersionDiff | undefined): boolean {
  return Boolean(diff && !diff.header && diff.blocks.length === 0);
}

/** Returns blocks from the target snapshot that have no entry in diffBlocks, preserving order. */
export function collectUnchangedBlocks(
  diffBlocks: BlockChange[],
  targetBlocks: ResolvedBlock[] | undefined,
): ResolvedBlock[] {
  if (!targetBlocks || targetBlocks.length === 0) return [];
  const changedKeys = new Set(diffBlocks.map(b => b.key));
  return targetBlocks.filter(b => !changedKeys.has(b.key));
}
