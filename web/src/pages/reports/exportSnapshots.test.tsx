import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import { strFromU8, unzipSync } from 'fflate';
import i18next from 'i18next';
import { renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider, initReactI18next } from 'react-i18next';
import { MemoryRouter } from 'react-router';
import { expect, it, vi } from 'vitest';
import common from '../../locales/en/common.json';
import investigate from '../../locales/en/investigate.json';
import reports from '../../locales/en/reports.json';
import simplified from '../../locales/zh-CN/reports.json';
import traditional from '../../locales/zh-TW/reports.json';
import { TooltipProvider } from '../../ui';
import * as pageApi from './api';
import { PageView } from './blocks/PageView';
import * as documentI18n from './documentI18n';
import { buildOfflineHtml } from './exportHtml';
import { exportPanel } from './exportPanel';
import { loadVersionPanel } from './exportPanelSource';
import { exportPlan, sameProjection } from './exportPlan';
import { ReportExportDocument } from './ReportExportDocument';
import { buildVersionExportDoc } from './reportDoc';
import { buildPptx } from './reportPptx';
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

function translator(language = 'en') {
  const inst = i18next.createInstance();
  void inst.use(initReactI18next).init({
    lng: language, fallbackLng: 'en', defaultNS: 'reports',
    resources: { en: { reports, common, investigate }, 'zh-CN': { reports: simplified }, 'zh-TW': { reports: traditional } },
    interpolation: { escapeValue: false }, initAsync: false,
  });
  return inst;
}

function render(data: VersionExport, layout: 'document' | 'slides' | 'reader', format: 'html' | 'pdf' = 'html') {
  const inst = translator(data.language);
  const html = renderToStaticMarkup(
    <I18nextProvider i18n={inst}>
      <QueryClientProvider client={new QueryClient()}>
        <TooltipProvider>
          {layout === 'reader' ? <MemoryRouter><PageView snapshot={data.snapshot} reading /></MemoryRouter>
            : <ReportExportDocument data={data} layout={layout} format={format} />}
        </TooltipProvider>
      </QueryClientProvider>
    </I18nextProvider>,
  );
  return layout === 'reader' ? html.replace(/<[^>]+>/g, '') : buildOfflineHtml('Checkout latency', data.version, data.language, html, '');
}

it.each([['en', reports], ['zh-CN', simplified], ['zh-TW', traditional]] as const)(
  'keeps frozen ranking provenance and visible rows in print and Office files (%s)', async (language, locale) => {
    const data = version();
    data.language = language;
    data.partial = false;
    const categories = Array.from({ length: 10 }, (_, i) => ({ label: `api-${i}`, value: 10 - i }));
    data.snapshot.blocks = ['example', 'bound'].map((key, i) => ({
      key, type: 'chart', width: 'full', state: 'ok', refs: ['display:' + key], title: key, truncated: i === 0,
      data: { kind: 'bar', orientation: 'horizontal', categories: categories.slice(0, i === 0 ? 8 : 10) },
    }));
    data.snapshot.sources = [
      { ref: 'display:example', kind: 'show_ui', min_role: 'viewer', meta: {
        title: 'm42:E8', provenance: { origin: 'model', verification: 'unverified', original_count: 10, displayed_count: 8 },
      } },
      { ref: 'display:bound', kind: 'show_ui', min_role: 'viewer', meta: {
        datasource: 'log_stats', provenance: { origin: 'source', verification: 'verified', evidence_ref: 'm42:E4',
          original_count: 10, displayed_count: 10 },
      } },
    ];
    const labels = locale.chart.provenance;
    const doc = buildVersionExportDoc(data, language, undefined, 'UTC', 'docx');
    expect(doc.summary.points[0].text).toContain(labels.model);
    expect(doc.summary.points[0].text).toContain('8/10');
    const sources = doc.sections.flatMap(section => section.figures.map(figure => figure.source));
    expect(sources[0]).toContain(labels.model);
    expect(sources[0]).toContain('8/10');
    expect(sources[0]).not.toContain(labels.source);
    expect(sources[1]).toContain(labels.source);
    expect(sources[1]).toContain('[m42:E4]');
    expect(sources[1]).toContain('10/10');
    const word = await buildReportDocx(doc, { language, timezone: 'UTC', renderFigure: async () => null });
    const document = unzipSync(new Uint8Array(await word.arrayBuffer()));
    const deck = await buildPptx(null, data, 'UTC', language);
    expect(deck.unavailable).toBe(0);
    const ppt = unzipSync(new Uint8Array(await deck.blob.arrayBuffer()));
    const slides = Object.entries(ppt).filter(([name]) => /^ppt\/slides\/slide\d+\.xml$/.test(name))
      .map(([, xml]) => strFromU8(xml)).join('');
    for (const content of [render(data, 'reader'), render(data, 'document', 'pdf'), strFromU8(document['word/document.xml']), slides]) {
      for (const expected of [labels.model, '8/10', labels.source, '[m42:E4]', '10/10']) expect(content).toContain(expected);
      expect(content).not.toMatch(/m42:E8|display:example|display:bound/);
    }
    const workbooks = Object.entries(ppt).filter(([name]) => name.endsWith('.xlsx'))
      .map(([, bytes]) => Object.values(unzipSync(bytes)).map(xml => strFromU8(xml)).join(''));
    expect(workbooks.some(xml => xml.includes('api-7') && !xml.includes('api-8'))).toBe(true);
    expect(workbooks.some(xml => xml.includes('api-9'))).toBe(true);
  },
);

