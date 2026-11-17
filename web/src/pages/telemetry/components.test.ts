import { describe, expect, it } from 'vitest';
import { groupComponents } from './components';
import type { ServiceComponent } from './servicesApi';

const component = (name: string, more: Partial<ServiceComponent> = {}): ServiceComponent => ({
  name, environment: '', evidence: ['logs'], liveness: 'unknown', checks: [], reason: '', runtime: '', host_system: false,
  places: [], middleware: [], ...more,
});

const names = (list: ServiceComponent[]) => list.map(item => item.name);

describe('groupComponents', () => {
  const items = [
    component('db-exporter', { evidence: ['scrape'], liveness: 'down', middleware: [{ id: 7, name: 'db@node-1:5500' }] }),
    component('timerd-broken', { liveness: 'partial', host_system: true }),
    component('batch', { runtime: 'container', places: [{ name: 'node-2', device_id: 3 }] }),
    component('node', { evidence: ['scrape'], liveness: 'up' }),
    component('timerd', { runtime: 'host', host_system: true, places: [{ name: 'node-1' }] }),
  ];

  it('pins failed liveness on top, even for a part of a machine, and puts the machines\' own parts last', () => {
    const groups = groupComponents(items);
    expect(names(groups.abnormal)).toEqual(['db-exporter', 'timerd-broken']);
    expect(names(groups.rest)).toEqual(['batch', 'node']);
    expect(names(groups.hostSystem)).toEqual(['timerd']);
  });

  it('searches names, places and the middleware a component is', () => {
    expect(names(groupComponents(items, { search: 'NODE-2' }).rest)).toEqual(['batch']);
    expect(names(groupComponents(items, { search: 'db@' }).abnormal)).toEqual(['db-exporter']);
    expect(names(groupComponents(items, { search: 'node-1' }).hostSystem)).toEqual(['timerd']);
  });

  it('keeps only the failed ones when asked for abnormal', () => {
    const groups = groupComponents(items, { onlyAbnormal: true });
    expect(names(groups.abnormal)).toEqual(['db-exporter', 'timerd-broken']);
    expect(groups.rest).toEqual([]);
    expect(groups.hostSystem).toEqual([]);
  });
});
