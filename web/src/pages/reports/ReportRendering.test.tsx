import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { ReactNode } from 'react';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import i18n from '../../i18n';
import { TooltipProvider } from '../../ui';
import { readChartTheme } from '../../ui/chart/theme';
import { MessageList } from '../assistant/MessageList';
import { ReportPanel } from '../investigate/ReportPanel';
import type { Report } from '../investigate/api';
import { ReportsGalleryPage } from './ReportsGalleryPage';
import { TemplateLibrary } from './TemplateLibrary';
import { PageView } from './blocks/PageView';
import type { GalleryResult, PageDetail, PageSummary } from './types';

vi.mock('../../i18n', async () => {
  const { createInstance } = await import('i18next');
  const files = import.meta.glob<Record<string, unknown>>('../../locales/en/*.json', { eager: true, import: 'default' });
  const en = Object.fromEntries(Object.entries(files).map(([path, data]) => [path.split('/').at(-1)!.slice(0, -5), data]));
  const instance = createInstance();
  await instance.init({ lng: 'en', fallbackLng: false, defaultNS: 'common', resources: { en }, interpolation: { escapeValue: false } });
  return { default: instance };
});

// The live relative-time ticker is independent of the initial report render.
vi.mock('../../ui/Time', async importOriginal => ({
  ...await importOriginal<typeof import('../../ui/Time')>(),
  Ago: ({ at }: { at: string }) => <time dateTime={at} />,
}));

function render(node: ReactNode, client = new QueryClient(), path = '/') {
  return renderToStaticMarkup(
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={[path]}>
          <TooltipProvider>{node}</TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>,
  );
}

const timestamp = '2026-11-24T00:00:00Z';

it('renders the dual-axis template as a labeled two-color SVG example', () => {
  const client = new QueryClient();
  client.setQueryData(['pages', 'templates'], { items: [{
    key: 'error-latency-dual-axis', title: '错误率与延迟', version: 1, entrypoints: ['assistant'],
    skills: [], slots: [], blocks: [{ key: 'signals', type: 'chart', kind: 'line', palette: 'signals', width: 'full', slots: [] }],
    cover: ['signals'], example: true,
  }] });
  const html = render(<TemplateLibrary />, client);
  const theme = readChartTheme();
  expect(html).toContain('Error rate and latency');
  expect(html).toContain(i18n.t('reports:templates.exampleBadge'));
  expect(html).toContain('>order-api (%)<');
  expect(html).toContain('>order-api (ms)<');
  expect(html).toContain('>Peak<');
  expect(html).toContain('>Average<');
  const seriesColors = [...html.matchAll(/<path\b[^>]*stroke="([^"]+)"[^>]*stroke-width="2"/g)]
    .map(([, color]) => color);
  expect(seriesColors).toEqual(expect.arrayContaining([theme.danger, theme.accent]));
});

it('renders a published page on its assistant reply using the receipt version and cover data', () => {
  const client = new QueryClient();
  const title = 'Checkout latency report';
  const receipt = { page_id: 7, version: 2, path: '/reports/7' };
  client.setQueryData<PageDetail>(['pages', 'detail', 7, 2], {
    id: 7,
    kind: 'conversation',
    source_type: 'conversation',
    source_id: 23,
    owner_id: 1,
    visibility: 'private',
    language: 'en',
    title,
    summary: '',
    object: 'checkout',
    status: 'done',
    current_version: 3,
    version: 2,
    version_path: '/reports/7/v/2',
    published_at: timestamp,
    updated_at: timestamp,
    path: receipt.path,
    open_path: receipt.path,
    cover: [{
      key: 'latency',
      type: 'chart',
      kind: 'bar',
      state: 'ok',
      data: { categories: [{ label: 'checkout', value: 42 }] },
    }],
    partial: false,
    can_manage_visibility: false,
    can_delete: false,
    snapshot: { header: { title }, blocks: [], sources: [] },
  });
  const html = render(<MessageList
    messages={[{ message: {
      id: 12, role: 'assistant', content: 'Here is the report.', status: 'complete',
      error: '', notice: '', model_name: 'model', run_id: 1, created_at: timestamp,
      pages: [receipt],
    } }]}
    liveId={null}
    notices={[]}
    loadStep={vi.fn()}
    enterAfter={12}
    retryId={null}
    onRetry={vi.fn()}
    answering={null}
  />, client, '/assistant/23');

  const card = html.match(/<article\b[^>]*>[\s\S]*?<\/article>/)?.[0];
  expect(card).toMatch(/<a\b[^>]*href="\/reports\/7"[^>]*>Checkout latency report<\/a>/);
  expect(card).toContain('>checkout</span>');
  expect(card).toContain('>42</span>');
  expect(card).toContain('>v2<');
});

