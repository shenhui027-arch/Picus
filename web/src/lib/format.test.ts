import { expect, it, vi } from 'vitest';
import { formatPercent } from './format';

vi.mock('../i18n', () => ({ default: { language: 'zh-CN' } }));

it('formats explicit scales with two decimals, preserving missing values and the sign of nonzero changes', () => {
  expect(formatPercent(0.09679835390946503)).toBe('9.68%');
  expect(formatPercent(0.5, 'percent')).toBe('0.50%');
  expect(formatPercent(1.005, 'percent')).toBe('1.01%');
  expect(formatPercent(1)).toBe('100.00%');
  expect(formatPercent(1.2)).toBe('120.00%');
  expect(formatPercent(-0.00005)).toBe('-0.01%');
  expect(formatPercent(-0.00001)).toBe('0.00%');
  expect(formatPercent(-0.004, 'percent')).toBe('0.00%');
  for (const value of [null, undefined, NaN, Infinity, -Infinity]) expect(formatPercent(value)).toBe('—');
});
