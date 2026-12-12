import { useQuery } from '@tanstack/react-query';
import { Suspense, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { lazyRetry as lazy } from '../../../app/ErrorBoundary';
import { ChartSkeleton } from '../../../ui/ChartSkeleton';
import type { ChartBlockData, ChartKind, ChartPoint, ChartSankeyLink, ResolvedField } from '../../reports/types';
import { rangeQuery, seriesName, type RangeSeries } from '../../telemetry/metricsApi';

// The report pages' chart renderer: the same ECharts look, legend and table toggle.
const ChartBlock = lazy(() => import('../../reports/blocks/chart/ChartBlock'));

export const chartKinds = ['line', 'area', 'bar', 'stacked_bar', 'pie', 'donut', 'gauge', 'progress', 'heatmap', 'scatter', 'sankey'] as const;
export const chartRanges = { '15m': 15 * 60, '1h': 60 * 60, '6h': 6 * 60 * 60, '24h': 24 * 60 * 60, '7d': 7 * 24 * 60 * 60 } as const;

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

/** The window a component's query covers, fixed when it is first drawn. */
export function useWindow(range: keyof typeof chartRanges | undefined) {
  const [span] = useState(() => {
    const end = Math.floor(Date.now() / 1000);
    return { start: end - chartRanges[range ?? '1h'], end };
  });
  return span;
}

/** The series a component's PromQL query returns over its window; the numbers come from the metrics source, never from the model. */
export function useSeries(query: string | undefined, range: keyof typeof chartRanges | undefined, enabled = true) {
  const span = useWindow(range);
  const q = query?.trim() ?? '';
  return useQuery({ ...rangeQuery(q, span), enabled: enabled && q !== '' });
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

const maxSeries = 8;

/** The unit as the report renderer writes it: percent as %, seconds as s; a gauge is in percent unless told otherwise. */
function reportUnit(unit: string | undefined, gauge: boolean): string | undefined {
  const u = unit?.trim().toLowerCase();
  if (!u) return gauge ? '%' : undefined;
  if (u === 'percent' || u === 'pct') return '%';
  if (u === 'seconds' || u === 'second' || u === 'sec') return 's';
  if (u === 'milliseconds') return 'ms';
  return unit?.trim();
}

export const lastValue = (points: [number, number | null][]): number | null => {
  for (let i = points.length - 1; i >= 0; i -= 1) if (points[i][1] !== null) return points[i][1];
  return null;
};

/** What the report renderer takes, from the chart's own items or value, or from the series its query returned. */
export function chartData(props: ChartProps, series: RangeSeries[] | null): ChartBlockData | null {
  const { kind } = props;
  const unit = reportUnit(props.unit, kind === 'gauge' || kind === 'progress');
  const named = (series ?? []).slice(0, maxSeries).map(s => ({ name: seriesName(props.legend ?? '', s.labels), points: s.points }));
  if (kind === 'scatter') return props.points?.length ? { kind, unit, points: props.points } : null;
  if (kind === 'sankey') return props.links?.length ? { kind, unit, links: props.links } : null;
  if (kind === 'heatmap') {
    if (props.points?.length) return { kind, unit, points: props.points };
    const points = heatPoints(named);
    return points.length ? { kind, unit, time_x: true, points } : null;
  }
  if (kind === 'line' || kind === 'area') {
    if (named.length === 0) return null;
    return { kind, unit, time_x: true, series: named.map(s => ({ label: s.name, points: s.points, unit })) };
  }
  const items: ChartItem[] = props.items?.length
    ? props.items
    : named.flatMap(s => {
        const value = lastValue(s.points);
        return value === null ? [] : [{ label: s.name, value }];
      });
  if (kind === 'gauge' || kind === 'progress') {
    const value = props.value ?? items[0]?.value;
    if (value === undefined) return null;
    const field: ResolvedField = { ref: 'a2ui', pick: 'value', value, unit, state: 'ok', label: props.title };
    return { kind, unit, field };
  }
  if (items.length === 0) return null;
  if (kind === 'pie' || kind === 'donut') return { kind, unit, slices: items.map(item => ({ label: item.label, value: item.value, unit })) };
  return { kind: kind as ChartKind, unit, stack: kind === 'stacked_bar', categories: items.map(item => ({ label: item.label, value: item.value, series: item.series, unit })) };
}

/** A chart in an interface block. With a query it reads the metrics source itself, so the numbers are never the model's. */
export function ChartView(props: ChartProps) {
  const { t } = useTranslation('assistant');
  const own = Boolean(props.items?.length || props.points?.length || props.links?.length || (props.value !== undefined && (props.kind === 'gauge' || props.kind === 'progress')));
  const live = (props.query?.trim() ?? '') !== '' && !own;
  const result = useSeries(props.query, props.range, live);

  let body;
  if (live && result.isPending) body = <ChartSkeleton height={180} />;
  else if (live && result.isError) body = <p className="m-0 py-6 text-center text-xs text-bad-text">{t('a2ui.chartFailed', { error: result.error.message })}</p>;
  else {
    const data = chartData(props, live ? (result.data?.items ?? []) : null);
    body = data ? (
      <Suspense fallback={<ChartSkeleton height={180} />}>
        <ChartBlock data={data} compact />
      </Suspense>
    ) : (
      <p className="m-0 py-6 text-center text-xs text-dim">{t('a2ui.chartEmpty')}</p>
    );
  }
  return (
    <figure className="m-0 flex min-w-[16rem] flex-[1_1_16rem] flex-col gap-1.5 rounded-xl border border-panel-2 bg-bg/45 px-3 py-2.5">
      {props.title && <figcaption className="text-xs font-medium text-muted">{props.title}</figcaption>}
      {body}
    </figure>
  );
}
