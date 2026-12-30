import { QueryClient, QueryClientProvider } from '@tanstack/react-query';
import type { MouseEvent, ReactNode } from 'react';
import { renderToReadableStream, renderToStaticMarkup } from 'react-dom/server';
import { I18nextProvider } from 'react-i18next';
import { MemoryRouter, Route, Routes } from 'react-router';
import { expect, it, vi } from 'vitest';
import i18n from '../../i18n';
import { Button, TooltipProvider } from '../../ui';
import { MessageList } from '../assistant/MessageList';
import { RcaEvidence } from '../investigate/RcaEvidence';
import { ReportPanel } from '../investigate/ReportPanel';
import type { Report } from '../investigate/api';
import { ImpactFacts } from '../postmortem/parts';
import { ReportDiffPage } from './ReportDiffPage';
import { ReportsPage } from './ReportsPage';
import { ReportExportDocument } from './ReportExportDocument';
import { TemplateLibrary } from './TemplateLibrary';
import { PageView } from './blocks/PageView';
import ChartBlock from './blocks/chart/ChartBlock';
import { PreviewChartSvg } from './blocks/chart/PreviewChartSvg';
import { CoverPreview } from './blocks/Thumbnails';
import type { ChartBlockDataExt } from '../../ui/chart/buildOption';
import { RankingBlock } from './blocks/VisualBlocks';
import * as sizing from './blocks/useNarrowWidth';
import { prerenderSnapshotCharts } from './blocks/chart/ssrChart';
import { buildOfflineHtml } from './exportHtml';
import { buildVersionExportDoc, formatExportFileName } from './reportDoc';
import { displayTakeaway } from './format';
import type { ChartBlockData, GalleryResult, PageDetail, PageSummary, PageTemplate, PersonalTemplate, ResolvedBlock, VersionDiff, VersionExport } from './types';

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

// Mock the Button module itself so library components built on it (CopyButton) are seen too.
vi.mock('../../ui/Button', async importOriginal => {
  const mod = await importOriginal<typeof import('../../ui/Button')>();
  return { ...mod, Button: vi.fn(mod.Button) };
});

function providers(node: ReactNode, client: QueryClient, path: string) {
  return (
    <I18nextProvider i18n={i18n}>
      <QueryClientProvider client={client}>
        <MemoryRouter initialEntries={[path]}>
          <TooltipProvider>{node}</TooltipProvider>
        </MemoryRouter>
      </QueryClientProvider>
    </I18nextProvider>
  );
}

function render(node: ReactNode, client = new QueryClient(), path = '/') {
  return renderToStaticMarkup(providers(node, client, path));
}

async function renderRoute(client: QueryClient, path: string) {
  const routes = <Routes><Route path="/reports/*" element={<ReportsPage />} /></Routes>;
  const stream = await renderToReadableStream(providers(routes, client, path));
  await stream.allReady;
  return new Response(stream).text();
}

const timestamp = '2026-11-24T00:00:00Z';

it('keeps preview and snapshot SVG colours bound to their own container theme', () => {
  const data: ChartBlockData = { kind: 'donut', slices: [{ value: 2, label: 'api' }, { value: 1, key: 'fail' }] };
  for (const staticMode of [false, true]) {
    const svg = render(<PreviewChartSvg data={data} staticMode={staticMode} />);
    expect(svg).toContain('stroke="var(--chart-cat-1)"');
    expect(svg).toContain('stroke="var(--color-bad)"');
  }
});

it('breaks the cover stroke and area at explicit nulls and missing intervals, and draws isolated samples as dots', () => {
  const start = Date.parse(timestamp);
  const samples: [number, number | null][] = [[0, 1], [1, 2], [2, null], [3, 3], [4, 4], [7, 5]];
  const data: ChartBlockDataExt = {
    kind: 'area',
    series: [{
      label: 'Requests', step_ms: 60_000,
      points: samples.map(([minute, value]) => [start + minute * 60_000, value]),
    }],
  };
  const html = render(<CoverPreview title="Gapped report" cover={[{ type: 'chart', key: 'requests', state: 'ok', data }]} />);

  const stroke = html.match(/<path d="([^"]+)" fill="none" stroke=/)?.[1];
  const area = html.match(/<path d="([^"]+)" fill="url\(#/)?.[1];
  expect(stroke?.match(/M[\d.]+/g)).toEqual(['M0.0', 'M120.0']);
  expect(stroke?.match(/L[\d.]+/g)).toEqual(['L40.0', 'L160.0']);
  expect(area?.match(/L[\d.]+ 44 L[\d.]+ 44 Z/g)).toEqual(['L40.0 44 L0.0 44 Z', 'L160.0 44 L120.0 44 Z']);
  expect(html).toMatch(/<circle cx="280" cy="3" r="2.5"/);
});

it('shows the coverage warning on frozen charts, tables and static previews without filling a missing hour', () => {
  const start = Date.parse(timestamp);
  const end = start + 3_600_000;
  const data: ChartBlockData = { kind: 'area', time_x: true, window: [start, end], series: [{
    label: 'Checkout', step_ms: 15_000, points: [[start, 1], [end, 1]],
    coverage: { queried: [start, end], observed: [start, end], partial: true, gaps: [[start + 15_000, end - 15_000]] },
  }] };
  const preview = render(<PreviewChartSvg data={data} staticMode />);
  const table = render(<ChartBlock data={data} frozen viewMode="table" hideToolbar />);
  for (const html of [preview, table, render(<ChartBlock data={data} frozen hideToolbar />)]) {
    expect(html).toContain(i18n.t('reports:chart.coverage.gaps'));
  }
  expect(preview.match(/<circle\b/g)).toHaveLength(2);
  expect(preview).not.toContain('<path');
  expect(table.match(/<tbody\b[^>]*>(.*?)<\/tbody>/s)?.[1].match(/<tr\b/g)).toHaveLength(2);
});

it('keeps KPI mini-trends split at missing and null samples but connects confirmed downsampled data', () => {
  const start = Date.parse(timestamp);
  const end = start + 3_600_000;
  const points: [number, number][] = [[start, 1], [end, 3]];
  const data: ChartBlockData = { kind: 'line', time_x: true, series: [
    { label: 'Gap', step_ms: 15_000, points },
    { label: 'Null', sampling: 'irregular', points: [points[0], [start + 15_000, null], points[1]] },
    { label: 'Thinned', step_ms: 15_000, points, coverage: { queried: [start, end], observed: [start, end], partial: false, gaps: [] } },
  ] };
  const blocks: ResolvedBlock[] = data.series!.map(({ label }) => ({
    type: 'stats', key: label, title: label, width: 'half', state: 'ok',
    data: { items: ['series.last', 'series.max'].map(pick => ({ ref: label, pick, value: 3, state: 'ok' })) },
  }));
  blocks.push({ type: 'chart', key: 'trend', width: 'full', state: 'ok', data });
  const html = render(<PageView snapshot={{ header: { title: 'KPI' }, blocks, sources: [] }} staticMode />);
  const cards = html.match(/<article\b[^>]*>.*?<\/article>/gs) ?? [];
  const warning = i18n.t('reports:chart.coverage.gaps');
  expect(cards.map(card => card.includes(warning))).toEqual([true, true, false]);
  expect(cards.map(card => card.match(/<path d="([^"]+)" fill="none" stroke=/)?.[1].match(/[ML]/g)))
    .toEqual([['M', 'M'], ['M', 'M'], ['M', 'L']]);
});

it('keeps saved assistant figures inspectable in reading mode without live drilldown or export controls', () => {
  const ref = 'display:ui-41-1';
  const data: ChartBlockData = {
    kind: 'line', unit: 'ms', time_x: false, explore_url: '/grafana/explore',
    series: [{ label: 'web', points: [[0, 7], [1, null], [2, 13]] }, { label: 'jobs', points: [[0, 10], [1, 1], [2, 2]] }],
  };
  const block: ResolvedBlock = { type: 'chart', key: 'ui-41-1', refs: [ref], width: 'full', title: 'Latency', state: 'ok', data };
  const snapshot = {
    header: { title: 'Saved reply' }, blocks: [block],
    sources: [{ ref, kind: 'show_ui', min_role: 'viewer', meta: { captured_at: timestamp } }],
  };
  for (const reading of [true, false]) {
    const html = render(<PageView snapshot={snapshot} reading={reading} />);
    expect(html).toContain('Saved snapshot');
    expect(html).toContain('Source verification unknown');
    expect(html).toContain('aria-label="View data table"');
    expect(html).not.toContain('href="/grafana/explore"');
  }
  const paper = render(<PageView snapshot={snapshot} staticMode />);
  expect(paper).not.toContain('Saved snapshot');
  expect(paper).toContain('Source verification unknown');
  expect(paper).not.toContain('aria-label="View data table"');
  const client = new QueryClient();
  const table = render(<ChartBlock data={data} frozen viewMode="table" hideToolbar />, client);
  expect(table.match(/<tbody[^>]*>(.*?)<\/tbody>/s)?.[1].match(/<tr\b/g)).toHaveLength(6);
  expect(table).toContain('>web</td>');
  expect(table).toContain('>jobs</td>');
  expect(table).toContain('>13</td>');
  expect(table).toContain(i18n.t('reports:blocks.missingShort'));
  expect(client.getQueryCache().getAll()).toHaveLength(0);
});

const exportClocks = ['2026-11-25T02:00:00Z', '2026-11-26T02:00:00Z'];
const frozenVersion: VersionExport = {
  id: 7, version: 2, published_at: '2026-11-24T18:00:00Z', exported_at: exportClocks[0],
  timezone: 'Asia/Taipei', language: 'en', status: 'done',
  snapshot: {
    header: { title: 'Checkout report', generated_at: '2026-11-24T02:00:00Z' },
    blocks: [],
    sources: [],
  },
};
const reportPeriod = { start: '2026-11-23T00:00:00Z', end: '2026-11-23T03:00:00Z' };

function frozenLayouts(data: VersionExport) {
  return [
    render(<PageView snapshot={data.snapshot} preview />),
    render(<PageView snapshot={data.snapshot} staticMode />),
    render(<ReportExportDocument data={data} format="pdf" />),
    render(<ReportExportDocument data={data} layout="slides" format="pptx" />),
  ].map(html => html.replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' '));
}

it('uses the same legacy panel and brief labels in previews, snapshots, paper and slides, preserving explicit keys', () => {
  const data: VersionExport = {
    ...frozenVersion, template_key: 'daily-health-brief',
    snapshot: {
      ...frozenVersion.snapshot,
      blocks: [
        { type: 'stats', key: 'metrics', title: '关键指标', width: 'full', state: 'ok', data: { items: [
          { ref: 'E1', pick: 'alerts', label: '活跃告警', value: 4, state: 'ok' },
          { ref: 'E2', pick: 'active_incidents', label: '未解决事件', value: 3, state: 'ok' },
          { ref: 'E3', pick: 'approvals', label: '活跃告警', label_key: 'pages.briefSlots.approvals', value: 2, state: 'ok' },
        ] } },
        { type: 'table', key: 'services', title: '服务健康', width: 'full', state: 'ok', data: {
          columns: [{ key: 'service' }, { key: 'value' }], rows: [{ service: 'checkout', value: 5 }],
        } },
      ],
    },
  };
  const original = structuredClone(data.snapshot);
  for (const text of frozenLayouts(data)) {
    for (const label of ['Active alerts', 'Unresolved incidents', 'Pending approvals', 'Service health breakdown']) {
      expect(text).toContain(label);
    }
    expect(text).not.toMatch(/活跃告警|未解决事件|服务健康|Alerts overview|Active incidents/);
  }
  expect(data.snapshot).toEqual(original);
});

