import { isErrorLevel, isWarnLevel, type TimeRange } from './common';
import { logVolumeGrid, type VolumeResult } from './logsApi';

export interface LogBucket {
  time: number;
  labelTime: number;
  error: number;
  warn: number;
  other: number;
}

/** Bucket ends drive the brush. Label times match the data source. */
export function toLogBuckets(volume: VolumeResult, range: TimeRange, maxBars = 120): LogBucket[] {
  const grid = logVolumeGrid(volume, range);
  const count = Math.max(1, Math.min(maxBars, grid.count));
  const buckets: LogBucket[] = Array.from({ length: count }, (_, i) => ({
    time: grid.endTime(i),
    labelTime: grid.labelTime(i),
    error: 0,
    warn: 0,
    other: 0,
  }));
  for (const series of volume.items) {
    const key = isErrorLevel(series.level) ? 'error' : isWarnLevel(series.level) ? 'warn' : 'other';
    for (const [time, n] of series.points) {
      const index = grid.indexAt(time);
      if (index >= 0) buckets[Math.min(count - 1, index)][key] += n;
    }
  }
  return buckets;
}
