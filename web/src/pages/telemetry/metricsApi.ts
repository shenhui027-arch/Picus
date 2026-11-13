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
