import { useId, useMemo, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatDateTime, formatPercent } from '../../../lib/format';
import { useTimezone } from '../../../lib/session';
import { Badge, Tooltip } from '../../../ui';
import { cx } from '../../../ui/cx';
import { formatMetricValue, formatPercentLiteral, splitMetricValue } from '../format';
import { usePageLabels } from '../labels';
import type {
  ActionListBlockData,
  BlockWidth,
  CalloutBlockData,
  ChartBlockData,
  ChartKind,
  ChecklistBlockData,
  ComparisonBlockData,
  CoverBlock,
  EvidenceBlockData,
  KvBlockData,
  LogExcerptBlockData,
  PageKind,
  PageSnapshot,
  PageTemplate,
  RankingBlockData,
  RcaCandidateItem,
  ResolvedBlock,
  ResolvedField,
  ScorecardBlockData,
  StatsBlockData,
  TableBlockData,
  TemplateBlock,
  TextBlockData,
  TimelineBlockData,
  TopologyBlockData,
  ValueRankingItem,
  WaterfallBlockData,
} from '../types';
import { inferStepMs, insertGapNulls, resolveLineSeriesVisuals, type ChartBlockDataExt } from './chart/buildOption';
import { PreviewChartSvg } from './chart/PreviewChartSvg';
import { reportSvgTheme } from './chart/reportChartTheme';
import { topologyShape } from './dashLayout';
import { buildPhaseTimeline, hasPhaseTimeline, type PostmortemPhase } from './phaseModel';

type AnyBlock = ResolvedBlock | CoverBlock;

export function cleanCoverSummary(raw: string): string {
  return raw
    .replace(/\{\{[^}]+\}\}/g, '')
    .replace(/\{[a-zA-Z0-9_.-]+\}/g, '')
    .replace(/\s+/g, ' ')
    .trim();
}

const svgTheme = reportSvgTheme();
const { categorical: CAT_COLORS, sequential: SEQ_COLORS } = svgTheme.colors;

/** Slices that are states (inspection/remediation results) keep their state colour; the rest take chart colours. */
const SLICE_STATE_COLOR: Record<string, string | undefined> = {
  pass: 'var(--color-ok)',
  passed: 'var(--color-ok)',
  fixed: 'var(--color-ok)',
  warn: 'var(--color-warn)',
  fail: 'var(--color-bad)',
  failed: 'var(--color-bad)',
  open: 'var(--color-bad)',
  nodata: 'var(--color-dim)',
  ignored: 'var(--color-dim)',
  accepted: 'var(--color-info)',
  high: 'var(--color-bad)',
  medium: 'var(--color-warn)',
  low: 'var(--color-info)',
};

const MOSAIC_PHASE_BG: Record<PostmortemPhase, string> = {
  onset: 'bg-warn',
  detect: 'bg-bad',
  diagnose: 'bg-accent-fg',
  mitigate: 'bg-info',
  recover: 'bg-ok',
  review: 'bg-fg/65',
};

const MOSAIC_WIDTH_COLS: Record<BlockWidth, number> = {
  full: 12,
  'two-thirds': 8,
  half: 6,
  'one-third': 4,
};

const MOSAIC_SPAN_CLASS: Record<number, string> = {
  12: 'col-span-12',
  8: 'col-span-8',
  6: 'col-span-6',
  4: 'col-span-4',
};

/** Which block gets the cover, best first. A block only qualifies when it has something to draw. */
const VISUAL_PRIORITY: ReadonlyArray<string> = [
  'chart',
  'sparkline',
  'topology',
  'comparison',
  'scorecard',
  'ranking',
  'stats',
  'timeline',
  'table',
  'checklist',
  'kv',
];

function isValueRankingItem(item: RcaCandidateItem | ValueRankingItem): item is ValueRankingItem {
  return 'value' in item && typeof item.value === 'number';
}

function hasNumber(field: ResolvedField): boolean {
  return field.value !== null && field.value !== undefined && field.value !== '' && field.state !== 'missing';
}

function resolveChartKind(block: AnyBlock, raw: ChartBlockData): ChartKind {
  const candidate = raw.kind ?? ('kind' in block ? block.kind : undefined);
  switch (candidate) {
    case 'line':
    case 'area':
    case 'bar':
    case 'stacked_bar':
    case 'pie':
    case 'donut':
    case 'heatmap':
    case 'gauge':
    case 'progress':
    case 'scatter':
    case 'sankey':
      return candidate;
  }
  if ((raw.categories?.length ?? 0) > 0) return 'bar';
  if ((raw.slices?.length ?? 0) > 0) return 'donut';
  if (raw.field) return 'gauge';
  if ((raw.links?.length ?? 0) > 0) return 'sankey';
  if ((raw.points?.length ?? 0) > 0) return 'heatmap';
  return 'line';
}

function seriesHasPoints(data: ChartBlockData): boolean {
  return (data.series ?? []).some(s => s.points.some(([, v]) => typeof v === 'number' && Number.isFinite(v)));
}

/**
 * How much a block can show on a cover: 0 nothing (never picked), 1 thin (one number, picked only
 * when nothing better exists), 2 a full visual.
 */
function coverWeight(block: AnyBlock): 0 | 1 | 2 {
  if (block.state === 'missing' || block.state === 'empty' || !block.data) return 0;
  const data = block.data;
  switch (block.type) {
    case 'chart': {
      const chart = data as ChartBlockData;
      const kind = resolveChartKind(block, chart);
      if (kind === 'line' || kind === 'area') return seriesHasPoints(chart) ? 2 : 0;
      if (kind === 'bar' || kind === 'stacked_bar') return (chart.categories?.length ?? 0) > 0 ? 2 : 0;
      if (kind === 'pie' || kind === 'donut') return (chart.slices ?? []).some(s => s.value > 0) ? 2 : 0;
      if (kind === 'gauge' || kind === 'progress') return chart.field && hasNumber(chart.field) ? 2 : 0;
      if (kind === 'sankey') return (chart.links?.length ?? 0) > 0 ? 2 : 0;
      return (chart.points?.length ?? 0) > 0 ? 2 : 0;
    }
    case 'sparkline':
      return seriesHasPoints(data as ChartBlockData) ? 2 : 0;
    case 'topology':
      return ((data as TopologyBlockData).nodes?.length ?? 0) > 0 ? 2 : 0;
    case 'comparison':
      return ((data as ComparisonBlockData).items?.length ?? 0) > 0 ? 2 : 0;
    case 'scorecard':
      return 2;
    case 'ranking':
      return ((data as RankingBlockData).items?.length ?? 0) > 0 ? 2 : 0;
    case 'stats': {
      const shown = ((data as StatsBlockData).items ?? []).filter(hasNumber).length;
      return shown >= 2 ? 2 : shown === 1 ? 1 : 0;
    }
    case 'timeline':
      return ((data as TimelineBlockData).events?.length ?? 0) > 0 ? 2 : 0;
    case 'table': {
      const tb = data as TableBlockData;
      return (tb.columns?.length ?? 0) > 0 && (tb.rows?.length ?? 0) > 0 ? 2 : 0;
    }
    case 'checklist':
      return ((data as ChecklistBlockData).items?.length ?? 0) > 0 ? 2 : 0;
    case 'kv':
      return ((data as KvBlockData).pairs?.length ?? 0) > 0 ? 2 : 0;
    default:
      return 0;
  }
}

export function pickCoverBlocks(snapshot?: PageSnapshot, cover?: CoverBlock[] | null) {
  const blocks: ReadonlyArray<AnyBlock> =
    snapshot?.blocks && snapshot.blocks.length > 0 ? snapshot.blocks : (cover ?? []);

  let conclusion = '';
  for (const blk of blocks) {
    if (blk.state === 'missing' || blk.state === 'empty' || !blk.data) continue;
    if (blk.type === 'callout') {
      const data = blk.data as CalloutBlockData | undefined;
      const cleaned = cleanCoverSummary(data?.points?.[0] ?? blk.title ?? '');
      if (cleaned) {
        conclusion = cleaned;
        break;
      }
    }
    if (blk.type === 'text') {
      const data = blk.data as TextBlockData | undefined;
      const cleaned = cleanCoverSummary(data?.body ?? blk.title ?? '');
      if (cleaned) {
        conclusion = cleaned;
        break;
      }
    }
  }

  let primaryVisual: AnyBlock | undefined;
  let thinVisual: AnyBlock | undefined;
  for (const targetType of VISUAL_PRIORITY) {
    for (const blk of blocks) {
      if (blk.type !== targetType) continue;
      const weight = coverWeight(blk);
      if (weight === 2) {
        primaryVisual = blk;
        break;
      }
      if (weight === 1 && !thinVisual) thinVisual = blk;
    }
    if (primaryVisual) break;
  }

  return { conclusion, primaryVisual: primaryVisual ?? thinVisual };
}

/* ---------- Template mini layout mosaic ---------- */

interface MosaicCell {
  tplBlock: TemplateBlock;
  block?: ResolvedBlock;
  span: number;
}

type MosaicPlan =
  | { mode: 'single'; tplBlock: TemplateBlock; block?: ResolvedBlock }
  | { mode: 'grid'; rows: { compact: boolean; cells: MosaicCell[] }[] };

function isStripBlock(tplBlock: TemplateBlock): boolean {
  return tplBlock.type === 'stats' || tplBlock.type === 'comparison';
}

function blockVisualSignature(tplBlock: TemplateBlock): string {
  if (tplBlock.type === 'chart') return `chart:${tplBlock.kind ?? 'line'}`;
  return tplBlock.type;
}

function pairSpans(a: TemplateBlock, b: TemplateBlock): [number, number] {
  const c1 = MOSAIC_WIDTH_COLS[a.width] ?? 12;
  const c2 = MOSAIC_WIDTH_COLS[b.width] ?? 12;
  if (c1 + c2 === 12) return [c1, c2];
  if (c1 < c2) return [4, 8];
  if (c1 > c2) return [8, 4];
  if (c1 === 12 && (a.type === 'timeline' || (a.type === 'chart' && (a.kind === 'stacked_bar' || a.kind === 'line')))) {
    return [8, 4];
  }
  return [6, 6];
}

