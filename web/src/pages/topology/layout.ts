import type { Layer, Relation } from './api';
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

export interface Layout {
  positions: Map<string, Placed>;
  /** The non-empty layers and the top of each, for the layer names. */
  layers: { layer: Layer; y: number }[];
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

/**
 * Lays the graph out in five fixed bands, top to bottom (application → network). A band with more
 * nodes than `maxCols` wraps into several rows, filled column by column so that left-to-right order
 * survives the wrap. The order inside a band comes from the barycenter heuristic: each node moves
 * towards the average position of its neighbours in the other bands, a few sweeps down and up,
 * which removes most crossings. Everything is a pure function of the input, so the same graph is
 * always drawn the same way and an auto-refresh does not move anything.
 */
export function layoutGraph(nodes: LayoutItem[], links: [string, string][], maxCols: number): Layout {
  const bands: LayoutItem[][] = layerOrder.map(() => []);
  const bandOf = new Map<string, number>();
  for (const node of nodes) {
    const band = layerIndex(node);
    bands[band].push(node);
    bandOf.set(node.key, band);
  }
  for (const band of bands) band.sort((a, b) => a.kind === b.kind ? compare(a.name, b.name) || compare(a.key, b.key) : compare(a.kind, b.kind));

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
  const layers: Layout['layers'] = [];
  let top = 0;
  bands.forEach((band, index) => {
    if (band.length === 0) return;
    const rows = rowsOf(band.length);
    layers.push({ layer: layerOrder[index], y: top });
    band.forEach((node, position) => {
      positions.set(node.key, { x: (column.get(node.key) ?? 0) * COL_W, y: top + (position % rows) * (NODE_H + ROW_GAP) });
    });
    top += rows * NODE_H + (rows - 1) * ROW_GAP + LAYER_GAP;
  });
  return { positions, layers };
}

/** Which sides an edge leaves and enters by: bottom → top between rows, side to side within one. */
export function edgeHandles(from: Placed, to: Placed): { sourceHandle: string; targetHandle: string } {
  if (from.y + NODE_H <= to.y) return { sourceHandle: 'bottom-source', targetHandle: 'top-target' };
  if (to.y + NODE_H <= from.y) return { sourceHandle: 'top-source', targetHandle: 'bottom-target' };
  return from.x <= to.x ? { sourceHandle: 'right-source', targetHandle: 'left-target' } : { sourceHandle: 'left-source', targetHandle: 'right-target' };
}

/** The line style family of a relation: calls and dependencies, deployment, network links. */
export function edgeFamily(relation: Relation): 'flow' | 'deploy' | 'link' {
  if (relation === 'runs_on' || relation === 'belongs_to') return 'deploy';
  if (relation === 'connects') return 'link';
  return 'flow';
}
