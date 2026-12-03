import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter, Route, Routes } from 'react-router';
import { describe, expect, it, vi } from 'vitest';
import changeSkills from '../../locales/en/changeSkills.json';
import ui from '../../locales/en/ui.json';
import { TooltipProvider } from '../../ui';
import {
  changeCursorMaxPages,
  changeCursorPath,
  changeListPath,
  changePageParam,
  changePageSizeMax,
  fetchAllChanges,
  lastChangePage,
  type ChangeRecord,
} from './api';
import { ChangesRoutes } from './ChangesRoutes';

vi.mock('../../i18n', async () => ({ default: (await import('i18next')).createInstance() }));
vi.mock('../../ui/Time', async importOriginal => ({ ...await importOriginal<typeof import('../../ui/Time')>(), Ago: () => null }));

function change(id: number): ChangeRecord {
  return {
    id, title: `change ${id}`, component: 'nginx', from_version: '', to_version: '', created_by: 'ops',
    created_at: '2026-12-01T10:00:00Z', status: 'open', note: '', window_count: 1, host_count: 1,
    command_count: 1, failed_count: 0, gap_count: 0,
  };
}

describe('change list paging helpers', () => {
  it('reads only positive integer pages from the URL', () => {
    expect(changePageParam(null)).toBe(1);
    expect(changePageParam('')).toBe(1);
    expect(changePageParam('0')).toBe(1);
    expect(changePageParam('-3')).toBe(1);
    expect(changePageParam('2.5')).toBe(1);
    expect(changePageParam('abc')).toBe(1);
    expect(changePageParam('7')).toBe(7);
  });

  it('computes the last page and the request path', () => {
    expect(lastChangePage(0)).toBe(1);
    expect(lastChangePage(50)).toBe(1);
    expect(lastChangePage(51)).toBe(2);
    expect(changeListPath('', 3)).toBe('/changes?page=3&page_size=50');
    expect(changeListPath('open', 1, 200)).toBe('/changes?page=1&page_size=200&status=open');
  });

  it('builds the cursor request path', () => {
    expect(changeCursorPath('open', '')).toBe('/changes?cursor=&page_size=200&status=open');
    expect(changeCursorPath('', 'abc')).toBe('/changes?cursor=abc&page_size=200');
  });

  /** A fake list endpoint in cursor mode: open rows newest first, the cursor is the last id returned. */
  function cursorServer(open: Map<number, ChangeRecord>) {
    const paths: string[] = [];
    const fetchPage = vi.fn(async (path: string) => {
      paths.push(path);
      const params = new URLSearchParams(path.split('?')[1]);
      expect(params.has('cursor')).toBe(true);
      expect(params.has('page')).toBe(false);
      const cursor = params.get('cursor')!;
      const size = Number(params.get('page_size'));
      const rows = [...open.values()].sort((x, y) => y.id - x.id).filter(row => cursor === '' || row.id < Number(cursor));
      const items = rows.slice(0, size);
      const next = rows.length > size ? String(items[items.length - 1]!.id) : '';
      return { items, total: open.size, next_cursor: next };
    });
    return { fetchPage, paths };
  }

  it('reads every open change by cursor until the cursor runs out', async () => {
    const open = new Map(Array.from({ length: 450 }, (_, i) => [i + 1, change(i + 1)] as const));
    const { fetchPage, paths } = cursorServer(open);
    const items = await fetchAllChanges('open', fetchPage);
    expect(paths).toEqual([
      changeCursorPath('open', ''),
      changeCursorPath('open', String(450 - changePageSizeMax + 1)),
      changeCursorPath('open', String(450 - 2 * changePageSizeMax + 1)),
    ]);
    expect(items.map(item => item.id)).toEqual(Array.from({ length: 450 }, (_, i) => 450 - i));
  });

  it('keeps the oldest open change when the newest is closed between batches (#618)', async () => {
    const open = new Map(Array.from({ length: 201 }, (_, i) => [i + 1, change(i + 1)] as const));
    const server = cursorServer(open);
    const fetchPage = vi.fn(async (path: string) => {
      const result = await server.fetchPage(path);
      // The newest change is closed right after the first batch of 200 is read.
      if (fetchPage.mock.calls.length === 1) open.delete(201);
      return result;
    });
    const items = await fetchAllChanges('open', fetchPage);
    expect(fetchPage).toHaveBeenCalledTimes(2);
    expect(items).toHaveLength(201);
    expect(items.map(item => item.id)).toContain(1);
    expect(new Set(items.map(item => item.id)).size).toBe(items.length);
  });

  it('drops repeated rows and stops on an empty or repeated cursor', async () => {
    const fetchPage = vi.fn()
      .mockResolvedValueOnce({ items: [change(3), change(2)], total: 3, next_cursor: 'c1' })
      .mockResolvedValueOnce({ items: [change(2), change(1)], total: 3, next_cursor: 'c1' });
    const items = await fetchAllChanges('open', fetchPage);
    expect(fetchPage).toHaveBeenCalledTimes(2);
    expect(items.map(item => item.id)).toEqual([3, 2, 1]);
  });

  it('stops after the maximum number of batches', async () => {
    let n = 0;
    const fetchPage = vi.fn(async () => ({ items: [change(++n)], total: 0, next_cursor: `c${n}` }));
    const items = await fetchAllChanges('open', fetchPage);
    expect(fetchPage).toHaveBeenCalledTimes(changeCursorMaxPages);
    expect(items).toHaveLength(changeCursorMaxPages);
  });
});

describe('change list page', () => {
  async function render(url: string, page: number, data: { items: ChangeRecord[]; total: number }) {
    const i18n = createInstance();
    await i18n.init({ lng: 'en', resources: { en: { changeSkills, ui } } });
    const client = new QueryClient();
    client.setQueryData(['me'], { username: 'admin', role: 'admin' });
    client.setQueryData(['changes', 'list', '', page], data);
    return renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <MemoryRouter initialEntries={[url]}>
            <Routes>
              <Route path="/changes/*" element={<TooltipProvider><ChangesRoutes /></TooltipProvider>} />
            </Routes>
          </MemoryRouter>
        </QueryClientProvider>
      </I18nextProvider>,
    );
  }

  it('takes the page from the URL', async () => {
    const html = await render('/changes?page=2', 2, { items: [change(70), change(69)], total: 120 });
    expect(html).toContain('change 70');
    expect(html).toContain('51');
    expect(html).toContain('100');
    expect(html).toContain('120');
  });

  it('shows an empty page with a way back when the URL is past the end', async () => {
    const html = await render('/changes?page=999', 999, { items: [], total: 120 });
    expect(html).toContain(changeSkills.change.pastEnd);
    expect(html).toContain('Go to the last page (3)');
    expect(html).toContain(changeSkills.change.firstPage);
    expect(html).not.toContain(changeSkills.change.empty);
  });

  it('offers only the first page when there are no changes at all', async () => {
    const html = await render('/changes?page=4', 4, { items: [], total: 0 });
    expect(html).toContain(changeSkills.change.pastEnd);
    expect(html).not.toContain('Go to the last page');
    expect(html).toContain(changeSkills.change.firstPage);
  });
});
