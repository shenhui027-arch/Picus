import dagre, { type Graph, type GraphLabel } from '@dagrejs/dagre';
import type { Layer } from './api';
import { layerOrder } from './labels';

export const NODE_W = 216;
export const NODE_H = 58;
const COL_W = NODE_W + 30;

/** Host Card Map (infra view) geometry: 2-column compact component cards inside fixed-width host cards. */
export const INFRA_NODE_W = 200;
export const INFRA_NODE_H = 34;
export const HOST_CARD_W = 436;
export const HOST_CARD_HEAD = 70;
export const HOST_SEC_HEAD = 26;
export const HOST_SEC_MORE = 28;
const HOST_CARD_PAD_X = 14;
const HOST_CARD_PAD_BOTTOM = 12;
const COMP_GAP_X = 8;
const COMP_GAP_Y = 6;
const HOST_SEC_GAP = 12;
const HOST_GRID_GAP_X = 28;
const HOST_GRID_GAP_Y = 28;
const HOST_GRID_GAP_X_LINKED = 72;

/** Call flow: the horizontal room between two columns, where the curves bend. */
const RANK_GAP = 156;
/** Call flow: the vertical gap between two nodes of one column, and between two edges passing through it. */
const NODE_GAP = 18;
const EDGE_GAP = 10;
/** One column of the call flow to the next. */
const STEP = NODE_W + RANK_GAP;
/** Between two separate call chains, below and beside each other. */
const CHAIN_GAP_Y = 56;
const CHAIN_GAP_X = 96;
/** Between the call chains and the nodes that take part in none, and the room for each group's name. */
const LOOSE_GAP = 88;
const CAPTION_H = 30;
/** How far apart the ends of several edges on one side of a node sit, at most. */
const PORT_GAP = 7;
const ARROW = 7;
/** Application swimlane header and inner padding. */
const APP_HEAD = 38;
const APP_PAD_Y = 14;
const APP_PAD_X = 18;
const APP_GAP_Y = 26;
/** Compact frame size for idle/empty hosts. */
const EMPTY_W = 224;
const EMPTY_H = 44;

export interface Placed {
  x: number;
  y: number;
}

/** Something to place: a node, or the summary box of a collapsed layer. */
export interface LayoutItem {
  key: string;
  layer: Layer;
  /** Initial order inside the layer, before the crossing reduction: kind, then name, then key. */
  kind: string;
  /** Optional subtype (e.g. mysql, redis, kafka) used to group host-grid items uniformly by type. */
  subtype?: string;
  name: string;
  /** Optional adaptive card width (defaults to `NODE_W`). */
  width?: number;
  /** Optional owning application group key (`app-<id>`) in call-flow swimlane layout. */
  appKey?: string;
}

export interface AppFrame {
  key: string;
  x: number;
  y: number;
  width: number;
  height: number;
}

export interface ColumnHeader {
  role: 'entry' | 'service' | 'store';
  x: number;
  width: number;
}

export interface Rect {
  x: number;
  y: number;
  w: number;
  h: number;
}

export interface HostSectionSpec {
  key: string;
  layer: Layer;
  total: number;
  hiddenCount: number;
  expanded: boolean;
}

export interface HostLayoutOptions {
  emptyBoxes?: Set<string>;
  extraHeight?: Map<string, number>;
  gridCols?: number;
  /** The canvas size; when set (and gridCols is not), the column count that lets the cards be drawn largest is chosen. */
  viewport?: { width: number; height: number };
  cardSections?: Map<string, HostSectionSpec[]>;
}

/** What an edge of the call flow stands for: a call between services, a dependency on middleware, or an application's way in. */
export type LinkKind = 'call' | 'dep' | 'member';

export interface FlowLink {
  id: string;
  source: string;
  target: string;
  kind: LinkKind;
}

export interface Layout {
  positions: Map<string, Placed>;
  /** Call flow only: the layer names above each group of unlinked nodes. */
  labels: { layer: Layer; x: number; y: number }[];
  /** Call flow only: each edge as the points it passes through, from its source to its target. */
  routes?: Map<string, Placed[]>;
  /** Call flow only: application swimlane containers. */
  appFrames?: AppFrame[];
  /** Call flow only: subtle top column role guides (Entry / Services / Stores). */
  columnHeaders?: ColumnHeader[];
  /** Call flow only: primary connected component / chain keys for readable viewport fitting. */
  primaryKeys?: string[];
  /** Layered view only: the machines' frames (with their layers' bands), each line's path, and how far the drawing reaches. */
  frames?: Frame[];
  paths?: Map<string, EdgePath>;
  moreAnchors?: Map<string, Rect>;
  extent?: { left: number; right: number; bottom: number };
}

/**
 * How many nodes go in one row of a layer at this canvas width: 4 to 12. Rows are allowed to be a
 * little wider than the canvas, so that the fitted view lands near 85% zoom: text stays readable
 * and a wide layer wraps instead of shrinking the whole graph.
 */
export function columnsFor(width: number): number {
  if (!width) return 10;
  return Math.max(4, Math.min(12, Math.floor((width - 140) / (COL_W * 0.85))));
}

function layerIndex(node: LayoutItem): number {
  const index = layerOrder.indexOf(node.layer);
  return index < 0 ? 3 : index;
}

// Plain code-point comparison: the same order in every browser and locale, so nodes never jump.
const compare = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);
const byKindName = (a: LayoutItem, b: LayoutItem) => (a.kind === b.kind ? compare(a.name, b.name) || compare(a.key, b.key) : compare(a.kind, b.kind));
const itemOrder = (a: LayoutItem, b: LayoutItem) => layerIndex(a) - layerIndex(b) || byKindName(a, b);

/** The layered view: one frame per machine, its contents in a band per layer. */
const HCOL = INFRA_NODE_W + COMP_GAP_X;
/** The frame's header, where the machine's name sits. */
const BOX_HEAD = HOST_CARD_HEAD;
/** A band's top, where its layer's name sits, and its bottom. */
export const LANE_TOP = HOST_SEC_HEAD;
/** Looking at one machine: the chips of the others, in a strip above its frame. */
export const PEER_H = 44;
const PEER_GAP = 72;
/** Below a row of frames: the tracks of bundles between frames that are not neighbours. */
const CORRIDOR = 40;
const TRACK = 12;
const BUNDLE_GAP = 18;
const CORNER = 10;
/** The region of nodes that run on no single machine. */
export const SHARED = 'shared';

export interface HostItem extends LayoutItem {
  /** The frame it sits in (`box-<host>`), or SHARED. */
  region: string;
  /** Section key inside the host card (`service` | `middleware` | `workload` | `k8s`). */
  section?: string;
  /** Deterministic index inside the section (abnormal-first ordering). */
  order?: number;
}

/** A line of the layered view: inside one region, or a bundle between two. */
export interface HostLink {
  id: string;
  source: string;
  target: string;
  traffic: boolean;
  /** How many relations a bundle stands for. */
  count: number;
  /** Arrowheads at the target and at the source. */
  forward: boolean;
  backward: boolean;
  /** A bundle's nodes at each end, inside the frames it joins: where on the frame's side it leaves. */
  inner?: [string[], string[]];
  /** True when a cross-region edge was explicitly expanded by selecting a host or service. */
  expanded?: boolean;
}

export interface Frame {
  key: string;
  x: number;
  y: number;
  width: number;
  height: number;
  /** Its sections/bands, top to bottom, from the frame's top. */
  bands: Band[];
}

/** A section or layer band inside one frame, and how many nodes it holds. */
export interface Band {
  layer: Layer;
  section?: string;
  y: number;
  height: number;
  count: number;
  total?: number;
  hiddenCount?: number;
  expanded?: boolean;
  moreY?: number;
}

export interface EdgePath {
  line: string;
  arrow: string;
  /** Where a bundle's count sits. */
  mid?: Placed;
}

/**
 * Least-squares placement of a sorted row: every item as close as it can be to where it wants to
 * be, at least `gap` from its neighbours (pool adjacent violators). Pure and order-preserving.
 */
export function placeRow(desired: number[], gap: number): number[] {
  const blocks: { start: number; count: number; sum: number }[] = [];
  desired.forEach((want, index) => {
    blocks.push({ start: index, count: 1, sum: want });
    while (blocks.length > 1) {
      const last = blocks[blocks.length - 1];
      const prev = blocks[blocks.length - 2];
      if (prev.sum / prev.count + prev.count * gap <= last.sum / last.count) break;
      prev.sum += last.sum - last.count * (last.start - prev.start) * gap;
      prev.count += last.count;
      blocks.pop();
    }
  });
  const result: number[] = [];
  for (const block of blocks) for (let index = 0; index < block.count; index += 1) result.push(block.sum / block.count + index * gap);
  return result;
}

/**
 * The order of the frames, left to right: machines that talk a lot sit side by side. Barycenter
 * passes (each frame moves to the weighted mean place of the frames it talks to), then swaps of
 * neighbours while they shorten the lines. The start is the order given (by name), and every tie
 * keeps the earlier order, so the same graph always comes out the same.
 */
export function orderRegions(regions: string[], weights: Map<string, Map<string, number>>): string[] {
  const cost = (list: string[]) => {
    const at = new Map(list.map((key, index) => [key, index]));
    let sum = 0;
    for (const [a, peers] of weights) for (const [b, weight] of peers) if (a < b) sum += weight * Math.abs((at.get(a) ?? 0) - (at.get(b) ?? 0));
    return sum;
  };
  let order = [...regions];
  let best = order;
  let bestCost = cost(order);
  for (let pass = 0; pass < 8; pass += 1) {
    const at = new Map(order.map((key, index) => [key, index]));
    const keyed = order.map((key, index) => {
      let sum = 0;
      let total = 0;
      for (const [peer, weight] of weights.get(key) ?? []) {
        if (!at.has(peer)) continue;
        sum += weight * at.get(peer)!;
        total += weight;
      }
      return { key, index, want: total ? sum / total : index };
    });
    keyed.sort((a, b) => a.want - b.want || a.index - b.index);
    order = keyed.map(item => item.key);
    const value = cost(order);
    if (value < bestCost - 1e-9) {
      best = order;
      bestCost = value;
    }
  }
  order = [...best];
  for (let improved = true; improved; ) {
    improved = false;
    for (let index = 0; index + 1 < order.length; index += 1) {
      [order[index], order[index + 1]] = [order[index + 1], order[index]];
      const value = cost(order);
      if (value < bestCost - 1e-9) {
        bestCost = value;
        improved = true;
      } else [order[index], order[index + 1]] = [order[index + 1], order[index]];
    }
  }
  return order;
}

