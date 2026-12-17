import { ChartLine, ChartPie, MousePointer2, Table } from 'lucide-react';
import { Suspense, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { lazyRetry as lazy } from '../../../app/ErrorBoundary';
import { chartRanges, snapshotSeriesName, SnapshotNote, type Snapshot } from './evidence';
import { exactReading, reportUnit } from './format';
import { Button, Donut, IconButton, Tooltip } from '../../../ui';
import { formatClock, formatDateTime } from '../../../lib/format';
import { useA2uiReply } from './context';
import { useSource } from './source';
import { sampleRange, sampleTimes } from './chartRange';
import { formatShare } from '../../../ui/MiniCharts';
import { formatMetricValue } from '../../reports/format';
import { ChartDataTable } from '../../reports/blocks/chart/ChartDataTable';
import { ChartSkeleton } from '../../../ui/ChartSkeleton';
import type { ChartBlockData, ChartKind, ChartPoint, ChartSankeyLink, ResolvedField } from '../../reports/types';
import type { RangeSeries } from '../../telemetry/metricsApi';

// The report pages' chart renderer: the same ECharts look, legend and table toggle.
const ChartBlock = lazy(() => import('../../reports/blocks/chart/ChartBlock'));

export const chartKinds = ['line', 'area', 'bar', 'stacked_bar', 'pie', 'donut', 'gauge', 'progress', 'heatmap', 'scatter', 'sankey'] as const;

export interface ChartItem {
  label: string;
  value: number;
  series?: string;
}

export interface ChartProps {
  kind: (typeof chartKinds)[number];
  title?: string;
  unit?: string;
  query?: string;
  range?: keyof typeof chartRanges;
  legend?: string;
  items?: ChartItem[];
  value?: number;
  points?: ChartPoint[];
  links?: ChartSankeyLink[];
}

/** Heatmap columns a query is averaged into, at most; each is a whole number of clock minutes. */
const heatColumns = 18;
const heatSteps = [1, 2, 5, 10, 15, 30, 60, 120, 180, 360, 720, 1440].map(m => m * 60_000);

/** One row per series, the window cut into columns, each cell the mean of its samples. */
function heatPoints(named: { name: string; points: [number, number | null][] }[]): ChartPoint[] {
  const times = named.flatMap(s => s.points.map(p => p[0]));
  if (times.length === 0) return [];
  const span = Math.max(...times) - Math.min(...times);
  const width = heatSteps.find(step => span / step <= heatColumns) ?? heatSteps[heatSteps.length - 1];
  // Columns start on the clock (on the hour for hour-wide ones), so the axis reads 20:00, 22:00.
  const start = Math.floor(Math.min(...times) / width) * width;
  const last = Math.floor((Math.max(...times) - start) / width);
  return named.flatMap(s => {
    const cells = new Map<number, { sum: number; n: number }>();
    for (const [t, v] of s.points) {
      if (v === null) continue;
      const column = Math.min(last, Math.floor((t - start) / width));
      const cell = cells.get(column) ?? { sum: 0, n: 0 };
      cell.sum += v;
      cell.n += 1;
      cells.set(column, cell);
    }
    return [...cells].sort((a, b) => a[0] - b[0]).map(([column, cell]) => ({ x: Math.round(start + column * width), y: s.name, value: cell.sum / cell.n }));
  });
}

export const lastValue = (points: [number, number | null][]): number | null => {
  for (let i = points.length - 1; i >= 0; i -= 1) if (points[i][1] !== null) return points[i][1];
  return null;
};

/** What the report renderer takes, from the chart's own items or value, or from the series its query returned. */
export function chartData(props: ChartProps, series: RangeSeries[] | null, window?: [number, number]): ChartBlockData | null {
  const { kind } = props;
  const unit = reportUnit(props.unit, kind === 'gauge' || kind === 'progress');
  const named = (series ?? []).map(s => ({ name: snapshotSeriesName(props.legend ?? '', s.labels), points: s.points }));
  if (kind === 'scatter') return props.points?.length ? { kind, unit, points: props.points } : null;
  if (kind === 'sankey') return props.links?.length ? { kind, unit, links: props.links } : null;
  if (kind === 'heatmap') {
    if (props.points?.length) return { kind, unit, points: props.points };
    const points = heatPoints(named);
    return points.length ? { kind, unit, time_x: true, points } : null;
  }
  if (kind === 'line' || kind === 'area') {
    if (named.length === 0) return null;
    return { kind, unit, time_x: true, window, series: named.map(s => ({ label: s.name, points: s.points, unit })) };
  }
  const items: ChartItem[] = props.items?.length
    ? props.items
    : named.flatMap(s => {
        const value = lastValue(s.points);
        return value === null ? [] : [{ label: s.name, value }];
      });
  if (kind === 'gauge' || kind === 'progress') {
    const value = props.value ?? (items.length === 1 ? items[0].value : undefined);
    if (value === undefined) return null;
    const field: ResolvedField = { ref: 'a2ui', pick: 'value', value, unit, state: 'ok', label: props.title };
    return { kind, unit, field };
  }
  if (items.length === 0) return null;
  if (kind === 'pie' || kind === 'donut') return { kind, unit, slices: items.map(item => ({ label: item.label, value: item.value, unit })) };
  return { kind: kind as ChartKind, unit, stack: kind === 'stacked_bar', categories: items.map(item => ({ label: item.label, value: item.value, series: item.series, unit })) };
}

const categoryColors = ['accent-fg', 'info', 'ok', 'warn', 'bad', 'dim'];
const statusColors = new Map([
  ['ok', 'ok'], ['degraded', 'warn'], ['down', 'bad'], ['idle', 'dim'], ['traffic_unknown', 'accent-fg'],
]);

/** A requested donut keeps every category visible, including small failure counts. */
function DonutFigure({ title, data }: { title?: string; data: ChartBlockData }) {
  const { t } = useTranslation('reports');
  const [table, setTable] = useState(false);
  const [hover, setHover] = useState<number | null>(null);
  const [focus, setFocus] = useState<number | null>(null);
  const active = hover ?? focus;
  const segments = (data.slices ?? []).map(({ label, value }, index) => {
    const name = label || String(index + 1);
    const ink = statusColors.get(name) ?? categoryColors[index % categoryColors.length];
    return { label: name, value, color: `var(--color-${ink})` };
  });
  const total = segments.reduce((sum, item) => sum + item.value, 0);
  const valid = total > 0 && Number.isFinite(total) && segments.every(item => item.value >= 0);
  const selected = active === null ? undefined : segments[active];
  const center = selected ? formatShare(selected.value, total) : formatMetricValue(total, data.unit);
  const highlighted = selected ? segments.map(item => item === selected ? item : {
    ...item, color: `color-mix(in srgb, ${item.color} 30%, transparent)`,
  }) : segments;

  return (
    <>
      <figcaption className="flex min-w-0 items-center justify-between gap-2 text-[13px] font-medium text-fg">
        <span className="[overflow-wrap:anywhere]">{title || t('chart.kinds.donut')}</span>
        {valid && (
          <IconButton label={table ? t('chart.showChart') : t('chart.showTable')} aria-pressed={table} onClick={() => setTable(!table)}>
            {table ? <ChartPie size={15} /> : <Table size={15} />}
          </IconButton>
        )}
      </figcaption>
      {table || !valid ? <ChartDataTable data={data} /> : (
        <div className="@container">
          <div className="mx-auto flex max-w-xl flex-col items-center gap-4 py-2 @min-[25rem]:flex-row @min-[25rem]:gap-8">
            <Donut segments={highlighted} size={148} thickness={18}
              center={center.length <= 10 ? <span className={center.length > 7 ? 'text-sm' : 'text-lg'}>{center}</span> : undefined} />
            <ul className="grid max-h-64 w-full min-w-0 grid-cols-[minmax(0,1fr)_auto_auto] gap-x-4 overflow-y-auto text-[13px] tabular-nums">
              {segments.map(({ label, value, color }, index) => (
                <Tooltip key={index} content={<span className="[overflow-wrap:anywhere]">{label} · {exactReading(value, data.unit)} · {formatShare(value, total)}</span>}>
                  <li tabIndex={0} className="col-span-full grid min-h-8 grid-cols-subgrid items-center gap-x-4 rounded border-b border-line last:border-none hover:bg-panel-2/50 focus-visible:bg-panel-2/50 focus-visible:outline-offset-[-2px]"
                    onPointerEnter={() => setHover(index)} onPointerLeave={() => setHover(null)}
                    onFocus={() => { setHover(null); setFocus(index); }} onBlur={() => setFocus(null)}
                    onKeyDown={e => { if (e.key === 'Escape') { setHover(null); setFocus(null); } }}
                  >
                    <span className="flex min-w-0 items-center gap-2 [overflow-wrap:anywhere]">
                      <span aria-hidden className="size-2.5 shrink-0 rounded-sm" style={{ backgroundColor: color }} />
                      {label}
                    </span>
                    <span className="text-right font-medium">{formatMetricValue(value, data.unit)}</span>
                    <span className="text-right text-muted">{formatShare(value, total)}</span>
                  </li>
                </Tooltip>
              ))}
            </ul>
          </div>
        </div>
      )}
    </>
  );
}

export function ChartView({ evidence, componentId = '', ...props }: ChartProps & { evidence?: Snapshot; componentId?: string }) {
  const { t } = useTranslation('assistant');
  const source = useSource(componentId);
  const { messageId, selection, onSelect, timezone } = useA2uiReply();
  const [editing, setEditing] = useState(false);
  const [table, setTable] = useState(false);
  const [empty, setEmpty] = useState(false);
  const times = evidence && (props.kind === 'line' || props.kind === 'area') && source && messageId && onSelect
    ? sampleTimes(evidence) : [];
  const ref = selection?.ref;
  const range: [number, number] | undefined = ref?.kind === 'chart' && ref.message_id === messageId
    && ref.step_id === source?.step_id && ref.component_id === source.component_id
    && ref.from_ms !== undefined && ref.to_ms !== undefined ? [ref.from_ms, ref.to_ms] : undefined;
  const time = (ms: number) => formatDateTime(ms, timezone, { dateStyle: 'short', timeStyle: 'medium' });
  function select(from: number, to: number) {
    if (!source || !messageId || !onSelect) return;
    const span = sampleRange(times, from, to);
    setEmpty(!span);
    if (!span) {
      if (range) onSelect(null);
      return;
    }
    const [from_ms, to_ms] = span;
    const date = (at: number) => formatDateTime(at, timezone, { dateStyle: 'short' });
    const end = date(from_ms) === date(to_ms) ? formatClock(to_ms, timezone) : time(to_ms);
    const detail = from_ms === to_ms ? time(from_ms) : time(from_ms) + ' – ' + end;
    onSelect({
      ref: { ...source, kind: 'chart', message_id: messageId, from_ms, to_ms },
      label: props.title || t('a2ui.period.title'),
      detail,
    });
    setEditing(false);
  }
  const data = chartData(props, evidence?.items ?? null, evidence && [evidence.start * 1000, evidence.end * 1000]);
  return (
    <figure className="m-0 flex min-w-[min(16rem,100%)] flex-none [a2ui-basic-row>*>&]:flex-[1_1_16rem] flex-col gap-1.5 rounded-xl border border-panel-2 bg-bg/45 px-3 py-2.5">
      {data?.kind === 'donut' ? <DonutFigure title={props.title} data={data} /> : (
        <>
          {(props.title || times.length > 0) && <figcaption className="flex flex-wrap items-center justify-between gap-1 text-[13px] font-medium text-fg">
            <span className="[overflow-wrap:anywhere]">{props.title || t('a2ui.period.title')}</span>
            {times.length > 0 && <span className="inline-flex items-center gap-1">
              <IconButton label={t('a2ui.period.choose')} aria-expanded={editing}
                onClick={() => setEditing(!editing)}><MousePointer2 size={15} aria-hidden /></IconButton>
              <IconButton label={t(table ? 'reports:chart.showChart' : 'reports:chart.showTable')} aria-pressed={table} onClick={() => setTable(!table)}>
                {table ? <ChartLine size={15} /> : <Table size={15} />}
              </IconButton>
            </span>}
          </figcaption>}
          {editing && times.length > 0 && <form className="flex flex-wrap items-center gap-2 text-xs" onSubmit={e => {
            e.preventDefault();
            const values = new FormData(e.currentTarget);
            select(Number(values.get('from')), Number(values.get('to')));
          }}>
            {(['from', 'to'] as const).map((name, index) => (
              <label key={name} className="flex items-center gap-1 text-muted">{t(`a2ui.period.${name}`)}
                <select name={name} defaultValue={range?.[index] ?? times[index ? times.length - 1 : 0]}
                  className="rounded border border-line bg-panel px-1 py-1 text-fg tabular-nums">
                  {times.map(ms => <option key={ms} value={ms}>{time(ms)}</option>)}
                </select>
              </label>
            ))}
            <Button type="submit" size="sm">{t('a2ui.period.add')}</Button>
          </form>}
          {empty && <span role="status" className="text-xs text-warn">{t('a2ui.period.empty')}</span>}
          {data ? (
            <Suspense fallback={<ChartSkeleton height={180} />}>
              <ChartBlock data={data} compact hideToolbar={times.length > 0}
                viewMode={times.length ? (table ? 'table' : 'chart') : undefined}
                timeSelection={times.length ? { range, onSelect: select, onClear: () => onSelect?.(null) } : undefined} />
            </Suspense>
          ) : !props.query && <p className="m-0 py-6 text-center text-xs text-dim">{t('a2ui.chartEmpty')}</p>}
        </>
      )}
      {props.query && <SnapshotNote evidence={evidence} />}
    </figure>
  );
}
