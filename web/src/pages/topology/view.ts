import type { Layer, NodeKind, Relation, TopoEdge, TopoNode } from './api';
import type { LayoutItem, LinkKind } from './layout';

/** The two ways to look at the topology: who calls whom, and what runs where. */
export type ViewMode = 'flow' | 'infra';

/** The kinds the call flow shows; machines, containers, workloads and clusters belong to the deployment view. */
const flowKinds = new Set<NodeKind>(['application', 'service', 'process', 'middleware', 'external']);

/**
 * The relations each view draws. An application's services are drawn in the call flow too: they
 * are its way in. The layered view draws calls as well as what runs where; what collects what
 * (`monitors`) only on request, in either view.
 */
const viewRelations: Record<ViewMode, Set<Relation>> = {
  flow: new Set(['calls', 'depends_on', 'talks_to', 'belongs_to']),
  infra: new Set(['calls', 'depends_on', 'runs_on', 'belongs_to', 'connects', 'talks_to']),
};

/**
 * The part of the graph a view shows. Without `monitors`, a node the view would link by `monitors`
 * alone (a collector, an exporter only scraped) goes with those lines: it would be left standing on
 * its own. A node with no line at all stays.
 */
export function viewGraph(mode: ViewMode, nodes: TopoNode[], edges: TopoEdge[], monitors = false): { nodes: TopoNode[]; edges: TopoEdge[] } {
  let shown = mode === 'flow' ? nodes.filter(node => flowKinds.has(node.kind)) : nodes;
  const ids = new Set(shown.map(node => node.id));
  const between = edges.filter(edge => ids.has(edge.from) && ids.has(edge.to));
  const drawn = (edge: TopoEdge) => viewRelations[mode].has(edge.relation) || (monitors && edge.relation === 'monitors');
  if (!monitors) {
    const watched = new Set<number>();
    const other = new Set<number>();
    for (const edge of between) {
      const into = edge.relation === 'monitors' ? watched : viewRelations[mode].has(edge.relation) ? other : null;
      into?.add(edge.from).add(edge.to);
    }
    const alone = new Set([...watched].filter(id => !other.has(id)));
    if (alone.size) shown = shown.filter(node => !alone.has(node.id));
  }
  const kept = new Set(shown.map(node => node.id));
  return { nodes: shown, edges: between.filter(edge => drawn(edge) && kept.has(edge.from) && kept.has(edge.to)) };
}

/** Whether a view shows nodes of this kind. */
export function viewShows(mode: ViewMode, kind: NodeKind): boolean {
  return mode === 'infra' || flowKinds.has(kind);
}

/**
 * Splits a call-flow graph into the connected call topology (`mainNodes` / `mainEdges`) and
 * components with no observed service calls (`unobservedNodes`).
 *
 * Calls, service dependencies, manual edges, and TCP connections from services or proxies keep
 * their endpoints in the main graph. Other automatic TCP edges are left to the deployment view.
 * If there are no observed edges, dependencies within a middleware-only filter can still be shown.
 */
