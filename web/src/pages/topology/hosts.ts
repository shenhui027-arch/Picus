import type { Layer, NodeKind, NodeStatus, Relation, TopoEdge, TopoNode } from './api';
import { goneState, severity } from './labels';
import { SHARED, type HostItem, type HostLink, type LinkKind } from './layout';
import { entries, type DrawnEdge, type EdgeFamily } from './view';

/** Kinds that belong to no single machine: they sit outside every host's frame. */
const outsideKinds = new Set(['host', 'external', 'network_device', 'cluster']);

/** The `@host` part of an instance's name (`mysql@db-01:3306`, `node_exporter@db-01`). */
const hostSuffix = /@([^@:]+)(?::\d+)?$/;

export function hostsByNode(nodes: TopoNode[], edges: TopoEdge[]): Map<number, Set<number>> {
  const byId = new Map(nodes.map(node => [node.id, node]));
  const hostIds = new Set(nodes.filter(node => node.kind === 'host').map(node => node.id));
  // Only unambiguous host names resolve `@host` suffixes; duplicate names rely on explicit edges.
  const hostIdsByName = new Map<string, number[]>();
  for (const node of nodes) {
    if (node.kind !== 'host') continue;
    const lower = node.name.toLowerCase();
    const list = hostIdsByName.get(lower);
    if (list) list.push(node.id);
    else hostIdsByName.set(lower, [node.id]);
  }
  const hostByName = new Map<string, number>();
  for (const [lower, ids] of hostIdsByName) {
    if (ids.length === 1) hostByName.set(lower, ids[0]);
  }
  const placedOn = new Map<number, number[]>();
  const members = new Map<number, number[]>();
  const push = (map: Map<number, number[]>, key: number, value: number) => {
    const list = map.get(key);
    if (list) list.push(value);
    else map.set(key, [value]);
  };
  for (const edge of edges) {
    if (edge.relation === 'runs_on' || (edge.relation === 'belongs_to' && hostIds.has(edge.to))) push(placedOn, edge.from, edge.to);
    else if (edge.relation === 'belongs_to') push(members, edge.to, edge.from);
  }
  const memo = new Map<number, Set<number>>();
  const hostsOf = (id: number): Set<number> => {
    const known = memo.get(id);
    if (known) return known;
    if (hostIds.has(id)) return new Set([id]);
    const result = new Set<number>();
    memo.set(id, result); // a cycle of memberships ends here
    const node = byId.get(id);
    if (!node) return result;
    for (const target of placedOn.get(id) ?? []) for (const host of hostsOf(target)) result.add(host);
    if (result.size === 0) {
      const named = hostSuffix.exec(node.name)?.[1];
      const host = named === undefined ? undefined : hostByName.get(named.toLowerCase());
      if (host !== undefined) result.add(host);
    }
    if (result.size === 0) for (const member of members.get(id) ?? []) for (const host of hostsOf(member)) result.add(host);
    return result;
  };
  const map = new Map<number, Set<number>>();
  for (const node of nodes) {
    if (node.kind === 'host') map.set(node.id, new Set([node.id]));
    else if (outsideKinds.has(node.kind)) map.set(node.id, new Set());
    else map.set(node.id, hostsOf(node.id));
  }
  return map;
}

/**
 * The machine each node is drawn on, from the graph alone. A node runs on the hosts it `runs_on`
 * (through its container, when containers are shown) or `belongs_to` directly; a process or an
 * instance without either names its host after an `@`; a logical node (a cluster, an application)
 * lives where all its members live. Exactly one machine puts the node in that machine's frame;
 * none or several (a service spread over hosts, an external system, a switch) leave it outside.
 * A host maps to itself.
 */
export function homes(nodes: TopoNode[], edges: TopoEdge[]): Map<number, number | null> {
  const byNode = hostsByNode(nodes, edges);
  const home = new Map<number, number | null>();
  for (const node of nodes) {
    if (node.kind === 'host') home.set(node.id, node.id);
    else if (outsideKinds.has(node.kind)) home.set(node.id, null);
    else {
      const hosts = byNode.get(node.id);
      home.set(node.id, hosts && hosts.size === 1 ? [...hosts][0] : null);
    }
  }
  return home;
}

