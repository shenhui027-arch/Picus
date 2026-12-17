import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import { Pagination } from '../../../../ui';
import { goToTyped } from '../../../../ui/Pagination';
import type { ChartBlockData } from '../../types';
import { ChartDataTable, SeriesDataTable } from './ChartDataTable';

vi.mock('../../../../i18n', () => ({ default: { language: 'en' } }));
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, range?: { from?: number; to?: number; total?: number }) =>
      key === 'pagination.range' ? `${range?.from}–${range?.to} of ${range?.total}` : key,
  }),
}));

const start = Date.parse('2026-12-03T10:00:00Z');
const series = (extra: number): ChartBlockData => ({
  kind: 'line', unit: 'ms',
  series: [
    {
      label: 'Latency',
      points: Array.from({ length: 60 }, (_, i): [number, number | null] => [start + i * 1000, i === 1 ? 777 : i === 3 ? null : 1]),
    },
    ...Array.from({ length: extra }, (_, i) => ({ label: `Extra series ${i + 1}`, points: [[start, 2]] as [number, number][] })),
  ],
});
const bodyRows = (html: string) => html.match(/<tbody[\s\S]*?<\/tbody>/)?.[0].match(/<tr/g)?.length;

it('retains the second-sample spike, missing rows and every series across pages', () => {
  const data = series(6);
  const first = renderToStaticMarkup(<ChartDataTable data={data} timezone="UTC" />);
  expect(first).toContain('>777</td>');
  expect(first).toContain('>blocks.missingShort</td>');
  expect(first).toContain('1–50 of 66');
  expect(bodyRows(first)).toBe(50);

  const last = renderToStaticMarkup(<SeriesDataTable data={data} timezone="UTC" initialPage={2} />);
  expect(last).toContain('51–66 of 66');
  expect(last).toContain('>Extra series 6</td>');
  expect(bodyRows(last)).toBe(16);
});

it('offers a page-number field once the samples run past two pages', () => {
  expect(renderToStaticMarkup(<ChartDataTable data={series(6)} timezone="UTC" />)).not.toContain('aria-label="pagination.page"');
  const many = renderToStaticMarkup(<ChartDataTable data={series(100)} timezone="UTC" />);
  expect(many).toContain('aria-label="pagination.page"');
  expect(many).toContain('/ 4</span>');
  // Other tables keep the plain previous/next footer.
  expect(renderToStaticMarkup(<Pagination page={1} pageSize={10} total={100} onPage={vi.fn()} />)).not.toContain('<input');

  const onPage = vi.fn();
  for (const [typed, shown, called] of [['3', '3', 3], ['99', '4', 4], ['', '1', null], ['1', '1', null]] as const) {
    onPage.mockClear();
    const input = { value: typed };
    goToTyped({ currentTarget: input as HTMLInputElement }, 1, 4, onPage);
    expect(input.value).toBe(shown);
    if (called === null) expect(onPage).not.toHaveBeenCalled();
    else expect(onPage).toHaveBeenCalledWith(called);
  }
});

it('keeps every heatmap cell reachable and uses sample numbers for static series', () => {
  const points = Array.from({ length: 101 }, (_, i) => ({ x: i, y: 'checkout', value: i }));
  const html = renderToStaticMarkup(<ChartDataTable data={{ kind: 'heatmap', points }} />);
  expect(bodyRows(html)).toBe(50);
  expect(html).toContain('1–50 of 101');
  const spark = renderToStaticMarkup(<ChartDataTable data={{ kind: 'line', time_x: false,
    series: [{ label: 'samples', points: [[0, 70], [1, 80]] }] }} />);
  expect(spark).toContain('>1</td>');
  expect(spark).not.toContain('00:00:00');
});