it.each(['what_if', 'table'] as const)('replays the original negative half result of an unversioned %s snapshot', type => {
  const metric = { label: 'Projected change', expr: 'round(-1.5)', value: -2, display: '-2' };
  const data: VersionExport = {
    ...frozenVersion,
    snapshot: {
      ...frozenVersion.snapshot,
      blocks: [{
        type, key: 'simulation', title: 'Capacity', width: 'full', state: 'ok',
        data: {
          ...(type === 'what_if' && { kind: 'what_if', assumption_source: 'original_reply', baseline: { metrics: [metric] } }),
          columns: ['item', 'kind', 'value', 'detail'].map((label, i) => ({ key: 'c' + (i + 1), label })),
          rows: [{ c1: metric.label, c2: 'metric', c3: metric.display, c4: 'expr=' + metric.expr }],
          figure: { component: 'WhatIf' },
        },
      }],
    },
  };
  const original = structuredClone(data.snapshot);
  for (const text of frozenLayouts(data)) {
    expect(text).toContain(metric.label);
    expect(text).toMatch(/\s[-−]2\s/);
    expect(text).not.toMatch(/\s[-−]1\s/);
  }
  if (type === 'what_if') {
    const doc = buildVersionExportDoc(data, 'en');
    expect(doc.sections.flatMap(section => section.blocks).find(block => block.type === type)?.data)
      .toMatchObject({ baseline: { metrics: [metric] } });
  }
  expect(data.snapshot).toEqual(original);
});

it.each([
  { name: 'single round', number: 1, detect: null, recover: 300, span: 300 },
  { name: 'reopened round', number: 2, detect: 180, recover: 300, span: 2700 },
  { name: 'closed without recovery', number: 2, detect: 180, recover: null, span: null },
])('shows consistent postmortem timings for a $name in the editor, frozen page and exports', ({ number, detect, recover, span }) => {
  const ref = 'postmortem:7';
  const field = (pick: string, value: number | null, unit: string) => ({
    pick, ref, value, unit, state: value === null ? 'missing' : 'ok',
  });
  const data: VersionExport = {
    ...frozenVersion,
    snapshot: {
      ...frozenVersion.snapshot,
      sources: [{ ref, kind: 'postmortem', min_role: 'viewer', source_id: 7 }],
      blocks: [
        {
          type: 'stats', key: 'metrics', width: 'one-third', state: 'ok', data: { items: [
            { label_key: 'pages.postmortem.episodeDetect', ...field('detect_seconds', detect, 's') },
            { label_key: 'pages.postmortem.episodeRecover', ...field('recover_seconds', recover, 's') },
          ] },
        },
        {
          type: 'chart', key: 'metric-1', width: 'half', state: 'ok', data: {
            kind: 'line', series: [{ label: 'Latency', points: [[Date.parse(timestamp), 1]] }],
          },
        },
        {
          type: 'kv', key: 'impact', width: 'one-third', state: 'ok', data: { pairs: [
            { label_key: 'pages.postmortem.episodeNumber', field: field('episode_number', number, '') },
            { label_key: 'pages.postmortem.episodeCount', field: field('episode_count', number, 'count') },
            { label_key: 'pages.postmortem.incidentSpan', field: field('incident_span_seconds', span, 's') },
          ] },
        },
      ],
    },
  };
  const editor = render(<ImpactFacts timezone="UTC" durations={{
    episode_number: number, episode_count: number, incident_span_seconds: span,
    onset_at: detect === null ? null : '2026-11-26T10:37:00Z',
    detected_at: number === 1 ? '2026-11-26T10:00:00Z' : '2026-11-26T10:40:00Z',
    recovered_at: recover === null ? null : number === 1 ? '2026-11-26T10:05:00Z' : '2026-11-26T10:45:00Z',
    duration_seconds: recover === null ? null : recover + (detect ?? 0),
    duration_from: recover === null ? '' : detect === null ? 'detected' : 'onset',
    detect_seconds: detect, recover_seconds: recover,
  }} />);
  const document = render(<ReportExportDocument data={data} templateKey="incident-postmortem" />);
  const slides = render(<ReportExportDocument data={data} templateKey="incident-postmortem" layout="slides" />);
  for (const html of [editor, render(<PageView snapshot={data.snapshot} />), document, slides]) {
    expect(html).toContain('Reviewed episode');
    // The value must immediately follow its label in all four views.
    const facts = html.replace(/<[^>]+>/g, ' ').replace(/\s+/g, ' ');
    expect(facts).toContain('Episode count ' + number + ' ');
    expect(html).toContain('First alert to final recovery');
    // An editable heading can wrap between words in a narrower slide slot.
    expect(facts).toContain('Episode time to detect');
    expect(facts).toContain('Episode time to recover');
    if (recover !== null) expect(html).toMatch(/>5(?: min|<\/span>)/);
    if (detect !== null) expect(html).toMatch(/>3(?: min|<\/span>)/);
    if (number === 2 && span !== null) expect(html).toContain('45 min');
    if (span === null) expect(facts).toMatch(/First alert to final recovery (—|No reliable time point)/);
    if (recover === null) expect(html).toContain('No reliable time point');
  }
  if (span === 2700) {
    const traditional = render(<ReportExportDocument data={{ ...data, language: 'zh-TW' }} templateKey="incident-postmortem" />);
    expect(traditional).toContain('本輪恢復用時');
    expect(traditional).toContain('5 分鐘');
    expect(traditional).toContain('發生輪數');
    expect(traditional).toContain('首次告警至最終恢復');
    expect(traditional).toContain('45 分鐘');
  }
});

it.each(exportClocks)('keeps the frozen generation time on the A4 and HTML cover and footer when exported at %s', exported_at => {
  const data: VersionExport = {
    ...frozenVersion,
    exported_at,
    snapshot: {
      ...frozenVersion.snapshot,
      header: { ...frozenVersion.snapshot.header, period: reportPeriod },
    },
  };
  const a4 = render(<ReportExportDocument data={data} />);
  const offlineHtml = buildOfflineHtml(data.snapshot.header.title, data.version, data.language, a4, '');
  const generatedAt = '2026-11-24 10:00 (Asia/Taipei)';

  for (const html of [a4, offlineHtml]) {
    expect(html).toContain(`<dt>Generated</dt><dd class="report-doc-tabular">${generatedAt}</dd>`);
    expect(html).toContain(`<footer class="report-doc-running-footer">Picus · RPT-7 · v2 · Generated ${generatedAt}</footer>`);
    expect(html).toContain(`content: "Generated ${generatedAt}";`);
  }
});

it('labels the frozen publication time on the A4 and HTML cover and footer when the generation time is missing', () => {
  const data: VersionExport = {
    ...frozenVersion,
    snapshot: {
      ...frozenVersion.snapshot,
      header: { title: frozenVersion.snapshot.header.title, period: reportPeriod },
    },
  };
  const a4 = render(<ReportExportDocument data={data} />);
  const offlineHtml = buildOfflineHtml(data.snapshot.header.title, data.version, data.language, a4, '');
  const publishedAt = '2026-11-25 02:00 (Asia/Taipei)';

  for (const html of [a4, offlineHtml]) {
    expect(html).toContain(`<dt>Published</dt><dd class="report-doc-tabular">${publishedAt}</dd>`);
    expect(html).toContain(`Picus · RPT-7 · v2 · Published ${publishedAt}</footer>`);
    expect(html).toContain(`content: "Published ${publishedAt}";`);
    expect(html).not.toContain('<dt>Generated</dt>');
  }
  expect(buildVersionExportDoc(data, 'zh-TW').meta.footer).toContain(`釋出於 ${publishedAt}`);
});

it.each([
  [frozenVersion.snapshot.header.generated_at, '20261124'],
  [undefined, '20261125'],
])('keeps the offline filename date fixed with generation time %s and no report period or source window', (generated_at, date) => {
  const filenames = exportClocks.map(exported_at => {
    const snapshot = {
      ...frozenVersion.snapshot,
      header: { ...frozenVersion.snapshot.header, generated_at },
    };
    const doc = buildVersionExportDoc({ ...frozenVersion, exported_at, snapshot }, frozenVersion.language);
    return formatExportFileName(doc);
  });

  expect(filenames).toEqual([`Analysis-Brief-${date}-v2.html`, `Analysis-Brief-${date}-v2.html`]);
});

it('shows an unknown generation time when a frozen version only has a report period', () => {
  const data: VersionExport = {
    ...frozenVersion,
    published_at: undefined,
    snapshot: {
      ...frozenVersion.snapshot,
      header: { title: frozenVersion.snapshot.header.title, period: reportPeriod },
    },
  };

  const html = render(<ReportExportDocument data={data} />);
  expect(html).toContain('<dt>Generated</dt><dd class="report-doc-tabular">Unknown (Asia/Taipei)</dd>');
  expect(html).toContain('Generated Unknown (Asia/Taipei)</footer>');
});

it.each(['reference', 'historical', undefined] as const)('renders topology source kind %s in the dashboard, A4 and offline HTML', kind => {
  const ref = 'topology:incident-7';
  const data: VersionExport = {
    ...frozenVersion,
    snapshot: {
      ...frozenVersion.snapshot,
      timezone: frozenVersion.timezone,
      sources: [{ ref, kind: 'topology', min_role: 'viewer', meta: { kind, captured_at: timestamp } }],
      blocks: [{
        key: 'topology', type: 'topology', title: 'Incident topology', width: 'full', state: 'ok', refs: [ref],
        data: {
          center: '1',
          nodes: [{ id: '1', name: 'checkout' }, { id: '2', name: 'database' }],
          edges: [{ from: '1', to: '2', relation: 'calls' }],
        },
      }],
    },
  };
  const dashboard = render(<PageView snapshot={data.snapshot} />);
  const a4 = render(<ReportExportDocument data={data} />);
  const offline = buildOfflineHtml(data.snapshot.header.title, data.version, data.language, a4, '');
  const referenceTitle = 'Reference topology (at publication)';
  const referenceNote = 'This graph shows dependencies at publication time and does not depict the incident.';

  if (kind === 'reference') {
    for (const html of [dashboard, a4, offline]) {
      expect(html).toContain(referenceTitle);
      expect(html).toContain(referenceNote);
      expect(html).toContain('Captured 2026-11-24 08:00 (Asia/Taipei)');
    }
    expect(dashboard).not.toContain('Incident topology');
    expect(a4).not.toContain('Impact topology spans 2 nodes');
  } else {
    expect(dashboard).toContain('Incident topology');
    expect(a4).toContain('Impact topology spans 2 nodes');
    for (const html of [dashboard, a4, offline]) {
      expect(html).not.toContain(referenceTitle);
      expect(html).not.toContain(referenceNote);
    }
  }
});

it('renders short local times in both alert value labels on screen and in exported HTML', () => {
  const at = '2026-11-25T10:22:33.123Z';
  const timezone = 'America/Los_Angeles';
  const shortTime = new Intl.DateTimeFormat('en', { timeZone: timezone, dateStyle: 'short', timeStyle: 'short' }).format(new Date(at));
  const labels = [
    ['incident_peak', 'Incident window peak'],
    ['latest_alert_value', 'Latest alert-reported value'],
  ];
  const data: VersionExport = {
    id: 7, version: 2, exported_at: timestamp, timezone, language: 'en', status: 'done',
    snapshot: {
      header: { title: 'Checkout report' },
      timezone,
      blocks: [{
        key: 'metrics', type: 'stats', width: 'full', state: 'ok',
        data: {
          items: labels.map(([key]) => ({
            ref: 'report:7', pick: 'metric_peak', value: 900, unit: 'ms', state: 'ok',
            label_key: `pages.metrics.${key}`, label_params: { at, metric: ' · Checkout latency' },
          })),
        },
      }],
      sources: [],
    },
  };
  const outputs = [
    render(<PageView snapshot={data.snapshot} />),
    buildOfflineHtml('Checkout report', data.version, data.language, render(<ReportExportDocument data={data} />), ''),
  ];
  for (const html of outputs) {
    for (const [, label] of labels) {
      expect(html).toContain(`${label} · ${shortTime} · Checkout latency`);
      expect(html).not.toContain(`${label} · ${at}`);
    }
  }
});

