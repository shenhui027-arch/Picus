import { describe, expect, it } from 'vitest';
import type { CatalogEntry } from '../../../lib/catalog';
import type { Capability, Dialect } from './api';
import { afterValue, bracketProblem, capabilityPath, initialForm, isDirty, placeholders, uiLayer, unknownTokens } from './form';

const below: Dialect = {
  dialect: 'node_exporter', display: 'node_exporter', object: 'host',
  series: [{ name: 'node_load1', meaning: 'load' }],
  labels: { host: { candidates: ['instance'] } },
  vars: { fs: 'fstype!="tmpfs"' },
  capabilities: [
    { id: 'cpu', query: 'rate(a[1m])', requires: ['node_load1'] },
    { id: 'load', query: 'node_load1', requires: ['node_load1'] },
    { id: 'cpu_used', use: 'rca', query: 'sum(b)' },
  ],
};

const entry = (ui: Partial<Dialect> | null, effective: Dialect = below): CatalogEntry<Dialect> => ({
  key: 'node_exporter', source: ui ? 'ui' : 'builtin', layers: { builtin: null, file: [], ui: null },
  effective, effective_yaml: '', ui_value: ui, below_value: below, version: 1, apply_mode: 'hot',
});

describe('the console layer of a dialect', () => {
  it('holds only what differs from below, keyed by the dialect', () => {
    const e = entry(null);
    const form = initialForm(e);
    expect(uiLayer(e, form)).toEqual({ dialect: 'node_exporter' });
    expect(isDirty(e, form)).toBe(false);
    const changed = { ...form, prefix: 'site_', queries: { ...form.queries, load: 'max(node_load1)' }, added: [{ name: 'node_extra', meaning: 'x' }] };
    expect(uiLayer(e, changed)).toEqual({
      dialect: 'node_exporter', metric_prefix: 'site_', series: [{ name: 'node_extra', meaning: 'x' }],
      capabilities: [{ id: 'load', query: 'max(node_load1)' }],
    });
    expect(afterValue(e, changed).series.map(s => s.name)).toEqual(['node_load1', 'node_extra']);
  });

  it('keeps an earlier console change and drops one put back as it was below', () => {
    const effective = { ...below, capabilities: below.capabilities!.map(c => (c.id === 'cpu' ? { ...c, query: 'mine' } : c)) };
    const e = entry({ dialect: 'node_exporter', capabilities: [{ id: 'cpu', query: 'mine' }] }, effective);
    const form = initialForm(e);
    expect(uiLayer(e, form).capabilities).toEqual([{ id: 'cpu', query: 'mine' }]);
    const reverted = { ...form, queries: { ...form.queries, cpu: 'rate(a[1m])' }, requires: { ...form.requires, load: [] } };
    expect(uiLayer(e, reverted).capabilities).toEqual([{ id: 'load', requires: [] }]);
    // The server reports a problem at the position in the console layer, not in the dialect.
    expect(capabilityPath(e, reverted, 'load', 'requires')).toBe('capabilities[0].requires');
    expect(capabilityPath(e, reverted, 'cpu', 'query')).toBeNull();
  });
});

describe('placeholders', () => {
  it('give a root-cause query its window and constants, a panel its selector and roles', () => {
    const tokens = (c: Capability) => placeholders(below, c).map(p => p.token);
    const [cpu, , rca] = below.capabilities!;
    expect(tokens(cpu)).toEqual(expect.arrayContaining(['$sel', '$host', '$fs']));
    expect(tokens(cpu)).not.toContain('$window');
    expect(tokens(rca)).toEqual(['$window', '$fs']);
    expect(unknownTokens('sum by ($host) (x{$sel}) $nope', tokens(cpu))).toEqual(['$nope']);
  });
});

describe('bracketProblem', () => {
  it('finds the first bracket or quote out of place', () => {
    expect(bracketProblem('sum(rate(x{a="b"}[5m]))')).toBeNull();
    expect(bracketProblem('sum(rate(x[5m])')).toEqual({ kind: 'unclosed', char: '(', at: 3 });
    expect(bracketProblem('x{a="b)"}')).toBeNull();
    expect(bracketProblem('x{a="b}')).toEqual({ kind: 'unclosed', char: '"', at: 4 });
    expect(bracketProblem('x)')).toEqual({ kind: 'unexpected', char: ')', at: 1 });
  });
});