function planMosaicLayout(template: PageTemplate, snapshot?: PageSnapshot): MosaicPlan {
  const blockMap = new Map((snapshot?.blocks ?? []).map(b => [b.key, b]));
  const tplBlocks = template.blocks ?? [];
  const tplMap = new Map(tplBlocks.map(b => [b.key, b]));

  if (template.category === 'chart' || (tplBlocks.length === 1 && tplBlocks[0].type === 'chart')) {
    const only = tplBlocks[0];
    return { mode: 'single', tplBlock: only, block: blockMap.get(only.key) };
  }

  const coverSet = new Set(template.cover ?? []);
  const seen = new Set<string>();
  const ordered: TemplateBlock[] = [];
  for (const key of template.cover ?? []) {
    const tb = tplMap.get(key);
    if (tb && !seen.has(tb.key)) {
      seen.add(tb.key);
      ordered.push(tb);
    }
  }
  for (const tb of tplBlocks) {
    if (!tb.fold && !seen.has(tb.key)) {
      seen.add(tb.key);
      ordered.push(tb);
    }
  }
  for (const tb of tplBlocks) {
    if (!seen.has(tb.key)) {
      seen.add(tb.key);
      ordered.push(tb);
    }
  }

  const nonCallout = ordered.filter(b => b.type !== 'callout');
  const candidates = nonCallout.length >= 2 ? nonCallout : ordered;

  // Prefer keeping a top KPI/comparison strip on row 1 when it sits in cover or early candidates.
  const stripIdx = candidates.findIndex(
    (b, idx) => isStripBlock(b) && (coverSet.has(b.key) || idx < 4),
  );
  if (stripIdx >= 0) {
    const strip = candidates[stripIdx];
    const rest = candidates.filter((_, idx) => idx !== stripIdx);
    const first = rest[0];
    const row1 = {
      compact: true,
      cells: [{ tplBlock: strip, block: blockMap.get(strip.key), span: 12 }],
    };
    if (!first) {
      return { mode: 'grid', rows: [row1] };
    }

    const firstSig = blockVisualSignature(first);
    const restOthers = rest.slice(1);
    const second =
      restOthers.find(b => coverSet.has(b.key) && blockVisualSignature(b) !== firstSig) ??
      restOthers.find(b => coverSet.has(b.key)) ??
      (first.width !== 'full' ? restOthers[0] : undefined);

    if (second) {
      const [s1, s2] = pairSpans(first, second);
      return {
        mode: 'grid',
        rows: [
          row1,
          {
            compact: false,
            cells: [
              { tplBlock: first, block: blockMap.get(first.key), span: s1 },
              { tplBlock: second, block: blockMap.get(second.key), span: s2 },
            ],
          },
        ],
      };
    }

    return {
      mode: 'grid',
      rows: [row1, { compact: false, cells: [{ tplBlock: first, block: blockMap.get(first.key), span: 12 }] }],
    };
  }

  // Multi-chart / non-strip templates: pack up to 2 rows of 1-2 cells from real widths.
  const rows: { compact: boolean; cells: MosaicCell[] }[] = [];
  let cursor = 0;
  while (cursor < candidates.length && rows.length < 2) {
    const first = candidates[cursor];
    const second = candidates[cursor + 1];
    if (second && (first.width !== 'full' || coverSet.has(second.key))) {
      const [s1, s2] = pairSpans(first, second);
      rows.push({
        compact: false,
        cells: [
          { tplBlock: first, block: blockMap.get(first.key), span: s1 },
          { tplBlock: second, block: blockMap.get(second.key), span: s2 },
        ],
      });
      cursor += 2;
    } else {
      rows.push({
        compact: false,
        cells: [{ tplBlock: first, block: blockMap.get(first.key), span: 12 }],
      });
      cursor += 1;
    }
  }

  return { mode: 'grid', rows };
}

function semanticBarColor(semantic?: string, fallback: string = CAT_COLORS[0]): string {
  if (semantic === 'error' || semantic === 'bad' || semantic === 'critical') return 'var(--color-bad)';
  if (semantic === 'warn' || semantic === 'warning') return 'var(--color-warn)';
  if (semantic === 'ok' || semantic === 'healthy') return 'var(--color-ok)';
  if (semantic === 'adopted') return 'var(--color-accent-fg)';
  if (semantic === 'excluded' || semantic === 'neutral') return 'var(--color-dim)';
  return fallback;
}

function MosaicMissingWireframe({ tplBlock }: { tplBlock: TemplateBlock }) {
  const kind = tplBlock.type === 'chart' ? (tplBlock.kind ?? 'line') : tplBlock.type;
  if (kind === 'stats' || kind === 'comparison') {
    return (
      <div className="grid h-full grid-cols-3 items-center gap-2">
        {[0, 1, 2].map(idx => (
          <div key={idx} className="flex flex-col gap-1">
            <span className="h-2.5 w-8 rounded-sm border border-dashed border-line-strong/70" />
            <span className="h-1.5 w-11 rounded-sm bg-line/70" />
          </div>
        ))}
      </div>
    );
  }
  if (kind === 'donut' || kind === 'pie' || kind === 'gauge' || kind === 'progress' || kind === 'scorecard') {
    return (
      <div className="flex h-full items-center justify-center gap-2.5">
        <span className="size-8 shrink-0 rounded-full border-2 border-dashed border-line-strong/80" />
        <div className="flex flex-1 flex-col gap-1.5">
          <span className="h-1.5 w-4/5 rounded-full bg-line/80" />
          <span className="h-1.5 w-3/5 rounded-full bg-line/60" />
        </div>
      </div>
    );
  }
  if (kind === 'heatmap') {
    return (
      <div className="grid h-full grid-cols-6 grid-rows-3 gap-1">
        {Array.from({ length: 18 }).map((_, idx) => (
          <span key={idx} className="rounded-[2px] border border-dashed border-line/80 bg-panel/40" />
        ))}
      </div>
    );
  }
  if (kind === 'topology') {
    return (
      <div className="flex h-full items-center justify-center gap-2">
        {[0, 1, 2].map(idx => (
          <div key={idx} className="flex items-center gap-2">
            <span className="size-3 rounded-full border border-dashed border-line-strong" />
            {idx < 2 && <span className="h-px w-4 border-t border-dashed border-line-strong" />}
          </div>
        ))}
      </div>
    );
  }
  if (kind === 'timeline') {
    return (
      <div className="flex h-full flex-col justify-center gap-1.5">
        <div className="grid grid-cols-6 gap-1">
          {Array.from({ length: 6 }).map((_, idx) => (
            <span key={idx} className="h-1.5 rounded-full border border-dashed border-line-strong/80" />
          ))}
        </div>
        <span className="h-1.5 w-3/4 rounded-full bg-line/60" />
      </div>
    );
  }
  if (kind === 'line' || kind === 'area' || kind === 'sparkline') {
    return (
      <svg viewBox="0 0 120 40" preserveAspectRatio="none" className="block h-full w-full" aria-hidden="true">
        <path
          d="M4 28 L34 24 L62 18 L92 22 L116 14"
          fill="none"
          stroke="var(--color-line-strong)"
          strokeWidth="1.5"
          strokeDasharray="3 3"
          vectorEffect="non-scaling-stroke"
        />
      </svg>
    );
  }
  return (
    <div className="flex h-full flex-col justify-center gap-1.5">
      <span className="h-1.5 w-11/12 rounded-full border border-dashed border-line-strong/70" />
      <span className="h-1.5 w-8/12 rounded-full border border-dashed border-line-strong/60" />
      <span className="h-1.5 w-6/12 rounded-full border border-dashed border-line-strong/50" />
    </div>
  );
}

function MosaicStats({ data }: { data: StatsBlockData }) {
  const { resolveLabel } = usePageLabels();
  const items = (data.items ?? []).filter(hasNumber).slice(0, 4);
  if (items.length === 0) return null;
  return (
    <div className="grid h-full auto-cols-fr grid-flow-col items-center gap-2">
      {items.map((item, idx) => {
        const split = splitMetricValue(item.value, item.unit);
        // Stock risk guard: lower_better with positive value never turns the headline figure green.
        const stockRisk =
          item.polarity === 'lower_better' &&
          typeof item.value === 'number' &&
          item.value > 0 &&
          item.compare?.tone === 'ok';
        const dotColor =
          item.compare?.tone === 'bad'
            ? 'bg-bad'
            : !stockRisk && item.compare?.tone === 'ok'
              ? 'bg-ok'
              : 'bg-accent-fg/75';
        const valClass =
          item.compare?.tone === 'bad'
            ? 'text-bad'
            : !stockRisk && item.compare?.tone === 'ok'
              ? 'text-ok'
              : 'text-fg';
        const label = resolveLabel(item.label_key, item.label, item.label_params) || item.pick;
        return (
          <div key={idx} className="min-w-0">
            <div className={cx('flex items-baseline gap-0.5 truncate tabular-nums lining-nums leading-none', valClass)}>
              <span className="text-[12px] font-semibold tracking-tight">{split.num}</span>
              {split.unit && <span className="text-[9px] font-normal text-dim">{split.unit}</span>}
            </div>
            <div className="mt-1 flex items-center gap-1 text-[9px] leading-none text-dim">
              <span aria-hidden className={cx('size-1 shrink-0 rounded-full', dotColor)} />
              <span className="truncate">{label}</span>
            </div>
          </div>
        );
      })}
    </div>
  );
}

function MosaicComparison({ data }: { data: ComparisonBlockData }) {
  const { t } = useTranslation('reports');
  const items = (data.items ?? []).slice(0, 3);
  if (items.length === 0) return null;
  const fmt = (f?: ResolvedField) =>
    typeof f?.value === 'number' ? formatMetricValue(f.value, f.unit) : formatPercentLiteral(String(f?.value ?? '—'));
  return (
    <div className="grid h-full auto-cols-fr grid-flow-col items-center gap-2">
      {items.map((pair, idx) => {
        const label = pair.label_key ? t(pair.label_key, { defaultValue: pair.label ?? '' }) : (pair.label ?? '');
        const afterTone = pair.tone === 'ok' ? 'text-ok' : pair.tone === 'bad' ? 'text-bad' : 'text-fg';
        return (
          <div key={idx} className="min-w-0">
            <div className="flex items-baseline gap-1 truncate text-[10px] leading-none tabular-nums lining-nums">
              <span className="text-dim">{fmt(pair.before)}</span>
              <span aria-hidden className="text-dim">→</span>
              <span className={cx('font-semibold', afterTone)}>{fmt(pair.after)}</span>
            </div>
            <div className="mt-1 truncate text-[9px] leading-none text-dim">{label}</div>
          </div>
        );
      })}
    </div>
  );
}

