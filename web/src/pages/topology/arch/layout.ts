import type { ArchComponent, ArchLink, ArchTier, ArchTierKey, ArchView } from './api';

/** A placed box, in diagram units (1 unit = 1 CSS px at zoom 1). */
export interface ArchBox {
  key: string; // ArchComponent.key, or "tier:<key>" / "group:<key>" for frames
  kind: 'tier' | 'group' | 'component';
  x: number;
  y: number;
  w: number;
  h: number;
}

/** A routed component link: an orthogonal path via inter-tier corridors. */
export interface ArchRoute {
  link: ArchLink;
  path: string; // SVG path data
  arrow: string; // SVG path data of the arrowhead at the target
  label: { x: number; y: number } | null; // where the rate label goes; null when the link has no rps
}

/** An aggregated tier-to-tier summary arrow shown in the overview. */
export interface ArchTierRoute {
  fromTier: ArchTierKey;
  toTier: ArchTierKey;
  fromTierIdx: number;
  toTierIdx: number;
  count: number;
  status: 'ok' | 'warn' | 'bad';
  path: string;
  arrow: string;
  origin: { x: number; y: number };
  label: { x: number; y: number };
}

export interface ArchLayoutOptions {
  /** When set, routes only this component's direct upstream and downstream links. */
  focusKey?: string | null;
  /** When true, routes all valid component links (used when exporting with component links). */
  includeComponentLinks?: boolean;
}

export interface ArchLayout {
  width: number;
  height: number;
  boxes: ArchBox[];
  routes: ArchRoute[];
  tierRoutes: ArchTierRoute[];
  /** Total valid component-to-component links (excluding self-links and missing endpoints). */
  totalLinks: number;
}

export const ARCH_TIER_ORDER: readonly ArchTierKey[] = [
  'entry',
  'access',
  'app',
  'middleware',
  'data',
  'observability',
  'infra',
];

export const ARCH_LABEL_W = 108;

const PAD_X = 24;
const PAD_TOP = 24;
const PAD_BOTTOM = 44;
const BAND_PAD_X = 16;
const BAND_PAD_Y = 14;
const CARD_GAP_X = 14;
const CARD_GAP_Y = 12;
const GROUP_HEAD_H = 28;
const GROUP_PAD_X = 12;
const GROUP_PAD_BOTTOM = 12;
const GROUP_GAP_X = 16;
const GROUP_GAP_Y = 14;
const TIER_GAP_Y = 48;
const TRACK_STEP = 11;
const SKIP_RAIL_PAD = 12;
const SKIP_RAIL_STEP = 16;
const CORNER = 6;
const ARROW = 7;

const round = (n: number) => Math.round(n * 10) / 10;
const pt = (x: number, y: number) => `${round(x)},${round(y)}`;

/** Estimates single-line text width without DOM measurement so layoutArchitecture stays pure. */
export function estimateTextWidth(text: string, fontSize: number): number {
  let units = 0;
  for (const ch of text) {
    const cp = ch.codePointAt(0) ?? 0;
    if (cp >= 0x2e80) {
      units += 1.0 * fontSize;
    } else if (cp >= 0x41 && cp <= 0x5a) {
      units += 0.72 * fontSize;
    } else if (ch === 'i' || ch === 'l' || ch === 'I' || ch === '1' || ch === '.' || ch === ':' || ch === '-' || ch === '/' || ch === ' ') {
      units += 0.36 * fontSize;
    } else {
      units += 0.6 * fontSize;
    }
  }
  return Math.ceil(units * 1.06 + 6);
}

export function formatArchRps(rps: number): string {
  if (rps >= 1000) return `${(rps / 1000).toFixed(1)}k/s`;
  if (rps >= 10) return `${Math.round(rps)}/s`;
  return `${rps.toFixed(1)}/s`;
}

export function formatArchHosts(
  hosts: string[],
  formatMore?: (shown: string, totalCount: number) => string,
): string {
  if (!hosts || hosts.length === 0) return '';
  if (hosts.length <= 2) {
    const joined = hosts.join(', ');
    if (joined.length <= 26) return joined;
  }
  const picked: string[] = [];
  let len = 0;
  for (const host of hosts) {
    if (picked.length >= 2) break;
    const sep = picked.length > 0 ? 2 : 0;
    if (picked.length > 0 && len + sep + host.length > 18) break;
    picked.push(host);
    len += sep + host.length;
  }
  if (picked.length === 0) picked.push(hosts[0]);
  const shown = picked.join(', ');
  if (picked.length >= hosts.length) return shown;
  return formatMore ? formatMore(shown, hosts.length) : `${shown} 等 ${hosts.length} 台`;
}

function componentSize(comp: ArchComponent, compact: boolean): { w: number; h: number } {
  const nameW = estimateTextWidth(comp.name, 13);
  const countBadgeW = comp.instances > 1 ? 8 + estimateTextWidth(`×${comp.instances}`, 11) + 14 : 0;
  const contentW = 12 + 28 + 10 + nameW + countBadgeW + 12;
  const minW = compact ? 136 : 164;
  return {
    w: Math.max(minW, Math.ceil(contentW)),
    h: compact ? 44 : 58,
  };
}

