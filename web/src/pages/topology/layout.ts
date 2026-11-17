import dagre, { type Graph, type GraphLabel } from '@dagrejs/dagre';
import type { Layer } from './api';
import { layerOrder } from './labels';

export const NODE_W = 160;
export const NODE_H = 48;
const COL_W = NODE_W + 30;
const ROW_GAP = 28;
/** Room between two layers for the right-angled edges to turn in. */
const LAYER_GAP = 96;
/** Where the layer names sit, left of the first column. */
export const LABEL_X = -128;
const SWEEPS = 3;

/** Call flow: the horizontal room between two columns, where the curves bend. */
const RANK_GAP = 112;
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
  name: string;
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
  /** The layer names: left of each band, or above each group of unlinked nodes. */
  labels: { layer: Layer; x: number; y: number }[];
  /** Call flow only: each edge as the points it passes through, from its source to its target. */
  routes?: Map<string, Placed[]>;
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

/**
 * The deployment view: fixed bands, top to bottom (application → network). A band with more
 * nodes than `maxCols` wraps into several rows, filled column by column so that left-to-right order
 * survives the wrap. The order inside a band comes from the barycenter heuristic: each node moves
 * towards the average position of its neighbours in the other bands, a few sweeps down and up,
 * which removes most crossings. Everything is a pure function of the input, so the same graph is
 * always drawn the same way and an auto-refresh does not move anything.
 */
