import { renderToStaticMarkup } from 'react-dom/server';
import { expect, it, vi } from 'vitest';
import { CountFilter, DetailTable, StateTimeline, TrendLine } from '../src/index.js';

const props = { label: 'CPU', step: 5, range: [0, 25] as const, missing: 'No observations', gapLabel: 'Missing samples',
  formatTime: (at: number) => `t=${at}`, formatValue: (v: number) => `${v}%` };

it('breaks lines at explicit and omitted samples and keeps isolated zeros inspectable', () => {
  const html = renderToStaticMarkup(<TrendLine {...props} points={[[0, 9], [5, 1], [10, null], [15, 7], [25, 0]]} />);
  const path = html.match(/<path d="([^"]+)" stroke="currentColor"/)?.[1];
  expect(path?.match(/M/g)).toHaveLength(3);
  expect(path?.match(/L/g)).toHaveLength(1);
  expect(html).toContain('aria-valuetext="t=25 · 0%"');
  expect(html).toContain('Missing samples');
  expect(renderToStaticMarkup(<TrendLine {...props} points={[[10, null], [26, 0]]} />)).toContain('No observations');
});

it('keeps filter counts and sorted table values separate from missing values', () => {
  const html = renderToStaticMarkup(<>
    <CountFilter label="State" options={[{ value: 'unknown', label: 'Unknown', count: 0 }]} value="unknown" onChange={vi.fn()} />
    <DetailTable label="Samples" rows={[{ id: 'a', count: 0 }, { id: 'b', count: null }]} rowKey={row => row.id}
      columns={[{ key: 'count', label: 'Count', render: row => row.count, sort: 'ascending', onSort: vi.fn() }]} missing="Unknown" />
    <StateTimeline label="Changes" items={[{ key: 'a', status: 'Observed', time: '16:35', detail: 0 }]} />
  </>);
  expect(html).toContain('aria-checked="true"');
  expect(html).toContain('>0</span>');
  expect(html).toContain('aria-sort="ascending"');
  expect(html).toContain('>0</td>');
  expect(html).toContain('>Unknown</td>');
  expect(html).toContain('aria-label="Changes"');
  expect(html).toContain('16:35');
});
