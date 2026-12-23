const round = (v: number) => Math.round(v * 10) / 10;
const SKIP_CHANNEL_STEP = 10;

export interface UsedSkipChannel {
  x: number;
  minR: number;
  maxR: number;
}

/** Pick the nearest column shared by all intervening rows, allowing a
 * fallback to the right of the chart if every internal gap is occupied. */
export function pickSkipChannelX(
  rowObstacles: ReadonlyMap<number, { min: number; max: number }[]>,
  minR: number,
  maxR: number,
  wantX: number,
  usedChannels: readonly UsedSkipChannel[],
  contentLeft = 0,
): number {
  const combined: { min: number; max: number }[] = [];
  for (let r = minR + 1; r < maxR; r += 1) {
    combined.push(...(rowObstacles.get(r) ?? []));
  }
  combined.sort((a, b) => a.min - b.min);
  const merged: { min: number; max: number }[] = [];
  for (const iv of combined) {
    const last = merged[merged.length - 1];
    if (last && iv.min <= last.max) last.max = Math.max(last.max, iv.max);
    else merged.push({ ...iv });
  }

  const leftEdge = Math.max(0, contentLeft - 10);
  const boundedFree: { min: number; max: number }[] = [];
  let cur = leftEdge;
  for (const obs of merged) {
    if (obs.min >= cur + 6) boundedFree.push({ min: cur, max: obs.min });
    cur = Math.max(cur, obs.max);
  }
  const rightStart = Math.max(cur, contentLeft);

  const isFree = (cand: number) =>
    !usedChannels.some(
      u => u.minR < maxR && minR < u.maxR && Math.abs(u.x - cand) < SKIP_CHANNEL_STEP,
    );

  let best: number | null = null;
  let bestDist = Infinity;

  for (const iv of boundedFree) {
    const anchor = round(Math.max(iv.min, Math.min(iv.max, wantX)));
    const maxSteps = Math.ceil(Math.max(anchor - iv.min, iv.max - anchor) / SKIP_CHANNEL_STEP);
    let found: number | null = null;
    for (let step = 0; step <= maxSteps; step += 1) {
      const cands =
        step === 0
          ? [anchor]
          : [round(anchor + step * SKIP_CHANNEL_STEP), round(anchor - step * SKIP_CHANNEL_STEP)];
      for (const cand of cands) {
        if (cand >= iv.min && cand <= iv.max && isFree(cand)) {
          found = cand;
          break;
        }
      }
      if (found !== null) break;
    }
    if (found === null) {
      for (const edgeCand of [round(iv.min), round(iv.max), round((iv.min + iv.max) / 2)]) {
        if (edgeCand >= iv.min && edgeCand <= iv.max && isFree(edgeCand)) {
          found = edgeCand;
          break;
        }
      }
    }
    if (found !== null) {
      const dist = Math.abs(found - wantX);
      if (dist < bestDist) {
        bestDist = dist;
        best = found;
      }
    }
  }

  const rightAnchor = round(Math.max(rightStart, wantX));
  for (let step = 0; ; step += 1) {
    const cands =
      step === 0
        ? [rightAnchor]
        : [round(rightAnchor + step * SKIP_CHANNEL_STEP), round(rightAnchor - step * SKIP_CHANNEL_STEP)];
    for (const cand of cands) {
      if (cand >= rightStart && isFree(cand)) {
        const dist = Math.abs(cand - wantX);
        if (dist < bestDist) return cand;
        return best ?? cand;
      }
    }
  }
}
