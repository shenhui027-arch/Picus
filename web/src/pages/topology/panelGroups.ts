import type { ImpactItem, NodeDetail, NodeKind } from './api';

type Edge = NonNullable<NodeDetail['relations']>[number];
export type PeerBranch = { node: Edge['peer']; edges: Edge[] };

// Traffic edges can outlive the last observation. Keep both directions independent.
export function observationState(edge: Edge) {
  if (edge.presence.state === 'online' && !edge.manual && edge.sources?.length && edge.sources.every(s => s.stale)) {
    return 'unobserved';
  }
  return edge.presence.state;
}

// Edge direction and source identify evidence, not a second copy of the peer.
export function peerBranches(edges: Edge[]) {
  const peers = new Map<number, PeerBranch>();
  for (const edge of edges) {
    const branch = peers.get(edge.peer.id);
    if (branch) branch.edges.push(edge);
    else peers.set(edge.peer.id, { node: edge.peer, edges: [edge] });
  }
  return [...peers.values()];
}

// Keep API order. A missing or generic subtype is not evidence of a common component.
export function instanceGroups<T extends { node: { kind: NodeKind; id: number; subtype?: string } }>(rows: T[]) {
  const groups = new Map<string, T[]>();
  for (const row of rows) {
    const { kind, id, subtype } = row.node;
    const grouped = kind === 'middleware' && subtype && subtype !== 'unknown' && subtype !== 'database';
    const key = grouped ? `type:${subtype}` : `node:${id}`;
    const group = groups.get(key);
    if (group) group.push(row);
    else groups.set(key, [row]);
  }
  return [...groups];
}

// An owner can be absent from a bounded impact response. Never drop its resources.
export function impactTree(items: ImpactItem[]) {
  const services = new Set(items.filter(item => item.node.kind === 'service').map(item => item.node.id));
  const children = new Map<number, ImpactItem[]>();
  const roots = items.filter(item => {
    const owner = item.owner_service_id;
    if ((item.node.kind !== 'container' && item.node.kind !== 'process') || owner == null || !services.has(owner)) return true;
    const group = children.get(owner);
    if (group) group.push(item);
    else children.set(owner, [item]);
    return false;
  });
  return { groups: instanceGroups(roots), children };
}

// Show one complete route from the selected node to an affected service when possible.
// Never join nodes by display name. The server can omit intermediate nodes at its result limit.
export function impactPreview(items: ImpactItem[]) {
  const byId = new Map(items.map(item => [item.node.id, item.node]));
  const routes = items.filter(item => item.path.length >= 2 && item.path.length <= 4);
  const route = routes.sort((a, b) =>
    Number(b.node.kind === 'service') - Number(a.node.kind === 'service') || b.hops - a.hops,
  )[0];
  return route?.path.map((id, index) => ({ id, name: route.path_names[index], node: byId.get(id) })) ?? [];
}

// The graph and telemetry use the same service identity. An absent dimension means
// the empty label. An invalid one must never broaden a query to another service.
export function serviceIdentity({ node, links }: Pick<NodeDetail, 'node' | 'links'>) {
  if (node.kind !== 'service' || !links.service || links.service !== node.name) return;
  const { namespace = '', environment = '' } = node.attrs ?? {};
  if (typeof namespace !== 'string' || typeof environment !== 'string') return;
  return { service: links.service, namespace, environment };
}