it('presents the measured incident peak consistently without rewriting the frozen report', () => {
  const caption = 'API reached its highest plotted value of 23.45678912345% at 11-24 00:00';
  const displayed = caption.replace('23.45678912345%', '23.46%');
  const data: VersionExport = {
    id: 7, version: 1, exported_at: timestamp, timezone: 'UTC', language: 'en', status: 'done',
    template_key: 'rca-investigation',
    snapshot: {
      header: { title: 'Checkout report', report_no: 'INC-7' }, sources: [],
      blocks: [{
        type: 'chart', key: 'metric-1', title: 'Error rate', width: 'full', state: 'ok', takeaway: caption,
        data: { kind: 'line', series: [{ label: 'API', unit: 'ratio', points: [
          [Date.parse(timestamp), 0.2345678912345], [Date.parse(timestamp) + 60000, 0.02],
        ] }] },
      }],
    },
  };
  const before = structuredClone(data);
  const screen = render(<PageView investigation snapshot={data.snapshot} exportMeta={{ reportId: 7 }} />);
  const exported = render(<ReportExportDocument data={data} />);
  for (const html of [screen, exported]) {
    expect(html).toContain(displayed);
    expect(html).not.toContain(caption);
  }
  const { snapshot } = data;
  const block = snapshot.blocks[0];
  const unnumbered = { ...snapshot, header: { title: 'Checkout report' } };
  expect(render(<ReportExportDocument data={{ ...data, snapshot: unnumbered }} />)).toContain(caption);
  const manual = caption.replace('11-24 00:00', '11-24 08:00');
  expect(displayTakeaway({ ...block, takeaway: manual }, snapshot)).toBe(manual);
  expect(displayTakeaway({ ...block, takeaway: manual }, { ...snapshot, timezone: 'Asia/Shanghai' })).toContain('23.46%');
  const chart = block.data as ChartBlockData;
  const threshold = { state: 'ok', value: 0.23456, unit: 'ratio' };
  expect(displayTakeaway({ ...block, data: { ...chart, threshold } }, snapshot)).toBe(caption);
  const slot = { at: 'takeaway', ref: 'E1', pick: 'series.max', value: 0.2345678912345,
    format: 'percent', text: '23.45678912345%', start: caption.indexOf('23.'), end: caption.indexOf('%') + 1 };
  expect(displayTakeaway({ ...block, interpolations: [slot] }, snapshot)).toBe(caption);
  for (const value of [23.45678912345, 0.0004, 99.9999]) {
    const takeaway = caption.replace('23.45678912345', String(value));
    const series = [{ ...chart.series![0], unit: '%', points: [[Date.parse(timestamp), value]] }];
    expect(displayTakeaway({ ...block, takeaway, data: { ...chart, series } }, snapshot))
      .toBe(value === 23.45678912345 ? displayed : takeaway);
  }
  expect(data).toEqual(before);
});

it('keeps the sample coverage summary in the chart controls and the conclusion in the report header', () => {
  const start = Date.parse('2026-11-24T12:13:00Z');
  const end = Date.parse('2026-11-24T13:44:00Z');
  const chart: ChartBlockData = {
    kind: 'line',
    coverage: { observed: [start, end], total: 2, partial: 1 },
    series: [
      { label: 'Cart', points: [[start, 5], [end, 5]], coverage: { observed: [start, end], queried: [start, end], partial: false } },
      { label: 'Checkout', points: [[start + 60_000, 0], [end, 0]], coverage: { observed: [start + 60_000, end], queried: [start, end], partial: true } },
    ],
  };
  const html = render(<PageView snapshot={{
    header: { title: 'Report', points: ['Checkout error rate stayed flat.'] },
    timezone: 'Asia/Taipei',
    blocks: [{ type: 'chart', key: 'signals', title: 'Signals', width: 'full', state: 'ok', data: chart }],
    sources: [],
  }} />);

  const header = html.match(/<header\b.*?<\/header>/s)?.[0];
  const panel = html.match(/<section\b[^>]*data-block-type="chart".*?<\/section>/s)?.[0];
  const summary = 'Sample coverage 20:13–21:44 · 1 of 2 series partially covered';
  expect(header).toContain('Checkout error rate stayed flat.');
  expect(header).not.toContain('Sample coverage');
  expect(panel).toMatch(/<button\b[^>]*aria-haspopup="dialog"[^>]*aria-expanded="false"/);
  expect(panel).toContain(`>${summary}</span>`);
  expect(panel).not.toContain('Partial coverage</');
});

it('shows a revised caption without repeating identical report data', () => {
  const client = new QueryClient();
  const block = (takeaway: string): ResolvedBlock => ({
    type: 'table', key: 'rank', width: 'full', state: 'ok', takeaway,
    data: { columns: [{ key: 'service', label: 'Service' }], rows: [{ service: 'unchanged-api' }] },
  });
  client.setQueryData(['pages', 'detail', 7, 'current'], { title: 'Checkout', current_version: 3 });
  client.setQueryData<VersionDiff>(['pages', 'diff', 7, 2, 3], {
    from: 2, to: 3, blocks: [{ key: 'rank', changes: ['changed'], before: block('latency'), after: block('throughput') }],
  });
  const html = render(<Routes><Route path="/reports/:id/diff" element={<ReportDiffPage />} /></Routes>,
    client, '/reports/7/diff?from=2&to=3');
  expect(html).toContain('latency');
  expect(html).toContain('throughput');
  expect(html).not.toContain('unchanged-api');
});

it('shows both selected versions and the converted delta for a changed metric', () => {
  const client = new QueryClient();
  const stats = (value: number, unit: string): ResolvedBlock => ({
    type: 'stats', key: 'latency', title: 'Checkout latency', width: 'full', state: 'ok',
    data: { items: [{ ref: 'E1', pick: 'series.max', label: 'Peak', value, unit, state: 'ok' }] },
  });
  client.setQueryData<Pick<PageDetail, 'title' | 'current_version'>>(['pages', 'detail', 7, 'current'], {
    title: 'Checkout report', current_version: 3,
  });
  client.setQueryData<VersionDiff>(['pages', 'diff', 7, 1, 3], {
    from: 1, to: 3,
    blocks: [{ key: 'latency', changes: ['changed'], before: stats(750, 'ms'), after: stats(1, 's') }],
  });

  const html = render(
    <Routes><Route path="/reports/:id/diff" element={<ReportDiffPage />} /></Routes>,
    client,
    '/reports/7/diff?from=1&to=3',
  );

  expect(html).toContain(i18n.t('reports:diff.beforeLabel', { version: 1 }));
  expect(html).toContain(i18n.t('reports:diff.afterLabel', { version: 3 }));
  expect(html).toContain('750 ms');
  expect(html).toContain('>1 s<');
  expect(html).toContain('>+250 ms<');
  expect(html).toContain('href="/reports/7/v/1?block=latency"');
  expect(html).toContain('href="/reports/7/v/3?block=latency"');
});

it('compares and links two different brief pages even when both are at version one', () => {
  const client = new QueryClient();
  const block = (title: string): ResolvedBlock => ({
    type: 'text', key: 'finding', title, width: 'full', state: 'ok', data: {},
  });
  client.setQueryData<Pick<PageDetail, 'title' | 'current_version'>>(['pages', 'detail', 8, 'current'], {
    title: 'Daily brief', current_version: 1,
  });
  client.setQueryData<VersionDiff>(['pages', 'diff', 8, 'previous'], {
    from: 1, to: 1, before_path: '/reports/7/v/1', after_path: '/reports/8/v/1',
    blocks: [{ key: 'finding', changes: ['changed'], before: block('Earlier finding'), after: block('Current finding') }],
  });

  const html = render(
    <Routes><Route path="/reports/:id/diff" element={<ReportDiffPage />} /></Routes>,
    client,
    '/reports/8/diff?previous=1',
  );

  expect(html).toContain('href="/reports/7/v/1"');
  expect(html).toContain('href="/reports/8/v/1"');
  expect(html).toContain('Earlier finding');
  expect(html).toContain('Current finding');
  expect(html).not.toContain(i18n.t('reports:diff.singleVersionNotice'));
});

it('exports a fixed-version report with inline styles and SVG, with script-like text escaped', () => {
  const title = 'Checkout </title></style><script>alert(1)</script>';
  const data: VersionExport = {
    id: 7, version: 2, exported_at: timestamp, timezone: 'Asia/Taipei', language: 'en', status: 'done',
    snapshot: {
      header: { title },
      blocks: [{
        key: 'latency', type: 'chart', width: 'full', state: 'ok',
        data: { kind: 'donut', slices: [{ label: 'Checkout API', value: 42 }] },
      }],
      sources: [],
    },
  };
  const css = '.report-static { display: flex; }';
  const html = buildOfflineHtml(title, data.version, data.language, render(<ReportExportDocument data={data} />), css);

  expect(html).toContain('<title>Checkout &lt;/title&gt;&lt;/style&gt;&lt;script&gt;alert(1)&lt;/script&gt; · v2</title>');
  expect(html).toContain('Asia/Taipei');
  expect(html).toMatch(/<svg\b[^>]*><circle\b/);
  expect(html).toContain('Checkout API');
  expect(html).toContain(`<style>${css}`);
  expect(html).not.toMatch(/<script\b|<link\b[^>]*rel="stylesheet"/i);
});

it('embeds the rendered chart in script-free offline HTML with the light presentation theme', async () => {
  const title = 'Checkout health';
  const chart: ResolvedBlock = {
    key: 'requests', type: 'chart', width: 'full', state: 'ok',
    data: { kind: 'bar', categories: [{ label: 'Checkout API', value: 42 }] },
  };
  const data: VersionExport = {
    id: 7, version: 2, exported_at: timestamp, timezone: 'Asia/Taipei', language: 'en', status: 'done',
    snapshot: { header: { title }, blocks: [chart], sources: [] },
  };
  const prerenderedCharts = await prerenderSnapshotCharts([chart], {
    theme: 'light', resolveSliceLabel: (key, fallback) => fallback ?? key ?? '',
  });
  const body = render(<ReportExportDocument data={data} prerenderedCharts={prerenderedCharts} />);
  const html = buildOfflineHtml(title, data.version, data.language, body, '');

  expect(html).toContain('<html lang="en" data-theme="light">');
  expect(html).toContain('<body class="report-theme-light">');
  expect(html).toMatch(/class="report-ssr-chart [^"]*"><svg\b/);
  expect(html).toContain('Checkout API');
  expect(html).toContain("script-src 'none'");
  expect(html).not.toMatch(/<script\b/i);
});

it('keeps the legacy table rows that fit one 16:9 slide and puts the full table in the appendix', () => {
  const services = Array.from({ length: 17 }, (_, index) => `checkout-${String(index + 1).padStart(2, '0')}`);
  const regions = services.map(service => service.replace('checkout', 'zone'));
  const data: VersionExport = {
    id: 7, version: 2, exported_at: timestamp, timezone: 'Asia/Taipei', language: 'en', status: 'done',
    snapshot: {
      header: { title: 'Checkout health' },
      blocks: [{
        key: 'services', type: 'table', width: 'full', state: 'ok',
        data: {
          columns: [{ key: 'service', label: 'Service' }, { key: 'region', label: 'Region' }],
          rows: services.map((service, index) => ({ service, region: regions[index] })),
        },
      }],
      sources: [],
    },
  };
  const html = render(<ReportExportDocument data={data} layout="slides" slideScale={0.75} />);
  const pages = [...html.matchAll(/<section\b[^>]*data-slide-kind="([^"]+)"[^>]*data-slide-number="(\d+)"[^>]*>([\s\S]*?)<\/section>/g)];

  expect(pages.map(([, kind]) => kind)).toEqual(['cover', 'summary', 'table', 'appendix', 'appendix', 'appendix', 'closing']);
  expect(html).toContain('1280px 720px');
  expect(html).toContain('--deck-scale:0.75');
  expect(pages[0][3]).not.toContain('<table');
  const table = pages[2][3];
  // One-line rows under a header and a numbered caption: five fit the slide body.
  expect(table).toContain('Showing 5 of 17 rows · Full list in Appendix B');
  const rows = (page: string) => [...page.matchAll(/<tr\b[^>]*>([\s\S]*?)<\/tr>/g)]
    .flatMap(([, row]) => {
      const cells = [...row.matchAll(/<td\b[^>]*>([^<]+)<\/td>/g)].map(([, value]) => value);
      return cells.length ? [cells] : [];
    });
  const expected = services.map((service, index) => [service, regions[index]]);
  expect(rows(table)).toEqual(expected.slice(0, 5));
  const appendices = pages.slice(3, -1).map(([, , , page]) => page);
  // Orphan rows are balanced across pages. Check both original columns and row order.
  expect(appendices.flatMap(rows)).toEqual(expected);
  for (const appendix of appendices) {
    expect(appendix).toContain('Appendix B');
    expect(rows(appendix).length).toBeGreaterThan(1);
  }
  for (const [index, [, , pageNumber, page]] of pages.entries()) {
    expect(pageNumber).toBe(String(index + 1));
    if (index > 0) {
      expect(page).toContain('RPT-7');
      expect(page.replace(/\s+/g, ' ')).toContain('>' + pageNumber.padStart(2, '0') + ' / ' + pages.length + '<');
    }
  }
});

