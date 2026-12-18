import type { TimeRange, TraceMetricNames } from './common';
import { exactly } from './links';
import type { RangeSeries } from './metricsApi';

export type Scope = { service: string; namespace: string; environment: string };
export type Metric = 'rps' | 'errorRate' | 'p99';

// Same inbound kinds, status coverage and duration units as telemetry.spanErrorRate.
// Aggregate the counters before dividing. Never average individual service P99s.
export function trafficQueries(m: TraceMetricNames | null | undefined, scope?: Scope) {
  if (!m?.inbound_matcher || !m.span_requests || (scope && !scope.service)) return { rps: '', errorRate: '', p99: '' };
  const match = scope ? [m.inbound_matcher, exactly(m.service_label, scope.service),
    exactly('service_namespace', scope.namespace), exactly('deployment_environment', scope.environment)].join(',') : m.inbound_matcher;
  const rate = (filter = '') => `sum(rate(${m.span_requests}{${match}${filter}}[5m]))`;
  const rps = rate();
  const errorRate = m.error_matcher && m.status_label
    ? `(${rate(',' + m.error_matcher)} or (${rps} * 0)) / (${rps} > 0) unless ${rate(',' + exactly(m.status_label, ''))}` : '';
  const p99 = m.span_duration && m.duration_unit
    ? `histogram_quantile(0.99, sum by (le) (rate(${m.span_duration}{${match}}[5m])))${m.duration_unit === 's' ? ' * 1000' : ''}` : '';
  return { rps, errorRate, p99 };
}

type Result = { items: RangeSeries[]; step: number; warnings: string[] };
type Point = [number, number | null];

// Keep gaps and the end of the requested window. A sparse response must not
// promote an old sample to a current reading or draw a line through an outage.
export function samples(range: TimeRange, result?: Result): Point[] {
  if (!result || result.warnings?.length || result.items?.length !== 1 || !(result.step > 0)) return [];
  const series = new Map(result.items[0].points);
  const points: Point[] = [];
  for (let at = range.start; at <= range.end; at += result.step) {
    const value = series.get(at * 1000);
    points.push([at * 1000, value != null && Number.isFinite(value) ? value : null]);
  }
  return points;
}

export function failureRates(calls: Point[], rates: Point[]): Point[] {
  const byTime = new Map(rates);
  return calls.map(([at, total]) => {
    const rate = byTime.get(at);
    return [at, total != null && rate != null ? total * rate : null];
  });
}
