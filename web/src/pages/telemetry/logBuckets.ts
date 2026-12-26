import { isErrorLevel, isWarnLevel, type TimeRange } from './common';
import type { VolumeResult } from './logsApi';

export interface LogBucket {
  time: number;
  error: number;
  warn: number;
  other: number;
}

/**
 * Loki stamps the end of a step relative to the query start. ES date_histogram stamps
 * the UTC-aligned start, including both partial buckets at the edges of [start, end].
 * Return bucket ends for the shared chart and brush.
 */
export function toLogBuckets(volume: VolumeResult, range: TimeRange, maxBars = 120): LogBucket[] {
  const step = Math.max(1, volume.step);
  const aligned = volume.source_kind === 'elasticsearch' || volume.source_kind === 'opensearch';
  const start = aligned ? Math.floor(range.start / step) * step : range.start;
  const span = (range.end - start) / step;
  const count = Math.max(1, Math.min(maxBars, aligned ? Math.floor(span) + 1 : Math.ceil(span)));
  const buckets: LogBucket[] = Array.from({ length: count }, (_, i) => ({
    time: (start + (i + 1) * step) * 1000,
    error: 0,
    warn: 0,
    other: 0,
  }));
  for (const series of volume.items) {
    const key = isErrorLevel(series.level) ? 'error' : isWarnLevel(series.level) ? 'warn' : 'other';
    for (const [time, n] of series.points) {
      const index = Math.floor((time / 1000 - start - (aligned ? 0 : step / 2)) / step);
      if (index >= 0) buckets[Math.min(count - 1, index)][key] += n;
    }
  }
  return buckets;
}
