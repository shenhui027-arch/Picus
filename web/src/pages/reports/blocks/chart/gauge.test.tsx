import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import { compileChartOption } from '../../../../ui/chart/buildOption';
import { reportChartTheme } from '../../../../ui/chart/reportChartTheme';
import type { ChartBlockData, ResolvedBlock } from '../../types';
import { CoverMosaic } from '../CoverMosaic';
import { CoverMiniVisual } from '../Thumbnails';
import { ChartDataTable } from './ChartDataTable';
import { PreviewChartSvg } from './PreviewChartSvg';
import { renderSingleChartSvg } from './ssrChart';

vi.mock('../../../../i18n', () => ({ default: { language: 'en' } }));
vi.mock('../../../../lib/session', () => ({ useTimezone: () => 'UTC' }));
vi.mock('../RichText', () => ({ usePageRenderContext: () => ({}) }));
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (key: string, args?: { value: string }) =>
    key === 'chart.threshold' ? 'Threshold ' + args?.value : key }),
}));

const theme = reportChartTheme('screen-light');
const field = (value: number, unit?: string) => ({ ref: 'disk', pick: 'value', value, unit, state: 'ok' });
const opts = { width: 240, resolveSliceLabel: () => '' };
const compile = (data: ChartBlockData) => compileChartOption(data, theme, opts);
const preview = (data: ChartBlockData) => renderToStaticMarkup(<PreviewChartSvg data={data} staticMode />);
const exported = async (data: ChartBlockData) =>
  (await renderSingleChartSvg(data, { ...opts, theme: 'light', mode: 'slide-16x9', language: 'en' }))?.svg;

it('never invents a threshold or an alarm, even at full capacity or just below an explicit threshold', async () => {
  const data: ChartBlockData = { kind: 'gauge', field: field(1, 'ratio') };
  const option = compile(data)?.option;
  expect(option?.series).toMatchObject([{
    data: [100], itemStyle: { color: theme.colors.categorical[0] }, markLine: undefined,
  }]);
  for (const view of [preview(data), await exported(data)]) {
    expect(view).toContain('100.00%');
    expect(view).not.toMatch(/Threshold|80\.00%|90\.00%/);
  }
  const near = { ...data, field: field(.57, 'ratio'), threshold: field(.6, 'ratio') };
  expect(compile(near)?.option.series).toMatchObject([{
    itemStyle: { color: theme.colors.categorical[0] }, markLine: { data: [{ xAxis: 60 }] },
  }]);
  expect(preview(near)).toContain('Threshold 60.00%');
  const compared = { ...near, field: { ...near.field, compare: {
    kind: 'threshold', unit: 'ratio', value: .6, label_key: '', ref: 'limit', delta: -.03, direction: 'down', tone: 'ok',
  } } };
  expect(compile(compared)?.option.series).toMatchObject([{ itemStyle: { color: theme.colors.ok } }]);
  expect(preview(compared)).toContain('var(--color-ok)');
});

it('renders close, same-scale thresholds in order and preserves their supplied tones without colouring the observation', async () => {
  const data: ChartBlockData = {
    kind: 'progress', unit: '%', field: field(97, 'pct'), threshold: field(72, 'percent'),
    thresholds: [{ value: 73, tone: 'bad' }, { value: 72, unit: '%', tone: 'warn' },
      { value: .5, unit: 'ratio' }, { value: 57, unit: 'ms' }],
  };
  expect(compile(data)?.option.series).toMatchObject([{
    data: [97], itemStyle: { color: theme.colors.categorical[0] },
    markLine: { data: [
      { xAxis: 72, lineStyle: { color: theme.colors.warn } },
      { xAxis: 73, lineStyle: { color: theme.colors.bad } },
    ] },
  }]);
  const svg = await exported(data);
  const table = renderToStaticMarkup(<ChartDataTable data={data} />);
  expect(table.match(/\d+\.\d+%/g)).toEqual(['97.00%', '72.00%', '73.00%']);
  for (const view of [preview(data), svg]) {
    expect(view).toContain('97.00%');
    expect(view).toContain('Threshold 72.00% / 73.00%');
    expect(view).not.toMatch(/0\.50%|50\.00%|57\.00%/);
  }
  const crowded = await exported({ ...data, thresholds: [73, 74, 75].map(value => ({ value })) });
  expect(crowded?.match(/7[2-5]\.00%/g)).toEqual(['72.00%', '73.00%', '74.00%', '75.00%']);
  expect(crowded).not.toContain('72.00% / 73.00% / 74.00% / 75.00%');
});

it('keeps scalars readable off-scale and treats missing readings as missing even when a stale number remains', async () => {
  for (const [value, text] of [[field(43, 'ms'), '43 ms'], [field(93), '93'], [field(120, '%'), '120.00%']] as const) {
    const chart: ChartBlockData = { kind: 'progress', field: value, threshold: field(95, '%') };
    expect(compile(chart)?.option.series).toBeUndefined();
    expect(preview(chart)).not.toContain('width:');
    for (const view of [preview(chart), await exported(chart)]) expect(view).toContain(text);
  }
  const ambiguous: ChartBlockData = { kind: 'gauge', field: field(.95, 'ratio'), unit: '%' };
  expect(preview(ambiguous)).not.toContain('%');
  expect(await exported(ambiguous)).toContain('0.95 ratio');
  const tiny: ChartBlockData = { kind: 'gauge', field: field(.000001, 'ratio') };
  expect(await exported(tiny)).toContain('0.0001%');
  const missing: ChartBlockData = { kind: 'gauge', field: { ...field(86, '%'), state: 'missing' } };
  expect(compile(missing)).toBeNull();
  expect(preview(missing)).toContain('blocks.missingData');
  expect(await exported(missing)).toBeUndefined();
  expect(compile({ ...missing, field: field(NaN, '%') })).toBeNull();
});

it('draws zero as zero on both covers and never turns a stale value into a reading', () => {
  const covers = (data: ChartBlockData) => {
    const block: ResolvedBlock = { key: 'volume', type: 'chart', width: 'full', state: 'ok', data };
    return [
      renderToStaticMarkup(<CoverMiniVisual block={block} />),
      renderToStaticMarkup(<CoverMosaic template={{
        key: 'cap', version: 1, title: '', entrypoints: [], skills: [], slots: [], cover: [], example: true,
        blocks: [{ key: block.key, type: 'chart', width: 'full', slots: null, kind: data.kind }],
      }} snapshot={{ header: { title: '' }, blocks: [block], sources: [] }} />),
    ];
  };
  for (const html of covers({ kind: 'gauge', field: field(0, '%'), threshold: field(77, '%') })) {
    expect(html).toContain('width:0%');
    expect(html).toContain('Threshold 77.00%');
  }
  for (const html of covers({ kind: 'progress', field: { ...field(50, '%'), state: 'missing' } })) {
    expect(html).toContain('blocks.missingData');
    expect(html).not.toContain('width:');
  }
});