it('paginates 16:9 evidence appendix entries and keeps full folded counts in both layouts', () => {
  const evidenceRows = (state: string, count: number) =>
    Array.from({ length: count }, (_, index) => ({ ref: `${state}-${index + 1}`, state, tool: 'query_promql' }));
  const findings = evidenceRows('abnormal', 9).map(row => ({ ...row, finding: `Observed ${row.ref}` }));
  const data: VersionExport = {
    id: 7, version: 2, exported_at: timestamp, timezone: 'Asia/Taipei', language: 'en', status: 'done',
    snapshot: {
      header: { title: 'Checkout health' },
      sources: [],
      blocks: [
        {
          key: 'findings', type: 'evidence', width: 'full', state: 'ok',
          data: { rows: findings, counts: { abnormal: 9 }, total: 9 },
        },
        {
          key: 'normal', type: 'evidence', width: 'full', state: 'ok',
          data: { rows: evidenceRows('normal', 9), counts: { normal: 9 }, total: 9 },
        },
        {
          key: 'empty', type: 'evidence', width: 'full', state: 'ok',
          data: {
            rows: [
              ...evidenceRows('empty', 7),
              { ref: 'E8', state: 'empty', tool: 'query_promql', count: 4, refs: ['E8', 'E9'] },
              { ref: 'E12', state: 'empty', tool: 'query_promql', refs: ['E12', 'E13', 'E14'] },
            ],
            counts: { empty: 14 },
            total: 14,
          },
        },
      ],
    },
  };
  const original = structuredClone(data.snapshot);
  const html = buildOfflineHtml('Checkout health', data.version, data.language, render(<ReportExportDocument data={data} layout="slides" />), '');
  const pages = [...html.matchAll(/<section\b[^>]*data-slide-kind="appendix"[^>]*>([\s\S]*?)<\/section>/g)]
    .map(([, page]) => page);
  const itemIds = pages.map(page => [...page.matchAll(/<tr\b[^>]*><td\b[^>]*>([^<]+)<\/td>/g)].map(([, id]) => id));
  const normalTotal = i18n.t('reports:doc.appendix.normalFolded', { count: 9 });
  const emptyTotal = i18n.t('reports:doc.appendix.emptyFolded', { count: 14 });

  expect(itemIds.map(ids => ids.length)).toEqual([6, 5]);
  expect(itemIds.flat().slice(0, findings.length)).toEqual(findings.map(row => row.ref));
  expect(pages[0]).toContain('>1 / 2<');
  expect(pages[1]).toContain('>2 / 2<');
  expect(pages[0]).not.toContain(normalTotal);
  expect(pages[0]).not.toContain(emptyTotal);
  expect(pages[1]).toContain(normalTotal);
  expect(pages[1]).toContain(emptyTotal);

  const continuous = render(<ReportExportDocument data={data} />);
  const appendix = continuous.split('data-appendix="B"')[1].split('</section>')[0];
  expect([...appendix.matchAll(/<tr id="ref-B-\d+"><td[^>]*>(abnormal-\d+)<\/td>/g)].map(([, id]) => id))
    .toEqual(findings.map(row => row.ref));
  expect(continuous).toContain(normalTotal);
  expect(continuous).toContain(emptyTotal);
  expect(data.snapshot).toEqual(original);
});

it('renders the dual-axis template as a labeled two-color SVG example', () => {
  const client = new QueryClient();
  client.setQueryData(['pages', 'templates', 'all'], { items: [{
    key: 'error-latency-dual-axis', title: '错误率与延迟', version: 1, entrypoints: ['assistant'],
    skills: [], slots: [], blocks: [{ key: 'signals', type: 'chart', kind: 'line', palette: 'signals', width: 'full', slots: [] }],
    cover: ['signals'], example: true,
  }] });
  const html = render(<TemplateLibrary />, client);
  expect(html).toContain('Error rate and latency');
  expect(html).toContain(i18n.t('reports:templates.exampleBadge'));

  // The cover mosaic draws both series as bare lines, each in its own colour and each inside the canvas.
  const svg = html.match(/<svg\b[^>]*viewBox="0 0 180 (\d+)"[^>]*>[\s\S]*?<\/svg>/);
  const height = Number(svg?.[1]);
  const series = [...(svg?.[0] ?? '').matchAll(/<path\b[^>]*\bd="([^"]+)"[^>]*fill="none"[^>]*stroke="([^"]+)"/g)];
  expect(series.map(([, , color]) => color)).toEqual(['var(--chart-cat-1)', 'var(--chart-cat-2)']);
  for (const [, path] of series) {
    const ys = [...path.matchAll(/[ML]\d+(?:\.\d+)? (\d+(?:\.\d+)?)/g)].map(([, y]) => Number(y));
    expect(ys.length).toBeGreaterThan(1);
    expect(Math.min(...ys)).toBeGreaterThanOrEqual(0);
    expect(Math.max(...ys)).toBeLessThanOrEqual(height);
  }

  const legend = [...html.matchAll(
    /<span\b[^>]*style="background:(var\(--chart-cat-\d\))"[^>]*><\/span><span\b[^>]*>(Order Service \((?:%|ms)\))<\/span>/g,
  )];
  expect(legend.map(([, color, label]) => [label, color])).toEqual([
    ['Order Service (%)', 'var(--chart-cat-1)'],
    ['Order Service (ms)', 'var(--chart-cat-2)'],
  ]);
});

it('shows a saved personal template with its base template title and locked slot count', () => {
  const client = new QueryClient();
  const base: PageTemplate = {
    key: 'custom-capacity', title: 'Capacity overview', version: 3,
    entrypoints: ['workflow'], skills: [], blocks: [], cover: [], example: false,
    slots: [{ key: 'capacity', label: 'Capacity', required: true, sources: [{ kind: 'query_promql', pick: 'value' }] }],
  };
  const personal: PersonalTemplate = {
    key: 'personal-7', name: 'My capacity report', template_key: base.key, template_version: 2,
    bindings: { capacity: { kind: 'query_promql', pick: 'value' } }, created_at: timestamp,
  };
  client.setQueryData(['pages', 'templates', 'all'], { items: [base] });
  client.setQueryData(['pages', 'personal-templates', 'all'], { items: [personal] });

  const html = render(<TemplateLibrary />, client);
  const card = html.match(/<article\b[^>]*>[\s\S]*?<\/article>/g)?.find(article => article.includes(personal.name));
  expect(card).toContain(base.title);
  expect(card).toContain('v2');
  expect(card).toContain(i18n.t('reports:personalTemplates.boundSlots', { count: 1 }));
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
  // The cover carries the title once, and the whole cover is the link to the report.
  expect(card).toMatch(/<a\b[^>]*href="\/reports\/7"[^>]*>(?:(?!<\/a>)[\s\S])*Checkout latency report(?:(?!<\/a>)[\s\S])*<\/a>/);
  expect(card?.match(/Checkout latency report/g)).toHaveLength(1);
  expect(card).toContain('>checkout</span>');
  expect(card).toContain('>42</span>');
  expect(card).toContain('>v2<');
});

it('keeps an unconfirmed or rejected no-fault finding distinct from a confirmed verdict', () => {
  const snapshot = { header: { title: 'Checkout', verdict: 'no_fault' as const }, blocks: [], sources: [] };
  const view = (status: string) => render(<PageView snapshot={snapshot} status={status} />);
  const confirmed = i18n.t('reports:verdict.no_fault');
  expect(view('awaiting_review')).toContain(i18n.t('reports:detail.possibleNoFault'));
  expect(view('rejected')).toContain(i18n.t('reports:detail.rejectedNoFault'));
  expect(view('rejected')).not.toContain(confirmed);
  expect(view('confirmed')).toContain(confirmed);
});

it('keeps ranking, conflicting evidence and human review independent in the investigation header', () => {
  const view = (status: string, mixed: boolean, verdict = 'candidates') => {
    const blocks: ResolvedBlock[] = [
      { type: 'ranking', key: 'candidates', width: 'full', state: 'ok', data: { verdict, items: [
        { id: 'C1', object: 'payment', status: 'excluded', against: ['Trace was healthy'] },
        { id: 'C2', object: 'ledger', status: 'adopted', supports: ['Timeout'], against: mixed ? ['Normal logs'] : [] },
      ] } },
      { type: 'checklist', key: 'verification', width: 'full', state: 'ok', data: { items: [
        { text: 'Conflicting evidence', result: mixed ? 'fail' : 'unknown' },
      ] } },
      { type: 'action_list', key: 'actions', width: 'full', state: 'ok', data: { items: [{ kind: 'manual', title: 'Review retries' }] } },
    ];
    const html = render(<PageView investigation status={status}
      snapshot={{ header: { title: 'Payments', verdict: 'root_cause', summary: 'Human confirmed',
        confirmed_by: 'Primary reviewer', confirmed_at: timestamp, review: 'confirmed' }, blocks, sources: [] }} />);
    return html.slice(0, html.indexOf('</header>'));
  };
  const pending = view('awaiting_review', true);
  expect(pending).toContain(i18n.t('reports:detail.pendingCause'));
  expect(pending).not.toContain('Primary reviewer');
  expect(view('', false)).not.toContain(i18n.t('reports:detail.confirmedCause'));
  expect(pending).not.toContain(i18n.t('reports:detail.confirmedCause'));
  expect(pending).toContain(i18n.t('investigate:rca.compareCandidates', { count: 2 }));
  expect(pending).toContain('ledger');
  expect(pending).toContain(i18n.t('investigate:rca.mixedEvidence'));
  expect(pending).toContain(i18n.t('investigate:rca.refuted'));
  expect(pending).toContain(i18n.t('reports:blocks.defaultTitle.action_list'));
  const confirmed = view('confirmed', false);
  expect(confirmed).toContain(i18n.t('reports:detail.confirmedCause'));
  expect(confirmed).toContain('Primary reviewer');
  expect(confirmed).not.toContain(i18n.t('investigate:rca.mixedEvidence'));
  expect(confirmed).not.toContain(i18n.t('investigate:rca.refuted'));
  expect(view('rejected', true)).toContain(i18n.t('reports:detail.rejectedRootCause'));
  expect(view('awaiting_review', true, 'insufficient_baseline')).not.toContain(i18n.t('investigate:rca.compareCandidates', { count: 2 }));
});

