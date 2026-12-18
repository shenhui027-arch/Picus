import { expect, it } from 'vitest';
import type { ImpactItem, NodeDetail, NodeKind } from './api';
import { sampleGraph } from './testdata';
import { impactPreview, impactTree, instanceGroups, observationState, peerBranches, serviceIdentity } from './panelGroups';

it('keeps both directions and their individual evidence on one branch per peer', () => {
  const edge = (id: number, direction: 'in' | 'out', edgeId: number): NonNullable<NodeDetail['relations']>[number] => ({
    direction, relation: 'talks_to', from_port: '', to_port: '', manual: false, stale: false, edge_ids: [edgeId], sources: [],
    peer: { id, kind: 'middleware', subtype: 'redis', name: 'redis@redis:6379', status: 'unknown', stale: false, presence: 'online' },
    presence: { state: direction === 'out' ? 'pending' : 'online', since: null, last_seen_at: null, sources: [] },
  });
  const entries = [edge(64, 'in', 332), edge(149, 'in', 308), edge(64, 'out', 999)];
  const peers = peerBranches(entries);
  expect(peers.map(peer => peer.node.id)).toEqual([64, 149]);
  expect(peers[0].edges).toEqual([entries[0], entries[2]]);
  expect(instanceGroups(peers).map(([, rows]) => rows)).toEqual([peers]);
  const last = { source: 'tcp', via: '', reporter: '', last_seen_at: '2026-12-17T10:00:00Z', stale: true };
  expect(observationState({ ...entries[0], sources: [last] })).toBe('unobserved');
  expect(observationState({ ...entries[0], sources: [last, { ...last, stale: false }] })).toBe('online');
  expect(observationState({ ...entries[2], sources: [last] })).toBe('pending');
});

it('keeps unknown instances separate and nests only resources with an explicit, present service owner', () => {
  function item(id: number, kind: NodeKind, owner?: number): ImpactItem {
    return {
      node: { id, kind, name: 'same', status: 'unknown', stale: false }, owner_service_id: owner,
      hops: 1, via: 'runs_on', path: [1, id], path_names: ['root', 'same'], stale: false, redundant: false,
    };
  }
  const { groups, children } = impactTree([
    item(2, 'container', 6), item(3, 'middleware'), item(4, 'middleware'), item(5, 'process'),
    item(6, 'service'), item(7, 'process', 8), item(9, 'process', 6),
  ]);
  expect(groups.map(([, rows]) => rows.map(row => row.node.id))).toEqual([[3], [4], [5], [6], [7]]);
  expect(children.get(6)?.map(row => row.node.id)).toEqual([2, 9]);
});

it('keeps a bounded impact path in server order without inventing a target for an omitted hop', () => {
  const item: ImpactItem = {
    node: { id: 7, name: 'api', kind: 'service', status: 'ok', stale: false },
    hops: 2, via: 'calls', path: [1, 5, 7], path_names: ['store', 'api', 'api'], stale: false, redundant: false,
  };
  const preview = impactPreview([item, { ...item, node: { ...item.node, id: 8 }, hops: 1, path: [1, 8] }]);
  expect(preview.map(part => part.id)).toEqual([1, 5, 7]);
  expect(preview[1].node).toBeUndefined();
  expect(preview[2].node).toEqual(item.node);
});

it('scopes service telemetry by the node identity, including empty labels', () => {
  const node: NodeDetail['node'] = {
    ...sampleGraph().nodes.find(n => n.kind === 'service')!, name: 'checkout',
    attrs: { namespace: 'store', environment: 'prod' }, aliases: null, owner: null,
  };
  const links = { service: 'checkout' };
  expect(serviceIdentity({ node, links })).toEqual({ service: 'checkout', namespace: 'store', environment: 'prod' });
  expect(serviceIdentity({ node: { ...node, attrs: null }, links })).toEqual({ service: 'checkout', namespace: '', environment: '' });
  expect(serviceIdentity({ node: { ...node, attrs: { namespace: 7 } }, links })).toBeUndefined();
  expect(serviceIdentity({ node: { ...node, kind: 'middleware' }, links })).toBeUndefined();
  expect(serviceIdentity({ node, links: { service: 'cart' } })).toBeUndefined();
});
