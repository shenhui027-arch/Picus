import { expect, it } from 'vitest';
import { strFromU8, unzipSync } from 'fflate';
import PptxGenJS from 'pptxgenjs';
import { addOfficeChart } from './deckCharts';
import { brand } from './deckTemplates';
import { editableChart, exportPlan, projectExportBlock, sameProjection } from './exportPlan';
import type { ResolvedBlock, VersionExport } from './types';

const block: ResolvedBlock = {
  key: 'requests', title: 'Requests', type: 'chart', width: 'full', state: 'ok',
  data: { kind: 'bar', unit: 'req/s', categories: [{ label: 'api', value: 32.07 }, { label: 'web', value: 0 }],
    explore_url: 'https://example.invalid/forbidden' },
};
const report: VersionExport = {
  id: 7, version: 2, exported_at: '2026-11-25T02:00:00Z', timezone: 'Asia/Taipei', language: 'en', status: 'done',
  snapshot: { header: { title: 'Checkout' }, blocks: [block], sources: [] },
};

it('projects legacy columns and key/value rows without changing the source or hiding business metrics', () => {
  const table = (key: string, labels: string[], cells: (string | boolean | number)[][]): ResolvedBlock => ({
    ...block, key, type: 'table', refs: ['E7'], data: {
      columns: labels.map((label, i) => ({ key: 'c' + (i + 1), label })),
      rows: cells.map(values => Object.fromEntries(values.map((v, i) => ['c' + (i + 1), v]))),
      figure: { component: 'KeyValue' }, binding: { tool: 'QAZ401' },
    },
  });
  const blocks: ResolvedBlock[] = [
    table('columns', ['Service', 'Query ', ' Arguments', ' SQL ', 'Command ', 'API Key', 'client_secret', 'access_token', 'cookie', ' SQL latency ', 'role'],
      [['token-service', 'QAZ101', 'QAZ102', 'QAZ103', 'QAZ104', 'QAZ201', 'QAZ202', 'QAZ203', 'QAZ204', 0, 'viewer']]),
    table('pairs', ['label', 'value'], [['token', 'QAZ301'], ['Query ', 'QAZ302'], ['client_secret', 'QAZ303'], ['SQL latency', 24.019], ['Service', 'token-service']]),
    table('named', [' Name ', 'VALUE'], [['　sql　', 'QAZ304'], ['Query latency', false]]),
    table('simplified', [' 名称 ', '数值'], [[' 密码 ', 'QAZ307'], ['队列', 0]]),
    table('traditional', ['標籤', '數值'], [['密鑰', 'QAZ308'], ['狀態', false]]),
    table('keyed', ['鍵', '值'], [['token', 'QAZ309'], ['SQL latency', 4]]),
    { ...block, type: 'kv', key: 'typed', data: { pairs: [{ key: ' args ', text: 'QAZ305' },
      { key: 'Timing', field: { label: ' Query ', value: 'QAZ306' } }, { key: 'SQL latency', text: '34 ms' }] } },
  ];
  const source = { ...report, partial: true, snapshot: { ...report.snapshot, blocks } };
  const before = JSON.stringify(source);
  const projected = blocks.map(projectExportBlock);
  expect(JSON.stringify(projected)).not.toMatch(/QAZ|binding|figure/);
  expect(projected[0]).toMatchObject({ refs: ['E7'], data: {
    columns: [{ key: 'c1', label: 'Service' }, { key: 'c10', label: ' SQL latency ' }, { key: 'c11', label: 'role' }],
    rows: [{ c1: 'token-service', c10: 0, c11: 'viewer' }],
  } });
  expect(projected[1].data).toMatchObject({ rows: [{ c2: null }, { c2: null }, { c2: null }, { c2: 24.019 }, { c2: 'token-service' }] });
  expect(projected[2].data).toMatchObject({ rows: [{ c2: null }, { c2: false }] });
  expect(projected[3].data).toMatchObject({ rows: [{ c2: null }, { c2: 0 }] });
  expect(projected[4].data).toMatchObject({ rows: [{ c2: null }, { c2: false }] });
  expect(projected[5].data).toMatchObject({ rows: [{ c2: null }, { c2: 4 }] });
  expect(projected[6].data).toMatchObject({ pairs: [{ key: ' args ' }, { key: 'Timing' }, { key: 'SQL latency', text: '34 ms' }] });
  const plan = exportPlan(source);
  expect(plan.partial).toBe(true);
  expect(plan.issues.filter(i => i.issue === 'private').map(i => i.blockKey)).toEqual(blocks.map(b => b.key));
  expect(JSON.stringify(source)).toBe(before);
});

