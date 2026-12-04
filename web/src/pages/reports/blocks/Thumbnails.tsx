import { useId, useMemo, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatDateTime } from '../../../lib/format';
import { useTimezone } from '../../../lib/session';
import { cx } from '../../../ui/cx';
import { formatMetricValue, splitMetricValue } from '../format';
import { usePageLabels } from '../labels';
import type {
  CalloutBlockData,
  ChartBlockData,
  ChartKind,
  ChecklistBlockData,
  ComparisonBlockData,
  CoverBlock,
  KvBlockData,
  PageKind,
  PageSnapshot,
  RankingBlockData,
  RcaCandidateItem,
  ResolvedBlock,
  ResolvedField,
  ScorecardBlockData,
  StatsBlockData,
  TableBlockData,
  TextBlockData,
  TimelineBlockData,
  TopologyBlockData,
  ValueRankingItem,
} from '../types';
import { inferStepMs, insertGapNulls, resolveLineSeriesVisuals, type ChartBlockDataExt } from './chart/buildOption';
import { PreviewChartSvg } from './chart/PreviewChartSvg';
import { reportChartTheme } from './chart/reportChartTheme';

type AnyBlock = ResolvedBlock | CoverBlock;

function cleanCoverSummary(raw: string): string {
  return raw
    .replace(/\{\{[^}]+\}\}/g, '')
    .replace(/\{[a-zA-Z0-9_.-]+\}/g, '')
    .replace(/\s+/g, ' ')
    .trim();
}

const CAT_COLORS = [
  'var(--chart-cat-1)',
  'var(--chart-cat-2)',
  'var(--chart-cat-3)',
  'var(--chart-cat-4)',
  'var(--chart-cat-5)',
] as const;

