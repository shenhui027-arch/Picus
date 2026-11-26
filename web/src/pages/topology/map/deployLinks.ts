/**
 * Orthogonal gap-routing for deployment view hover links (docs/设计/拓扑视觉复审.md §2.3):
 * routes leave and enter card side edges and travel exclusively through column gutters or
 * the top corridor so lines never cross over card text. Pure geometry.
 */

export interface Rect {
  left: number;
  top: number;
  right: number;
  bottom: number;
}

export interface DeployMemberAnchor {
  hostId: number;
  col: number;
  card: Rect;
  chipY: number;
}

export interface DeployGapRoute {
  id: string;
  path: string;
  points: { x: number; y: number }[];
  from: { x: number; y: number };
  to: { x: number; y: number };
}

const round = (v: number) => Math.round(v * 10) / 10;
const pt = (p: { x: number; y: number }) => `${round(p.x)},${round(p.y)}`;

function roundedOrthogonalPath(points: { x: number; y: number }[]): string {
  if (points.length < 2) return '';
  const deduped: { x: number; y: number }[] = [];
  for (const p of points) {
    const prev = deduped[deduped.length - 1];
    if (!prev || Math.abs(prev.x - p.x) > 0.4 || Math.abs(prev.y - p.y) > 0.4) {
      deduped.push({ x: round(p.x), y: round(p.y) });
    }
  }
  const clean: { x: number; y: number }[] = [];
  for (const p of deduped) {
    while (clean.length >= 2) {
      const a = clean[clean.length - 2];
      const b = clean[clean.length - 1];
      const sameX = Math.abs(a.x - b.x) < 0.4 && Math.abs(b.x - p.x) < 0.4;
      const sameY = Math.abs(a.y - b.y) < 0.4 && Math.abs(b.y - p.y) < 0.4;
      if (sameX || sameY) clean.pop();
      else break;
    }
    clean.push(p);
  }
  if (clean.length < 2) return '';

  let path = `M${pt(clean[0])}`;
  for (let i = 1; i < clean.length - 1; i += 1) {
    const p = clean[i - 1];
    const c = clean[i];
    const n = clean[i + 1];
    const len1 = Math.hypot(c.x - p.x, c.y - p.y);
    const len2 = Math.hypot(n.x - c.x, n.y - c.y);
    const r = Math.min(7, len1 / 2, len2 / 2);
    if (r < 0.5) {
      path += `L${pt(c)}`;
      continue;
    }
    const into = { x: Math.sign(c.x - p.x), y: Math.sign(c.y - p.y) };
    const out = { x: Math.sign(n.x - c.x), y: Math.sign(n.y - c.y) };
    path += `L${pt({ x: c.x - into.x * r, y: c.y - into.y * r })}Q${pt(c)} ${pt({ x: c.x + out.x * r, y: c.y + out.y * r })}`;
  }
  path += `L${pt(clean[clean.length - 1])}`;
  return path;
}

function gutterAfterCol(
  col: number,
  colBounds: { left: number; right: number }[],
  fallbackRight: number,
): number {
  const cur = colBounds[col];
  const next = colBounds[col + 1];
  if (cur && next) return (cur.right + next.left) / 2;
  if (cur) return cur.right + 10;
  return fallbackRight + 10;
}

/** Connects all hovered unit member anchors along column gaps and the top corridor without overlapping cards. */
export function routeDeployUnitLinks(
  anchors: DeployMemberAnchor[],
  colBounds: { left: number; right: number }[],
  topCorridorY = 10,
): DeployGapRoute[] {
  if (anchors.length < 2) return [];

  const sorted = [...anchors].sort(
    (a, b) => a.col - b.col || a.chipY - b.chipY || a.hostId - b.hostId,
  );

  const routes: DeployGapRoute[] = [];
  let skipCorridorIdx = 0;

  for (let i = 0; i < sorted.length - 1; i += 1) {
    const a = sorted[i];
    const b = sorted[i + 1];
    const clampYa = Math.max(a.card.top + 8, Math.min(a.card.bottom - 8, a.chipY));
    const clampYb = Math.max(b.card.top + 8, Math.min(b.card.bottom - 8, b.chipY));

    let points: { x: number; y: number }[];
    if (b.col === a.col) {
      const gx = gutterAfterCol(a.col, colBounds, Math.max(a.card.right, b.card.right));
      points = [
        { x: a.card.right, y: clampYa },
        { x: gx, y: clampYa },
        { x: gx, y: clampYb },
        { x: b.card.right, y: clampYb },
      ];
    } else if (b.col === a.col + 1) {
      const gx = gutterAfterCol(a.col, colBounds, a.card.right);
      points = [
        { x: a.card.right, y: clampYa },
        { x: gx, y: clampYa },
        { x: gx, y: clampYb },
        { x: b.card.left, y: clampYb },
      ];
    } else {
      const gx1 = gutterAfterCol(a.col, colBounds, a.card.right);
      const gx2 = gutterAfterCol(b.col - 1, colBounds, b.card.left - 10);
      const corridorY = Math.max(4, topCorridorY - skipCorridorIdx * 4);
      skipCorridorIdx += 1;
      points = [
        { x: a.card.right, y: clampYa },
        { x: gx1, y: clampYa },
        { x: gx1, y: corridorY },
        { x: gx2, y: corridorY },
        { x: gx2, y: clampYb },
        { x: b.card.left, y: clampYb },
      ];
    }

    const path = roundedOrthogonalPath(points);
    if (!path) continue;
    routes.push({
      id: `${a.hostId}->${b.hostId}`,
      path,
      points,
      from: points[0],
      to: points[points.length - 1],
    });
  }

  return routes;
}