interface PlacedCompDraft {
  comp: ArchComponent;
  box: ArchBox; // x relative to tier left (or content left), y relative to tier top
  rowIdx: number;
}

interface PlacedGroupDraft {
  key: string;
  title: string;
  hasFrame: boolean;
  box: ArchBox; // x, y relative to tier top-left
  comps: PlacedCompDraft[];
}

interface PlacedTierDraft {
  tier: ArchTier;
  tierIdx: number;
  w: number;
  h: number;
  groups: PlacedGroupDraft[];
  comps: PlacedCompDraft[];
}

function packCards(
  components: ArchComponent[],
  maxRowW: number,
  compact: boolean,
  offsetX: number,
  offsetY: number,
): { comps: PlacedCompDraft[]; usedW: number; usedH: number; rowCount: number } {
  const comps: PlacedCompDraft[] = [];
  if (components.length === 0) {
    return { comps, usedW: 0, usedH: 0, rowCount: 0 };
  }
  const cardH = compact ? 44 : 58;
  let curX = 0;
  let curY = 0;
  let rowIdx = 0;
  let maxRowUsed = 0;

  for (const comp of components) {
    const { w, h } = componentSize(comp, compact);
    if (curX > 0 && curX + w > maxRowW) {
      maxRowUsed = Math.max(maxRowUsed, curX - CARD_GAP_X);
      curX = 0;
      curY += cardH + CARD_GAP_Y;
      rowIdx += 1;
    }
    comps.push({
      comp,
      rowIdx,
      box: {
        key: comp.key,
        kind: 'component',
        x: offsetX + curX,
        y: offsetY + curY,
        w,
        h,
      },
    });
    curX += w + CARD_GAP_X;
  }
  maxRowUsed = Math.max(maxRowUsed, curX - CARD_GAP_X);
  const rowCount = rowIdx + 1;
  const usedH = curY + cardH;
  return { comps, usedW: maxRowUsed, usedH, rowCount };
}

function layoutTierContent(tier: ArchTier, tierIdx: number, tierInnerW: number, skipRailW: number): PlacedTierDraft {
  const allComponents = tier.groups.flatMap(g => g.components);
  const compact = allComponents.length > 0 && allComponents.every(c => !c.hosts || c.hosts.length === 0);
  const hasTitledGroup = tier.groups.some(g => g.title.trim().length > 0);
  const contentLeft = ARCH_LABEL_W + skipRailW + BAND_PAD_X;

  if (!hasTitledGroup) {
    const packed = packCards(allComponents, tierInnerW, compact, contentLeft, BAND_PAD_Y);
    const contentW = Math.max(tierInnerW, packed.usedW);
    const tierW = ARCH_LABEL_W + skipRailW + BAND_PAD_X * 2 + contentW;
    const tierH = BAND_PAD_Y * 2 + Math.max(compact ? 44 : 58, packed.usedH);
    return {
      tier,
      tierIdx,
      w: tierW,
      h: tierH,
      groups: [],
      comps: packed.comps,
    };
  }

  // Tier with titled groups (e.g. TierApp): determine per-group inner width first.
  const naturalWidths = tier.groups.map(group => {
    const cardsW = group.components.reduce((sum, c, idx) => sum + componentSize(c, compact).w + (idx > 0 ? CARD_GAP_X : 0), 0);
    const titleW = group.title ? estimateTextWidth(group.title, 12) + 24 : 0;
    const hasFrame = group.title.trim().length > 0;
    const inner = Math.max(cardsW, titleW, compact ? 136 : 164);
    return inner + (hasFrame ? GROUP_PAD_X * 2 : 0);
  });
  const totalNaturalW = naturalWidths.reduce((s, w, idx) => s + w + (idx > 0 ? GROUP_GAP_X : 0), 0);
  const singleRowGroups = totalNaturalW <= tierInnerW;

  const sizedGroups = tier.groups.map((group, idx) => {
    const hasFrame = group.title.trim().length > 0;
    const padX = hasFrame ? GROUP_PAD_X : 0;
    const maxCardW = group.components.reduce((m, c) => Math.max(m, componentSize(c, compact).w), compact ? 136 : 164);
    const titleW = hasFrame ? estimateTextWidth(group.title, 12) + 24 : 0;
    let targetInnerW: number;
    if (singleRowGroups) {
      targetInnerW = naturalWidths[idx] - padX * 2;
    } else if (group.components.length > 6) {
      targetInnerW = Math.max(maxCardW, titleW, tierInnerW - padX * 2);
    } else {
      const twoColCap = Math.floor((tierInnerW - GROUP_GAP_X) / 2) - padX * 2;
      targetInnerW = Math.max(maxCardW, titleW, twoColCap);
    }
    const packed = packCards(
      group.components,
      targetInnerW,
      compact,
      padX,
      hasFrame ? GROUP_HEAD_H : 0,
    );
    const innerW = Math.max(titleW, packed.usedW, maxCardW);
    const groupW = innerW + padX * 2;
    const groupH = (hasFrame ? GROUP_HEAD_H + GROUP_PAD_BOTTOM : 0) + Math.max(compact ? 44 : 58, packed.usedH);
    return { group, hasFrame, groupW, groupH, packed };
  });

  // Pack groups onto shelves within tierInnerW.
  interface ShelfItem {
    group: (typeof sizedGroups)[number];
    x: number;
  }
  const shelves: { items: ShelfItem[]; height: number; width: number }[] = [];
  let curShelf: ShelfItem[] = [];
  let curX = 0;

  const flushShelf = () => {
    if (curShelf.length === 0) return;
    const height = Math.max(...curShelf.map(s => s.group.groupH));
    const last = curShelf[curShelf.length - 1];
    shelves.push({ items: curShelf, height, width: last.x + last.group.groupW });
    curShelf = [];
    curX = 0;
  };

  for (const sg of sizedGroups) {
    if (curShelf.length > 0 && curX + sg.groupW > tierInnerW) {
      flushShelf();
    }
    curShelf.push({ group: sg, x: curX });
    curX += sg.groupW + GROUP_GAP_X;
  }
  flushShelf();

  const placedGroups: PlacedGroupDraft[] = [];
  const placedComps: PlacedCompDraft[] = [];
  let curY = BAND_PAD_Y;
  let maxShelfW = 0;

  for (let shelfIdx = 0; shelfIdx < shelves.length; shelfIdx += 1) {
    const shelf = shelves[shelfIdx];
    maxShelfW = Math.max(maxShelfW, shelf.width);
    for (const item of shelf.items) {
      const gx = contentLeft + item.x;
      const gy = curY;
      const groupDraftComps: PlacedCompDraft[] = item.group.packed.comps.map(c => ({
        comp: c.comp,
        rowIdx: shelfIdx * 100 + c.rowIdx,
        box: {
          ...c.box,
          x: gx + c.box.x,
          y: gy + c.box.y,
        },
      }));
      placedComps.push(...groupDraftComps);
      placedGroups.push({
        key: item.group.group.key,
        title: item.group.group.title,
        hasFrame: item.group.hasFrame,
        box: {
          key: `group:${item.group.group.key}`,
          kind: 'group',
          x: gx,
          y: gy,
          w: item.group.groupW,
          h: shelf.height,
        },
        comps: groupDraftComps,
      });
    }
    curY += shelf.height + GROUP_GAP_Y;
  }

  const contentW = Math.max(tierInnerW, maxShelfW);
  const tierW = ARCH_LABEL_W + skipRailW + BAND_PAD_X * 2 + contentW;
  const tierH = curY - GROUP_GAP_Y + BAND_PAD_Y;
  return {
    tier,
    tierIdx,
    w: tierW,
    h: tierH,
    groups: placedGroups,
    comps: placedComps,
  };
}