export function partitionFlowGraph(
  nodes: TopoNode[],
  edges: TopoEdge[],
  familyIcon?: (subtype: string) => string | undefined,
): { mainNodes: TopoNode[]; mainEdges: TopoEdge[]; unobservedNodes: TopoNode[] } {
  const byId = new Map(nodes.map(node => [node.id, node]));
  const isServiceOrigin = (kind: NodeKind | undefined) =>
    kind === 'service' || kind === 'application' || kind === 'process';
  const flowEdges = edges.filter(edge => {
    if (edge.relation !== 'talks_to' || edge.manual) return true;
    const from = byId.get(edge.from);
    return from !== undefined && (from.kind === 'service' || familyIcon?.(from.subtype) === 'proxy');
  });
  const isObservedCallEdge = (edge: TopoEdge) =>
    edge.relation === 'calls' ||
    edge.relation === 'talks_to' ||
    (edge.relation === 'depends_on' && (edge.manual || isServiceOrigin(byId.get(edge.from)?.kind)));

  const observed = flowEdges.filter(e => byId.has(e.from) && byId.has(e.to) && isObservedCallEdge(e));
  const activeIds = new Set<number>();

  if (observed.length > 0) {
    for (const edge of observed) {
      activeIds.add(edge.from);
      activeIds.add(edge.to);
    }
  } else {
    for (const edge of flowEdges) {
      if (!byId.has(edge.from) || !byId.has(edge.to)) continue;
      if (edge.relation === 'depends_on') {
        activeIds.add(edge.from);
        activeIds.add(edge.to);
      }
    }
  }

  for (const edge of edges) {
    if (edge.relation === 'belongs_to' && byId.get(edge.to)?.kind === 'application' && activeIds.has(edge.from)) {
      activeIds.add(edge.to);
    }
  }

  if (activeIds.size === 0) {
    return { mainNodes: nodes, mainEdges: flowEdges, unobservedNodes: [] };
  }

  return {
    mainNodes: nodes.filter(node => activeIds.has(node.id)),
    mainEdges: flowEdges.filter(edge => activeIds.has(edge.from) && activeIds.has(edge.to)),
    unobservedNodes: nodes.filter(node => !activeIds.has(node.id)),
  };
}

/** `bundle`: the layered view's merged lines between two machines' frames. */
export type EdgeFamily = 'flow' | 'member' | 'deploy' | 'link' | 'watch' | 'bundle';

/** An edge as drawn: rewired onto collapsed groups and de-duplicated, keeping the ids it stands for. */
export interface DrawnEdge {
  id: string;
  source: string;
  target: string;
  family: EdgeFamily;
  /** For the call flow's layout: a call, a dependency (every edge it stands for is one), or an application's way in. */
  kind: LinkKind;
  ids: string[];
  /** A bundle: how many of its relations run from its source to its target, and back. */
  forward?: number;
  backward?: number;
}

/** An application rendered as a swimlane/group container around its member services in the call flow. */
export interface AppGroupInfo {
  id: number;
  key: string;
  node: TopoNode;
  memberKeys: string[];
}

const groupKey = (layer: Layer) => `group-${layer}`;
export const appGroupKey = (id: number) => `app-${id}`;

/**
 * The services an application is entered by: those of its services that no other service of it
 * calls. In the layered view the application points at these; when every
 * service is called by another (a cycle), the first by name stands in.
 */
export function entries(nodes: Map<number, TopoNode>, edges: TopoEdge[]): TopoEdge[] {
  const members = new Map<number, TopoEdge[]>();
  for (const edge of edges) {
    if (edge.relation !== 'belongs_to' || nodes.get(edge.to)?.kind !== 'application' || nodes.get(edge.from)?.kind !== 'service') continue;
    members.set(edge.to, [...(members.get(edge.to) ?? []), edge]);
  }
  const appOf = new Map<number, Set<number>>();
  for (const [app, list] of members) for (const edge of list) appOf.set(edge.from, (appOf.get(edge.from) ?? new Set()).add(app));
  const calledWithin = new Set<string>();
  for (const edge of edges) {
    if (edge.relation !== 'calls') continue;
    for (const app of appOf.get(edge.from) ?? []) if (appOf.get(edge.to)?.has(app)) calledWithin.add(`${app}|${edge.to}`);
  }
  return [...members].flatMap(([app, list]) => {
    const open = list.filter(edge => !calledWithin.has(`${app}|${edge.from}`));
    if (open.length) return open;
    const name = (edge: TopoEdge) => nodes.get(edge.from)?.name ?? '';
    return [list.reduce((first, edge) => (name(edge) < name(first) ? edge : first))];
  });
}

