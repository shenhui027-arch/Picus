import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it, vi } from 'vitest';
import { TooltipProvider } from '../ui';
import { A2uiReplyContext, PanelViewContext } from './context';
import { RankingWarnings } from './evidence';
import { rowRange, rowTsv, selectedRows, tablePageSize, visibleRows } from './tableRows';
import { TableView } from './TableView';

vi.mock('./source', () => ({
  useSource: (id: string) => id === '_picus_0' ? { step_id: 7, component_id: 'raw-table' } : undefined,
}));

it('selects and subtracts ranges in displayed order across pages without partial overflow', () => {
  const order = [8, 16, 12, 7, 6, 9, 3, 1, 2, 5, 4, 10];
  expect(rowRange(order, [8], 4, 12)).toEqual([1, 2, 3, 4, 5, 6, 7, 8, 9, 12]);
  expect(rowRange(order, [8, 16, 7], 16, 7, true)).toEqual([8]);
  expect(rowRange(Array.from({ length: 101 }, (_, i) => i), [], 0, 100)).toBeNull();
});

it('keeps source indices across pages, filtering and selected-only comparison', () => {
  const source = Array.from({ length: 28 }, (_, i) => ['app-' + i, 100 - i]);
  const columns = ['Name', 'Latency'];
  const sorted = visibleRows(source, columns, '', undefined, { column: 1, direction: 'ascending' }, 'en');
  const first = selectedRows([], sorted[0]);
  const both = selectedRows(first, sorted[tablePageSize]);
  expect(both).toEqual([17, 27]);
  expect(visibleRows(source, columns, 'APP-0', undefined, undefined, 'en')).toEqual([0]);
  expect(visibleRows(source, columns, 'APP-0', both, { column: 1, direction: 'ascending' }, 'en')).toEqual([27, 17]);
  expect(selectedRows(both, 17)).toEqual([27]);
  expect(source[0]).toEqual(['app-0', 100]);
});

it('sorts compatible durations, preserves raw decimal precision and puts gaps last in both directions', () => {
  const rows = [['1s', '1.202%'], ['75ms', '1.201%'], [null, '—'], ['3min', '1.300%'], ['—', null]];
  const order = (column: number, direction: 'ascending' | 'descending') =>
    visibleRows(rows, ['Time', 'Rate'], '', undefined, { column, direction }, 'en');
  expect(order(0, 'ascending')).toEqual([1, 0, 3, 2, 4]);
  expect(order(0, 'descending')).toEqual([3, 0, 1, 2, 4]);
  expect(order(1, 'ascending')).toEqual([1, 0, 3, 2, 4]);
  expect(visibleRows([['1.2%'], [1.12]], ['Rate (%)'], '', undefined, { column: 0, direction: 'ascending' }, 'en')).toEqual([1, 0]);
});

it('preserves sub-millisecond timestamp order across time zones, stability on ties, and source row indices (#835)', () => {
  const a = '2026-12-24T09:10:00.123000001+08:00';
  const b = '2026-12-24T01:10:00.123000002Z';
  const aSameUtc = '2026-12-24T01:10:00.123000001Z';
  const reversed = [[b, 'second'], [a, 'first']];
  const asc = visibleRows(reversed, ['Time', 'Event'], '', undefined, { column: 0, direction: 'ascending' }, 'en');
  expect(asc).toEqual([1, 0]);
  // Selecting the first visible sorted row still references its original source index.
  expect(selectedRows([], asc[0])).toEqual([1]);

  const forward = [[a, 'first'], [b, 'second']];
  const desc = visibleRows(forward, ['Time', 'Event'], '', undefined, { column: 0, direction: 'descending' }, 'en');
  expect(desc).toEqual([1, 0]);
  expect(selectedRows([], desc[0])).toEqual([1]);

  // Truly identical sub-millisecond instants across offsets keep original input order.
  const tied = [[a, 'tz'], [aSameUtc, 'utc']];
  expect(visibleRows(tied, ['Time', 'Event'], '', undefined, { column: 0, direction: 'ascending' }, 'en')).toEqual([0, 1]);
  expect(visibleRows(tied, ['Time', 'Event'], '', undefined, { column: 0, direction: 'descending' }, 'en')).toEqual([0, 1]);
});

