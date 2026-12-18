import { describe, expect, it } from 'vitest';
import { componentServiceId, groupComponents, instancesByName } from './components';
import type { ServiceComponent } from './servicesApi';

const component = (name: string, more: Partial<ServiceComponent> = {}): ServiceComponent => ({
  name, environment: '', evidence: ['logs'], liveness: 'unknown', checks: [], runtime: '', role: 'application',
  places: [], middleware: [], ...more,
});

const names = (list: ServiceComponent[]) => list.map(item => item.name);

it('links a component only to a unique service within the known scope', () => {
  const nodes = [
    { id: 1, name: 'worker', namespace: '', environment: 'prod' },
    { id: 2, name: 'worker', namespace: 'web', environment: 'test' },
    { id: 3, name: 'worker', namespace: 'ops', environment: 'test' },
  ];
  expect(componentServiceId(component('worker', { environment: 'prod' }), nodes)).toBe(1);
  expect(componentServiceId(component('worker', { environment: 'test' }), nodes)).toBeUndefined();
  expect(componentServiceId(component('worker'), nodes)).toBeUndefined();
  expect(componentServiceId(component('worker'), [nodes[1]])).toBe(2);
  expect(componentServiceId(component('api'), nodes)).toBeUndefined();
});

describe('groupComponents', () => {
  const items = [
    component('redis-exporter', {
      evidence: ['scrape'],
      liveness: 'down',
      role: 'observability',
      monitors: [{ id: 7, name: 'redis@node-1:6379' }],
    }),
    component('timerd-broken', { liveness: 'partial', role: 'system' }),
    component('batch', { role: 'application', runtime: 'container', places: [{ name: 'node-2', device_id: 3 }] }),
    component('postgres', {
      role: 'middleware',
      evidence: ['scrape'],
      liveness: 'up',
      middleware: [{ id: 9, name: 'pg@node-2:5432' }],
    }),
    component('prometheus', {
      role: 'observability',
      evidence: ['scrape'],
      liveness: 'up',
      monitors_kind: ['postgres'],
    }),
    component('timerd', { role: 'system', runtime: 'host', places: [{ name: 'node-1' }] }),
  ];

  it('pins failed liveness on top regardless of role and groups the rest by role', () => {
    const groups = groupComponents(items);
    expect(names(groups.abnormal)).toEqual(['redis-exporter', 'timerd-broken']);
    expect(names(groups.application)).toEqual(['batch']);
    expect(names(groups.middleware)).toEqual(['postgres']);
    expect(names(groups.observability)).toEqual(['prometheus']);
    expect(names(groups.system)).toEqual(['timerd']);
  });

  it('searches names, places, middleware and monitored targets across all groups', () => {
    expect(names(groupComponents(items, { search: 'NODE-2' }).application)).toEqual(['batch']);
    expect(names(groupComponents(items, { search: 'pg@' }).middleware)).toEqual(['postgres']);
    expect(names(groupComponents(items, { search: 'redis@' }).abnormal)).toEqual(['redis-exporter']);
    expect(names(groupComponents(items, { search: 'POSTGRES' }).observability)).toEqual(['prometheus']);
    expect(names(groupComponents(items, { search: 'node-1' }).system)).toEqual(['timerd']);
  });

  it('keeps only the failed ones when asked for abnormal', () => {
    const groups = groupComponents(items, { onlyAbnormal: true });
    expect(names(groups.abnormal)).toEqual(['redis-exporter', 'timerd-broken']);
    expect(groups.application).toEqual([]);
    expect(groups.middleware).toEqual([]);
    expect(groups.observability).toEqual([]);
    expect(groups.system).toEqual([]);
  });
});

describe('instancesByName', () => {
  it('keeps all three same-name instances in host order with their own IDs', () => {
    const name = 'redis@redis:6379';
    const node3 = { id: 7, name, host: 'node-3', address: '192.0.2.3:6379' };
    const node1 = { id: 9, name, host: 'node-1', address: '192.0.2.1:6379' };
    const node2 = { id: 12, name, host: 'node-2', address: '192.0.2.2:6379' };
    const mysql = { id: 3, name: 'mysql' };
    const expected = [
      { name, instances: [node1, node2, node3] },
      { name: 'mysql', instances: [mysql] },
    ];

    expect(instancesByName([node3, mysql, node1, node2])).toEqual(expected);
    expect(instancesByName([node2, node1, mysql, node3])).toEqual(expected);
  });

  it('orders same-name instances by ID when only ID and name are available', () => {
    const name = 'redis@redis:6379';
    const instances = [7, 9, 12].map(id => ({ id, name }));
    const expected = [{ name, instances }];

    expect(instancesByName([instances[2], instances[0], instances[1]])).toEqual(expected);
    expect(instancesByName([instances[1], instances[2], instances[0]])).toEqual(expected);
  });
});
