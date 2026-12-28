import { useQuery } from '@tanstack/react-query';
import { api } from '../../lib/api';
import type { TimeRange, TraceMetricNames } from './common';

export interface ApmServiceSelector {
  service: string;
  namespace?: string;
  environment?: string;
  endpoint?: string;
  instance?: string;
}

export type ApmEdgeSelector = Record<string, string>;

export type ApmSort = 'requests' | 'error_rate' | 'p50' | 'p95' | 'p99';

export interface ApmCapabilities {
  trace_metrics?: TraceMetricNames;
  metrics_status: 'ok' | 'partial' | 'unconfigured';
  metrics?: Record<
    'requests' | 'errors' | 'endpoints' | 'instances' | 'latency' | 'edges' | 'edge_errors' | 'edge_latency',
    boolean
  >;
  source?: string;
  warnings?: string[];
  tempo_configured: boolean;
  loki_configured: boolean;
  profiling: '' | 'pyroscope' | 'parca';
  apdex_threshold_ms: number;
  window: [number, number];
}

export interface ApmRedRow {
  labels: Record<string, string>;
  requests: number | null;
  rps: number | null;
  error_rate: number | null;
  p50_ms: number | null;
  p95_ms: number | null;
  p99_ms: number | null;
}

export interface ApmRedList {
  items: ApmRedRow[];
  total: number;
  matched: number;
  truncated: boolean;
  sort: string;
  window: [number, number];
  source: string;
  warnings: string[];
}

export interface ApmHeatmapBucket {
  upper_ms: number | null;
  /** [Unix milliseconds, bucket count/delta]. */
  points: [number, number | null][];
}

export interface ApmLatencyResult {
  source: string;
  window: [number, number];
  step: number;
  apdex_threshold_ms: number;
  /** Request samples contain the count in the preceding `step` seconds. */
  series: Record<'requests' | 'p50_ms' | 'p95_ms' | 'p99_ms' | 'apdex', [number, number | null][]> & {
    error_rate?: [number, number | null][];
  };
  heatmap: ApmHeatmapBucket[];
  baseline?: ApmBaselineItem[];
  warnings: string[];
}

export interface ApmCoverage {
  source?: string;
  window: [number, number];
  traces_found: number;
  search_limit_reached: boolean;
  sampling: 'unknown';
  instrumentation: string[];
  traces_inspected: number;
  matched_traces?: number;
  error_traces?: number;
  unknown_entry_traces?: number;
  traces_unavailable: number;
  partial_traces: number;
  downstream: { service: string; connection_type: string; traces: number }[];
  downstream_truncated: boolean;
  paths?: {
    trace_id: string;
    inferred?: boolean;
    hops: {
      service: string;
      namespace?: string;
      environment?: string;
      failed?: boolean;
      error_pair?: 'both' | 'entry_only' | 'downstream_only' | 'neither';
      shared_callers?: number;
      start_offset_ms?: number;
      clock_conflict?: boolean;
    }[];
  }[];
  paths_incomplete?: boolean;
}

export interface ApmAlertTemplate {
  id: string;
  name: string;
  expr: string;
  for: string;
  unit: string;
  threshold: number;
}

export interface ApmAlertTemplatesResult {
  scope: 'service' | 'endpoint';
  labels: Record<string, string>;
  items: ApmAlertTemplate[];
  total: number;
}

export interface ApmBaselineItem {
  metric: 'rps' | 'error_rate' | 'p95_ms';
  current: number | null;
  baseline: number | null;
  change_ratio: number | null;
  history: (number | null)[];
  samples: number;
}

export interface ApmBaselineResult {
  items: ApmBaselineItem[];
  total: number;
  source: string;
  warnings: string[];
  window: [number, number];
}

export interface ApmProfileHotspot {
  name: string;
  self: number;
}

export interface ApmProfilesResult {
  configured: boolean;
  provider?: 'pyroscope' | 'parca';
  service?: string;
  profile_type?: string;
  profile_types?: string[];
  aggregation_scope?: 'service' | 'namespace' | 'environment' | 'identity';
  warnings?: string[];
  unit?: string;
  window?: [number, number];
  has_data?: boolean;
  total?: number;
  flamegraph?: unknown;
  hotspots?: ApmProfileHotspot[];
}

function appendServiceParams(params: URLSearchParams, sel: ApmServiceSelector) {
  params.set('service', sel.service);
  if (sel.namespace !== undefined) params.set('namespace', sel.namespace);
  if (sel.environment !== undefined) params.set('environment', sel.environment);
  if (sel.endpoint) params.set('endpoint', sel.endpoint);
  if (sel.instance) params.set('instance', sel.instance);
}

/**
 * Edge queries check label key presence on the backend (`q.Has(label)`), so empty string values
 * inside an edge selector must remain in the query string to match missing/empty labels.
 */
