import { GAP_X, GAP_Y, NODE_W, TRIGGER, type WfEdge, type WfNode } from './model';

const MARGIN_X = 40;
const MARGIN_Y = 40;
const COL_GAP = Math.max(GAP_X, NODE_W + 84);
const ROW_GAP = Math.max(GAP_Y, 132);
const SNAP = 10;

const snap = (value: number) => Math.round(value / SNAP) * SNAP;

/**
 * Clean left-to-right layered DAG auto-layout.
 * Places the trigger at layer 0, computes longest-path layers for every reachable step,
 * keeps condition `true` branches above `false` branches, and centers each column vertically
 * so cards never overlap.
 */
export function autoLayoutGraph(nodes: WfNode[], edges: WfEdge[]): WfNode[] {
  if (nodes.length === 0) return nodes;

  const known = new Set(nodes.map(node => node.id));
  const layer = new Map<string, number>();
  const parents = new Map<string, string[]>();
  const branchRank = new Map<string, number>();

  for (const node of nodes) {
    layer.set(node.id, node.id === TRIGGER ? 0 : -1);
    parents.set(node.id, []);
  }

  for (const edge of edges) {
    if (!known.has(edge.source) || !known.has(edge.target) || edge.target === TRIGGER) continue;
    parents.get(edge.target)!.push(edge.source);
    if (edge.data?.branch === 'true') {
      branchRank.set(edge.target, -1);
    } else if (edge.data?.branch === 'false' && !branchRank.has(edge.target)) {
      branchRank.set(edge.target, 1);
    }
  }

  // Bounded longest-path relaxation so even an accidental cycle terminates cleanly.
  for (let iter = 0; iter < nodes.length + 1; iter += 1) {
    let changed = false;
    for (const edge of edges) {
      if (!known.has(edge.source) || !known.has(edge.target) || edge.target === TRIGGER) continue;
      const fromLayer = layer.get(edge.source) ?? -1;
      const toLayer = layer.get(edge.target) ?? -1;
      if (fromLayer >= 0 && fromLayer + 1 > toLayer) {
        layer.set(edge.target, fromLayer + 1);
        changed = true;
      }
    }
    if (!changed) break;
  }

  let maxLayer = 0;
  for (const l of layer.values()) if (l > maxLayer) maxLayer = l;

  // Disconnected nodes go in a tidy column to the right of the reachable graph.
  for (const node of nodes) {
    if ((layer.get(node.id) ?? -1) < 0) {
      layer.set(node.id, maxLayer + 1);
    }
  }

  const columns = new Map<number, WfNode[]>();
  for (const node of nodes) {
    const col = layer.get(node.id) ?? 0;
    const list = columns.get(col);
    if (list) list.push(node);
    else columns.set(col, [node]);
  }

  const sortedCols = [...columns.keys()].sort((a, b) => a - b);
  const orderIndex = new Map<string, number>(nodes.map((node, idx) => [node.id, idx]));
  const yEstimate = new Map<string, number>();

  // Sweep left-to-right to minimize edge crossings using parent barycenter + condition branch order.
  let maxRows = 1;
  for (const col of sortedCols) {
    const colNodes = columns.get(col)!;
    if (colNodes.length > maxRows) maxRows = colNodes.length;
    colNodes.sort((a, b) => {
      const ra = branchRank.get(a.id) ?? 0;
      const rb = branchRank.get(b.id) ?? 0;
      if (ra !== rb) return ra - rb;

      const avg = (id: string) => {
        const ps = (parents.get(id) ?? []).filter(p => yEstimate.has(p));
        if (ps.length === 0) return Number.POSITIVE_INFINITY;
        return ps.reduce((sum, p) => sum + yEstimate.get(p)!, 0) / ps.length;
      };
      const ya = avg(a.id);
      const yb = avg(b.id);
      if (ya !== yb && Number.isFinite(ya) && Number.isFinite(yb)) return ya - yb;

      return (orderIndex.get(a.id) ?? 0) - (orderIndex.get(b.id) ?? 0);
    });
    colNodes.forEach((node, idx) => yEstimate.set(node.id, idx));
  }

  const totalHeight = Math.max(0, maxRows - 1) * ROW_GAP;
  const centerY = MARGIN_Y + totalHeight / 2;
  const placed = new Map<string, { x: number; y: number }>();

  for (const col of sortedCols) {
    const colNodes = columns.get(col)!;
    const x = snap(MARGIN_X + col * COL_GAP);
    const colHeight = Math.max(0, colNodes.length - 1) * ROW_GAP;
    const startY = centerY - colHeight / 2;
    colNodes.forEach((node, rowIdx) => {
      placed.set(node.id, { x, y: snap(startY + rowIdx * ROW_GAP) });
    });
  }

  return nodes.map(node => {
    const position = placed.get(node.id);
    if (!position) return node;
    if (node.type === 'trigger') {
      return { ...node, position, data: { trigger: { ...node.data.trigger, position } } };
    }
    return { ...node, position, data: { step: { ...node.data.step, position } } };
  });
}
