import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { expect, it } from 'vitest';
import { ChartSelectionProvider } from '../../../../packages/ui/src/chartSelection';
import { PageRenderContext } from './RichText';
import { TableBlock } from './TableBlock';

it('enables only pinned interactive report rows and preserves sub-minute precision in a static table', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', resources: { en: { reports: { table: { values: { unknown: 'Unknown' } } } } } });
  const client = new QueryClient();
  client.setQueryData(['system-info'], { site: { timezone: 'UTC' } });
  const rows = Array.from({ length: 12 }, (_, i) => ({ at: '2026-11-25T04:53:12.394Z', status: 'unmapped_status', name: 'svc-' + i }));
  const data = { rows, columns: [{ key: 'name' }, { key: 'at' }, { key: 'status' }] };
  const render = (staticMode: boolean, version?: number) => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <ChartSelectionProvider scope="report" limit={32} renderControls={() => null}>
          <PageRenderContext.Provider value={{ sources: new Map(), staticMode, exportMeta: { reportId: 2, version, timezone: 'UTC' } }}>
            <TableBlock blockKey="service" data={data} />
          </PageRenderContext.Provider>
        </ChartSelectionProvider>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  expect(render(false, 1).match(/aria-selected="false"/g)).toHaveLength(10);
  expect(render(false)).not.toContain('aria-selected');
  const paper = render(true, 1);
  expect(paper).toContain('svc-11');
  expect(paper).toContain('2026-11-25 04:53:12.394');
  expect(paper).toContain('Unknown');
  expect(paper).not.toMatch(/unmapped_status|aria-selected|<button/);
});
