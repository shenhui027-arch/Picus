import { expect, it } from 'vitest';
import type { ImpactItem, NodeDetail, NodeKind } from './api';
import { impactTree, instanceGroups, observationState, peerBranches } from './panelGroups';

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