interface PlacedCompRef {
  comp: ArchComponent;
  box: ArchBox;
  tierIdx: number;
  rowIdx: number;
}

type RouteCategory = 'adjacentDown' | 'adjacentUp' | 'skipDown' | 'skipUp' | 'sameTier';

interface RoutedLinkPlan {
  link: ArchLink;
  from: PlacedCompRef;
  to: PlacedCompRef;
  category: RouteCategory;
  corridorIdx: number;
  corridorTrack: number;
}

interface Point {
  x: number;
  y: number;
}

function arrowAtTip(tip: Point, dir: Point): string {
  const base = { x: tip.x - dir.x * ARROW, y: tip.y - dir.y * ARROW };
  const side = { x: -dir.y * (ARROW / 2), y: dir.x * (ARROW / 2) };
  return `M${pt(tip.x, tip.y)}L${pt(base.x + side.x, base.y + side.y)}L${pt(base.x - side.x, base.y - side.y)}Z`;
}

function simplifyOrthogonal(raw: Point[]): Point[] {
  const dedup: Point[] = [];
  for (const p of raw) {
    const prev = dedup[dedup.length - 1];
    if (!prev || Math.abs(prev.x - p.x) > 0.2 || Math.abs(prev.y - p.y) > 0.2) {
      dedup.push({ x: round(p.x), y: round(p.y) });
    }
  }
  const clean: Point[] = [];
  for (const p of dedup) {
    while (clean.length >= 2) {
      const a = clean[clean.length - 2];
      const b = clean[clean.length - 1];
      const sameX = Math.abs(a.x - b.x) < 0.2 && Math.abs(b.x - p.x) < 0.2;
      const sameY = Math.abs(a.y - b.y) < 0.2 && Math.abs(b.y - p.y) < 0.2;
      if (sameX || sameY) {
        clean.pop();
      } else {
        break;
      }
    }
    clean.push(p);
  }
  return clean;
}

