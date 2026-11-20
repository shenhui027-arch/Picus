import { describe, expect, it, vi } from 'vitest';

// Loading the translations needs a browser, and they are not under test.
vi.mock('../i18n', () => ({ default: { exists: () => false, t: (key: string) => key } }));

const { diffValues, issueAt } = await import('./catalog');

describe('diffValues', () => {
  it('walks maps to the leaves, a missing map counting as empty', () => {
    expect(diffValues(null, { id: 'a', params: { x: 1 } })).toEqual([
      { path: 'id', kind: 'added', after: 'a' },
      { path: 'params.x', kind: 'added', after: 1 },
    ]);
    expect(diffValues({ params: { x: 1 } }, { params: { x: 2 } })).toEqual([{ path: 'params.x', kind: 'changed', before: 1, after: 2 }]);
  });

  it('compares plain lists as sets, one item per element', () => {
    expect(diffValues({ disable: ['jwt'] }, { disable: ['bearer'] })).toEqual([
      { path: 'disable', kind: 'added', item: true, after: 'bearer' },
      { path: 'disable', kind: 'removed', item: true, before: 'jwt' },
    ]);
  });

  it('pairs object lists by identity', () => {
    const before = { roles: [{ name: 'leader', port: 1 }, { name: 'old', port: 2 }] };
    const after = { roles: [{ name: 'leader', port: 3 }, { name: 'new', port: 4 }] };
    expect(diffValues(before, after)).toEqual([
      { path: 'roles[name=leader].port', kind: 'changed', before: 1, after: 3 },
      { path: 'roles', kind: 'removed', item: true, before: { name: 'old', port: 2 } },
      { path: 'roles', kind: 'added', item: true, after: { name: 'new', port: 4 } },
    ]);
  });
});

describe('issueAt', () => {
  it('finds the issue at a field or inside it', () => {
    const issues = [{ file: 'f', path: '$.params.x.value', message: 'bad' }];
    expect(issueAt(issues, 'params.x')).toBe('bad');
    expect(issueAt(issues, 'params.y')).toBeUndefined();
  });
});

describe('fieldRule', () => {
  it('matches wildcard segments, the most specific rule first', async () => {
    const { fieldRule } = await import('./catalog');
    const rules = [
      { path: 'roles[*].ports', merge: 'append' as const, note: 'a' },
      { path: 'params.*', merge: 'replace' as const, note: 'b' },
      { path: 'params.*.range', merge: 'fixed' as const, note: 'c' },
    ];
    expect(fieldRule(rules, 'roles[name=leader].ports')?.note).toBe('a');
    expect(fieldRule(rules, 'params.used_pct')?.note).toBe('b');
    expect(fieldRule(rules, 'params.used_pct.range')?.note).toBe('c');
    expect(fieldRule(rules, 'enabled')).toBeUndefined();
  });
});
