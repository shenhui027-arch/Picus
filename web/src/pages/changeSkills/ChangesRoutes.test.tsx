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

  it('reads every open change across pages at the maximum page size', async () => {
    const all = Array.from({ length: 450 }, (_, i) => change(450 - i));
    const paths: string[] = [];
    const items = await fetchAllChanges('open', async path => {
      paths.push(path);
      const params = new URLSearchParams(path.split('?')[1]);
      const page = Number(params.get('page'));
      const size = Number(params.get('page_size'));
      return { items: all.slice((page - 1) * size, page * size), total: all.length };
    });
    expect(paths).toEqual([1, 2, 3].map(page => changeListPath('open', page, changePageSizeMax)));
    expect(items.map(item => item.id)).toEqual(all.map(item => item.id));
  });

  it('stops on a short page and drops rows repeated by a shifting list', async () => {
    const pages = [
      { items: Array.from({ length: changePageSizeMax }, (_, i) => change(1000 - i)), total: 260 },
      // A new change pushed the last row of page 1 onto page 2, and some rows were closed meanwhile.
      { items: [change(1000 - changePageSizeMax + 1), change(10)], total: 202 },
    ];
    const fetchPage = vi.fn(async (path: string) => pages[Number(new URLSearchParams(path.split('?')[1]).get('page')) - 1]!);
    const items = await fetchAllChanges('open', fetchPage);
    expect(fetchPage).toHaveBeenCalledTimes(2);
    expect(items).toHaveLength(changePageSizeMax + 1);
    expect(new Set(items.map(item => item.id)).size).toBe(items.length);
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