it('shows grouped collection failures and gaps on the sheet and A4, with a read-only first check', () => {
  const data: VersionExport = {
    ...frozenVersion, template_key: 'rca-investigation', status: 'awaiting_review',
    snapshot: {
      header: { title: 'Checkout', verdict: 'root_cause', gap_count: 9 },
      blocks: [
        { type: 'evidence', key: 'evidence', width: 'full', state: 'ok', fold: true, data: { rows: [
          { ref: 'E1', tool: 'query_promql', state: 'abnormal', finding: 'Wait time peaked' },
          { ref: 'E2', refs: ['E2', 'E3'], tool: 'query_logql', state: 'error' },
          { ref: 'E4', tool: 'query_traces', state: 'empty', count: 4 },
        ] } },
        { type: 'checklist', key: 'gaps', width: 'full', state: 'ok', data: { items: [{ result: 'unknown', text: 'No traces' }] } },
        { type: 'action_list', key: 'actions', width: 'full', state: 'ok', data: { items: [
          { kind: 'approval', title: 'Raise the limit' }, { kind: 'read_only', title: 'Inspect the queue' },
        ] } },
      ],
      sources: [],
    },
  };
  const sheet = render(<PageView investigation snapshot={data.snapshot} status={data.status} />).split('</header>')[0];
  const cover = render(<ReportExportDocument data={data} />).split('class="report-doc-body"')[0];
  for (const summary of [sheet, cover]) {
    expect(summary).toContain('Wait time peaked');
    expect(summary).toContain(i18n.t('reports:evidence.state.error') + ' 2');
    expect(summary).toContain(i18n.t('reports:evidence.state.empty') + ' 4');
    expect(summary).toContain(i18n.t('reports:detail.gapBadge', { count: 9 }));
  }
  expect(sheet).toContain('Inspect the queue');
  expect(sheet).toContain(i18n.t('reports:actions.kind.approval'));
  expect(sheet).not.toContain('Raise the limit');
  expect(cover).toContain('href="#ref-B-1">E1</a>');
  expect(cover).toContain('Raise the limit');
  expect(render(<PageView investigation snapshot={{ ...data.snapshot, blocks: [] }} />))
    .toContain(i18n.t('reports:detail.noEvidenceRows'));
});

it('puts the first unresolved evidence gap on the inconclusive print cover and keeps the action boundary on screen', () => {
  const data: VersionExport = {
    ...frozenVersion, template_key: 'rca-investigation', status: 'inconclusive',
    snapshot: {
      header: { title: 'Checkout', verdict: 'inconclusive' },
      blocks: [
        { type: 'checklist', key: 'gaps', width: 'full', state: 'ok', data: { items: [
          { result: 'pass', text: 'Verified access' }, { result: 'unknown', text: 'Missing checkout spans' },
        ] } },
        { type: 'action_list', key: 'actions', width: 'full', state: 'ok', data: { items: [
          { kind: 'approval', title: 'Change sampling' },
        ] } },
      ],
      sources: [],
    },
  };
  const cover = render(<ReportExportDocument data={data} />).split('class="report-doc-body"')[0];
  expect(cover).toContain('Missing checkout spans');
  expect(cover).not.toContain('Verified access');
  const sheet = render(<PageView investigation snapshot={data.snapshot} status={data.status} />).split('</header>')[0];
  expect(sheet).toContain(i18n.t('reports:actions.kind.approval'));
  expect(sheet).toContain('Change sampling');
});

it('keeps a finished investigation, the report choice and refutation separate from human confirmation across layouts', () => {
  const data: VersionExport = {
    ...frozenVersion, template_key: 'rca-investigation',
    snapshot: {
      header: { title: 'Checkout', verdict: 'root_cause', review: 'confirmed', confirmed_by: 'Stale reviewer', confirmed_at: timestamp },
      blocks: [
        { type: 'ranking', key: 'candidates', width: 'full', state: 'ok', data: { verdict: 'candidates', items: [
          { object: 'cache', status: 'excluded' }, { object: 'pool', status: 'adopted' },
        ] } },
        { type: 'checklist', key: 'verification', width: 'full', state: 'ok', data: { items: [
          { text: 'Check cache', result: 'fail' }, { text: 'Check queue', result: 'pass' }, { text: 'Check logs', result: 'unknown' },
        ] } },
      ],
      sources: [],
    },
  };
  const document = render(<ReportExportDocument data={data} />);
  const slides = render(<ReportExportDocument data={data} layout="slides" />);
  const offline = buildOfflineHtml('Checkout', data.version, data.language, document, '');
  for (const html of [render(<PageView investigation status={data.status} snapshot={data.snapshot} />), document, slides, offline]) {
    for (const key of ['detail.candidate', 'doc.cover.unreviewed', 'ranking.adopted', 'ranking.excluded', 'refutation.pass', 'refutation.fail', 'refutation.unknown']) {
      expect(html.replace(/\s+/g, ' ')).toContain(i18n.t(`reports:${key}`));
    }
    expect(html).not.toContain('Stale reviewer');
    expect(html).not.toContain(i18n.t('reports:detail.confirmedCause'));
  }
  expect(offline).toContain(i18n.t('reports:detail.investigationComplete'));
  const reviewed = { ...data, status: 'confirmed', snapshot: {
    ...data.snapshot, header: { ...data.snapshot.header, confirmed_by: '' },
  } };
  const confirmationTime = buildVersionExportDoc(reviewed, 'en').cover.confirmedAt;
  expect(confirmationTime).toBeTruthy();
  for (const layout of ['document', 'slides'] as const) {
    const html = render(<ReportExportDocument data={reviewed} layout={layout} />);
    expect(html).toContain(confirmationTime);
    expect(html).toContain(i18n.t('reports:detail.confirmedCause'));
    expect(html).not.toContain(i18n.t('reports:doc.cover.unreviewed'));
  }
});

it('puts the measured chart before review details and links only its primary archived evidence', () => {
  const blocks: ResolvedBlock[] = [
    { type: 'evidence', key: 'evidence', width: 'full', state: 'ok', fold: true, data: { rows: [
      { ref: 'E7', tool: 'query_promql', finding: 'Elevated latency', state: 'abnormal' },
      { ref: 'E8', tool: 'query_logql', finding: 'An unrelated event', state: 'normal' },
    ] } },
    { type: 'chart', key: 'metric-1', title: 'P99', width: 'half', state: 'ok', refs: ['prom:E7', 'E8'],
      data: { kind: 'line', series: [{ label: 'P99', points: [[1000, 0], [2000, 2]] }] } },
    { type: 'chart', key: 'metric-2', title: 'Alert', width: 'half', state: 'ok', refs: ['prom:alert-signal', 'E8'],
      data: { kind: 'line', series: [{ label: 'Alert', points: [[1000, 0], [2000, 1]] }] } },
  ];
  const snapshot = {
    header: { title: 'Checkout', verdict: 'root_cause' as const, impact: 'Two endpoints affected', points: ['Timeouts [E7] [E8]'] },
    blocks, sources: [],
  };
  const html = render(<PageView investigation snapshot={snapshot} />);
  expect(html).toContain('Two endpoints affected');
  expect(html).toContain('aria-label="2 references"');
  const first = html.indexOf('data-block-key="metric-1"');
  const second = html.indexOf('data-block-key="metric-2"');
  const evidence = html.indexOf('data-block-key="evidence"');
  expect(first).toBeGreaterThan(0);
  expect(first).toBeLessThan(second);
  expect(second).toBeLessThan(evidence);
  expect(html.slice(first, second)).toContain('E7 · Go to evidence');
  expect(html.slice(first, evidence)).not.toContain('E8 · Go to evidence');
  expect(blocks[0].key).toBe('evidence');
});

