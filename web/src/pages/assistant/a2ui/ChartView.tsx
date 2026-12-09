import { useQuery } from '@tanstack/react-query';
import { lazy, Suspense, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChartSkeleton } from '../../../ui/ChartSkeleton';
import type { ChartBlockData, ChartKind, ResolvedField } from '../../reports/types';
import { rangeQuery, seriesName, type RangeSeries } from '../../telemetry/metricsApi';

// The report pages' chart renderer: the same ECharts look, legend and table toggle.
const ChartBlock = lazy(() => import('../../reports/blocks/chart/ChartBlock'));

export const chartKinds = ['line', 'area', 'bar', 'stacked_bar', 'pie', 'donut', 'gauge', 'progress'] as const;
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

const lastValue = (points: [number, number | null][]): number | null => {
  for (let i = points.length - 1; i >= 0; i -= 1) if (points[i][1] !== null) return points[i][1];
  return null;
};

/** What the report renderer takes, from the chart's own items or value, or from the series its query returned. */
export function chartData(props: ChartProps, series: RangeSeries[] | null): ChartBlockData | null {
  const { kind } = props;
  const unit = reportUnit(props.unit, kind === 'gauge' || kind === 'progress');
  const named = (series ?? []).slice(0, maxSeries).map(s => ({ name: seriesName(props.legend ?? '', s.labels), points: s.points }));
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
  const [range] = useState(() => {
    const end = Math.floor(Date.now() / 1000);
    return { start: end - chartRanges[props.range ?? '1h'], end };
  });
  const query = props.query?.trim() ?? '';
  const live = query !== '' && !(props.items?.length || (props.value !== undefined && (props.kind === 'gauge' || props.kind === 'progress')));
  const result = useQuery({ ...rangeQuery(query, range), enabled: live });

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
