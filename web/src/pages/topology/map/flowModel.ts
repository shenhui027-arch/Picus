import type { MapComponent, MapLink, MapOrphan, MapSystem, MapView } from './api';
import { layoutLayered, type LayeredLink, type LayeredNode } from './layoutLayered';
import { MIN_FIT_ZOOM, type FlowBounds } from './mapViewport';
import { indexFlowLinks, pickPrimaryEntry } from './pathMode';
import {
  CARD_HEIGHT,
  detectHubs,
  GROUP_GAP,
  GROUP_PAD,
  isMiddlewareInternalLink,
  measureCardWidth,
  NODE_GAP,
  RANK_GAP,
  USER_H,
  USER_W,
} from './visual';

export type OrphanReason = MapOrphan['reason'] | 'links_not_shown';
export const ORPHAN_REASONS: OrphanReason[] = ['links_not_shown', 'not_traced', 'no_traffic', 'unresolved_peer', 'client_only', 'infra_only'];

export const compare = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);

export interface FlowProjection {
  systems: MapSystem[];
  sysEntrySet: Set<string>;
  primaryEntryBySys: Map<string, string>;
  entryTrafficBySys: Map<string, number>;
  connectedComps: MapComponent[];
  visibleLinks: MapLink[];
  linkIndex: ReturnType<typeof indexFlowLinks>;
  sharedKeys: Set<string>;
  laneMembers: Map<string, MapComponent[]>;
  hubKeys: Set<string>;
  outDegree: Map<string, number>;
  trayGroups: Map<OrphanReason, MapComponent[]>;
  tcpOnlyGraph: boolean;
}