it('navigates only rendered investigation sections and retains cited points when removing repeated headlines', () => {
  const snapshot = {
    header: {
      title: 'Settlement', summary: 'Delayed writes', impact: 'Two endpoints', verdict: 'root_cause' as const,
      points: ['Delayed writes', 'Two endpoints', 'Retries [E7]'],
    },
    blocks: [
      { type: 'evidence', key: 'evidence', width: 'full', state: 'ok', fold: true, data: { rows: [
        { ref: 'E7', tool: 'query_logql', state: 'abnormal', finding: 'Retry observed' },
      ] } },
      { type: 'checklist', key: 'verification', width: 'full', state: 'ok', data: { items: [{ result: 'unknown', text: 'Check lag' }] } },
      { type: 'timeline', key: 'timeline', width: 'full', state: 'ok', data: { events: [
        { kind: 'alert', at: Date.parse(timestamp), label: 'Alert fired' },
      ] } },
    ] as ResolvedBlock[],
    sources: [],
  };
  const html = render(<PageView investigation snapshot={snapshot} />);
  expect([...html.matchAll(/data-section-target="([^"]*)"/g)].map(match => match[1])).toEqual(['', 'timeline', 'evidence', 'verification']);
  expect(html.match(/Delayed writes/g)).toHaveLength(1);
  expect(html.match(/Two endpoints/g)).toHaveLength(1);
  expect(html).toContain('Retries');
  expect(html).toContain('E7 · Preview evidence');
  expect(render(<PageView investigation staticMode snapshot={snapshot} />)).not.toContain('data-section-target');
  expect(render(<PageView snapshot={snapshot} />)).not.toContain('data-section-target');
});

it('keeps annotated charts full width without stranding a neighbour across a degraded chart', () => {
  const at = Date.parse(timestamp);
  const chart = (key: string, values: number[], marked = false): ResolvedBlock => ({
    type: 'chart', key, width: 'half', state: 'ok', title: key,
    data: {
      kind: 'line',
      annotations: marked ? [{ at: at + 1000, kind: 'recovered' }] : [],
      series: [{ label: key, step_ms: 1000, points: values.map((v, i) => [at + i * 1000, v]) }],
    },
  });
  const blocks = [
    chart('marked', [1, 8, 1], true),
    chart('zero', [0, 0, 0]),
    chart('unpaired', [2, 6, 2]),
  ];
  const html = render(<PageView investigation snapshot={{ header: { title: 'Checkout' }, blocks, sources: [] }} />);
  expect(html.match(/data-dash-span="12"/g)).toHaveLength(3);
});

it('links only a chart’s measured citation and events inside its frozen window', () => {
  const at = Date.parse(timestamp);
  const blocks: ResolvedBlock[] = [
    { type: 'evidence', key: 'evidence', width: 'full', state: 'ok', data: { rows: [
      { ref: 'E1', refs: ['E7'], state: 'abnormal', tool: 'query_promql', finding: 'Elevated latency' },
      { ref: 'E8', state: 'abnormal', tool: 'query_logql', finding: 'Restarted' },
    ] } },
    { type: 'chart', key: 'latency', title: 'P99', width: 'full', state: 'ok', refs: ['prom:E7', 'E8'],
      data: { kind: 'line', window: { start: timestamp, end: new Date(at + 60000).toISOString() },
        series: [{ label: 'P99', points: [[at + 20000, 1], [at + 40000, 2]] }] } },
    { type: 'timeline', key: 'timeline', width: 'full', state: 'ok', data: { events: [
      { kind: 'window_start', at, label: 'Query start' },
      { kind: 'alert', at: at + 1000, label: 'Alert fired', ref: 'E8' },
      { kind: 'recovery', at: at + 60001, label: 'Recovered' },
    ] } },
  ];
  const snapshot = { header: { title: 'Checkout' }, blocks, sources: [
    { ref: 'E7', kind: 'query_promql', min_role: 'viewer', source_type: 'report', source_id: 17, step_id: 26 },
  ] };
  const html = render(<PageView investigation snapshot={snapshot} onReadEvidence={vi.fn()} />);
  expect(html).toContain('data-chart-target="latency" aria-label="Go to chart · E7 · P99"');
  expect(html).toContain('aria-label="View recorded result · E7"');
  expect(html).not.toContain('Go to chart · E8');
  expect(html.match(/data-event-at="\d+"/g)).toEqual([`data-event-at="${at + 1000}"`]);
  const doc = buildVersionExportDoc({ ...frozenVersion, snapshot }, 'en');
  expect(doc.cover.period).toBeDefined();
  expect(doc.sections.flatMap(s => s.figures)[0].subcaption).toBeTruthy();
  expect(render(<PageView investigation snapshot={snapshot} staticMode />)).not.toMatch(/data-chart-target|data-event-at/);
});

it('compares only differing candidate observations and excludes neutral placeholder ranks', () => {
  const html = render(<RankingBlock data={{ verdict: 'candidates', items: [
    { object: 'checkout', ranks: { strength: 1, trace: 2, log: 1 }, neutral_signals: ['trace'], against: [] },
    { object: 'orders', ranks: { strength: 2, trace: 1, log: 1 }, against: ['Trace was healthy'] },
  ] }} />);
  const table = html.slice(html.indexOf('data-candidate-comparison'), html.indexOf('</table>'));
  expect(table).toContain(i18n.t('investigate:rca.signal.trace'));
  expect(table).not.toContain(i18n.t('investigate:rca.signal.log'));
  expect(table.match(/<td[^>]*>([^<]+)<\/td>/g)?.map(cell => cell.replace(/<[^>]+>/g, ''))).toEqual(['#1', '—', '0', '#2', '#1', '1']);
});

it('pairs narrow candidate columns without losing an odd candidate or treating a neutral rank as observed', () => {
  const width = vi.spyOn(sizing, 'useNarrowWidth').mockReturnValueOnce(true);
  try {
    const html = render(<RankingBlock data={{ verdict: 'candidates', items: [
      { object: 'checkout', ranks: { strength: 1, trace: 3 }, neutral_signals: ['trace'] },
      { object: 'orders', ranks: { strength: 2, trace: 1 } },
      { object: 'ledger', ranks: { strength: 3, trace: 2 } },
    ] }} />);
    const tables = [...html.matchAll(/<table\b[^>]*data-candidate-comparison[^>]*>([\s\S]*?)<\/table>/g)].map(([, table]) => table);
    expect(tables.map(table => [...table.matchAll(/<th scope="col"[^>]*>([^<]+)<\/th>/g)].slice(1).map(([, label]) => label)))
      .toEqual([['checkout', 'orders'], ['ledger']]);
    expect(tables.map(table => [...table.matchAll(/<td[^>]*>([^<]+)<\/td>/g)].map(([, value]) => value)))
      .toEqual([['#1', '#2', '—', '#1'], ['#3', '#2']]);
  } finally {
    width.mockRestore();
  }
});

it('retains citations when the investigation headline already appears as the page title', () => {
  const title = 'Rejected connections';
  const snapshot = { header: { title, summary: title, verdict: 'root_cause' as const, refs: ['E1'] }, blocks: [], sources: [] };
  const html = render(<PageView investigation hideTitle exportMeta={{ reportTitle: title }} snapshot={snapshot} />);
  expect(html).not.toContain(title);
  expect(html).toContain('aria-label="Ref [1] · E1"');
  expect(render(<PageView investigation hideTitle exportMeta={{ reportTitle: 'Service' }} snapshot={snapshot} />)).toContain(title);
});

it('consolidates an inconclusive verdict and links only unresolved checks without changing the saved blocks', () => {
  const blocks: ResolvedBlock[] = [
    { type: 'callout', key: 'conclusion', title_key: 'pages.conclusion.insufficient_evidence', width: 'full', state: 'ok', data: { points: [] } },
    { type: 'checklist', key: 'gaps', fold: true, width: 'full', state: 'ok', data: { items: [
      { result: 'pass', text: 'Resolved' }, { result: 'unknown', label_key: 'pages.gaps.topology_unavailable' },
      { result: 'unknown', text: 'Stored check' },
    ] } },
  ];
  const snapshot = { header: { title: 'Checkout', verdict: 'inconclusive' as const, gap_count: 1 }, blocks, sources: [] };
  const html = render(<PageView snapshot={snapshot} />);
  expect(html).not.toContain('data-block-key="conclusion"');
  expect(html).toContain(i18n.t('reports:detail.gapBadge', { count: 2 }));
  expect(render(<PageView snapshot={snapshot} showHeader={false} />)).toContain('data-block-key="conclusion"');
});

it('keeps unique gap sources, separates query bounds and suggests the missing measurement only on an inconclusive run', () => {
  const at = Date.parse(timestamp);
  const blocks: ResolvedBlock[] = [
    { type: 'ranking', key: 'candidates', width: 'full', state: 'ok', data: {
      verdict: 'insufficient_evidence', missing_metrics: ['latency'], blind_spots: ['No traces'],
    } },
    { type: 'checklist', key: 'gaps', width: 'full', state: 'ok', fold: true, data: { items: [
      { result: 'unknown', text: 'Common sources', refs: ['E2', 'E1'] },
      { result: 'unknown', text: 'A specific source', refs: ['E1'] },
    ] } },
    { type: 'timeline', key: 'timeline', width: 'full', state: 'ok', data: { events: [
      { kind: 'window_start', at, label: 'Query start', ref: 'E3' },
      { kind: 'onset', at, label: 'Observed onset', ref: 'E4' },
    ] } },
  ];
  const snapshot = { header: { title: '', verdict: 'inconclusive' as const, refs: ['E1', 'E2'] }, blocks, sources: [] };
  const html = render(<PageView investigation snapshot={snapshot} />);
  expect(html.match(/aria-label="2 references"/g)).toHaveLength(1);
  expect(html).toContain('aria-label="Ref [1] · E1"');
  expect(html).toContain(i18n.t('reports:detail.nextCheck.metrics', { metric: i18n.t('investigate:rca.metricName.latency') }));
  expect(html).toContain(i18n.t('investigate:rca.blindSpots'));
  expect(html).toContain('Observed onset');
  expect(html).not.toContain('Query start');
  expect(html).toContain(i18n.t('reports:timeline.queryBounds'));
  expect(render(<PageView investigation snapshot={snapshot} staticMode />)).toContain('Query start');
  const confirmed = render(<PageView investigation status="confirmed" snapshot={{ ...snapshot, header: { title: '', verdict: 'root_cause' } }} />);
  expect(confirmed).toContain(i18n.t('reports:detail.confirmedCause'));
  expect(confirmed).not.toContain(i18n.t('reports:detail.nextCheck.title'));
});

it('opens a short gap list once and keeps the source of a merged ranking on the investigation verdict', () => {
  const blocks: ResolvedBlock[] = [
    { type: 'callout', key: 'conclusion', title_key: 'pages.conclusion.insufficient_evidence', width: 'full', state: 'ok', data: {} },
    { type: 'ranking', key: 'candidates', refs: ['E7'], width: 'full', state: 'missing', data: { verdict: 'insufficient_evidence' } },
    { type: 'checklist', key: 'gaps', title_key: 'pages.stats.gaps', fold: true, width: 'full', state: 'ok', data: { items: [
      { result: 'pass', text: 'Resolved' }, { result: 'unknown', label_key: 'pages.gaps.topology_unavailable' },
      { result: 'unknown', text: 'Stored check' },
    ] } },
  ];
  const snapshot = { header: { title: '', verdict: 'inconclusive' as const }, blocks, sources: [] };
  const html = render(<PageView investigation snapshot={snapshot} />);
  expect(html).not.toContain('data-block-key="candidates"');
  expect(html).toContain('aria-label="Ref [1] · E7"');
  expect(html).toContain(i18n.t('reports:detail.unresolved', { count: 2 }));
  expect(html.split(i18n.t('reports:pages.gaps.topology_unavailable'))).toHaveLength(2);
  expect(html).toContain('Stored check');
  expect(blocks[2].fold).toBe(true);
  const blind = { ...blocks[1], data: { verdict: 'insufficient_evidence', blind_spots: ['No spans'] } };
  const withScope = render(<PageView investigation snapshot={{ ...snapshot, blocks: [blocks[0], blind] }} />);
  expect(withScope).toContain(i18n.t('investigate:rca.blindSpots'));
  expect(withScope).toContain('aria-label="Ref [1] · E7"');
  expect(withScope).not.toContain('data-block-key="candidates"');
  const scoped = { ...blocks[1], data: { verdict: 'insufficient_evidence', missing_metrics: ['latency'] } };
  expect(render(<PageView investigation snapshot={{ ...snapshot, blocks: [blocks[0], scoped] }} />)).toContain('data-block-key="candidates"');
  const unverified = { ...blocks[1], data: {
    verdict: 'insufficient_evidence', scope_unverified: true, requested_scope: { environment: 'prod' },
  } };
  for (const staticMode of [false, true]) {
    const page = render(<PageView investigation staticMode={staticMode} snapshot={{ ...snapshot, blocks: [blocks[0], unverified] }} />);
    expect(page).toContain(i18n.t('investigate:rca.scopeUnverified'));
    expect(page).toContain('prod');
  }
});

function renderRcaEvidence(name: string, data: object) {
  return render(<RcaEvidence step={{
    name, status: 'ok', result: 'No significant anomaly found', concluded: true, full_result: JSON.stringify(data),
  }} />);
}

it('keeps baseline-only and unknown traces separate from usable fault-window outcomes', () => {
  const traces = (sampling: object) => renderRcaEvidence('trace_error_summary', { sampling });
  const empty = i18n.t('investigate:rca.noFaultTraces');
  for (const sampling of [{ normal: 40 }, { fault_known: 0, fault_unknown: 4, failed: 0, slow: 0, normal: 40 }]) {
    const html = traces(sampling);
    expect(html).toContain(empty);
    expect(html).toContain('Pre-fault baseline 40');
    expect(html).not.toContain('Known outcomes 40');
    expect(html).not.toContain(i18n.t('investigate:rca.noAnomaly'));
  }
  const success = { fault_known: 5, fault_unknown: 0, failed: 0, slow: 0, slow_threshold_ms: 100, normal: 40 };
  expect(traces(success)).toContain('Known outcomes 5 · Failed 0 · Slow 0');
  const partial = traces({ ...success, fault_unknown: 3, slow_threshold_ms: null });
  expect(partial).toContain('Unknown outcomes in the fault window 3');
  expect(partial).toContain('Slow Unknown');
  expect(traces({ failed: 2, slow: 0, normal: 40 })).toContain('Failed 2');
});

it('distinguishes an absent baseline from a measured zero for latency and error share', () => {
  const html = renderRcaEvidence('trace_error_summary', {
    sampling: { fault_known: 7, failed: 2, slow: 2, normal: 40 },
    slow: [
      { service: 'api', slow_median_ms: 230, normal_median_ms: null },
      { service: 'worker', slow_median_ms: 120, normal_median_ms: 0, normal_known: true },
    ],
    locations: [{ service: 'api', share: 0.5, normal_share: null, traces: 1 }],
  });
  expect(html).toContain('Known outcomes 7 · Failed 2 · Slow 2');
  expect(html).toContain('median 230 ms (baseline Missing)');
  expect(html).toContain('median 120 ms (baseline 0)');
  expect(html).toContain('50.00% of failing traces (baseline Missing)');
});

it('names both edge formats and keeps partial scope and budget gaps with the evidence', () => {
  const metrics = [{ metric: 'latency', status: 'anomalous' }];
  const html = renderRcaEvidence('service_anomalies', {
    requested_scope: { namespace: 'payments', environment: 'prod' }, scoped: { environment: 'prod' }, scope_unverified: true,
    edges: [{ object: 'api → db', metrics }, { edge: 'api → cache', metrics }],
    services: [{ service: 'other', metrics: [{ metric: 'latency', status: 'normal' }] }],
    missing: ['No host data'], incomplete: ['Partial scan'], budget: { incomplete: ['Partial scan', 'Series limit'] },
  });
  for (const item of ['api → db', 'api → cache', 'payments / prod', 'No host data', 'Series limit',
    i18n.t('investigate:rca.scopeUnverified'), i18n.t('investigate:rca.appliedScope')]) expect(html).toContain(item);
  expect(html.split('Partial scan')).toHaveLength(2);
  expect(html).not.toContain('1 normal');
  const mixed = renderRcaEvidence('get_rca_candidates', {
    ambiguous_scope: [{ service: 'checkout', scopes: [{ environment: 'prod' }, { environment: 'test' }] }],
  });
  expect(mixed).toContain(i18n.t('investigate:rca.reason.ambiguous_scope'));
  expect(mixed).toContain('checkout');
  expect(mixed).not.toContain(i18n.t('investigate:rca.noCandidates'));
});

it('keeps a scoped no-anomaly verdict beside its blind spots, including in a static report with other empty blocks', () => {
  const gap = 'Trace search timed out';
  const data = { verdict: 'no_anomaly', items: [], observed_metrics: ['latency'], blind_spots: [gap] };
  const blocks: ResolvedBlock[] = [
    { type: 'ranking', key: 'candidates', state: 'no_anomaly', width: 'full', data },
    { type: 'table', key: 'services', state: 'missing', width: 'full' },
  ];
  const snapshot = { header: { title: 'Checkout' }, blocks, sources: [] };
  for (const html of [render(<RankingBlock data={data} />), render(<PageView investigation snapshot={snapshot} />)]) {
    expect(html).toContain(i18n.t('investigate:rca.blindSpots'));
    expect(html).toContain('Observed latency shows no anomaly');
  }
  expect(renderRcaEvidence('get_rca_candidates', data)).toContain(gap);
  const frozen = render(<PageView investigation staticMode snapshot={snapshot} />);
  expect(frozen).toContain('Observed latency shows no anomaly');
  expect(frozen.split(gap)).toHaveLength(2);
});

it('shows the RCA evidence gap in both the ranking and the report', () => {
  const ranking = { verdict: 'insufficient_evidence', items: [] };
  const rankingHtml = render(<RankingBlock data={ranking} />);
  const reportHtml = render(<PageView snapshot={{
    header: { title: 'Checkout report' },
    blocks: [{ type: 'ranking', key: 'candidates', title: 'Root cause candidates', width: 'full', state: 'missing', data: ranking }],
    sources: [],
  }} />);
  for (const html of [rankingHtml, reportHtml]) {
    expect(html).toContain('Insufficient evidence');
    expect(html).not.toContain(i18n.t('investigate:rca.noAnomaly'));
  }
});

it('scopes the RCA verdict to the observed or missing metric in both the ranking and the report', () => {
  const note = '告警对象 api 在已观测的延迟指标中未找到足以解释告警的异常。';
  const quiet = { verdict: 'no_anomaly', items: [], alert_metric: 'latency', observed_metrics: ['latency'], note };
  const report = (data: object) => render(<PageView snapshot={{
    header: { title: 'Checkout report' },
    blocks: [{ type: 'ranking', key: 'candidates', title: 'Root cause candidates', width: 'full', state: 'no_anomaly', data }],
    sources: [],
  }} />);
  for (const html of [render(<RankingBlock data={quiet} />), report(quiet)]) {
    expect(html).toContain('Observed latency shows no anomaly');
    expect(html).toContain('告警对象 api 在已观测的延迟指标中未找到足以解释告警的异常。');
    expect(html).not.toContain(i18n.t('investigate:rca.noAnomaly'));
  }
  const gap = { verdict: 'insufficient_evidence', items: [], alert_metric: 'error_rate', missing_metrics: ['error_rate'] };
  for (const html of [render(<RankingBlock data={gap} />), report(gap)]) {
    expect(html).toContain('Insufficient evidence: no usable error rate observations');
  }
});

it('renders a verified value at its UTF-8 byte range and labels an unavailable block', () => {
  const html = render(<PageView partial snapshot={{
    header: {
      title: '峰值为42 ms',
      interpolations: [{ at: 'header.title', ref: 'E1', pick: 'series.max', value: 42, unit: 'ms', format: 'ms', text: '42 ms', start: 9, end: 14 }],
    },
    blocks: [
      { type: 'table', key: 'services', title: 'Service health', width: 'half', state: 'ok', refs: ['workflow_step:services', 'E1'] },
      { type: 'chart', key: 'waterline', title: 'Host disk top usage', width: 'half', state: 'missing', data: { kind: 'bar', categories: [] } },
    ],
    sources: [],
  }} />);

  expect(html).toContain('峰值为');
  expect(html).toContain(`aria-label="${i18n.t('reports:blocks.interpolatedValue', { value: '42 ms' })}"`);
  expect(html).toMatch(/<section aria-label="Host disk top usage"[^>]*col-span-12/);
  expect(html).toContain(i18n.t('reports:blocks.missingData'));
  expect(html).toContain(i18n.t('reports:detail.partialNotice'));
  expect(html).toContain('aria-label="Ref [1] · E1"');
  expect(html).not.toContain('workflow_step:services');
});

it('offers archived records only with a frozen step link in an interactive report', () => {
  const snapshot = {
    header: { title: 'Historical report' },
    sources: [
      { ref: 'E1', kind: 'query_promql', min_role: 'viewer', source_type: 'report', source_id: 17, step_id: 26 },
      { ref: 'E2', kind: 'query_logql', min_role: 'viewer', source_type: 'report', source_id: 17 },
    ],
    blocks: [{ type: 'evidence', key: 'evidence', width: 'full', state: 'ok', data: { rows: [
      { ref: 'E1', state: 'abnormal', tool: 'query_promql', finding: 'Elevated latency' },
      { ref: 'E2', state: 'unknown', tool: 'query_logql', finding: 'Stored observation' },
    ] } }] as ResolvedBlock[],
  };
  const read = vi.fn();
  const html = render(<PageView snapshot={snapshot} onReadEvidence={read} />);
  expect(html).toContain('E1 · View recorded result');
  expect(html).not.toContain('E2 · View recorded result');
  expect(html).toContain('Summary only');
  const unavailable = render(<PageView snapshot={snapshot} onReadEvidence={read} reportSourceId={31} initialEvidence="E8" />);
  expect(unavailable).not.toContain('View recorded result');
  expect(unavailable).toContain(i18n.t('reports:detail.targetUnavailable'));
  expect(render(<PageView snapshot={snapshot} staticMode onReadEvidence={read} />)).not.toContain('View recorded result');
  expect(render(<PageView snapshot={snapshot} preview onReadEvidence={read} />)).not.toContain('View recorded result');
  expect(read).not.toHaveBeenCalled();
});

it('links grouped evidence aliases while keeping unavailable timeline sources read-only', () => {
  const at = Date.parse(timestamp);
  const snapshot = {
    header: { title: 'Archived investigation', refs: ['E8', 'E9', 'E9', 'workflow_step:hidden'] },
    blocks: [
      { type: 'timeline', key: 'timeline', width: 'full', state: 'ok', data: { events: [
        { at, kind: 'onset', label: 'Initial change', ref: 'E9' },
        { at: at + 5000, kind: 'alert', label: 'Alert fired', ref: 'E10' },
      ] } },
      { type: 'evidence', key: 'evidence', width: 'full', state: 'ok', data: { rows: [
        { ref: 'E8', refs: ['E9'], state: 'normal', tool: 'query_promql', finding: 'Normal latency' },
      ] } },
    ] as ResolvedBlock[],
    sources: [{ ref: 'E9', kind: 'query_promql', min_role: 'viewer' }, { ref: 'E10', kind: 'logs', min_role: 'viewer' }],
  };
  const html = render(<PageView snapshot={snapshot} />);
  expect(html).toContain('aria-label="2 references"');
  expect(html).toContain('aria-label="Ref [2] · E9 · Go to evidence"');
  expect(html).toContain('aria-label="Ref [3] · E10"');
  expect(html).not.toContain('E10 · Go to evidence');
  expect(html).not.toContain('workflow_step:hidden');
  expect(html).not.toContain('Normal latency');
  expect(html).toContain('2026-11-24T00:00:05.000Z');
  expect(html.indexOf('Initial change')).toBeLessThan(html.indexOf('Alert fired'));
  const archived = render(<PageView snapshot={snapshot} staticMode />);
  expect(archived).toContain('Alert fired');
  expect(archived).toContain('data-evidence-refs="E8 E9"');
  expect(archived).not.toContain('Go to evidence');
});

it.each([false, true])('localizes report observations and keeps verification details folded (legacy=%s)', legacy => {
  const label = legacy ? 'order-api · 错误率' : 'order-api · Error rate';
  const labelKey = legacy ? undefined : 'pages.signals.errorRate';
  const labelParams = { prefix: 'order-api · ', suffix: '' };
  const hint = 'measurement could not be matched to unique evidence';
  const summary = `模型原文 stays as written.${legacy ? ` (number_unverified: ${hint})` : ''}`;
  const items = [
    { ref: 'E1', label: legacy ? '最新值' : undefined, label_key: legacy ? undefined : 'pages.metrics.latest', pick: 'series.last', value: 2.2807, unit: '%', state: 'ok' },
    { ref: 'E1', label: legacy ? '峰值' : undefined, label_key: legacy ? undefined : 'pages.metrics.peak', pick: 'series.max', value: 11, unit: '%', state: 'ok' },
    { ref: 'E1', label: legacy ? '平均值' : undefined, label_key: legacy ? undefined : 'pages.metrics.average', pick: 'series.avg', value: 7.08, unit: '%', state: 'ok' },
  ];
  const snapshot: VersionExport['snapshot'] = {
    header: { title: 'Service report', summary },
    blocks: [
      { type: 'stats', key: 'signals-metrics-1', title: label, title_key: labelKey, title_params: labelParams, width: 'half', state: 'ok', data: { items } },
      { type: 'stats', key: 'signals-metrics-2', title: 'order-api · P99 latency', width: 'half', state: 'ok', data: { items: items.map(item => ({ ...item, ref: 'E2' })) } },
      { type: 'evidence', key: 'evidence', title: legacy ? '依据' : undefined, title_key: legacy ? undefined : 'blocks.defaultTitle.evidence', width: 'full', state: 'ok', data: { rows: [{
        ref: 'E1', tool: 'query_promql', state: 'unknown', summary: '1 条序列，最新值 0.022807',
        observation: legacy ? undefined : { ...items[0], label, label_key: labelKey, label_params: labelParams },
      }] } },
    ],
    warnings: [{ at: 'header.summary', code: 'number_unverified', hint }],
    sources: [],
  };
  const html = render(<PageView preview={false} snapshot={snapshot} />);
  expect(html).toContain('模型原文 stays as written.');
  expect(html).toContain('>Peak<');
  expect(html).toContain('>Average<');
  expect(html).toContain('>Query metrics<');
  expect(html).toContain('order-api · Error rate · Latest 2.28%');
  expect(html).toContain('Verification notices · 1');
  expect(html).not.toMatch(/number_unverified|measurement could not|header\.summary|错误率|峰值|平均值|依据|0\.022807/);
  const doc = buildVersionExportDoc({ ...frozenVersion, snapshot }, 'en');
  expect(doc.summary.kpis[0].label).toBe('order-api · Error rate');
  expect(doc.appendices.find(a => a.letter === 'B')?.items[0].body).toBe('order-api · Error rate · Latest 2.28%');
});

it('renders the filtered gallery page and links a report to both its snapshot and its investigation', async () => {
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
    counts: { all: 25, investigation: 25, inspection: 0, brief: 0, conversation: 0, postmortem: 0 },
    total: 25,
    page: 2,
    page_size: 24,
  });

  const html = await renderRoute(client, '/reports?tab=investigation&q=api&mine=true&page=2');

  expect(html).toMatch(/<a\b[^>]*href="\/reports\/7"[^>]*>API connection pool exhausted<\/a>/);
  expect(html).toMatch(/<a\b(?=[^>]*\bhref="\/incidents\/23\?report=19")(?=[^>]*\baria-label="Open source object")[^>]*>/);
  expect(html).toContain('href="/reports/7/v/2?read=1"');
  expect(html).toContain(i18n.t('reports:gallery.partialBadge'));
  expect(html).toContain(i18n.t('ui:pagination.range', { from: 25, to: 25, total: 25 }));
});

