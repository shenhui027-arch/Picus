import dagre, { type Graph, type GraphLabel } from '@dagrejs/dagre';

/**
 * The layered layout kernel shared by the flow (链路) and architecture (架构) views
 * (docs/设计/拓扑三视图重设计.md §5.1, §5.2). dagre (@dagrejs/dagre, MIT, already a dependency)
 * orders nodes within ranks and reserves room for long edges; routing is our own orthogonal
 * paths with rounded corners. Pure: the same input gives the same output.
 */

export interface LayeredNode {
  key: string;
  w: number;
  h: number;
  rank: number; // flow: call depth; architecture: tier index
  group?: string; // swimlane / system box; nodes of one group stay together
}

export interface LayeredLink {
  from: string;
  to: string;
  weight?: number; // traffic, to keep busy links short and straight
}

export interface LayeredOptions {
  direction: 'LR' | 'TB';
  rankGap: number; // between ranks (columns in LR)
  nodeGap: number; // between nodes in a rank
  groupGap: number; // between groups
  groupPad: { top: number; right: number; bottom: number; left: number };
  /** Previous within-rank order per rank (stability §5.2): used as the initial order; new keys go next to their busiest neighbour. */
  memory?: Map<number, string[]>;
}

export interface LayeredResult {
  width: number;
  height: number;
  nodes: Map<string, { x: number; y: number; w: number; h: number }>;
  groups: Map<string, { x: number; y: number; w: number; h: number }>;
  routes: Map<string, { path: string; points: { x: number; y: number }[] }>; // key: `${from}>${to}`
  /** The within-rank order to remember for the next layout. */
  order: Map<number, string[]>;
}

interface Point {
  x: number;
  y: number;
}

const CORNER = 8;
const PORT_GAP = 6;

const compare = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);
const round = (v: number) => Math.round(v * 10) / 10;
const pt = (p: Point) => `${round(p.x)},${round(p.y)}`;

/** Keep dagre's rank assignment strictly equal to the caller's rank index. */
const keepRanks = ((graph: Graph) => {
  for (const key of graph.nodes()) {
    const label = graph.node(key);
    if (typeof label.rank !== 'number') label.rank = -2;
  }
}) as unknown as GraphLabel['ranker'];