/** Slices that are states (inspection results) keep their state colour; the rest take chart colours. */
const SLICE_STATE_COLOR: Record<string, string | undefined> = {
  pass: 'var(--color-ok)',
  passed: 'var(--color-ok)',
  warn: 'var(--color-warn)',
  fail: 'var(--color-bad)',
  failed: 'var(--color-bad)',
  nodata: 'var(--color-dim)',
  high: 'var(--color-bad)',
  medium: 'var(--color-warn)',
  low: 'var(--color-info)',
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

function pickCoverBlocks(snapshot?: PageSnapshot, cover?: CoverBlock[] | null) {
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

/* ---------- Mini visuals: drawn for the cover's size, no axes, no frames ---------- */

const SPARK_W = 280;
const SPARK_H = 44;

/** Line / area series as a bare sparkline with the latest value of each series underneath. */
function CoverSpark({ data }: { data: ChartBlockDataExt }) {
  const gradientId = useId();
  const visuals = useMemo(() => resolveLineSeriesVisuals(data, reportChartTheme('screen-dark')), [data]);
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

  let colorCursor = 0;
  const paths = series.map((s, idx) => {
    const visual = visuals[idx];
    const [lo, hi] = rangeByUnit.get(visual?.unit ?? '') ?? [0, 1];
    const floor = lo >= 0 && lo < hi * 0.6 ? 0 : lo;
    const span = hi - floor || 1;
    const isContext = visual?.role === 'previous' || visual?.role === 'baseline';
    const color = isContext ? 'var(--color-dim)' : CAT_COLORS[colorCursor++ % CAT_COLORS.length];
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

  return (
    <div className="flex flex-col gap-1.5">
      <svg
        viewBox={`0 0 ${SPARK_W} ${SPARK_H}`}
        preserveAspectRatio="none"
        className="block h-[44px] w-full overflow-visible"
        aria-hidden="true"
      >
        <defs>
          <linearGradient id={gradientId} x1="0" y1="0" x2="0" y2="1">
            <stop offset="0%" stopColor={paths[0]?.color} stopOpacity="0.22" />
            <stop offset="100%" stopColor={paths[0]?.color} stopOpacity="0" />
          </linearGradient>
        </defs>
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
      </svg>
      <div className="flex min-w-0 items-center gap-3 text-[11px] leading-[16px]">
        {paths.slice(0, 2).map((p, idx) => (
          <span key={idx} className="flex min-w-0 items-center gap-1.5">
            <span aria-hidden className="h-[2px] w-2.5 shrink-0 rounded-full" style={{ background: p.color }} />
            <span className="truncate text-dim">{p.visual?.name}</span>
            {p.visual?.lastValue !== null && p.visual?.lastValue !== undefined && (
              <span className="shrink-0 font-medium tabular-nums lining-nums text-fg">
                {formatMetricValue(p.visual.lastValue, p.visual.unit)}
              </span>
            )}
          </span>
        ))}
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
      <div className="flex min-w-0 items-center gap-3 overflow-hidden text-[11px] leading-[16px]">
        {shown.slice(0, 3).map((part, idx) => (
          <span key={idx} className="flex min-w-0 items-center gap-1.5">
            <span aria-hidden className="size-1.5 shrink-0 rounded-full" style={{ background: colorOf(idx) }} />
            <span className="truncate text-dim">{part.label}</span>
            <span className="shrink-0 font-medium tabular-nums lining-nums text-fg">
              {`${Math.round((part.value / total) * 100)}%`}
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
    <div className="flex flex-col gap-2">
      <div className="flex items-center gap-1.5 text-[11px] leading-[16px]">
        <span aria-hidden className="size-1.5 shrink-0 rounded-full" style={{ background: timelineTone(lead.kind) }} />
        <span className="shrink-0 tabular-nums lining-nums text-muted">{clock(lead.at)}</span>
        <span className="truncate text-fg">{resolveTimelineEvent(lead)}</span>
      </div>
      <div className="relative h-3">
        <span aria-hidden className="absolute inset-x-0 top-1/2 h-px -translate-y-1/2 bg-line-strong" />
        {events.map((ev, idx) => (
          <span
            key={idx}
            aria-hidden
            className="absolute top-1/2 size-[7px] -translate-x-1/2 -translate-y-1/2 rounded-full ring-2 ring-panel"
            style={{
              left: `${end === start ? 50 : 1.5 + ((ev.at - start) / span) * 97}%`,
              background: timelineTone(ev.kind),
            }}
          />
        ))}
      </div>
      <div className="flex items-center justify-between text-[11px] leading-[14px] tabular-nums lining-nums text-dim">
        <span>{clock(start)}</span>
        {end !== start && <span>{clock(end)}</span>}
      </div>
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
        const tone = item.compare?.tone === 'bad' ? 'text-bad' : item.compare?.tone === 'ok' ? 'text-ok' : 'text-fg';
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

function CoverMiniVisual({ block }: { block: AnyBlock }) {
  const { t } = useTranslation('reports');
  const { resolveSliceLabel } = usePageLabels();
  const data = block.data;
  if (!data) return null;

  if (block.type === 'chart' || block.type === 'sparkline') {
    const raw = data as ChartBlockData;
    const kind = block.type === 'sparkline' ? 'line' : resolveChartKind(block, raw);
    if (kind === 'line' || kind === 'area') return <CoverSpark data={raw} />;
    if (kind === 'bar' || kind === 'stacked_bar') {
      const rows = [...(raw.categories ?? [])]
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
    if ((kind === 'gauge' || kind === 'progress') && raw.field) return <CoverMeter field={raw.field} />;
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
            <span className={it.status === 'adopted' ? 'text-ok' : 'text-dim'}>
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
          {dims.map(dim => (
            <div key={dim.key} className="flex items-center gap-2 text-[11px] leading-[14px]">
              <span className="w-14 shrink-0 truncate text-dim">
                {t(`scorecard.dimensions.${dim.key}`, { defaultValue: dim.key })}
              </span>
              <span className="h-[5px] flex-1 overflow-hidden rounded-full bg-line">
                <span
                  className="block h-full rounded-full"
                  style={{
                    width: `${Math.max(4, Math.min(100, Math.round(dim.score ?? 0)))}%`,
                    background: CAT_COLORS[0],
                  }}
                />
              </span>
            </div>
          ))}
        </div>
      </div>
    );
  }

  if (block.type === 'comparison') {
    const fmt = (field?: ResolvedField) =>
      typeof field?.value === 'number' ? formatMetricValue(field.value, field.unit) : String(field?.value ?? '—');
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
            value: !cols[1] ? '' : typeof second === 'number' ? formatMetricValue(second) : String(second ?? '—'),
          };
        })}
      />
    );
  }

  if (block.type === 'checklist') {
    const items = (data as ChecklistBlockData).items ?? [];
    const count = (result: string) => items.filter(item => item.result === result).length;
    return (
      <CoverSegments
        parts={[
          { label: t('checklist.pass'), value: count('pass'), color: 'var(--color-ok)' },
          { label: t('checklist.fail'), value: count('fail'), color: 'var(--color-bad)' },
          {
            label: t('checklist.unknown'),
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
                  : String(rawVal),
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
  'hover:-translate-y-px hover:border-line-strong hover:shadow-[0_12px_32px_-16px_rgba(0,0,0,0.55)]',
  'has-[h3_a:focus-visible]:border-accent-fg has-[button.report-card-hit:focus-visible]:border-accent-fg',
);

/** Secondary actions stay out of the way until the card is hovered or focused; always shown on touch. */
export const cardActionsClass = cx(
  'flex shrink-0 items-center gap-0.5 opacity-0 transition-opacity motion-fast',
  'group-hover:opacity-100 group-focus-within:opacity-100 [@media(hover:none)]:opacity-100',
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

  const { conclusion, primaryVisual } = pickCoverBlocks(snapshot, cover);
  const note = conclusion || resolvedSummary;
  // Investigation reports often repeat the headline as the summary; show it once.
  const headlineNote = note && note.trim() !== resolvedTitle.trim() ? note : '';

  const eyebrowParts = [
    kind ? t(`kinds.${kind}`, { defaultValue: '' }) : '',
    templateLabel && templateLabel !== resolvedTitle ? templateLabel : '',
    object && object !== resolvedTitle ? object : '',
  ].filter((part, idx, arr) => Boolean(part) && arr.indexOf(part) === idx);

  return (
    <div className={cx('relative flex w-full flex-col p-4 text-left', primaryVisual ? 'h-[200px]' : 'min-h-[148px] flex-1')}>
      {(eyebrowParts.length > 0 || example || partial) && (
        <div className="mb-2 flex items-center justify-between gap-2 text-[11px] leading-[16px]">
          <span className="min-w-0 truncate text-dim">{eyebrowParts.join(' · ')}</span>
          {(example || partial) && (
            <span className="flex shrink-0 items-center gap-1.5">
              {example && <span className="text-dim">{t('templates.exampleBadge')}</span>}
              {partial && (
                <span className="rounded bg-warn-soft px-1.5 py-px font-medium text-warn">
                  {t('gallery.partialBadge')}
                </span>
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
