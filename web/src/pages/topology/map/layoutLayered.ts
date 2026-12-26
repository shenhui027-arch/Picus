import dagre, { type Graph, type GraphLabel } from '@dagrejs/dagre';
import {
  buildInterGroupWaypoints,
  buildRoundedOrthogonalPath,
  packCorridorTracks,
  planInterGroupLink,
  shiftLayoutNonNegative,
  type InterGroupCandidate,
  type InterGroupPlan,
} from './interGroupRouting';
import { placeRow } from './placeRow';
import { pickSkipChannelX, type UsedSkipChannel } from './skipChannels';

/**
 * The layered layout kernel shared by the flow (链路) and architecture (架构) views
 * (docs/设计/拓扑三视图重设计.md §5.1, §5.2). dagre (@dagrejs/dagre, MIT, already a dependency)
 * orders nodes within ranks and reserves room for long edges; routing is our own orthogonal
 * paths with rounded corners. Pure: the same input gives the same output.
 */

export const LONG_SPAN_MIN_COLS = 4;

export interface StubGeometry {
  points: { x: number; y: number }[];
  labelAnchor: { x: number; y: number };
  colSpan: number;
  slot: number;
  slotCount: number;
}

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
  collapsible?: boolean; // long-span async/connection links may fold into right-side stubs
}

export interface LayeredOptions {
  direction: 'LR' | 'TB';
  rankGap: number; // between ranks (columns in LR)
  /** Vertical clearance for edge captions before horizontal tracks start (TB). */
  captionSpace?: number;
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
  stubs: Map<string, StubGeometry>; // key: `${from}>${to}` for long-span LR edges
  /** The within-rank order to remember for the next layout. */
  order: Map<number, string[]>;
}

interface Point {
  x: number;
  y: number;
}

const PORT_GAP = 6;
const CORRIDOR_STEP = 10;
const CORRIDOR_MARGIN = 14;
const CORRIDOR_EDGE_PAD = 6;
const TOP_CORRIDOR_EDGE_PAD = 10;
const CARD_CLEARANCE = 12;
const STUB_LEN = 16;
const STUB_LABEL_GAP = 4;
const STUB_PILL_MAX_W = 84;
const STUB_FOOTPRINT_W = STUB_LEN + STUB_LABEL_GAP + STUB_PILL_MAX_W;
const STUB_SLOT_STEP = 18;

const compare = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);
const round = (v: number) => Math.round(v * 10) / 10;

