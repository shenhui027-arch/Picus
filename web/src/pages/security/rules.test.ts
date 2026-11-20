import { describe, expect, it, vi } from 'vitest';
import { ruleChanged, type RuleItem } from './api';
import { unreadableConnections, type Device } from '../devices/api';

// The app's i18n setup needs a page; these tests pass their own t.
vi.mock('../../i18n', () => ({ default: { language: 'en', t: (key: string) => key } }));

const rule = (extra: Partial<RuleItem>) => ({
  id: 'r', covered_by: '', site_disabled: false, enabled: true, default_enabled: true, ...extra,
}) as RuleItem;

describe('ruleChanged', () => {
  it('marks a switch the console moved off the catalog default', () => {
    expect(ruleChanged(rule({}))).toBe(false);
    expect(ruleChanged(rule({ enabled: false }))).toBe(true);
    expect(ruleChanged(rule({ default_enabled: false }))).toBe(true);
  });

  it('leaves out what the console cannot switch', () => {
    expect(ruleChanged(rule({ enabled: false, site_disabled: true }))).toBe(false);
    expect(ruleChanged(rule({ enabled: false, covered_by: 'HostDown' }))).toBe(false);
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
