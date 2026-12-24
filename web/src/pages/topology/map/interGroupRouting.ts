const compare = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);
const round = (v: number) => Math.round(v * 10) / 10;
const CORNER = 8;
const pt = (p: { x: number; y: number }) => `${round(p.x)},${round(p.y)}`;

export const OUTER_CHANNEL_PAD = 12;
export const OUTER_CHANNEL_STEP = 8;

/** Least-squares placement (pool adjacent violators) keeping at least `gap` between consecutive items. */
export function placeRow(desired: number[], sizes: number[], gap: number): number[] {
  if (desired.length === 0) return [];
  const blocks: { start: number; count: number; offsetSum: number; desiredSum: number; totalSpan: number }[] = [];
  let cursor = 0;
  const prefix: number[] = [];
  for (let i = 0; i < sizes.length; i += 1) {
    prefix.push(cursor);
    cursor += sizes[i] + gap;
  }
  desired.forEach((want, index) => {
    blocks.push({
      start: index,
      count: 1,
      offsetSum: prefix[index],
      desiredSum: want,
      totalSpan: sizes[index] + gap,
    });
    while (blocks.length > 1) {
      const last = blocks[blocks.length - 1];
      const prev = blocks[blocks.length - 2];
      const prevFirst = (prev.desiredSum - prev.offsetSum + prev.count * prefix[prev.start]) / prev.count;
      const lastFirst = (last.desiredSum - last.offsetSum + last.count * prefix[last.start]) / last.count;
      const prevLastEnd = prevFirst + (prev.totalSpan - gap) + gap;
      if (prevLastEnd <= lastFirst) break;
      prev.count += last.count;
      prev.offsetSum += last.offsetSum;
      prev.desiredSum += last.desiredSum;
      prev.totalSpan += last.totalSpan;
      blocks.pop();
    }
  });
  const result = new Array<number>(desired.length);
  for (const block of blocks) {
    const base = (block.desiredSum - block.offsetSum) / block.count;
    for (let i = 0; i < block.count; i += 1) {
      const idx = block.start + i;
      result[idx] = base + prefix[idx];
    }
  }
  return result;
}

/** Longest-span-first interval track packer so long spans sit outermost without crossing shorter nested spans. */
export function packCorridorTracks(
  spans: { id: string; min: number; max: number }[],
  gap = 12,
): Map<string, number> {
  const trackOf = new Map<string, number>();
  const tracks: { min: number; max: number }[][] = [];
  const sorted = [...spans].sort(
    (a, b) => (b.max - b.min) - (a.max - a.min) || a.min - b.min || compare(a.id, b.id),
  );
  for (const span of sorted) {
    const lo = Math.min(span.min, span.max);
    const hi = Math.max(span.min, span.max);
    let assigned = -1;
    for (let t = 0; t < tracks.length; t += 1) {
      const occupied = tracks[t].some(iv => lo < iv.max + gap && iv.min < hi + gap);
      if (!occupied) {
        assigned = t;
        break;
      }
    }
    if (assigned < 0) {
      assigned = tracks.length;
      tracks.push([{ min: lo, max: hi }]);
    } else {
      tracks[assigned].push({ min: lo, max: hi });
    }
    trackOf.set(span.id, assigned);
  }
  return trackOf;
}

/** Simplifies collinear orthogonal waypoints and emits an SVG path with rounded corners. */
export function buildRoundedOrthogonalPath(rawPoints: { x: number; y: number }[]): { path: string; points: { x: number; y: number }[] } {
  const clean: { x: number; y: number }[] = [];
  for (const p of rawPoints) {
    const rounded = { x: round(p.x), y: round(p.y) };
    const prev = clean[clean.length - 1];
    if (!prev || Math.abs(prev.x - rounded.x) > 0.2 || Math.abs(prev.y - rounded.y) > 0.2) {
      clean.push(rounded);
    }
  }
  const points: { x: number; y: number }[] = [];
  for (const p of clean) {
    while (points.length >= 2) {
      const a = points[points.length - 2];
      const b = points[points.length - 1];
      const sameX = Math.abs(a.x - b.x) < 0.2 && Math.abs(b.x - p.x) < 0.2;
      const sameY = Math.abs(a.y - b.y) < 0.2 && Math.abs(b.y - p.y) < 0.2;
      if (sameX || sameY) points.pop();
      else break;
    }
    points.push(p);
  }
  if (points.length < 2) return { path: '', points };

  let d = `M${pt(points[0])}`;
  for (let i = 1; i < points.length - 1; i += 1) {
    const p = points[i - 1];
    const c = points[i];
    const n = points[i + 1];
    const len1 = Math.hypot(c.x - p.x, c.y - p.y);
    const len2 = Math.hypot(n.x - c.x, n.y - c.y);
    const r = Math.min(CORNER, len1 / 2, len2 / 2);
    if (r < 0.5) {
      d += `L${pt(c)}`;
      continue;
    }
    const into = { x: Math.sign(c.x - p.x), y: Math.sign(c.y - p.y) };
    const out = { x: Math.sign(n.x - c.x), y: Math.sign(n.y - c.y) };
    d += `L${pt({ x: c.x - into.x * r, y: c.y - into.y * r })}Q${pt(c)} ${pt({ x: c.x + out.x * r, y: c.y + out.y * r })}`;
  }
  d += `L${pt(points[points.length - 1])}`;
  return { path: d, points };
}