function MosaicLine({
  data,
  showLegend,
}: {
  data: ChartBlockDataExt;
  showLegend?: boolean;
}) {
  const gradId = useId();
  const visuals = useMemo(() => resolveLineSeriesVisuals(data, svgTheme), [data]);
  const series = (data.series ?? []).slice(0, 3);
  const stamps = series.flatMap(s => s.points.map(([ts]) => ts)).filter(Number.isFinite);
  if (series.length === 0 || stamps.length === 0) return null;

  const minT = Math.min(...stamps);
  const spanT = Math.max(1, Math.max(...stamps) - minT);
  const thresholdVal =
    data.threshold && data.threshold.state === 'ok' && typeof data.threshold.value === 'number'
      ? data.threshold.value
      : null;

  const rangeByUnit = new Map<string, [number, number]>();
  series.forEach((s, idx) => {
    const unit = visuals[idx]?.unit ?? '';
    for (const [, v] of s.points) {
      if (typeof v !== 'number' || !Number.isFinite(v)) continue;
      const cur = rangeByUnit.get(unit);
      rangeByUnit.set(unit, cur ? [Math.min(cur[0], v), Math.max(cur[1], v)] : [v, v]);
    }
    if (idx === 0 && thresholdVal !== null) {
      const cur = rangeByUnit.get(unit);
      rangeByUnit.set(
        unit,
        cur ? [Math.min(cur[0], thresholdVal), Math.max(cur[1], thresholdVal)] : [thresholdVal, thresholdVal],
      );
    }
  });

  const w = 180;
  const h = showLegend ? 72 : 52;
  const paths = series.map((s, idx) => {
    const visual = visuals[idx];
    const [lo, hi] = rangeByUnit.get(visual?.unit ?? '') ?? [0, 1];
    const floor = lo >= 0 && lo < hi * 0.6 ? 0 : lo;
    const span = hi - floor || 1;
    const isContext = visual?.role === 'previous' || visual?.role === 'baseline';
    // Same colour order as the full chart, so the cover and the report agree.
    const color = visual.color;
    const lines: string[] = [];
    const areas: string[] = [];
    let segment: [number, number][] = [];
    const flush = () => {
      if (segment.length > 1) {
        const line = segment.map(([x, y], i) => `${i === 0 ? 'M' : 'L'}${x.toFixed(1)} ${y.toFixed(1)}`).join(' ');
        lines.push(line);
        if (idx === 0) {
          areas.push(`${line} L${segment[segment.length - 1][0].toFixed(1)} ${h} L${segment[0][0].toFixed(1)} ${h} Z`);
        }
      }
      segment = [];
    };
    const step = s.step_ms && s.step_ms > 0 ? s.step_ms : inferStepMs(s.points);
    for (const [ts, v] of insertGapNulls(s.points, step)) {
      if (v === null || !Number.isFinite(v) || !Number.isFinite(ts)) {
        flush();
      } else {
        segment.push([((ts - minT) / spanT) * w, 4 + (1 - (v - floor) / span) * (h - 8)]);
      }
    }
    flush();
    return { line: lines.join(' '), area: areas.join(' '), color, isContext, visual, floor, span };
  });

  const primaryRange = paths[0];
  const thresholdY =
    thresholdVal !== null && primaryRange
      ? 4 + (1 - (thresholdVal - primaryRange.floor) / primaryRange.span) * (h - 8)
      : null;

  return (
    <div className="flex h-full flex-col justify-between gap-1.5">
      <svg viewBox={`0 0 ${w} ${h}`} preserveAspectRatio="none" className="block min-h-0 w-full flex-1" aria-hidden="true">
        <defs>
          <linearGradient id={gradId} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor={paths[0]?.color} stopOpacity="0.24" />
            <stop offset="100%" stopColor={paths[0]?.color} stopOpacity="0" />
          </linearGradient>
        </defs>
        {thresholdY !== null && (
          <line
            x1="0"
            y1={thresholdY}
            x2={w}
            y2={thresholdY}
            stroke="var(--color-warn)"
            strokeWidth="1"
            strokeDasharray="3 3"
            vectorEffect="non-scaling-stroke"
          />
        )}
        {paths[0]?.area && <path d={paths[0].area} fill={`url(#${gradId})`} />}
        {paths.map((p, idx) => (
          <path
            key={idx}
            d={p.line}
            fill="none"
            stroke={p.color}
            strokeWidth="1.6"
            strokeLinejoin="round"
            strokeLinecap="round"
            strokeDasharray={p.isContext ? '3 3' : undefined}
            vectorEffect="non-scaling-stroke"
          />
        ))}
      </svg>
      {showLegend && (
        <div className="flex min-w-0 items-center gap-3 text-[10px] leading-none">
          {paths.slice(0, 2).map((p, idx) => (
            <span key={idx} className="flex min-w-0 items-center gap-1">
              <span aria-hidden className="h-[2px] w-2 shrink-0 rounded-full" style={{ background: p.color }} />
              <span className="truncate text-dim">{p.visual?.name}</span>
              {p.visual?.lastValue !== null && p.visual?.lastValue !== undefined && (
                <span className="shrink-0 font-medium tabular-nums lining-nums text-fg">
                  {formatMetricValue(p.visual.lastValue, p.visual.unit)}
                </span>
              )}
            </span>
          ))}
        </div>
      )}
    </div>
  );
}

function MosaicStackedBar({ data }: { data: ChartBlockData }) {
  const rows = data.categories ?? [];
  if (rows.length === 0) return null;

  const labels: string[] = [];
  const seriesOrder: string[] = [];
  const seriesColor = new Map<string, string>();
  const buckets = new Map<string, Map<string, number>>();
  for (const r of rows) {
    if (!labels.includes(r.label)) labels.push(r.label);
    const s = r.series || 'value';
    if (!seriesOrder.includes(s)) seriesOrder.push(s);
    if (r.semantic && !seriesColor.has(s)) seriesColor.set(s, semanticBarColor(r.semantic));
    const bucket = buckets.get(r.label) ?? new Map<string, number>();
    bucket.set(s, (bucket.get(s) ?? 0) + r.value);
    buckets.set(r.label, bucket);
  }

  // Downsample long 30-day series cleanly so bars stay crisp at ~180px cell width.
  const maxCols = 12;
  const sampledLabels =
    labels.length <= maxCols
      ? labels
      : Array.from({ length: maxCols }, (_, i) => labels[Math.floor((i * (labels.length - 1)) / (maxCols - 1))]);

  const totals = sampledLabels.map(lbl => {
    const g = buckets.get(lbl);
    if (!g) return 0;
    let sum = 0;
    for (const v of g.values()) sum += Math.max(0, v);
    return sum;
  });
  const maxTotal = Math.max(1, ...totals);

  return (
    <div className="flex h-full items-end gap-[3px] pt-1" aria-hidden="true">
      {sampledLabels.map((lbl, idx) => {
        const g = buckets.get(lbl);
        const total = totals[idx];
        const heightPct = total <= 0 ? 4 : Math.max(8, Math.round((total / maxTotal) * 100));
        return (
          <div key={`${lbl}-${idx}`} className="flex h-full min-w-0 flex-1 flex-col justify-end">
            <div className="flex w-full flex-col-reverse overflow-hidden rounded-[2px]" style={{ height: `${heightPct}%` }}>
              {seriesOrder.map((sName, sIdx) => {
                const val = g?.get(sName) ?? 0;
                if (val <= 0 || total <= 0) return null;
                const color = seriesColor.get(sName) ?? CAT_COLORS[sIdx % CAT_COLORS.length];
                return (
                  <span
                    key={sName}
                    style={{ height: `${(val / total) * 100}%`, background: color }}
                    className="block w-full"
                  />
                );
              })}
            </div>
          </div>
        );
      })}
    </div>
  );
}

function aggregateBarCategories(categories: ChartBlockData['categories']) {
  const rows = categories ?? [];
  const order: string[] = [];
  const byLabel = new Map<string, { label: string; value: number; unit?: string; semantic?: string }>();
  for (const c of rows) {
    const existing = byLabel.get(c.label);
    if (existing) {
      existing.value += c.value;
      if (!existing.semantic && c.semantic) existing.semantic = c.semantic;
    } else {
      order.push(c.label);
      byLabel.set(c.label, { label: c.label, value: c.value, unit: c.unit, semantic: c.semantic });
    }
  }
  return order.map(lbl => byLabel.get(lbl)!);
}

function MosaicBars({
  data,
  showText,
  maxRows = 4,
}: {
  data: ChartBlockData;
  showText: boolean;
  maxRows?: number;
}) {
  const rows = aggregateBarCategories(data.categories);
  if (rows.length === 0) return null;

  if (data.orientation === 'vertical') {
    const shown = rows.slice(-12);
    const maxVal = Math.max(1e-9, ...shown.map(r => Math.abs(r.value)));
    return (
      <div className="flex h-full items-end gap-1 pt-1" aria-hidden="true">
        {shown.map((r, idx) => {
          const pct = r.value <= 0 ? 4 : Math.max(10, Math.round((Math.abs(r.value) / maxVal) * 100));
          return (
            <div key={idx} className="flex h-full min-w-0 flex-1 flex-col justify-end">
              <span
                className="block w-full rounded-t-[2px]"
                style={{ height: `${pct}%`, background: semanticBarColor(r.semantic, CAT_COLORS[0]) }}
              />
            </div>
          );
        })}
      </div>
    );
  }

  const shown = [...rows].sort((a, b) => b.value - a.value).slice(0, maxRows);
  const unit = data.unit || shown[0]?.unit || '';
  const isPctFixed = data.scale === 'percent_fixed' || unit === '%';
  const maxVal = isPctFixed ? 100 : Math.max(1e-9, ...shown.map(r => Math.abs(r.value)));

  return (
    <div className="flex h-full flex-col justify-center gap-1.5">
      {shown.map((r, idx) => {
        const pct = Math.max(5, Math.min(100, Math.round((Math.abs(r.value) / maxVal) * 100)));
        const color = semanticBarColor(r.semantic, idx === 0 ? CAT_COLORS[0] : 'var(--chart-cat-1)');
        if (!showText) {
          return (
            <div key={idx} className="flex items-center gap-1.5">
              <span className="h-[5px] flex-1 overflow-hidden rounded-full bg-line">
                <span className="block h-full rounded-full" style={{ width: `${pct}%`, background: color, opacity: r.semantic || idx === 0 ? 1 : 0.65 }} />
              </span>
              <span className="w-8 shrink-0 text-right text-[9px] tabular-nums leading-none text-muted">
                {formatMetricValue(r.value, r.unit || unit)}
              </span>
            </div>
          );
        }
        return (
          <div key={idx} className="grid grid-cols-[minmax(0,44%)_1fr_auto] items-center gap-2 text-[10px] leading-none">
            <span className="truncate text-muted">{r.label}</span>
            <span className="h-[4px] overflow-hidden rounded-full bg-line">
              <span
                className="block h-full rounded-full"
                style={{ width: `${pct}%`, background: color, opacity: r.semantic || idx === 0 ? 1 : 0.65 }}
              />
            </span>
            <span className="shrink-0 font-medium tabular-nums lining-nums text-fg">
              {formatMetricValue(r.value, r.unit || unit)}
            </span>
          </div>
        );
      })}
    </div>
  );
}