function buildRoundedOrthogonalPath(rawPoints: Point[]): { path: string; arrow: string; points: Point[] } {
  const points = simplifyOrthogonal(rawPoints);
  if (points.length < 2) {
    return { path: '', arrow: '', points };
  }
  const last = points[points.length - 1];
  const beforeLast = points[points.length - 2];
  const dx = last.x - beforeLast.x;
  const dy = last.y - beforeLast.y;
  const len = Math.hypot(dx, dy);
  const dir = len > 0 ? { x: dx / len, y: dy / len } : { x: 0, y: 1 };
  const arrow = arrowAtTip(last, dir);

  const trimmed = points.map(p => ({ ...p }));
  if (len > ARROW + 2) {
    trimmed[trimmed.length - 1] = {
      x: round(last.x - dir.x * ARROW),
      y: round(last.y - dir.y * ARROW),
    };
  }

  let d = `M${pt(trimmed[0].x, trimmed[0].y)}`;
  for (let i = 1; i < trimmed.length - 1; i += 1) {
    const p = trimmed[i - 1];
    const c = trimmed[i];
    const n = trimmed[i + 1];
    const len1 = Math.hypot(c.x - p.x, c.y - p.y);
    const len2 = Math.hypot(n.x - c.x, n.y - c.y);
    const r = Math.min(CORNER, len1 / 2, len2 / 2);
    if (r < 0.5) {
      d += `L${pt(c.x, c.y)}`;
      continue;
    }
    const into = { x: Math.sign(c.x - p.x), y: Math.sign(c.y - p.y) };
    const out = { x: Math.sign(n.x - c.x), y: Math.sign(n.y - c.y) };
    d += `L${pt(c.x - into.x * r, c.y - into.y * r)}Q${pt(c.x, c.y)} ${pt(c.x + out.x * r, c.y + out.y * r)}`;
  }
  const end = trimmed[trimmed.length - 1];
  d += `L${pt(end.x, end.y)}`;
  return { path: d, arrow, points };
}

function packIntervalTracks(spans: { id: number; minX: number; maxX: number }[]): Map<number, number> {
  const trackOf = new Map<number, number>();
  const trackEnds: number[] = [];
  const sorted = [...spans].sort((a, b) => a.minX - b.minX || a.maxX - b.maxX || a.id - b.id);
  for (const span of sorted) {
    let assigned = trackEnds.findIndex(end => end + 14 <= span.minX);
    if (assigned < 0) {
      assigned = trackEnds.length;
      trackEnds.push(span.maxX);
    } else {
      trackEnds[assigned] = span.maxX;
    }
    trackOf.set(span.id, assigned);
  }
  return trackOf;
}

/**
 * Lays the view out top to bottom, one band per tier in the order given, groups side by side
 * inside a band, components on a wrapping grid inside a group. Pure: same input, same output.
 * By default emits aggregated tier-to-tier summary arrows only; when `options.focusKey` or
 * `options.includeComponentLinks` is set, routes component links orthogonally through inter-tier gaps.
 */