/** Projects raw MapView data into visible swimlane members, shared middlewares, hubs, and orphans. Pure. */
export function projectFlowMap(
  map: MapView,
  options: {
    selectedSystem: string;
    enabledKinds: ReadonlySet<MapComponent['kind']>;
    showWeak: boolean;
  },
  compByKey = new Map(map.components.map(c => [c.key, c])),
): FlowProjection {
  const { selectedSystem, enabledKinds, showWeak } = options;
  const systems = selectedSystem === 'all'
    ? map.systems
    : map.systems.filter(s => s.id === selectedSystem);

  const kindFiltered = map.components.filter(c => enabledKinds.has(c.kind));
  const kindKeys = new Set(kindFiltered.map(c => c.key));

  // When scoped to one system, include its members + any shared component linked directly to them.
  const rawVisibleLinks = map.links.filter(l => {
    if (!kindKeys.has(l.from) || !kindKeys.has(l.to)) return false;
    if (isMiddlewareInternalLink(l, compByKey)) return false;
    if (!showWeak && l.evidence === 'tcp') return false;
    return true;
  });

  const inScopeKeys = selectedSystem === 'all' ? kindKeys : new Set<string>();
  if (selectedSystem !== 'all') {
    for (const c of kindFiltered) {
      if (systems.length > 0 && c.system_ids.includes(selectedSystem)) inScopeKeys.add(c.key);
    }
    for (const l of rawVisibleLinks) {
      if (inScopeKeys.has(l.from) && compByKey.get(l.to)?.role === 'shared') inScopeKeys.add(l.to);
      if (inScopeKeys.has(l.to) && compByKey.get(l.from)?.role === 'shared') inScopeKeys.add(l.from);
    }
  }

  const visibleLinks = selectedSystem === 'all' ? rawVisibleLinks : rawVisibleLinks.filter(l => inScopeKeys.has(l.from) && inScopeKeys.has(l.to));
  const linkIndex = indexFlowLinks(visibleLinks);
  const connectedKeys = new Set<string>();
  const outDegree = new Map<string, number>();
  for (const l of visibleLinks) {
    connectedKeys.add(l.from);
    connectedKeys.add(l.to);
    outDegree.set(l.from, (outDegree.get(l.from) ?? 0) + 1);
  }

  const orphanReasonByKey = new Map<string, OrphanReason>(map.orphans.map(o => [o.key, o.reason]));
  const trayGroups = new Map<OrphanReason, MapComponent[]>();
  for (const r of ORPHAN_REASONS) trayGroups.set(r, []);

  const connectedComps: MapComponent[] = [];
  for (const comp of kindFiltered) {
    if (!inScopeKeys.has(comp.key)) continue;
    if (!connectedKeys.has(comp.key) || orphanReasonByKey.has(comp.key)) {
      // Internal links and links outside the current filters say nothing about traffic.
      const reason = orphanReasonByKey.get(comp.key) ?? 'links_not_shown';
      const group = trayGroups.get(reason) ?? trayGroups.get('links_not_shown')!;
      group.push(comp);
    } else {
      connectedComps.push(comp);
    }
  }

  // Shared middleware column (when showing multiple systems and component serves >=2 systems or has role==='shared').
  const multiSystem = selectedSystem === 'all' && systems.length > 1;
  const sharedKeys = new Set<string>();
  if (multiSystem) {
    for (const comp of connectedComps) {
      if (comp.kind === 'middleware' && (comp.role === 'shared' || comp.system_ids.length === 0 || comp.system_ids.length > 1)) {
        sharedKeys.add(comp.key);
      }
    }
  }

  // Index memberships once. The lane order uses all members, including shared components,
  // and stays independent of traffic changes on each refresh.
  const memberKeys = new Map(systems.map(sys => [sys.id, new Set<string>()]));
  for (const comp of connectedComps) {
    for (const id of comp.system_ids) memberKeys.get(id)?.add(comp.key);
  }
  const orderedSystems = [...systems].sort((a, b) =>
    memberKeys.get(b.id)!.size - memberKeys.get(a.id)!.size || compare(a.id, b.id),
  );

  const entryTrafficBySys = new Map<string, number>();
  const systemsByEntry = new Map<string, string[]>();
  for (const sys of systems) {
    entryTrafficBySys.set(sys.id, 0);
    for (const key of new Set(sys.entry_ids)) {
      const ids = systemsByEntry.get(key);
      if (ids) ids.push(sys.id);
      else systemsByEntry.set(key, [sys.id]);
    }
  }
  for (const link of visibleLinks) {
    if (link.rps === undefined) continue;
    for (const id of systemsByEntry.get(link.from) ?? []) {
      entryTrafficBySys.set(id, entryTrafficBySys.get(id)! + link.rps);
    }
  }

  // Assign each non-shared connected component to its primary swimlane system.
  const laneMembers = new Map<string, MapComponent[]>();
  for (const sys of orderedSystems) laneMembers.set(sys.id, []);
  const fallbackSysId = orderedSystems[0]?.id;
  for (const comp of connectedComps) {
    if (sharedKeys.has(comp.key)) continue;
    const ownerId = comp.system_ids.find(sid => laneMembers.has(sid)) ?? fallbackSysId;
    if (ownerId) laneMembers.get(ownerId)!.push(comp);
  }

  const primaryEntryBySys = new Map<string, string>();
  for (const sys of orderedSystems) {
    const sysMemberKeys = memberKeys.get(sys.id)!;
    for (const member of laneMembers.get(sys.id)!) sysMemberKeys.add(member.key);
    const candidates = sys.entry_ids.filter(eid => sysMemberKeys.has(eid));
    const preferred =
      sys.derived && sys.id.startsWith('derived:')
        ? new Set([sys.id.slice('derived:'.length)])
        : undefined;
    const primary = pickPrimaryEntry(linkIndex, candidates, sysMemberKeys, preferred);
    if (primary) primaryEntryBySys.set(sys.id, primary);
  }

  // Hubs: components with >=4 incoming links and 0 outgoing links (not in shared column).
  const hubCandidates = connectedComps.filter(c => !sharedKeys.has(c.key));
  const hubKeys = detectHubs(hubCandidates, visibleLinks);

  return {
    systems: orderedSystems,
    sysEntrySet: new Set(systemsByEntry.keys()),
    primaryEntryBySys,
    entryTrafficBySys,
    connectedComps,
    visibleLinks,
    linkIndex,
    sharedKeys,
    laneMembers,
    hubKeys,
    outDegree,
    trayGroups,
    tcpOnlyGraph: visibleLinks.length > 0 && visibleLinks.every(l => l.evidence === 'tcp'),
  };
}