const boxKey = (host: number) => `box-${host}`;
const peerKey = (host: number) => `peer-${host}`;
const sectionGroupKey = (section: HostSectionKey | Layer, region: string) => `group-${section}@${region}`;

export type HostSectionKey = 'service' | 'middleware' | 'workload' | 'k8s';

// Cards share the largest host's size and the grid fills the canvas, so a section folds only when it
// is long; a fold that would hide a single component shows it instead of a "+1" that takes as much room.
export const MAX_SECTION_ITEMS = 24;

const sectionOrder: HostSectionKey[] = ['service', 'middleware', 'workload', 'k8s'];

const sectionLayer: Record<HostSectionKey, Layer> = {
  service: 'service',
  middleware: 'middleware',
  workload: 'workload',
  k8s: 'workload',
};

function sectionOfKind(kind: NodeKind): HostSectionKey {
  if (kind === 'application' || kind === 'service' || kind === 'process') return 'service';
  if (kind === 'middleware' || kind === 'cluster' || kind === 'external') return 'middleware';
  return 'workload';
}

export interface HostSection {
  key: HostSectionKey;
  layer: Layer;
  total: number;
  shown: TopoNode[];
  hidden: TopoNode[];
  expanded: boolean;
  sourceHosts?: TopoNode[];
}

export interface DirectRelation {
  id: string;
  fromId: number;
  toId: number;
  family: EdgeFamily;
  kind: LinkKind;
  edgeIds: string[];
}

export interface HostViewOptions {
  hideOffline?: boolean;
  showCrossLinks?: boolean;
  expandedNodeId?: number | null;
  expandedSections?: Set<string>;
  qpsByKey?: Map<string, number>;
}

/** A machine's frame (or, looking at one machine, another machine folded into a chip). */
export interface HostBox {
  key: string;
  host: TopoNode;
  /** Nodes drawn inside (for a chip: the nodes of that machine the shown one talks to). */
  count: number;
  /** Multi-host nodes (placed in SHARED) that also run on this host. */
  sharedNodes: TopoNode[];
  /** True when neither dedicated nor shared workloads run on this host. */
  empty: boolean;
  /** The worst health inside, the machine's own included; what is gone does not count. */
  status: NodeStatus;
  /** Grouped component sections inside the host card. */
  sections: HostSection[];
  /** Number of abnormal (`warn` or `bad`) components on this host card. */
  abnormalCount: number;
  /** Child hosts folded into this host via `same_machine_as`. */
  foldedHosts: TopoNode[];
}

/** One relation inside a bundle between two frames, for the bundle's tooltip. */
export interface BundleMember {
  from: number;
  to: number;
  relation: Relation;
  ids: string[];
}

export interface HostView {
  keyById: Map<number, string>;
  layerOfKey: Map<string, Layer>;
  /** For each node shown on its own: the key of the group it folds into when its layer collapses. */
  foldKey: Map<string, string>;
  items: HostItem[];
  links: HostLink[];
  drawn: DrawnEdge[];
  boxes: HostBox[];
  peers: HostBox[];
  /** The relations each bundle stands for. */
  members: Map<string, BundleMember[]>;
  /** The region (frame, chip or SHARED) of every key drawn. */
  regionOfKey: Map<string, string>;
  /** Cross-region edges expanded when a specific host or service is selected. */
  expandedEdgeIds: Set<string>;
  /** Stale or empty hosts moved out of the main grid into the bottom dock. */
  dockHosts: TopoNode[];
  /** Multi-host / unattached nodes moved into the bottom dock. */
  dockShared: TopoNode[];
  /** Direct non-host component relations for hover/select curve rendering. */
  directRelations: DirectRelation[];
  /** Maps hidden component node id -> `+N` button anchor key (`more|<boxKey>|<section>`). */
  hiddenSectionOfNode: Map<number, string>;
  /** Maps component node id -> section id (`<boxKey>|<section>`) for auto-expanding on search/select. */
  sectionKeyOfNode: Map<number, string>;
}

