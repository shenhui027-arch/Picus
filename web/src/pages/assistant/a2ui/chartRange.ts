import type { Snapshot } from './evidence';

export function sampleTimes(snapshot: Snapshot): number[] {
  return [...new Set(snapshot.items.flatMap(item => item.points.flatMap(([at, value]) =>
    value === null ? [] : [at])))].sort((a, b) => a - b);
}

/** A click snaps to one sample. A drag never borrows samples from outside its interval. */
export function sampleRange(times: number[], from: number, to: number): [number, number] | undefined {
  if (!times.length) return;
  if (from === to) {
    const at = times.reduce((best, time) => Math.abs(time - from) < Math.abs(best - from) ? time : best);
    return [at, at];
  }
  const inside = times.filter(at => at >= Math.min(from, to) && at <= Math.max(from, to));
  if (inside.length) return [inside[0], inside[inside.length - 1]];
}
