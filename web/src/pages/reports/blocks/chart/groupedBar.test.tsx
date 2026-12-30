import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import { compileChartOption } from '../../../../ui/chart/buildOption';
import { loadECharts } from '../../../../ui/chart/echartsCore';
import { reportChartTheme } from '../../../../ui/chart/reportChartTheme';
import { editableChart } from '../../exportPlan';
import { figureSheet } from '../../figureSheet';
import { createReportTranslator } from '../../reportDoc';
import type { ChartBlockData, ResolvedBlock } from '../../types';
import { resolveChartHighlightTargets } from './ChartBlock';
import { ChartDataTable } from './ChartDataTable';
import { PreviewChartSvg } from './PreviewChartSvg';
import { reportSelection } from './reportPick';
import { prerenderSnapshotCharts } from './ssrChart';

vi.mock('../../../../i18n', () => ({ default: { language: 'en' } }));
vi.mock('../../../../lib/session', () => ({ useTimezone: () => 'UTC' }));
vi.mock('../RichText', () => ({ usePageRenderContext: () => ({}) }));
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));

it('keeps a missing bar distinct from a measured zero in tooltips, selections, source tables and static exports', async () => {
  const data: ChartBlockData = { kind: 'bar', orientation: 'horizontal', categories: [
    { label: 'api', series: 'west', value: 2 }, { label: 'web', series: 'east', value: 0 },
    { label: 'api', series: 'east', value: 4 },
  ] };
  const resolveSliceLabel = () => '';
  const compiled = compileChartOption({ ...data, highlight: { ids: ['web'] } }, reportChartTheme('screen-light'), { resolveSliceLabel })!;
  expect(compiled.option.series).toMatchObject([
    { name: 'west', data: [2, null] }, { name: 'east', data: [4, { value: 0 }] },
  ]);
  expect(resolveChartHighlightTargets(compiled.option, 'web')).toEqual([{ seriesIndex: 1, dataIndex: 1 }]);
  const series = compiled.option.series as { label: { formatter: (item: unknown) => string } }[];
  expect(series[1].label.formatter({ seriesIndex: 1, dataIndex: 1 })).toBe('0');
  expect(series[0].label.formatter({ seriesIndex: 0, dataIndex: 1, value: 0 })).toBe('');
  const tip = compiled.option.tooltip as { formatter: (items: unknown[]) => string };
  expect(tip.formatter([
    { axisValueLabel: 'web', seriesIndex: 0, dataIndex: 1, seriesName: 'west', value: undefined },
    { seriesIndex: 1, dataIndex: 1, seriesName: 'east', value: 0 },
  ])).toBe('web\nwest: —\neast: 0');

  const pick = { items: [], select: vi.fn(), clear: vi.fn() };
  const { onMark } = reportSelection(data, pick, {
    compiled, resolveSliceLabel, title: () => 'Requests', origin: { id: 1, version: 2, key: 'requests' },
  });
  onMark!(0, 1, undefined, false);
  expect(pick.select).not.toHaveBeenCalled();
  onMark!(1, 1, undefined, true);
  expect(pick.select).toHaveBeenCalledWith(expect.objectContaining({
    slice: { field: 'marks', rows: [1] }, samples: [{ key: '1', series: 'east · web', value: 0 }],
  }), true);

  const table = renderToStaticMarkup(<ChartDataTable data={data} />);
  expect(table.match(/>web<\/td>/g)).toHaveLength(1);
  expect(table).toContain('>0</td>');
  const preview = renderToStaticMarkup(<PreviewChartSvg data={data} staticMode />);
  expect(preview.replace(/<[^>]+>/g, '')).toContain('web · west—web · east0');
  const block: ResolvedBlock = { key: 'requests', type: 'chart', width: 'full', state: 'ok', data };
  expect(figureSheet(block, createReportTranslator('en'), 'UTC')?.rows.map(row => row.map(c => c.text))).toEqual([
    ['api', 'west', '2'], ['web', 'east', '0'], ['api', 'east', '4'],
  ]);
  const chart = editableChart(block, 'UTC');
  expect(chart).toBeUndefined();
  const print = await prerenderSnapshotCharts([block], { theme: 'light', mode: 'print-a4', resolveSliceLabel });
  const slides = await prerenderSnapshotCharts([], {
    theme: 'dark', mode: 'slide-16x9', resolveSliceLabel,
    extraCharts: [{ key: 'deck', block, chart, width: 536, height: 216 }],
  });
  for (const svg of [print.get(block.key)?.svg, slides.get('deck')?.svg]) {
    expect(svg).toContain('west: — · east: 0');
    expect(svg).not.toContain('west: 0');
  }
});

it('fits every horizontal bar inside its own category, even when the host limits the plot height', async () => {
  for (const [mode, width, height, count] of [
    ['screen-dark', 1142, 112, 2], ['screen-light', 280, 112, 3], ['slide-16x9', 536, 216, 4],
  ] as const) {
    const categories = ['api', 'web'].flatMap(label =>
      Array.from({ length: count }, (_, i) => ({ label, series: String(i), value: i + 1 })));
    const { option } = compileChartOption({ kind: 'bar', orientation: 'horizontal', categories },
      reportChartTheme(mode), { width, height, narrow: width < 360, resolveSliceLabel: () => '' })!;
    const { tooltip: _tooltip, ...plot } = option;
    const init = await loadECharts(plot);
    const chart = init(null, undefined, { renderer: 'svg', ssr: true, width, height });
    try {
      chart.setOption({ ...plot, animation: false });
      const centers = ['api', 'web'].map(label => chart.convertToPixel({ yAxisIndex: 0 }, label));
      const halfBand = (centers[1] - centers[0]) / 2;
      const origin = chart.convertToPixel({ xAxisIndex: 0 }, 0);
      const bars = chart.getZr().storage.getDisplayList(true).filter(el => el.type === 'rect')
        .map(el => el.getBoundingRect()).filter(rect => Math.abs(rect.x - origin) < 0.01 && rect.width > 0)
        .sort((a, b) => a.y - b.y);
      expect(bars).toHaveLength(count * centers.length);
      centers.forEach((center, i) => {
        let edge = center - halfBand;
        for (const rect of bars.slice(i * count, (i + 1) * count)) {
          expect(rect.height).toBeGreaterThan(0);
          expect(rect.y).toBeGreaterThanOrEqual(edge);
          edge = rect.y + rect.height;
        }
        expect(edge).toBeLessThanOrEqual(center + halfBand);
      });
    } finally {
      chart.dispose();
    }
  }
});
