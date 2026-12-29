import { drawRecord } from '../../genui/drawing';
import type { ChartItem, ChartProps } from '../../genui/host';
import { ChartLine, ChartPie, MousePointer2, Table } from 'lucide-react';
import { Suspense, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { lazyRetry as lazy } from '../../app/ErrorBoundary';
import { lastValue, snapshotSeriesName, SnapshotNote, SourceNote, type Snapshot } from '../../genui/evidence';
import { exactReading, reportUnit } from '../../genui/format';
import { Button, Donut, IconButton, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Tooltip } from '../../ui';
import { formatDateTime } from '../../lib/format';
import { useA2uiReply, usePanelState } from '../../genui/context';
import { useLinkedFigure } from '../../genui/linked';
import { useCrossHighlight } from '../../genui/crossHighlight';
import { useFigureSelection } from '../../genui/useFigureSelection';
import { sampleExtents, sampleRange, sampleTimes, selectedSpans } from '../../ui/chart/sampleRange';
import { tableSelectionLimit } from '../../genui/tableRows';
import { formatShare } from '../../ui/MiniCharts';
import { formatMetricValue } from '../../ui/chart/metricFormat';
import { ChartDataTable } from '../../pages/reports/blocks/chart/ChartDataTable';
import { ChartSkeleton } from '../../ui/chart/ChartSkeleton';
import type { ChartBlockData, ChartKind, ChartPoint, ResolvedField } from '../../ui/chart/chartData';


// The report pages' chart renderer: the same ECharts look, legend and table toggle.
const ChartBlock = lazy(() => import('../../pages/reports/blocks/chart/ChartBlock'));

/** Heatmap columns a query is grouped into, at most; each is a whole number of clock minutes. */
const heatColumns = 18;
const heatSteps = [1, 2, 5, 10, 15, 30, 60, 120, 180, 360, 720, 1440].map(m => m * 60_000);

/** Use the saved reducer. Legacy snapshots used a mean, new ones retain an actual observed value. */
function heatPoints(named: { name: string; points: [number, number | null][] }[], reduce?: Snapshot['bucket_reduce']): ChartPoint[] {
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
      if (reduce === 'last') {
        cell.sum = v;
        cell.n = 1;
      } else {
        cell.sum += v;
        cell.n += 1;
      }
      cells.set(column, cell);
    }
    return [...cells].sort((a, b) => a[0] - b[0]).map(([column, cell]) => ({ x: Math.round(start + column * width), y: s.name, value: cell.sum / cell.n }));
  });
}

/** What the report renderer takes, from the chart's own items or value, or from the series its query returned. */
export function chartData(props: ChartProps, series: Snapshot['items'] | null, window?: [number, number], reduce?: Snapshot['bucket_reduce']): ChartBlockData | null {
  const { kind } = props;
  const unit = reportUnit(props.unit, kind === 'gauge' || kind === 'progress');
  const named = (series ?? []).map(({ labels, ...samples }) => ({ name: snapshotSeriesName(props.legend ?? '', labels), ...samples }));
  if (kind === 'scatter') return props.points?.length ? { kind, unit, points: props.points } : null;
  if (kind === 'sankey') return props.links?.length ? { kind, unit, links: props.links } : null;
  if (kind === 'heatmap') {
    if (props.points?.length) return { kind, unit, points: props.points };
    const points = heatPoints(named, reduce);
    return points.length ? { kind, unit, time_x: true, points } : null;
  }
  if (kind === 'line' || kind === 'area') {
    if (named.length === 0) return null;
    return { kind, unit, time_x: true, window, series: named.map(({ name, ...samples }) => ({ label: name, ...samples, unit })) };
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
  ['ok', 'ok'], ['degraded', 'warn'], ['down', 'bad'], ['idle', 'dim'], ['traffic_unknown', 'traffic-unknown'],
]);