it('writes editable Office charts and an independent workbook with only plotted values', async () => {
  const chart = editableChart(block, report.timezone)!;
  const ppt = new PptxGenJS();
  addOfficeChart(ppt, ppt.addSlide(), chart, { x: 1, y: 1, w: 8, h: 4 }, brand.series);
  const blob = await ppt.write({ outputType: 'blob' }) as Blob;
  const parts = unzipSync(new Uint8Array(await blob.arrayBuffer()));
  const xlsx = unzipSync(parts['ppt/embeddings/Microsoft_Excel_Worksheet1.xlsx']);
  expect(strFromU8(parts['ppt/charts/chart1.xml'])).toContain('<c:v>32.07</c:v>');
  const sheet = strFromU8(xlsx['xl/worksheets/sheet1.xml']);
  const table = strFromU8(xlsx['xl/tables/table1.xml']);
  expect(table).toMatch(/<table [^>]*ref="A1:B3"/);
  expect(sheet).toContain('<v>32.07</v>');
  expect(sheet).toContain('<c r="B3"><v>0</v></c>');
  expect(Object.values({ ...parts, ...xlsx }).some(v => strFromU8(v).includes('example.invalid'))).toBe(false);
});

it('preserves partial coverage, nulls and unequal spacing by declining native conversion', () => {
  const line = (points: unknown[], partial = false) => ({ ...block, data: {
    kind: 'line', series: [{ label: 'api', points, coverage: { partial } }],
  } });
  const points = [[0, 0], [60000, 3], [120000, 1]];
  expect(editableChart(line(points), 'UTC')?.data[0].values).toEqual([0, 3, 1]);
  expect(editableChart(line([...points, [240000, 4]]), 'UTC')).toBeUndefined();
  expect(editableChart(line([...points, [180000, null]]), 'UTC')).toBeUndefined();
  const incomplete = line(points, true);
  expect(editableChart(incomplete, 'UTC')).toBeUndefined();
  expect(exportPlan({ ...report, snapshot: { ...report.snapshot, blocks: [incomplete] } }).affected).toHaveLength(1);
  expect(sameProjection(report, { ...report, exported_at: '' })).toBe(true);
  expect(sameProjection(report, { ...report, snapshot: { ...report.snapshot, blocks: [] } })).toBe(false);
});

it('pivots complete grouped data in first-seen order and preserves series when switching bar orientation', () => {
  const categories = [
    { label: 'west', series: 'read', value: 40 }, { label: 'east', series: 'write', value: 0 },
    { label: 'east', series: 'read', value: 3 }, { label: 'west', series: 'write', value: -2.5 },
  ];
  const data = { kind: 'bar', orientation: 'vertical', categories, unit: 'ms' };
  const chart = editableChart({ ...block, data }, 'UTC')!;
  expect(chart.kind).toBe('bar');
  expect(chart.vertical).toBe(true);
  expect(chart.data).toMatchObject([
    { name: 'read', labels: ['west', 'east'], values: [40, 3] },
    { name: 'write', labels: ['west', 'east'], values: [-2.5, 0] },
  ]);
  for (const mode of [{ stack: true }, { kind: 'stacked_bar' }]) {
    const stacked = editableChart({ ...block, data: { ...data, ...mode, orientation: 'horizontal' } }, 'UTC');
    expect(stacked).toMatchObject({ kind: 'stacked_bar', horizontal: true, data: chart.data });
  }
  for (const invalid of [categories.slice(1), [...categories, categories[0]], [...categories, { label: 'extra', value: 3 }]]) {
    expect(editableChart({ ...block, data: { ...data, categories: invalid } }, 'UTC')).toBeUndefined();
  }
});

