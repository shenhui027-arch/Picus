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

export const groupKey = (layer: Layer) => `group-${layer}`;

/**
 * The services an application is entered by: those of its services that no other service of it
 * calls. In the call flow the application points at these, so it heads its own chain; when every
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

/** Everything the canvas lays out for the call flow: the items, which canvas key each node is drawn as, and the edges. (The layered view: buildHostView.) */
export function buildView(nodes: TopoNode[], edges: TopoEdge[], collapsed: Set<Layer>) {
  const keyById = new Map<number, string>();
  const layerOfKey = new Map<string, Layer>();
  const foldKey = new Map<string, string>();
  const items: LayoutItem[] = [];
  const groupLayers = new Set<Layer>();
  for (const node of nodes) {
    if (collapsed.has(node.layer)) {
      keyById.set(node.id, groupKey(node.layer));
      groupLayers.add(node.layer);
    } else {
      keyById.set(node.id, String(node.id));
      layerOfKey.set(String(node.id), node.layer);
      foldKey.set(String(node.id), groupKey(node.layer));
      items.push({ key: String(node.id), layer: node.layer, kind: node.kind, name: node.name });
    }
  }
  for (const layer of groupLayers) {
    layerOfKey.set(groupKey(layer), layer);
    items.push({ key: groupKey(layer), layer, kind: '', name: '' });
  }

  // In the call flow an application's membership edge is drawn from the application to its entry services.
  const byId = new Map(nodes.map(node => [node.id, node]));
  const ways = new Set(entries(byId, edges));
  const merged = new Map<string, DrawnEdge>();
  for (const edge of edges) {
    let family: EdgeFamily;
    let source = keyById.get(edge.from);
    let target = keyById.get(edge.to);
    if (edge.relation === 'belongs_to' && byId.get(edge.to)?.kind !== 'application') family = 'deploy'; // a member of a middleware cluster
    else if (edge.relation === 'belongs_to') {
      if (!ways.has(edge)) continue;
      family = 'member';
      [source, target] = [target, source];
    } else family = edge.relation === 'monitors' ? 'watch' : 'flow';
    if (source === undefined || target === undefined || source === target) continue;
    const id = `${source}|${target}|${family}`;
    const kind: LinkKind = family === 'member' ? 'member' : edge.relation === 'depends_on' || edge.relation === 'talks_to' ? 'dep' : 'call';
    const found = merged.get(id);
    if (found) {
      found.ids.push(edge.id);
      if (kind !== 'dep' && found.kind === 'dep') found.kind = kind;
    } else merged.set(id, { id, source, target, family, kind, ids: [edge.id] });
  }
  return { keyById, layerOfKey, foldKey, items, drawn: [...merged.values()] };
}
