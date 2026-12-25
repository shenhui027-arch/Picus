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
  ChartBlockData,
  ChecklistBlockData,
  ComparisonBlockData,
  CoverBlock,
  KvBlockData,
  PageKind,
  PageSnapshot,
  PageTemplate,
  RankingBlockData,
  RcaCandidateItem,
  ResolvedField,
  ScorecardBlockData,
  StatsBlockData,
  TableBlockData,
  TimelineBlockData,
  TopologyBlockData,
  VisualCanvasBlockData,
} from '../types';
import { inferStepMs, insertGapNulls, resolveLineSeriesVisuals, type ChartBlockDataExt } from '../../../ui/chart/buildOption';
import { GaugeBar } from './chart/GaugeBar';
import { PreviewChartSvg } from './chart/PreviewChartSvg';
import {
  type AnyBlock,
  cleanCoverSummary,
  svgTheme,
  CAT_COLORS,
  SLICE_STATE_COLOR,
  isValueRankingItem,
  hasNumber,
  resolveChartKind,
  pickCoverBlocks,
  timelineTone,
} from './coverBlocks';
import { MosaicStackedBar, aggregateBarCategories, MosaicBars, MosaicHeatmap, CoverMosaic } from './CoverMosaic';

export { cleanCoverSummary, pickCoverBlocks } from './coverBlocks';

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
    <div className="flex min-w-0 flex-col divide-y divide-line overflow-hidden text-[11px] leading-[16px]">
      {rows.map((row, idx) => {
        const labelText = row.label.trim();
        const hasLabel = labelText.length > 0;
        const hasValue = row.value !== '' && row.value !== null && row.value !== undefined;
        const valueTitle = typeof row.value === 'string' ? row.value : undefined;
        return (
          <div key={idx} className="flex min-w-0 items-center justify-between gap-2 py-[5px] first:pt-0 last:pb-0">
            {hasLabel && (
              <span className={cx('min-w-0 truncate text-muted', hasValue ? 'flex-1' : 'w-full')} title={labelText}>
                {labelText}
              </span>
            )}
            {hasValue && (
              <span
                className={cx(
                  'min-w-0 truncate tabular-nums lining-nums text-fg',
                  hasLabel ? 'max-w-[68%] shrink-0 text-right' : 'flex-1 text-left',
                )}
                title={valueTitle}
              >
                {row.value}
              </span>
            )}
          </div>
        );
      })}
    </div>
  );
}

/** Compact VisualCanvas mini-preview: padded card with clean truncation and zero edge slicing. */
function CoverVisualCanvas({
  title,
  subtitle,
  caption,
  notes,
}: {
  title?: string;
  subtitle?: string;
  caption?: string;
  notes?: { field: string; value: string }[];
}) {
  const headline = title?.trim() || '';
  const textLines = [subtitle?.trim(), caption?.trim()].filter((v): v is string => Boolean(v));
  const cleanNotes = (notes ?? [])
    .map(n => ({ field: n.field.trim(), value: n.value.trim() }))
    .filter(n => n.field && n.value)
    .slice(0, 2);

  if (!headline && textLines.length === 0 && cleanNotes.length === 0) return null;

  return (
    <div
      data-cover-visual-canvas=""
      className="flex min-w-0 flex-col gap-1 overflow-hidden rounded-md border border-line/80 bg-panel-2/45 px-2.5 py-1.5 text-[11px] leading-[16px]"
    >
      {headline && (
        <div className="min-w-0 truncate font-medium text-fg" title={headline}>
          {headline}
        </div>
      )}
      {textLines.length > 0 ? (
        textLines.slice(0, headline ? 2 : 3).map((line, idx) => (
          <div
            key={idx}
            className={cx(
              'min-w-0 truncate',
              idx === 0 && !headline ? 'font-medium text-fg' : 'text-muted',
            )}
            title={line}
          >
            {line}
          </div>
        ))
      ) : cleanNotes.length > 0 ? (
        cleanNotes.map((note, idx) => (
          <div key={idx} className="flex min-w-0 items-center justify-between gap-2">
            <span className="min-w-0 flex-1 truncate text-dim" title={note.field}>
              {note.field}
            </span>
            <span className="min-w-0 max-w-[65%] shrink-0 truncate text-right font-medium text-fg" title={note.value}>
              {note.value}
            </span>
          </div>
        ))
      ) : null}
    </div>
  );
}

/** Detects legacy frozen VisualCanvas summary tables (`columns: [field, value]`, `rows: title/subtitle/caption`). */
function extractVisualCanvasSummaryTable(tb: TableBlockData): {
  title?: string;
  subtitle?: string;
  caption?: string;
} | null {
  const cols = tb.columns ?? [];
  const rows = tb.rows ?? [];
  if (cols.length !== 2 || rows.length === 0 || rows.length > 3) return null;
  const isFieldVal =
    (cols[0].label ?? cols[0].key).trim().toLowerCase() === 'field' &&
    (cols[1].label ?? cols[1].key).trim().toLowerCase() === 'value';
  const figureComp =
    typeof tb.figure === 'object' && tb.figure !== null && 'component' in tb.figure
      ? String((tb.figure as { component?: unknown }).component ?? '')
      : '';
  if (!isFieldVal && figureComp !== 'VisualCanvas') return null;

  const allowed = new Set(['title', 'subtitle', 'caption']);
  const out: { title?: string; subtitle?: string; caption?: string } = {};
  for (const row of rows) {
    const k = String(row[cols[0].key] ?? '').trim().toLowerCase();
    const v = String(row[cols[1].key] ?? '').trim();
    if (!allowed.has(k)) return null;
    if (k === 'title' && v) out.title = v;
    if (k === 'subtitle' && v) out.subtitle = v;
    if (k === 'caption' && v) out.caption = v;
  }
  return out.title || out.subtitle || out.caption ? out : null;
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
    if (kind === 'gauge' || kind === 'progress') return <GaugeBar data={raw} compact />;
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

  if (block.type === 'visual_canvas') {
    const vc = data as VisualCanvasBlockData;
    const blockHeading = block.title?.trim() ?? '';
    const title = vc.title?.trim() && vc.title.trim() !== blockHeading ? vc.title.trim() : undefined;
    const fallbackNotes =
      !vc.summary_notes?.length && vc.columns?.length === 2 && vc.rows?.length
        ? vc.rows
            .slice(0, 2)
            .map(row => ({
              field: String(row[vc.columns![0].key] ?? '').trim(),
              value: String(row[vc.columns![1].key] ?? '').trim(),
            }))
            .filter(n => n.field && n.value)
        : undefined;
    return (
      <CoverVisualCanvas
        title={title}
        subtitle={vc.subtitle}
        caption={vc.caption}
        notes={vc.summary_notes?.length ? vc.summary_notes : fallbackNotes}
      />
    );
  }

  if (block.type === 'table') {
    const tb = data as TableBlockData;
    const vcSummary = extractVisualCanvasSummaryTable(tb);
    if (vcSummary) {
      const blockHeading = block.title?.trim() ?? '';
      const hasDetail = Boolean(vcSummary.subtitle || vcSummary.caption);
      const title =
        vcSummary.title && (vcSummary.title !== blockHeading || !hasDetail)
          ? vcSummary.title
          : undefined;
      return <CoverVisualCanvas title={title} subtitle={vcSummary.subtitle} caption={vcSummary.caption} />;
    }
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
