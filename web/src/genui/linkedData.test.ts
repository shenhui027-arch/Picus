import { expect, it, vi } from 'vitest';
import { boundFigure, projectLinks, timeFigure } from './linkedData';
import { createLinkSession } from './linkedSession';

const object = (cluster: string, pod = 'cart') => JSON.stringify({ cluster, namespace: 'ns', pod });
const binding = {
  tool: 'query_promql', ref: 'E4', datasource_id: 'a'.repeat(64), start: 1797901200, end: 1797901800,
  row_keys: [object('prod'), object('qa')],
};

it('joins only qualified series from the same source and window across answers', () => {
  const origin = boundFigure('message:1', '1:table', binding, 2, [0])!;
  const peer = (patch = {}) => boundFigure('message:2', '2:bars', {
    ...binding, ref: 'E9', row_keys: [object('qa'), JSON.stringify({ pod: 'cart', namespace: 'ns', cluster: 'prod' })], ...patch,
  }, 2, []);
  expect([...projectLinks(peer()!, [origin]).rows]).toEqual([1]);
  for (const patch of [
    { datasource_id: 'b'.repeat(64) }, { datasource_id: undefined }, { start: binding.start - 1 },
    { end: binding.end + 1 }, { start: undefined, end: undefined }, { tool: 'log_stats' },
    { row_keys: [object('qa'), object('prod', 'checkout')] },
    { row_keys: [object('qa'), JSON.stringify({ cluster: 'prod', namespace: 'other', pod: 'cart' })] },
  ]) expect(projectLinks(peer(patch)!, [origin]).rows.size).toBe(0);
  expect(peer({ end: undefined })).toBeUndefined();
  expect(peer({ start: binding.end + 1 })).toBeUndefined();
  expect(projectLinks(peer()!, [boundFigure('message:1', '1:table', binding, 2, [0, 2])!]).rows.size).toBe(0);
});

it('never treats a repeated evidence number, short name or incomplete label set as a cross-answer ID', () => {
  for (const key of ['cart', '{}', '{"pod":"cart"}', '{"cluster":"prod"}', '["prod","ns","cart"]']) {
    const data = { ...binding, row_keys: [key] };
    const origin = boundFigure('message:8', '8:table', data, 1, [0])!;
    const local = boundFigure('message:8', '8:rank', data, 1, [])!;
    const remote = boundFigure('message:9', '9:rank', data, 1, [])!;
    expect([...projectLinks(local, [origin]).rows]).toEqual([0]);
    expect(projectLinks(remote, [origin]).rows.size).toBe(0);
  }
});

it('withdraws mounted selections on replacement and unmount without leaking them to another session', () => {
  const session = createLinkSession(), other = createLinkSession();
  const listen = vi.fn(), unsubscribe = session.subscribe(listen);
  const old = boundFigure('message:1', '1:table', binding, 2, [0])!;
  const next = boundFigure('message:1', '1:table', binding, 2, [1])!;
  const peer = boundFigure('message:2', '2:bars', binding, 2, [])!;
  const dropOld = session.mount(old);
  expect([...projectLinks(peer, session.read()).rows]).toEqual([0]);
  expect(other.read()).toEqual([]);
  const dropNew = session.mount(next);
  dropOld();
  dropOld();
  expect([...projectLinks(peer, session.read()).rows]).toEqual([1]);
  unsubscribe();
  dropNew();
  expect(session.read()).toEqual([]);
  expect(listen).toHaveBeenCalledTimes(3);
});

it('matches complete series identities, preserves both source and target gaps and rejects stale ranges', () => {
  const series = (cluster: string, namespace: string, gap = -1) => ({
    labels: { cluster, namespace, service: 'cart' },
    points: [1, 2, 3, 4, 5].map(t => [t, t === gap ? null : 10] as [number, number | null]),
  });
  const east = series('east', 'prod', 2), west = series('west', 'qa', 2);
  const origin = timeFigure('reply', 'a', 'Prometheus', [east, west], [[1, 5], [0, 5], [5, 1]])!;
  const peer = timeFigure('reply', 'b', 'Prometheus', [series('west', 'qa', 4), series('east', 'prod', 4)], [])!;
  expect(projectLinks(peer, [origin]).ranges).toEqual([[1, 1], [3, 3], [5, 5]]);
  for (const other of [
    timeFigure('reply', 'c', 'Prometheus', [series('east', 'qa'), series('west', 'prod')], []),
    timeFigure('reply', 'd', 'Other', [east, west], []),
    timeFigure('next', 'e', 'Prometheus', [east, west], []),
  ]) expect(projectLinks(other!, [origin]).ranges).toEqual([]);
  expect(timeFigure('reply', 'f', 'Prometheus', [{ ...east, labels: { service: 'cart' } }], [])).toBeUndefined();
});