const pt = (point: Placed) => `${round(point.x)},${round(point.y)}`;

/** A triangle with its tip at `tip`, pointing along `dir` (a unit vector). */
function arrowHead(tip: Placed, dir: Placed): string {
  const base = { x: tip.x - dir.x * ARROW, y: tip.y - dir.y * ARROW };
  const side = { x: -dir.y * (ARROW / 2), y: dir.x * (ARROW / 2) };
  return `M${pt(tip)}L${pt({ x: base.x + side.x, y: base.y + side.y })}L${pt({ x: base.x - side.x, y: base.y - side.y })}Z`;
}

const back = (point: Placed, dir: Placed, by: number) => ({ x: point.x - dir.x * by, y: point.y - dir.y * by });

/** A curve that leaves `a` heading along `da` and arrives at `b` heading along `db`. */
function curve(a: Placed, da: Placed, b: Placed, db: Placed): string {
  const span = da.x !== 0 ? Math.abs(b.x - a.x) : Math.abs(b.y - a.y);
  const reach = Math.max(24, span / 2);
  const c1 = { x: a.x + da.x * reach, y: a.y + da.y * reach };
  const c2 = { x: b.x - db.x * reach, y: b.y - db.y * reach };
  return `M${pt(a)}C${pt(c1)} ${pt(c2)} ${pt(b)}`;
}

/** Smooth Bezier curve between two component cards (or a `+N` anchor) for hover/select direct relations. */
export function directCurvePath(from: Rect, to: Rect, hasArrow = true): EdgePath {
  let a: Placed;
  let da: Placed;
  let b: Placed;
  let db: Placed;
  if (to.x >= from.x + from.w - 4) {
    a = { x: from.x + from.w, y: from.y + from.h / 2 };
    da = { x: 1, y: 0 };
    b = { x: to.x, y: to.y + to.h / 2 };
    db = { x: 1, y: 0 };
  } else if (from.x >= to.x + to.w - 4) {
    a = { x: from.x, y: from.y + from.h / 2 };
    da = { x: -1, y: 0 };
    b = { x: to.x + to.w, y: to.y + to.h / 2 };
    db = { x: -1, y: 0 };
  } else if (to.y >= from.y + from.h) {
    a = { x: from.x + from.w / 2, y: from.y + from.h };
    da = { x: 0, y: 1 };
    b = { x: to.x + to.w / 2, y: to.y };
    db = { x: 0, y: 1 };
  } else if (from.y >= to.y + to.h) {
    a = { x: from.x + from.w / 2, y: from.y };
    da = { x: 0, y: -1 };
    b = { x: to.x + to.w / 2, y: to.y + to.h };
    db = { x: 0, y: -1 };
  } else {
    a = { x: from.x + from.w, y: from.y + from.h / 2 };
    da = { x: 1, y: 0 };
    b = { x: to.x + to.w, y: to.y + to.h / 2 };
    db = { x: -1, y: 0 };
  }

  const arrowLen = 10;
  let arrow = '';
  let endB = b;
  if (hasArrow) {
    const base = { x: b.x - db.x * arrowLen, y: b.y - db.y * arrowLen };
    const side = { x: -db.y * (arrowLen / 2), y: db.x * (arrowLen / 2) };
    arrow = `M${pt(b)}L${pt({ x: base.x + side.x, y: base.y + side.y })}L${pt({ x: base.x - side.x, y: base.y - side.y })}Z`;
    endB = base;
  }

  const reach = Math.max(28, Math.min(120, Math.hypot(endB.x - a.x, endB.y - a.y) * 0.38));
  const c1 = { x: a.x + da.x * reach, y: a.y + da.y * reach };
  const c2 = { x: endB.x - db.x * reach, y: endB.y - db.y * reach };
  const line = `M${pt(a)}C${pt(c1)} ${pt(c2)} ${pt(endB)}`;
  const mid = {
    x: round(0.125 * a.x + 0.375 * c1.x + 0.375 * c2.x + 0.125 * endB.x),
    y: round(0.125 * a.y + 0.375 * c1.y + 0.375 * c2.y + 0.125 * endB.y),
  };
  return { line, arrow, mid };
}

/** A right-angled path through the points, its corners rounded. */
function orthogonal(points: Placed[]): string {
  let line = `M${pt(points[0])}`;
  for (let index = 1; index < points.length - 1; index += 1) {
    const [p, c, n] = [points[index - 1], points[index], points[index + 1]];
    const r = Math.min(CORNER, Math.hypot(c.x - p.x, c.y - p.y) / 2, Math.hypot(n.x - c.x, n.y - c.y) / 2);
    const into = { x: Math.sign(c.x - p.x), y: Math.sign(c.y - p.y) };
    const out = { x: Math.sign(n.x - c.x), y: Math.sign(n.y - c.y) };
    line += `L${pt(back(c, into, r))}Q${pt(c)} ${pt({ x: c.x + out.x * r, y: c.y + out.y * r })}`;
  }
  return `${line}L${pt(points[points.length - 1])}`;
}

const heading = (from: Placed, to: Placed) => ({ x: Math.sign(to.x - from.x), y: Math.sign(to.y - from.y) });

/**
 * The layered view. Frames go left to right in the order of orderRegions, the region of nodes on
 * no single machine last, wrapping into rows so the drawing keeps about the canvas's proportions.
 * In a row, a band is as tall as its tallest frame needs, so a layer lines up across the frames,
 * while each frame ends below its own last node. Lines inside a region run between the facing
 * sides of their nodes; a bundle between neighbours in a row crosses the gap between them, one
 * between frames further apart runs in the corridor below a row, in a track of its own. Looking at
 * one machine (`peers` given), the other machines are chips in a strip above its frame. A pure
 * function of its input, like layoutFlow.
 */