const collapsedCardWidth = 232;

/** Computes stable layered geometry and tight graph bounds from a FlowProjection. Pure. */
export function buildFlowLayout(
  structure: FlowProjection,
  options: {
    collapsedSystems: ReadonlySet<string>;
    orderMemory?: Map<number, string[]>;
    /** Auto-fold probes use the same cards as the expanded layout. */
    measured?: ReadonlyMap<string, { w: number }>;
    /** Columns the user placed components in (edit mode); they win over call depth. */
    rankHints?: ReadonlyMap<string, number>;
  },
) {
  const { collapsedSystems, orderMemory, rankHints } = options;
  const layeredNodes: LayeredNode[] = [];
  const layeredLinks: LayeredLink[] = [];
  const userNodes: { id: string; entryKey: string; groupKey: string }[] = [];
  const collapsedNodes: { id: string; sys: MapSystem; groupKey: string }[] = [];
  const laneGroupMeta = new Map<string, { sys: MapSystem; members: MapComponent[]; hubKeys: string[] }>();

  const collapsedMemberToNode = new Map<string, string>();
  const activeLanes = structure.systems.filter(s => (structure.laneMembers.get(s.id)?.length ?? 0) > 0);
  let globalMaxRank = 0;

  activeLanes.forEach((sys, laneIdx) => {
    const groupKey = `lane:${String(laneIdx).padStart(4, '0')}:${sys.id}`;
    const members = structure.laneMembers.get(sys.id) ?? [];
    if (collapsedSystems.has(sys.id)) {
      const colId = `collapsed:${sys.id}`;
      collapsedNodes.push({ id: colId, sys, groupKey });
      layeredNodes.push({ key: colId, w: collapsedCardWidth, h: 48, rank: 0, group: groupKey });
      for (const m of members) collapsedMemberToNode.set(m.key, colId);
      laneGroupMeta.set(groupKey, { sys, members, hubKeys: [] });
      return;
    }

    const memberSet = new Set(members.map(m => m.key));
    const nonHubs = members.filter(m => !structure.hubKeys.has(m.key));
    const laneHubComps = members.filter(m => structure.hubKeys.has(m.key));
    const laneHubs = laneHubComps.map(m => m.key);
    const minDepth = nonHubs.length > 0 ? Math.min(...nonHubs.map(m => m.depth)) : 0;

    const rawRanks = new Map<string, number>();
    let maxServiceRank = 0;
    for (const m of nonHubs) {
      const d = Math.max(0, m.depth - minDepth);
      rawRanks.set(m.key, d);
      const isLeafStore =
        m.role !== 'gateway' &&
        m.tier !== 'access' &&
        (m.tier === 'data' || m.kind === 'middleware') &&
        (structure.outDegree.get(m.key) ?? 0) === 0;
      if (!isLeafStore) maxServiceRank = Math.max(maxServiceRank, d);
    }

    let laneMaxRank = 0;
    for (const m of nonHubs) {
      const isLeafStore =
        m.role !== 'gateway' &&
        m.tier !== 'access' &&
        (m.tier === 'data' || m.kind === 'middleware') &&
        (structure.outDegree.get(m.key) ?? 0) === 0;
      const hinted = rankHints?.get(m.key);
      const auto = isLeafStore ? Math.max(rawRanks.get(m.key) ?? 0, maxServiceRank + 1) : (rawRanks.get(m.key) ?? 0);
      const r = hinted !== undefined && hinted >= 0 ? hinted : auto;
      laneMaxRank = Math.max(laneMaxRank, r);
      globalMaxRank = Math.max(globalMaxRank, r);
      const w = options.measured?.get(m.key)?.w ?? measureCardWidth(m.name, { isEntry: m.role === 'entry' });
      layeredNodes.push({ key: m.key, w, h: CARD_HEIGHT, rank: r, group: groupKey });
    }

    const hubRank = laneMaxRank + 1;
    if (laneHubComps.length > 0) {
      globalMaxRank = Math.max(globalMaxRank, hubRank);
      for (const m of laneHubComps) {
        const w = options.measured?.get(m.key)?.w ?? measureCardWidth(m.name, { isEntry: false });
        layeredNodes.push({ key: m.key, w, h: CARD_HEIGHT, rank: hubRank, group: groupKey });
      }
    }

    // Entry user capsules at rank = -1.
    const entries = sys.entry_ids.filter(eid => memberSet.has(eid));
    const fallbackEntries = entries.length > 0
      ? entries
      : nonHubs.filter(m => m.role === 'entry' || (rawRanks.get(m.key) ?? 0) === 0).slice(0, 1).map(m => m.key);

    for (const eid of fallbackEntries) {
      const uid = `user:${sys.id}:${eid}`;
      userNodes.push({ id: uid, entryKey: eid, groupKey });
      layeredNodes.push({ key: uid, w: USER_W, h: USER_H, rank: -1, group: groupKey });
      layeredLinks.push({ from: uid, to: eid, weight: 10 });
    }

    laneGroupMeta.set(groupKey, { sys, members, hubKeys: laneHubs });
  });

  // Shared middleware column on the far right.
  const sharedRank = globalMaxRank + 1;
  const sharedList = structure.connectedComps.filter(c => structure.sharedKeys.has(c.key));
  for (const comp of sharedList) {
    const w = options.measured?.get(comp.key)?.w ?? measureCardWidth(comp.name, { isEntry: false });
    layeredNodes.push({ key: comp.key, w, h: CARD_HEIGHT, rank: sharedRank });
  }

  // Add layout links (mapping collapsed lanes to their collapsed summary node).
  const foldedHubLinks = new Map<string, MapLink[]>();
  for (const link of structure.visibleLinks) {
    const fromKey = collapsedMemberToNode.get(link.from) ?? link.from;
    const toKey = collapsedMemberToNode.get(link.to) ?? link.to;
    if (fromKey === toKey) continue;
    if (structure.hubKeys.has(link.to) && !collapsedMemberToNode.has(link.to)) {
      const list = foldedHubLinks.get(link.to) ?? [];
      list.push(link);
      foldedHubLinks.set(link.to, list);
      layeredLinks.push({ from: fromKey, to: toKey, weight: 0.1 });
    } else {
      const isCollapsedEnd =
        collapsedMemberToNode.has(link.from) || collapsedMemberToNode.has(link.to);
      const collapsible =
        !isCollapsedEnd &&
        link.evidence !== 'manual' &&
        (link.mode === 'async' || link.evidence === 'tcp');
      layeredLinks.push({
        from: fromKey,
        to: toKey,
        weight: Math.max(1, (link.rps ?? 1) + (link.evidence === 'tcp' ? 0.5 : 2)),
        collapsible,
      });
    }
  }

  const result = layoutLayered(layeredNodes, layeredLinks, {
    direction: 'LR',
    rankGap: RANK_GAP,
    nodeGap: NODE_GAP,
    groupGap: GROUP_GAP,
    groupPad: GROUP_PAD,
    memory: orderMemory,
  });

  // Compute hub divider bounds per lane and shared column frame bounds.
  const hubDividers: { id: string; x: number; y: number; h: number }[] = [];
  for (const [groupKey, meta] of laneGroupMeta) {
    if (meta.hubKeys.length === 0) continue;
    const laneBox = result.groups.get(groupKey);
    if (!laneBox) continue;
    const placedHubXs = meta.hubKeys.map(k => result.nodes.get(k)?.x).filter((v): v is number => v !== undefined);
    if (placedHubXs.length === 0) continue;
    const minHubX = Math.min(...placedHubXs);
    hubDividers.push({
      id: `hubdiv:${meta.sys.id}`,
      x: minHubX - Math.max(40, RANK_GAP - 4),
      y: laneBox.y + 34,
      h: Math.max(40, laneBox.h - 44),
    });
  }

  let sharedFrame: { x: number; y: number; w: number; h: number } | null = null;
  if (sharedList.length > 0) {
    const boxes = sharedList.map(c => result.nodes.get(c.key)).filter((b): b is NonNullable<typeof b> => Boolean(b));
    if (boxes.length > 0) {
      const minX = Math.min(...boxes.map(b => b.x)) - 14;
      const minY = Math.min(...boxes.map(b => b.y)) - 36;
      const maxX = Math.max(...boxes.map(b => b.x + b.w)) + 14;
      const maxY = Math.max(...boxes.map(b => b.y + b.h)) + 14;
      sharedFrame = { x: minX, y: minY, w: maxX - minX, h: maxY - minY };
    }
  }

  let minX = Infinity;
  let minY = Infinity;
  let maxX = -Infinity;
  let maxY = -Infinity;
  const includeRect = (r: { x: number; y: number; w: number; h: number }) => {
    minX = Math.min(minX, r.x);
    minY = Math.min(minY, r.y);
    maxX = Math.max(maxX, r.x + r.w);
    maxY = Math.max(maxY, r.y + r.h);
  };
  for (const b of result.nodes.values()) includeRect(b);
  for (const g of result.groups.values()) includeRect(g);
  if (sharedFrame) includeRect(sharedFrame);
  for (const route of result.routes.values()) {
    for (const p of route.points) {
      minX = Math.min(minX, p.x);
      minY = Math.min(minY, p.y);
      maxX = Math.max(maxX, p.x);
      maxY = Math.max(maxY, p.y);
    }
  }
  for (const stub of result.stubs.values()) {
    maxX = Math.max(maxX, stub.labelAnchor.x + 84);
    maxY = Math.max(maxY, stub.labelAnchor.y + 8);
  }
  const bounds: FlowBounds =
    Number.isFinite(minX) && Number.isFinite(minY)
      ? { minX, minY, width: Math.max(0, maxX - minX), height: Math.max(0, maxY - minY) }
      : { minX: 0, minY: 0, width: result.width, height: result.height };

  return {
    result,
    bounds,
    userNodes,
    collapsedNodes,
    collapsedMemberToNode,
    laneGroupMeta,
    foldedHubLinks,
    hubDividers,
    sharedFrame,
    sharedCount: sharedList.length,
  };
}