function MosaicRanking({ data, showText }: { data: RankingBlockData; showText: boolean }) {
  const items = (data.items ?? []).slice(0, 4);
  if (items.length === 0) return null;

  if (items.every(isValueRankingItem)) {
    const maxVal = Math.max(1e-9, ...items.map(it => Math.abs(it.value)));
    return (
      <div className="flex h-full flex-col justify-center gap-1.5">
        {items.slice(0, 3).map((it, idx) => {
          const pct = Math.max(6, Math.round((Math.abs(it.value) / maxVal) * 100));
          const sem = it.level === 'error' ? 'error' : it.level === 'warn' ? 'warn' : undefined;
          const color = semanticBarColor(sem, CAT_COLORS[0]);
          return (
            <div key={idx} className="flex items-center gap-1.5 text-[10px] leading-none">
              {showText && <span className="w-16 shrink-0 truncate text-muted">{it.label}</span>}
              <span className="h-[5px] flex-1 overflow-hidden rounded-full bg-line">
                <span className="block h-full rounded-full" style={{ width: `${pct}%`, background: color, opacity: idx === 0 || sem ? 1 : 0.65 }} />
              </span>
              <span className="shrink-0 tabular-nums text-dim">{formatMetricValue(it.value, it.unit)}</span>
            </div>
          );
        })}
      </div>
    );
  }

  const rcaItems = items as RcaCandidateItem[];
  return (
    <div className="flex h-full flex-col justify-center gap-1.5">
      {rcaItems.slice(0, 3).map((it, idx) => {
        const pct = typeof it.bar === 'number' && it.bar > 0 ? Math.max(8, Math.round(it.bar * 100)) : 20;
        const color = semanticBarColor(it.status);
        return (
          <div key={idx} className="flex items-center gap-2 text-[10px] leading-none">
            <span className="size-1.5 shrink-0 rounded-full" style={{ background: color }} />
            <span className="min-w-0 flex-1 truncate text-muted">{it.object || it.id || '—'}</span>
            <span className="h-[4px] w-14 shrink-0 overflow-hidden rounded-full bg-line">
              <span className="block h-full rounded-full" style={{ width: `${pct}%`, background: color }} />
            </span>
          </div>
        );
      })}
    </div>
  );
}

function MosaicRing({
  segments,
  centerText,
}: {
  segments: { label: string; value: number; color: string }[];
  centerText: string;
}) {
  const shown = segments.filter(s => s.value > 0);
  const total = shown.reduce((sum, s) => sum + s.value, 0) || 1;
  const r = 15;
  const circ = 2 * Math.PI * r;
  let offset = 0;

  return (
    <div className="flex h-full items-center gap-2.5">
      <svg viewBox="0 0 40 40" className="size-11 shrink-0" aria-hidden="true">
        <circle cx="20" cy="20" r={r} fill="none" stroke="var(--color-line)" strokeWidth="4.5" />
        {shown.map((seg, idx) => {
          const dash = (seg.value / total) * circ;
          const curOffset = offset;
          offset += dash;
          return (
            <circle
              key={idx}
              cx="20"
              cy="20"
              r={r}
              fill="none"
              stroke={seg.color}
              strokeWidth="4.5"
              strokeDasharray={`${dash} ${circ - dash}`}
              strokeDashoffset={-curOffset}
              transform="rotate(-90 20 20)"
            />
          );
        })}
        <text
          x="20"
          y="22.5"
          textAnchor="middle"
          fill="var(--color-fg)"
          fontSize="10"
          fontWeight="600"
        >
          {centerText}
        </text>
      </svg>
      <div className="flex min-w-0 flex-1 flex-col gap-1 text-[9px] leading-none">
        {shown.slice(0, 3).map((seg, idx) => (
          <div key={idx} className="flex items-center gap-1">
            <span aria-hidden className="size-1.5 shrink-0 rounded-full" style={{ background: seg.color }} />
            <span className="truncate text-dim">{seg.label}</span>
          </div>
        ))}
      </div>
    </div>
  );
}

function MosaicHeatmap({ data }: { data: ChartBlockData }) {
  const pts = data.points ?? [];
  if (pts.length === 0) return null;
  const xs: string[] = [];
  const ys: string[] = [];
  const grid = new Map<string, number>();
  let maxVal = 0;
  for (const p of pts) {
    const xk = String(p.x);
    const yk = String(p.y);
    if (!xs.includes(xk)) xs.push(xk);
    if (!ys.includes(yk)) ys.push(yk);
    const v = typeof p.value === 'number' ? p.value : 0;
    if (v > maxVal) maxVal = v;
    grid.set(`${xk}\0${yk}`, v);
  }
  const cols = xs.slice(0, 10);
  // Display highest latency bucket on top row, lowest on bottom row.
  const rows = [...ys].reverse().slice(0, 5);
  const denom = Math.max(1, maxVal);

  return (
    <div
      className="grid h-full gap-[2px]"
      style={{
        gridTemplateColumns: `repeat(${cols.length}, minmax(0, 1fr))`,
        gridTemplateRows: `repeat(${rows.length}, minmax(0, 1fr))`,
      }}
      aria-hidden="true"
    >
      {rows.flatMap(y =>
        cols.map(x => {
          const val = grid.get(`${x}\0${y}`) ?? 0;
          const level = val <= 0 ? 0 : Math.min(4, Math.ceil((val / denom) * 4));
          return (
            <span
              key={`${x}-${y}`}
              className="rounded-[2px]"
              style={{ background: SEQ_COLORS[level] }}
            />
          );
        }),
      )}
    </div>
  );
}

function MosaicTopology({ data }: { data: TopologyBlockData }) {
  const nodes = data.nodes ?? [];
  if (nodes.length === 0) return null;
  const shape = topologyShape(data);
  const hops = shape.hops;
  const w = 140;
  const h = 56;
  const pos = new Map<string, { x: number; y: number; status?: string }>();
  const padX = 18;
  const stepX = hops.length <= 1 ? 0 : (w - padX * 2) / (hops.length - 1);

  hops.forEach((hop, hi) => {
    const group = shape.byHop.get(hop) ?? [];
    const stepY = h / (group.length + 1);
    group.forEach((node, ni) => {
      pos.set(String(node.id), {
        x: hops.length <= 1 ? w / 2 : padX + hi * stepX,
        y: (ni + 1) * stepY,
        status: node.status,
      });
    });
  });

  const dotStroke = (status?: string) => {
    const s = (status ?? '').toLowerCase();
    if (s === 'bad' || s === 'error' || s === 'critical' || s === 'failed') return 'var(--color-bad)';
    if (s === 'warn' || s === 'warning' || s === 'degraded') return 'var(--color-warn)';
    if (s === 'ok' || s === 'healthy' || s === 'normal') return 'var(--color-ok)';
    return 'var(--color-info)';
  };

  return (
    <svg viewBox={`0 0 ${w} ${h}`} className="block h-full w-full" aria-hidden="true">
      {(data.edges ?? []).slice(0, 8).map((edge, idx) => {
        const from = pos.get(String(edge.from));
        const to = pos.get(String(edge.to));
        if (!from || !to) return null;
        return (
          <line
            key={idx}
            x1={from.x}
            y1={from.y}
            x2={to.x}
            y2={to.y}
            stroke={edge.state === 'bad' ? 'var(--color-bad)' : 'var(--color-line-strong)'}
            strokeOpacity={edge.state === 'bad' ? 0.7 : 1}
            strokeWidth="1.25"
          />
        );
      })}
      {nodes.slice(0, 6).map(node => {
        const p = pos.get(String(node.id));
        if (!p) return null;
        return (
          <circle
            key={String(node.id)}
            cx={p.x}
            cy={p.y}
            r="4.5"
            fill="var(--color-panel)"
            stroke={dotStroke(node.status)}
            strokeWidth="1.75"
          />
        );
      })}
    </svg>
  );
}

function MosaicTimeline({ data }: { data: TimelineBlockData }) {
  const events = [...(data.events ?? [])].filter(ev => Number.isFinite(ev.at)).sort((a, b) => a.at - b.at);
  if (events.length === 0) return null;

  if (hasPhaseTimeline(events)) {
    const model = buildPhaseTimeline(events, 3);
    return (
      <div className="flex h-full flex-col justify-center gap-2" aria-hidden="true">
        <div className="grid grid-cols-6 gap-1">
          {model.segments.map(seg => (
            <span
              key={seg.phase}
              className={cx(
                'h-2 rounded-full',
                seg.present ? MOSAIC_PHASE_BG[seg.phase] : 'border border-dashed border-line-strong bg-transparent',
              )}
            />
          ))}
        </div>
        <div className="flex flex-col gap-1">
          {model.nodes.slice(0, 2).map((ev, idx) => (
            <div key={idx} className="flex items-center gap-1.5 text-[9px] leading-none">
              <span className="size-1.5 shrink-0 rounded-full" style={{ background: timelineTone(ev.kind) }} />
              <span className="truncate text-muted">{ev.label ?? ev.phase ?? ev.kind}</span>
            </div>
          ))}
        </div>
      </div>
    );
  }

  const start = events[0].at;
  const end = events[events.length - 1].at;
  const span = Math.max(1, end - start);
  return (
    <div className="flex h-full flex-col justify-center gap-2" aria-hidden="true">
      <div className="relative h-3">
        <span className="absolute inset-x-0 top-1/2 h-px -translate-y-1/2 bg-line-strong" />
        {events.slice(0, 6).map((ev, idx) => (
          <span
            key={idx}
            className="absolute top-1/2 size-[6px] -translate-x-1/2 -translate-y-1/2 rounded-full ring-2 ring-panel"
            style={{
              left: `${end === start ? 50 : 8 + ((ev.at - start) / span) * 84}%`,
              background: timelineTone(ev.kind),
            }}
          />
        ))}
      </div>
      <div className="flex flex-col gap-1">
        {events.slice(0, 2).map((ev, idx) => (
          <div key={idx} className="flex items-center gap-1.5 text-[9px] leading-none">
            <span className="size-1 shrink-0 rounded-full" style={{ background: timelineTone(ev.kind) }} />
            <span className="truncate text-dim">{ev.label ?? ev.kind}</span>
          </div>
        ))}
      </div>
    </div>
  );
}