export function layoutHosts(
  items: HostItem[],
  links: HostLink[],
  boxes: string[],
  peers: string[],
  maxCols: number,
  _aspect = 1.5,
  options?: HostLayoutOptions,
): Layout {
  const regionOf = new Map<string, string>();
  const regionItems = new Map<string, HostItem[]>();
  for (const item of items) {
    regionOf.set(item.key, item.region);
    const list = regionItems.get(item.region);
    if (list) list.push(item);
    else regionItems.set(item.region, [item]);
  }
  for (const key of [...boxes, ...peers]) regionOf.set(key, key);
  const region = (key: string) => regionOf.get(key) ?? key;
  const isPeer = new Set(peers);

  const emptySet = !peers.length ? options?.emptyBoxes : undefined;
  const activeBoxes = emptySet ? boxes.filter(key => !emptySet.has(key)) : boxes;
  const emptyList = emptySet ? [...boxes.filter(key => emptySet.has(key))].sort(compare) : [];
  const emptyKeySet = new Set(emptyList);

  const order = [...activeBoxes];
  const columns = regionItems.has(SHARED) ? [...order, SHARED] : order;

  interface HostShape {
    width: number;
    height: number;
    bands: Band[];
    placedLocal: { key: string; x: number; y: number }[];
  }
  const shapes = new Map<string, HostShape>();

  for (const key of columns) {
    const members = regionItems.get(key) ?? [];
    if (key === SHARED) {
      const byLayer = new Map<Layer, HostItem[]>();
      for (const m of members) {
        const list = byLayer.get(m.layer);
        if (list) list.push(m);
        else byLayer.set(m.layer, [m]);
      }
      const sharedCols = Math.max(2, Math.min(4, maxCols, Math.max(1, members.length)));
      const bands: Band[] = [];
      const placedLocal: { key: string; x: number; y: number }[] = [];
      let top = BOX_HEAD;
      let maxColsUsed = 0;
      for (const layer of layerOrder) {
        const list = [...(byLayer.get(layer) ?? [])].sort((a, b) =>
          (a.order ?? 0) - (b.order ?? 0)
          || compare(a.kind, b.kind)
          || compare(a.subtype ?? '', b.subtype ?? '')
          || compare(a.name, b.name)
          || compare(a.key, b.key),
        );
        if (list.length === 0) continue;
        const rowsCount = Math.ceil(list.length / sharedCols);
        const gridH = rowsCount * INFRA_NODE_H + (rowsCount - 1) * COMP_GAP_Y;
        const bandHeight = HOST_SEC_HEAD + gridH;
        list.forEach((item, idx) => {
          const col = idx % sharedCols;
          const row = Math.floor(idx / sharedCols);
          maxColsUsed = Math.max(maxColsUsed, col + 1);
          placedLocal.push({
            key: item.key,
            x: HOST_CARD_PAD_X + col * (INFRA_NODE_W + COMP_GAP_X),
            y: top + HOST_SEC_HEAD + row * (INFRA_NODE_H + COMP_GAP_Y),
          });
        });
        bands.push({ layer, section: layer, y: top, height: bandHeight, count: list.length, total: list.length });
        top += bandHeight + HOST_SEC_GAP;
      }
      const extra = options?.extraHeight?.get(key) ?? 0;
      const contentW = maxColsUsed > 0 ? maxColsUsed * INFRA_NODE_W + (maxColsUsed - 1) * COMP_GAP_X : INFRA_NODE_W * 2 + COMP_GAP_X;
      const width = Math.max(HOST_CARD_W, contentW + HOST_CARD_PAD_X * 2);
      const height = (bands.length > 0 ? top - HOST_SEC_GAP + HOST_CARD_PAD_BOTTOM : BOX_HEAD + 8) + extra;
      shapes.set(key, { width, height, bands, placedLocal });
      continue;
    }

    const bySection = new Map<string, HostItem[]>();
    for (const m of members) {
      const secKey = m.section ?? m.layer;
      const list = bySection.get(secKey);
      if (list) list.push(m);
      else bySection.set(secKey, [m]);
    }
    const secDefs: HostSectionSpec[] = options?.cardSections?.get(key)
      ?? layerOrder
        .filter(layer => (bySection.get(layer)?.length ?? 0) > 0)
        .map(layer => ({ key: layer, layer, total: bySection.get(layer)!.length, hiddenCount: 0, expanded: false }));

    const bands: Band[] = [];
    const placedLocal: { key: string; x: number; y: number }[] = [];
    let top = BOX_HEAD;
    for (const sec of secDefs) {
      const list = [...(bySection.get(sec.key) ?? [])].sort((a, b) =>
        (a.order ?? 0) - (b.order ?? 0)
        || compare(a.kind, b.kind)
        || compare(a.subtype ?? '', b.subtype ?? '')
        || compare(a.name, b.name)
        || compare(a.key, b.key),
      );
      if (list.length === 0) continue;
      const rowsCount = Math.ceil(list.length / 2);
      const gridH = rowsCount * INFRA_NODE_H + (rowsCount - 1) * COMP_GAP_Y;
      const hasMoreBtn = sec.hiddenCount > 0 || (sec.expanded && sec.total > 8);
      const moreY = hasMoreBtn ? top + HOST_SEC_HEAD + gridH + 6 : undefined;
      const bandHeight = HOST_SEC_HEAD + gridH + (hasMoreBtn ? 6 + HOST_SEC_MORE : 0);
      list.forEach((item, idx) => {
        const col = idx % 2;
        const row = Math.floor(idx / 2);
        placedLocal.push({
          key: item.key,
          x: HOST_CARD_PAD_X + col * (INFRA_NODE_W + COMP_GAP_X),
          y: top + HOST_SEC_HEAD + row * (INFRA_NODE_H + COMP_GAP_Y),
        });
      });
      bands.push({
        layer: sec.layer,
        section: sec.key,
        y: top,
        height: bandHeight,
        count: list.length,
        total: sec.total,
        hiddenCount: sec.hiddenCount,
        expanded: sec.expanded,
        moreY,
      });
      top += bandHeight + HOST_SEC_GAP;
    }
    const extra = options?.extraHeight?.get(key) ?? 0;
    const height = (bands.length > 0 ? top - HOST_SEC_GAP + HOST_CARD_PAD_BOTTOM : BOX_HEAD + 8) + extra;
    shapes.set(key, { width: HOST_CARD_W, height, bands, placedLocal });
  }

  // Every active host card takes the size of the largest one (the host with the most components),
  // so the grid stays even; the view fit then scales that grid to the canvas.
  const uniformW = Math.max(0, ...order.map(key => shapes.get(key)!.width));
  const uniformH = Math.max(0, ...order.map(key => shapes.get(key)!.height));
  const colGap = links.length > 0 ? HOST_GRID_GAP_X_LINKED : HOST_GRID_GAP_X;
  // Columns: the count whose grid scales largest into the canvas (SHARED sits in a row beneath).
  let gridCols = Math.max(1, Math.min(options?.gridCols ?? 3, Math.max(1, order.length)));
  const viewport = options?.viewport;
  if (options?.gridCols === undefined && viewport && viewport.width > 0 && viewport.height > 0 && order.length > 0) {
    const sharedH = regionItems.has(SHARED) ? shapes.get(SHARED)!.height + HOST_GRID_GAP_Y : 0;
    let best = 0;
    for (let c = 1; c <= order.length; c++) {
      const r = Math.ceil(order.length / c);
      const w = c * uniformW + (c - 1) * colGap;
      const h = r * uniformH + (r - 1) * HOST_GRID_GAP_Y + sharedH;
      const scale = Math.min(viewport.width / w, viewport.height / h);
      if (scale > best + 1e-6) {
        best = scale;
        gridCols = c;
      }
    }
  }
  const rowsOfKeys: string[][] = [];
  for (let i = 0; i < order.length; i += gridCols) {
    rowsOfKeys.push(order.slice(i, i + gridCols));
  }
  if (regionItems.has(SHARED)) rowsOfKeys.push([SHARED]);

  interface Row { top: number; right: number; frames: string[]; compact?: boolean }
  const rows: Row[] = rowsOfKeys.map(framesInRow => ({ top: 0, right: 0, frames: framesInRow }));

  const column = new Map<string, number>();
  for (const key of peers) column.set(key, -1);

  const local = new Map<string, Placed>();
  const frames: Frame[] = [];
  for (const row of rows) {
    let left = 0;
    const isSharedRow = row.frames.length === 1 && row.frames[0] === SHARED;
    row.frames.forEach((key, colIdx) => {
      column.set(key, colIdx);
      const shape = shapes.get(key)!;
      const width = isSharedRow ? shape.width : uniformW;
      const height = isSharedRow ? shape.height : uniformH;
      for (const spot of shape.placedLocal) {
        local.set(spot.key, { x: left + spot.x, y: spot.y });
      }
      frames.push({ key, x: left, y: 0, width, height, bands: shape.bands });
      left += width + colGap;
    });
    row.right = Math.max(0, left - colGap);
  }
  emptyList.forEach((key, index) => column.set(key, columns.length + index));

  // Compact footer rows for legacy callers passing emptyBoxes.
  if (emptyList.length > 0) {
    const emptyGap = 14;
    const maxW = Math.max(EMPTY_W * 4 + emptyGap * 3, ...rows.map(r => r.right));
    let curFrames: string[] = [];
    let curX = 0;
    const flushEmptyRow = () => {
      if (curFrames.length === 0) return;
      rows.push({ top: 0, right: Math.max(0, curX - emptyGap), frames: curFrames, compact: true });
      curFrames = [];
      curX = 0;
    };
    for (const key of emptyList) {
      if (curFrames.length > 0 && curX + EMPTY_W > maxW) flushEmptyRow();
      frames.push({ key, x: curX, y: 0, width: EMPTY_W, height: EMPTY_H, bands: [] });
      curFrames.push(key);
      curX += EMPTY_W + emptyGap;
    }
    flushEmptyRow();
  }

  const rowOf = new Map<string, number>();
  rows.forEach((row, index) => row.frames.forEach(key => rowOf.set(key, index)));
  for (const key of peers) rowOf.set(key, 0);
  const rowOfKey = (key: string) => rowOf.get(region(key)) ?? 0;
  const nextTo = (a: string, b: string) => {
    const [ra, rb] = [region(a), region(b)];
    if (emptyKeySet.has(ra) || emptyKeySet.has(rb)) return false;
    return rowOf.get(ra) === rowOf.get(rb) && Math.abs((column.get(ra) ?? 0) - (column.get(rb) ?? 0)) === 1;
  };
  const frameOf = new Map(frames.map(frame => [frame.key, frame]));

  // Classify links into internal, peer chips, same-row adjacent (`across`), and corridor/orthogonal (`below`).
  const internal: HostLink[] = [];
  const across: HostLink[] = [];
  const below: HostLink[] = [];
  const up: HostLink[] = [];
  for (const link of links) {
    if (region(link.source) === region(link.target)) internal.push(link);
    else if (isPeer.has(link.source) || isPeer.has(link.target)) up.push(link);
    else if (!link.expanded && nextTo(link.source, link.target)) across.push(link);
    else below.push(link);
  }

  // Where a link meets a frame's bottom or top, or leaves a specific node's outer side channel.
  const corridorOf = (link: HostLink) => {
    const r0 = rowOfKey(link.source);
    const r1 = rowOfKey(link.target);
    return r0 === r1 ? r0 : Math.min(r0, r1);
  };
  const sideOf = (key: string, link: HostLink) => (rowOfKey(key) === corridorOf(link) ? 'b' : 't');
  const stubX = new Map<string, number>();
  const bySide = new Map<string, { id: string; end: 0 | 1; toward: number }[]>();
  const channel = new Map<string, { id: string; end: 0 | 1; key: string; y: number; side: 'l' | 'r' }[]>();
  for (const link of below) {
    [link.source, link.target].forEach((key, index) => {
      const other = index === 0 ? link.target : link.source;
      if (frameOf.has(key)) {
        const slot = `${key}|${sideOf(key, link)}`;
        const list = bySide.get(slot) ?? [];
        const targetX = (local.get(other) ? (frameOf.get(region(other))?.x ?? 0) : 0) || (frameOf.get(other)?.x ?? 0);
        list.push({ id: link.id, end: index as 0 | 1, toward: targetX });
        bySide.set(slot, list);
      } else {
        const pf = frameOf.get(region(key));
        const otherX = local.get(other)?.x ?? (frameOf.get(region(other))?.x ?? 0) + (frameOf.get(region(other))?.width ?? 0) / 2;
        const side: 'l' | 'r' = pf && otherX > pf.x + pf.width / 2 ? 'r' : 'l';
        const slot = `${region(key)}|${side}`;
        const list = channel.get(slot) ?? [];
        list.push({ id: link.id, end: index as 0 | 1, key, y: local.get(key)?.y ?? 0, side });
        channel.set(slot, list);
      }
    });
  }
  for (const [slot, list] of bySide) {
    const frame = frameOf.get(slot.split('|')[0])!;
    list.sort((p, q) => p.toward - q.toward || compare(p.id, q.id));
    const gap = list.length < 2 ? 0 : Math.min(BUNDLE_GAP, (frame.width - 40) / (list.length - 1));
    list.forEach((item, index) => stubX.set(`${item.id}|${item.end}`, frame.x + frame.width / 2 + (index - (list.length - 1) / 2) * gap));
  }
  const channelX = new Map<string, number>();
  for (const [slot, list] of channel) {
    const [reg, side] = slot.split('|');
    const frame = frameOf.get(reg);
    list.sort((p, q) => p.y - q.y || compare(p.id, q.id));
    list.forEach((item, index) => {
      const cx = side === 'r' ? (frame ? frame.x + frame.width : 0) + 18 + index * 9 : (frame?.x ?? 0) - 18 - index * 9;
      channelX.set(`${item.id}|${item.end}`, cx);
    });
  }
  const endX = (link: HostLink, end: 0 | 1) => stubX.get(`${link.id}|${end}`) ?? channelX.get(`${link.id}|${end}`) ?? 0;
  const trackOf = new Map<string, number>();
  const tracksIn = rows.map(() => [] as number[]);
  const spans = below.map(link => {
    const [a, b] = [endX(link, 0), endX(link, 1)];
    return { link, from: Math.min(a, b), to: Math.max(a, b), row: corridorOf(link) };
  }).sort((p, q) => p.row - q.row || p.from - q.from || p.to - q.to || compare(p.link.id, q.link.id));
  for (const span of spans) {
    const tracks = tracksIn[span.row];
    let track = tracks.findIndex(end => end + 12 < span.from);
    if (track < 0) {
      track = tracks.length;
      tracks.push(span.to);
    } else tracks[track] = span.to;
    trackOf.set(span.link.id, track);
  }

  // Position rows vertically with compact gap when no bundles exist, or corridor height when links are shown.
  let top = 0;
  rows.forEach((row, index) => {
    row.top = top;
    const tallest = row.frames.length > 0 ? Math.max(...row.frames.map(key => frameOf.get(key)!.height)) : BOX_HEAD + 10;
    const corridor = tracksIn[index].length ? CORRIDOR + tracksIn[index].length * TRACK : 0;
    const gap = row.compact ? 18 : links.length > 0 ? Math.max(HOST_GRID_GAP_Y, corridor + 28) : HOST_GRID_GAP_Y;
    top += tallest + gap;
  });
  const positions = new Map<string, Placed>();
  for (const [key, at] of local) positions.set(key, { x: at.x, y: at.y + rows[rowOfKey(key)].top });
  for (const frame of frames) frame.y = rows[rowOf.get(frame.key) ?? 0].top;

  const moreAnchors = new Map<string, Rect>();
  for (const frame of frames) {
    for (const band of frame.bands) {
      if (band.moreY === undefined) continue;
      const secKey = band.section ?? band.layer;
      moreAnchors.set(`more|${frame.key}|${secKey}`, {
        x: frame.x + HOST_CARD_PAD_X,
        y: frame.y + band.moreY,
        w: frame.width - 2 * HOST_CARD_PAD_X,
        h: HOST_SEC_MORE,
      });
    }
  }

  const middle = (key: string) => {
    const at = positions.get(key);
    if (at) return at.y + (isPeer.has(key) ? PEER_H : INFRA_NODE_H) / 2;
    const frame = frameOf.get(region(key));
    return (frame?.y ?? 0) + BOX_HEAD / 2;
  };

  // The chips of the other machines, in a strip above, each over the nodes it talks to.
  const across_ = (key: string) => {
    const at = positions.get(key);
    if (at) return at.x + (isPeer.has(key) ? NODE_W : INFRA_NODE_W) / 2;
    const frame = frameOf.get(region(key));
    return (frame?.x ?? 0) + 120;
  };
  if (peers.length) {
    const wants = peers.map(key => {
      const near = links.filter(link => link.source === key || link.target === key).flatMap(link => (link.source === key ? link.inner?.[1] : link.inner?.[0]) ?? []);
      return { key, want: near.length ? near.reduce((sum, end) => sum + across_(end), 0) / near.length : 0 };
    }).sort((a, b) => a.want - b.want || compare(a.key, b.key));
    const placed = placeRow(wants.map(item => item.want - NODE_W / 2), NODE_W + 20);
    wants.forEach((item, index) => positions.set(item.key, { x: Math.round(placed[index]), y: -PEER_H - PEER_GAP }));
  }

  // Where each line ends, and the way it heads there: `dir` points into the frame or node it meets.
  type End = { point: Placed; dir: Placed };
  const paths = new Map<string, EdgePath>();
  const nodeSide = (key: string, side: 'l' | 'r'): End => {
    const at = positions.get(key) ?? { x: 0, y: 0 };
    const width = isPeer.has(key) ? NODE_W : INFRA_NODE_W;
    const height = isPeer.has(key) ? PEER_H : INFRA_NODE_H;
    return side === 'l' ? { point: { x: at.x, y: at.y + height / 2 }, dir: { x: 1, y: 0 } } : { point: { x: at.x + width, y: at.y + height / 2 }, dir: { x: -1, y: 0 } };
  };
  const finish = (link: HostLink, points: Placed[], leave: Placed, arrive: Placed, mid: Placed, bend: 'curve' | 'square') => {
    const arrows: string[] = [];
    const last = points.length - 1;
    if (link.forward) {
      arrows.push(arrowHead(points[last], arrive));
      points[last] = back(points[last], arrive, ARROW);
    }
    if (link.backward) {
      const reverse = { x: -leave.x, y: -leave.y };
      arrows.push(arrowHead(points[0], reverse));
      points[0] = back(points[0], reverse, ARROW);
    }
    const line = bend === 'curve' ? curve(points[0], leave, points[last], arrive) : orthogonal(points);
    paths.set(link.id, { line, arrow: arrows.join(''), mid: { x: round(mid.x), y: round(mid.y) } });
  };

  // Neighbours on the same row: orthogonal routes through the gap between adjacent frames.
  const pairs = new Map<string, [End | null, End | null]>();
  const sideWants = new Map<string, { id: string; end: 0 | 1; want: number }[]>();
  const leftOf = (key: string) => column.get(region(key)) ?? 0;
  for (const link of across) {
    const pair: [End | null, End | null] = [null, null];
    const leftToRight = leftOf(link.source) < leftOf(link.target);
    [link.source, link.target].forEach((key, index) => {
      const side = (index === 0) === leftToRight ? 'r' : 'l';
      if (!frameOf.has(key)) {
        pair[index] = nodeSide(key, side);
        return;
      }
      const near = link.inner?.[index] ?? [];
      const want = near.length ? near.reduce((sum, end) => sum + middle(end), 0) / near.length : middle(key);
      const slot = `${key}|${side}`;
      const list = sideWants.get(slot) ?? [];
      list.push({ id: link.id, end: index as 0 | 1, want });
      sideWants.set(slot, list);
    });
    pairs.set(link.id, pair);
  }
  for (const [slot, list] of sideWants) {
    const [key, side] = slot.split('|');
    const frame = frameOf.get(key)!;
    list.sort((p, q) => p.want - q.want || compare(p.id, q.id));
    const lowest = frame.y + BOX_HEAD / 2;
    const highest = frame.y + frame.height - 14;
    const placed = placeRow(list.map(item => Math.max(lowest, Math.min(highest, item.want))), BUNDLE_GAP);
    const overflow = Math.max(0, placed[placed.length - 1] - highest);
    list.forEach((item, index) => {
      const at = Math.max(lowest, placed[index] - overflow);
      pairs.get(item.id)![item.end] = side === 'r' ? { point: { x: frame.x + frame.width, y: at }, dir: { x: -1, y: 0 } } : { point: { x: frame.x, y: at }, dir: { x: 1, y: 0 } };
    });
  }
  const gapGroups = new Map<string, { link: HostLink; a: End; b: End }[]>();
  for (const link of across) {
    const [a, b] = pairs.get(link.id) ?? [null, null];
    if (!a || !b) continue;
    const gapKey = `${rowOfKey(link.source)}|${Math.min(leftOf(link.source), leftOf(link.target))}`;
    const list = gapGroups.get(gapKey) ?? [];
    list.push({ link, a, b });
    gapGroups.set(gapKey, list);
  }
  for (const list of gapGroups.values()) {
    list.sort((p, q) => p.a.point.y + p.b.point.y - (q.a.point.y + q.b.point.y) || compare(p.link.id, q.link.id));
    list.forEach(({ link, a, b }, idx) => {
      const midX = (a.point.x + b.point.x) / 2 + (idx - (list.length - 1) / 2) * 10;
      const midY = (a.point.y + b.point.y) / 2;
      const pts = Math.abs(a.point.y - b.point.y) < 1
        ? [a.point, b.point]
        : [a.point, { x: midX, y: a.point.y }, { x: midX, y: b.point.y }, b.point];
      finish(link, pts, { x: -a.dir.x, y: -a.dir.y }, b.dir, { x: midX, y: midY }, 'square');
    });
  }

  // To a chip above: out of the frame's top (several spread along it), up into the chip's bottom.
  const tops = new Map<string, { link: HostLink; end: 0 | 1; want: number }[]>();
  for (const link of up) {
    const index = isPeer.has(link.source) ? 1 : 0;
    const key = index === 0 ? link.source : link.target;
    const near = link.inner?.[index] ?? [];
    const chip = positions.get(index === 0 ? link.target : link.source);
    const want = near.length ? near.reduce((sum, end) => sum + across_(end), 0) / near.length : (chip?.x ?? 0) + NODE_W / 2;
    const list = tops.get(key) ?? [];
    list.push({ link, end: index as 0 | 1, want });
    tops.set(key, list);
  }
  for (const [key, list] of tops) {
    const frame = frameOf.get(key);
    list.sort((p, q) => p.want - q.want || compare(p.link.id, q.link.id));
    const placed = placeRow(list.map(item => item.want), BUNDLE_GAP);
    list.forEach((item, index) => {
      const x = frame ? Math.max(frame.x + 16, Math.min(frame.x + frame.width - 16, placed[index])) : placed[index];
      const box = { x, y: frame ? frame.y : (positions.get(key)?.y ?? 0) };
      const chip = positions.get(item.end === 0 ? item.link.target : item.link.source)!;
      const topY = { x: chip.x + NODE_W / 2, y: chip.y + PEER_H };
      const ends = item.end === 0 ? [box, topY] : [topY, box];
      const into = (point: Placed) => (point === box ? { x: 0, y: 1 } : { x: 0, y: -1 });
      const midX = (box.x + topY.x) / 2;
      const midY = (box.y + topY.y) / 2;
      const pts = Math.abs(box.x - topY.x) < 1 ? ends : [ends[0], { x: ends[0].x, y: midY }, { x: ends[1].x, y: midY }, ends[1]];
      finish(item.link, pts, { x: -into(ends[0]).x, y: -into(ends[0]).y }, into(ends[1]), { x: midX, y: midY }, 'square');
    });
  }

  // Orthogonal routing along inter-row corridors; only detour around the outer perimeter when strictly skipping an intermediate row.
  const rowBounds = rows.map(r => {
    let minX = Infinity;
    let maxX = -Infinity;
    for (const k of r.frames) {
      const f = frameOf.get(k);
      if (!f) continue;
      minX = Math.min(minX, f.x);
      maxX = Math.max(maxX, f.x + f.width);
    }
    return { minX: Number.isFinite(minX) ? minX : 0, maxX: Number.isFinite(maxX) ? maxX : 0 };
  });
  const globalMinX = Math.min(0, ...rowBounds.map(b => b.minX));
  const globalMaxX = Math.max(0, ...rowBounds.map(b => b.maxX));
  let leftDetourCount = 0;
  let rightDetourCount = 0;
  const crossesIntermediateFrame = (x: number, rA: number, rB: number) => {
    const lo = Math.min(rA, rB) + 1;
    const hi = Math.max(rA, rB) - 1;
    for (let r = lo; r <= hi; r += 1) {
      for (const k of rows[r].frames) {
        const f = frameOf.get(k);
        if (f && x > f.x - 6 && x < f.x + f.width + 6) return true;
      }
    }
    return false;
  };
  let minExtentX = 0;
  let maxExtentX = Math.max(HOST_CARD_W, ...rows.map(row => row.right));
  for (const link of below) {
    const rowIdx = corridorOf(link);
    const row = rows[rowIdx];
    const tallest = row.frames.length > 0 ? Math.max(...row.frames.map(key => frameOf.get(key)!.height)) : BOX_HEAD + 10;
    const level = row.top + tallest + CORRIDOR / 2 + (trackOf.get(link.id) ?? 0) * TRACK;
    const r0 = rowOfKey(link.source);
    const r1 = rowOfKey(link.target);
    const x0 = endX(link, 0);
    const x1 = endX(link, 1);
    minExtentX = Math.min(minExtentX, x0 - 16, x1 - 16);
    maxExtentX = Math.max(maxExtentX, x0 + 16, x1 + 16);
    const needsOuter = Math.abs(r0 - r1) > 1 && (crossesIntermediateFrame(x0, r0, r1) || crossesIntermediateFrame(x1, r0, r1));

    if (needsOuter) {
      const avgX = (x0 + x1) / 2;
      const goLeft = avgX - globalMinX <= globalMaxX - avgX;
      const outerX = goLeft ? globalMinX - 36 - leftDetourCount++ * TRACK : globalMaxX + 36 + rightDetourCount++ * TRACK;
      minExtentX = Math.min(minExtentX, outerX - 24);
      maxExtentX = Math.max(maxExtentX, outerX + 24);
      const exitY = (key: string, end: 0 | 1): { points: Placed[]; laneY: number } => {
        const frame = frameOf.get(key);
        if (frame) {
          const rIdx = rowOfKey(key);
          const corrY = rIdx === rowIdx ? level : rows[rIdx].top - 16;
          const x = endX(link, end);
          const edgeY = rIdx === rowIdx ? frame.y + frame.height : frame.y;
          return { points: [{ x, y: edgeY }, { x, y: corrY }], laneY: corrY };
        }
        const pos = positions.get(key) ?? { x: 0, y: 0 };
        const cx = endX(link, end);
        const goBottom = sideOf(key, link) === 'b';
        const edgeY = goBottom ? pos.y + INFRA_NODE_H : pos.y;
        const gapY = goBottom ? pos.y + INFRA_NODE_H + 10 : pos.y - 10;
        const rIdx = rowOfKey(key);
        const corrY = rIdx === rowIdx ? level : rows[rIdx].top - 16;
        return { points: [{ x: pos.x + INFRA_NODE_W / 2, y: edgeY }, { x: pos.x + INFRA_NODE_W / 2, y: gapY }, { x: cx, y: gapY }, { x: cx, y: corrY }], laneY: corrY };
      };
      const a = exitY(link.source, 0);
      const b = exitY(link.target, 1);
      const midY = (a.laneY + b.laneY) / 2;
      const points: Placed[] = [...a.points, { x: outerX, y: a.laneY }, { x: outerX, y: b.laneY }, ...[...b.points].reverse()];
      finish(link, points, heading(points[0], points[1]), heading(points[points.length - 2], points[points.length - 1]), { x: outerX, y: midY }, 'square');
      continue;
    }

    const leg = (key: string, end: 0 | 1): Placed[] => {
      const frame = frameOf.get(key);
      if (frame) {
        const x = endX(link, end);
        return [{ x, y: sideOf(key, link) === 'b' ? frame.y + frame.height : frame.y }, { x, y: level }];
      }
      const pos = positions.get(key) ?? { x: 0, y: 0 };
      const cx = endX(link, end);
      const goBottom = sideOf(key, link) === 'b';
      const edgeY = goBottom ? pos.y + INFRA_NODE_H : pos.y;
      const gapY = goBottom ? pos.y + INFRA_NODE_H + 10 : pos.y - 10;
      return [{ x: pos.x + INFRA_NODE_W / 2, y: edgeY }, { x: pos.x + INFRA_NODE_W / 2, y: gapY }, { x: cx, y: gapY }, { x: cx, y: level }];
    };
    const head = leg(link.source, 0);
    const tail = leg(link.target, 1).reverse();
    const points = [...head, ...tail];
    const xs = [head[head.length - 1].x, tail[0].x];
    finish(link, points, heading(points[0], points[1]), heading(points[points.length - 2], points[points.length - 1]), { x: (xs[0] + xs[1]) / 2, y: level }, 'square');
  }

  // Inside a region: between the facing sides of the two nodes, several on one side fanned out.
  type Side = 't' | 'b' | 'l' | 'r';
  const slots = new Map<string, { id: string; end: 0 | 1; toward: number }[]>();
  const sidesOf = new Map<string, [Side, Side]>();
  for (const link of internal) {
    const p = positions.get(link.source);
    const q = positions.get(link.target);
    if (!p || !q) continue;
    const sameRowNonAdjacent = Math.abs(p.y - q.y) < 1 && Math.abs(p.x - q.x) > HCOL + 10;
    const sides: [Side, Side] = sameRowNonAdjacent
      ? ['b', 'b']
      : q.y >= p.y + INFRA_NODE_H ? ['b', 't'] : q.y + INFRA_NODE_H <= p.y ? ['t', 'b'] : q.x > p.x ? ['r', 'l'] : ['l', 'r'];
    sidesOf.set(link.id, sides);
    [link.source, link.target].forEach((key, index) => {
      const other = index === 0 ? q : p;
      const vertical = sides[index] === 't' || sides[index] === 'b';
      const slot = `${key}|${sides[index]}`;
      const list = slots.get(slot) ?? [];
      list.push({ id: link.id, end: index as 0 | 1, toward: vertical ? other.x : other.y });
      slots.set(slot, list);
    });
  }
  const offsets = new Map<string, number>();
  for (const [slot, list] of slots) {
    const vertical = slot.endsWith('|t') || slot.endsWith('|b');
    list.sort((p, q) => p.toward - q.toward || compare(p.id, q.id));
    const room = vertical ? INFRA_NODE_W - 48 : INFRA_NODE_H - 12;
    const gap = list.length < 2 ? 0 : Math.min(vertical ? 12 : PORT_GAP, room / (list.length - 1));
    list.forEach((item, index) => offsets.set(`${item.id}|${item.end}`, (index - (list.length - 1) / 2) * gap));
  }
  const into: Record<Side, Placed> = { t: { x: 0, y: 1 }, b: { x: 0, y: -1 }, l: { x: 1, y: 0 }, r: { x: -1, y: 0 } };
  const endAt = (key: string, side: Side, offset: number): Placed => {
    const at = positions.get(key)!;
    if (side === 't') return { x: at.x + INFRA_NODE_W / 2 + offset, y: at.y };
    if (side === 'b') return { x: at.x + INFRA_NODE_W / 2 + offset, y: at.y + INFRA_NODE_H };
    if (side === 'l') return { x: at.x, y: at.y + INFRA_NODE_H / 2 + offset };
    return { x: at.x + INFRA_NODE_W, y: at.y + INFRA_NODE_H / 2 + offset };
  };
  for (const link of internal) {
    const sides = sidesOf.get(link.id);
    if (!sides) continue;
    const a = endAt(link.source, sides[0], offsets.get(`${link.id}|0`) ?? 0);
    const b = endAt(link.target, sides[1], offsets.get(`${link.id}|1`) ?? 0);
    const sameSideBow = sides[0] === 'b' && sides[1] === 'b';
    const mid = sameSideBow ? { x: (a.x + b.x) / 2, y: a.y + 18 } : { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 };
    finish(link, [a, b], { x: -into[sides[0]].x, y: -into[sides[0]].y }, into[sides[1]], mid, 'curve');
  }

  return { positions, labels: [], frames, paths, moreAnchors, extent: { left: minExtentX, right: maxExtentX, bottom: top } };
}

