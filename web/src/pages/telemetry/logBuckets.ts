import { isErrorLevel, isWarnLevel, type TimeRange } from './common';
import type { VolumeResult } from './logsApi';

export interface LogBucket {
  time: number;
  error: number;
  warn: number;
  other: number;
}

/**
 * Folds per-level Loki volume series into fixed-width buckets covering the whole range.
 * Points are Unix ms stamped at the END of their step (t-step, t].
 */
export function toLogBuckets(volume: VolumeResult, range: TimeRange, maxBars = 120): LogBucket[] {
  const step = Math.max(1, volume.step);
  const count = Math.max(1, Math.min(maxBars, Math.ceil((range.end - range.start) / step)));
  const buckets: LogBucket[] = Array.from({ length: count }, (_, i) => ({
    time: (range.start + (i + 1) * step) * 1000,
    error: 0,
    warn: 0,
    other: 0,
  }));
  for (const series of volume.items) {
    const key = isErrorLevel(series.level) ? 'error' : isWarnLevel(series.level) ? 'warn' : 'other';
    for (const [time, n] of series.points) {
      const index = Math.floor((time / 1000 - step / 2 - range.start) / step);
      if (index >= 0) buckets[Math.min(count - 1, index)][key] += n;
    }
  }
  return buckets;
}