export function layoutBands(nodes: LayoutItem[], links: [string, string][], maxCols: number): Layout {
  const bands: LayoutItem[][] = layerOrder.map(() => []);
  const bandOf = new Map<string, number>();
  for (const node of nodes) {
    const band = layerIndex(node);
    bands[band].push(node);
    bandOf.set(node.key, band);
  }
  for (const band of bands) band.sort(byKindName);

  const neighbours = new Map<string, string[]>();
  const link = (a: string, b: string) => {
    const list = neighbours.get(a);
    if (list) list.push(b);
    else neighbours.set(a, [b]);
  };
  for (const [a, b] of links) {
    const from = bandOf.get(a);
    const to = bandOf.get(b);
    if (from === undefined || to === undefined || from === to) continue;
    link(a, b);
    link(b, a);
  }

  const rowsOf = (count: number) => Math.max(1, Math.ceil(count / maxCols));
  const colsOf = (count: number) => Math.ceil(count / rowsOf(count));
  const width = Math.max(1, ...bands.map(band => colsOf(band.length)));
  const column = new Map<string, number>();
  const place = (band: LayoutItem[]) => {
    const rows = rowsOf(band.length);
    const offset = (width - colsOf(band.length)) / 2;
    band.forEach((node, index) => column.set(node.key, offset + Math.floor(index / rows)));
  };
  bands.forEach(place);

  const reorder = (band: number, towards: (other: number) => boolean) => {
    const list = bands[band];
    if (list.length < 2) return;
    const keyed = list.map((node, index) => {
      let sum = 0;
      let count = 0;
      for (const peer of neighbours.get(node.key) ?? []) {
        const peerBand = bandOf.get(peer);
        if (peerBand === undefined || !towards(peerBand)) continue;
        sum += column.get(peer) ?? 0;
        count += 1;
      }
      return { node, index, key: count ? sum / count : (column.get(node.key) ?? 0) };
    });
    keyed.sort((a, b) => a.key - b.key || a.index - b.index);
    bands[band] = keyed.map(item => item.node);
    place(bands[band]);
  };
  for (let sweep = 0; sweep < SWEEPS; sweep += 1) {
    for (let band = 1; band < bands.length; band += 1) reorder(band, other => other < band);
    for (let band = bands.length - 2; band >= 0; band -= 1) reorder(band, other => other > band);
  }

  const positions = new Map<string, Placed>();
  const labels: Layout['labels'] = [];
  let top = 0;
  bands.forEach((band, index) => {
    if (band.length === 0) return;
    const rows = rowsOf(band.length);
    labels.push({ layer: layerOrder[index], x: LABEL_X, y: top + 15 });
    band.forEach((node, position) => {
      positions.set(node.key, { x: (column.get(node.key) ?? 0) * COL_W, y: top + (position % rows) * (NODE_H + ROW_GAP) });
    });
    top += rows * NODE_H + (rows - 1) * ROW_GAP + LAYER_GAP;
  });
  return { positions, labels };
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

/**
 * Columns from the edges alone. Cycles are broken first: within a group of nodes that call each
 * other round, the edge that leads back towards the entry points (to a node fewer hops from them)
 * is laid out reversed. Then every node goes one column right of the furthest node calling it, so
 * entry points with no caller start the first column and each hop of a chain is the next. A node
 * that only things depend on and that depends on nothing (a database, a queue, a third-party API)
 * moves to the last column, so the stores line up on the right.
 */
export function columnsOf(keys: string[], links: FlowLink[]): { column: Map<string, number>; back: Set<string> } {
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
  const last = Math.max(0, ...column.values());
  for (const key of keys) {
    const incoming = into.get(key) ?? [];
    if (forward.get(key)?.length === 0 && incoming.length > 0 && incoming.every(link => link.kind === 'dep' && !back.has(link.id))) column.set(key, last);
  }
  return { column, back };
}

/** dagre takes the columns as they are; it is left to order each column and to route the edges. */
const keepRanks = ((graph: Graph) => {
  for (const key of graph.nodes()) {
    const label = graph.node(key);
    if (typeof label.rank !== 'number') label.rank = -2; // dagre's own root node, left of everything
  }
}) as unknown as GraphLabel['ranker'];

function layoutChain(keys: string[], links: FlowLink[]): Chain {
  const { column, back } = columnsOf(keys, links);
  const graph = new dagre.graphlib.Graph();
  graph.setGraph({ rankdir: 'LR', nodesep: NODE_GAP, edgesep: EDGE_GAP, ranksep: RANK_GAP, ranker: keepRanks });
  graph.setDefaultEdgeLabel(() => ({}));
  // dagre doubles every rank to make room for edge labels between them, so a column is two ranks.
  for (const key of keys) graph.setNode(key, { width: NODE_W, height: NODE_H, rank: 2 * (column.get(key) ?? 0) });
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
    const { x = 0, y = 0 } = graph.node(key);
    positions.set(key, { x: x - NODE_W / 2, y: y - NODE_H / 2 });
    width = Math.max(width, x + NODE_W / 2);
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
  return { width, height, positions, bends };
}

/**
 * The call flow: each connected group of calls and dependencies is laid out left to right along
 * the direction of the calls (see columnsOf), with dagre ordering each column against crossings
 * and threading long edges between the nodes they pass. Separate groups are packed in rows, the
 * biggest first; the nodes no edge reaches are set out in a grid below, grouped by layer, so they
 * do not push the chains apart. A pure function of its input, like layoutBands.
 */
export function layoutFlow(nodes: LayoutItem[], links: FlowLink[], maxCols: number): Layout {
  const sorted = [...nodes].sort(itemOrder);
  const order = new Map(sorted.map((node, index) => [node.key, index]));
  const at = (key: string) => order.get(key) ?? 0;
  const valid = links
    .filter(link => link.source !== link.target && order.has(link.source) && order.has(link.target))
    .sort((a, b) => at(a.source) - at(b.source) || at(a.target) - at(b.target) || compare(a.id, b.id));

  // Connected groups, each listing its nodes in the sorted order; a group is named by its first node.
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
  const chains = [...groups.values()]
    .sort((a, b) => b.keys.length - a.keys.length || at(a.keys[0]) - at(b.keys[0]))
    .map(group => layoutChain(group.keys, group.links));

  const positions = new Map<string, Placed>();
  const bends = new Map<string, Placed[]>();
  const rowWidth = Math.max(maxCols * COL_W, ...chains.map(chain => chain.width));
  let x = 0;
  let y = 0;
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
    const start = { x: back ? from.x : from.x + NODE_W, y: from.y + NODE_H / 2 };
    const end = { x: back ? to.x + NODE_W : to.x, y: to.y + NODE_H / 2 };
    routes.set(link.id, [start, ...(bends.get(link.id) ?? []), end]);
  }
  spreadPorts(valid, routes);

  // The rest, by layer, in rows as wide as the chains above (or the canvas, when there are none).
  const labels: Layout['labels'] = [];
  const loose = sorted.filter(node => !parent.has(node.key));
  const perRow = chains.length ? Math.max(4, Math.min(12, Math.floor((width + COL_W - NODE_W) / COL_W))) : maxCols;
  let top = chains.length ? y + rowHeight + LOOSE_GAP : 0;
  for (const layer of layerOrder) {
    const members = loose.filter(node => node.layer === layer);
    if (members.length === 0) continue;
    labels.push({ layer, x: 0, y: top });
    top += CAPTION_H;
    members.forEach((node, index) => positions.set(node.key, { x: (index % perRow) * COL_W, y: top + Math.floor(index / perRow) * (NODE_H + NODE_GAP) }));
    top += Math.ceil(members.length / perRow) * (NODE_H + NODE_GAP) - NODE_GAP + LOOSE_GAP / 2;
  }
  return { positions, labels, routes };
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

/** Which sides an edge leaves and enters by: bottom → top between rows, side to side within one. */
export function edgeHandles(from: Placed, to: Placed): { sourceHandle: string; targetHandle: string } {
  if (from.y + NODE_H <= to.y) return { sourceHandle: 'bottom-source', targetHandle: 'top-target' };
  if (to.y + NODE_H <= from.y) return { sourceHandle: 'top-source', targetHandle: 'bottom-target' };
  return from.x <= to.x ? { sourceHandle: 'right-source', targetHandle: 'left-target' } : { sourceHandle: 'left-source', targetHandle: 'right-target' };
}
