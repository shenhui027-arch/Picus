import type { Snapshot } from './evidence';

/** Keep gaps between independent selections when restoring a static chart. */
export function selectedSpans(times: number[], selected: Set<number>): [number, number][] {
  const spans: [number, number][] = [];
  let open = false;
  for (const at of times) {
    if (!selected.has(at)) { open = false; continue; }
    if (open) spans[spans.length - 1][1] = at;
    else spans.push([at, at]);
    open = true;
  }
  return spans;
}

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