/** Everything the canvas lays out for the call flow: the items, which canvas key each node is drawn as, the edges, and application swimlanes. */
export function buildView(nodes: TopoNode[], edges: TopoEdge[], collapsed: Set<Layer>) {
  const byId = new Map(nodes.map(node => [node.id, node]));
  const keyById = new Map<number, string>();
  const layerOfKey = new Map<string, Layer>();
  const foldKey = new Map<string, string>();
  const items: LayoutItem[] = [];
  const groupLayers = new Set<Layer>();

  // Group non-application nodes under their primary owning application (`belongs_to`).
  const appMembers = new Map<number, number[]>();
  const memberApp = new Map<number, number>();
  const appIds = new Set(nodes.filter(node => node.kind === 'application').map(node => node.id));
  const sortedBelongs = [...edges]
    .filter(edge => edge.relation === 'belongs_to' && appIds.has(edge.to) && byId.has(edge.from) && byId.get(edge.from)?.kind !== 'application')
    .sort((a, b) => a.to - b.to || a.from - b.from);
  for (const edge of sortedBelongs) {
    if (!memberApp.has(edge.from)) {
      memberApp.set(edge.from, edge.to);
      const list = appMembers.get(edge.to);
      if (list) list.push(edge.from);
      else appMembers.set(edge.to, [edge.from]);
    }
  }

  const appsCollapsed = collapsed.has('application');
  const hasNonAppNodes = nodes.some(node => node.kind !== 'application');
  const appGroups: AppGroupInfo[] = [];
  const swimlaneAppIds = new Set<number>();

  if (!appsCollapsed) {
    for (const node of nodes) {
      if (node.kind !== 'application') continue;
      const members = appMembers.get(node.id) ?? [];
      if (members.length === 0) continue;
      swimlaneAppIds.add(node.id);
      const key = appGroupKey(node.id);
      keyById.set(node.id, key);
      layerOfKey.set(key, 'application');
      appGroups.push({
        id: node.id,
        key,
        node,
        memberKeys: members.map(id => (collapsed.has(byId.get(id)!.layer) ? groupKey(byId.get(id)!.layer) : String(id))),
      });
    }
  }

  for (const node of nodes) {
    if (swimlaneAppIds.has(node.id)) continue;
    // When applications are collapsed and services exist, hide swimlane headers instead of rendering a standalone group box.
    if (node.kind === 'application' && appsCollapsed && hasNonAppNodes) continue;
    if (collapsed.has(node.layer)) {
      keyById.set(node.id, groupKey(node.layer));
      groupLayers.add(node.layer);
    } else {
      const key = String(node.id);
      const ownerAppId = memberApp.get(node.id);
      const appKey = ownerAppId !== undefined && swimlaneAppIds.has(ownerAppId) ? appGroupKey(ownerAppId) : undefined;
      keyById.set(node.id, key);
      layerOfKey.set(key, node.layer);
      foldKey.set(key, groupKey(node.layer));
      items.push({ key, layer: node.layer, kind: node.kind, name: node.name, appKey });
    }
  }
  for (const layer of groupLayers) {
    layerOfKey.set(groupKey(layer), layer);
    items.push({ key: groupKey(layer), layer, kind: '', name: '' });
  }

  const merged = new Map<string, DrawnEdge>();
  for (const edge of edges) {
    if (swimlaneAppIds.has(edge.from) || swimlaneAppIds.has(edge.to)) continue;
    if (edge.relation === 'belongs_to' && appIds.has(edge.to)) continue;
    const source = keyById.get(edge.from);
    const target = keyById.get(edge.to);
    if (source === undefined || target === undefined || source === target) continue;
    const family = edge.relation === 'belongs_to' ? 'deploy' : edge.relation === 'monitors' ? 'watch' : 'flow';
    const id = `${source}|${target}|${family}`;
    const kind: LinkKind = edge.relation === 'depends_on' || edge.relation === 'talks_to' ? 'dep' : 'call';
    const found = merged.get(id);
    if (found) {
      found.ids.push(edge.id);
      if (kind !== 'dep' && found.kind === 'dep') found.kind = kind;
    } else merged.set(id, { id, source, target, family, kind, ids: [edge.id] });
  }
  return { keyById, layerOfKey, foldKey, items, drawn: [...merged.values()], appGroups };
}
