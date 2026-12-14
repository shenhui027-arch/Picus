import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter, Route, Routes } from 'react-router';
import { expect, it } from 'vitest';
import { loadDocumentI18n } from '../../i18n';
import { DocumentPage } from './DocumentPage';

it('opens only the case’s visible source report at its published version and returns to the filtered list', async () => {
  const i18n = await loadDocumentI18n('en', ['knowledge', 'postmortem', 'reports', 'toolsets', 'ui']);
  const client = new QueryClient();
  const stamp = '2026-12-14T08:00:00Z';
  client.setQueryData(['me'], { role: 'viewer' });
  client.setQueryData(['knowledge', 'document', 19], {
    id: 19, title: 'Slow jobs', type: 'case', path: 'cases/investigation-73.md',
    report_id: 73, incident_id: 42, updated_at: stamp, imported_at: stamp,
    sections: [], links: [], backlinks: [],
  });
  const render = (sourceId: number, search = '') => {
    client.setQueryData(['pages', 'gallery', { source: 'report', sourceId: 73 }], {
      items: [{ id: 8, current_version: 3, source_type: 'report', source_id: sourceId }],
    });
    return renderToStaticMarkup(
      <I18nextProvider i18n={i18n}>
        <QueryClientProvider client={client}>
          <MemoryRouter initialEntries={[{
            pathname: '/knowledge/documents/19', search, state: { knowledgeSearch: '?tab=documents&type=case&q=jobs&page=2' },
          }]}>
            <Routes><Route path="/knowledge/documents/:id" element={<DocumentPage />} /></Routes>
          </MemoryRouter>
        </QueryClientProvider>
      </I18nextProvider>,
    );
  };
  const html = render(73);
  expect(html).toContain('href="/knowledge?tab=documents&amp;type=case&amp;q=jobs&amp;page=2"');
  expect(html).toContain('href="/incidents/42?report=73#investigation"');
  expect(html).toContain('href="/reports/8/v/3?read=1"');
  expect(render(74)).not.toContain('/reports/');

  const compared = '?comparePage=8&compareVersion=2&section=1&version=document-hash';
  const page = {
    id: 8, source_type: 'report', source_id: 73, version: 2, title: 'Operator title', status: 'rejected',
    snapshot: { header: { verdict: 'root_cause', summary: 'Saved summary' }, blocks: [
      { type: 'evidence', state: 'ok', data: { rows: [{ ref: 'E7', finding: 'P99 increased' }] } },
    ] },
  };
  client.setQueryData(['pages', 'detail', 8, 2], page);
  const comparison = render(73, compared);
  expect(comparison).toContain('Operator title');
  expect(comparison).toContain('Saved summary');
  expect(comparison).toContain(i18n.t('reports:detail.rejectedRootCause'));
  expect(comparison).toContain('href="/reports/8/v/2?evidence=E7"');
  expect(comparison).toContain('href="/reports/8/v/2?read=1"');
  expect(comparison).not.toContain('/reports/8/v/3');
  expect(render(73, '?comparePage=8&compareVersion=2x')).not.toContain('/reports/');
  expect(render(74, compared)).not.toContain('Saved summary');
  client.setQueryData(['pages', 'detail', 8, 2], { ...page, source_id: 74 });
  expect(render(73, compared)).not.toContain('Saved summary');
});
