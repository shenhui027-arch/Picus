import { expect, it, vi } from 'vitest';
import { compileChartOption } from './buildOption';
import { renderChartToSvgString } from './echartsCore';
import { reportChartTheme } from './reportChartTheme';

vi.mock('../../i18n', () => ({ default: { language: 'en' } }));

function heatmap(unit: string, values: number[], mode: 'slide-16x9' | 'screen-light' = 'slide-16x9') {
  const points = values.map((value, i) => ({ x: 'api', y: 'pod-' + i, value }));
  return compileChartOption({ kind: 'heatmap', unit, points }, reportChartTheme(mode), { resolveSliceLabel: () => '' })!.option;
}

it('keeps the true range and distinct nonzero labels in static heatmaps, without changing ordinary scales', async () => {
  for (const [unit, low, high, labels] of [
    ['ms', 0.001, 0.004, ['0.004 ms', '0.001 ms']],
    ['ratio', 0.00001, 0.00004, ['0.004%', '0.001%']],
    ['%', -0.004, -0.001, ['−0.001%', '−0.004%']],
    ['ms', 12.0000001, 12.0000002, ['12.0000002 ms', '12.0000001 ms']],
    ['ms', 0, 1e-10, ['1E-10 ms', '0 ms']],
    ['ratio', 0.0123, 0.05, ['5.00%', '1.23%']],
    ['bytes', 1024, 2048, ['2.0 KiB', '1.0 KiB']],
  ] as const) {
    const option = heatmap(unit, [low, high]);
    expect(option.visualMap).toMatchObject({ min: low, max: high, text: labels });
    const svg = await renderChartToSvgString(option, 720, 280);
    for (const label of labels) expect(svg).toContain('>' + label + '</text>');
  }
});

it('shows a single truthful key for a constant heatmap and preserves small interior readings in tooltips', async () => {
  const option = heatmap('ms', [0.001, 0.001]);
  expect(option.visualMap).toMatchObject({ min: 0.001, max: 0.001 });
  const svg = await renderChartToSvgString(option, 720, 280);
  expect(svg.match(/>[^<]* ms<\/text>/g)).toEqual(['>0.001 ms</text>']);

  const live = heatmap('ms', [0, 0.001, 1500], 'screen-light');
  const { formatter } = live.tooltip as { formatter: (item: { value: number[] }) => string };
  expect(formatter({ value: [0, 1, 0.001] })).toContain('0.001 ms');
});