/**
 * Picks lowest-traffic secondary systems to auto-collapse on initial mount when the full graph
 * cannot fit horizontally at `minZoom` (§4.2, §5.4). Skips the primary system and any lane
 * containing abnormal components or the current focus key; keeps only folds that shrink width. Pure.
 */
export function pickAutoCollapsedSystems(
  structure: FlowProjection,
  container: { width: number; height: number },
  padding: { x: number; top: number; bottom: number },
  focusKey: string | null = null,
  minZoom: number = MIN_FIT_ZOOM,
  initial?: ReturnType<typeof buildFlowLayout>,
): Set<string> {
  const activeLanes = structure.systems.filter(s => (structure.laneMembers.get(s.id)?.length ?? 0) > 0);
  if (activeLanes.length <= 1 || container.width <= 0) return new Set();

  const availW = Math.max(120, container.width - padding.x * 2);
  const expanded = initial ?? buildFlowLayout(structure, { collapsedSystems: new Set() });
  let bestW = expanded.bounds.width;
  if (bestW * minZoom <= availW) return new Set();

  // Secondary lanes ordered from lowest traffic to highest (primary lane stays expanded).
  // Lanes themselves are ordered stably; only the collapse choice looks at traffic.
  const traffic = (id: string) => structure.entryTrafficBySys.get(id) ?? 0;
  const byTraffic = [...activeLanes].sort((x, y) => traffic(y.id) - traffic(x.id) || compare(x.id, y.id));
  const candidates = byTraffic.slice(1).reverse().filter(sys =>
    !structure.laneMembers.get(sys.id)?.some(m => m.status === 'bad' || m.status === 'warn' || m.key === focusKey));
  let bestSet = new Set<string>();
  const working = new Set<string>();

  // Every surviving rank must fit its widest card. If even this lower bound cannot
  // improve the current fit, skip routing the entire graph. Stubs and shared frames
  // may add width, so still measure any potentially winning fold with the real layout.
  if (!candidates.length) return bestSet;
  const owner = new Map<string, string>();
  for (const { sys, members } of expanded.laneGroupMeta.values()) {
    for (const member of members) owner.set(member.key, sys.id);
  }
  for (const user of expanded.userNodes) owner.set(user.id, expanded.laneGroupMeta.get(user.groupKey)!.sys.id);
  const canShrink = () => {
    let width = GROUP_PAD.left + GROUP_PAD.right - RANK_GAP;
    for (const [rank, keys] of expanded.result.order) {
      let widest = rank === 0 ? collapsedCardWidth : 0;
      for (const key of keys) {
        const system = owner.get(key);
        if (!system || !working.has(system)) widest = Math.max(widest, expanded.result.nodes.get(key)!.w);
      }
      if (widest) width += widest + RANK_GAP;
    }
    return width < bestW;
  };

  // Test the quietest lane first. On large maps, group subsequent probes so opening
  // the page never runs a full graph layout once per system.
  const stride = Math.max(1, Math.ceil((candidates.length - 1) / 7));
  for (let i = 0; i < candidates.length; i++) {
    working.add(candidates[i].id);
    if (i % stride !== 0 && i + 1 < candidates.length) continue;
    if (!canShrink()) continue;
    // Collapsing a lane doesn't change the order within any remaining lane.
    const nextW = buildFlowLayout(structure, {
      collapsedSystems: working, orderMemory: expanded.result.order, measured: expanded.result.nodes,
    }).bounds.width;
    if (nextW < bestW) {
      bestW = nextW;
      bestSet = new Set(working);
      if (bestW * minZoom <= availW) break;
    }
  }
  return bestSet;
}

