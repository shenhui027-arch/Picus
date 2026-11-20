import { describe, expect, it } from 'vitest';
import { hasGroups, readPattern, segments, writePattern } from './pattern';

describe('pattern scope', () => {
  it('finds capturing groups only', () => {
    expect(hasGroups('token=(\\w+)')).toBe(true);
    expect(hasGroups('(?P<s>x)')).toBe(true);
    expect(hasGroups('(?:a|b)c')).toBe(false);
    expect(hasGroups('(?i)secret')).toBe(false);
    expect(hasGroups('\\(x\\)')).toBe(false);
    expect(hasGroups('[(]x[)]')).toBe(false);
  });
  it('round-trips the whole-match wrapper', () => {
    expect(writePattern('id=(\\d+)-x', 'whole')).toBe('(?P<s>id=(\\d+)-x)');
    expect(readPattern('(?P<s>id=(\\d+)-x)')).toEqual({ regex: 'id=(\\d+)-x', scope: 'whole' });
    expect(readPattern('id=(\\d+)')).toEqual({ regex: 'id=(\\d+)', scope: 'group' });
    expect(readPattern('CORP-[0-9]{6}')).toEqual({ regex: 'CORP-[0-9]{6}', scope: 'whole' });
    expect(writePattern('CORP-[0-9]{6}', 'whole')).toBe('CORP-[0-9]{6}');
    expect(writePattern('CORP-[0-9]{6}', 'group')).toBeNull();
    // A pattern that only starts with the group is not a wrapper.
    expect(readPattern('(?P<s>a)b(c)')).toEqual({ regex: '(?P<s>a)b(c)', scope: 'group' });
  });
  it('cuts text at merged spans', () => {
    expect(segments('abcdef', [{ start: 1, end: 3, rule: 'x' }, { start: 2, end: 4, rule: 'y' }])).toEqual([
      { text: 'a', rules: [] }, { text: 'bcd', rules: ['x', 'y'] }, { text: 'ef', rules: [] },
    ]);
  });
});