/** Keep dagre's rank assignment strictly equal to the caller's rank index. */
const keepRanks = ((graph: Graph) => {
  for (const key of graph.nodes()) {
    const label = graph.node(key);
    if (typeof label.rank !== 'number') label.rank = -2;
  }
}) as unknown as GraphLabel['ranker'];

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
  // A rank with a single node already has its only possible order.
  const needsDagre = [...byRank].some(([rank, nodes]) =>
    nodes.length > 1 && !options.memory?.get(rank)?.some(key => nodeMap.get(key)?.rank === rank),
  );
  // Without cross-rank edges Dagre has no crossings to minimise. Keep stable key order.
  if (needsDagre && bucketLinks.some(link => nodeMap.get(link.from)?.rank !== nodeMap.get(link.to)?.rank)) {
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

  if (!pendingNew.size) return result;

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

export function layoutLayered(nodes: LayeredNode[], links: LayeredLink[], options: LayeredOptions): LayeredResult {
  const placedNodes = new Map<string, { x: number; y: number; w: number; h: number }>();
  const placedGroups = new Map<string, { x: number; y: number; w: number; h: number }>();
  const routes = new Map<string, { path: string; points: Point[] }>();
  const stubs = new Map<string, StubGeometry>();
  const order = new Map<number, string[]>();

  if (nodes.length === 0) {
    return { width: 0, height: 0, nodes: placedNodes, groups: placedGroups, routes, stubs, order };
  }

  // Canonicalize inputs so identical graphs always produce identical geometry.
  const sortedNodes = [...nodes].sort(
    (a, b) => a.rank - b.rank || compare(a.group ?? '\uffff', b.group ?? '\uffff') || compare(a.key, b.key),
  );
  const nodeByKey = new Map(sortedNodes.map(n => [n.key, n]));

  const mergedLinks = new Map<string, { from: string; to: string; weight: number; collapsible: boolean }>();
  for (const link of links) {
    if (link.from === link.to || !nodeByKey.has(link.from) || !nodeByKey.has(link.to)) continue;
    const id = `${link.from}>${link.to}`;
    const existing = mergedLinks.get(id);
    const w = link.weight ?? 1;
    const col = Boolean(link.collapsible);
    if (existing) {
      existing.weight += w;
      existing.collapsible = existing.collapsible && col;
    } else {
      mergedLinks.set(id, { from: link.from, to: link.to, weight: w, collapsible: col });
    }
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

    const longSpanLinks = new Map<string, { id: string; from: string; to: string; colSpan: number }>();
    const stubSources = new Set<string>();
    const stubMaxRightInCol = uniqueRanks.map(() => 0);
    for (const link of canonicalLinks) {
      if (!link.collapsible) continue;
      const fromNode = nodeByKey.get(link.from)!;
      const toNode = nodeByKey.get(link.to)!;
      const rFrom = rankToIdx.get(fromNode.rank)!;
      const rTo = rankToIdx.get(toNode.rank)!;
      const colSpan = Math.abs(rTo - rFrom);
      if (colSpan < LONG_SPAN_MIN_COLS) continue;
      const id = `${link.from}>${link.to}`;
      longSpanLinks.set(id, { id, from: link.from, to: link.to, colSpan });
      stubSources.add(link.from);
      stubMaxRightInCol[rFrom] = Math.max(stubMaxRightInCol[rFrom], fromNode.w + STUB_FOOTPRINT_W);
    }

    const colX: number[] = [];
    for (let i = 0; i < uniqueRanks.length; i += 1) {
      if (i === 0) {
        colX.push(hasGroups ? options.groupPad.left : 0);
      } else {
        const prevStep = Math.max(
          colW[i - 1] + options.rankGap,
          stubMaxRightInCol[i - 1] > 0 ? stubMaxRightInCol[i - 1] + 10 : 0,
        );
        colX.push(colX[i - 1] + prevStep);
      }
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
    const groupIndexByName = new Map(groupNames.map((g, i) => [g, i]));

    // Pass 1: compute local vertical positions within each swimlane / ungrouped region.
    interface GroupDraft {
      groupName: string;
      groupRanks: number[];
      bucketOrder: Map<number, string[]>;
      colHeights: number[];
      contentH: number;
      minIdx: number;
      maxIdx: number;
      localBoxes: Map<string, { x: number; y: number; w: number; h: number }>;
      localByRankIdx: Map<number, { y: number; h: number }[]>;
    }
    const groupDrafts: GroupDraft[] = [];
    const regionOfNode = new Map<string, string>();
    const regionContentH = new Map<string, number>();
    const regionLocalBoxes = new Map<string, { x: number; y: number; w: number; h: number }>();
    const regionLocalByRankIdx = new Map<string, Map<number, { y: number; h: number }[]>>();

    // Partition once, preserving the canonical order within each lane.
    const linksByGroup = new Map<string, typeof canonicalLinks>();
    for (const link of canonicalLinks) {
      const group = nodeByKey.get(link.from)!.group;
      if (group === undefined || group !== nodeByKey.get(link.to)!.group) continue;
      const list = linksByGroup.get(group);
      if (list) list.push(link);
      else linksByGroup.set(group, [link]);
    }
    let maxGroupRankIdx = -1;
    for (const groupName of groupNames) {
      const members = byGroup.get(groupName)!;
      const bucketOrder = orderBucket(members, linksByGroup.get(groupName) ?? [], rankToIdx, options);

      const groupRanks = [...bucketOrder.keys()].sort((a, b) => a - b);
      const colHeights = groupRanks.map(r => {
        const list = bucketOrder.get(r)!;
        return list.reduce((sum, k) => sum + nodeByKey.get(k)!.h, 0) + Math.max(0, list.length - 1) * options.nodeGap;
      });
      const contentH = Math.max(0, ...colHeights);

      let minIdx = Infinity;
      let maxIdx = -Infinity;
      const localBoxes = new Map<string, { x: number; y: number; w: number; h: number }>();
      const localByRankIdx = new Map<number, { y: number; h: number }[]>();
      for (let i = 0; i < groupRanks.length; i += 1) {
        const r = groupRanks[i];
        const idx = rankToIdx.get(r)!;
        minIdx = Math.min(minIdx, idx);
        maxIdx = Math.max(maxIdx, idx);
        maxGroupRankIdx = Math.max(maxGroupRankIdx, idx);

        const list = bucketOrder.get(r)!;
        const colH = colHeights[i];
        let localY = Math.round((contentH - colH) / 2);
        const colList: { y: number; h: number }[] = [];
        for (const key of list) {
          const node = nodeByKey.get(key)!;
          const box = { x: colX[idx], y: localY, w: node.w, h: node.h };
          localBoxes.set(key, box);
          regionLocalBoxes.set(key, box);
          regionOfNode.set(key, groupName);
          colList.push({ y: localY, h: node.h });
          localY += node.h + options.nodeGap;
        }
        localByRankIdx.set(idx, colList);
      }

      regionContentH.set(groupName, contentH);
      regionLocalByRankIdx.set(groupName, localByRankIdx);
      groupDrafts.push({
        groupName,
        groupRanks,
        bucketOrder,
        colHeights,
        contentH,
        minIdx,
        maxIdx,
        localBoxes,
        localByRankIdx,
      });
    }

    const sideNodes = hasGroups
      ? ungrouped.filter(n => rankToIdx.get(n.rank)! > maxGroupRankIdx)
      : [];
    const bottomNodes = hasGroups
      ? ungrouped.filter(n => rankToIdx.get(n.rank)! <= maxGroupRankIdx)
      : ungrouped;
    const sideNodeSet = new Set(sideNodes.map(n => n.key));

    let bottomDraft: {
      ranks: number[];
      bucketOrder: Map<number, string[]>;
      colHeights: number[];
      contentH: number;
    } | null = null;

    if (bottomNodes.length > 0) {
      const bottomRegion = '__ungrouped__';
      const bottomSet = new Set(bottomNodes.map(n => n.key));
      const bottomLinks = canonicalLinks.filter(l => bottomSet.has(l.from) && bottomSet.has(l.to));
      const bucketOrder = orderBucket(bottomNodes, bottomLinks, rankToIdx, options);
      const ranks = [...bucketOrder.keys()].sort((a, b) => a - b);
      const colHeights = ranks.map(r => {
        const list = bucketOrder.get(r)!;
        return list.reduce((sum, k) => sum + nodeByKey.get(k)!.h, 0) + Math.max(0, list.length - 1) * options.nodeGap;
      });
      const contentH = Math.max(0, ...colHeights);
      const localByRankIdx = new Map<number, { y: number; h: number }[]>();
      for (let i = 0; i < ranks.length; i += 1) {
        const r = ranks[i];
        const idx = rankToIdx.get(r)!;
        const list = bucketOrder.get(r)!;
        let localY = Math.round((contentH - colHeights[i]) / 2);
        const colList: { y: number; h: number }[] = [];
        for (const key of list) {
          const node = nodeByKey.get(key)!;
          regionLocalBoxes.set(key, { x: colX[idx], y: localY, w: node.w, h: node.h });
          regionOfNode.set(key, bottomRegion);
          colList.push({ y: localY, h: node.h });
          localY += node.h + options.nodeGap;
        }
        localByRankIdx.set(idx, colList);
      }
      regionContentH.set(bottomRegion, contentH);
      regionLocalByRankIdx.set(bottomRegion, localByRankIdx);
      bottomDraft = { ranks, bucketOrder, colHeights, contentH };
    }

    // Classify every canonical link into adj / directA / directB / corridor / interGroup, and assign corridor tracks.
    type LinkClass =
      | { kind: 'adj'; link: { from: string; to: string; weight: number }; rFrom: number; rTo: number }
      | { kind: 'directA'; link: { from: string; to: string; weight: number }; rFrom: number; rTo: number }
      | { kind: 'directB'; link: { from: string; to: string; weight: number }; rFrom: number; rTo: number }
      | {
          kind: 'corridor';
          link: { from: string; to: string; weight: number };
          rFrom: number;
          rTo: number;
          region: string;
          side: 'top' | 'bottom';
          bundleKey: string;
        }
      | ({ kind: 'interGroup' } & InterGroupPlan);

    const isHorizontalClearInRegion = (region: string, rStart: number, rEnd: number, y: number): boolean => {
      const byIdx = regionLocalByRankIdx.get(region);
      if (!byIdx) return true;
      for (let rIdx = rStart; rIdx <= rEnd; rIdx += 1) {
        for (const box of byIdx.get(rIdx) ?? []) {
          if (y >= box.y - CARD_CLEARANCE && y <= box.y + box.h + CARD_CLEARANCE) {
            return false;
          }
        }
      }
      return true;
    };

    const hasIntermediateCardsInRegion = (region: string, rStart: number, rEnd: number): boolean => {
      const byIdx = regionLocalByRankIdx.get(region);
      if (!byIdx) return false;
      for (let rIdx = rStart; rIdx <= rEnd; rIdx += 1) {
        if ((byIdx.get(rIdx)?.length ?? 0) > 0) return true;
      }
      return false;
    };

    const linkClasses: LinkClass[] = [];
    const corridorRaw: {
      link: { from: string; to: string; weight: number };
      rFrom: number;
      rTo: number;
      region: string;
      side: 'top' | 'bottom';
    }[] = [];
    const interGroupRaw: InterGroupCandidate[] = [];

    // Precompute each group's horizontal bounds so inter-group edges can pick left vs right outer channels cleanly.
    const groupHoriz = groupDrafts.map(draft => {
      if (draft.minIdx > draft.maxIdx) return { x: 0, right: 0 };
      const gx = colX[draft.minIdx] - options.groupPad.left;
      let contentMaxX = colX[draft.maxIdx] + colW[draft.maxIdx];
      for (const [key, local] of draft.localBoxes) {
        if (stubSources.has(key)) {
          contentMaxX = Math.max(contentMaxX, local.x + local.w + STUB_FOOTPRINT_W);
        }
      }
      return { x: gx, right: contentMaxX + options.groupPad.right };
    });
    const sharedLeftEdge =
      sideNodes.length > 0 && maxGroupRankIdx + 1 < colX.length
        ? colX[maxGroupRankIdx + 1] - 14
        : Infinity;

    for (const link of canonicalLinks) {
      const rFrom = rankToIdx.get(nodeByKey.get(link.from)!.rank)!;
      const rTo = rankToIdx.get(nodeByKey.get(link.to)!.rank)!;
      const regFrom = regionOfNode.get(link.from);
      const regTo = regionOfNode.get(link.to);
      const toSide = sideNodeSet.has(link.to);
      const fromSide = sideNodeSet.has(link.from);
      const sameRegionOrToSide = (regFrom !== undefined && regFrom === regTo) || (regFrom !== undefined && toSide);

      if (rTo === rFrom + 1 && (sameRegionOrToSide || (fromSide && toSide))) {
        linkClasses.push({ kind: 'adj', link, rFrom, rTo });
        continue;
      }

      if (sameRegionOrToSide && rTo - rFrom >= 2) {
        const fromLocal = regionLocalBoxes.get(link.from)!;
        const toLocal = regionLocalBoxes.get(link.to);
        const fromCy = fromLocal.y + fromLocal.h / 2;
        const isTwoHop = rTo - rFrom === 2;
        const noIntermediateCards = !hasIntermediateCardsInRegion(regFrom!, rFrom + 1, rTo - 1);

        if ((isTwoHop || noIntermediateCards) && isHorizontalClearInRegion(regFrom!, rFrom + 1, rTo - 1, fromCy)) {
          linkClasses.push({ kind: 'directA', link, rFrom, rTo });
          continue;
        }
        if (isTwoHop && !toSide && toLocal) {
          const toCy = toLocal.y + toLocal.h / 2;
          if (isHorizontalClearInRegion(regFrom!, rFrom + 1, rTo - 1, toCy)) {
            linkClasses.push({ kind: 'directB', link, rFrom, rTo });
            continue;
          }
        }
      }

      if (regFrom && regTo && regFrom !== regTo) {
        const giFrom = groupIndexByName.get(regFrom);
        const giTo = groupIndexByName.get(regTo);
        if (giFrom !== undefined && giTo !== undefined) {
          const goingDown = giTo > giFrom;
          interGroupRaw.push({
            link,
            rFrom,
            rTo,
            fromRegion: regFrom,
            toRegion: regTo,
            fromSide: goingDown ? 'bottom' : 'top',
            toSide: goingDown ? 'top' : 'bottom',
            loGroupIdx: Math.min(giFrom, giTo) + 1,
            hiGroupIdx: Math.max(giFrom, giTo),
          });
          continue;
        }
      }

      const ownerRegion = regFrom ?? regTo ?? '__ungrouped__';
      let side: 'top' | 'bottom' = 'bottom';
      if (regFrom && regTo && regFrom !== regTo) {
        side = regFrom === '__ungrouped__' ? 'top' : 'bottom';
      } else {
        const fromLocal = regionLocalBoxes.get(link.from);
        const toLocal = regionLocalBoxes.get(link.to);
        const contentH = regionContentH.get(ownerRegion) ?? 0;
        const avgY =
          fromLocal && toLocal
            ? (fromLocal.y + fromLocal.h / 2 + toLocal.y + toLocal.h / 2) / 2
            : fromLocal
              ? fromLocal.y + fromLocal.h / 2
              : toLocal
                ? toLocal.y + toLocal.h / 2
                : 0;
        side = avgY <= contentH / 2 ? 'top' : 'bottom';
      }

      corridorRaw.push({ link, rFrom, rTo, region: ownerRegion, side });
    }

    // Bundle corridor edges sharing the same source or target in the same (region, side).
    const corridorGroupCounts = new Map<string, { src: Map<string, number>; dst: Map<string, number> }>();
    const countCorridorEnd = (rsKey: string, srcKey?: string, dstKey?: string) => {
      let counts = corridorGroupCounts.get(rsKey);
      if (!counts) {
        counts = { src: new Map(), dst: new Map() };
        corridorGroupCounts.set(rsKey, counts);
      }
      if (srcKey) counts.src.set(srcKey, (counts.src.get(srcKey) ?? 0) + 1);
      if (dstKey) counts.dst.set(dstKey, (counts.dst.get(dstKey) ?? 0) + 1);
    };
    for (const item of corridorRaw) {
      countCorridorEnd(`${item.region}|${item.side}`, item.link.from, item.link.to);
    }
    for (const item of interGroupRaw) {
      countCorridorEnd(`${item.fromRegion}|${item.fromSide}`, item.link.from, undefined);
      countCorridorEnd(`${item.toRegion}|${item.toSide}`, undefined, item.link.to);
    }

    const nominalExitX = (rFrom: number) =>
      rFrom >= uniqueRanks.length - 1
        ? colX[rFrom] + colW[rFrom] + Math.min(10, Math.max(4, options.groupPad.right / 2))
        : colX[rFrom] + colW[rFrom] + 10;
    const nominalEnterX = (rTo: number) =>
      rTo <= 0
        ? colX[0] - Math.min(8, Math.max(4, options.groupPad.left / 2))
        : colX[rTo] - 14;

    const bundleSpansByRS = new Map<string, Map<string, { min: number; max: number }>>();
    const addBundleSpan = (rsKey: string, bundleKey: string, x1: number, x2: number) => {
      const lo = Math.min(x1, x2);
      const hi = Math.max(x1, x2);
      let bMap = bundleSpansByRS.get(rsKey);
      if (!bMap) {
        bMap = new Map();
        bundleSpansByRS.set(rsKey, bMap);
      }
      const prev = bMap.get(bundleKey);
      if (prev) {
        prev.min = Math.min(prev.min, lo);
        prev.max = Math.max(prev.max, hi);
      } else {
        bMap.set(bundleKey, { min: lo, max: hi });
      }
    };

    for (const item of corridorRaw) {
      const rsKey = `${item.region}|${item.side}`;
      const counts = corridorGroupCounts.get(rsKey)!;
      const sc = counts.src.get(item.link.from) ?? 0;
      const dc = counts.dst.get(item.link.to) ?? 0;
      const bundleKey =
        dc >= sc && dc > 1
          ? `${rsKey}|dst:${item.link.to}`
          : sc > 1
            ? `${rsKey}|src:${item.link.from}`
            : `${rsKey}|edge:${item.link.from}>${item.link.to}`;

      linkClasses.push({
        kind: 'corridor',
        link: item.link,
        rFrom: item.rFrom,
        rTo: item.rTo,
        region: item.region,
        side: item.side,
        bundleKey,
      });

      addBundleSpan(rsKey, bundleKey, nominalExitX(item.rFrom), nominalEnterX(item.rTo));
    }

    for (const item of interGroupRaw) {
      const exitX = nominalExitX(item.rFrom);
      const enterX = nominalEnterX(item.rTo);
      const planned = planInterGroupLink(item, groupHoriz, exitX, enterX, sharedLeftEdge, corridorGroupCounts);
      linkClasses.push({ kind: 'interGroup', ...planned });
      addBundleSpan(`${item.fromRegion}|${item.fromSide}`, planned.fromBundleKey, exitX, planned.channelBaseX);
      addBundleSpan(`${item.toRegion}|${item.toSide}`, planned.toBundleKey, planned.channelBaseX, enterX);
    }

    const bundleTrackOf = new Map<string, number>();
    const trackCountByRS = new Map<string, number>();
    for (const [rsKey, bMap] of bundleSpansByRS) {
      const spans = [...bMap.entries()].map(([id, s]) => ({ id, min: s.min, max: s.max }));
      const packed = packCorridorTracks(spans, 12);
      let maxT = -1;
      for (const [id, tr] of packed) {
        bundleTrackOf.set(id, tr);
        if (tr > maxT) maxT = tr;
      }
      trackCountByRS.set(rsKey, maxT + 1);
    }

    const corridorHeight = (count: number, edgePad = CORRIDOR_EDGE_PAD) =>
      count > 0 ? edgePad + (count - 1) * CORRIDOR_STEP + CORRIDOR_MARGIN : 0;

    // Pass 2: final Y placement enclosing top and bottom perimeter corridors inside each swimlane box.
    const corridorTrackY = new Map<string, (trackIdx: number) => number>();
    let cursorY = 0;

    for (const draft of groupDrafts) {
      const topCount = trackCountByRS.get(`${draft.groupName}|top`) ?? 0;
      const bottomCount = trackCountByRS.get(`${draft.groupName}|bottom`) ?? 0;
      const topCorridorH = corridorHeight(topCount, TOP_CORRIDOR_EDGE_PAD);
      const bottomCorridorH = corridorHeight(bottomCount);
      const groupH = options.groupPad.top + topCorridorH + draft.contentH + bottomCorridorH + options.groupPad.bottom;

      const contentTop = cursorY + options.groupPad.top + topCorridorH;
      for (const [key, local] of draft.localBoxes) {
        placedNodes.set(key, { x: local.x, y: contentTop + local.y, w: local.w, h: local.h });
      }

      if (topCount > 0) {
        const baseTop = cursorY + options.groupPad.top + TOP_CORRIDOR_EDGE_PAD;
        corridorTrackY.set(`${draft.groupName}|top`, tr => baseTop + tr * CORRIDOR_STEP);
      }
      if (bottomCount > 0) {
        const baseBottom = contentTop + draft.contentH + CORRIDOR_MARGIN;
        corridorTrackY.set(
          `${draft.groupName}|bottom`,
          tr => baseBottom + (bottomCount - 1 - tr) * CORRIDOR_STEP,
        );
      }

      if (draft.minIdx <= draft.maxIdx) {
        const gx = colX[draft.minIdx] - options.groupPad.left;
        let contentMaxX = colX[draft.maxIdx] + colW[draft.maxIdx];
        for (const [key, local] of draft.localBoxes) {
          if (stubSources.has(key)) {
            contentMaxX = Math.max(contentMaxX, local.x + local.w + STUB_FOOTPRINT_W);
          }
        }
        const gw =
          contentMaxX -
          colX[draft.minIdx] +
          options.groupPad.left +
          options.groupPad.right;
        placedGroups.set(draft.groupName, { x: gx, y: cursorY, w: gw, h: groupH });
      }
      cursorY += groupH + options.groupGap;
    }

    if (bottomDraft) {
      const bottomRegion = '__ungrouped__';
      const topCount = trackCountByRS.get(`${bottomRegion}|top`) ?? 0;
      const bottomCount = trackCountByRS.get(`${bottomRegion}|bottom`) ?? 0;
      const topCorridorH = corridorHeight(topCount);
      const regionTop = groupNames.length > 0 ? cursorY : 0;
      const contentTop = regionTop + topCorridorH;

      for (let i = 0; i < bottomDraft.ranks.length; i += 1) {
        const r = bottomDraft.ranks[i];
        const list = bottomDraft.bucketOrder.get(r)!;
        for (const key of list) {
          const local = regionLocalBoxes.get(key)!;
          placedNodes.set(key, { x: local.x, y: contentTop + local.y, w: local.w, h: local.h });
        }
      }

      if (topCount > 0) {
        const baseTop = regionTop + CORRIDOR_EDGE_PAD;
        corridorTrackY.set(`${bottomRegion}|top`, tr => baseTop + tr * CORRIDOR_STEP);
      }
      if (bottomCount > 0) {
        const baseBottom = contentTop + bottomDraft.contentH + CORRIDOR_MARGIN;
        corridorTrackY.set(
          `${bottomRegion}|bottom`,
          tr => baseBottom + (bottomCount - 1 - tr) * CORRIDOR_STEP,
        );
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
      const addPeer = (key: string, peer: string) => {
        if (!sideNodeSet.has(key)) return;
        const peers = peersOf.get(key);
        if (peers) peers.push(peer);
        else peersOf.set(key, [peer]);
      };
      for (const link of canonicalLinks) {
        addPeer(link.to, link.from);
        addPeer(link.from, link.to);
      }
      for (const r of [...sideByRank.keys()].sort((a, b) => a - b)) {
        const idx = rankToIdx.get(r)!;
        const list = sideByRank.get(r)!;
        const mem = options.memory?.get(r) ?? [];
        const memIndex = new Map(mem.map((k, i) => [k, i]));
        const wants = list.map(node => {
          const placedPeers = (peersOf.get(node.key) ?? []).map(k => placedNodes.get(k)).filter(Boolean);
          const avgY =
            placedPeers.length > 0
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

    // Compute shared vertical bus trunks per inter-column gap, then build rounded orthogonal routes.
    const adjOutCountInGap = new Map<string, number>();
    const adjInCountInGap = new Map<string, number>();
    for (const item of linkClasses) {
      if (item.kind !== 'adj') continue;
      const from = placedNodes.get(item.link.from)!;
      const to = placedNodes.get(item.link.to)!;
      if (Math.abs((from.y + from.h / 2) - (to.y + to.h / 2)) < 0.5) continue;
      const sk = `${item.rFrom}|${item.link.from}`;
      const dk = `${item.rFrom}|${item.link.to}`;
      adjOutCountInGap.set(sk, (adjOutCountInGap.get(sk) ?? 0) + 1);
      adjInCountInGap.set(dk, (adjInCountInGap.get(dk) ?? 0) + 1);
    }

    const gapTrunkSpans = new Map<number, Map<string, { min: number; max: number }>>();
    const addTrunkSpan = (gapIdx: number, trunkKey: string, y1: number, y2: number) => {
      let map = gapTrunkSpans.get(gapIdx);
      if (!map) {
        map = new Map();
        gapTrunkSpans.set(gapIdx, map);
      }
      const lo = Math.min(y1, y2);
      const hi = Math.max(y1, y2);
      const prev = map.get(trunkKey);
      if (prev) {
        prev.min = Math.min(prev.min, lo);
        prev.max = Math.max(prev.max, hi);
      } else {
        map.set(trunkKey, { min: lo, max: hi });
      }
    };

    interface PlannedRoute {
      id: string;
      straight?: boolean;
      start: Point;
      end: Point;
      gapA?: number;
      trunkA?: string;
      gapB?: number;
      trunkB?: string;
      laneY?: number;
      toLaneY?: number;
      outerSide?: 'left' | 'right';
      loGroupIdx?: number;
      hiGroupIdx?: number;
    }

    const outerSpans: Record<'left' | 'right', { id: string; min: number; max: number }[]> = {
      left: [],
      right: [],
    };
    const plannedRoutes: PlannedRoute[] = [];
    for (const item of linkClasses) {
      const id = `${item.link.from}>${item.link.to}`;
      const from = placedNodes.get(item.link.from)!;
      const to = placedNodes.get(item.link.to)!;
      const start: Point = { x: round(from.x + from.w), y: round(from.y + from.h / 2) };
      const end: Point = { x: round(to.x), y: round(to.y + to.h / 2) };

      if (item.kind === 'adj') {
        if (Math.abs(start.y - end.y) < 0.5) {
          plannedRoutes.push({ id, straight: true, start, end });
          continue;
        }
        const oc = adjOutCountInGap.get(`${item.rFrom}|${item.link.from}`) ?? 0;
        const ic = adjInCountInGap.get(`${item.rFrom}|${item.link.to}`) ?? 0;
        const trunkKey =
          oc >= ic && oc > 1
            ? `src:${item.link.from}`
            : ic > 1
              ? `dst:${item.link.to}`
              : `adj:${id}`;
        addTrunkSpan(item.rFrom, trunkKey, start.y, end.y);
        plannedRoutes.push({ id, start, end, gapA: item.rFrom, trunkA: trunkKey });
      } else if (item.kind === 'directA') {
        const gap = item.rTo - 1;
        const trunkKey = `dst:${item.link.to}`;
        addTrunkSpan(gap, trunkKey, start.y, end.y);
        plannedRoutes.push({ id, start, end, gapA: gap, trunkA: trunkKey });
      } else if (item.kind === 'directB') {
        const gap = item.rFrom;
        const trunkKey = `src:${item.link.from}`;
        addTrunkSpan(gap, trunkKey, start.y, end.y);
        plannedRoutes.push({ id, start, end, gapA: gap, trunkA: trunkKey });
      } else if (item.kind === 'interGroup') {
        const fromRS = `${item.fromRegion}|${item.fromSide}`;
        const toRS = `${item.toRegion}|${item.toSide}`;
        const fromTr = bundleTrackOf.get(item.fromBundleKey) ?? 0;
        const toTr = bundleTrackOf.get(item.toBundleKey) ?? 0;
        const laneY = round(corridorTrackY.get(fromRS)?.(fromTr) ?? start.y);
        const toLaneY = round(corridorTrackY.get(toRS)?.(toTr) ?? end.y);
        const exitGap = item.rFrom;
        const enterGap = item.rTo - 1;
        const trunkA = `src:${item.link.from}`;
        const trunkB = `dst:${item.link.to}`;
        addTrunkSpan(exitGap, trunkA, start.y, laneY);
        addTrunkSpan(enterGap, trunkB, toLaneY, end.y);
        outerSpans[item.outerSide].push({ id, min: Math.min(laneY, toLaneY), max: Math.max(laneY, toLaneY) });
        plannedRoutes.push({
          id,
          start,
          end,
          gapA: exitGap,
          trunkA,
          gapB: enterGap,
          trunkB,
          laneY,
          toLaneY,
          outerSide: item.outerSide,
          loGroupIdx: item.loGroupIdx,
          hiGroupIdx: item.hiGroupIdx,
        });
      } else {
        const rsKey = `${item.region}|${item.side}`;
        const tr = bundleTrackOf.get(item.bundleKey) ?? 0;
        const laneYFn = corridorTrackY.get(rsKey);
        const laneY = round(laneYFn ? laneYFn(tr) : start.y);
        const exitGap = item.rFrom;
        const enterGap = item.rTo - 1;
        const trunkA = `src:${item.link.from}`;
        const trunkB = `dst:${item.link.to}`;
        addTrunkSpan(exitGap, trunkA, start.y, laneY);
        addTrunkSpan(enterGap, trunkB, laneY, end.y);
        plannedRoutes.push({ id, start, end, gapA: exitGap, trunkA, gapB: enterGap, trunkB, laneY });
      }
    }

    const outerTrackOf = {
      left: packCorridorTracks(outerSpans.left, 8),
      right: packCorridorTracks(outerSpans.right, 8),
    };

    const gapTrunkX = new Map<number, Map<string, number>>();
    for (const [gapIdx, spanMap] of gapTrunkSpans) {
      const spans = [...spanMap.entries()].map(([id, s]) => ({ id, min: s.min, max: s.max }));
      const packed = packCorridorTracks(spans, 8);
      let maxT = -1;
      for (const tr of packed.values()) if (tr > maxT) maxT = tr;
      const trackCount = maxT + 1;

      const xMap = new Map<string, number>();
      for (const [tKey, tr] of packed) {
        let x: number;
        if (gapIdx < 0) {
          x = round(colX[0] - Math.min(8, Math.max(4, options.groupPad.left / 2)));
        } else if (gapIdx >= uniqueRanks.length - 1) {
          const last = uniqueRanks.length - 1;
          x = round(colX[last] + colW[last] + Math.min(10, Math.max(4, options.groupPad.right / 2)));
        } else {
          const gapLeft = colX[gapIdx] + colW[gapIdx] + 10;
          const gapRight = colX[gapIdx + 1] - 14;
          if (gapRight <= gapLeft) {
            x = round((colX[gapIdx] + colW[gapIdx] + colX[gapIdx + 1]) / 2);
          } else if (trackCount <= 1) {
            x = round((gapLeft + gapRight) / 2);
          } else {
            x = round(gapLeft + (tr / (trackCount - 1)) * (gapRight - gapLeft));
          }
        }
        xMap.set(tKey, x);
      }
      gapTrunkX.set(gapIdx, xMap);
    }

    for (const pr of plannedRoutes) {
      let pts: Point[];
      if (pr.straight) {
        pts = [pr.start, pr.end];
      } else if (
        pr.laneY !== undefined &&
        pr.toLaneY !== undefined &&
        pr.outerSide !== undefined &&
        pr.loGroupIdx !== undefined &&
        pr.hiGroupIdx !== undefined &&
        pr.gapB !== undefined &&
        pr.trunkB !== undefined
      ) {
        const exitX = gapTrunkX.get(pr.gapA!)?.get(pr.trunkA!) ?? pr.start.x;
        const enterX = gapTrunkX.get(pr.gapB)?.get(pr.trunkB) ?? pr.end.x;
        pts = buildInterGroupWaypoints(
          pr.start, pr.end, exitX, enterX, pr.laneY, pr.toLaneY,
          pr.outerSide, groupHoriz, pr.loGroupIdx, pr.hiGroupIdx, outerTrackOf[pr.outerSide].get(pr.id) ?? 0,
        );
      } else if (pr.laneY !== undefined && pr.gapB !== undefined && pr.trunkB !== undefined) {
        const exitX = gapTrunkX.get(pr.gapA!)?.get(pr.trunkA!) ?? pr.start.x;
        const enterX = gapTrunkX.get(pr.gapB)?.get(pr.trunkB) ?? pr.end.x;
        pts = [
          pr.start,
          { x: exitX, y: pr.start.y },
          { x: exitX, y: pr.laneY },
          { x: enterX, y: pr.laneY },
          { x: enterX, y: pr.end.y },
          pr.end,
        ];
      } else {
        const busX = gapTrunkX.get(pr.gapA!)?.get(pr.trunkA!) ?? round((pr.start.x + pr.end.x) / 2);
        pts = [
          pr.start,
          { x: busX, y: pr.start.y },
          { x: busX, y: pr.end.y },
          pr.end,
        ];
      }
      routes.set(pr.id, buildRoundedOrthogonalPath(pts));
    }

    shiftLayoutNonNegative(placedNodes, placedGroups, routes, buildRoundedOrthogonalPath);

    if (longSpanLinks.size > 0) {
      const stubsBySource = new Map<string, { id: string; from: string; to: string; colSpan: number }[]>();
      for (const item of longSpanLinks.values()) {
        const list = stubsBySource.get(item.from);
        if (list) list.push(item);
        else stubsBySource.set(item.from, [item]);
      }
      for (const [fromKey, items] of stubsBySource) {
        const fromBox = placedNodes.get(fromKey);
        if (!fromBox) continue;
        items.sort((a, b) => {
          const ay = placedNodes.get(a.to)?.y ?? 0;
          const by = placedNodes.get(b.to)?.y ?? 0;
          return ay - by || compare(a.to, b.to);
        });
        const count = items.length;
        const centerY = fromBox.y + fromBox.h / 2;
        const sx = round(fromBox.x + fromBox.w);
        const ex = round(sx + STUB_LEN);
        items.forEach((item, slot) => {
          const sy = round(centerY + (slot - (count - 1) / 2) * STUB_SLOT_STEP);
          stubs.set(item.id, {
            points: [{ x: sx, y: sy }, { x: ex, y: sy }],
            labelAnchor: { x: round(ex + STUB_LABEL_GAP), y: sy },
            colSpan: item.colSpan,
            slot,
            slotCount: count,
          });
        });
      }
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

    const rowObstacles = new Map<number, { min: number; max: number }[]>();
    for (const r of uniqueRanks) {
      const keysInRank = sortedNodes
        .filter(n => n.rank === r)
        .map(n => n.key)
        .sort((a, b) => (placedNodes.get(a)!.x - placedNodes.get(b)!.x) || compare(a, b));
      order.set(r, keysInRank);
      rowObstacles.set(rankToIdx.get(r)!, keysInRank.map(key => {
        const box = placedNodes.get(key)!;
        return { min: box.x - 4, max: box.x + box.w + 4 };
      }));
    }

    // Orthogonal routing with corridor track packing in inter-rank gaps.
    const usedChannels: UsedSkipChannel[] = [];
    const gapSpans = new Map<number, { id: string; min: number; max: number }[]>();
    const reserve = (gap: number, idx: number, x1: number, x2: number) => {
      const list = gapSpans.get(gap) ?? [];
      list.push({ id: String(idx), min: Math.min(x1, x2), max: Math.max(x1, x2) });
      gapSpans.set(gap, list);
    };
    const linkList = canonicalLinks.map((link, idx) => {
      const from = placedNodes.get(link.from)!;
      const to = placedNodes.get(link.to)!;
      const rFrom = rankToIdx.get(nodeByKey.get(link.from)!.rank)!;
      const rTo = rankToIdx.get(nodeByKey.get(link.to)!.rank)!;
      const minR = Math.min(rFrom, rTo), maxR = Math.max(rFrom, rTo);
      const gapIdx = options.captionSpace && rFrom === rTo ? -1 - rFrom : Math.min(minR, Math.max(0, uniqueRanks.length - 2));
      const fx = from.x + from.w / 2;
      const tx = to.x + to.w / 2;
      // A long edge needs an exit AND an entry corridor. Dropping directly
      // onto the target's port can run through any intermediate card.
      let channelX: number | undefined;
      const exit = rFrom < rTo ? rFrom : rFrom - 1;
      const enter = rFrom < rTo ? rTo - 1 : rTo;
      if (maxR - minR > 1) {
        channelX = pickSkipChannelX(rowObstacles, minR, maxR, (fx + tx) / 2, usedChannels);
        usedChannels.push({ x: channelX, minR, maxR });
        reserve(exit, idx, fx, channelX);
        reserve(enter, idx, channelX, tx);
      } else if (Math.abs(fx - tx) > 1 || rFrom === rTo) {
        reserve(gapIdx, idx, fx, tx);
      }
      return { link, idx, from, to, rFrom, rTo, gapIdx, channelX, exit, enter };
    });

    const gapTracks = new Map<number, { indices: Map<string, number>; count: number }>();
    for (const [gapIdx, spans] of gapSpans) {
      const indices = packCorridorTracks(spans);
      let count = 0;
      for (const track of indices.values()) count = Math.max(count, track + 1);
      gapTracks.set(gapIdx, { indices, count });
    }
    const clearance = options.captionSpace ?? 0;
    const lane = (gap: number, idx: number) => {
      const tracks = gapTracks.get(gap);
      const top = rankY[gap] + rankH[gap];
      const fraction = ((tracks?.indices.get(String(idx)) ?? 0) + 1) / ((tracks?.count ?? 1) + 1);
      return clearance ? top + clearance + (1 - fraction) * (options.rankGap - clearance - 12)
        : top + fraction * options.rankGap;
    };

    const sideBuckets = new Map<string, { point: Point; toward: number; id: string; box: { x: number; w: number } }[]>();
    const rawPts = new Map<string, Point[]>();

    for (const item of linkList) {
      const { link, idx, from, to, rFrom, rTo, gapIdx, channelX, exit, enter } = item;
      const id = `${link.from}>${link.to}`;
      const down = rTo >= rFrom;
      const start: Point = { x: from.x + from.w / 2, y: down ? from.y + from.h : from.y };
      const end: Point = { x: to.x + to.w / 2, y: down ? to.y : to.y + to.h };

      let pts: Point[];
      if (rFrom === rTo) {
        const tr = gapTracks.get(gapIdx)?.indices.get(String(idx)) ?? 0;
        const laneY = from.y + from.h + (clearance ? 26 : 14) + tr * 10;
        pts = [
          { x: start.x, y: from.y + from.h },
          { x: start.x, y: laneY },
          { x: end.x, y: laneY },
          { x: end.x, y: to.y + to.h },
        ];
      } else if (channelX !== undefined) {
        const a = lane(exit, idx), b = lane(enter, idx);
        pts = [start, { x: start.x, y: a }, { x: channelX, y: a },
          { x: channelX, y: b }, { x: end.x, y: b }, end];
      } else if (!clearance && Math.abs(start.x - end.x) < 1) {
        pts = [start, end];
      } else {
        const laneY = lane(gapIdx, idx);
        pts = [start, { x: start.x, y: laneY }, { x: end.x, y: laneY }, end];
      }
      rawPts.set(id, pts);

      const sKey = `${link.from}|${pts[0].y}`;
      sideBuckets.set(sKey, [...(sideBuckets.get(sKey) ?? []), { point: pts[0], toward: clearance ? end.x : pts[1].x, id, box: from }]);
      const eKey = `${link.to}|${pts[pts.length - 1].y}`;
      sideBuckets.set(eKey, [...(sideBuckets.get(eKey) ?? []), { point: pts[pts.length - 1], toward: clearance ? start.x : pts[pts.length - 2].x, id, box: to }]);
    }

    for (const list of sideBuckets.values()) {
      if (list.length < 2) continue;
      list.sort((a, b) => a.toward - b.toward || compare(a.id, b.id));
      const box = list[0].box;
      const gap = Math.min(options.captionSpace ? 16 : PORT_GAP, Math.max(2, (box.w - 16) / (list.length - 1)));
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
  for (const route of routes.values()) {
    for (const p of route.points) {
      width = Math.max(width, p.x);
      height = Math.max(height, p.y);
    }
  }
  for (const stub of stubs.values()) {
    width = Math.max(width, stub.labelAnchor.x + STUB_PILL_MAX_W);
    height = Math.max(height, stub.labelAnchor.y + 8);
  }

  return { width, height, nodes: placedNodes, groups: placedGroups, routes, stubs, order };
}