it('rebuilds both frozen log views from the authorized version and refuses stale or hidden panels', async () => {
  const data = version();
  const block = data.snapshot.blocks[1];
  block.title = 'Filtered logs';
  block.data = {
    columns: columns('level', 'line'), rows: [{ c1: 'error', c2: null }],
    figure: { component: 'OpsView', operation: {
      kind: 'logs', tool: 'query_logql', ref: 'E2', captured_at: end, items: [{ level: 'error' }],
    } },
  };
  const read = vi.spyOn(pageApi, 'fetchVersionExport').mockResolvedValue(data);
  const lang = vi.spyOn(documentI18n, 'loadReportI18n').mockResolvedValue(translator());
  const live = { cloneNode: vi.fn() };
  const meta = { reportId: data.id, version: data.version, reportTitle: 'PRIVATE_REPORT', object: 'PRIVATE_OBJECT' };
  const interactive = { ...block, title: 'PRIVATE_TITLE', takeaway: 'PRIVATE_NOTE',
    data: { columns: columns('level', 'line'), rows: [{ c1: 'error', c2: 'PRIVATE_LOG' }] } };
  try {
    for (const mode of ['chart', 'table'] as const) {
      const panel = await loadVersionPanel(7, 3, block.key, 'table', mode);
      expect(panel?.title).toBe('Filtered logs');
      expect(panel?.meta.timezone).toBe('Asia/Taipei');
      const html = renderToStaticMarkup(panel!.body);
      expect(html).toContain('error');
      expect(html).not.toMatch(/PRIVATE_|data-figure-target/);
    }
    const options = { title: 'PRIVATE_TITLE', resolveSliceLabel: () => '', unavailable: 'unavailable',
      legendLabels: { series: '', peak: '', avg: '', last: '' } };
    read.mockResolvedValueOnce({ ...data, snapshot: { ...data.snapshot, blocks: [interactive] } });
    await expect(loadVersionPanel(7, 3, block.key, 'table', 'table')).resolves.toBeUndefined();
    read.mockResolvedValueOnce({ ...data, version: 4 });
    await expect(exportPanel(interactive, live as unknown as HTMLElement, 'svg', meta, options)).rejects.toThrow('unavailable');
    data.snapshot.sources = [];
    await expect(exportPanel(interactive, live as unknown as HTMLElement, 'clipboard-png2x', meta, options)).rejects.toThrow('unavailable');
    expect(read).toHaveBeenCalledTimes(5);
    expect(read).toHaveBeenLastCalledWith(7, 3);
    expect(live.cloneNode).not.toHaveBeenCalled();
  } finally {
    read.mockRestore();
    lang.mockRestore();
  }
});

function verify(output: string) {
  for (const expected of ['32.07%', '24.019 ms', '08:00:15–08:00:45', 'Asia/Taipei', 'm3:E8',
    reports.export.partial, reports.export.queryOmitted]) expect(output.includes(expected), expected).toBe(true);
  expect(output.match(/PRIVATE_\w+|QAPROMCANARY|HIDDENQAFIELD|America\/Los_Angeles|display:ui-2/g)).toBeNull();
}

it('exports the requested chart version without reusing reader text, samples or file metadata', async () => {
  const data = version();
  data.language = 'zh-TW';
  const block = data.snapshot.blocks[0];
  block.type = 'chart';
  block.title = 'API';
  block.data = { kind: 'line', time_x: false, series: [{ label: '服務', points: [[0, 5], [1, 0]] }] };
  const read = vi.spyOn(pageApi, 'fetchVersionExport').mockResolvedValue(data);
  const url = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:authorized');
  const link = { download: '', click: vi.fn(), remove: vi.fn() };
  vi.stubGlobal('document', {
    createElement: (tag: string) => tag === 'canvas' ? { getContext: () => null } : link,
    body: { appendChild: vi.fn() },
  });
  vi.stubGlobal('window', { setTimeout: vi.fn() });
  try {
    await exportPanel({ ...block, title: 'PRIVATE_TITLE',
      data: { kind: 'bar', categories: [{ label: 'PRIVATE_SAMPLE', value: 20 }] },
    }, null, 'svg', { reportId: 7, version: 3, reportTitle: 'PRIVATE_REPORT', object: 'PRIVATE_OBJECT',
      sourceSummary: 'PRIVATE_SOURCE', timezone: 'America/Los_Angeles' }, {
      title: 'PRIVATE_HEADING', resolveSliceLabel: () => 'PRIVATE_SLICE',
      legendLabels: { peak: 'PRIVATE_PEAK', avg: 'PRIVATE_AVG', last: 'PRIVATE_LAST', series: 'PRIVATE_SERIES' },
    });
    const output = await (url.mock.calls[0][0] as Blob).text();
    expect(read).toHaveBeenCalledWith(7, 3);
    expect(output).toContain('服務: 峰值 5 · 當前 0');
    expect(output).toContain('Checkout latency · v3 · Asia/Taipei');
    expect(output).not.toMatch(/PRIVATE_|America\/Los_Angeles/);
    expect(link.download).toBe('API.svg');
  } finally {
    vi.unstubAllGlobals();
    read.mockRestore();
    url.mockRestore();
  }
});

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
