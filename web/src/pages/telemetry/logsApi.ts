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

export const fetchLogs = (query: string, range: TimeRange) => api<LogQueryResult>(`/telemetry/logs/query?${queryString(range, { query, limit: logLimit })}`);
export const fetchVolume = (query: string, range: TimeRange) => api<VolumeResult>(`/telemetry/logs/volume?${queryString(range, { query })}`);
export const fetchFacets = (query: string, range: TimeRange) => api<{ items: FacetGroup[]; total: number }>(`/telemetry/logs/facets?${queryString(range, { query })}`);