function rowToneDot(raw: unknown): string {
  const s = String(raw ?? '').toLowerCase();
  if (s === 'critical' || s === 'bad' || s === 'fail' || s === 'failed' || s === 'error' || s === 'open' || s === 'p1') {
    return 'bg-bad';
  }
  if (s === 'high' || s === 'warn' || s === 'warning' || s === 'degraded' || s === 'p2') {
    return 'bg-warn';
  }
  if (s === 'ok' || s === 'pass' || s === 'passed' || s === 'fixed' || s === 'done' || s === 'healthy' || s === 'succeeded') {
    return 'bg-ok';
  }
  return 'bg-dim/60';
}

function MosaicTable({ block }: { block: ResolvedBlock }) {
  const { t } = useTranslation('reports');
  const data = block.data;
  if (!data) return null;

  let rows: { dot?: string; label: string; value?: string }[] = [];
  if (block.type === 'table') {
    const tb = data as TableBlockData;
    const cols = tb.columns ?? [];
    rows = (tb.rows ?? []).slice(0, 3).map(r => {
      const label = String(r[cols[0]?.key ?? ''] ?? '—');
      const toneVal = r.status ?? r.severity ?? r.result;
      const rightCol = cols[1]?.key;
      const rightVal = rightCol ? r[rightCol] : undefined;
      // Action item types are codes; show them the way the full table does.
      const value =
        rightVal === undefined || rightVal === null
          ? undefined
          : rightCol === 'type'
            ? t(`pages.postmortem.actionTypes.${String(rightVal).toLowerCase()}`, { defaultValue: String(rightVal) })
            : formatPercentLiteral(String(rightVal));
      return { dot: rowToneDot(toneVal), label, value };
    });
  } else if (block.type === 'kv') {
    const kv = data as KvBlockData;
    rows = (kv.pairs ?? []).slice(0, 3).map(p => ({
      label: p.label_key ? t(p.label_key, { defaultValue: p.key ?? '' }) : (p.key ?? ''),
      value: p.field ? formatMetricValue(p.field.value, p.field.unit) : formatPercentLiteral(p.text ?? '—'),
    }));
  } else if (block.type === 'checklist') {
    const cl = data as ChecklistBlockData;
    rows = (cl.items ?? []).slice(0, 3).map(it => ({
      dot: it.result === 'pass' ? 'bg-ok' : it.result === 'fail' ? 'bg-bad' : 'bg-dim',
      label: it.label_key ? t(it.label_key, { defaultValue: it.text ?? '' }) : (it.text ?? '—'),
    }));
  } else if (block.type === 'waterfall') {
    const wf = data as WaterfallBlockData;
    rows = (wf.rows ?? []).slice(0, 3).map(r => ({
      dot: r.status === 'error' ? 'bg-bad' : 'bg-ok',
      label: r.service || r.operation || '—',
      value: formatMetricValue(r.duration_ms, 'ms'),
    }));
  } else if (block.type === 'evidence') {
    const ev = data as EvidenceBlockData;
    rows = (ev.rows ?? []).slice(0, 3).map(r => ({
      dot: r.state === 'abnormal' || r.state === 'error' ? 'bg-bad' : 'bg-ok',
      label: r.finding || r.summary || r.tool,
    }));
  } else if (block.type === 'action_list') {
    const al = data as ActionListBlockData;
    rows = (al.items ?? []).slice(0, 3).map(it => ({
      dot: it.kind === 'approval' ? 'bg-warn' : 'bg-accent-fg',
      label: it.title,
    }));
  } else if (block.type === 'log_excerpt') {
    const lg = data as LogExcerptBlockData;
    rows = (lg.lines ?? []).slice(0, 3).map(l => ({
      dot: rowToneDot(l.level),
      label: l.line ?? '',
    }));
  }

  if (rows.length === 0) return null;
  return (
    <div className="flex h-full flex-col justify-center divide-y divide-line/70 text-[10px] leading-none">
      {rows.map((row, idx) => (
        <div key={idx} className="flex items-center justify-between gap-1.5 py-[4px] first:pt-0 last:pb-0">
          <span className="flex min-w-0 items-center gap-1.5">
            {row.dot && <span aria-hidden className={cx('size-1.5 shrink-0 rounded-full', row.dot)} />}
            <span className="truncate text-muted">{row.label}</span>
          </span>
          {row.value !== undefined && (
            <span className="shrink-0 truncate tabular-nums text-fg/90">{row.value}</span>
          )}
        </div>
      ))}
    </div>
  );
}

function MosaicCellContent({
  cell,
  showDetails,
}: {
  cell: MosaicCell;
  showDetails: boolean;
}) {
  const { t } = useTranslation('reports');
  const { resolveSliceLabel } = usePageLabels();
  const { tplBlock, block } = cell;

  if (!block || block.state === 'missing' || block.state === 'empty' || !block.data) {
    return <MosaicMissingWireframe tplBlock={tplBlock} />;
  }

  if (block.type === 'stats') {
    return <MosaicStats data={block.data as StatsBlockData} />;
  }
  if (block.type === 'comparison') {
    return <MosaicComparison data={block.data as ComparisonBlockData} />;
  }
  if (block.type === 'sparkline') {
    return <MosaicLine data={block.data as ChartBlockDataExt} showLegend={showDetails} />;
  }
  if (block.type === 'chart') {
    const raw = block.data as ChartBlockData;
    const kind = resolveChartKind(block, raw);
    if (kind === 'line' || kind === 'area') {
      return <MosaicLine data={raw} showLegend={showDetails} />;
    }
    if (kind === 'stacked_bar') {
      return <MosaicStackedBar data={raw} />;
    }
    if (kind === 'bar') {
      return <MosaicBars data={raw} showText={showDetails} maxRows={showDetails ? 6 : 4} />;
    }
    if (kind === 'donut' || kind === 'pie') {
      const slices = [...(raw.slices ?? [])].sort((a, b) => b.value - a.value);
      const total = slices.reduce((sum, s) => sum + s.value, 0);
      return (
        <MosaicRing
          segments={slices.map((s, idx) => ({
            label: resolveSliceLabel(s.key, s.label),
            value: s.value,
            color: SLICE_STATE_COLOR[s.key ?? ''] ?? CAT_COLORS[idx % CAT_COLORS.length],
          }))}
          centerText={String(Math.round(total))}
        />
      );
    }
    if (kind === 'gauge' || kind === 'progress') {
      const unit = raw.field?.unit || raw.unit;
      const num = typeof raw.field?.value === 'number' ? raw.field.value : 0;
      const pct = unit === 'ratio' ? Math.round(num * 100) : Math.round(num);
      const clamped = Math.max(0, Math.min(100, pct));
      return (
        <MosaicRing
          segments={[
            { label: raw.field?.label ?? '', value: clamped, color: clamped >= 90 ? 'var(--color-bad)' : clamped >= 80 ? 'var(--color-warn)' : CAT_COLORS[0] },
            { label: '', value: Math.max(0, 100 - clamped), color: 'var(--color-line)' },
          ]}
          centerText={formatMetricValue(raw.field?.value, unit)}
        />
      );
    }
    if (kind === 'heatmap') {
      return <MosaicHeatmap data={raw} />;
    }
  }
  if (block.type === 'scorecard') {
    const sc = block.data as ScorecardBlockData;
    const score = sc.score === null || sc.score === undefined ? 0 : Math.round(sc.score);
    const dims = (sc.dimensions ?? []).filter(d => d.score !== null && d.score !== undefined && Number.isFinite(d.score)).slice(0, 3);
    return (
      <MosaicRing
        segments={dims.map((d, idx) => ({
          label: t(`scorecard.dimensions.${d.key}`, { defaultValue: d.key }),
          value: Math.max(0, Math.round(d.score!)),
          color: CAT_COLORS[idx % CAT_COLORS.length],
        }))}
        centerText={sc.score === null || sc.score === undefined ? '—' : String(score)}
      />
    );
  }
  if (block.type === 'ranking') {
    return <MosaicRanking data={block.data as RankingBlockData} showText={showDetails} />;
  }
  if (block.type === 'topology') {
    return <MosaicTopology data={block.data as TopologyBlockData} />;
  }
  if (block.type === 'timeline') {
    return <MosaicTimeline data={block.data as TimelineBlockData} />;
  }
  if (
    block.type === 'table' ||
    block.type === 'kv' ||
    block.type === 'checklist' ||
    block.type === 'waterfall' ||
    block.type === 'evidence' ||
    block.type === 'action_list' ||
    block.type === 'log_excerpt'
  ) {
    return <MosaicTable block={block} />;
  }
  return <MosaicMissingWireframe tplBlock={tplBlock} />;
}

function CoverMosaic({
  template,
  snapshot,
}: {
  template: PageTemplate;
  snapshot?: PageSnapshot;
}) {
  const plan = useMemo(() => planMosaicLayout(template, snapshot), [template, snapshot]);

  if (plan.mode === 'single') {
    return (
      <div className="h-[132px] w-full overflow-hidden rounded-lg border border-line/70 bg-bg/75 p-2.5">
        <MosaicCellContent
          cell={{ tplBlock: plan.tplBlock, block: plan.block, span: 12 }}
          showDetails
        />
      </div>
    );
  }

  return (
    <div className="flex h-[132px] w-full flex-col gap-1.5 overflow-hidden rounded-lg border border-line/70 bg-bg/75 p-2">
      {plan.rows.map((row, rowIdx) => (
        <div
          key={rowIdx}
          className={cx(
            'grid grid-cols-12 gap-1.5',
            row.compact ? 'h-[40px] shrink-0' : 'min-h-0 flex-1',
          )}
        >
          {row.cells.map(cell => (
            <div
              key={cell.tplBlock.key}
              className={cx(
                'min-w-0 overflow-hidden rounded-md border border-line/60 bg-panel/85 px-2 py-1.5',
                MOSAIC_SPAN_CLASS[cell.span] ?? 'col-span-12',
              )}
            >
              <MosaicCellContent
                cell={cell}
                showDetails={cell.span >= 8 || row.cells.length === 1}
              />
            </div>
          ))}
        </div>
      ))}
    </div>
  );
}

