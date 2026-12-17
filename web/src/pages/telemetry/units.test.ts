import { describe, expect, it, vi } from 'vitest';
import { formatUnit } from './common';

vi.mock('../../i18n', () => ({ default: { language: 'en', t: (key: string) => key } }));

describe('formatUnit', () => {
  it('keeps ratio and percent metrics on their declared scale', () => {
    expect(formatUnit(0.5, 'ratio')).toBe('50.00%');
    expect(formatUnit(0.5, 'percent')).toBe('0.50%');
  });

  it('reads a count as a whole number', () => {
    expect(formatUnit(1200, 'count')).toBe('1,200');
    expect(formatUnit(2.5, 'count')).toBe('3');
    expect(formatUnit(0.4, 'count')).toBe('0');
  });

  it('keeps decimals for a plain number', () => {
    expect(formatUnit(0.25, 'number')).toBe('0.25');
  });
});