export interface GroupHorizBounds {
  x: number;
  right: number;
}

export interface InterGroupCandidate {
  link: { from: string; to: string; weight: number };
  rFrom: number;
  rTo: number;
  fromRegion: string;
  toRegion: string;
  fromSide: 'top' | 'bottom';
  toSide: 'top' | 'bottom';
  loGroupIdx: number;
  hiGroupIdx: number;
}

export interface InterGroupPlan extends InterGroupCandidate {
  fromBundleKey: string;
  toBundleKey: string;
  outerSide: 'left' | 'right';
  channelBaseX: number;
}

/** Computes horizontal extent [minX, maxX] across all blocked swimlanes for an inter-group edge. */
export function blockedGroupSpan(
  groupHoriz: readonly GroupHorizBounds[],
  loGroupIdx: number,
  hiGroupIdx: number,
): { minX: number; maxX: number } {
  let minX = Infinity;
  let maxX = -Infinity;
  for (let g = loGroupIdx; g <= hiGroupIdx; g += 1) {
    minX = Math.min(minX, groupHoriz[g].x);
    maxX = Math.max(maxX, groupHoriz[g].right);
  }
  return { minX, maxX };
}

/** Picks left vs right outer vertical channel around blocked swimlanes without invading the shared column. */
export function planInterGroupLink(
  item: InterGroupCandidate,
  groupHoriz: readonly GroupHorizBounds[],
  exitX: number,
  enterX: number,
  sharedLeftEdge: number,
  corridorCounts: ReadonlyMap<string, { src: Map<string, number>; dst: Map<string, number> }>,
): InterGroupPlan {
  const { minX, maxX } = blockedGroupSpan(groupHoriz, item.loGroupIdx, item.hiGroupIdx);
  const leftX = minX - OUTER_CHANNEL_PAD;
  const rightX = maxX + OUTER_CHANNEL_PAD;
  const rightFits = rightX + OUTER_CHANNEL_STEP * 2 <= sharedLeftEdge - 8;
  const leftDist = Math.abs(exitX - leftX) + Math.abs(enterX - leftX);
  const rightDist = Math.abs(exitX - rightX) + Math.abs(enterX - rightX);
  const outerSide: 'left' | 'right' = rightFits && rightDist < leftDist ? 'right' : 'left';
  const channelBaseX = outerSide === 'right' ? rightX : leftX;

  const fromRS = `${item.fromRegion}|${item.fromSide}`;
  const toRS = `${item.toRegion}|${item.toSide}`;
  const fromSrcCount = corridorCounts.get(fromRS)?.src.get(item.link.from) ?? 0;
  const toDstCount = corridorCounts.get(toRS)?.dst.get(item.link.to) ?? 0;
  const fromBundleKey =
    fromSrcCount > 1
      ? `${fromRS}|ig-src:${item.link.from}:${outerSide}`
      : `${fromRS}|ig:${item.link.from}>${item.link.to}`;
  const toBundleKey =
    toDstCount > 1
      ? `${toRS}|ig-dst:${item.link.to}:${outerSide}`
      : `${toRS}|ig:${item.link.from}>${item.link.to}`;

  return { ...item, fromBundleKey, toBundleKey, outerSide, channelBaseX };
}

/** Builds orthogonal waypoints for an inter-group edge routed around swimlane headers. */
export function buildInterGroupWaypoints(
  start: { x: number; y: number },
  end: { x: number; y: number },
  exitX: number,
  enterX: number,
  laneY: number,
  toLaneY: number,
  outerSide: 'left' | 'right',
  groupHoriz: readonly GroupHorizBounds[],
  loGroupIdx: number,
  hiGroupIdx: number,
  track: number,
): { x: number; y: number }[] {
  const { minX, maxX } = blockedGroupSpan(groupHoriz, loGroupIdx, hiGroupIdx);
  const channelX = round(
    outerSide === 'right'
      ? maxX + OUTER_CHANNEL_PAD + track * OUTER_CHANNEL_STEP
      : minX - OUTER_CHANNEL_PAD - track * OUTER_CHANNEL_STEP,
  );
  return [
    start,
    { x: exitX, y: start.y },
    { x: exitX, y: laneY },
    { x: channelX, y: laneY },
    { x: channelX, y: toLaneY },
    { x: enterX, y: toLaneY },
    { x: enterX, y: end.y },
    end,
  ];
}

/** Shifts all LR coordinates right so outer-left channels never produce negative X coordinates. */
export function shiftLayoutNonNegative<T extends { points: { x: number; y: number }[] }>(
  placedNodes: Map<string, { x: number; y: number; w: number; h: number }>,
  placedGroups: Map<string, { x: number; y: number; w: number; h: number }>,
  routes: Map<string, T>,
  rebuild: (pts: { x: number; y: number }[]) => T,
) {
  let minRouteX = 0;
  for (const route of routes.values()) {
    for (const p of route.points) {
      if (p.x < minRouteX) minRouteX = p.x;
    }
  }
  if (minRouteX >= 0) return;
  const shiftX = round(-minRouteX);
  for (const box of placedNodes.values()) box.x = round(box.x + shiftX);
  for (const box of placedGroups.values()) box.x = round(box.x + shiftX);
  for (const [id, route] of routes) {
    routes.set(id, rebuild(route.points.map(p => ({ x: p.x + shiftX, y: p.y }))));
  }
}