it('keeps the full investigation title available when the heading wraps', async () => {
  const client = new QueryClient();
  const title = 'hadoop101 在 10 分钟内成为 MASTER，虚拟 IP 在主备切换后恢复';
  client.setQueryData<PageDetail>(['pages', 'detail', 7, 'current'], {
    id: 7, kind: 'investigation', source_type: 'report', source_id: 19, owner_id: 1,
    visibility: 'platform', language: 'zh-CN', title, summary: '', object: 'hadoop101', status: 'confirmed',
    current_version: 2, version: 2, version_path: '/reports/7/v/2', published_at: timestamp,
    updated_at: timestamp, path: '/reports/7', open_path: '/incidents/23?report=19', cover: null,
    partial: false, can_manage_visibility: false, can_delete: false,
    snapshot: { header: { title }, blocks: [], sources: [] },
  });
  const html = await renderRoute(client, '/reports/7');
  const heading = html.match(/<h1\b[^>]*>[^<]*<\/h1>/)?.[0];
  expect(heading).toContain('line-clamp-2');
  expect(heading).toContain(`title="${title}"`);
  expect(heading).toContain(`>${title}</h1>`);
  expect(html).toContain('href="/incidents/23?report=19"');
});

it('uses a verified short heading for a fixed investigation without mutating its saved title', async () => {
  const client = new QueryClient();
  const title = 'api Database unreachable · No conclusion reached';
  const snapshot = { header: { title, verdict: 'inconclusive' as const }, blocks: [], sources: [] };
  client.setQueryData<PageDetail>(['pages', 'detail', 7, 1], {
    id: 7, kind: 'investigation', source_type: 'report', source_id: 19, owner_id: 1,
    visibility: 'platform', language: 'en', title, display_title: 'Database unreachable',
    summary: '', object: 'api', status: 'inconclusive', current_version: 52,
    version: 1, version_path: '/reports/7/v/1', published_at: timestamp, updated_at: timestamp,
    path: '/reports/7', open_path: '/incidents/23?report=19', cover: null,
    partial: false, can_manage_visibility: false, can_delete: false, snapshot,
  });
  const html = await renderRoute(client, '/reports/7/v/1?read=1');
  expect(html).toMatch(/<h1\b[^>]*>Database unreachable<\/h1>/);
  expect(html).not.toContain(title);
  expect(html).toContain('href="/reports/7/v/1"');
  expect(html).toContain('href="/reports/7?read=1"');
  expect(html).not.toContain('/incidents/23');
  expect(snapshot.header.title).toBe(title);
  expect(client.getQueryState(['pages', 'detail', 7, 'current'])).toBeUndefined();
});