/**
 * Splits widths, in order, into `count` rows so that the widest row (with `gap` between items) is
 * as narrow as it can be. Each row lists the indexes it holds.
 */
export function splitRows(widths: number[], count: number, gap: number): number[][] {
  const n = widths.length;
  if (count <= 1 || n <= 1) return [widths.map((_, index) => index)];
  const prefix = [0];
  for (const width of widths) prefix.push(prefix[prefix.length - 1] + width);
  const span = (from: number, to: number) => prefix[to] - prefix[from] + gap * (to - from - 1);
  // best[k][i]: the narrowest widest row splitting the first i items into k rows.
  const best: number[][] = Array.from({ length: count + 1 }, () => new Array<number>(n + 1).fill(Infinity));
  const cut: number[][] = Array.from({ length: count + 1 }, () => new Array<number>(n + 1).fill(0));
  best[0][0] = 0;
  for (let k = 1; k <= count; k += 1) {
    for (let i = 1; i <= n; i += 1) {
      for (let j = k - 1; j < i; j += 1) {
        const value = Math.max(best[k - 1][j], span(j, i));
        if (value < best[k][i] - 1e-9) {
          best[k][i] = value;
          cut[k][i] = j;
        }
      }
    }
  }
  const result: number[][] = [];
  for (let k = count, i = n; k > 0; k -= 1) {
    const j = cut[k][i];
    result.unshift(Array.from({ length: i - j }, (_, index) => j + index));
    i = j;
  }
  return result.filter(row => row.length > 0);
}

