import { describe, expect, it } from 'vitest';
import { roundCeiling, scatterLayout } from './TraceScatter';
import type { TraceSummary } from './tracesApi';

function trace(id: string, start: number, duration: number, errors = 0): TraceSummary {
  return { trace_id: id, root_service: 'api', root_name: 'GET /', start, duration_ms: duration, span_count: 3, error_count: errors, services: ['api'] };
}

describe('roundCeiling', () => {
  it('rounds up to 1, 2, 2.5 or 5 times a power of ten', () => {
    expect(roundCeiling(0)).toBe(1);
    expect(roundCeiling(0.7)).toBe(1);
    expect(roundCeiling(180)).toBe(200);
    expect(roundCeiling(201)).toBe(250);
    expect(roundCeiling(2300)).toBe(2500);
    expect(roundCeiling(5000)).toBe(5000);
    expect(roundCeiling(7200)).toBe(10000);
  });
});

describe('scatterLayout', () => {
  it('puts later traces to the right and slower traces higher and larger', () => {
    const { points, plot } = scatterLayout([trace('a', 1_000_000, 100), trace('b', 1_060_000, 400)], 600, 260);
    const [a, b] = points;
    expect(a.x).toBeLessThan(b.x);
    expect(a.y).toBeGreaterThan(b.y);
    expect(a.r).toBeLessThan(b.r);
    for (const point of points) {
      expect(point.x).toBeGreaterThan(plot.left);
      expect(point.x).toBeLessThan(plot.right);
      expect(point.y).toBeGreaterThanOrEqual(plot.top);
      expect(point.y).toBeLessThanOrEqual(plot.bottom);
    }
  });

  it('covers the traces own span of time, padded, and tops the duration axis at a round value', () => {
    const { span, yTicks, plot } = scatterLayout([trace('a', 1_000_000, 180), trace('b', 1_100_000, 90)], 600, 260);
    expect(span).toEqual([996_000, 1_104_000]);
    expect(yTicks.map(tick => tick.ms)).toEqual([0, 100, 200]);
    expect(yTicks[0].y).toBe(plot.bottom);
    expect(yTicks[2].y).toBe(plot.top);
  });

  it('keeps a single trace and an unmeasured width inside the drawing', () => {
    const one = scatterLayout([trace('a', 1_000_000, 0)], 600, 260);
    expect(one.span).toEqual([999_000, 1_001_000]);
    expect(one.points[0].x).toBeCloseTo((one.plot.left + one.plot.right) / 2);
    expect(one.points[0].y).toBe(one.plot.bottom);
    const narrow = scatterLayout([trace('a', 1_000_000, 50)], 0, 0);
    expect(Number.isFinite(narrow.points[0].x)).toBe(true);
    expect(Number.isFinite(narrow.points[0].y)).toBe(true);
    expect(scatterLayout([], 600, 260).points).toEqual([]);
  });
});