/** Least-squares placement (pool adjacent violators) keeping at least `gap` between consecutive items. */
function placeRow(desired: number[], sizes: number[], gap: number): number[] {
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

function packIntervalTracks(spans: { id: number; minX: number; maxX: number }[]): Map<number, number> {
  const trackOf = new Map<number, number>();
  const trackEnds: number[] = [];
  const sorted = [...spans].sort((a, b) => a.minX - b.minX || a.maxX - b.maxX || a.id - b.id);
  for (const span of sorted) {
    let assigned = trackEnds.findIndex(end => end + 12 <= span.minX);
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
 * Orders nodes within each rank for a bucket (`nodes`, `links`).
 * If `memory` provides an order for a rank, all surviving keys retain their exact relative order
 * and newly introduced keys are placed next to their busiest neighbour.
 */
function orderBucket(
  bucketNodes: LayeredNode[],
  bucketLinks: { from: string; to: string; weight: number }[],
  rankToIdx: Map<number, number>,
  options: LayeredOptions,
): Map<number, string[]> {
  const byRank = new Map<number, LayeredNode[]>();
  const nodeMap = new Map<string, LayeredNode>();
  for (const node of bucketNodes) {
    nodeMap.set(node.key, node);
    const list = byRank.get(node.rank);
    if (list) list.push(node);
    else byRank.set(node.rank, [node]);
  }
  for (const list of byRank.values()) {
    list.sort((a, b) => compare(a.key, b.key));
  }

  // Initial order from dagre for ranks lacking memory.
  const dagreOrder = new Map<number, string[]>();
  const needsDagre = [...byRank.keys()].some(r => !(options.memory?.get(r)?.some(k => nodeMap.has(k))));
  if (needsDagre && bucketNodes.length > 0) {
    const graph = new dagre.graphlib.Graph();
    graph.setGraph({
      rankdir: options.direction,
      nodesep: options.nodeGap,
      ranksep: options.rankGap,
      edgesep: Math.max(8, Math.round(options.nodeGap / 2)),
      ranker: keepRanks,
    });
    graph.setDefaultEdgeLabel(() => ({}));
    for (const node of bucketNodes) {
      const idx = rankToIdx.get(node.rank) ?? 0;
      graph.setNode(node.key, { width: node.w, height: node.h, rank: 2 * idx });
    }
    for (const link of bucketLinks) {
      const nFrom = nodeMap.get(link.from);
      const nTo = nodeMap.get(link.to);
      if (!nFrom || !nTo) continue;
      const rFrom = rankToIdx.get(nFrom.rank) ?? 0;
      const rTo = rankToIdx.get(nTo.rank) ?? 0;
      if (rFrom === rTo) continue;
      const [u, v] = rFrom < rTo ? [link.from, link.to] : [link.to, link.from];
      if (!graph.hasEdge(u, v)) {
        graph.setEdge(u, v, { weight: Math.max(1, link.weight) });
      }
    }
    dagre.layout(graph);

    for (const [rank, list] of byRank) {
      const ordered = [...list].sort((a, b) => {
        const pa = graph.node(a.key);
        const pb = graph.node(b.key);
        const ma = options.direction === 'LR' ? (pa?.y ?? 0) : (pa?.x ?? 0);
        const mb = options.direction === 'LR' ? (pb?.y ?? 0) : (pb?.x ?? 0);
        return ma - mb || compare(a.key, b.key);
      });
      dagreOrder.set(rank, ordered.map(n => n.key));
    }
  }

  // Neighbour map for placing new nodes next to their busiest neighbour.
  const neighbours = new Map<string, Map<string, number>>();
  for (const link of bucketLinks) {
    if (!nodeMap.has(link.from) || !nodeMap.has(link.to)) continue;
    const m1 = neighbours.get(link.from) ?? new Map<string, number>();
    m1.set(link.to, (m1.get(link.to) ?? 0) + link.weight);
    neighbours.set(link.from, m1);
    const m2 = neighbours.get(link.to) ?? new Map<string, number>();
    m2.set(link.from, (m2.get(link.from) ?? 0) + link.weight);
    neighbours.set(link.to, m2);
  }

  const result = new Map<number, string[]>();
  const rankKeys = [...byRank.keys()].sort((a, b) => a - b);

  // First pass: keep remembered keys in exact relative order, or take dagre order.
  const pendingNew = new Map<number, string[]>();
  for (const rank of rankKeys) {
    const presentSet = new Set(byRank.get(rank)!.map(n => n.key));
    const mem = options.memory?.get(rank);
    if (mem && mem.some(k => presentSet.has(k))) {
      const kept = mem.filter(k => presentSet.has(k));
      const keptSet = new Set(kept);
      const added = [...presentSet].filter(k => !keptSet.has(k)).sort(compare);
      result.set(rank, kept);
      if (added.length > 0) pendingNew.set(rank, added);
    } else {
      result.set(rank, dagreOrder.get(rank) ?? [...presentSet].sort(compare));
    }
  }

  // Second pass: insert new nodes into remembered ranks next to their busiest neighbour without disturbing existing order.
  for (const rank of rankKeys) {
    const added = pendingNew.get(rank);
    if (!added || added.length === 0) continue;
    const list = result.get(rank)!;
    for (const key of added) {
      const peers = [...(neighbours.get(key)?.entries() ?? [])].sort((a, b) => b[1] - a[1] || compare(a[0], b[0]));
      let insertAt = list.length;
      for (const [peerKey] of peers) {
        const peerNode = nodeMap.get(peerKey);
        if (!peerNode) continue;
        if (peerNode.rank === rank) {
          const idx = list.indexOf(peerKey);
          if (idx >= 0) {
            insertAt = idx + 1;
            break;
          }
        } else {
          const peerList = result.get(peerNode.rank) ?? [];
          const idx = peerList.indexOf(peerKey);
          if (idx >= 0 && peerList.length > 0) {
            const frac = (idx + 0.5) / peerList.length;
            insertAt = Math.min(list.length, Math.max(0, Math.round(frac * list.length)));
            break;
          }
        }
      }
      list.splice(insertAt, 0, key);
    }
  }

  return result;
}

function buildCubicPath(points: Point[]): string {
  if (points.length < 2) return '';
  let d = `M${pt(points[0])}`;
  for (let i = 1; i < points.length; i += 1) {
    const a = points[i - 1];
    const b = points[i];
    if (Math.abs(a.y - b.y) < 0.5) {
      d += `L${pt(b)}`;
    } else {
      const midX = round((a.x + b.x) / 2);
      d += `C${midX},${round(a.y)} ${midX},${round(b.y)} ${pt(b)}`;
    }
  }
  return d;
}

function buildRoundedOrthogonalPath(rawPoints: Point[]): { path: string; points: Point[] } {
  const clean: Point[] = [];
  for (const p of rawPoints) {
    const rounded = { x: round(p.x), y: round(p.y) };
    const prev = clean[clean.length - 1];
    if (!prev || Math.abs(prev.x - rounded.x) > 0.2 || Math.abs(prev.y - rounded.y) > 0.2) {
      clean.push(rounded);
    }
  }
  const points: Point[] = [];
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

export function layoutLayered(nodes: LayeredNode[], links: LayeredLink[], options: LayeredOptions): LayeredResult {
  const placedNodes = new Map<string, { x: number; y: number; w: number; h: number }>();
  const placedGroups = new Map<string, { x: number; y: number; w: number; h: number }>();
  const routes = new Map<string, { path: string; points: Point[] }>();
  const order = new Map<number, string[]>();

  if (nodes.length === 0) {
    return { width: 0, height: 0, nodes: placedNodes, groups: placedGroups, routes, order };
  }

  // Canonicalize inputs so identical graphs always produce identical geometry.
  const sortedNodes = [...nodes].sort(
    (a, b) => a.rank - b.rank || compare(a.group ?? '\uffff', b.group ?? '\uffff') || compare(a.key, b.key),
  );
  const nodeByKey = new Map(sortedNodes.map(n => [n.key, n]));

  const mergedLinks = new Map<string, { from: string; to: string; weight: number }>();
  for (const link of links) {
    if (link.from === link.to || !nodeByKey.has(link.from) || !nodeByKey.has(link.to)) continue;
    const id = `${link.from}>${link.to}`;
    const existing = mergedLinks.get(id);
    const w = link.weight ?? 1;
    if (existing) existing.weight += w;
    else mergedLinks.set(id, { from: link.from, to: link.to, weight: w });
  }
  const canonicalLinks = [...mergedLinks.values()].sort(
    (a, b) => compare(a.from, b.from) || compare(a.to, b.to),
  );

  const uniqueRanks = [...new Set(sortedNodes.map(n => n.rank))].sort((a, b) => a - b);
  const rankToIdx = new Map(uniqueRanks.map((r, idx) => [r, idx]));
  const hasGroups = sortedNodes.some(n => n.group !== undefined);

  if (options.direction === 'LR') {
    const colW = uniqueRanks.map(() => 0);
    for (const node of sortedNodes) {
      const idx = rankToIdx.get(node.rank)!;
      colW[idx] = Math.max(colW[idx], node.w);
    }
    const colX: number[] = [];
    for (let i = 0; i < uniqueRanks.length; i += 1) {
      colX.push(i === 0 ? (hasGroups ? options.groupPad.left : 0) : colX[i - 1] + colW[i - 1] + options.rankGap);
    }

    const byGroup = new Map<string, LayeredNode[]>();
    const ungrouped: LayeredNode[] = [];
    for (const node of sortedNodes) {
      if (node.group !== undefined) {
        const list = byGroup.get(node.group);
        if (list) list.push(node);
        else byGroup.set(node.group, [node]);
      } else {
        ungrouped.push(node);
      }
    }

    const groupNames = [...byGroup.keys()].sort(compare);
    let cursorY = 0;
    let maxGroupRankIdx = -1;

    for (const groupName of groupNames) {
      const members = byGroup.get(groupName)!;
      const memberSet = new Set(members.map(n => n.key));
      const internalLinks = canonicalLinks.filter(l => memberSet.has(l.from) && memberSet.has(l.to));
      const bucketOrder = orderBucket(members, internalLinks, rankToIdx, options);

      const groupRanks = [...bucketOrder.keys()].sort((a, b) => a - b);
      const colHeights = groupRanks.map(r => {
        const list = bucketOrder.get(r)!;
        return list.reduce((sum, k) => sum + nodeByKey.get(k)!.h, 0) + Math.max(0, list.length - 1) * options.nodeGap;
      });
      const contentH = Math.max(0, ...colHeights);
      const groupH = options.groupPad.top + contentH + options.groupPad.bottom;

      let minIdx = Infinity;
      let maxIdx = -Infinity;
      for (let i = 0; i < groupRanks.length; i += 1) {
        const r = groupRanks[i];
        const idx = rankToIdx.get(r)!;
        minIdx = Math.min(minIdx, idx);
        maxIdx = Math.max(maxIdx, idx);
        maxGroupRankIdx = Math.max(maxGroupRankIdx, idx);

        const list = bucketOrder.get(r)!;
        const colH = colHeights[i];
        let y = cursorY + options.groupPad.top + Math.round((contentH - colH) / 2);
        for (const key of list) {
          const node = nodeByKey.get(key)!;
          placedNodes.set(key, { x: colX[idx], y, w: node.w, h: node.h });
          y += node.h + options.nodeGap;
        }
      }

      if (minIdx <= maxIdx) {
        const gx = colX[minIdx] - options.groupPad.left;
        const gw = colX[maxIdx] + colW[maxIdx] - colX[minIdx] + options.groupPad.left + options.groupPad.right;
        placedGroups.set(groupName, { x: gx, y: cursorY, w: gw, h: groupH });
      }
      cursorY += groupH + options.groupGap;
    }

    // Place ungrouped nodes: ranks strictly beyond all grouped columns align horizontally to their
    // callers across swimlanes; ranks overlapping groups sit cleanly below all groups.
    const sideNodes = hasGroups
      ? ungrouped.filter(n => rankToIdx.get(n.rank)! > maxGroupRankIdx)
      : [];
    const bottomNodes = hasGroups
      ? ungrouped.filter(n => rankToIdx.get(n.rank)! <= maxGroupRankIdx)
      : ungrouped;

    if (bottomNodes.length > 0) {
      const bottomSet = new Set(bottomNodes.map(n => n.key));
      const bottomLinks = canonicalLinks.filter(l => bottomSet.has(l.from) && bottomSet.has(l.to));
      const bucketOrder = orderBucket(bottomNodes, bottomLinks, rankToIdx, options);
      const ranks = [...bucketOrder.keys()].sort((a, b) => a - b);
      const colHeights = ranks.map(r => {
        const list = bucketOrder.get(r)!;
        return list.reduce((sum, k) => sum + nodeByKey.get(k)!.h, 0) + Math.max(0, list.length - 1) * options.nodeGap;
      });
      const contentH = Math.max(0, ...colHeights);
      const startTop = groupNames.length > 0 ? cursorY : 0;
      for (let i = 0; i < ranks.length; i += 1) {
        const r = ranks[i];
        const idx = rankToIdx.get(r)!;
        const list = bucketOrder.get(r)!;
        let y = startTop + Math.round((contentH - colHeights[i]) / 2);
        for (const key of list) {
          const node = nodeByKey.get(key)!;
          placedNodes.set(key, { x: colX[idx], y, w: node.w, h: node.h });
          y += node.h + options.nodeGap;
        }
      }
    }

    if (sideNodes.length > 0) {
      const sideByRank = new Map<number, LayeredNode[]>();
      for (const n of sideNodes) {
        const list = sideByRank.get(n.rank);
        if (list) list.push(n);
        else sideByRank.set(n.rank, [n]);
      }
      const peersOf = new Map<string, string[]>();
      for (const link of canonicalLinks) {
        peersOf.set(link.to, [...(peersOf.get(link.to) ?? []), link.from]);
        peersOf.set(link.from, [...(peersOf.get(link.from) ?? []), link.to]);
      }
      for (const r of [...sideByRank.keys()].sort((a, b) => a - b)) {
        const idx = rankToIdx.get(r)!;
        const list = sideByRank.get(r)!;
        const mem = options.memory?.get(r) ?? [];
        const memIndex = new Map(mem.map((k, i) => [k, i]));
        const wants = list.map(node => {
          const placedPeers = (peersOf.get(node.key) ?? []).map(k => placedNodes.get(k)).filter(Boolean);
          const avgY = placedPeers.length > 0
            ? placedPeers.reduce((sum, p) => sum + p!.y + p!.h / 2, 0) / placedPeers.length - node.h / 2
            : options.groupPad.top;
          return { node, want: Math.max(options.groupPad.top, avgY) };
        });
        wants.sort((a, b) => {
          const ma = memIndex.get(a.node.key);
          const mb = memIndex.get(b.node.key);
          if (ma !== undefined && mb !== undefined) return ma - mb;
          return a.want - b.want || compare(a.node.key, b.node.key);
        });
        const ys = placeRow(
          wants.map(w => w.want),
          wants.map(w => w.node.h),
          options.nodeGap,
        );
        wants.forEach((w, i) => {
          placedNodes.set(w.node.key, { x: colX[idx], y: Math.round(ys[i]), w: w.node.w, h: w.node.h });
        });
      }
    }

    // Record deterministic within-rank visual order.
    for (const r of uniqueRanks) {
      const keysInRank = sortedNodes
        .filter(n => n.rank === r)
        .map(n => n.key)
        .sort((a, b) => (placedNodes.get(a)!.y - placedNodes.get(b)!.y) || compare(a, b));
      order.set(r, keysInRank);
    }

    // Route edges left-to-right (or backward for cycle edges) with port spreading and obstacle detour.
    const nodesByRankIdx = new Map<number, { x: number; y: number; w: number; h: number }[]>();
    for (const node of sortedNodes) {
      const idx = rankToIdx.get(node.rank)!;
      const box = placedNodes.get(node.key)!;
      nodesByRankIdx.set(idx, [...(nodesByRankIdx.get(idx) ?? []), box]);
    }

    const rawRoutes = new Map<string, Point[]>();
    for (const link of canonicalLinks) {
      const from = placedNodes.get(link.from)!;
      const to = placedNodes.get(link.to)!;
      const back = from.x > to.x;
      const start: Point = { x: back ? from.x : from.x + from.w, y: from.y + from.h / 2 };
      const end: Point = { x: back ? to.x + to.w : to.x, y: to.y + to.h / 2 };
      const rFrom = rankToIdx.get(nodeByKey.get(link.from)!.rank)!;
      const rTo = rankToIdx.get(nodeByKey.get(link.to)!.rank)!;
      const waypoints: Point[] = [];
      if (!back && rTo - rFrom > 1) {
        for (let rIdx = rFrom + 1; rIdx < rTo; rIdx += 1) {
          const midX = colX[rIdx] + colW[rIdx] / 2;
          const ratio = (midX - start.x) / Math.max(1, end.x - start.x);
          const yAtCol = start.y + (end.y - start.y) * ratio;
          const colBoxes = [...(nodesByRankIdx.get(rIdx) ?? [])].sort((a, b) => a.y - b.y);
          const blockers = colBoxes.filter(b => yAtCol >= b.y - 8 && yAtCol <= b.y + b.h + 8);
          if (blockers.length > 0) {
            const aboveY = Math.min(...blockers.map(b => b.y)) - 12;
            const belowY = Math.max(...blockers.map(b => b.y + b.h)) + 12;
            const clearAbove = aboveY >= 4 && !colBoxes.some(b => aboveY >= b.y - 4 && aboveY <= b.y + b.h + 4);
            const clearBelow = !colBoxes.some(b => belowY >= b.y - 4 && belowY <= b.y + b.h + 4);
            const chosenY = clearAbove && clearBelow
              ? (Math.abs(aboveY - yAtCol) <= Math.abs(belowY - yAtCol) ? aboveY : belowY)
              : clearBelow ? belowY : clearAbove ? aboveY : Math.max(...colBoxes.map(b => b.y + b.h)) + 12;
            waypoints.push({ x: colX[rIdx] - 10, y: chosenY }, { x: colX[rIdx] + colW[rIdx] + 10, y: chosenY });
          }
        }
      }
      rawRoutes.set(`${link.from}>${link.to}`, [start, ...waypoints, end]);
    }

    // Spread multiple edge ports along the same vertical side of a node.
    const sideBuckets = new Map<string, { point: Point; toward: number; id: string; box: { y: number; h: number } }[]>();
    for (const link of canonicalLinks) {
      const id = `${link.from}>${link.to}`;
      const pts = rawRoutes.get(id)!;
      const fromBox = placedNodes.get(link.from)!;
      const toBox = placedNodes.get(link.to)!;
      const sKey = `${link.from}|${pts[0].x}`;
      sideBuckets.set(sKey, [...(sideBuckets.get(sKey) ?? []), { point: pts[0], toward: pts[1].y, id, box: fromBox }]);
      const eKey = `${link.to}|${pts[pts.length - 1].x}`;
      sideBuckets.set(eKey, [...(sideBuckets.get(eKey) ?? []), { point: pts[pts.length - 1], toward: pts[pts.length - 2].y, id, box: toBox }]);
    }
    for (const list of sideBuckets.values()) {
      if (list.length < 2) continue;
      list.sort((a, b) => a.toward - b.toward || compare(a.id, b.id));
      const box = list[0].box;
      const gap = Math.min(PORT_GAP, Math.max(2, (box.h - 14) / (list.length - 1)));
      const center = box.y + box.h / 2;
      list.forEach((item, i) => {
        item.point.y = round(center + (i - (list.length - 1) / 2) * gap);
      });
    }

    for (const [id, pts] of rawRoutes) {
      routes.set(id, { path: buildCubicPath(pts), points: pts });
    }
  } else {
    // Top-to-bottom layout (architecture view).
    const bucketOrder = orderBucket(sortedNodes, canonicalLinks, rankToIdx, options);

    interface RankSlot {
      items: { kind: 'single'; node: LayeredNode } | { kind: 'group'; name: string; members: LayeredNode[]; w: number; h: number };
      x: number;
      w: number;
      h: number;
    }

    const rankSlots: { slots: RankSlot[]; ungroupedW: number; maxH: number }[] = [];
    const groupColumns = new Map<string, { x: number; w: number }>();
    for (const rank of uniqueRanks) {
      const keys = bucketOrder.get(rank) ?? [];
      // Keep members of the same group contiguous in their earliest order of appearance.
      const seenGroups = new Set<string>();
      const slots: RankSlot[] = [];
      for (const key of keys) {
        const node = nodeByKey.get(key)!;
        if (!node.group) {
          slots.push({ items: { kind: 'single', node }, x: 0, w: node.w, h: node.h });
          continue;
        }
        if (seenGroups.has(node.group)) continue;
        seenGroups.add(node.group);
        const members = keys.map(k => nodeByKey.get(k)!).filter(n => n.group === node.group);
        const innerW = members.reduce((sum, m) => sum + m.w, 0) + Math.max(0, members.length - 1) * options.nodeGap;
        const innerH = Math.max(...members.map(m => m.h));
        const gw = options.groupPad.left + innerW + options.groupPad.right;
        const gh = options.groupPad.top + innerH + options.groupPad.bottom;
        slots.push({ items: { kind: 'group', name: node.group, members, w: gw, h: gh }, x: 0, w: gw, h: gh });
        const column = groupColumns.get(node.group);
        if (column) column.w = Math.max(column.w, gw);
        else groupColumns.set(node.group, { x: 0, w: gw });
      }

      let ungroupedW = 0;
      let maxH = 0;
      for (const slot of slots) {
        maxH = Math.max(maxH, slot.h);
        if (slot.items.kind === 'single') {
          slot.x = ungroupedW;
          ungroupedW += slot.w + options.nodeGap;
        }
      }
      rankSlots.push({ slots, ungroupedW: Math.max(0, ungroupedW - options.nodeGap), maxH });
    }

    // Keep each group in one column across ranks so the combined group bounds stay disjoint.
    let ungroupedX = 0;
    for (const column of groupColumns.values()) {
      column.x = ungroupedX;
      ungroupedX += column.w + options.groupGap;
    }
    const maxUngroupedW = Math.max(0, ...rankSlots.map(r => r.ungroupedW));
    let curY = 0;
    const rankY: number[] = [];
    const rankH: number[] = [];

    for (let rIdx = 0; rIdx < rankSlots.length; rIdx += 1) {
      const row = rankSlots[rIdx];
      const offsetX = ungroupedX + Math.round((maxUngroupedW - row.ungroupedW) / 2);
      rankY.push(curY);
      rankH.push(row.maxH);

      for (const slot of row.slots) {
        if (slot.items.kind === 'single') {
          const node = slot.items.node;
          const sy = curY + Math.round((row.maxH - node.h) / 2);
          placedNodes.set(node.key, { x: offsetX + slot.x, y: sy, w: node.w, h: node.h });
        } else {
          const grp = slot.items;
          const column = groupColumns.get(grp.name)!;
          const sx = column.x + Math.round((column.w - grp.w) / 2);
          const gy = curY + Math.round((row.maxH - grp.h) / 2);
          const prevGroup = placedGroups.get(grp.name);
          if (prevGroup) {
            const minX = Math.min(prevGroup.x, sx);
            const minY = Math.min(prevGroup.y, gy);
            const maxX = Math.max(prevGroup.x + prevGroup.w, sx + grp.w);
            const maxY = Math.max(prevGroup.y + prevGroup.h, gy + grp.h);
            placedGroups.set(grp.name, { x: minX, y: minY, w: maxX - minX, h: maxY - minY });
          } else {
            placedGroups.set(grp.name, { x: sx, y: gy, w: grp.w, h: grp.h });
          }
          let mx = sx + options.groupPad.left;
          const innerH = grp.h - options.groupPad.top - options.groupPad.bottom;
          for (const member of grp.members) {
            const my = gy + options.groupPad.top + Math.round((innerH - member.h) / 2);
            placedNodes.set(member.key, { x: mx, y: my, w: member.w, h: member.h });
            mx += member.w + options.nodeGap;
          }
        }
      }
      curY += row.maxH + (rIdx + 1 < rankSlots.length ? options.rankGap : 0);
    }

    for (const r of uniqueRanks) {
      const keysInRank = sortedNodes
        .filter(n => n.rank === r)
        .map(n => n.key)
        .sort((a, b) => (placedNodes.get(a)!.x - placedNodes.get(b)!.x) || compare(a, b));
      order.set(r, keysInRank);
    }

    // Orthogonal routing with corridor track packing in inter-rank gaps.
    const gapSpans = new Map<number, { id: number; minX: number; maxX: number }[]>();
    const linkList = canonicalLinks.map((link, idx) => {
      const from = placedNodes.get(link.from)!;
      const to = placedNodes.get(link.to)!;
      const rFrom = rankToIdx.get(nodeByKey.get(link.from)!.rank)!;
      const rTo = rankToIdx.get(nodeByKey.get(link.to)!.rank)!;
      const gapIdx = Math.min(Math.max(0, Math.min(rFrom, rTo)), Math.max(0, uniqueRanks.length - 2));
      const fx = from.x + from.w / 2;
      const tx = to.x + to.w / 2;
      if (Math.abs(fx - tx) > 1 || rFrom === rTo) {
        const list = gapSpans.get(gapIdx) ?? [];
        list.push({ id: idx, minX: Math.min(fx, tx), maxX: Math.max(fx, tx) });
        gapSpans.set(gapIdx, list);
      }
      return { link, idx, from, to, rFrom, rTo, gapIdx };
    });

    const trackCounts = new Map<number, number>();
    const trackOf = new Map<number, number>();
    for (const [gapIdx, spans] of gapSpans) {
      const packed = packIntervalTracks(spans);
      let maxT = -1;
      for (const [id, tr] of packed) {
        trackOf.set(id, tr);
        if (tr > maxT) maxT = tr;
      }
      trackCounts.set(gapIdx, maxT + 1);
    }

    const sideBuckets = new Map<string, { point: Point; toward: number; id: string; box: { x: number; w: number } }[]>();
    const rawPts = new Map<string, Point[]>();

    for (const item of linkList) {
      const { link, idx, from, to, rFrom, rTo, gapIdx } = item;
      const id = `${link.from}>${link.to}`;
      const down = rTo >= rFrom;
      const start: Point = { x: from.x + from.w / 2, y: down ? from.y + from.h : from.y };
      const end: Point = { x: to.x + to.w / 2, y: down ? to.y : to.y + to.h };
      const tracks = trackCounts.get(gapIdx) ?? 1;
      const tr = trackOf.get(idx) ?? 0;

      let pts: Point[];
      if (rFrom === rTo) {
        const laneY = from.y + from.h + 14 + tr * 10;
        pts = [
          { x: start.x, y: from.y + from.h },
          { x: start.x, y: laneY },
          { x: end.x, y: laneY },
          { x: end.x, y: to.y + to.h },
        ];
      } else if (Math.abs(start.x - end.x) < 1 && Math.abs(rTo - rFrom) === 1) {
        pts = [start, end];
      } else {
        const gapTop = rankY[gapIdx] + rankH[gapIdx];
        const gapBottom = gapIdx + 1 < rankY.length ? rankY[gapIdx + 1] : gapTop + options.rankGap;
        const laneY = gapTop + ((tr + 1) / (tracks + 1)) * (gapBottom - gapTop);
        pts = [start, { x: start.x, y: laneY }, { x: end.x, y: laneY }, end];
      }
      rawPts.set(id, pts);

      const sKey = `${link.from}|${pts[0].y}`;
      sideBuckets.set(sKey, [...(sideBuckets.get(sKey) ?? []), { point: pts[0], toward: pts[1].x, id, box: from }]);
      const eKey = `${link.to}|${pts[pts.length - 1].y}`;
      sideBuckets.set(eKey, [...(sideBuckets.get(eKey) ?? []), { point: pts[pts.length - 1], toward: pts[pts.length - 2].x, id, box: to }]);
    }

    for (const list of sideBuckets.values()) {
      if (list.length < 2) continue;
      list.sort((a, b) => a.toward - b.toward || compare(a.id, b.id));
      const box = list[0].box;
      const gap = Math.min(PORT_GAP, Math.max(2, (box.w - 16) / (list.length - 1)));
      const center = box.x + box.w / 2;
      list.forEach((item, i) => {
        const nextX = round(center + (i - (list.length - 1) / 2) * gap);
        const pts = rawPts.get(item.id)!;
        if (item.point === pts[0] && pts.length > 2 && Math.abs(pts[1].x - pts[0].x) < 0.2) pts[1].x = nextX;
        if (item.point === pts[pts.length - 1] && pts.length > 2 && Math.abs(pts[pts.length - 2].x - pts[pts.length - 1].x) < 0.2) {
          pts[pts.length - 2].x = nextX;
        }
        item.point.x = nextX;
      });
    }

    for (const [id, pts] of rawPts) {
      routes.set(id, buildRoundedOrthogonalPath(pts));
    }
  }

  let width = 0;
  let height = 0;
  for (const box of placedNodes.values()) {
    width = Math.max(width, box.x + box.w);
    height = Math.max(height, box.y + box.h);
  }
  for (const box of placedGroups.values()) {
    width = Math.max(width, box.x + box.w);
    height = Math.max(height, box.y + box.h);
  }

  return { width, height, nodes: placedNodes, groups: placedGroups, routes, order };
}
