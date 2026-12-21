import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { strFromU8, unzipSync } from 'fflate';
import i18next from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider, initReactI18next } from 'react-i18next';
import { expect, it, vi } from 'vitest';
import common from '../../locales/en/common.json';
import investigate from '../../locales/en/investigate.json';
import reports from '../../locales/en/reports.json';
import { TooltipProvider } from '../../ui';
import { buildOfflineHtml } from './exportHtml';
import { exportPlan, sameProjection } from './exportPlan';
import { ReportExportDocument } from './ReportExportDocument';
import { buildVersionExportDoc } from './reportDoc';
import { buildReportDocx } from './reportWord';
import type { VersionExport } from './types';

vi.mock('../../i18n', () => ({ default: { language: 'en', t: (key: string) => key } }));

const start = '2026-12-10T00:00:15Z', end = '2026-12-10T00:00:45Z';
const columns = (...names: string[]) => names.map((label, i) => ({ key: 'c' + (i + 1), label }));
function version(): VersionExport {
  return {
    id: 7, version: 3, status: 'published', language: 'en', partial: true,
    published_at: end, exported_at: end, timezone: 'America/Los_Angeles',
    snapshot: {
      timezone: 'Asia/Taipei',
      header: { title: 'Checkout latency', summary: 'Payment spans account for most of the request time.' },
      sources: [
        { ref: 'E7', kind: 'query_promql', min_role: 'viewer', meta: {
          query: 'QAPROMCANARY', title: 'PRIVATE_META', datasource: 'PRIVATE_CONNECTOR',
          window_start: start, window_end: end, samples: 0, step_seconds: 5,
        } },
        { ref: 'display:ui-2', kind: 'show_ui', min_role: 'viewer', meta: { title: 'm3:E8' } },
      ],
      blocks: [
        { key: 'spans', type: 'table', title: 'Request path', width: 'full', state: 'ok', refs: ['E7'], data: {
          columns: columns('service', 'duration_ms', 'offset_ms', 'error_rate'),
          rows: [{ c1: 'checkout', c2: 32.07, c3: 0, c4: 0.3207, hidden: 'HIDDENQAFIELD' },
            { c1: 'payment', c2: 24.019, c3: 3.5, c4: 0 }],
          figure: { component: 'OpsView', operation: {
            kind: 'trace', tool: 'get_trace', ref: 'E7', captured_at: end, partial: true,
            items: [{ service: 'checkout', duration_ms: 32.07, offset_ms: 0, error_rate: 0.3207 },
              { service: 'payment', duration_ms: 24.019, offset_ms: 3.5, error_rate: 0 }],
          } },
        } },
        { key: 'map', type: 'table', title: 'Order flow', width: 'full', state: 'ok', refs: ['display:ui-2'], data: {
          columns: columns('type', 'id', 'label', 'from', 'to', 'details'),
          rows: [{ c1: 'node', c2: 'a', c3: 'Gateway' }, { c1: 'node', c2: 'b', c3: 'Orders & DB' },
            { c1: 'edge', c3: 'write', c4: 'a', c5: 'b' }],
          figure: { component: 'Topology', direction: 'LR',
            nodes: [{ id: 'a', label: 'Gateway' }, { id: 'b', label: 'Orders & DB' }],
            edges: [{ from: 'a', to: 'b', label: 'write' }] },
        } },
        { key: 'rates', type: 'table', title: 'Service state', width: 'full', state: 'ok', data: {
          columns: [{ key: 'title' }, { key: 'query' }, { key: 'c3', label: 'token' }],
          rows: [{ title: 'Auth', query: 'PRIVATE_QUERY', c3: 'PRIVATE_TOKEN' }], total: 2,
        } },
        { key: 'stale', type: 'text', title: 'Unavailable evidence', width: 'full', state: 'missing',
          data: { text: 'PRIVATE_STALE' }, takeaway: 'PRIVATE_STALE' },
      ],
    },
  };
}

function render(data: VersionExport, layout: 'document' | 'slides') {
  const inst = i18next.createInstance();
  void inst.use(initReactI18next).init({
    lng: 'en', resources: { en: { reports, common, investigate } }, defaultNS: 'reports',
    interpolation: { escapeValue: false }, initAsync: false,
  });
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={inst}>
      <QueryClientProvider client={new QueryClient()}>
        <TooltipProvider>
          <ReportExportDocument data={data} layout={layout} format="html" />
        </TooltipProvider>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  return buildOfflineHtml('Checkout latency', data.version, data.language, html, '');
}

function verify(output: string) {
  for (const expected of ['32.07%', '24.019 ms', '08:00:15–08:00:45', 'Asia/Taipei', 'm3:E8',
    reports.export.partial, reports.export.queryOmitted]) expect(output.includes(expected), expected).toBe(true);
  expect(output.match(/PRIVATE_\w+|QAPROMCANARY|HIDDENQAFIELD|America\/Los_Angeles|display:ui-2/g)).toBeNull();
}

it('keeps verified figures beside their data in both offline layouts and escapes node labels', () => {
  const data = version();
  const doc = buildVersionExportDoc(data, 'en', undefined, 'UTC', 'html');
  expect(doc.sections.flatMap(s => s.figures).map(f => f.svg?.svg)).toEqual([
    expect.stringContaining('32.07 ms'), expect.stringContaining('Orders &amp; DB'),
  ]);
  for (const layout of ['document', 'slides'] as const) {
    const html = render(data, layout);
    verify(html);
    expect(html.includes('<script')).toBe(false);
    expect(html.includes('Orders &amp; DB')).toBe(true);
  }
});

it('retains the original readings and reports failed image rendering in the actual DOCX package', async () => {
  const doc = buildVersionExportDoc(version(), 'en', undefined, 'UTC', 'docx');
  const blob = await buildReportDocx(doc, { language: 'en', timezone: 'UTC', renderFigure: async () => null });
  const zip = unzipSync(new Uint8Array(await blob.arrayBuffer()));
  const xml = Object.entries(zip).filter(([key]) => /\.(xml|rels)$/.test(key)).map(([, value]) => strFromU8(value)).join('');
  verify(xml);
  expect(xml.includes(reports.export.imageMissing)).toBe(true);
});

it('distinguishes permission changes, missing data, truncated rows and fallback in the manifest', () => {
  const data = version();
  expect(sameProjection(data, { ...data, partial: false })).toBe(false);
  Object.assign(data.snapshot.blocks[1].data!, { figure: { component: 'Invalid' } });
  const manifest = exportPlan(data, 'pdf');
  expect(manifest.issues.map(row => [row.blockKey, row.issue, row.handling])).toEqual([
    ['', 'restricted', 'omitted'], ['spans', 'partial', 'marked'], ['spans', 'interactive', 'static'],
    ['map', 'unsupported', 'table'], ['rates', 'truncated', 'marked'], ['rates', 'private', 'omitted'],
    ['stale', 'missing', 'marked'],
  ]);
  expect(JSON.stringify(manifest)).not.toMatch(/PRIVATE_|QAPROMCANARY|HIDDENQAFIELD/);
});

it('uses the report language for collection intervals in both citations and the source appendix', () => {
  const data = version();
  data.language = 'zh-TW';
  data.snapshot.sources[0].meta!.step_seconds = 60;
  const doc = buildVersionExportDoc(data, data.language, undefined, 'UTC', 'pptx');
  const source = doc.appendices.find(a => a.letter === 'A')!.items[0].body;
  expect(source).toContain('1 分鐘');
  expect(doc.sections.flatMap(s => s.figures)[0].source).toContain('1 分鐘');
});
