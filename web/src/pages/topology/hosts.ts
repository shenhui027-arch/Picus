import type { Layer, NodeStatus, Relation, TopoEdge, TopoNode } from './api';
import { goneState, severity } from './labels';
import { SHARED, type HostItem, type HostLink } from './layout';
import { entries, type DrawnEdge, type EdgeFamily } from './view';

/** Kinds that belong to no single machine: they sit outside every host's frame. */
const outsideKinds = new Set(['host', 'external', 'network_device', 'cluster']);

/** The `@host` part of an instance's name (`mysql@db-01:3306`, `node_exporter@db-01`). */
const hostSuffix = /@([^@:]+)(?::\d+)?$/;

/**
 * The machine each node is drawn on, from the graph alone. A node runs on the hosts it `runs_on`
 * (through its container, when containers are shown) or `belongs_to` directly; a process or an
 * instance without either names its host after an `@`; a logical node (a cluster, an application)
 * lives where all its members live. Exactly one machine puts the node in that machine's frame;
 * none or several (a service spread over hosts, an external system, a switch) leave it outside.
 * A host maps to itself.
 */
export function homes(nodes: TopoNode[], edges: TopoEdge[]): Map<number, number | null> {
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
  const home = new Map<number, number | null>();
  for (const node of nodes) {
    if (node.kind === 'host') home.set(node.id, node.id);
    else if (outsideKinds.has(node.kind)) home.set(node.id, null);
    else {
      const hosts = hostsOf(node.id);
      home.set(node.id, hosts.size === 1 ? [...hosts][0] : null);
    }
  }
  return home;
}

const boxKey = (host: number) => `box-${host}`;
const peerKey = (host: number) => `peer-${host}`;
const regionGroupKey = (layer: Layer, region: string) => `group-${layer}@${region}`;

/** A machine's frame (or, looking at one machine, another machine folded into a chip). */
export interface HostBox {
  key: string;
  host: TopoNode;
  /** Nodes drawn inside (for a chip: the nodes of that machine the shown one talks to). */
  count: number;
  /** The worst health inside, the machine's own included; what is gone does not count. */
  status: NodeStatus;
}

/** One relation inside a bundle between two frames, for the bundle's tooltip. */
export interface BundleMember {
  from: number;
  to: number;
  relation: Relation;
  ids: string[];
}

interface HostView {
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
}

/** Relations that carry traffic, drawn as calls; the rest says where something is. */
const traffic = new Set<Relation>(['calls', 'depends_on', 'talks_to']);

function familyOf(edge: TopoEdge, member: boolean): EdgeFamily {
  if (member || traffic.has(edge.relation)) return member ? 'member' : 'flow';
  if (edge.relation === 'connects') return 'link';
  if (edge.relation === 'monitors') return 'watch';
  return 'deploy';
}

const worse = (a: NodeStatus, b: NodeStatus) => (severity[b] > severity[a] ? b : a);
const liveStatus = (node: TopoNode): NodeStatus => (goneState(node.presence?.state) ? 'ok' : node.status);

/**
 * The layered view: every machine is a frame holding what runs on it, layer by layer; what runs on
 * no single machine sits in a column of its own. Lines inside a frame are drawn one by one; lines
 * between two frames (or a frame and an outside node) merge into one bundle per pair, which keeps
 * the ids of every relation it stands for, so highlights and hiding work on it like on any line.
 * Looking at one machine (`scope`), only its frame opens: the other machines it talks to fold into
 * chips, and outside nodes stay only when they are linked to it.
 */