// Rank before limiting so an exact hit cannot disappear behind partial matches.
export function matchFlowComponents(
  components: MapComponent[], query: string, visible: { has: (key: string) => boolean },
  hosts: ReadonlyMap<number, { name: string }>,
) {
  const term = query.trim().toLowerCase();
  if (!term) return [];
  const hits: { component: MapComponent; rank: number; host: string | undefined; onMap: boolean }[] = [];
  for (const component of components) {
    const name = component.name.toLowerCase();
    const fullName = component.fullName?.toLowerCase();
    let host: string | undefined;
    for (const id of component.host_ids) {
      const name = hosts.get(id)?.name;
      if (name?.toLowerCase().includes(term)) {
        host = name;
        break;
      }
    }
    const rank = name === term || fullName === term ? 0 : name.startsWith(term) || fullName?.startsWith(term) ? 1
      : name.includes(term) || fullName?.includes(term) ? 2
      : component.family.toLowerCase().includes(term) || component.abbr.toLowerCase().includes(term) ? 3 : host ? 4 : -1;
    if (rank < 0) continue;
    const onMap = visible.has(component.key);
    // Keep only the best eight, preserving source order within each priority.
    let index = hits.length;
    while (index > 0) {
      const previous = hits[index - 1];
      if (previous.rank < rank || (previous.rank === rank && (previous.onMap || !onMap))) break;
      index--;
    }
    if (index >= 8) continue;
    hits.splice(index, 0, { component, rank, host: host ?? hosts.get(component.host_ids[0])?.name, onMap });
    if (hits.length > 8) hits.pop();
  }
  return hits;
}