/** A requested donut keeps every category visible, including small failure counts. */
function DonutFigure({ title, data, pick, linked, table, setTable }: {
  title: string; data: ChartBlockData; pick: ReturnType<typeof useFigureSelection>;
  linked: ReadonlySet<number>; table: boolean; setTable: (table: boolean) => void;
}) {
  const { t } = useTranslation('reports');
  const [hover, setHover] = useState<number | null>(null);
  const [focus, setFocus] = useState<number | null>(null);
  const { setActiveEntity, matchesEntity } = useCrossHighlight();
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
  const highlighted = selected || pick.indices.length || linked.size ? segments.map((item, i) =>
    (selected ? item === selected : pick.indices.includes(i) || linked.has(i)) ? item : {
    ...item, color: `color-mix(in srgb, ${item.color} 30%, transparent)`,
  }) : segments;

  return (
    <>
      <figcaption className="flex min-w-0 items-center justify-between gap-2 text-[13.5px] font-semibold tracking-[-0.01em] text-fg">
        {pick.enabled ? <button type="button" aria-pressed={pick.whole} className="text-left hover:text-accent-fg [overflow-wrap:anywhere]" onClick={() => pick.toggle()}>{title}</button>
          : <span className="[overflow-wrap:anywhere]">{title || t('chart.kinds.donut')}</span>}
        {valid && (
          <IconButton label={table ? t('chart.showChart') : t('chart.showTable')} aria-pressed={table} onClick={() => setTable(!table)}>
            {table ? <ChartPie size={15} /> : <Table size={15} />}
          </IconButton>
        )}
      </figcaption>
      {table || !valid ? <ChartDataTable data={data} /> : (
        <div className="@container">
          <div className="mx-auto flex max-w-xl flex-col items-center gap-5 py-2 @min-[25rem]:flex-row @min-[25rem]:gap-8">
            <div className={`relative shrink-0 transition-transform duration-[var(--motion-state,150ms)] ease-[var(--ease-smooth)] ${active !== null ? 'scale-[1.02]' : ''}`}>
              <Donut
                onSegment={pick.enabled ? pick.toggle : undefined}
                segments={highlighted}
                size={154}
                thickness={19}
                className="[&_svg]:drop-shadow-[0_2px_8px_rgb(0_0_0/10%)]"
                center={center.length <= 10 ? (
                  <span className="flex flex-col items-center leading-tight">
                    <span className={center.length > 7 ? 'text-sm font-semibold' : 'text-lg font-semibold tracking-tight'}>{center}</span>
                    {selected && selected.label.length <= 14 && (
                      <span className="mt-0.5 max-w-[84px] truncate text-[10px] font-medium text-muted">{selected.label}</span>
                    )}
                  </span>
                ) : undefined}
              />
            </div>
            <ul className="grid max-h-64 w-full min-w-0 grid-cols-[minmax(0,1fr)_fit-content(35%)_auto] gap-x-2.5 gap-y-0.5 @min-[30rem]:gap-x-4 overflow-y-auto text-[13px] tabular-nums">
              {segments.map(({ label, value, color }, index) => (
                <Tooltip key={index} content={<span className="[overflow-wrap:anywhere]">{label} · {exactReading(value, data.unit)} · {formatShare(value, total)}</span>}>
                  <li {...drawRecord(index)} tabIndex={0} role={pick.enabled ? 'checkbox' : undefined} aria-checked={pick.enabled ? pick.indices.includes(index) : undefined}
                    data-figure-row={pick.enabled || undefined} data-figure-picked={pick.indices.includes(index) || undefined}
                    data-active={active === index || undefined}
                    onClick={pick.enabled ? e => pick.toggle(index, e.shiftKey) : undefined}
                    onContextMenu={e => {
                      if (!e.altKey || !pick.active || pick.whole) return;
                      e.preventDefault();
                      e.stopPropagation();
                      if (pick.indices.includes(index)) pick.toggle(index);
                    }}
                    data-linked={linked.has(index) && !pick.indices.includes(index) || undefined}
                    data-cross-highlighted={matchesEntity(label) || undefined}
                    className="data-linked:bg-accent-soft/60 data-linked:outline-1 data-linked:-outline-offset-1 data-linked:outline-dashed data-linked:outline-accent-fg/60 data-[cross-highlighted=true]:bg-info-soft/50 data-[active=true]:bg-panel-2/65 transition-colors duration-[var(--motion-state,150ms)] [&[role=checkbox]]:cursor-pointer col-span-full grid min-h-8 grid-cols-subgrid items-center rounded-lg border-b border-line/60 px-2 py-1 last:border-none hover:bg-panel-2/60 focus-visible:bg-panel-2/60 focus-visible:outline-offset-[-2px]"
                    onPointerEnter={() => { setHover(index); setActiveEntity(label); }} onPointerLeave={() => { setHover(null); setActiveEntity(null); }}
                    onFocus={() => { setHover(null); setFocus(index); setActiveEntity(label); }} onBlur={() => { setFocus(null); setActiveEntity(null); }}
                    onKeyDown={e => {
                      if (e.key === 'Escape') {
                        setHover(null);
                        setFocus(null);
                        if (pick.active) { e.preventDefault(); e.stopPropagation(); pick.clear(); }
                      }
                      if (pick.enabled && (e.key === 'Enter' || e.key === ' ')) { e.preventDefault(); if (!e.repeat) pick.toggle(index, e.shiftKey); }
                    }}
                  >
                    <span className="flex min-w-0 items-center gap-2 [overflow-wrap:anywhere]">
                      <span aria-hidden className={`size-2.5 shrink-0 rounded-full transition-transform duration-[var(--motion-instant,90ms)] ${active === index ? 'scale-125' : ''}`} style={{ backgroundColor: color }} />
                      {label}
                    </span>
                    <span className="text-right font-medium text-fg">{formatMetricValue(value, data.unit)}</span>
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
  const { timezone } = useA2uiReply();
  const [editing, setEditing] = useState(false);
  const [table, setTable] = usePanelState(componentId, 'table', false);
  const linked = useLinkedFigure(componentId);
  const { activeEntity, setActiveEntity } = useCrossHighlight();
  const [empty, setEmpty] = useState(false);
  const data = chartData(props, evidence?.items ?? null, evidence && [evidence.start * 1000, evidence.end * 1000], evidence?.bucket_reduce);
  const title = props.title || t('reports:chart.kinds.' + props.kind, { defaultValue: t('a2ui.period.title') });
  const scalar = props.kind === 'gauge' || props.kind === 'progress';
  const field = scalar ? undefined : props.points?.length ? 'points' : props.links?.length ? 'links'
    : props.items?.length ? 'items' : evidence ? 'series' : undefined;
  const pick = useFigureSelection(data ? componentId : '', title, field, undefined, i => {
    const link = data?.links?.[i], point = data?.points?.[i], bar = data?.categories?.[i];
    if (link) return link.from + ' → ' + link.to;
    if (point) return [point.series, '(' + point.x + ', ' + point.y + ')'].filter(Boolean).join(' ');
    if (bar) return [bar.label, bar.series].filter(Boolean).join(' · ');
    return data?.slices?.[i]?.label;
  });
  const { enabled } = pick;
  const [overflow, setOverflow] = useState(false);
  const heat = props.kind === 'heatmap';
  const points = props.points ?? [];
  const dated = (heat || props.kind === 'scatter') && points.length > 0 &&
    points.every(p => typeof p.x === 'number' && p.x >= 1e11 && p.x <= 1e14);
  const clock = (ms: number) => formatDateTime(ms, timezone, { dateStyle: 'short', timeStyle: 'medium' });
  const times = !enabled ? [] : dated
    ? [...new Set(points.map(p => Number(p.x)))].sort((a, b) => a - b)
    : evidence && (props.kind === 'line' || props.kind === 'area' || (heat && !points.length)) ? sampleTimes(evidence) : [];
  function select(from: number, to: number, append = false, fromPlot = true) {
    if (fromPlot && heat && !dated && data?.points && times.length) {
      // A heatmap cell denotes a whole time bucket, not just its first sample.
      const next = data.points.reduce((min, point) => Number(point.x) > to ? Math.min(min, Number(point.x)) : min, Infinity);
      to = Math.min(next - 1, times[times.length - 1]);
    }
    const span = sampleRange(times, from, to);
    setEmpty(!span);
    if (!span) return;
    if (dated) {
      const indices = points.flatMap((point, i) => Number(point.x) >= span[0] && Number(point.x) <= span[1] ? [i] : []);
      const selected = append ? [...new Set([...pick.indices, ...indices])] : indices;
      const tooMany = selected.length > tableSelectionLimit;
      setOverflow(tooMany);
      if (tooMany) return;
      const spans = selectedSpans(times, new Set(selected.map(i => Number(points[i].x))));
      pick.setIndices(selected, spans.map(([a, b]) => a === b ? clock(a) : clock(a) + ' – ' + clock(b)).join(' / '));
    } else pick.selectTime(...span, append);
    setEditing(false);
  }
  const ranges = dated ? selectedSpans(times, new Set(pick.indices.map(i => Number(points[i]?.x)))) : pick.ranges;
  function selectMarks(rows: number[], shift: boolean) {
    if (!rows.length) return;
    // A rendered mark can group non-adjacent source rows. Never fill in
    // intermediate raw indices between marks in a sorted or grouped plot.
    const remove = !shift && rows.every(i => pick.indices.includes(i));
    const next = remove ? pick.indices.filter(i => !rows.includes(i)) : [...new Set([...pick.indices, ...rows])];
    setOverflow(next.length > tableSelectionLimit);
    pick.setIndices(next);
  }
  return (
    <figure data-draw-chart={props.kind} data-picked={pick.active || undefined} data-figure-picked={pick.whole || undefined}
      onContextMenu={e => { if (!e.defaultPrevented && e.altKey && pick.active) { e.preventDefault(); pick.clear(); } }}
      className="m-0 flex min-w-[min(16rem,100%)] flex-none flex-col gap-2.5 picus-a2ui-card picus-a2ui-card--elevated px-4 py-3.5 motion-base transition-colors data-picked:border-selection-ink/50">
      {data?.kind === 'donut' ? <DonutFigure title={title} data={data} pick={pick} linked={linked.rows} table={table} setTable={setTable} /> : (
        <>
          {(props.title || enabled) && <figcaption className="flex flex-wrap items-center justify-between gap-2 text-[13.5px] font-semibold tracking-[-0.01em] text-fg">
            {enabled ? <button type="button" aria-pressed={pick.whole} className="text-left hover:text-selection-ink aria-pressed:text-selection-ink [overflow-wrap:anywhere]" onClick={() => pick.toggle()}>{title}</button>
              : <span className="[overflow-wrap:anywhere]">{title}</span>}
            {enabled && <span className="inline-flex items-center gap-1">
              {pick.indices.length > 0 && <span className="text-xs text-selection-ink">{t('a2ui.figure.selected', { count: pick.indices.length })}</span>}
              {times.length > 0 && <IconButton label={t('a2ui.period.choose')} aria-expanded={editing}
                onClick={() => setEditing(!editing)}><MousePointer2 size={15} aria-hidden /></IconButton>}
              <IconButton label={t(table ? 'reports:chart.showChart' : 'reports:chart.showTable')} aria-pressed={table} onClick={() => setTable(!table)}>
                {table ? <ChartLine size={15} /> : <Table size={15} />}
              </IconButton>
            </span>}
          </figcaption>}
          {editing && times.length > 0 && <form className="flex flex-wrap items-center gap-2 text-xs" onSubmit={e => {
            e.preventDefault();
            const values = new FormData(e.currentTarget);
            select(Number(values.get('from')), Number(values.get('to')), false, false);
          }}>
            {(['from', 'to'] as const).map((name, index) => (
              <label key={name} className="flex items-center gap-1 text-muted">{t(`a2ui.period.${name}`)}
                <Select name={name} defaultValue={String(ranges.at(-1)?.[index] ?? times[index ? times.length - 1 : 0])}>
                  <SelectTrigger className="h-7 w-auto bg-panel px-2 text-xs tabular-nums">
                    <SelectValue />
                  </SelectTrigger>
                  <SelectContent>
                    {times.map(ms => <SelectItem key={ms} value={String(ms)} className="tabular-nums">{clock(ms)}</SelectItem>)}
                  </SelectContent>
                </Select>
              </label>
            ))}
            <Button type="submit" size="sm">{t('a2ui.period.add')}</Button>
          </form>}
          {empty && <span role="status" className="text-xs text-warn">{t('a2ui.period.empty')}</span>}
          {overflow && <span role="status" className="text-xs text-warn">{t('a2ui.table.limit', { count: tableSelectionLimit })}</span>}
          {data ? (
            <Suspense fallback={<ChartSkeleton height={180} />}>
              <div className={enabled && scalar && !table ? 'cursor-pointer' : undefined}
                onClick={enabled && scalar && !table ? () => pick.toggle() : undefined}>
                <ChartBlock data={data} compact hideToolbar={enabled}
                  highlightEntity={activeEntity}
                  onHoverEntity={setActiveEntity}
                  highlightedRows={data.categories || data.slices ? new Set([...pick.indices, ...linked.rows]) : undefined}
                  onMark={enabled && !times.length && !scalar ? selectMarks : undefined}
                  scatterSelection={enabled && props.kind === 'scatter' && !dated ? {
                    points, indices: pick.indices,
                    onSelect(rows, append) {
                      const next = append ? [...new Set([...pick.indices, ...rows])] : rows;
                      setOverflow(next.length > tableSelectionLimit);
                      pick.setIndices(next);
                    },
                  } : undefined}
                  viewMode={enabled ? (table ? 'table' : 'chart') : undefined}
                  timeSelection={times.length ? { range: ranges.at(-1), ranges, linkedRanges: linked.ranges, onSelect: select, onClear: pick.clear } : undefined} />
              </div>
            </Suspense>
          ) : !props.query && <p className="m-0 py-6 text-center text-xs text-dim">{t('a2ui.chartEmpty')}</p>}
        </>
      )}
      {heat && evidence && <span className="text-xs text-dim">{t(evidence.bucket_reduce === 'last' ? 'a2ui.bucketLast' : 'a2ui.bucketMean')}</span>}
      {evidence && times.length > 0 && (ranges.length > 0 || linked.ranges.length > 0) && (
        <dl className="ui-reveal m-0 grid grid-cols-[minmax(0,1fr)_fit-content(65%)] gap-x-3 gap-y-1 text-xs text-muted">
          {sampleExtents(evidence, ranges.length ? ranges : linked.ranges).map(({ labels, count, min, max }) => {
            const label = snapshotSeriesName(props.legend ?? '', labels);
            return (
              <div key={JSON.stringify(labels)} className="col-span-full grid grid-cols-subgrid">
                <dt className="truncate" title={label}>{label || title}</dt>
                <dd className="m-0 text-right tabular-nums">
                  {t(ranges.length ? 'a2ui.samples' : 'a2ui.linkedSamples', { count })} · {exactReading(min, props.unit)}
                  {min !== max && ' – ' + exactReading(max, props.unit)}
                </dd>
              </div>
            );
          })}
        </dl>
      )}
      {props.query ? <SnapshotNote evidence={evidence} unit={reportUnit(props.unit, scalar)} /> : <SourceNote componentId={componentId} />}
    </figure>
  );
}