export function buildHostView(nodes: TopoNode[], edges: TopoEdge[], collapsed: Set<Layer>, scope: number | null): HostView {
  const home = homes(nodes, edges);
  const byId = new Map(nodes.map(node => [node.id, node]));
  const hosts = nodes.filter(node => node.kind === 'host');
  const focus = scope !== null && hosts.some(host => host.id === scope) ? scope : null;

  const keyById = new Map<number, string>();
  const layerOfKey = new Map<string, Layer>();
  const foldKey = new Map<string, string>();
  const regionOfKey = new Map<string, string>();
  const itemByKey = new Map<string, HostItem>();
  for (const host of hosts) {
    const key = focus === null || host.id === focus ? boxKey(host.id) : peerKey(host.id);
    keyById.set(host.id, key);
    regionOfKey.set(key, key);
  }
  for (const node of nodes) {
    if (node.kind === 'host') continue;
    const host = home.get(node.id) ?? null;
    if (focus !== null && host !== null && host !== focus) {
      keyById.set(node.id, peerKey(host));
      continue;
    }
    const region = host === null ? SHARED : boxKey(host);
    const group = regionGroupKey(node.layer, region);
    const key = collapsed.has(node.layer) ? group : String(node.id);
    keyById.set(node.id, key);
    regionOfKey.set(key, region);
    layerOfKey.set(key, node.layer);
    if (key === group) {
      if (!itemByKey.has(key)) itemByKey.set(key, { key, layer: node.layer, kind: '', name: '', region });
    } else {
      foldKey.set(key, group);
      itemByKey.set(key, { key, layer: node.layer, kind: node.kind, name: node.name, region });
    }
  }

  // Applications point at the services they are entered by, as in the call flow.
  const ways = new Set(entries(byId, edges));
  interface Pending { source: string; target: string; family: EdgeFamily; edge: TopoEdge; from: number; to: number }
  const pending: Pending[] = [];
  for (const edge of edges) {
    let source = keyById.get(edge.from);
    let target = keyById.get(edge.to);
    let [from, to] = [edge.from, edge.to];
    const toApp = edge.relation === 'belongs_to' && byId.get(edge.to)?.kind === 'application';
    if (toApp) {
      if (!ways.has(edge)) continue;
      [source, target, from, to] = [target, source, to, from];
    }
    if (source === undefined || target === undefined || source === target) continue;
    const sourceRegion = regionOfKey.get(source);
    const targetRegion = regionOfKey.get(target);
    // A frame's own contents need no line to it: being inside says so.
    if (source === targetRegion || target === sourceRegion) continue;
    pending.push({ source, target, family: familyOf(edge, toApp), edge, from, to });
  }

  // Looking at one machine: only what touches it.
  const local = (key: string) => focus !== null && regionOfKey.get(key) === boxKey(focus);
  const kept = focus === null ? pending : pending.filter(item => local(item.source) || local(item.target));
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

  // Lines inside one region, merged per pair and family; lines across regions, one bundle per pair of ends.
  const merged = new Map<string, DrawnEdge>();
  const members = new Map<string, BundleMember[]>();
  const inner = new Map<string, [Set<string>, Set<string>]>();
  const anchor = (key: string) => {
    const region = regionOfKey.get(key) ?? key;
    return region === SHARED ? key : region;
  };
  for (const item of kept) {
    const a = anchor(item.source);
    const b = anchor(item.target);
    if (a === b || regionOfKey.get(item.source) === regionOfKey.get(item.target)) {
      let { source, target } = item;
      if (item.family === 'link' && source > target) [source, target] = [target, source];
      const id = `${source}|${target}|${item.family}`;
      const kind = item.family === 'member' ? 'member' : item.edge.relation === 'calls' ? 'call' : 'dep';
      const found = merged.get(id);
      if (found) found.ids.push(item.edge.id);
      else merged.set(id, { id, source, target, family: item.family, kind, ids: [item.edge.id] });
      continue;
    }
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
  // Only traffic carries an arrowhead: where something runs, or a cable, has no direction worth a mark.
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
    };
  });

  // Frames and chips with their counts and worst health.
  const boxes: HostBox[] = [];
  const peers: HostBox[] = [];
  const byRegion = new Map<string, { count: number; status: NodeStatus }>();
  for (const node of nodes) {
    const key = keyById.get(node.id);
    if (key === undefined || node.kind === 'host') continue;
    const region = key.startsWith('peer-') ? key : regionOfKey.get(key);
    if (!region) continue;
    const entry = byRegion.get(region) ?? { count: 0, status: 'ok' as NodeStatus };
    entry.count += 1;
    entry.status = worse(entry.status, liveStatus(node));
    byRegion.set(region, entry);
  }
  // A chip counts the machine's nodes this one talks to, not all of them.
  const touched = new Map<string, Set<number>>();
  for (const [id, list] of members) {
    if (!id.includes('peer-')) continue;
    for (const member of list) for (const end of [member.from, member.to]) {
      const key = keyById.get(end);
      if (key?.startsWith('peer-')) touched.set(key, (touched.get(key) ?? new Set()).add(end));
    }
  }
  const compare = (a: TopoNode, b: TopoNode) => (a.name < b.name ? -1 : a.name > b.name ? 1 : a.id - b.id);
  for (const host of [...hosts].sort(compare)) {
    const key = keyById.get(host.id);
    if (key === undefined) continue;
    const inside = byRegion.get(key) ?? { count: 0, status: 'ok' as NodeStatus };
    const box: HostBox = { key, host, count: key.startsWith('peer-') ? (touched.get(key)?.size ?? 0) : inside.count, status: worse(inside.status, liveStatus(host)) };
    if (key.startsWith('peer-')) peers.push(box);
    else boxes.push(box);
    layerOfKey.set(key, 'device');
  }
  return { keyById, layerOfKey, foldKey, items, links, drawn, boxes, peers, members, regionOfKey };
}