it('rejects unsupported semantics instead of relabelling other visuals as an editable chart', () => {
  const point = { x: 1, y: 3 };
  const pie = { kind: 'pie', slices: [{ label: 'one', value: 1 }] };
  const scatter = (points: unknown[]) => ({ kind: 'scatter', points });
  const unsupported = [
    { ...pie, slices: [{ label: 'one', value: 0 }] }, { ...pie, slices: [{ label: 'one', value: -1 }] },
    { ...pie, slices: [{ label: 'time', unit: 'ms', value: 1 }, { label: 'size', unit: 'MB', value: 2 }] },
    { ...pie, threshold: { value: 1 } }, { ...pie, unit: 'ratio' }, { ...pie, points: [point] },
    { kind: 'area', series: [{ label: 'one', points: [[0, 3], [1000, null]] }] },
    { kind: 'area', series: [{ label: 'one', points: [[0, 3], [1000, 4], [7000, 5]] }] },
    { kind: 'heatmap', points: [point] }, { kind: 'gauge', field: { value: 1 } },
    scatter([{ ...point, value: 0 }]), scatter([{ ...point, label: 'site' }]), scatter([{ ...point, x: 'X' }]),
    scatter([{ ...point, x: 1797501000000 }]), { ...scatter([point]), time_x: true },
    scatter([{ ...point, series: 'a' }, { ...point, series: 'b', x: 2 }]),
  ];
  for (const data of unsupported) {
    const item = { ...block, data };
    expect(editableChart(item, 'UTC')).toBeUndefined();
    expect(exportPlan({ ...report, snapshot: { ...report.snapshot, blocks: [item] } }, 'pptx').issues)
      .toContainEqual({ blockKey: block.key, format: 'pptx', issue: 'interactive', handling: 'static' });
  }
});

it('classifies frozen VisualCanvas as interactive-to-table and keeps WhatIf/CompareCard free of unsupported warnings', () => {
  const blocks: ResolvedBlock[] = [
    {
      ...block, key: 'canvas', type: 'table', data: {
        columns: [{ key: 'c1', label: 'field' }, { key: 'c2', label: 'value' }],
        rows: [{ c1: 'title', c2: 'State Machine' }],
        figure: { component: 'VisualCanvas' },
      },
    },
    {
      ...block, key: 'whatif', type: 'table', data: {
        columns: [{ key: 'c1', label: 'item' }, { key: 'c2', label: 'kind' }, { key: 'c3', label: 'value' }, { key: 'c4', label: 'detail' }],
        rows: [{ c1: 'Replicas', c2: 'input', c3: 4, c4: 'key=replicas · range=1–16' }],
        figure: { component: 'WhatIf' },
      },
    },
    {
      ...block, key: 'cmp', type: 'table', data: {
        columns: [{ key: 'c1', label: 'metric' }, { key: 'c2', label: 'Before' }, { key: 'c3', label: 'After' }],
        rows: [{ c1: 'P99', c2: '120 ms', c3: '340 ms' }],
        figure: { component: 'CompareCard' },
      },
    },
  ];
  const plan = exportPlan({ ...report, snapshot: { ...report.snapshot, blocks } }, 'docx');
  expect(plan.issues).toEqual([
    { blockKey: 'canvas', format: 'docx', issue: 'interactive', handling: 'table' },
  ]);
});