/** One connected call chain, laid out on its own with its top-left corner at 0,0. */
interface Chain {
  width: number;
  height: number;
  positions: Map<string, Placed>;
  /** For each edge, the points where it crosses the columns it skips, from its source to its target. */
  bends: Map<string, Placed[]>;
}

/** The strongly connected components (Tarjan's algorithm, without recursion): each node's component number. */
function components(keys: string[], out: Map<string, FlowLink[]>): Map<string, number> {
  const index = new Map<string, number>();
  const low = new Map<string, number>();
  const component = new Map<string, number>();
  const stack: string[] = [];
  let counter = 0;
  for (const root of keys) {
    if (index.has(root)) continue;
    const walk = [{ key: root, next: 0 }];
    index.set(root, counter);
    low.set(root, counter++);
    stack.push(root);
    while (walk.length) {
      const top = walk[walk.length - 1];
      const list = out.get(top.key) ?? [];
      if (top.next < list.length) {
        const next = list[top.next++].target;
        if (!index.has(next)) {
          index.set(next, counter);
          low.set(next, counter++);
          stack.push(next);
          walk.push({ key: next, next: 0 });
        } else if (!component.has(next)) low.set(top.key, Math.min(low.get(top.key)!, index.get(next)!));
        continue;
      }
      walk.pop();
      if (walk.length) {
        const parent = walk[walk.length - 1].key;
        low.set(parent, Math.min(low.get(parent)!, low.get(top.key)!));
      }
      if (low.get(top.key) === index.get(top.key)) {
        let member: string | undefined;
        do {
          member = stack.pop()!;
          component.set(member, index.get(top.key)!);
        } while (member !== top.key);
      }
    }
  }
  return component;
}