function appendEdgeParams(params: URLSearchParams, edge: ApmEdgeSelector) {
  for (const [key, value] of Object.entries(edge)) {
    if (value !== undefined) params.set(key, value);
  }
}

export type ApmScopeTarget =
  | { kind: 'service'; selector: ApmServiceSelector }
  | { kind: 'edge'; selector: ApmEdgeSelector };

function buildScopeParams(target: ApmScopeTarget, range?: TimeRange): URLSearchParams {
  const params = new URLSearchParams();
  if (range) {
    params.set('start', String(range.start));
    params.set('end', String(range.end));
  }
  if (target.kind === 'service') appendServiceParams(params, target.selector);
  else appendEdgeParams(params, target.selector);
  return params;
}

export function fetchApmCapabilities(range: TimeRange, service?: string | ApmServiceSelector): Promise<ApmCapabilities> {
  const params = new URLSearchParams({ start: String(range.start), end: String(range.end) });
  if (service) appendServiceParams(params, typeof service === 'string' ? { service } : service);
  return api<ApmCapabilities>(`/telemetry/apm/capabilities?${params}`);
}

export function useApmCapabilities(range: TimeRange, service?: string | ApmServiceSelector, enabled = true) {
  return useQuery({
    queryKey: ['telemetry', 'apm', 'capabilities', service ?? '', range.start, range.end],
    queryFn: () => fetchApmCapabilities(range, service),
    enabled,
    staleTime: 60_000,
    retry: false,
  });
}

export function fetchApmEndpoints(
  selector: ApmServiceSelector,
  range: TimeRange,
  sort: ApmSort = 'requests',
  limit = 50,
): Promise<ApmRedList> {
  const params = buildScopeParams({ kind: 'service', selector }, range);
  params.set('sort', sort);
  params.set('limit', String(limit));
  return api<ApmRedList>(`/telemetry/apm/endpoints?${params}`);
}

export function fetchApmInstances(
  selector: ApmServiceSelector,
  range: TimeRange,
  sort: ApmSort = 'error_rate',
  limit = 50,
): Promise<ApmRedList> {
  const params = buildScopeParams({ kind: 'service', selector }, range);
  params.set('sort', sort);
  params.set('limit', String(limit));
  return api<ApmRedList>(`/telemetry/apm/instances?${params}`);
}

export function fetchApmEdges(
  selector: ApmEdgeSelector,
  range: TimeRange,
  sort: ApmSort = 'requests',
  limit = 30,
): Promise<ApmRedList> {
  const params = buildScopeParams({ kind: 'edge', selector }, range);
  params.set('sort', sort);
  params.set('limit', String(limit));
  return api<ApmRedList>(`/telemetry/apm/edges?${params}`);
}

export function fetchApmLatency(
  target: ApmScopeTarget,
  range: TimeRange,
  options?: { step?: number; summary?: boolean; baseline?: boolean },
): Promise<ApmLatencyResult> {
  const params = buildScopeParams(target, range);
  if (options?.step) params.set('step', String(options.step));
  if (options?.summary === false) params.set('summary', '0');
  else params.set('summary', '1');
  if (options?.baseline) params.set('baseline', '1');
  return api<ApmLatencyResult>(`/telemetry/apm/latency?${params}`);
}

export function fetchApmCoverage(selector: ApmServiceSelector, range: TimeRange): Promise<ApmCoverage> {
  const params = buildScopeParams({ kind: 'service', selector }, range);
  return api<ApmCoverage>(`/telemetry/apm/coverage?${params}`);
}

export function fetchApmAlertTemplates(selector: ApmServiceSelector): Promise<ApmAlertTemplatesResult> {
  const params = new URLSearchParams();
  appendServiceParams(params, selector);
  return api<ApmAlertTemplatesResult>(`/telemetry/apm/alert-templates?${params}`);
}

export function fetchApmBaseline(target: ApmScopeTarget, range: TimeRange): Promise<ApmBaselineResult> {
  // Backend caps baseline window to 24h.
  const capped = { start: Math.max(range.start, range.end - 86_400), end: range.end };
  const params = buildScopeParams(target, capped);
  return api<ApmBaselineResult>(`/telemetry/apm/baseline?${params}`);
}

export function fetchApmProfiles(
  selector: ApmServiceSelector,
  range: TimeRange,
  options?: { profileType?: string; limit?: number; summary?: boolean },
): Promise<ApmProfilesResult> {
  const params = buildScopeParams({ kind: 'service', selector }, range);
  if (options?.profileType) params.set('profile_type', options.profileType);
  if (options?.summary) params.set('summary', '1');
  params.set('limit', String(options?.limit ?? 20));
  return api<ApmProfilesResult>(`/telemetry/apm/profiles?${params}`);
}

/** True if instrumentation labels indicate eBPF auto-instrumentation (OBI / Beyla). */
export function hasEbpfInstrumentation(list?: string[]): boolean {
  if (!list || list.length === 0) return false;
  return list.some(item => /ebpf|obi|beyla/i.test(item));
}
