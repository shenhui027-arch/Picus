import { describe, expect, it } from 'vitest';
import { groupComponents, instancesByName } from './components';
import type { ServiceComponent } from './servicesApi';

const component = (name: string, more: Partial<ServiceComponent> = {}): ServiceComponent => ({
  name, environment: '', evidence: ['logs'], liveness: 'unknown', checks: [], runtime: '', role: 'application',
  places: [], middleware: [], ...more,
});

const names = (list: ServiceComponent[]) => list.map(item => item.name);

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
  it('collapses same-name instances into one entry linking the first', () => {
    expect(instancesByName([
      { id: 7, name: 'redis@redis:6379' },
      { id: 3, name: 'mysql' },
      { id: 9, name: 'redis@redis:6379' },
      { id: 12, name: 'redis@redis:6379' },
    ])).toEqual([
      { name: 'redis@redis:6379', id: 7, count: 3 },
      { name: 'mysql', id: 3, count: 1 },
    ]);
  });
});