function isStoreLeaf(
  key: string,
  forward: Map<string, string[]>,
  into: Map<string, FlowLink[]>,
  back: Set<string>,
  itemByKey?: Map<string, LayoutItem>,
): boolean {
  const incoming = into.get(key) ?? [];
  if ((forward.get(key)?.length ?? 0) !== 0 || incoming.length === 0) return false;
  const item = itemByKey?.get(key);
  if (item?.appKey) return false;
  return item?.layer === 'middleware' || incoming.every(link => link.kind === 'dep' && !back.has(link.id));
}

/**
 * Columns from the edges alone. Cycles are broken first: within a group of nodes that call each
 * other round, the edge that leads back towards the entry points (to a node fewer hops from them)
 * is laid out reversed. Then every node goes one column right of the furthest node calling it, so
 * entry points with no caller start the first column and each hop of a chain is the next. Pure
 * stores/middleware leaves align into a dedicated rightmost column when non-stores share `last`.
 */
function columnsOf(
  keys: string[],
  links: FlowLink[],
  itemByKey?: Map<string, LayoutItem>,
): { column: Map<string, number>; back: Set<string>; storeCols: Set<string>; storeCol: number } {
  const out = new Map<string, FlowLink[]>(keys.map(key => [key, []]));
  const callers = new Map<string, number>(keys.map(key => [key, 0]));
  for (const link of links) {
    out.get(link.source)?.push(link);
    callers.set(link.target, (callers.get(link.target) ?? 0) + 1);
  }
  // Hops from the entry points; a cycle no entry point reaches starts at its first node.
  const hops = new Map<string, number>();
  const queue = keys.filter(key => callers.get(key) === 0);
  for (const key of queue) hops.set(key, 0);
  for (let seed = 0, head = 0; ; ) {
    for (; head < queue.length; head += 1) {
      for (const link of out.get(queue[head]) ?? []) {
        if (hops.has(link.target)) continue;
        hops.set(link.target, (hops.get(queue[head]) ?? 0) + 1);
        queue.push(link.target);
      }
    }
    while (seed < keys.length && hops.has(keys[seed])) seed += 1;
    if (seed === keys.length) break;
    hops.set(keys[seed], 0);
    queue.push(keys[seed]);
  }
  const position = new Map(keys.map((key, index) => [key, index]));
  const ahead = (a: string, b: string) => (hops.get(a) ?? 0) - (hops.get(b) ?? 0) || (position.get(a) ?? 0) - (position.get(b) ?? 0);
  const component = components(keys, out);
  const back = new Set<string>();
  for (const link of links) if (component.get(link.source) === component.get(link.target) && ahead(link.target, link.source) < 0) back.add(link.id);

  const forward = new Map<string, string[]>(keys.map(key => [key, []]));
  const into = new Map<string, FlowLink[]>(keys.map(key => [key, []]));
  for (const link of links) {
    const [from, to] = back.has(link.id) ? [link.target, link.source] : [link.source, link.target];
    forward.get(from)?.push(to);
    into.get(to)?.push(link);
  }
  const pending = new Map(keys.map(key => [key, into.get(key)?.length ?? 0]));
  const column = new Map<string, number>(keys.map(key => [key, 0]));
  const ready = keys.filter(key => pending.get(key) === 0);
  for (let index = 0; index < ready.length; index += 1) {
    const key = ready[index];
    for (const next of forward.get(key) ?? []) {
      column.set(next, Math.max(column.get(next) ?? 0, (column.get(key) ?? 0) + 1));
      const left = (pending.get(next) ?? 0) - 1;
      pending.set(next, left);
      if (left === 0) ready.push(next);
    }
  }

  const storeCols = new Set<string>();
  for (const key of keys) {
    if (isStoreLeaf(key, forward, into, back, itemByKey)) storeCols.add(key);
  }
  const nonStoreLast = Math.max(0, ...keys.filter(key => !storeCols.has(key)).map(key => column.get(key) ?? 0));
  const hasNonStore = keys.some(key => !storeCols.has(key));
  const storeCol = storeCols.size > 0 && hasNonStore ? nonStoreLast + 1 : Math.max(0, ...column.values());
  for (const key of storeCols) column.set(key, storeCol);

  return { column, back, storeCols, storeCol };
}

/** dagre takes the columns as they are; it is left to order each column and to route the edges. */
const keepRanks = ((graph: Graph) => {
  for (const key of graph.nodes()) {
    const label = graph.node(key);
    if (typeof label.rank !== 'number') label.rank = -2; // dagre's own root node, left of everything
  }
}) as unknown as GraphLabel['ranker'];

function layoutChain(
  keys: string[],
  links: FlowLink[],
  widthOf: (k: string) => number,
  itemByKey?: Map<string, LayoutItem>,
): Chain & { column: Map<string, number>; storeCols: Set<string>; storeCol: number } {
  const { column, back, storeCols, storeCol } = columnsOf(keys, links, itemByKey);
  const graph = new dagre.graphlib.Graph();
  graph.setGraph({ rankdir: 'LR', nodesep: NODE_GAP, edgesep: EDGE_GAP, ranksep: RANK_GAP, ranker: keepRanks });
  graph.setDefaultEdgeLabel(() => ({}));
  // dagre doubles every rank to make room for edge labels between them, so a column is two ranks.
  for (const key of keys) graph.setNode(key, { width: widthOf(key), height: NODE_H, rank: 2 * (column.get(key) ?? 0) });
  const ends = (link: FlowLink) => (back.has(link.id) ? [link.target, link.source] : [link.source, link.target]);
  for (const link of links) {
    const [from, to] = ends(link);
    if (!graph.hasEdge(from, to)) graph.setEdge(from, to, { weight: link.kind === 'member' ? 1 : 2 });
  }
  dagre.layout(graph);

  const positions = new Map<string, Placed>();
  let width = 0;
  let height = 0;
  for (const key of keys) {
    const w = widthOf(key);
    const { x = 0, y = 0 } = graph.node(key);
    positions.set(key, { x: x - w / 2, y: y - NODE_H / 2 });
    width = Math.max(width, x + w / 2);
    height = Math.max(height, y + NODE_H / 2);
  }
  // A long edge passes each column it skips through a slot of its own, which dagre placed like a
  // node: keep those (they sit on a column's center line) and run straight across the column there.
  const bends = new Map<string, Placed[]>();
  for (const link of links) {
    const [from, to] = ends(link);
    const points: Placed[] = [];
    for (const point of graph.edge(from, to)?.points ?? []) {
      const slot = (point.x - NODE_W / 2) / STEP;
      const lane = Math.round(slot);
      if (Math.abs(slot - lane) > 0.01 || lane <= (column.get(from) ?? 0) || lane >= (column.get(to) ?? 0)) continue;
      points.push({ x: point.x - NODE_W / 2, y: point.y }, { x: point.x + NODE_W / 2, y: point.y });
      height = Math.max(height, point.y);
    }
    bends.set(link.id, back.has(link.id) ? points.reverse() : points);
  }
  return { width, height, positions, bends, column, storeCols, storeCol };
}

function buildFlowColumnHeaders(
  colX: number[],
  colW: number[],
  hasStores: boolean,
): ColumnHeader[] {
  const maxCol = colX.length - 1;
  if (maxCol < 1) return [];
  const headers: ColumnHeader[] = [{ role: 'entry', x: colX[0], width: colW[0] }];
  if (hasStores) {
    if (maxCol >= 2) {
      headers.push({
        role: 'service',
        x: colX[1],
        width: colX[maxCol - 1] + colW[maxCol - 1] - colX[1],
      });
    }
    headers.push({ role: 'store', x: colX[maxCol], width: colW[maxCol] });
  } else {
    headers.push({
      role: 'service',
      x: colX[1],
      width: colX[maxCol] + colW[maxCol] - colX[1],
    });
  }
  return headers;
}

/**
 * The call flow: left-to-right from entry services to downstream stores. When applications own
 * services (`appKey`), each application becomes a horizontal swimlane wrapping its members while
 * keeping global Entry -> Service -> Store column alignment and zero overlap.
 */