it('reads only the pinned snapshot and exposes the rendered chapters without source or management controls', async () => {
  const client = new QueryClient();
  const blocks = Array.from({ length: 5 }, (_, index): ResolvedBlock => ({
    key: `section-${index}`, title: `Chapter ${index}`, type: 'text', width: 'full', state: 'ok',
    data: { body: `Snapshot paragraph ${index}` },
  }));
  client.setQueryData<PageDetail>(['pages', 'detail', 7, 2], {
    id: 7, kind: 'brief', source_type: 'brief', source_id: 19, owner_id: 1,
    visibility: 'platform', language: 'en', title: 'Handover', summary: '', object: 'checkout', status: 'done',
    current_version: 3, version: 2, version_path: '/reports/7/v/2', published_at: timestamp,
    updated_at: timestamp, path: '/reports/7', open_path: '/incidents/23', cover: null,
    partial: true, can_manage_visibility: true, can_delete: true,
    snapshot: { header: { title: 'Handover' }, blocks, sources: [] },
  });
  const html = await renderRoute(client, '/reports/7/v/2?read=1');
  expect(html).toContain('href="/reports/7/v/2"');
  expect(html).toContain(i18n.t('reports:detail.partialNotice'));
  expect(html).toContain('Snapshot paragraph 4');
  expect([...html.matchAll(/data-section-target="([^"]*)"/g)].map(match => match[1]))
    .toEqual(['', ...blocks.map(block => block.key)]);
  expect(html).not.toContain('/incidents/23');
  expect(html).not.toContain(i18n.t('reports:detail.moreActions'));
  expect(client.getQueryCache().findAll({ queryKey: ['pages', 'subscription'] })).toHaveLength(0);
});

it('rejects malformed comparison links without resolving a different page or revision', async () => {
  const client = new QueryClient();
  for (const path of ['/reports/7x/diff?from=1&to=2', '/reports/7/diff?from=1x&to=2', '/reports/7/diff?from=1&to=9007199254740992']) {
    const html = await renderRoute(client, path);
    expect(html).toContain(i18n.t('reports:detail.invalidTitle'));
  }
  expect(client.getQueryCache().findAll({ queryKey: ['pages', 'detail', 7] })).toHaveLength(0);
});

it('shows a renamed text section and folds a run of unchanged paragraphs around a new finding', async () => {
  const client = new QueryClient();
  const body = 'First paragraph.\n\nSecond paragraph.\n\nThird paragraph.';
  const before: ResolvedBlock = { key: 'notes', title: 'Initial notes', type: 'text', state: 'ok', width: 'full', data: { body } };
  const after = { ...before, title: 'Final notes', data: { body: body + '\n\nNew finding.' } };
  client.setQueryData(['pages', 'detail', 7, 'current'], { title: 'Handover', current_version: 3 });
  client.setQueryData<VersionDiff>(['pages', 'diff', 7, 2, 3], {
    from: 2, to: 3, blocks: [{ key: 'notes', before, after, changes: ['changed'] }],
  });
  const html = await renderRoute(client, '/reports/7/diff?from=2&to=3');
  expect(html).toMatch(/<del[^>]*>Initial notes<\/del>.*<ins[^>]*>Final notes<\/ins>/s);
  expect(html).toMatch(/<details[^>]*>.*First paragraph.*Third paragraph.*<\/details>.*New finding/s);
});

it('does not treat a restricted baseline as proof of identical or unchanged content', async () => {
  const client = new QueryClient();
  const after: ResolvedBlock = { key: 'alert', title: 'New alert', type: 'text', state: 'ok', width: 'full', data: {} };
  client.setQueryData(['pages', 'detail', 7, 'current'], {
    title: 'Handover', current_version: 3, version: 3, snapshot: { blocks: [{ ...after, key: 'hidden', title: 'Filtered baseline' }] },
  });
  const key = ['pages', 'diff', 7, 2, 3];
  const path = '/reports/7/diff?from=2&to=3';
  client.setQueryData<VersionDiff>(key, { from: 2, to: 3, partial: true, blocks: [] });
  const empty = await renderRoute(client, path);
  expect(empty).toContain(i18n.t('reports:diff.noVisibleChanges'));
  expect(empty).not.toContain(i18n.t('reports:diff.noChangesTitle', { from: 2, to: 3 }));
  client.setQueryData<VersionDiff>(key, {
    from: 2, to: 3, partial: true, blocks: [{ key: 'alert', changes: ['added'], after }],
    header: { before: { title: 'Initial title', status: 'done' }, after: { title: 'Corrected title', status: 'done' } },
  });
  const changed = await renderRoute(client, path);
  expect(changed).toContain(i18n.t('reports:diff.partial'));
  expect(changed).toContain(i18n.t('reports:diff.summary.changed', { count: 1 }));
  expect(changed).toContain(i18n.t('reports:diff.summary.added', { count: 1 }));
  expect(changed).not.toContain('Filtered baseline');
  expect(changed).not.toContain('/v/2?block=alert');
  expect(changed).toContain('/v/3?block=alert');
});

it('prints the pinned version independently of the current report and gallery', async () => {
  const client = new QueryClient();
  client.setQueryData(['pages', 'export', 7, 2], frozenVersion);
  client.setQueryData(['pages', 'detail', 7, 'current'], { title: 'Newer report', version: 3, current_version: 3 });
  const html = await renderRoute(client, '/reports/7/v/2?print=1&layout=document');
  expect(html).toContain('href="/reports/7/v/2"');
  expect(html).toContain(i18n.t('reports:export.docPreviewTitle'));
  expect(html).toContain('Checkout report');
  expect(html).not.toContain('Newer report');
  expect(client.getQueryCache().findAll({ queryKey: ['pages', 'gallery'] })).toHaveLength(0);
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
  expect(html).toContain(i18n.t('reports:refutation.pass'));
  expect(html).toMatch(/<button\b[^>]*>E2<\/button>/);
});

it('shows the aggregate cache hit rate when the provider reported it, including zero', () => {
  const report = { ...legacyReport, input_tokens: 470_000, output_tokens: 1200 };
  expect(renderInvestigation({ ...report, cache_read_tokens: 376_000 })).toContain('Cache hit rate 80.00%');
  expect(renderInvestigation({ ...report, cache_read_tokens: 0 })).toContain('Cache hit rate 0.00%');
  expect(renderInvestigation({ ...report, cache_read_tokens: null })).not.toContain('Cache hit rate');
});

it.each([false, true])('only disables copying for a truncated command (complete command title truncated: %s)', async titleTruncated => {
  const clippedTitle = 'Shortened example';
  const completeTitle = 'Complete example';
  const prefix = '第一行\n  第二行';
  const command = `  Example & example\n    ${'第二行 '.repeat(24)}\nLast line  `;
  vi.mocked(Button).mockClear();
  const html = renderInvestigation({
    ...legacyReport,
    actions: [
      { kind: 'readonly', title: clippedTitle, command: prefix },
      { kind: 'readonly', title: completeTitle, command },
    ],
    truncated_fields: titleTruncated ? ['actions[0].command', 'actions[1].title'] : ['actions[0].command'],
  });
  const buttonFor = (title: string) => vi.mocked(Button).mock.calls.find(([props]) =>
    props['aria-label'] === i18n.t('investigate:actions.copyCommand', { title }),
  )?.[0];
  const copyButton = buttonFor(completeTitle);

  expect(html).toContain(prefix);
  expect(html.split(i18n.t('investigate:actions.commandTruncated'))).toHaveLength(2);
  expect(buttonFor(clippedTitle)?.disabled).toBe(true);
  expect(copyButton?.disabled).toBe(false);
  expect(copyButton?.onClick).toBeTypeOf('function');

  const writeText = vi.fn().mockResolvedValue(undefined);
  vi.stubGlobal('navigator', { clipboard: { writeText } });
  vi.stubGlobal('window', { isSecureContext: true, clearTimeout: vi.fn(), setTimeout: vi.fn() });
  try {
    await copyButton?.onClick?.({} as MouseEvent<HTMLButtonElement>);
    expect(writeText).toHaveBeenCalledExactlyOnceWith(command);
  } finally {
    vi.unstubAllGlobals();
  }
});

it('lifts a short stats block into the band under the conclusion and drops an impact card the header already covers', () => {
  const html = render(<PageView snapshot={{
    header: { title: 'Checkout latency', summary: 'Pool exhausted', verdict: 'root_cause' },
    blocks: [
      { type: 'callout', key: 'conclusion', width: 'two-thirds', state: 'ok', data: { points: ['Pool exhausted'] } },
      { type: 'stats', key: 'metrics', title: 'Key metrics', width: 'one-third', state: 'ok', data: { items: [
        { label: 'Incident duration', ref: 'R1', pick: 'incident_duration_seconds', value: 795, unit: 's', state: 'ok' },
        { label: 'Affected services', ref: 'R1', pick: 'affected_service_count', value: 2, state: 'ok' },
      ] } },
      { type: 'kv', key: 'impact', title: 'Impact', width: 'one-third', state: 'ok', data: { pairs: [
        { key: 'Object', field: { ref: 'R1', pick: 'object', value: 'checkout', state: 'ok' } },
      ] } },
      { type: 'text', key: 'notes', title: 'Notes', width: 'full', state: 'ok', data: { body: 'Detail' } },
    ],
    sources: [],
  }} />);

  expect(html).toContain('Incident duration');
  expect(html).not.toMatch(/data-block-key="metrics"/);
  expect(html).not.toMatch(/data-block-key="impact"/);
  expect(html).toContain('>checkout<');
  expect(html).toMatch(/data-block-key="notes"/);
});