/** Relations that carry traffic, drawn as calls; the rest says where something is. */
const traffic = new Set<Relation>(['calls', 'depends_on', 'talks_to']);
const maxExpandedCrossEdges = 14;

function familyOf(edge: TopoEdge, member: boolean): EdgeFamily {
  if (member || traffic.has(edge.relation)) return member ? 'member' : 'flow';
  if (edge.relation === 'connects') return 'link';
  if (edge.relation === 'monitors') return 'watch';
  return 'deploy';
}

const worse = (a: NodeStatus, b: NodeStatus) => (severity[b] > severity[a] ? b : a);
const liveStatus = (node: TopoNode): NodeStatus => (goneState(node.presence?.state) ? 'ok' : node.status);
const hostHealth = (host: TopoNode): NodeStatus => {
  const h = host.host?.health;
  if (h === 'ok' || h === 'warn' || h === 'bad' || h === 'unknown') return h;
  return liveStatus(host);
};
const compareText = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);

/**
 * The Host Card Map (`infra` view): offline nodes are filtered out up front; `same_machine_as`
 * hosts fold into their parent host's `k8s` section; stale or empty hosts and multi-host/unattached
 * components move into the bottom dock; cross-host aggregate lines stay hidden by default unless
 * `showCrossLinks` or single-host `scope` is active.
 */