export function layoutFlow(nodes: LayoutItem[], links: FlowLink[], maxCols: number, qpsByKey?: Map<string, number>): Layout {
  const itemByKey = new Map(nodes.map(node => [node.key, node]));
  const widthMap = new Map<string, number>();
  for (const item of nodes) if (item.width) widthMap.set(item.key, item.width);
  const widthOf = (key: string) => widthMap.get(key) ?? NODE_W;
  const qpsOf = (key: string) => qpsByKey?.get(key) ?? -1;
  const sorted = [...nodes].sort((a, b) => {
    if (qpsByKey && qpsByKey.size > 0) {
      const qa = qpsOf(a.key);
      const qb = qpsOf(b.key);
      if (qa !== qb) return qb - qa;
    }
    return itemOrder(a, b);
  });
  const order = new Map(sorted.map((node, index) => [node.key, index]));
  const at = (key: string) => order.get(key) ?? 0;
  const valid = links
    .filter(link => link.source !== link.target && order.has(link.source) && order.has(link.target))
    .sort((a, b) => at(a.source) - at(b.source) || at(a.target) - at(b.target) || compare(a.id, b.id));

  const hasSwimlanes = nodes.some(node => Boolean(node.appKey));
  if (hasSwimlanes) {
    const linked = new Set<string>();
    for (const link of valid) {
      linked.add(link.source);
      linked.add(link.target);
    }
    const connectedItems = [...nodes]
      .filter(node => linked.has(node.key) || Boolean(node.appKey))
      .sort(itemOrder);
    const connectedKeys = connectedItems.map(item => item.key);
    const connectedSet = new Set(connectedKeys);

    const { column, storeCols, storeCol } = columnsOf(connectedKeys, valid, itemByKey);
    const maxCol = Math.max(0, ...column.values());
    const colW = Array.from({ length: maxCol + 1 }, () => NODE_W);
    for (const key of connectedKeys) {
      const c = column.get(key) ?? 0;
      colW[c] = Math.max(colW[c], widthOf(key));
    }
    const colX: number[] = [];
    for (let c = 0; c <= maxCol; c += 1) {
      colX.push(c === 0 ? APP_PAD_X : colX[c - 1] + colW[c - 1] + RANK_GAP);
    }

    const storeKeys = connectedKeys.filter(key => storeCols.has(key) && !itemByKey.get(key)?.appKey);
    const storeKeySet = new Set(storeKeys);
    const bandGroups = new Map<string, string[]>();
    for (const key of connectedKeys) {
      if (storeKeySet.has(key)) continue;
      const bandId = itemByKey.get(key)?.appKey ?? '__ungrouped__';
      const list = bandGroups.get(bandId);
      if (list) list.push(key);
      else bandGroups.set(bandId, [key]);
    }
    const peakQps = (keys: string[]) => Math.max(-1, ...keys.map(qpsOf));
    const bandIds = [...bandGroups.keys()].sort((a, b) => {
      if (a === '__ungrouped__') return 1;
      if (b === '__ungrouped__') return -1;
      const qa = qpsByKey && qpsByKey.size > 0 ? peakQps(bandGroups.get(a)!) : -1;
      const qb = qpsByKey && qpsByKey.size > 0 ? peakQps(bandGroups.get(b)!) : -1;
      if (qa !== qb) return qb - qa;
      const lenDiff = bandGroups.get(b)!.length - bandGroups.get(a)!.length;
      return lenDiff !== 0 ? lenDiff : compare(a, b);
    });

    const adj = new Map<string, string[]>();
    for (const link of valid) {
      adj.set(link.source, [...(adj.get(link.source) ?? []), link.target]);
      adj.set(link.target, [...(adj.get(link.target) ?? []), link.source]);
    }

    const positions = new Map<string, Placed>();
    const appFrames: AppFrame[] = [];
    const headerOffset = maxCol >= 1 ? 34 : 0;
    let bandTop = headerOffset;
    let maxWidth = 0;

    for (const bandId of bandIds) {
      const members = bandGroups.get(bandId)!;
      const memberSet = new Set(members);
      const colsInBand = [...new Set(members.map(key => column.get(key) ?? 0))].sort((a, b) => a - b);
      const colBuckets = new Map<number, string[]>();
      for (const c of colsInBand) {
        const list = members
          .filter(key => (column.get(key) ?? 0) === c)
          .sort((a, b) => {
            if (qpsByKey && qpsByKey.size > 0) {
              const qa = qpsOf(a);
              const qb = qpsOf(b);
              if (qa !== qb) return qb - qa;
            }
            return itemOrder(itemByKey.get(a)!, itemByKey.get(b)!);
          });
        colBuckets.set(c, list);
      }

      // Local barycenter ordering within the band so connected services align horizontally.
      const rowPos = new Map<string, number>();
      const refreshRows = () => {
        for (const c of colsInBand) {
          colBuckets.get(c)!.forEach((key, idx) => rowPos.set(key, idx));
        }
      };
      refreshRows();
      for (let sweep = 0; sweep < 2; sweep += 1) {
        for (const c of colsInBand) {
          const list = colBuckets.get(c)!;
          list.sort((a, b) => {
            const avg = (key: string) => {
              const peers = (adj.get(key) ?? []).filter(p => memberSet.has(p) && (column.get(p) ?? 0) < c);
              return peers.length ? peers.reduce((s, p) => s + (rowPos.get(p) ?? 0), 0) / peers.length : (rowPos.get(key) ?? 0);
            };
            return avg(a) - avg(b) || (rowPos.get(a) ?? 0) - (rowPos.get(b) ?? 0);
          });
          refreshRows();
        }
        for (let ci = colsInBand.length - 1; ci >= 0; ci -= 1) {
          const c = colsInBand[ci];
          const list = colBuckets.get(c)!;
          list.sort((a, b) => {
            const avg = (key: string) => {
              const peers = (adj.get(key) ?? []).filter(p => memberSet.has(p) && (column.get(p) ?? 0) > c);
              return peers.length ? peers.reduce((s, p) => s + (rowPos.get(p) ?? 0), 0) / peers.length : (rowPos.get(key) ?? 0);
            };
            return avg(a) - avg(b) || (rowPos.get(a) ?? 0) - (rowPos.get(b) ?? 0);
          });
          refreshRows();
        }
      }

      const maxRows = Math.max(1, ...colsInBand.map(c => colBuckets.get(c)!.length));
      const contentH = maxRows * NODE_H + (maxRows - 1) * NODE_GAP;
      const isApp = bandId !== '__ungrouped__';
      const head = isApp ? APP_HEAD : 0;
      const padY = isApp ? APP_PAD_Y : 0;
      const bandHeight = head + padY * 2 + contentH;

      for (const c of colsInBand) {
        const list = colBuckets.get(c)!;
        const colH = list.length * NODE_H + (list.length - 1) * NODE_GAP;
        const startY = bandTop + head + padY + Math.round((contentH - colH) / 2);
        list.forEach((key, idx) => {
          const px = colX[c];
          const py = startY + idx * (NODE_H + NODE_GAP);
          positions.set(key, { x: px, y: py });
          maxWidth = Math.max(maxWidth, px + widthOf(key));
        });
      }

      if (isApp) {
        const minC = colsInBand[0];
        const maxC = colsInBand[colsInBand.length - 1];
        const fx = colX[minC] - APP_PAD_X;
        const fw = Math.max(NODE_W + APP_PAD_X * 2, colX[maxC] + colW[maxC] - colX[minC] + APP_PAD_X * 2);
        appFrames.push({ key: bandId, x: fx, y: bandTop, width: fw, height: bandHeight });
        maxWidth = Math.max(maxWidth, fx + fw);
      }
      bandTop += bandHeight + APP_GAP_Y;
    }

    // Place shared rightmost stores aligned to the average Y of their callers across swimlanes.
    if (storeKeys.length > 0) {
      const callersOf = new Map<string, string[]>();
      for (const link of valid) {
        if (!storeKeySet.has(link.target)) continue;
        callersOf.set(link.target, [...(callersOf.get(link.target) ?? []), link.source]);
      }
      const wants = storeKeys
        .map(key => {
          const cs = (callersOf.get(key) ?? []).filter(c => positions.has(c));
          const want = cs.length ? cs.reduce((sum, c) => sum + positions.get(c)!.y, 0) / cs.length : headerOffset;
          return { key, want };
        })
        .sort((a, b) => a.want - b.want || itemOrder(itemByKey.get(a.key)!, itemByKey.get(b.key)!));
      const placedY = placeRow(wants.map(w => w.want), NODE_H + NODE_GAP);
      const minAllowedY = headerOffset + (appFrames.length > 0 ? APP_HEAD : 0);
      const shiftY = placedY.length > 0 && placedY[0] < minAllowedY ? minAllowedY - placedY[0] : 0;
      wants.forEach((w, idx) => {
        const px = colX[storeCol];
        positions.set(w.key, { x: px, y: Math.round(placedY[idx] + shiftY) });
        maxWidth = Math.max(maxWidth, px + widthOf(w.key));
      });
    }

    // Build routes and insert clear detour waypoints when spanning across intermediate occupied columns.
    const nodesByCol = new Map<number, Placed[]>();
    for (const key of connectedKeys) {
      const c = column.get(key) ?? 0;
      const p = positions.get(key);
      if (p) nodesByCol.set(c, [...(nodesByCol.get(c) ?? []), p]);
    }
    const routes = new Map<string, Placed[]>();
    for (const link of valid) {
      const from = positions.get(link.source);
      const to = positions.get(link.target);
      if (!from || !to) continue;
      const back = from.x > to.x;
      const start = { x: back ? from.x : from.x + widthOf(link.source), y: from.y + NODE_H / 2 };
      const end = { x: back ? to.x + widthOf(link.target) : to.x, y: to.y + NODE_H / 2 };
      const cFrom = column.get(link.source) ?? 0;
      const cTo = column.get(link.target) ?? 0;
      const waypoints: Placed[] = [];
      if (!back && cTo - cFrom > 1) {
        for (let c = cFrom + 1; c < cTo; c += 1) {
          const midColX = colX[c] + colW[c] / 2;
          const t = (midColX - start.x) / Math.max(1, end.x - start.x);
          const yAtCol = start.y + (end.y - start.y) * t;
          const blockers = (nodesByCol.get(c) ?? []).filter(p => yAtCol >= p.y - 8 && yAtCol <= p.y + NODE_H + 8);
          if (blockers.length > 0) {
            const allColNodes = [...(nodesByCol.get(c) ?? [])].sort((a, b) => a.y - b.y);
            const aboveY = Math.min(...blockers.map(p => p.y)) - 14;
            const belowY = Math.max(...blockers.map(p => p.y + NODE_H)) + 14;
            const clearAbove = !allColNodes.some(p => aboveY >= p.y - 4 && aboveY <= p.y + NODE_H + 4);
            const clearBelow = !allColNodes.some(p => belowY >= p.y - 4 && belowY <= p.y + NODE_H + 4);
            const chosenY = clearAbove && clearBelow
              ? (Math.abs(aboveY - yAtCol) <= Math.abs(belowY - yAtCol) ? aboveY : belowY)
              : clearBelow ? belowY : clearAbove ? aboveY : Math.max(...allColNodes.map(p => p.y + NODE_H)) + 14;
            waypoints.push({ x: colX[c] - 12, y: chosenY }, { x: colX[c] + colW[c] + 12, y: chosenY });
          }
        }
      }
      routes.set(link.id, [start, ...waypoints, end]);
    }
    spreadPorts(valid, routes);

    // Place loose nodes (no edges and no owning application) in a tidy grid below all swimlanes and stores.
    const labels: Layout['labels'] = [];
    const loose = sorted.filter(node => !connectedSet.has(node.key));
    const looseStep = Math.max(COL_W, ...loose.map(n => widthOf(n.key) + 30));
    const perRow = connectedKeys.length ? Math.max(4, Math.min(12, Math.floor((maxWidth + 30) / looseStep))) : maxCols;
    const maxNodeBottom = Math.max(
      0,
      ...[...positions.values()].map(p => p.y + NODE_H),
      ...appFrames.map(f => f.y + f.height),
    );
    let top = connectedKeys.length ? maxNodeBottom + LOOSE_GAP : 0;
    for (const layer of layerOrder) {
      const members = loose.filter(node => node.layer === layer);
      if (members.length === 0) continue;
      labels.push({ layer, x: 0, y: top });
      top += CAPTION_H;
      members.forEach((node, index) => positions.set(node.key, { x: (index % perRow) * looseStep, y: top + Math.floor(index / perRow) * (NODE_H + NODE_GAP) }));
      top += Math.ceil(members.length / perRow) * (NODE_H + NODE_GAP) - NODE_GAP + LOOSE_GAP / 2;
    }

    const columnHeaders = buildFlowColumnHeaders(colX, colW, storeCols.size > 0);
    return { positions, labels, routes, appFrames, columnHeaders, primaryKeys: connectedKeys };
  }

  // Fallback chain packing when no application swimlanes are present.
  const parent = new Map<string, string>();
  const find = (key: string): string => {
    let root = key;
    while (parent.get(root) !== root) root = parent.get(root) ?? root;
    parent.set(key, root);
    return root;
  };
  for (const link of valid) {
    for (const key of [link.source, link.target]) if (!parent.has(key)) parent.set(key, key);
    const [a, b] = [find(link.source), find(link.target)].sort((x, y) => at(x) - at(y));
    parent.set(b, a);
  }
  const groups = new Map<string, { keys: string[]; links: FlowLink[] }>();
  for (const node of sorted) {
    if (!parent.has(node.key)) continue;
    const root = find(node.key);
    const group = groups.get(root) ?? { keys: [], links: [] };
    group.keys.push(node.key);
    groups.set(root, group);
  }
  for (const link of valid) groups.get(find(link.source))?.links.push(link);
  const peakQps = (keys: string[]) => Math.max(-1, ...keys.map(qpsOf));
  const chains = [...groups.values()]
    .sort((a, b) => (qpsByKey && qpsByKey.size > 0 ? peakQps(b.keys) - peakQps(a.keys) : 0) || b.keys.length - a.keys.length || at(a.keys[0]) - at(b.keys[0]))
    .map(group => layoutChain(group.keys, group.links, widthOf, itemByKey));

  const positions = new Map<string, Placed>();
  const bends = new Map<string, Placed[]>();
  const rowWidth = Math.max(maxCols * COL_W, ...chains.map(chain => chain.width));
  let x = 0;
  let y = chains.length === 1 ? 30 : 0;
  let rowHeight = 0;
  let width = 0;
  for (const chain of chains) {
    if (x > 0 && x + chain.width > rowWidth) {
      x = 0;
      y += rowHeight + CHAIN_GAP_Y;
      rowHeight = 0;
    }
    for (const [key, place] of chain.positions) positions.set(key, { x: x + place.x, y: y + place.y });
    for (const [id, points] of chain.bends) bends.set(id, points.map(point => ({ x: x + point.x, y: y + point.y })));
    width = Math.max(width, x + chain.width);
    rowHeight = Math.max(rowHeight, chain.height);
    x += chain.width + CHAIN_GAP_X;
  }
  const routes = new Map<string, Placed[]>();
  for (const link of valid) {
    const from = positions.get(link.source);
    const to = positions.get(link.target);
    if (!from || !to) continue;
    // An edge that closes a cycle runs right to left: out of its source's left side, into its target's right.
    const back = from.x > to.x;
    const start = { x: back ? from.x : from.x + widthOf(link.source), y: from.y + NODE_H / 2 };
    const end = { x: back ? to.x + widthOf(link.target) : to.x, y: to.y + NODE_H / 2 };
    routes.set(link.id, [start, ...(bends.get(link.id) ?? []), end]);
  }
  spreadPorts(valid, routes);

  let columnHeaders: ColumnHeader[] | undefined;
  if (chains.length === 1) {
    const chain = chains[0];
    const maxC = Math.max(0, ...chain.column.values());
    if (maxC >= 1) {
      const cx: number[] = [];
      const cw: number[] = [];
      for (let c = 0; c <= maxC; c += 1) {
        const xs = [...chain.positions.entries()].filter(([k]) => (chain.column.get(k) ?? 0) === c);
        const minX = xs.length ? Math.min(...xs.map(([, p]) => p.x)) : 0;
        const maxX = xs.length ? Math.max(...xs.map(([k, p]) => p.x + widthOf(k))) : NODE_W;
        cx.push(minX);
        cw.push(Math.max(NODE_W, maxX - minX));
      }
      columnHeaders = buildFlowColumnHeaders(cx, cw, chain.storeCols.size > 0);
    }
  }

  // The rest, by layer, in rows as wide as the chains above (or the canvas, when there are none).
  const labels: Layout['labels'] = [];
  const loose = sorted.filter(node => !parent.has(node.key));
  const looseStep = Math.max(COL_W, ...loose.map(n => widthOf(n.key) + 30));
  const perRow = chains.length ? Math.max(4, Math.min(12, Math.floor((width + 30) / looseStep))) : maxCols;
  let top = chains.length ? y + rowHeight + LOOSE_GAP : 0;
  for (const layer of layerOrder) {
    const members = loose.filter(node => node.layer === layer);
    if (members.length === 0) continue;
    labels.push({ layer, x: 0, y: top });
    top += CAPTION_H;
    members.forEach((node, index) => positions.set(node.key, { x: (index % perRow) * looseStep, y: top + Math.floor(index / perRow) * (NODE_H + NODE_GAP) }));
    top += Math.ceil(members.length / perRow) * (NODE_H + NODE_GAP) - NODE_GAP + LOOSE_GAP / 2;
  }
  const primaryKeys = chains.length > 0 ? [...chains[0].positions.keys()] : undefined;
  return { positions, labels, routes, columnHeaders, primaryKeys };
}

