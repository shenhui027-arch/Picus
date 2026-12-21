import { useId, useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { cx } from '../../../ui/cx';
import { formatMetricValue, formatPercentLiteral, splitMetricValue } from '../format';
import { usePageLabels } from '../labels';
import type {
  ActionListBlockData,
  BlockWidth,
  ChartBlockData,
  ChecklistBlockData,
  ComparisonBlockData,
  EvidenceBlockData,
  KvBlockData,
  LogExcerptBlockData,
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
  TimelineBlockData,
  TopologyBlockData,
  WaterfallBlockData,
} from '../types';
import { inferStepMs, insertGapNulls, resolveLineSeriesVisuals, type ChartBlockDataExt } from '../../../ui/chart/buildOption';
import { topologyShape } from './dashLayout';
import { buildPhaseTimeline, hasPhaseTimeline, type PostmortemPhase } from './phaseModel';
import {
  svgTheme,
  CAT_COLORS,
  SEQ_COLORS,
  SLICE_STATE_COLOR,
  isValueRankingItem,
  hasNumber,
  resolveChartKind,
  timelineTone,
} from './coverBlocks';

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

export function MosaicStackedBar({ data }: { data: ChartBlockData }) {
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

export function aggregateBarCategories(categories: ChartBlockData['categories']) {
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

export function MosaicBars({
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

export function MosaicHeatmap({ data }: { data: ChartBlockData }) {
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

export function CoverMosaic({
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
