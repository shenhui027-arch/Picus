import { expect, it, vi } from 'vitest';
import { readChartTheme } from '../../../../ui/chart/theme';
import type { ChartKind } from '../../types';
import { compileChartOption } from './buildOption';

vi.mock('../../../../i18n', () => ({ default: { language: 'en' } }));

it('compiles only supported chart kinds and ignores raw options while rejecting callback fields', () => {
  const theme = readChartTheme();
  const opts = { resolveSliceLabel: (key?: string, fallback?: string) => fallback ?? key ?? '' };
  const data = {
    kind: 'bar' as const,
    categories: [{ label: 'checkout', value: 42 }],
    tooltip: { renderMode: 'html', formatter: '{a}' },
    graphic: [{ type: 'image', style: { image: '/external.png' } }],
  };
  const compiled = compileChartOption(data, theme, opts);
  expect(compiled?.option).toMatchObject({
    tooltip: { renderMode: 'richText', formatter: expect.any(Function) },
    series: [{ type: 'bar', data: [42] }],
  });
  expect(compiled?.option).not.toHaveProperty('graphic');

  const callback = vi.fn();
  const withCallback = { ...data, categories: [{ ...data.categories[0], formatter: callback }] };
  expect(compileChartOption(withCallback, theme, opts)).toBeNull();
  expect(callback).not.toHaveBeenCalled();

  const withUnknownKind = { ...data, kind: 'custom' as ChartKind, series: [{ label: 'checkout', points: [[0, 42]] as [number, number][] }] };
  expect(compileChartOption(withUnknownKind, theme, opts)).toBeNull();
});
