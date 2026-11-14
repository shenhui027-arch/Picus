import { queryString, type TimeRange } from './common';
import { api } from '../../lib/api';

export type PanelUnit = 'percent' | 'bytes' | 'bytes_per_second' | 'seconds' | 'number';

export interface MetricPanel {
  id: string;
  title: string;
  query: string;
  unit: PanelUnit;
  /** `{{label}}` template for series names. */
  legend: string;
}

export interface RangeSeries {
  labels: Record<string, string>;
  /** [Unix milliseconds, value]; null where Prometheus had NaN or Inf. */
  points: [number, number | null][];
}

export interface RangeResult {
  items: RangeSeries[];
  total: number;
  step: number;
  warnings: string[];
}

export const fetchPanels = () => api<{ items: MetricPanel[]; total: number }>('/telemetry/metrics/panels');

/** The fixed panels, shared by every page that draws them. */
export const panelsQuery = { queryKey: ['telemetry', 'metrics', 'panels'], queryFn: fetchPanels, staleTime: 30_000, retry: false } as const;

/** One query over one range; the key is shared, so the same chart on two pages is one request. */
export const rangeQuery = (query: string, range: TimeRange) => ({
  queryKey: ['telemetry', 'metrics', 'range', query, range.start, range.end],
  queryFn: () => fetchRange(query, range),
  staleTime: 30_000,
  retry: false,
});

/** Series name from the panel's `{{label}}` template; falls back to the label set when that renders empty. */
export function seriesName(legend: string, labels: Record<string, string>): string {
  const rendered = legend.replace(/\{\{\s*([\w.]+)\s*\}\}/g, (_, key: string) => labels[key] ?? '').trim();
  if (rendered) return rendered;
  const pairs = Object.entries(labels).map(([key, value]) => `${key}="${value}"`);
  return `{${pairs.join(', ')}}`;
}

export const fetchHosts = (range: TimeRange) =>
  api<{ items: string[]; total: number }>(`/telemetry/metrics/label-values?${queryString(range, { label: 'host_name', match: 'system_cpu_time_seconds_total' })}`);

export const fetchRange = (query: string, range: TimeRange) => api<RangeResult>(`/telemetry/metrics/query_range?${queryString(range, { query })}`);

export interface InstantSample {
  labels: Record<string, string>;
  /** Unix milliseconds of the sample. */
  time: number;
  value: number | null;
}

/** A PromQL expression evaluated now; for an alert expression, every series returned is one that currently satisfies it. */
export const fetchInstant = (query: string) =>
  api<{ items: InstantSample[]; total: number; warnings: string[] }>(`/telemetry/metrics/query?${queryString(null, { query })}`);
