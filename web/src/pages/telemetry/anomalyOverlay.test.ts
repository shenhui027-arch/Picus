import { describe, expect, it, vi } from 'vitest';

vi.mock('../../i18n', () => ({ default: { exists: () => false, t: (key: string) => key } }));

const { buildOverlaySeries } = await import('./anomalyOverlay');
const { exploreTabParams } = await import('./ExploreTabs');

describe('buildOverlaySeries', () => {
  it('pairs single-object value and upper series with filled solid primary and dashed warn upper bound', () => {
    const series = buildOverlaySeries(
      [{ labels: { __name__: 'picus_anomaly:svc_latency:value', service: 'svc-a' }, points: [[1000, 0.25]] }],
      [{ labels: { __name__: 'picus_anomaly:svc_latency:upper', service: 'svc-a' }, points: [[1000, 0.45]] }],
      { current: '当前值', upper: '基线上界' },
    );

    expect(series).toEqual([
      { name: 'svc-a · 当前值', points: [[1000, 0.25]], colorVar: '--color-series-1', fill: true },
      { name: 'svc-a · 基线上界', points: [[1000, 0.45]], colorVar: '--color-warn', dash: [5, 4] },
    ]);
  });

  it('pairs multiple objects by matching series colors and supports multi-label and missing-pair series', () => {
    const series = buildOverlaySeries(
      [
        { labels: { namespace: 'ns-1', pod: 'pod-a' }, points: [[1000, 0.1]] },
        { labels: { namespace: 'ns-1', pod: 'pod-b' }, points: [[1000, 0.3]] },
      ],
      [
        { labels: { pod: 'pod-b', namespace: 'ns-1' }, points: [[1000, 0.5]] },
        { labels: { namespace: 'ns-2', pod: 'pod-c' }, points: [[1000, 0.6]] },
      ],
      { current: 'Current', upper: 'Upper bound' },
    );

    expect(series).toEqual([
      { name: 'namespace=ns-1, pod=pod-a · Current', points: [[1000, 0.1]], colorVar: '--color-series-1', fill: false },
      { name: 'namespace=ns-1, pod=pod-b · Current', points: [[1000, 0.3]], colorVar: '--color-series-2', fill: false },
      { name: 'namespace=ns-1, pod=pod-b · Upper bound', points: [[1000, 0.5]], colorVar: '--color-series-2', dash: [5, 4] },
      { name: 'namespace=ns-2, pod=pod-c · Upper bound', points: [[1000, 0.6]], colorVar: '--color-series-3', dash: [5, 4] },
    ]);
  });

  it('omits prefix when series has no object labels', () => {
    const series = buildOverlaySeries(
      [{ labels: { __name__: 'val' }, points: [[1000, 1]] }],
      [{ labels: { __name__: 'up' }, points: [[1000, 2]] }],
      { current: 'Current', upper: 'Upper bound' },
    );
    expect(series.map(s => s.name)).toEqual(['Current', 'Upper bound']);
  });
});

describe('exploreTabParams', () => {
  it('preserves anomaly overlay params when returning to metrics tab', () => {
    const params = new URLSearchParams({
      tab: 'logs',
      query: 'picus_anomaly:x:value',
      upper: 'picus_anomaly:x:upper',
      unit: 'seconds',
      title: '延迟',
      range: '3600',
    });
    const next = exploreTabParams(params, 'logs', 'metrics');
    expect(next.get('query')).toBe('picus_anomaly:x:value');
    expect(next.get('upper')).toBe('picus_anomaly:x:upper');
    expect(next.get('unit')).toBe('seconds');
    expect(next.get('title')).toBe('延迟');
    expect(next.get('range')).toBe('3600');
  });
});