/**
 * Several edges leaving (or entering) the same side of a node fan out a little along that side,
 * in the order of where they head, so they do not all meet in one point and cross on the way.
 */
function spreadPorts(links: FlowLink[], routes: Map<string, Placed[]>) {
  const sides = new Map<string, { point: Placed; toward: number; id: string }[]>();
  const add = (side: string, point: Placed, toward: Placed, id: string) => {
    const list = sides.get(side) ?? [];
    list.push({ point, toward: toward.y, id });
    sides.set(side, list);
  };
  for (const link of links) {
    const points = routes.get(link.id);
    if (!points) continue;
    add(`${link.source}|${points[0].x}`, points[0], points[1], link.id);
    add(`${link.target}|${points[points.length - 1].x}`, points[points.length - 1], points[points.length - 2], link.id);
  }
  for (const list of sides.values()) {
    if (list.length < 2) continue;
    list.sort((a, b) => a.toward - b.toward || compare(a.id, b.id));
    const gap = Math.min(PORT_GAP, (NODE_H - 16) / (list.length - 1));
    const center = list[0].point.y;
    list.forEach((end, index) => { end.point.y = center + (index - (list.length - 1) / 2) * gap; });
  }
}

const round = (value: number) => Math.round(value * 10) / 10;

/**
 * The SVG path of a call-flow edge through its points: a smooth curve between columns that leaves
 * and enters every point horizontally, straight through the columns a long edge passes, and an
 * arrowhead at the target.
 */
export function routePath(points: Placed[]): { line: string; arrow: string } {
  const end = points[points.length - 1];
  const before = points[points.length - 2];
  const direction = end.x >= before.x ? 1 : -1;
  const base = { x: end.x - direction * ARROW, y: end.y };
  const path = [...points.slice(0, -1), base];
  let line = `M${round(path[0].x)},${round(path[0].y)}`;
  for (let index = 1; index < path.length; index += 1) {
    const a = path[index - 1];
    const b = path[index];
    if (Math.abs(a.y - b.y) < 0.5) line += `L${round(b.x)},${round(b.y)}`;
    else {
      const middle = round((a.x + b.x) / 2);
      line += `C${middle},${round(a.y)} ${middle},${round(b.y)} ${round(b.x)},${round(b.y)}`;
    }
  }
  const arrow = `M${round(end.x)},${round(end.y)}L${round(base.x)},${round(end.y - ARROW / 2)}L${round(base.x)},${round(end.y + ARROW / 2)}Z`;
  return { line, arrow };
}
