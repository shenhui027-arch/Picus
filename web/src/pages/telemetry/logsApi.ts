import { queryString, type TimeRange } from './common';
import { api } from '../../lib/api';

export interface LogLine {
  /** Unix milliseconds, fractional. */
  time: number;
  line: string;
  level: string;
  service: string;
  trace_id?: string;
  labels: Record<string, string>;
}

export interface LogQueryResult {
  items: LogLine[];
  total: number;
  limit: number;
  /** Where the next (older) page starts; '' or missing on the last page. */
  next_cursor?: string;
}

export interface VolumeSeries {
  /** "" means the line had no level. */
  level: string;
  points: [number, number][];
}

export interface VolumeResult {
  items: VolumeSeries[];
  total: number;
  step: number;
  count: number;
}

interface FacetGroup {
  label: string;
  title: string;
  values: { value: string; count: number }[];
}

export const logLimit = 200;
export const logPageSizes = [50, 100, 200, 500];

export const fetchLogs = (query: string, range: TimeRange, page: { cursor?: string; limit?: number } = {}) =>
  api<LogQueryResult>(`/telemetry/logs/query?${queryString(range, { query, limit: page.limit ?? logLimit, cursor: page.cursor || undefined })}`);
export const fetchVolume = (query: string, range: TimeRange) => api<VolumeResult>(`/telemetry/logs/volume?${queryString(range, { query })}`);
/** Where one Loki label's values are probed; `selector` limits them to the streams it matches (one service's). */
export const logLabelPath = (label: string, range: TimeRange, selector?: string) => `/telemetry/logs/labels?${queryString(range, { label, query: selector })}`;
/** The values one Loki label takes in the window; empty when no matching stream carries it. */
export const fetchLogLabelValues = (label: string, range: TimeRange, selector?: string) =>
  api<{ items: { name: string; values: string[] | null }[] }>(logLabelPath(label, range, selector)).then(result => result.items[0]?.values ?? []);

export interface LogStatsService {
  service: string;
  count: number;
  levels: Record<string, number>;
}

export interface LogStatsResult {
  service_label: string;
  total: number;
  levels: { level: string; count: number }[];
  services: LogStatsService[];
  other_services?: { services: number; count: number };
  step: number;
  points: { time: number; counts: Record<string, number> }[];
}

export const fetchFacets = (query: string, range: TimeRange) => api<{ items: FacetGroup[]; total: number }>(`/telemetry/logs/facets?${queryString(range, { query })}`);
export const fetchLogStats = (query: string, range: TimeRange) => api<LogStatsResult>(`/telemetry/logs/stats?${queryString(range, { query })}`);