it('renders a verified value at its UTF-8 byte range and labels an unavailable block', () => {
  const html = render(<PageView partial snapshot={{
    header: {
      title: '峰值为42 ms',
      interpolations: [{ at: 'header.title', ref: 'E1', pick: 'series.max', value: 42, unit: 'ms', format: 'ms', text: '42 ms', start: 9, end: 14 }],
    },
    blocks: [{ type: 'stats', key: 'throughput', title: 'Throughput', width: 'half', state: 'missing' }],
    sources: [],
  }} />);

  expect(html).toContain('峰值为');
  expect(html).toContain(`aria-label="${i18n.t('reports:blocks.interpolatedValue', { value: '42 ms' })}"`);
  expect(html).toContain('aria-label="Throughput"');
  expect(html).toContain(i18n.t('reports:blocks.missingData'));
  expect(html).toContain(i18n.t('reports:detail.partialNotice'));
});

it('renders the filtered gallery page and links a report to both its snapshot and its investigation', () => {
  const client = new QueryClient();
  const item: PageSummary = {
    id: 7,
    kind: 'investigation',
    source_type: 'report',
    source_id: 19,
    owner_id: 1,
    visibility: 'platform',
    language: 'en',
    title: 'API connection pool exhausted',
    summary: '',
    object: 'api',
    status: 'confirmed',
    current_version: 2,
    updated_at: timestamp,
    path: '/reports/7',
    open_path: '/incidents/23?report=19',
    cover: null,
    partial: true,
    can_manage_visibility: false,
    can_delete: false,
  };
  client.setQueryData<GalleryResult>(['pages', 'gallery', { tab: 'investigation', q: 'api', mine: true, page: 2 }], {
    items: [item],
    counts: { all: 25, investigation: 25, inspection: 0, brief: 0, conversation: 0 },
    total: 25,
    page: 2,
    page_size: 24,
  });

  const html = render(<ReportsGalleryPage />, client, '/reports?tab=investigation&q=api&mine=true&page=2');

  expect(html).toMatch(/<a\b[^>]*href="\/reports\/7"[^>]*>API connection pool exhausted<\/a>/);
  const open = i18n.t('reports:gallery.open');
  expect(html).toMatch(new RegExp(`<a\\b[^>]*href="/incidents/23\\?report=19"[^>]*>${open}</a>`));
  expect(html).toContain(i18n.t('reports:gallery.partialBadge'));
  expect(html).toContain(i18n.t('ui:pagination.range', { from: 25, to: 25, total: 25 }));
});

const legacyReport: Report = {
  id: 19,
  incident_id: 23,
  trigger: 'auto',
  requested_by: '',
  status: 'awaiting_review',
  reason_code: '',
  model_name: '',
  run_id: null,
  root_cause: '数据库连接池耗尽 [E1]。后续排查确认没有其他瓶颈。',
  object: 'api',
  window_start: timestamp,
  window_end: null,
  evidence: null,
  gaps: null,
  trace_resume: [],
  actions: null,
  tool_calls: 0,
  duration_ms: 1000,
  created_at: timestamp,
  started_at: null,
  finished_at: timestamp,
  reviewed_by_name: '',
  reviewed_at: null,
  review_note: '',
};

function renderInvestigation(report: Report) {
  const client = new QueryClient();
  client.setQueryData(['investigate', 'incident', '23'], {
    report,
    history: [],
    auto: { enabled: true, severities: [], model_configured: true },
    group: null,
  });
  return render(<ReportPanel incidentId={23} />, client, '/incidents/23');
}

it('shows the legacy first sentence without raw citations and keeps the full narrative folded', () => {
  const html = renderInvestigation(legacyReport);

  expect(html).toContain('数据库连接池耗尽');
  expect(html).toContain(i18n.t('investigate:panel.expandConclusion'));
  expect(html).not.toContain('[E1]');
  expect(html).not.toContain('后续排查确认没有其他瓶颈');
});

it('prefers the new headline and surfaces structured refutation with its evidence reference', () => {
  const html = renderInvestigation({
    ...legacyReport,
    headline: 'API pool saturation',
    evidence: [{ ref: 'E2', step_id: 2, tool: 'query_promql', finding: 'Upstream error rate was steady' }],
    refutation_checks: [{ check: 'Checked for upstream failures', result: 'held', refs: ['E2'] }],
  });

  expect(html).toContain('API pool saturation');
  expect(html).not.toContain('数据库连接池耗尽');
  expect(html).toContain('Checked for upstream failures');
  expect(html).toContain(`aria-label="${i18n.t('reports:checklist.pass')}"`);
  expect(html).toMatch(/<button\b[^>]*>E2<\/button>/);
});