/* ---------- Mini visuals: drawn for the cover's size, no axes, no frames ---------- */

const SPARK_W = 280;
const SPARK_H = 44;

/** Line / area series as a bare sparkline with the latest value of each series underneath. */
function CoverSpark({ data }: { data: ChartBlockDataExt }) {
  const gradientId = useId();
  const visuals = useMemo(() => resolveLineSeriesVisuals(data, svgTheme), [data]);
  const series = (data.series ?? []).slice(0, 3);

  const stamps = series.flatMap(s => s.points.map(([ts]) => ts)).filter(Number.isFinite);
  const minT = Math.min(...stamps);
  const spanT = Math.max(1, Math.max(...stamps) - minT);

  // Series sharing a unit share a scale, so their relative size stays honest.
  const rangeByUnit = new Map<string, [number, number]>();
  series.forEach((s, idx) => {
    const unit = visuals[idx]?.unit ?? '';
    for (const [, v] of s.points) {
      if (typeof v !== 'number' || !Number.isFinite(v)) continue;
      const cur = rangeByUnit.get(unit);
      rangeByUnit.set(unit, cur ? [Math.min(cur[0], v), Math.max(cur[1], v)] : [v, v]);
    }
  });

  const paths = series.map((s, idx) => {
    const visual = visuals[idx];
    const [lo, hi] = rangeByUnit.get(visual?.unit ?? '') ?? [0, 1];
    const floor = lo >= 0 && lo < hi * 0.6 ? 0 : lo;
    const span = hi - floor || 1;
    const isContext = visual?.role === 'previous' || visual?.role === 'baseline';
    const color = visual.color;
    const lines: string[] = [];
    const areas: string[] = [];
    const singles: [number, number][] = [];
    let segment: [number, number][] = [];
    const flush = () => {
      if (segment.length === 1) {
        singles.push(segment[0]);
      } else if (segment.length > 1) {
        const line = segment.map(([x, y], i) => `${i === 0 ? 'M' : 'L'}${x.toFixed(1)} ${y.toFixed(1)}`).join(' ');
        lines.push(line);
        if (idx === 0) {
          areas.push(`${line} L${segment[segment.length - 1][0].toFixed(1)} ${SPARK_H} L${segment[0][0].toFixed(1)} ${SPARK_H} Z`);
        }
      }
      segment = [];
    };
    const step = s.step_ms && s.step_ms > 0 ? s.step_ms : inferStepMs(s.points);
    for (const [ts, v] of insertGapNulls(s.points, step)) {
      if (v === null || !Number.isFinite(v) || !Number.isFinite(ts)) {
        flush();
      } else {
        segment.push([((ts - minT) / spanT) * SPARK_W, 3 + (1 - (v - floor) / span) * (SPARK_H - 6)]);
      }
    }
    flush();
    return { line: lines.join(' '), area: areas.join(' '), color, isContext, singles, visual };
  });

  const clipId = `${gradientId}-clip`;
  const legendNames = paths.slice(0, 2).map(p => p.visual?.name ?? '');
  const compactSeriesName = (raw: string) => {
    if (legendNames.length > 1 && raw.length > 14) {
      return `${raw.slice(0, 6)}…${raw.slice(-6)}`;
    }
    return raw;
  };

  return (
    <div className="flex flex-col gap-1.5">
      <svg
        viewBox={`0 0 ${SPARK_W} ${SPARK_H}`}
        preserveAspectRatio="none"
        className="block h-[44px] w-full overflow-hidden"
        aria-hidden="true"
      >
        <defs>
          <clipPath id={clipId}>
            <rect x="0" y="0" width={SPARK_W} height={SPARK_H} />
          </clipPath>
          <linearGradient id={gradientId} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor={paths[0]?.color} stopOpacity="0.22" />
            <stop offset="100%" stopColor={paths[0]?.color} stopOpacity="0" />
          </linearGradient>
        </defs>
        <g clipPath={`url(#${clipId})`}>
          {paths[0]?.area && <path d={paths[0].area} fill={`url(#${gradientId})`} />}
          {paths.map((p, idx) => (
            <g key={idx}>
              {p.line && (
                <path
                  d={p.line}
                  fill="none"
                  stroke={p.color}
                  strokeWidth="1.6"
                  strokeLinejoin="round"
                  strokeLinecap="round"
                  strokeDasharray={p.isContext ? '4 3' : undefined}
                  vectorEffect="non-scaling-stroke"
                />
              )}
              {p.singles.map(([x, y], i) => <circle key={i} cx={x} cy={y} r="2.5" fill={p.color} />)}
            </g>
          ))}
        </g>
      </svg>
      <div className="flex min-w-0 items-center gap-3 text-[11px] leading-[16px]">
        {paths.slice(0, 2).map((p, idx) => {
          const seriesName = p.visual?.name ?? '';
          const shownName = compactSeriesName(seriesName);
          const valText =
            p.visual?.lastValue !== null && p.visual?.lastValue !== undefined
              ? formatMetricValue(p.visual.lastValue, p.visual.unit)
              : '';
          const fullTitle = valText ? `${seriesName} ${valText}` : seriesName;
          return (
            <span key={idx} className="flex min-w-0 items-center gap-1.5" title={fullTitle || undefined}>
              <span aria-hidden className="h-[2px] w-2.5 shrink-0 rounded-full" style={{ background: p.color }} />
              <span className="min-w-0 truncate text-dim" title={seriesName || undefined}>{shownName}</span>
              {valText && (
                <span className="shrink-0 font-medium tabular-nums lining-nums text-fg">
                  {valText}
                </span>
              )}
            </span>
          );
        })}
      </div>
    </div>
  );
}

/** Ranked values as three thin bars: one colour, the reader compares lengths. */
function CoverBars({ rows }: { rows: { label: string; value: number; display: string }[] }) {
  const maxVal = Math.max(1e-9, ...rows.map(r => Math.abs(r.value)));
  return (
    <div className="flex flex-col gap-[7px]">
      {rows.map((row, idx) => (
        <div key={idx} className="grid grid-cols-[minmax(0,38%)_1fr_auto] items-center gap-2 text-[11px] leading-[16px]">
          <span className="truncate text-muted">{row.label}</span>
          <span className="h-[5px] overflow-hidden rounded-full bg-line">
            <span
              className="block h-full rounded-full"
              style={{
                width: `${Math.max(4, Math.round((Math.abs(row.value) / maxVal) * 100))}%`,
                background: CAT_COLORS[0],
                opacity: idx === 0 ? 1 : 0.55,
              }}
            />
          </span>
          <span className="shrink-0 font-medium tabular-nums lining-nums text-fg">{row.display}</span>
        </div>
      ))}
    </div>
  );
}

/** Parts of a whole as one segmented bar with its legend. */
function CoverSegments({ parts }: { parts: { label: string; value: number; color?: string }[] }) {
  const shown = parts.filter(p => p.value > 0).slice(0, 4);
  const total = shown.reduce((sum, p) => sum + p.value, 0) || 1;
  const colorOf = (idx: number) => shown[idx].color ?? CAT_COLORS[idx % CAT_COLORS.length];
  return (
    <div className="flex flex-col gap-2">
      <div className="flex h-2 w-full gap-[2px] overflow-hidden rounded-full">
        {shown.map((part, idx) => (
          <span key={idx} className="h-full" style={{ width: `${(part.value / total) * 100}%`, background: colorOf(idx) }} />
        ))}
      </div>
      <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-1 text-[11px] leading-[16px]">
        {shown.map((part, idx) => (
          <span key={idx} className="flex min-w-0 items-center gap-1.5">
            <span aria-hidden className="size-1.5 shrink-0 rounded-full" style={{ background: colorOf(idx) }} />
            <span className="truncate text-dim">{part.label}</span>
            <span className="shrink-0 font-medium tabular-nums lining-nums text-fg">
              {formatPercent(part.value / total)}
            </span>
          </span>
        ))}
      </div>
    </div>
  );
}

/** A single ratio: the number, then how full it is. */
function CoverMeter({ field }: { field: ResolvedField }) {
  const { resolveLabel } = usePageLabels();
  const split = splitMetricValue(field.value, field.unit);
  const raw = typeof field.value === 'number' ? field.value : Number.NaN;
  const pct = Number.isFinite(raw) ? Math.max(0, Math.min(100, field.unit === 'ratio' ? raw * 100 : raw)) : 0;
  const tone = field.compare?.tone === 'bad' ? 'var(--color-bad)' : pct >= 90 ? 'var(--color-warn)' : CAT_COLORS[0];
  const label = resolveLabel(field.label_key, field.label, field.label_params);
  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-baseline justify-between gap-2">
        <span className="flex items-baseline gap-0.5 tabular-nums lining-nums text-fg">
          <span className="text-[22px] font-semibold leading-[26px] tracking-tight">{split.num}</span>
          {split.unit && <span className="text-[12px] text-muted">{split.unit}</span>}
        </span>
        {label && <span className="truncate text-[11px] leading-[16px] text-dim">{label}</span>}
      </div>
      <div className="h-[5px] w-full overflow-hidden rounded-full bg-line">
        <div className="h-full rounded-full" style={{ width: `${Math.max(2, pct)}%`, background: tone }} />
      </div>
    </div>
  );
}

function timelineTone(kind: string): string {
  if (kind === 'alert' || kind === 'first_alert' || kind === 'alert_fired' || kind === 'alert_fired_created') {
    return 'var(--color-bad)';
  }
  if (kind === 'onset' || kind === 'root_cause' || kind.startsWith('restart')) return 'var(--color-warn)';
  if (kind === 'recovery' || kind === 'resolved' || kind === 'alert_recovered') {
    return 'var(--color-ok)';
  }
  return 'var(--color-dim)';
}