export function layoutArchitecture(view: ArchView, width: number, options: ArchLayoutOptions = {}): ArchLayout {
  const baseCanvasW = Math.max(640, Math.round(Number.isFinite(width) && width > 0 ? width : 1120));
  if (!view.tiers || view.tiers.length === 0) {
    return { width: baseCanvasW, height: 0, boxes: [], routes: [], tierRoutes: [], totalLinks: 0 };
  }

  // Pre-scan tier membership & cross-tier summary pairs so skip-tier columns reserve space cleanly.
  const tierIdxByCompKey = new Map<string, number>();
  view.tiers.forEach((tier, tIdx) => {
    for (const grp of tier.groups) {
      for (const comp of grp.components) {
        if (!tierIdxByCompKey.has(comp.key)) {
          tierIdxByCompKey.set(comp.key, tIdx);
        }
      }
    }
  });

  const validLinks = view.links.filter(
    l => l.from !== l.to && tierIdxByCompKey.has(l.from) && tierIdxByCompKey.has(l.to),
  );
  const totalLinks = validLinks.length;

  const statusRank = (s: 'ok' | 'warn' | 'bad') => (s === 'bad' ? 2 : s === 'warn' ? 1 : 0);
  interface TierPairAgg {
    fromTierIdx: number;
    toTierIdx: number;
    count: number;
    status: 'ok' | 'warn' | 'bad';
  }
  const tierPairAgg = new Map<string, TierPairAgg>();
  for (const link of validLinks) {
    const fromTierIdx = tierIdxByCompKey.get(link.from)!;
    const toTierIdx = tierIdxByCompKey.get(link.to)!;
    if (fromTierIdx === toTierIdx) continue;
    const key = `${fromTierIdx}>${toTierIdx}`;
    const existing = tierPairAgg.get(key);
    if (existing) {
      existing.count += 1;
      if (statusRank(link.status) > statusRank(existing.status)) {
        existing.status = link.status;
      }
    } else {
      tierPairAgg.set(key, { fromTierIdx, toTierIdx, count: 1, status: link.status });
    }
  }

  const adjacentPairs: TierPairAgg[] = [];
  const skipPairs: TierPairAgg[] = [];
  for (const agg of tierPairAgg.values()) {
    if (Math.abs(agg.toTierIdx - agg.fromTierIdx) === 1) adjacentPairs.push(agg);
    else skipPairs.push(agg);
  }

  // Pack skip-tier summary arrows into non-crossing vertical columns on the left of tier content.
  const skipColOf = new Map<string, number>();
  const colSpans: { min: number; max: number }[][] = [];
  const sortedSkipPairs = [...skipPairs].sort(
    (a, b) =>
      Math.abs(b.toTierIdx - b.fromTierIdx) - Math.abs(a.toTierIdx - a.fromTierIdx) ||
      Math.min(a.fromTierIdx, a.toTierIdx) - Math.min(b.fromTierIdx, b.toTierIdx) ||
      a.fromTierIdx - b.fromTierIdx,
  );
  for (const pair of sortedSkipPairs) {
    const minIdx = Math.min(pair.fromTierIdx, pair.toTierIdx);
    const maxIdx = Math.max(pair.fromTierIdx, pair.toTierIdx);
    let col = colSpans.findIndex(spans => !spans.some(s => s.min < maxIdx && minIdx < s.max));
    if (col < 0) {
      col = colSpans.length;
      colSpans.push([{ min: minIdx, max: maxIdx }]);
    } else {
      colSpans[col].push({ min: minIdx, max: maxIdx });
    }
    skipColOf.set(`${pair.fromTierIdx}>${pair.toTierIdx}`, col);
  }
  const skipColCount = colSpans.length;
  const skipRailW = skipColCount > 0 ? SKIP_RAIL_PAD + (skipColCount - 1) * SKIP_RAIL_STEP + SKIP_RAIL_PAD : 0;

  const initialInnerW = Math.max(320, baseCanvasW - PAD_X * 2 - ARCH_LABEL_W - skipRailW - BAND_PAD_X * 2);

  // Pass 1: measure every tier's internal grid and find the unified tier width.
  const drafts = view.tiers.map((tier, idx) => layoutTierContent(tier, idx, initialInnerW, skipRailW));
  const unifiedTierW = Math.max(...drafts.map(d => d.w));
  const totalW = Math.max(baseCanvasW, PAD_X * 2 + unifiedTierW);

  // Shift every draft by PAD_X horizontally.
  const compRefsByKey = new Map<string, PlacedCompRef[]>();
  const allCompRefs: PlacedCompRef[] = [];

  for (const draft of drafts) {
    for (const grp of draft.groups) {
      grp.box.x += PAD_X;
    }
    for (const compDraft of draft.comps) {
      compDraft.box.x += PAD_X;
      const ref: PlacedCompRef = {
        comp: compDraft.comp,
        box: compDraft.box,
        tierIdx: draft.tierIdx,
        rowIdx: compDraft.rowIdx,
      };
      allCompRefs.push(ref);
      const list = compRefsByKey.get(compDraft.comp.key);
      if (list) list.push(ref);
      else compRefsByKey.set(compDraft.comp.key, [ref]);
    }
  }

  // Pick closest endpoint occurrence when a service appears in multiple application groups.
  const pickEndpointPair = (link: ArchLink): { from: PlacedCompRef; to: PlacedCompRef } | null => {
    const froms = compRefsByKey.get(link.from);
    const tos = compRefsByKey.get(link.to);
    if (!froms || !tos || froms.length === 0 || tos.length === 0) return null;
    let best: { from: PlacedCompRef; to: PlacedCompRef; dist: number } | null = null;
    for (const f of froms) {
      for (const t of tos) {
        if (f === t) continue;
        const fx = f.box.x + f.box.w / 2;
        const tx = t.box.x + t.box.w / 2;
        const dist = Math.abs(fx - tx) + Math.abs(f.tierIdx - t.tierIdx) * 10;
        if (!best || dist < best.dist) {
          best = { from: f, to: t, dist };
        }
      }
    }
    return best ? { from: best.from, to: best.to } : null;
  };

  // Select active component links (none in default overview; direct neighbors on focus; all on export).
  const focusKey = options.focusKey ?? null;
  const includeAll = Boolean(options.includeComponentLinks);
  const activeLinks = includeAll
    ? validLinks
    : focusKey
      ? validLinks.filter(l => l.from === focusKey || l.to === focusKey)
      : [];

  const hitsAtX = (x: number, minT: number, maxT: number): number =>
    allCompRefs.filter(
      c => c.tierIdx > minT && c.tierIdx < maxT && x >= c.box.x - 4 && x <= c.box.x + c.box.w + 4,
    ).length;

  const plans: RoutedLinkPlan[] = [];
  for (const link of activeLinks) {
    const pair = pickEndpointPair(link);
    if (!pair) continue;
    const { from, to } = pair;

    if (to.tierIdx === from.tierIdx + 1) {
      plans.push({ link, from, to, category: 'adjacentDown', corridorIdx: from.tierIdx, corridorTrack: 0 });
    } else if (from.tierIdx === to.tierIdx + 1) {
      plans.push({ link, from, to, category: 'adjacentUp', corridorIdx: to.tierIdx, corridorTrack: 0 });
    } else if (Math.abs(to.tierIdx - from.tierIdx) > 1) {
      const fx = from.box.x + from.box.w / 2;
      const tx = to.box.x + to.box.w / 2;
      const minT = Math.min(from.tierIdx, to.tierIdx);
      const maxT = Math.max(from.tierIdx, to.tierIdx);
      const useTargetGap = hitsAtX(fx, minT, maxT) <= hitsAtX(tx, minT, maxT);
      if (to.tierIdx > from.tierIdx) {
        const corridorIdx = useTargetGap ? to.tierIdx - 1 : from.tierIdx;
        plans.push({ link, from, to, category: 'skipDown', corridorIdx, corridorTrack: 0 });
      } else {
        const corridorIdx = useTargetGap ? to.tierIdx : from.tierIdx - 1;
        plans.push({ link, from, to, category: 'skipUp', corridorIdx, corridorTrack: 0 });
      }
    } else {
      plans.push({ link, from, to, category: 'sameTier', corridorIdx: from.tierIdx, corridorTrack: 0 });
    }
  }

  // Pack horizontal tracks in each inter-tier corridor.
  const corridorSpans = new Map<number, { id: number; minX: number; maxX: number }[]>();
  plans.forEach((plan, pIdx) => {
    const fx = plan.from.box.x + plan.from.box.w / 2;
    const tx = plan.to.box.x + plan.to.box.w / 2;
    if (plan.category === 'sameTier' || Math.abs(fx - tx) > 2) {
      const list = corridorSpans.get(plan.corridorIdx) ?? [];
      list.push({ id: pIdx, minX: Math.min(fx, tx), maxX: Math.max(fx, tx) });
      corridorSpans.set(plan.corridorIdx, list);
    }
  });

  const trackCountsByCorridor = new Map<number, number>();
  const corridorTrackOf = new Map<number, number>();
  for (const [cIdx, spans] of corridorSpans) {
    const packed = packIntervalTracks(spans);
    let maxTrack = -1;
    for (const [id, tr] of packed) {
      corridorTrackOf.set(id, tr);
      if (tr > maxTrack) maxTrack = tr;
    }
    trackCountsByCorridor.set(cIdx, maxTrack + 1);
  }
  plans.forEach((plan, pIdx) => {
    plan.corridorTrack = corridorTrackOf.get(pIdx) ?? 0;
  });

  // Pass 2: assign final vertical coordinates to tiers, groups, and components.
  // Positions stay fixed on hover/select so boxes never jump; extra tracks expand gaps only on full export.
  const tierBoxes: ArchBox[] = [];
  const groupBoxes: ArchBox[] = [];
  const compBoxes: ArchBox[] = [];

  let curY = PAD_TOP;
  for (let i = 0; i < drafts.length; i += 1) {
    const draft = drafts[i];
    tierBoxes.push({
      key: `tier:${draft.tier.key}`,
      kind: 'tier',
      x: PAD_X,
      y: curY,
      w: unifiedTierW,
      h: draft.h,
    });
    for (const grp of draft.groups) {
      grp.box.y += curY;
      if (grp.hasFrame) {
        groupBoxes.push(grp.box);
      }
    }
    for (const compDraft of draft.comps) {
      compDraft.box.y += curY;
      compBoxes.push(compDraft.box);
    }
    const tracksAfter = trackCountsByCorridor.get(i) ?? 0;
    const extraCorridor = includeAll && tracksAfter > 3 ? (tracksAfter - 3) * TRACK_STEP : 0;
    const isLast = i === drafts.length - 1;
    const lastExtra = includeAll && isLast && tracksAfter > 2 ? (tracksAfter - 2) * TRACK_STEP : 0;
    curY += draft.h + (isLast ? PAD_BOTTOM + lastExtra : TIER_GAP_Y + extraCorridor);
  }

  // Build aggregated tier-to-tier summary arrows.
  const tierTop = (idx: number) => tierBoxes[idx].y;
  const tierBottom = (idx: number) => tierBoxes[idx].y + tierBoxes[idx].h;
  const placedTierLabels: { x: number; y: number; w: number; h: number }[] = [];
  const pillClashes = (x: number, y: number, w = 72, h = 20) =>
    placedTierLabels.some(p => Math.abs(p.x - x) < (p.w + w) / 2 + 4 && Math.abs(p.y - y) < (p.h + h) / 2 + 2);

  const tierRoutes: ArchTierRoute[] = [];
  const adjByGap = new Map<number, TierPairAgg[]>();
  for (const pair of adjacentPairs) {
    const gapIdx = Math.min(pair.fromTierIdx, pair.toTierIdx);
    const list = adjByGap.get(gapIdx) ?? [];
    list.push(pair);
    adjByGap.set(gapIdx, list);
  }

  const tierMidX = round(PAD_X + unifiedTierW / 2);
  for (const group of adjByGap.values()) {
    group.sort((a, b) => a.fromTierIdx - b.fromTierIdx);
    for (const pair of group) {
      const down = pair.toTierIdx > pair.fromTierIdx;
      const x =
        group.length === 1
          ? tierMidX
          : down
            ? round(Math.max(PAD_X + ARCH_LABEL_W + skipRailW + 44, tierMidX - 48))
            : round(Math.min(PAD_X + unifiedTierW - 44, tierMidX + 48));
      const startY = down ? tierBottom(pair.fromTierIdx) : tierTop(pair.fromTierIdx);
      const endY = down ? tierTop(pair.toTierIdx) : tierBottom(pair.toTierIdx);
      const built = buildRoundedOrthogonalPath([
        { x, y: startY },
        { x, y: endY },
      ]);
      const label = {
        x,
        y: round((startY + endY) / 2 + (group.length > 1 ? (down ? -2 : 2) : 0)),
      };
      placedTierLabels.push({ x: label.x, y: label.y, w: 72, h: 20 });
      tierRoutes.push({
        fromTier: drafts[pair.fromTierIdx].tier.key,
        toTier: drafts[pair.toTierIdx].tier.key,
        fromTierIdx: pair.fromTierIdx,
        toTierIdx: pair.toTierIdx,
        count: pair.count,
        status: pair.status,
        path: built.path,
        arrow: built.arrow,
        origin: { x, y: startY },
        label,
      });
    }
  }

  for (const pair of skipPairs) {
    const col = skipColOf.get(`${pair.fromTierIdx}>${pair.toTierIdx}`) ?? 0;
    const x = round(PAD_X + ARCH_LABEL_W + SKIP_RAIL_PAD + col * SKIP_RAIL_STEP);
    const down = pair.toTierIdx > pair.fromTierIdx;
    const startY = down ? tierBottom(pair.fromTierIdx) : tierTop(pair.fromTierIdx);
    const endY = down ? tierTop(pair.toTierIdx) : tierBottom(pair.toTierIdx);
    const built = buildRoundedOrthogonalPath([
      { x, y: startY },
      { x, y: endY },
    ]);

    const minIdx = Math.min(pair.fromTierIdx, pair.toTierIdx);
    const maxIdx = Math.max(pair.fromTierIdx, pair.toTierIdx);
    const targetGap = down ? maxIdx - 1 : minIdx;
    const sourceGap = down ? minIdx : maxIdx - 1;
    const candidateGaps: number[] = [targetGap, sourceGap];
    for (let g = minIdx; g < maxIdx; g += 1) {
      if (!candidateGaps.includes(g)) candidateGaps.push(g);
    }

    const pillX = round(Math.max(PAD_X + 38, Math.min(PAD_X + unifiedTierW - 38, x)));
    const targetGapY = round((tierBottom(targetGap) + tierTop(targetGap + 1)) / 2);
    let labelY = targetGapY;
    let foundClean = false;
    for (const g of candidateGaps) {
      const gy = round((tierBottom(g) + tierTop(g + 1)) / 2);
      if (!pillClashes(pillX, gy)) {
        labelY = gy;
        foundClean = true;
        break;
      }
    }
    if (!foundClean) {
      if (!pillClashes(pillX, targetGapY - 11)) labelY = round(targetGapY - 11);
      else if (!pillClashes(pillX, targetGapY + 11)) labelY = round(targetGapY + 11);
    }

    const label = { x: pillX, y: labelY };
    placedTierLabels.push({ x: label.x, y: label.y, w: 72, h: 20 });
    tierRoutes.push({
      fromTier: drafts[pair.fromTierIdx].tier.key,
      toTier: drafts[pair.toTierIdx].tier.key,
      fromTierIdx: pair.fromTierIdx,
      toTierIdx: pair.toTierIdx,
      count: pair.count,
      status: pair.status,
      path: built.path,
      arrow: built.arrow,
      origin: { x, y: startY },
      label,
    });
  }

  tierRoutes.sort((a, b) => a.fromTierIdx - b.fromTierIdx || a.toTierIdx - b.toTierIdx);

  // Distribute vertical port positions along top/bottom of component boxes so parallel edges separate cleanly.
  const portRequests = new Map<string, { planIdx: number; end: 'from' | 'to'; order: number }[]>();
  const registerPort = (box: ArchBox, side: 't' | 'b', planIdx: number, end: 'from' | 'to', order: number) => {
    const slot = `${box.key}|${box.x}|${box.y}|${side}`;
    const list = portRequests.get(slot) ?? [];
    list.push({ planIdx, end, order });
    portRequests.set(slot, list);
  };

  plans.forEach((plan, pIdx) => {
    const fx = plan.from.box.x + plan.from.box.w / 2;
    const tx = plan.to.box.x + plan.to.box.w / 2;
    if (plan.category === 'adjacentDown' || plan.category === 'skipDown') {
      registerPort(plan.from.box, 'b', pIdx, 'from', tx);
      registerPort(plan.to.box, 't', pIdx, 'to', fx);
    } else if (plan.category === 'adjacentUp' || plan.category === 'skipUp') {
      registerPort(plan.from.box, 't', pIdx, 'from', tx);
      registerPort(plan.to.box, 'b', pIdx, 'to', fx);
    } else {
      registerPort(plan.from.box, 'b', pIdx, 'from', tx);
      registerPort(plan.to.box, 'b', pIdx, 'to', fx);
    }
  });

  const portOffset = new Map<string, number>();
  for (const list of portRequests.values()) {
    list.sort((a, b) => a.order - b.order || a.planIdx - b.planIdx);
    const step = 12;
    const maxSpread = 48;
    const actualStep = list.length > 1 ? Math.min(step, maxSpread / (list.length - 1)) : 0;
    list.forEach((item, idx) => {
      const offset = (idx - (list.length - 1) / 2) * actualStep;
      portOffset.set(`${item.planIdx}|${item.end}`, offset);
    });
  }

  const corridorY = (cIdx: number, track: number): number => {
    const gapTop = tierBoxes[cIdx].y + tierBoxes[cIdx].h;
    const gapBottom = cIdx + 1 < tierBoxes.length ? tierBoxes[cIdx + 1].y : curY;
    const trackCount = Math.max(1, trackCountsByCorridor.get(cIdx) ?? 1);
    if (trackCount === 1) return round((gapTop + gapBottom) / 2);
    const usable = Math.max(8, gapBottom - gapTop - 16);
    const step = Math.min(TRACK_STEP, usable / (trackCount - 1));
    const totalSpan = step * (trackCount - 1);
    const startY = (gapTop + gapBottom - totalSpan) / 2;
    return round(startY + track * step);
  };

  // Build orthogonal component routes through inter-tier corridors and resolve RPS label positions.
  const placedLabels: { x: number; y: number }[] = [];
  const routes: ArchRoute[] = [];

  plans.forEach((plan, pIdx) => {
    const { from, to } = plan;
    const fromOff = portOffset.get(`${pIdx}|from`) ?? 0;
    const toOff = portOffset.get(`${pIdx}|to`) ?? 0;
    const fx = round(from.box.x + from.box.w / 2 + fromOff);
    const tx = round(to.box.x + to.box.w / 2 + toOff);
    const yMid = corridorY(plan.corridorIdx, plan.corridorTrack);

    let rawPoints: Point[] = [];
    let labelAnchor: Point | null = null;

    if (plan.category === 'adjacentDown' || plan.category === 'skipDown') {
      const startY = from.box.y + from.box.h;
      const endY = to.box.y;
      if (Math.abs(fx - tx) <= 2) {
        const x = round((fx + tx) / 2);
        rawPoints = [
          { x, y: startY },
          { x, y: endY },
        ];
        labelAnchor = { x, y: round(yMid) };
      } else {
        rawPoints = [
          { x: fx, y: startY },
          { x: fx, y: yMid },
          { x: tx, y: yMid },
          { x: tx, y: endY },
        ];
        labelAnchor = { x: round((fx + tx) / 2), y: round(yMid) };
      }
    } else if (plan.category === 'adjacentUp' || plan.category === 'skipUp') {
      const startY = from.box.y;
      const endY = to.box.y + to.box.h;
      if (Math.abs(fx - tx) <= 2) {
        const x = round((fx + tx) / 2);
        rawPoints = [
          { x, y: startY },
          { x, y: endY },
        ];
        labelAnchor = { x, y: round(yMid) };
      } else {
        rawPoints = [
          { x: fx, y: startY },
          { x: fx, y: yMid },
          { x: tx, y: yMid },
          { x: tx, y: endY },
        ];
        labelAnchor = { x: round((fx + tx) / 2), y: round(yMid) };
      }
    } else {
      const startY = from.box.y + from.box.h;
      const endY = to.box.y + to.box.h;
      let sfx = fx;
      let stx = tx;
      if (Math.abs(sfx - stx) < 10) {
        sfx = round(Math.max(from.box.x + 12, fx - 8));
        stx = round(Math.min(to.box.x + to.box.w - 12, tx + 8));
      }
      rawPoints = [
        { x: sfx, y: startY },
        { x: sfx, y: yMid },
        { x: stx, y: yMid },
        { x: stx, y: endY },
      ];
      labelAnchor = { x: round((sfx + stx) / 2), y: round(yMid) };
    }

    const built = buildRoundedOrthogonalPath(rawPoints);
    if (!built.path) return;

    let label: { x: number; y: number } | null = null;
    if (plan.link.rps !== undefined && Number.isFinite(plan.link.rps) && labelAnchor) {
      const lx = Math.max(PAD_X + 24, Math.min(totalW - PAD_X - 24, labelAnchor.x));
      let ly = labelAnchor.y;
      for (let attempt = 0; attempt < 4; attempt += 1) {
        const clash = placedLabels.some(prev => Math.abs(prev.x - lx) < 46 && Math.abs(prev.y - ly) < 18);
        if (!clash) break;
        ly += attempt % 2 === 0 ? -16 : 16;
      }
      label = { x: round(lx), y: round(ly) };
      placedLabels.push(label);
    }

    routes.push({
      link: plan.link,
      path: built.path,
      arrow: built.arrow,
      label,
    });
  });

  const totalH = Math.max(curY, PAD_TOP + PAD_BOTTOM);

  return {
    width: Math.round(totalW),
    height: Math.round(totalH),
    boxes: [...tierBoxes, ...groupBoxes, ...compBoxes],
    routes,
    tierRoutes,
    totalLinks,
  };
}