export function buildHostView(
  nodes: TopoNode[],
  edges: TopoEdge[],
  collapsed: Set<Layer>,
  scope: number | null,
  options: HostViewOptions = {},
): HostView {
  const {
    hideOffline = true,
    showCrossLinks = false,
    expandedNodeId = null,
    expandedSections,
    qpsByKey,
  } = options;

  // Step 1: filter offline components & edges up front so grids never keep empty holes.
  const activeNodes = hideOffline
    ? nodes.filter(node => node.kind === 'host' || !goneState(node.presence?.state))
    : nodes;
  const activeIdSet = new Set(activeNodes.map(node => node.id));
  const activeEdges = hideOffline
    ? edges.filter(edge => activeIdSet.has(edge.from) && activeIdSet.has(edge.to) && !goneState(edge.presence?.state))
    : edges;

  const byId = new Map(activeNodes.map(node => [node.id, node]));
  const allHosts = activeNodes.filter(node => node.kind === 'host');
  const hostById = new Map(allHosts.map(host => [host.id, host]));

  // Step 2: resolve `same_machine_as` chains to the representative physical host.
  const foldedInto = new Map<number, number>();
  for (const host of allHosts) {
    if (!host.same_machine_as || !hostById.has(host.same_machine_as)) continue;
    let cur = host.same_machine_as;
    const seen = new Set<number>([host.id]);
    while (cur && !seen.has(cur)) {
      seen.add(cur);
      const next = hostById.get(cur)?.same_machine_as;
      if (next && hostById.has(next)) cur = next;
      else break;
    }
    if (cur !== host.id && hostById.has(cur)) {
      foldedInto.set(host.id, cur);
    }
  }
  const resolveHost = (id: number) => foldedInto.get(id) ?? id;
  const foldedChildrenOf = new Map<number, TopoNode[]>();
  for (const [childId, parentId] of foldedInto) {
    const child = hostById.get(childId);
    if (!child) continue;
    const list = foldedChildrenOf.get(parentId);
    if (list) list.push(child);
    else foldedChildrenOf.set(parentId, [child]);
  }

  const focus = scope !== null && hostById.has(scope) ? resolveHost(scope) : null;

  // Step 3: map components onto physical hosts & sections.
  const nodeHosts = hostsByNode(activeNodes, activeEdges);
  const home = new Map<number, number | null>();
  const componentSection = new Map<number, { section: HostSectionKey; sourceHost?: TopoNode }>();

  for (const node of activeNodes) {
    if (node.kind === 'host') {
      home.set(node.id, resolveHost(node.id));
      continue;
    }
    if (outsideKinds.has(node.kind)) {
      home.set(node.id, null);
      continue;
    }
    const rawHosts = nodeHosts.get(node.id) ?? new Set<number>();
    const physHosts = new Set<number>();
    for (const h of rawHosts) physHosts.add(resolveHost(h));
    if (physHosts.size === 1) {
      const parentId = [...physHosts][0];
      home.set(node.id, parentId);
      if (!rawHosts.has(parentId)) {
        const sourceId = [...rawHosts].find(h => foldedInto.get(h) === parentId);
        componentSection.set(node.id, {
          section: 'k8s',
          sourceHost: sourceId !== undefined ? hostById.get(sourceId) : undefined,
        });
      } else {
        componentSection.set(node.id, { section: sectionOfKind(node.kind) });
      }
    } else {
      home.set(node.id, null);
    }
  }

  // Group components by physical host id -> section key -> nodes.
  const componentsByHost = new Map<number, Map<HostSectionKey, TopoNode[]>>();
  const k8sSourcesByHost = new Map<number, Map<number, TopoNode>>();
  const unassignedNodes: TopoNode[] = [];
  for (const node of activeNodes) {
    if (node.kind === 'host') continue;
    const parentId = home.get(node.id) ?? null;
    if (parentId === null) {
      unassignedNodes.push(node);
      continue;
    }
    const meta = componentSection.get(node.id) ?? { section: sectionOfKind(node.kind) };
    let secMap = componentsByHost.get(parentId);
    if (!secMap) {
      secMap = new Map();
      componentsByHost.set(parentId, secMap);
    }
    const list = secMap.get(meta.section);
    if (list) list.push(node);
    else secMap.set(meta.section, [node]);
    if (meta.section === 'k8s' && meta.sourceHost) {
      let srcMap = k8sSourcesByHost.get(parentId);
      if (!srcMap) {
        srcMap = new Map();
        k8sSourcesByHost.set(parentId, srcMap);
      }
      srcMap.set(meta.sourceHost.id, meta.sourceHost);
    }
  }

  // Step 4: partition top-level hosts into active grid cards vs bottom dock (or peers in focus mode).
  const topHosts = allHosts.filter(host => !foldedInto.has(host.id));
  const hasNonHostNodes = activeNodes.some(node => node.kind !== 'host');
  const activeHosts: TopoNode[] = [];
  const peerHosts: TopoNode[] = [];
  const dockHosts: TopoNode[] = [];

  const countComponents = (hostId: number) => {
    const secMap = componentsByHost.get(hostId);
    if (!secMap) return 0;
    let total = 0;
    for (const list of secMap.values()) total += list.length;
    return total;
  };

  for (const host of topHosts) {
    if (focus !== null) {
      if (host.id === focus) activeHosts.push(host);
      else peerHosts.push(host);
      continue;
    }
    const compCount = countComponents(host.id);
    const isStale = Boolean(host.host?.stale) || (hideOffline && goneState(host.presence?.state));
    const isEmpty = hasNonHostNodes && compCount === 0;
    if (isStale || isEmpty) dockHosts.push(host);
    else activeHosts.push(host);
  }

  // Folded hosts that carry 0 components into their parent and are stale also belong in the dock for inspection.
  if (focus === null) {
    for (const [childId, parentId] of foldedInto) {
      const child = hostById.get(childId);
      if (!child) continue;
      const contributed = (k8sSourcesByHost.get(parentId)?.has(childId) ?? false);
      const isStale = Boolean(child.host?.stale) || (hideOffline && goneState(child.presence?.state));
      if (!contributed && isStale) dockHosts.push(child);
    }
  }

  const activeHostIds = new Set(activeHosts.map(h => h.id));

  // Step 5: sort components inside each section (abnormal first, then QPS desc, then name) and cap at MAX_SECTION_ITEMS.
  const sortComponents = (a: TopoNode, b: TopoNode) => {
    const sa = severity[liveStatus(a)];
    const sb = severity[liveStatus(b)];
    if (sb !== sa) return sb - sa;
    if (qpsByKey && qpsByKey.size > 0) {
      const qa = qpsByKey.get(String(a.id)) ?? -1;
      const qb = qpsByKey.get(String(b.id)) ?? -1;
      if (qa !== qb) return qb - qa;
    }
    return compareText(a.name, b.name) || a.id - b.id;
  };

  const keyById = new Map<number, string>();
  const layerOfKey = new Map<string, Layer>();
  const foldKey = new Map<string, string>();
  const regionOfKey = new Map<string, string>();
  const itemByKey = new Map<string, HostItem>();
  const hiddenSectionOfNode = new Map<number, string>();
  const sectionKeyOfNode = new Map<number, string>();
  const sectionsByHost = new Map<number, HostSection[]>();

  for (const host of activeHosts) {
    const key = boxKey(host.id);
    keyById.set(host.id, key);
    regionOfKey.set(key, key);
    for (const child of foldedChildrenOf.get(host.id) ?? []) {
      if (!dockHosts.some(d => d.id === child.id)) keyById.set(child.id, key);
    }

    const secMap = componentsByHost.get(host.id);
    const sections: HostSection[] = [];
    for (const secKey of sectionOrder) {
      const raw = secMap?.get(secKey);
      if (!raw || raw.length === 0) continue;
      const sorted = [...raw].sort(sortComponents);
      const layer = sectionLayer[secKey];
      const sectionId = `${key}|${secKey}`;
      const expanded = Boolean(expandedSections?.has(sectionId));
      const fold = !expanded && sorted.length > MAX_SECTION_ITEMS + 1;
      const shown = fold ? sorted.slice(0, MAX_SECTION_ITEMS) : sorted;
      const hidden = fold ? sorted.slice(MAX_SECTION_ITEMS) : [];
      const sourceHosts = secKey === 'k8s'
        ? [...(k8sSourcesByHost.get(host.id)?.values() ?? [])].sort((a, b) => compareText(a.name, b.name) || a.id - b.id)
        : undefined;
      sections.push({ key: secKey, layer, total: sorted.length, shown, hidden, expanded, sourceHosts });

      const group = sectionGroupKey(secKey, key);
      const isCollapsed = collapsed.has(layer);
      for (const node of sorted) {
        sectionKeyOfNode.set(node.id, sectionId);
        regionOfKey.set(String(node.id), key);
      }

      if (isCollapsed) {
        if (!itemByKey.has(group)) {
          itemByKey.set(group, { key: group, layer, section: secKey, order: 0, kind: '', name: '', region: key });
          regionOfKey.set(group, key);
          layerOfKey.set(group, layer);
        }
        for (const node of sorted) keyById.set(node.id, group);
      } else {
        shown.forEach((node, idx) => {
          const itemKey = String(node.id);
          keyById.set(node.id, itemKey);
          layerOfKey.set(itemKey, layer);
          foldKey.set(itemKey, group);
          itemByKey.set(itemKey, {
            key: itemKey,
            layer,
            section: secKey,
            order: idx,
            kind: node.kind,
            subtype: node.subtype,
            name: node.name,
            region: key,
          });
        });
        const moreKey = `more|${key}|${secKey}`;
        for (const node of hidden) {
          keyById.set(node.id, String(node.id));
          hiddenSectionOfNode.set(node.id, moreKey);
        }
      }
    }
    sectionsByHost.set(host.id, sections);
  }

  for (const peer of peerHosts) {
    const key = peerKey(peer.id);
    keyById.set(peer.id, key);
    regionOfKey.set(key, key);
    for (const child of foldedChildrenOf.get(peer.id) ?? []) keyById.set(child.id, key);
    const secMap = componentsByHost.get(peer.id);
    if (secMap) {
      for (const list of secMap.values()) {
        for (const node of list) keyById.set(node.id, key);
      }
    }
  }

  // Step 6: unassigned / multi-host nodes go to bottom dock when active hosts exist (unless single-host focus).
  const dockShared: TopoNode[] = [];
  const putSharedOnCanvas = focus !== null || activeHosts.length === 0;
  for (const node of [...unassignedNodes].sort(sortComponents)) {
    if (!putSharedOnCanvas) {
      dockShared.push(node);
      continue;
    }
    const group = sectionGroupKey(node.layer, SHARED);
    const itemKey = collapsed.has(node.layer) ? group : String(node.id);
    keyById.set(node.id, itemKey);
    regionOfKey.set(itemKey, SHARED);
    layerOfKey.set(itemKey, node.layer);
    if (itemKey === group) {
      if (!itemByKey.has(group)) itemByKey.set(group, { key: group, layer: node.layer, kind: '', name: '', region: SHARED });
    } else {
      foldKey.set(itemKey, group);
      itemByKey.set(itemKey, { key: itemKey, layer: node.layer, kind: node.kind, subtype: node.subtype, name: node.name, region: SHARED });
    }
  }

  // Step 7: direct component relations (for hover / select curves in Canvas).
  const ways = new Set(entries(byId, activeEdges));
  const directMap = new Map<string, DirectRelation>();
  interface Pending { source: string; target: string; family: EdgeFamily; edge: TopoEdge; from: number; to: number }
  const pending: Pending[] = [];

  for (const edge of activeEdges) {
    let fromId = edge.from;
    let toId = edge.to;
    const toApp = edge.relation === 'belongs_to' && byId.get(edge.to)?.kind === 'application';
    if (toApp) {
      if (!ways.has(edge)) continue;
      [fromId, toId] = [toId, fromId];
    }
    if (fromId === toId) continue;
    const family = familyOf(edge, toApp);
    const fromNode = byId.get(fromId);
    const toNode = byId.get(toId);
    if (fromNode && toNode && fromNode.kind !== 'host' && toNode.kind !== 'host') {
      const kind: LinkKind = family === 'member' ? 'member' : edge.relation === 'calls' ? 'call' : 'dep';
      const relKey = `${fromId}|${toId}|${family}`;
      const existing = directMap.get(relKey);
      if (existing) existing.edgeIds.push(edge.id);
      else directMap.set(relKey, { id: relKey, fromId, toId, family, kind, edgeIds: [edge.id] });
    }

    const source = keyById.get(fromId);
    const target = keyById.get(toId);
    if (source === undefined || target === undefined || source === target) continue;
    const sourceRegion = regionOfKey.get(source);
    const targetRegion = regionOfKey.get(target);
    if (source === targetRegion || target === sourceRegion) continue;
    pending.push({ source, target, family, edge, from: fromId, to: toId });
  }
  const directRelations = [...directMap.values()];

  // In single-host scope, filter canvas keys & pending edges down to what touches `focus`.
  const local = (key: string) => focus !== null && regionOfKey.get(key) === boxKey(focus);
  const kept = focus === null
    ? (showCrossLinks ? pending : [])
    : pending.filter(item => local(item.source) || local(item.target));

  const visible = new Set<string>();
  if (focus !== null) {
    for (const [key, region] of regionOfKey) if (region === boxKey(focus)) visible.add(key);
    for (const item of kept) {
      visible.add(item.source);
      visible.add(item.target);
    }
    for (const [id, key] of keyById) if (!visible.has(key)) keyById.delete(id);
  }
  const shows = (key: string) => focus === null || visible.has(key);

  const anchor = (key: string) => regionOfKey.get(key) ?? key;

  const expandedPairs = new Set<string>();
  const selKey = expandedNodeId !== null ? keyById.get(expandedNodeId) : undefined;
  const selIsBox = Boolean(selKey?.startsWith('box-'));
  if (selKey && (focus !== null || showCrossLinks)) {
    const touched = new Set<string>();
    for (const item of kept) {
      const a = anchor(item.source);
      const b = anchor(item.target);
      if (a === b || regionOfKey.get(item.source) === regionOfKey.get(item.target)) continue;
      const touches = selIsBox
        ? regionOfKey.get(item.source) === selKey || regionOfKey.get(item.target) === selKey
        : item.source === selKey || item.target === selKey;
      if (touches) touched.add(`${item.source}|${item.target}|${item.family}`);
    }
    if (touched.size > 0 && touched.size <= maxExpandedCrossEdges) {
      for (const pair of touched) expandedPairs.add(pair);
    }
  }

  const merged = new Map<string, DrawnEdge>();
  const members = new Map<string, BundleMember[]>();
  const inner = new Map<string, [Set<string>, Set<string>]>();
  const expandedEdgeIds = new Set<string>();

  for (const item of kept) {
    const a = anchor(item.source);
    const b = anchor(item.target);
    const sameRegion = a === b || regionOfKey.get(item.source) === regionOfKey.get(item.target);
    if (sameRegion) {
      if (!selKey) continue;
      const revealedIntra = selIsBox
        ? regionOfKey.get(item.source) === selKey && regionOfKey.get(item.target) === selKey
        : item.source === selKey || item.target === selKey;
      if (!revealedIntra) continue;
      let { source, target } = item;
      if (item.family === 'link' && source > target) [source, target] = [target, source];
      const id = `${source}|${target}|${item.family}`;
      const kind = item.family === 'member' ? 'member' : item.edge.relation === 'calls' ? 'call' : 'dep';
      const found = merged.get(id);
      if (found) found.ids.push(item.edge.id);
      else merged.set(id, { id, source, target, family: item.family, kind, ids: [item.edge.id] });
      expandedEdgeIds.add(id);
      continue;
    }

    const isExpanded = expandedPairs.has(`${item.source}|${item.target}|${item.family}`);
    if (isExpanded) {
      let { source, target } = item;
      if (item.family === 'link' && source > target) [source, target] = [target, source];
      const id = `expanded|${source}|${target}|${item.family}`;
      const kind = item.family === 'member' ? 'member' : item.edge.relation === 'calls' ? 'call' : 'dep';
      const found = merged.get(id);
      if (found) found.ids.push(item.edge.id);
      else merged.set(id, { id, source, target, family: item.family, kind, ids: [item.edge.id] });
      expandedEdgeIds.add(id);
      continue;
    }

    const touchesSharedDeploy = item.family === 'deploy' && ((a === SHARED && b.startsWith('box-')) || (b === SHARED && a.startsWith('box-')));
    if (touchesSharedDeploy) continue;

    const [first, second] = a < b ? [a, b] : [b, a];
    const id = `bundle|${first}|${second}`;
    const found = merged.get(id);
    const forward = a === first;
    if (found) {
      found.ids.push(item.edge.id);
      if (item.family === 'flow' || item.family === 'member') found.kind = 'call';
    } else merged.set(id, { id, source: first, target: second, family: 'bundle', kind: item.family === 'flow' || item.family === 'member' ? 'call' : 'dep', ids: [item.edge.id] });
    const list = members.get(id) ?? [];
    const existing = list.find(member => member.from === item.from && member.to === item.to && member.relation === item.edge.relation);
    if (existing) existing.ids.push(item.edge.id);
    else list.push({ from: item.from, to: item.to, relation: item.edge.relation, ids: [item.edge.id] });
    members.set(id, list);
    const ends = inner.get(id) ?? [new Set<string>(), new Set<string>()];
    ends[0].add(forward ? item.source : item.target);
    ends[1].add(forward ? item.target : item.source);
    inner.set(id, ends);
    const bundle = merged.get(id)!;
    bundle.forward = (bundle.forward ?? 0) + (forward ? 1 : 0);
    bundle.backward = (bundle.backward ?? 0) + (forward ? 0 : 1);
  }
  const drawn = [...merged.values()];

  const items = [...itemByKey.values()].filter(item => shows(item.key));
  const links: HostLink[] = drawn.map(edge => {
    const bundle = edge.family === 'bundle';
    const flows = edge.family === 'flow' || edge.family === 'member' || (bundle && edge.kind === 'call');
    const ends = inner.get(edge.id);
    return {
      id: edge.id,
      source: edge.source,
      target: edge.target,
      traffic: flows,
      count: bundle ? (members.get(edge.id) ?? []).length : 1,
      forward: flows && (!bundle || (edge.forward ?? 0) > 0),
      backward: flows && bundle && (edge.backward ?? 0) > 0,
      inner: ends ? [[...ends[0]], [...ends[1]]] : undefined,
      expanded: expandedEdgeIds.has(edge.id),
    };
  });

  // Shared multi-host nodes mapped back to each host frame in legacy/single-host scope.
  const sharedByHost = new Map<number, TopoNode[]>();
  if (putSharedOnCanvas) {
    for (const node of unassignedNodes) {
      if (node.kind === 'application') continue;
      const hs = nodeHosts.get(node.id);
      if (!hs || hs.size === 0) continue;
      for (const rawHostId of hs) {
        const hostId = resolveHost(rawHostId);
        if (!activeHostIds.has(hostId)) continue;
        const list = sharedByHost.get(hostId);
        if (list) list.push(node);
        else sharedByHost.set(hostId, [node]);
      }
    }
    for (const list of sharedByHost.values()) list.sort(sortComponents);
  }

  // Build active host boxes (fault/abnormal first, then component count desc, then name) and peer chips.
  const boxes: HostBox[] = [];
  const peers: HostBox[] = [];
  const touched = new Map<string, Set<number>>();
  for (const [id, list] of members) {
    if (!id.includes('peer-')) continue;
    for (const member of list) for (const end of [member.from, member.to]) {
      const key = keyById.get(end);
      if (key?.startsWith('peer-')) touched.set(key, (touched.get(key) ?? new Set()).add(end));
    }
  }

  for (const host of activeHosts) {
    const key = boxKey(host.id);
    const sections = sectionsByHost.get(host.id) ?? [];
    let count = 0;
    let abnormalCount = 0;
    let insideStatus: NodeStatus = 'ok';
    for (const sec of sections) {
      count += sec.total;
      for (const n of sec.shown) {
        const st = liveStatus(n);
        if (st === 'bad' || st === 'warn') abnormalCount += 1;
        insideStatus = worse(insideStatus, st);
      }
      for (const n of sec.hidden) {
        const st = liveStatus(n);
        if (st === 'bad' || st === 'warn') abnormalCount += 1;
        insideStatus = worse(insideStatus, st);
      }
    }
    if (count === 0 && host.counts) abnormalCount = host.counts.abnormal;
    const sharedNodes = sharedByHost.get(host.id) ?? [];
    const status = worse(insideStatus, hostHealth(host));
    boxes.push({
      key,
      host,
      count,
      sharedNodes,
      empty: count === 0 && sharedNodes.length === 0,
      status,
      sections,
      abnormalCount,
      foldedHosts: foldedChildrenOf.get(host.id) ?? [],
    });
    layerOfKey.set(key, 'device');
  }

  boxes.sort((a, b) =>
    severity[b.status] - severity[a.status]
    || b.abnormalCount - a.abnormalCount
    || b.count - a.count
    || compareText(a.host.name, b.host.name)
    || a.host.id - b.host.id,
  );

  for (const peer of peerHosts.sort((a, b) => compareText(a.name, b.name) || a.id - b.id)) {
    const key = peerKey(peer.id);
    if (!shows(key)) continue;
    const secMap = componentsByHost.get(peer.id);
    let insideStatus: NodeStatus = 'ok';
    let abnormalCount = 0;
    if (secMap) {
      for (const list of secMap.values()) {
        for (const n of list) {
          const st = liveStatus(n);
          if (st === 'bad' || st === 'warn') abnormalCount += 1;
          insideStatus = worse(insideStatus, st);
        }
      }
    }
    const status = worse(insideStatus, hostHealth(peer));
    peers.push({
      key,
      host: peer,
      count: touched.get(key)?.size ?? 0,
      sharedNodes: [],
      empty: false,
      status,
      sections: [],
      abnormalCount,
      foldedHosts: foldedChildrenOf.get(peer.id) ?? [],
    });
    layerOfKey.set(key, 'device');
  }

  dockHosts.sort((a, b) => compareText(a.name, b.name) || a.id - b.id);
  dockShared.sort(sortComponents);

  return {
    keyById,
    layerOfKey,
    foldKey,
    items,
    links,
    drawn,
    boxes,
    peers,
    members,
    regionOfKey,
    expandedEdgeIds,
    dockHosts,
    dockShared,
    directRelations,
    hiddenSectionOfNode,
    sectionKeyOfNode,
  };
}
