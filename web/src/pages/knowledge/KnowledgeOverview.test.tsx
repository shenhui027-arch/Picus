import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { createInstance } from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it } from 'vitest';
import common from '../../locales/en/common.json';
import knowledge from '../../locales/en/knowledge.json';
import ui from '../../locales/en/ui.json';
import { TooltipProvider } from '../../ui';
import type { KnowledgeDocument } from './api';
import { deriveDailyFromLoaded, KnowledgeFlowPanel } from './KnowledgeCharts';
import { KnowledgeOverview } from './KnowledgeOverview';

const makeDoc = (overrides: Partial<KnowledgeDocument>): KnowledgeDocument => ({
  id: 1,
  title: 'Runbook',
  type: 'runbook',
  format: 'markdown',
  source: 'manual',
  owner: '',
  path: 'runbook.md',
  size_bytes: 100,
  chunks: 3,
  updated_at: '2026-12-19T02:00:00Z',
  imported_at: '2026-12-19T02:00:00Z',
  imported_by: 'admin',
  version: 'v1',
  needs_review: false,
  incident_id: null,
  repo_id: null,
  service: '',
  environment: '',
  verified_at: null,
  needs_verification: false,
  ...overrides,
});

it('derives exact daily buckets and baseline only when all documents are loaded', () => {
  const now = new Date(2026, 11, 19, 12, 0, 0);
  const docs = [
    makeDoc({ id: 1, chunks: 2, imported_at: new Date(2026, 10, 1, 9, 0, 0).toISOString(), incident_id: 10 }),
    makeDoc({ id: 2, chunks: 5, imported_at: new Date(2026, 11, 18, 10, 0, 0).toISOString(), repo_id: 2 }),
    makeDoc({ id: 3, chunks: 4, imported_at: new Date(2026, 11, 19, 8, 0, 0).toISOString() }),
  ];

  expect(deriveDailyFromLoaded(docs, 4, [], 14, now)).toBeNull();

  const derived = deriveDailyFromLoaded(docs, 3, [], 14, now);
  expect(derived).not.toBeNull();
  expect(derived!.daily).toHaveLength(14);
  expect(derived!.baseline.documents).toBe(1);
  expect(derived!.baseline.chunks).toBe(2);
  expect(derived!.daily[12].documents).toBe(1);
  expect(derived!.daily[12].chunks).toBe(5);
  expect(derived!.daily[13].documents).toBe(1);
  expect(derived!.daily[13].chunks).toBe(4);
  expect(derived!.bySource).toEqual({ manual: 1, case: 1, repo: 1 });
});

it('shows one ordered path for matching documents and keeps the chart for distinct destinations', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', fallbackLng: false, resources: { en: { knowledge, ui } } });
  const render = (docs: KnowledgeDocument[], total = docs.length) => renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <TooltipProvider><KnowledgeFlowPanel docs={docs} totalDocs={total} /></TooltipProvider>
    </I18nextProvider>,
  );
  const doc = makeDoc({ incident_id: 7, type: 'case' });
  const other = { ...doc, id: 2, incident_id: 8 };
  const path = render([doc, other], 9);
  const stages = Array.from(path.matchAll(/<li\b[^>]*>(.*?)<\/li>/gs), match => match[1].replace(/<[^>]+>/g, ''));
  expect(stages).toEqual([knowledge.overview.sources.case, knowledge.type.case, knowledge.list.status.indexed]);
  expect(path).toContain(i18n.t('knowledge:overview.reuseFlowScope', { shown: 2, total: 9 }));
  expect(render([doc]).replace(/<[^>]+>/g, '')).toMatch(/1 document$/);
  expect(render([doc, { ...other, needs_review: true }])).toContain(`aria-label="${ui.chart.toggleView}"`);
  expect(render([])).toBe('');
});

it('renders 4 KPI cards, defaults to cumulative line mode, and shows governance counts without duplicate mini donut', async () => {
  const i18n = createInstance();
  await i18n.init({ lng: 'en', fallbackLng: false, resources: { en: { common, knowledge, ui } } });
  const client = new QueryClient();
  client.setQueryData(['knowledge', 'stats', 30], {
    documents: 4,
    by_type: { sop: 0, runbook: 0, case: 4, manual: 0 },
    by_source: { manual: 0, case: 4, repo: 0 },
    added_this_week: 4,
    chunks: 12,
    needs_review: 1,
    last_imported_at: '2026-12-19T02:00:00Z',
    unresolved_links: 2,
    days: 30,
    baseline: { documents: 0, chunks: 0, embedded_chunks: 0, repos: 0 },
    daily: Array.from({ length: 30 }, (_, i) => ({
      date: `2026-12-${String(i + 1).padStart(2, '0')}`,
      documents: i === 29 ? 4 : 0,
      chunks: i === 29 ? 12 : 0,
      embedded_chunks: 0,
      repos: 0,
    })),
  });
  client.setQueryData(['knowledge', 'documents', { type: '', q: '', page: 1, service: '', environment: '' }], {
    items: [makeDoc({ id: 1, type: 'case', chunks: 12, incident_id: 9 })],
    total: 4,
  });
  client.setQueryData(['knowledge', 'repos'], { items: [], total: 0 });
  client.setQueryData(['knowledge', 'index'], { state: 'off', reason: '', extension: { available: false }, spaces: [], sources: [], errors: [] });
  client.setQueryData(['knowledge', 'facets'], { service: [], environment: [], owner: [] });

  const html = renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter>
          <TooltipProvider>
            <KnowledgeOverview />
          </TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );

  expect(html).toContain('data-count="4"');
  expect(html).toContain('RAG passages');
  expect(html).toContain('Governance');
  expect(html).toContain('1 to review · 2 broken links');
  expect(html).toContain('aria-checked="true"');
  expect(html).toContain('Cumulative');
  // The duplicate mini-donut was removed from the Documents KPI card, leaving only the bottom By type Donut.
  const donutCount = (html.match(/chart-ring-enter/g) ?? []).length;
  expect(donutCount).toBe(1);
});