it('caps row references without blocking deselection and quotes multiline copies', () => {
  const full = Array.from({ length: 100 }, (_, i) => i);
  expect(selectedRows(full, 100)).toBe(full);
  expect(selectedRows(full, 0)).toHaveLength(99);
  expect(rowTsv(['a\tb', 'c"d', 'e\nf'])).toBe('"a\tb"\t"c""d"\t"e\nf"');
});

it('only enables a saved table, projects the correct draft and mounts a single page', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: { a2ui: {
    rankingMismatch: 'ranking warning', provenance: { count: 'Row count' }, table: { compare: 'Compare selected ({{count}})' },
  } } } } });
  const rows = Array.from({ length: 22 }, (_, i) => ['service-' + i, i ? null : '95.11%']);
  const onSelect = vi.fn();
  const render = (componentId: string, step = 7, title?: string, caption?: string) => {
    const reply = {
      historical: true, messageId: 11, onSelect,
      selections: [{ ref: { message_id: 11, step_id: step, kind: 'table' as const, component_id: 'raw-table', rows: [0, 20] }, label: 'selected' }],
    };
    return renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <TooltipProvider>
          <A2uiReplyContext.Provider value={reply}>
            <RankingWarnings.Provider value={new Set(['_picus_0'])}>
              <TableView componentId={componentId} rows={rows} columns={['Service', 'Rate (%)']} title={title} caption={caption} />
            </RankingWarnings.Provider>
          </A2uiReplyContext.Provider>
        </TooltipProvider>
      </I18nextProvider>,
    );
  };
  const html = render('_picus_0', 7, 'Service details');
  expect(html).toContain('<table aria-label="Service details"');
  expect(html).toContain('>Service details</button>');
  expect(render('_picus_0', 7, undefined, 'Status')).toContain('<table aria-label="Status"');
  expect(render('_picus_0', 7, 'Service details', 'Last five minutes')).toContain('>Last five minutes</span>');
  expect(render('_picus_0', 7, 'Status', 'Status').match(/>Status</g)).toHaveLength(1);
  expect(html.match(/role="checkbox"/g)).toHaveLength(tablePageSize);
  expect(html.match(/aria-checked="true"/g)).toHaveLength(1);
  expect(html).toContain('ranking warning');
  expect(html).toContain('95.11');
  expect(html).toContain('—');
  expect(html).not.toContain('service-10');
  // An untitled interactive table retains its heading even with no current selection.
  const idle = render('_picus_0', 81);
  const picked = render('_picus_0');
  expect(idle).not.toContain('aria-checked="true"');
  expect(idle).toContain('Row count 22');
  expect(picked).toContain('Row count 22');
  expect(idle).not.toContain('Compare selected');
  expect(picked).toContain('aria-label="Compare selected (2)"');
  expect(render('unknown')).not.toContain('role="checkbox"');
  expect(onSelect).not.toHaveBeenCalled();
});

it('restores the filtered page on a fresh surface and discards obsolete sort and row coordinates', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { assistant: {} } } });
  const views = new Map([['_picus_0', new Map<string, unknown>([
    ['search', true], ['query', 'api'], ['page', 2],
    ['sort', { column: 1, name: 'Latency', direction: 'descending' }],
  ])]]);
  const reply = {
    messageId: 11, onSelect: vi.fn(),
    selections: [{ ref: { message_id: 11, step_id: 7, component_id: 'raw-table', kind: 'table' as const, rows: [0, 99] }, label: 'old' }],
  };
  const render = (columns: string[], rows: (string | number)[][]) => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <TooltipProvider>
        <A2uiReplyContext.Provider value={reply}>
          <PanelViewContext.Provider value={views}>
            <TableView componentId="_picus_0" columns={columns} rows={rows} />
          </PanelViewContext.Provider>
        </A2uiReplyContext.Provider>
      </TooltipProvider>
    </I18nextProvider>,
  );
  const data = Array.from({ length: 12 }, (_, i) => [i, 'api-' + i]);
  const updated = render(['Latency', 'Service'], [...data, [123, 'web']]);
  expect(updated).toContain('aria-sort="descending"');
  expect(updated).toContain('api-0');
  expect(updated).not.toContain('api-2');
  expect(updated).not.toContain('aria-checked="true"');
  const smaller = render(['Service'], [['api-4'], ['worker']]);
  expect(smaller).toContain('api-4');
  expect(smaller).not.toContain('worker');
  expect(smaller).toContain('value="api"');
  expect(smaller).not.toContain('aria-sort=');
  expect(reply.onSelect).not.toHaveBeenCalled();
});
