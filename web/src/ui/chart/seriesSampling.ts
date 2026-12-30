import type { ChartBlockData, ChartSeries } from './chartData';

type Samples = Pick<ChartSeries, 'points' | 'step_ms' | 'sampling' | 'coverage'>;
export type SamplingNotice = 'gaps' | 'unknownStep';

/** Space below the exported axes for a single line of sample coverage. */
export const SAMPLING_NOTE_HEIGHT = 24;

// A legacy plot may still show local runs, but a single interval cannot establish
// a cadence. A lower median keeps one long gap from overriding a short interval.
function legacyLimit(points: Samples['points']) {
  const deltas: number[] = [];
  for (let i = 1; i < points.length; i++) {
    const dt = points[i][0] - points[i - 1][0];
    if (dt > 0) deltas.push(dt);
  }
  if (deltas.length < 2) return 0;
  deltas.sort((a, b) => a - b);
  return deltas[Math.floor((deltas.length - 1) / 2)] * 1.5;
}

/** Keep breaks separate from the evidence so drawing never changes selection indices or table rows. */
export function seriesSampling({ points: raw = [], step_ms, sampling, coverage }: Samples, timeX = true) {
  // Stored replies already have ordered samples. A legacy report may not.
  const points = timeX && raw.some(([at], i) => i > 0 && at < raw[i - 1][0])
    ? [...raw].sort((a, b) => a[0] - b[0]) : raw;
  const periodic = timeX && sampling !== 'irregular';
  const step = periodic && step_ms && step_ms > 0 ? step_ms : undefined;
  const gaps = coverage?.gaps;
  const limit = periodic && !gaps ? step ?? legacyLimit(points) : Infinity;
  let missing = !!coverage?.partial || !!gaps?.length;
  const breakAfter = new Map<number, number>();
  let gap = 0;
  for (let i = 0; i < points.length; i++) {
    const [at, value] = points[i];
    if (!Number.isFinite(value)) missing = true;
    if (!i || !Number.isFinite(value) || !Number.isFinite(points[i - 1][1])) continue;
    const prev = points[i - 1][0];
    while (gaps && gap < gaps.length && gaps[gap][1] <= prev) gap++;
    if (gaps && gap < gaps.length && gaps[gap][0] < at) {
      breakAfter.set(i - 1, gaps[gap][0]);
    } else if (at - prev > limit) {
      breakAfter.set(i - 1, prev + (step ?? (at - prev) / 2));
      if (step) missing = true;
    }
  }
  const notice: SamplingNotice | undefined = timeX && missing ? 'gaps' : periodic && !step ? 'unknownStep' : undefined;
  // A single null is enough to break even a very long outage. Only renderers see it.
  const plot = breakAfter.size ? points.flatMap((p, i): Samples['points'] => {
    const at = breakAfter.get(i);
    return at === undefined ? [p] : [p, [at, null]];
  }) : points;
  return { plot, breakAfter, notice, canSummarize: !missing && !notice && sampling !== 'irregular' };
}

export function chartSampling(data: ChartBlockData) {
  const trend = !data.kind || data.kind === 'line' || data.kind === 'area';
  const series = trend ? data.series?.map(s => seriesSampling(s, data.time_x)) ?? [] : [];
  const notice: SamplingNotice | undefined = series.some(s => s.notice === 'gaps') || (trend && data.coverage?.partial)
    ? 'gaps' : series.find(s => s.notice)?.notice;
  return { series, notice };
}
