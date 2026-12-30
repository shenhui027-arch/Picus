import { seriesName } from '../../lib/format';
export { seriesName };
import { queryString, type TimeRange } from './common';
import { api } from '../../lib/api';
import { exactly } from './links';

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

interface RangeResult {
  source: string;
  items: RangeSeries[];
  total: number;
  step: number;
  warnings: string[];
}

export type MetricObject = 'host' | 'container' | 'pod' | 'process';

/**
 * The panels for one kind of object, written for the metric names the source actually has (schema).
 * Their queries hold `$sel`, the matchers that pick the object; no items means the source has no such metrics.
 */
interface PanelSet {
  object: MetricObject;
  schema: string;
  /** Hosts only: the label that names a host, and the series to list the hosts from. */
  host_label: string;
  host_metric: string;
  items: MetricPanel[];
}

/**
 * The panels of one kind of object, shared by every page that draws them. `schema` asks for the panels
 * of that dialect, the one a device's selector was written for; without it the source's main one.
 */
export const panelsQuery = (object: MetricObject, schema?: string) => ({
  queryKey: schema ? ['telemetry', 'metrics', 'panels', object, schema] : ['telemetry', 'metrics', 'panels', object],
  queryFn: () => api<PanelSet>(`/telemetry/metrics/panels?${new URLSearchParams(schema ? { object, schema } : { object })}`),
  staleTime: 30_000,
  retry: false,
});

interface Selector {
  label: string;
  value: string;
}

/** How one device is found in the metrics; see the coverage panel in the data source settings. */
export interface HostBinding {
  device_id: number;
  device: string;
  state: 'bound' | 'unmatched' | 'ambiguous' | 'unknown';
  /** The dialect whose series `label` names the host in; its panels are the ones the selector fits. */
  schema?: string;
  label?: string;
  value?: string;
  container?: Selector;
  process?: Selector;
}

export interface ObjectStatus {
  object: MetricObject;
  status: 'available' | 'absent' | 'failed';
  /** The dialects in use, joined by "+". */
  schema?: string;
  /** Every series the dialects of this object know, by its name in the source, and whether it is there. */
  series?: { name: string; schema: string; present: boolean }[];
  /** The label each role resolved to; per dialect when more than one is in use. */
  labels?: Record<string, string>;
  labels_by_schema?: Record<string, Record<string, string>>;
}

export interface Coverage {
  source?: string;
  error?: string;
  error_code?: string;
  error_params?: Record<string, unknown>;
  devices_error_code?: string;
  objects: ObjectStatus[];
  hosts: HostBinding[];
}

/** Why a device's object cannot be shown: the source lacks the kind, the probe failed, or the device is not found in it as the binding state says. */
export type Unshown = 'absent' | 'failed' | 'unmatched' | 'ambiguous' | 'unknown' | 'notOnHost';

/** Where one object is in the metrics: `sel` picks it, for the panels of `schema` when given. */
export type Target = { sel: string; schema?: string } | { unshown: Unshown };

/** The `$sel` that picks one device's host, containers or processes in the metrics, or why there is none. */
export function deviceSelector(coverage: Coverage, deviceId: number, object: 'host' | 'container' | 'process'): Target {
  // A probe that did not finish lists no objects: that is a failure, not a source without the kind.
  const status = coverage.objects.find(item => item.object === object)?.status ?? (coverage.error ? 'failed' : 'absent');
  if (status !== 'available') return { unshown: status };
  if (coverage.devices_error_code) return { unshown: 'failed' };
  const binding = coverage.hosts.find(host => host.device_id === deviceId);
  if (object === 'host') {
    if (binding?.state === 'bound' && binding.label && binding.value !== undefined) return { sel: exactly(binding.label, binding.value), schema: binding.schema };
    // A bound device without a label never comes from the server; it would read as not found.
    return { unshown: !binding || binding.state === 'bound' ? 'unmatched' : binding.state };
  }
  const selector = object === 'container' ? binding?.container : binding?.process;
  return selector ? { sel: exactly(selector.label, selector.value) } : { unshown: 'notOnHost' };
}

/** What the metrics source holds and how each device is found in it, as last probed. */
export const coverageQuery = { queryKey: ['telemetry', 'capabilities'], queryFn: () => api<Coverage>('/telemetry/capabilities'), staleTime: 60_000, retry: false } as const;

export const refreshCapabilities = () => api<Coverage>('/telemetry/capabilities/refresh', { method: 'POST' });

/** One query over one range; the key is shared, so the same chart on two pages is one request. */
export const rangeQuery = (query: string, range: TimeRange, refreshSeq = 0) => ({
  queryKey: refreshSeq ? ['telemetry', 'metrics', 'range', query, range.start, range.end, refreshSeq] : ['telemetry', 'metrics', 'range', query, range.start, range.end],
  queryFn: () => fetchRange(query, range),
  staleTime: 30_000,
  retry: false,
});

export const fetchHosts = (range: TimeRange, set: PanelSet) =>
  api<{ items: string[]; total: number }>(`/telemetry/metrics/label-values?${queryString(range, { label: set.host_label, match: set.host_metric })}`);

// Keep the actual request and returned source with the samples, including on cache hits.
// The local version distinguishes responses, even for two completions in the same millisecond.
let responseSeq = 0;
const fetchRange = async (query: string, { start, end }: TimeRange) => {
  const range = { start, end };
  const result = await api<RangeResult>(`/telemetry/metrics/query_range?${queryString(range, { query })}`);
  return { ...result, query, range, version: `${Date.now()}-${++responseSeq}` };
};

export type RangeReading = Awaited<ReturnType<typeof fetchRange>>;

interface InstantSample {
  labels: Record<string, string>;
  /** Unix milliseconds of the sample. */
  time: number;
  value: number | null;
}

/** A PromQL expression evaluated now; for an alert expression, every series returned is one that currently satisfies it. */
export const fetchInstant = (query: string) =>
  api<{ items: InstantSample[]; total: number; warnings: string[] }>(`/telemetry/metrics/query?${queryString(null, { query })}`);
