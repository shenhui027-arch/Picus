import type { LayoutPositions } from './api';

/** The saved layout of one flow canvas, keyed by the system filter it was arranged under. */
export function flowLayoutScope(selectedSystem: string): string {
  const raw = `flow:${selectedSystem}`;
  const safe = raw.replace(/[^A-Za-z0-9:_.-]/g, '.');
  // Names in other scripts all turn into dots; a hash of the original keeps them apart.
  if (safe === raw) return safe.slice(0, 200);
  let hash = 0x811c9dc5;
  for (const ch of raw) {
    hash ^= ch.codePointAt(0) ?? 0;
    hash = Math.imul(hash, 0x01000193) >>> 0;
  }
  return `${safe.slice(0, 190)}.${hash.toString(36)}`;
}

export interface LayoutHints {
  /** Column per component the user has placed. */
  ranks: Map<string, number>;
  /** Top-to-bottom order per column, the layered layout's order memory. */
  memory: Map<number, string[]>;
}

/** Turns saved positions into the hints the layered layout takes. Pure. */
export function layoutHints(positions: LayoutPositions | undefined): LayoutHints {
  const ranks = new Map<string, number>();
  const byRank = new Map<number, { key: string; y: number }[]>();
  for (const [key, p] of Object.entries(positions ?? {})) {
    if (!Number.isFinite(p?.x) || !Number.isFinite(p?.y)) continue;
    const rank = Math.round(p.x);
    ranks.set(key, rank);
    const list = byRank.get(rank) ?? [];
    list.push({ key, y: p.y });
    byRank.set(rank, list);
  }
  const memory = new Map<number, string[]>();
  for (const [rank, list] of byRank) {
    list.sort((a, b) => a.y - b.y || (a.key < b.key ? -1 : a.key > b.key ? 1 : 0));
    memory.set(rank, list.map(item => item.key));
  }
  return { ranks, memory };
}

/** Saves a whole arrangement: every component's column and place. Pure. */
export function positionsFromOrder(order: Map<number, string[]>, keep: (key: string) => boolean): LayoutPositions {
  const positions: LayoutPositions = {};
  for (const [rank, keys] of order) {
    keys.filter(keep).forEach((key, index) => {
      positions[key] = { x: rank, y: index };
    });
  }
  return positions;
}

export interface PlacedBox {
  x: number;
  y: number;
  w: number;
  h: number;
}

/**
 * Where a dragged card lands: the column whose centre is nearest the card's centre, and its place
 * among that column's cards by height. Returns the new order of every column. Pure.
 */
export function dropIntoOrder(
  order: Map<number, string[]>,
  boxes: ReadonlyMap<string, PlacedBox>,
  key: string,
  center: { x: number; y: number },
): Map<number, string[]> {
  const columns: { rank: number; x: number }[] = [];
  for (const [rank, keys] of order) {
    const xs = keys.filter(k => k !== key).map(k => boxes.get(k)).filter((b): b is PlacedBox => Boolean(b)).map(b => b.x + b.w / 2);
    if (xs.length > 0) columns.push({ rank, x: xs.reduce((a, b) => a + b, 0) / xs.length });
  }
  const next = new Map<number, string[]>();
  for (const [rank, keys] of order) next.set(rank, keys.filter(k => k !== key));
  if (columns.length === 0) return order;
  columns.sort((a, b) => Math.abs(a.x - center.x) - Math.abs(b.x - center.x) || a.rank - b.rank);
  const target = columns[0].rank;
  const list = next.get(target) ?? [];
  let index = list.length;
  for (let i = 0; i < list.length; i++) {
    const box = boxes.get(list[i]);
    if (box && center.y < box.y + box.h / 2) {
      index = i;
      break;
    }
  }
  list.splice(index, 0, key);
  next.set(target, list);
  return next;
}

/** The lane (system box) a point falls in, or null for none. Pure. */
export function laneAt(groups: ReadonlyMap<string, PlacedBox>, point: { x: number; y: number }): string | null {
  for (const [id, box] of groups) {
    if (point.x >= box.x && point.x <= box.x + box.w && point.y >= box.y && point.y <= box.y + box.h) return id;
  }
  return null;
}