/** An incident's shape at a glance: events placed on their real time axis, start and end labelled. */
function CoverTimelineStrip({ data }: { data: TimelineBlockData }) {
  const { resolveTimelineEvent } = usePageLabels();
  const timezone = useTimezone();
  const events = [...(data.events ?? [])].filter(ev => Number.isFinite(ev.at)).sort((a, b) => a.at - b.at);
  if (events.length === 0) return null;

  const start = events[0].at;
  const end = events[events.length - 1].at;
  const span = Math.max(1, end - start);
  const zone = timezone ?? Intl.DateTimeFormat().resolvedOptions().timeZone;
  const clock = (ms: number) => formatDateTime(ms, zone, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
  // The headline event is the earliest sign of trouble, falling back to the first alert.
  const lead =
    events.find(ev => ev.kind === 'onset') ??
    events.find(ev => ev.kind === 'first_alert' || ev.kind === 'alert') ??
    events[0];

  return (
    <div className="flex min-w-0 flex-col gap-1.5">
      <div className="flex items-center gap-1.5 text-xs leading-4">
        <span aria-hidden className="size-1.5 shrink-0 rounded-full" style={{ background: timelineTone(lead.kind) }} />
        <span className="truncate font-medium text-fg">{resolveTimelineEvent(lead)}</span>
        {(lead.at !== start || end === start) && <span className="ml-auto shrink-0 tabular-nums text-muted">{clock(lead.at)}</span>}
      </div>
      {end !== start && (
        <div className="flex items-center gap-3 text-xs leading-4 tabular-nums text-muted">
          <span>{clock(start)}</span>
          <div aria-hidden className="relative h-px min-w-0 flex-1 bg-line-strong">
            {events.map((ev, idx) => (
              <span
                key={idx}
                className="absolute top-1/2 size-1.5 -translate-x-1/2 -translate-y-1/2 rounded-full ring-2 ring-panel"
                style={{
                  left: `${((ev.at - start) / span) * 100}%`,
                  background: timelineTone(ev.kind),
                  zIndex: ev === lead ? 1 : undefined,
                }}
              />
            ))}
          </div>
          <span>{clock(end)}</span>
        </div>
      )}
    </div>
  );
}

function CoverStats({ data }: { data: StatsBlockData }) {
  const { resolveLabel } = usePageLabels();
  const items = (data.items ?? []).filter(hasNumber).slice(0, 3);
  return (
    <div className="grid auto-cols-fr grid-flow-col gap-4">
      {items.map((item, idx) => {
        const split = splitMetricValue(item.value, item.unit);
        // Stock risk guard: lower_better with positive value never turns the headline figure green.
        const stockRisk =
          item.polarity === 'lower_better' &&
          typeof item.value === 'number' &&
          item.value > 0 &&
          item.compare?.tone === 'ok';
        const tone =
          item.compare?.tone === 'bad'
            ? 'text-bad'
            : !stockRisk && item.compare?.tone === 'ok'
              ? 'text-ok'
              : 'text-fg';
        return (
          <div key={idx} className="min-w-0">
            <div className={cx('flex items-baseline gap-0.5 truncate tabular-nums lining-nums', tone)}>
              <span className="text-[20px] font-semibold leading-[26px] tracking-tight">{split.num}</span>
              {split.unit ? <span className="text-[11px] font-normal text-muted">{split.unit}</span> : null}
            </div>
            <div className="mt-0.5 truncate text-[11px] leading-[16px] text-dim">
              {resolveLabel(item.label_key, item.label, item.label_params) || item.pick}
            </div>
          </div>
        );
      })}
    </div>
  );
}

function CoverMiniTopology({ data }: { data: TopologyBlockData }) {
  const nodes = (data.nodes ?? []).slice(0, 4);
  const edges = data.edges ?? [];
  const w = 280;
  const h = 64;
  const stepX = nodes.length === 1 ? w / 2 : (w - 64) / (nodes.length - 1);
  const coords = nodes.map((node, i) => ({
    id: String(node.id),
    label: node.name || String(node.id),
    status: node.status,
    x: nodes.length === 1 ? w / 2 : 32 + i * stepX,
    y: i % 2 === 0 ? 18 : 34,
  }));
  const posMap = new Map(coords.map(c => [c.id, c]));

  const toneColor = (status?: string) => {
    const s = (status ?? '').toLowerCase();
    if (s === 'bad' || s === 'error' || s === 'critical' || s === 'failed') return 'var(--color-bad)';
    if (s === 'warn' || s === 'warning' || s === 'degraded') return 'var(--color-warn)';
    if (s === 'ok' || s === 'healthy' || s === 'normal') return 'var(--color-ok)';
    return 'var(--color-info)';
  };

  return (
    <svg viewBox={`0 0 ${w} ${h}`} className="block h-[64px] w-full" aria-hidden="true">
      {edges.slice(0, 6).map((edge, idx) => {
        const from = posMap.get(String(edge.from));
        const to = posMap.get(String(edge.to));
        if (!from || !to) return null;
        return (
          <line
            key={`${edge.from}-${edge.to}-${idx}`}
            x1={from.x}
            y1={from.y}
            x2={to.x}
            y2={to.y}
            stroke="var(--color-line-strong)"
            strokeWidth="1.25"
          />
        );
      })}
      {coords.map(node => (
        <g key={node.id}>
          <circle cx={node.x} cy={node.y} r="6" fill="var(--color-panel)" stroke={toneColor(node.status)} strokeWidth="1.75" />
          <text x={node.x} y={node.y + 19} textAnchor="middle" fill="var(--color-muted)" fontSize="10">
            {node.label.slice(0, 12)}
          </text>
        </g>
      ))}
    </svg>
  );
}

/** Two-column text rows, the shared shape for tables, key-values, candidates and comparisons. */
function CoverRows({ rows }: { rows: { label: string; value: ReactNode }[] }) {
  return (
    <div className="flex flex-col divide-y divide-line text-[11px] leading-[16px]">
      {rows.map((row, idx) => (
        <div key={idx} className="flex items-center justify-between gap-3 py-[5px] first:pt-0 last:pb-0">
          <span className="truncate text-muted">{row.label}</span>
          <span className="shrink-0 tabular-nums lining-nums text-fg">{row.value}</span>
        </div>
      ))}
    </div>
  );
}

export function CoverMiniVisual({ block }: { block: AnyBlock }) {
  const { t } = useTranslation('reports');
  const { resolveSliceLabel } = usePageLabels();
  const data = block.data;
  if (!data) return null;

  if (block.type === 'chart' || block.type === 'sparkline') {
    const raw = data as ChartBlockData;
    const kind = block.type === 'sparkline' ? 'line' : resolveChartKind(block, raw);
    if (kind === 'line' || kind === 'area') return <CoverSpark data={raw} />;
    if (kind === 'stacked_bar' || Boolean(raw.stack)) {
      const uniqueLabels: string[] = [];
      for (const c of raw.categories ?? []) {
        if (!uniqueLabels.includes(c.label)) uniqueLabels.push(c.label);
      }
      return (
        <div className="flex flex-col gap-1">
          <div className="h-[44px]">
            <MosaicStackedBar data={raw} />
          </div>
          {uniqueLabels.length >= 2 && (
            <div className="flex items-center justify-between gap-2 text-[10px] leading-[14px] tabular-nums lining-nums text-dim">
              <span className="truncate">{uniqueLabels[0]}</span>
              <span className="truncate">{uniqueLabels[uniqueLabels.length - 1]}</span>
            </div>
          )}
        </div>
      );
    }
    if (kind === 'bar') {
      const isTimeOrderedBar =
        raw.orientation === 'vertical' ||
        Boolean(raw.time_x) ||
        (raw.orientation !== 'horizontal' && raw.palette !== 'rank' && (raw.categories ?? []).some(c => typeof c.at === 'number'));
      if (isTimeOrderedBar) {
        const aggregated = aggregateBarCategories(raw.categories);
        return (
          <div className="flex flex-col gap-1">
            <div className="h-[44px]">
              <MosaicBars data={{ ...raw, orientation: 'vertical' }} showText={false} />
            </div>
            {aggregated.length >= 2 && (
              <div className="flex items-center justify-between gap-2 text-[10px] leading-[14px] tabular-nums lining-nums text-dim">
                <span className="truncate">{aggregated[0].label}</span>
                <span className="truncate">{aggregated[aggregated.length - 1].label}</span>
              </div>
            )}
          </div>
        );
      }
      const rows = aggregateBarCategories(raw.categories)
        .sort((a, b) => b.value - a.value)
        .slice(0, 3)
        .map(c => ({ label: c.label, value: c.value, display: formatMetricValue(c.value, c.unit || raw.unit) }));
      return <CoverBars rows={rows} />;
    }
    if (kind === 'pie' || kind === 'donut') {
      const parts = [...(raw.slices ?? [])]
        .sort((a, b) => b.value - a.value)
        .map(s => ({ label: resolveSliceLabel(s.key, s.label), value: s.value, color: SLICE_STATE_COLOR[s.key ?? ''] }));
      return <CoverSegments parts={parts} />;
    }
    if ((kind === 'gauge' || kind === 'progress') && raw.field) return <CoverMeter field={{ ...raw.field, unit: raw.field.unit || raw.unit }} />;
    if (kind === 'heatmap') {
      return (
        <div className="h-[60px]">
          <MosaicHeatmap data={raw} />
        </div>
      );
    }
    return (
      <div className="max-h-[76px] overflow-hidden">
        <PreviewChartSvg data={{ ...raw, kind }} compact />
      </div>
    );
  }

  if (block.type === 'topology') return <CoverMiniTopology data={data as TopologyBlockData} />;

  if (block.type === 'ranking') {
    const items = ((data as RankingBlockData).items ?? []).slice(0, 3);
    if (items.every(isValueRankingItem)) {
      return (
        <CoverBars
          rows={items.map(it => ({ label: it.label, value: it.value, display: formatMetricValue(it.value, it.unit) }))}
        />
      );
    }
    return (
      <CoverRows
        rows={(items as RcaCandidateItem[]).map(it => ({
          label: it.object || it.id || '—',
          value: (
            <span className={it.status === 'adopted' ? 'text-accent-fg' : 'text-dim'}>
              {t(
                `ranking.${it.status === 'adopted' ? 'adopted' : it.status === 'excluded' ? 'excluded' : 'undecided'}`,
              )}
            </span>
          ),
        }))}
      />
    );
  }

  if (block.type === 'scorecard') {
    const sc = data as ScorecardBlockData;
    const dims = (sc.dimensions ?? []).slice(0, 3);
    return (
      <div className="flex items-center gap-4">
        <div className="flex shrink-0 items-baseline gap-1">
          <span className="text-[26px] font-semibold leading-[30px] tracking-tight tabular-nums lining-nums text-fg">
            {sc.score === null || sc.score === undefined ? '—' : Math.round(sc.score)}
          </span>
          <span className="text-[11px] text-dim">{t('scorecard.outOf100')}</span>
        </div>
        <div className="flex min-w-0 flex-1 flex-col gap-[7px]">
          {dims.map(dim => {
            const hasScore = dim.score !== null && dim.score !== undefined && Number.isFinite(dim.score);
            return (
            <div key={dim.key} className="flex items-center gap-2 text-[11px] leading-[14px]">
              <span className="w-14 shrink-0 truncate text-dim">
                {t(`scorecard.dimensions.${dim.key}`, { defaultValue: dim.key })}
              </span>
              <span className="h-[5px] flex-1 overflow-hidden rounded-full bg-line">
                {hasScore && (
                  <span
                    className="block h-full rounded-full"
                    style={{
                      width: `${Math.max(0, Math.min(100, Math.round(dim.score!)))}%`,
                      background: CAT_COLORS[0],
                    }}
                  />
                )}
              </span>
            </div>
            );
          })}
        </div>
      </div>
    );
  }

  if (block.type === 'comparison') {
    const fmt = (field?: ResolvedField) =>
      typeof field?.value === 'number' ? formatMetricValue(field.value, field.unit) : formatPercentLiteral(String(field?.value ?? '—'));
    return (
      <CoverRows
        rows={((data as ComparisonBlockData).items ?? []).slice(0, 3).map(pair => ({
          label: pair.label_key ? t(pair.label_key, { defaultValue: pair.label ?? '' }) : (pair.label ?? ''),
          value: (
            <span className="flex items-center gap-1.5">
              <span className="text-dim">{fmt(pair.before)}</span>
              <span aria-hidden className="text-dim">→</span>
              <span className="font-semibold">{fmt(pair.after)}</span>
            </span>
          ),
        }))}
      />
    );
  }

  if (block.type === 'stats') return <CoverStats data={data as StatsBlockData} />;
  if (block.type === 'timeline') return <CoverTimelineStrip data={data as TimelineBlockData} />;

  if (block.type === 'table') {
    const tb = data as TableBlockData;
    const cols = (tb.columns ?? []).slice(0, 2);
    return (
      <CoverRows
        rows={(tb.rows ?? []).slice(0, 3).map(row => {
          const second = cols[1] ? row[cols[1].key] : undefined;
          return {
            label: String(row[cols[0].key] ?? '—'),
            value: !cols[1] ? '' : typeof second === 'number' ? formatMetricValue(second) : formatPercentLiteral(String(second ?? '—')),
          };
        })}
      />
    );
  }

  if (block.type === 'checklist') {
    const items = (data as ChecklistBlockData).items ?? [];
    const count = (result: string) => items.filter(item => item.result === result).length;
    const refutation = block.key === 'verification';
    return (
      <CoverSegments
        parts={[
          { label: t(refutation ? 'refutation.pass' : 'checklist.pass'), value: count('pass'), color: refutation ? 'var(--color-accent-fg)' : 'var(--color-ok)' },
          { label: t(refutation ? 'refutation.fail' : 'checklist.fail'), value: count('fail'), color: refutation ? 'var(--color-warn)' : 'var(--color-bad)' },
          {
            label: t(refutation ? 'refutation.unknown' : 'checklist.unknown'),
            value: items.length - count('pass') - count('fail'),
            color: 'var(--color-dim)',
          },
        ]}
      />
    );
  }

  if (block.type === 'kv') {
    return (
      <CoverRows
        rows={((data as KvBlockData).pairs ?? []).slice(0, 3).map(pair => {
          const rawVal = pair.field ? pair.field.value : pair.text;
          return {
            label: pair.label_key ? t(pair.label_key, { defaultValue: pair.key ?? '' }) : (pair.key ?? ''),
            value:
              rawVal === null || rawVal === undefined
                ? '—'
                : typeof rawVal === 'number'
                  ? formatMetricValue(rawVal, pair.field?.unit)
                  : formatPercentLiteral(String(rawVal)),
          };
        })}
      />
    );
  }

  return null;
}

/** The card shell shared by report and template cards: one surface that lifts on hover. */
export const reportCardClass = cx(
  'group relative flex flex-col overflow-hidden rounded-[12px] border border-line bg-panel',
  'transition-[border-color,box-shadow,transform] motion-base motion-reduce:transition-none',
  'motion-safe:hover:-translate-y-px hover:border-line-strong hover:shadow-[var(--shadow-float)]',
  'has-[h3_a:focus-visible]:border-accent-fg has-[button.report-card-hit:focus-visible]:border-accent-fg',
);

/**
 * The cover of a report or a template, shared by the gallery, the template library and the cards
 * in a conversation. One surface, no inner frames: a quiet line of context, the title, and one
 * visual drawn for this size. A report with nothing to draw gets more room for its conclusion
 * instead of a placeholder.
 */
export function CoverPreview({
  snapshot,
  cover,
  template,
  title,
  titleKey,
  titleTo,
  summary,
  summaryKey,
  object,
  templateLabel,
  partial,
  kind,
  example,
}: {
  snapshot?: PageSnapshot;
  cover?: CoverBlock[] | null;
  /** When provided, renders the template-library layout mosaic and enforces purpose summary. */
  template?: PageTemplate;
  title?: string;
  titleKey?: string;
  titleTo?: string;
  summary?: string;
  summaryKey?: string;
  object?: string;
  templateLabel?: string;
  partial?: boolean;
  kind?: PageKind | string;
  example?: boolean;
}) {
  const { t } = useTranslation('reports');

  const resolvedTitle =
    (snapshot?.header?.title_key
      ? t(snapshot.header.title_key, { defaultValue: snapshot.header.title ?? '' })
      : snapshot?.header?.title) ||
    (titleKey ? t(titleKey, { defaultValue: title ?? '' }) : title) ||
    templateLabel ||
    (kind ? t(`kinds.${kind}`, { defaultValue: String(kind) }) : '');

  const rawSummary =
    (summaryKey ? t(summaryKey, { defaultValue: summary ?? '' }) : summary) ||
    (snapshot?.header?.summary_key
      ? t(snapshot.header.summary_key, { defaultValue: snapshot.header.summary ?? '' })
      : snapshot?.header?.summary) ||
    '';
  const resolvedSummary = cleanCoverSummary(rawSummary);

  // Template library cards display the template's real layout mosaic + purpose summary (never sample conclusion).
  if (template) {
    const purposeNote = resolvedSummary && resolvedSummary.trim() !== resolvedTitle.trim() ? resolvedSummary : '';
    return (
      <div className="relative flex w-full flex-col p-3.5 text-left">
        <CoverMosaic template={template} snapshot={snapshot} />
        <div className="mt-3 min-w-0">
          {(templateLabel || example) && (
            <div className="mb-1 flex items-center justify-between gap-2 text-[11px] leading-[16px] text-dim">
              <span className="truncate">{templateLabel ?? ''}</span>
              {example && <span className="shrink-0">{t('templates.exampleBadge')}</span>}
            </div>
          )}
          <h3 className="m-0 line-clamp-1 text-[14px] font-semibold leading-[20px] text-fg">
            {resolvedTitle}
          </h3>
          {purposeNote && (
            <p className="m-0 mt-1 line-clamp-1 text-[12px] leading-[18px] text-muted">
              {purposeNote}
            </p>
          )}
        </div>
      </div>
    );
  }

  const { conclusion, primaryVisual } = pickCoverBlocks(snapshot, cover);
  const note = conclusion || resolvedSummary;
  // Investigation reports often repeat the headline as the summary; show it once.
  const headlineNote = note && note.trim() !== resolvedTitle.trim() ? note : '';

  const trimmedTitle = resolvedTitle.trim();
  const trimmedObject = (object ?? '').trim();
  const kindLabel = kind ? t(`kinds.${kind}`, { defaultValue: '' }).trim() : '';
  const trimmedTemplate = (templateLabel ?? '').trim();
  const eyebrowParts = [
    trimmedObject && trimmedObject !== trimmedTitle ? trimmedObject : '',
    kindLabel && kindLabel !== trimmedTitle ? kindLabel : '',
    trimmedTemplate && trimmedTemplate !== trimmedTitle ? trimmedTemplate : '',
  ].filter((part, idx, arr) => Boolean(part) && arr.indexOf(part) === idx);
  const hasLeadingObject = Boolean(trimmedObject && eyebrowParts[0] === trimmedObject);

  return (
    <div className={cx('relative flex w-full flex-col p-4 text-left', primaryVisual ? 'h-[200px]' : 'min-h-[148px] flex-1')}>
      {(eyebrowParts.length > 0 || example || partial) && (
        <div className="mb-2 flex items-center justify-between gap-2 text-[11px] leading-[16px]">
          <span className="min-w-0 truncate text-dim" title={eyebrowParts.join(' · ') || undefined}>
            {hasLeadingObject ? (
              <>
                <span className="font-medium text-muted">{eyebrowParts[0]}</span>
                {eyebrowParts.length > 1 && ` · ${eyebrowParts.slice(1).join(' · ')}`}
              </>
            ) : (
              eyebrowParts.join(' · ')
            )}
          </span>
          {(example || partial) && (
            <span className="flex shrink-0 items-center gap-1.5">
              {example && <span className="text-dim">{t('templates.exampleBadge')}</span>}
              {partial && (
                <Tooltip content={t('detail.partialNotice')}>
                  <span tabIndex={0} className="relative z-10 inline-flex shrink-0 rounded outline-offset-2">
                    <Badge tone="warn">{t('gallery.partialBadge')}</Badge>
                  </span>
                </Tooltip>
              )}
            </span>
          )}
        </div>
      )}

      <h3 className="m-0 line-clamp-2 text-[15px] font-semibold leading-[22px] text-fg">
        {titleTo ? (
          <Link
            to={titleTo}
            className="text-inherit no-underline after:absolute after:inset-0 focus-visible:outline-none"
          >
            {resolvedTitle}
          </Link>
        ) : (
          resolvedTitle
        )}
      </h3>

      {headlineNote && (
        <p
          className={cx(
            'm-0 mt-1.5 text-[12px] leading-[18px] text-muted',
            primaryVisual ? 'line-clamp-1' : 'line-clamp-4',
          )}
        >
          {headlineNote}
        </p>
      )}

      {primaryVisual && (
        <div className="mt-auto pt-3">
          <CoverMiniVisual block={primaryVisual} />
        </div>
      )}
    </div>
  );
}
