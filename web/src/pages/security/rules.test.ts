import { describe, expect, it, vi } from 'vitest';
import { checkLayer, ruleChanged, type RuleItem } from './api';
import { unreadableConnections, type Device } from '../devices/api';

// The app's i18n setup needs a page; these tests pass their own t.
vi.mock('../../i18n', () => ({ default: { language: 'en', t: (key: string) => key } }));

const rule = (extra: Partial<RuleItem>) => ({
  id: 'r', covered_by: '', enabled: true, default_enabled: true, level: 'medium', default_level: 'medium', default_levels: null,
  catalog_layers: ['builtin'], ui_value: null, params: [{ name: 'pct', value: 80, default: 80, range: [1, 100], attr: '' }], ...extra,
}) as RuleItem;

describe('ruleChanged', () => {
  it('marks a check the console changed', () => {
    expect(ruleChanged(rule({}))).toBe(false);
    expect(ruleChanged(rule({ catalog_layers: ['builtin', 'ui'] }))).toBe(true);
    expect(ruleChanged(rule({ catalog_layers: ['builtin', 'ui'], covered_by: 'HostDown' }))).toBe(false);
  });
});

describe('checkLayer', () => {
  it('keeps only what differs from below, and is null when nothing does', () => {
    expect(checkLayer(rule({}), { enabled: false })).toEqual({ id: 'r', enabled: false });
    expect(checkLayer(rule({}), { enabled: true })).toBeNull();
    expect(checkLayer(rule({ ui_value: { id: 'r', params: { pct: 90 } } }), { enabled: false })).toEqual({ id: 'r', params: { pct: 90 }, enabled: false });
    expect(checkLayer(rule({ ui_value: { id: 'r', params: { pct: 90 } } }), { params: { pct: 80 } })).toBeNull();
  });
});

describe('unreadableConnections', () => {
  const device = (id: number, skill_tools: Device['facts']['skill_tools']) => ({ id, name: `h${id}`, facts: { skill_tools } }) as Device;

  it('lists granted hosts whose connections file did not load', () => {
    expect(unreadableConnections([
      device(1, { enabled: true, scripts: false, connections_error: 'mode 0644, want 0600' }),
      device(2, { enabled: false, scripts: false, connections_error: 'mode 0644, want 0600' }),
      device(3, { enabled: true, scripts: false }),
      device(4, null),
      device(5, undefined),
    ])).toEqual([{ id: 1, name: 'h1', error: 'mode 0644, want 0600' }]);
  });
});
