import { strFromU8, unzipSync } from 'fflate';
import { describe, expect, it } from 'vitest';
import { buildPptx } from './reportPptx';
import { buildVersionExportDoc } from './reportDoc';
import { chartPlacements, planPptx } from './pptxPlan';
import { deckStyles, selectTemplate, type TemplateChoice } from './deckTemplates';
import { prose } from './deckFrames';
import { box, checkPages, newPage, tableParts, text } from './pptxLayout';
import type { ResolvedBlock, VersionExport } from './types';

const start = Date.parse('2026-11-24T02:00:00Z');
const metric: ResolvedBlock = {
  key: 'main', title: 'Checkout P99', type: 'chart', width: 'full', state: 'ok', refs: ['E1'],
  data: { kind: 'line', unit: 'ms', series: [
    { label: 'Checkout', labels: { secret: 'PRIVATE_LABEL' }, points: [[start, 0], [start + 60000, 32.07], [start + 120000, 9]] },
  ], explore_url: 'https://example.invalid/PRIVATE_URL' },
};

function report(blocks: ResolvedBlock[], language = 'en'): VersionExport {
  return {
    id: 64, version: 3, status: 'done', language, exported_at: '2026-11-24T02:10:00Z', timezone: 'UTC',
    snapshot: {
      timezone: 'Asia/Taipei',
      header: {
        title: 'Checkout & billing', generated_at: '2026-11-24T02:08:00Z',
        summary: 'Checkout peaked at 32.07 ms', points: ['Gateway remained available [E1]'],
        recommendations: [{ text: 'Review connection time', kind: 'read_only', owner: 'SRE' }],
      },
      blocks,
      sources: [{ ref: 'E1', kind: 'query_promql', min_role: 'viewer',
        meta: { query: 'PRIVATE_QUERY', title: 'PRIVATE_TITLE', datasource: 'PRIVATE_DS', samples: 3 } }],
    },
  };
}

async function unpack(data: VersionExport, choice?: TemplateChoice) {
  const result = await buildPptx(null, data, 'America/Chicago', data.language, choice);
  const parts = unzipSync(new Uint8Array(await result.blob.arrayBuffer()));
  const read = (pattern: RegExp) => Object.entries(parts).filter(([key]) => pattern.test(key)).map(([, bytes]) => strFromU8(bytes));
  const slides = read(/^ppt\/slides\/slide\d+\.xml$/);
  const notes = read(/^ppt\/notesSlides\/notesSlide\d+\.xml$/);
  const workbooks = Object.entries(parts).filter(([key]) => key.endsWith('.xlsx')).flatMap(([, bytes]) =>
    Object.values(unzipSync(bytes)).map(value => strFromU8(value)));
  return { result, slides, notes, workbooks, xml: read(/\.xml$|\.rels$/).join('\n') };
}

describe('PowerPoint report', () => {
  it('keeps log controls out of Office XML and the embedded chart data', async () => {
    const label = 'api\u001b[33m & 服务🚥';
    const source = report([{ ...metric, data: { kind: 'bar', categories: [{ label, value: 1 }] } }]);
    source.snapshot.header.title = label;
    const { xml, workbooks } = await unpack(source);
    expect(workbooks.length).toBeGreaterThan(0);
    for (const output of [xml, workbooks.join('')]) {
      expect(output.includes('\u001b')).toBe(false);
      expect(output).toContain('&amp; 服务🚥');
    }
  });

  it('uses native masters, charts and complete editable tables, with public speaker notes and workbook data only', async () => {
    const table: ResolvedBlock = {
      type: 'table', key: 'service-data', title: 'Services', width: 'full', state: 'ok',
      data: {
        columns: [{ key: 'service' }, { key: 'ratio' }, { key: 'query' }],
        rows: Array.from({ length: 22 }, (_, i) => ({
          service: 'service-' + String(i).padStart(3, '0'), ratio: '32.07%', query: 'PRIVATE_COLUMN', hidden: 'PRIVATE_ROW',
        })),
      },
    };
    const { result, slides, notes, xml, workbooks } = await unpack(report([metric, table, {
      type: 'action_list', key: 'actions', width: 'full', state: 'ok',
      data: { items: [{ title: 'Recheck latency', command: 'PRIVATE_COMMAND', kind: 'approval', path: 'PRIVATE_PATH' }] },
    }]));
    expect(result.native).toBe(2);
    expect(result.images + result.unavailable).toBe(0);
    expect(slides.filter(s => s.includes('<c:chart '))).toHaveLength(2);
    expect(slides.filter(s => s.includes('service-0') && s.includes('<a:tbl>')).length).toBeGreaterThan(2);
    expect(slides.join('')).toContain('service-021');
    expect(slides.join('')).toContain('32.07%');
    expect(notes).toHaveLength(slides.length);
    expect(notes.join('')).toContain('Checkout peaked at 32.07 ms');
    expect(notes.join('')).toContain('Asia/Taipei');
    expect(notes.join('')).not.toContain('service-021');
    expect(workbooks.join('')).toContain('2026-11-24 10:00');
    expect(workbooks.join('')).toContain('<v>32.07</v>');
    expect(xml).toContain('slideLayouts/slideLayout5.xml');
    expect(xml + workbooks.join('')).not.toMatch(/PRIVATE_|TargetMode="External"/);
  });

  it('keeps a missing hour off native Office lines and carries the warning into the slide and notes', async () => {
    const end = start + 3_600_000;
    const points = [[start, 0], [end, 0]];
    for (const [step_ms, notice] of [[15_000, 'Missing samples'], [undefined, 'Sampling interval unknown']] as const) {
      const source = report([{ ...metric, data: { kind: 'line', window: [start, end],
        series: [{ label: 'Errors', step_ms, points }] } }]);
      const { result, slides, notes, workbooks } = await unpack(source);
      expect(result.native).toBe(0);
      expect(workbooks).toHaveLength(0);
      expect(slides.join('')).toContain(notice);
      expect(notes.join('')).toContain(notice);
    }
    const complete = report([{ ...metric, data: { kind: 'line', series: [{ label: 'Errors', step_ms: end - start, points }] } }]);
    expect((await unpack(complete)).result.native).toBeGreaterThan(0);
  });

  it.each(['en', 'zh-CN', 'zh-TW'])('marks unavailable sparse plots and keeps event provenance in %s', async language => {
    const { result, slides, notes, workbooks } = await unpack(report([
      { ...metric, data: { kind: 'line', series: [{ label: 'P99', points: [[start, 4], [start + 60000, null]] }] } },
      { type: 'timeline', key: 'timeline', title: 'Gateway', width: 'full', state: 'ok',
        data: { events: Array.from({ length: 9 }, (_, i) => ({ at: start + i * 60000, kind: 'alert', label: 'event-' + i, ref: 'E1' })) } },
    ], language));
    expect(result.native).toBe(0);
    expect(result.unavailable).toBeGreaterThan(0);
    expect(workbooks).toHaveLength(0);
    const warning = language === 'en' ? 'Figure unavailable' : language === 'zh-TW' ? '圖形無法匯出' : '图形无法导出';
    expect(slides.join('')).toContain(warning);
    expect(notes.join('')).toContain(warning);
    expect(slides.join('')).toContain('event-8');
    expect(slides.join('')).toContain('2026-11-24 10:08');
    expect(slides.join('')).toContain('prst="ellipse"');
  });

  it('paginates unbroken identifiers and wide evidence tables, preserving the last row and column', () => {
    const identifier = 'pod-'.repeat(530) + 'end-of-id';
    const blocks: ResolvedBlock[] = [
      { type: 'text', key: 'explanation', width: 'full', state: 'ok', data: { body: '延迟变化及原因'.repeat(240) + identifier } },
      { type: 'table', key: 'table', width: 'full', state: 'ok', data: {
        columns: Array.from({ length: 13 }, (_, i) => ({ key: 'col-' + i })),
        rows: [Object.fromEntries(Array.from({ length: 13 }, (_, i) => ['col-' + i, i === 1 ? identifier : 'value-' + i]))],
      } },
    ];
    const doc = buildVersionExportDoc(report(blocks, 'zh-CN'), 'zh-CN', undefined, 'UTC', 'pptx');
    const { pages } = planPptx(doc, 'zh-CN', 'UTC');
    const shapes = pages.flatMap(p => p.items);
    const cells = shapes.flatMap(item => item.kind === 'table' ? item.rows.flat().map(cell => cell.text) : []);
    const body = shapes.flatMap(item => item.kind === 'text' ? [item.text] : []).join('').replaceAll('\n', '');
    expect(body).toContain('end-of-id');
    expect(cells).toContain('value-12');
    expect(cells.filter(s => s.includes('pod-') || s.includes('end-of-id')).join('').replaceAll('\n', '')).toBe(identifier);
    expect(pages.every(p => p.overflow.length === 0)).toBe(true);
  });

  it('applies registered templates to the same source without exposing a free-form layout or changing plotted values', async () => {
    const source = report([{ ...metric, data: { ...metric.data as object, theme: 'PRIVATE_TEMPLATE', x: -1, fontSize: 200 } }]);
    const before = JSON.stringify(source);
    const doc = buildVersionExportDoc(source, 'en');
    const looks = new Set<string>();
    const bodies = new Set<string>();
    for (const choice of deckStyles) {
      const plan = planPptx(doc, 'en', 'UTC', choice);
      const { template } = plan;
      const plots = chartPlacements(plan);
      expect(template.id).toBe(choice);
      expect(plots.length).toBeGreaterThan(0);
      expect(plots.every(p => p.deckTheme === template.interior.scheme)).toBe(true);
      expect(plots[0].chart?.data[0].values).toEqual([0, 32.07, 9]);
      const { result, xml, workbooks } = await unpack(source, choice);
      expect(result.pages).toBe(plan.pages.length);
      expect(result.template).toBe(choice);
      expect(workbooks.join('')).toContain('<v>32.07</v>');
      expect(xml).not.toContain('PRIVATE_TEMPLATE');
      expect(xml).toContain(template.sheets.Cover.background);
      looks.add(template.graphic);
      bodies.add([template.sheets.Briefing.background, template.interior.head, template.summary].join('/'));
    }
    expect(looks.size).toBe(deckStyles.length);
    expect(bodies.size).toBe(deckStyles.length);
    expect(JSON.stringify(source)).toBe(before);
    expect(selectTemplate('review').id).toBe('review');
    expect(selectTemplate('investigation').id).toBe('signal');
    expect(selectTemplate(undefined, '__proto__' as TemplateChoice).id).toBe('atlas');
  });

  it('balances short paragraphs and labels chart continuations with the actual subject, not another series peak', () => {
    const paragraphs = Array.from({ length: 15 }, (_, i) => 'Entry ' + i);
    const chunks = prose('Notes', '', paragraphs).map(page => page.items
      .flatMap(item => item.kind === 'text' && !item.role ? item.text.split('\n') : []));
    expect(chunks.map(part => part.length)).toEqual([8, 7]);
    expect(chunks.flat()).toEqual(paragraphs);
    const series = Array.from({ length: 8 }, (_, i) => ({
      label: 'zone-' + i, step_ms: 60_000, points: [[start, i], [start + 60000, i + 1]],
    }));
    const source = report([{ ...metric, data: { kind: 'line', unit: 'ms', series } }]);
    const plan = planPptx(buildVersionExportDoc(source, 'en'), 'en', 'UTC');
    const slides = plan.pages.filter(p => p.kind === 'figure');
    expect(slides.length).toBeGreaterThan(1);
    expect(slides.every(p => p.title === metric.title)).toBe(true);
    const charts = chartPlacements(plan).flatMap(p => p.chart?.part ? [p.chart] : []);
    expect(charts.flatMap(c => c.data.map(s => s.name))).toEqual(series.map(s => s.label));
    expect(charts.every(c => c.axis?.max === charts[0].axis?.max)).toBe(true);
  });

  it('writes editable flow ribbons, source links and scaled gauges without rasterising', async () => {
    const data = report([
      { type: 'chart', key: 'handoff', title: 'Channel split', width: 'full', state: 'ok',
        data: { kind: 'sankey', unit: 'count', nodes: ['Mobile', 'Desktop', 'Orders', 'Status', 'Refunds'],
          links: [{ from: 'Mobile', to: 'Orders', value: 4200 }, { from: 'Mobile', to: 'Status', value: 1600 },
            { from: 'Desktop', to: 'Status', value: 2300 }, { from: 'Desktop', to: 'Refunds', value: 900 }] } },
      { type: 'chart', key: 'pool', title: 'Pool utilization', width: 'full', state: 'ok',
        data: { kind: 'gauge', unit: '%', field: { state: 'ok', value: 73.42, unit: '%', ref: 'E1', pick: 'value' },
          threshold: { state: 'ok', value: 85, unit: '%', ref: 'E1', pick: 'value' } } },
      { type: 'chart', key: 'progress', title: 'Rollout', width: 'full', state: 'ok',
        data: { kind: 'progress', unit: 'ratio', field: { state: 'ok', value: 0.6125, unit: 'ratio', ref: 'E1', pick: 'value' } } },
    ]);
    const { result, slides } = await unpack(data, 'pulse');
    expect(result).toMatchObject({ drawings: 3, images: 0, unavailable: 0 });
    const index = slides.findIndex(s => s.includes('<a:custGeom>'));
    expect(index).toBeGreaterThan(0);
    const bands = slides[index].match(/<a:custGeom>.*?<\/a:custGeom>/gs) ?? [];
    expect(bands).toHaveLength(4);
    for (const band of bands) {
      expect(band.match(/<a:cubicBezTo>/g)).toHaveLength(2);
      expect(band).toMatch(/<a:close\s*\/>/);
    }
    const text = slides[index + 1].replace(/<[^>]*>|[\s,]/g, '');
    expect(text).toContain('MobileOrders4200');
    expect(text).toContain('DesktopStatus2300');
    for (const reading of ['73.42%', '85.00%', '61.25%']) expect(slides.some(s => s.includes(reading))).toBe(true);
  });

  it('rejects overlaps, impossible table geometry and out-of-canvas placements before encoding', () => {
    const page = newPage('Briefing');
    text(page, 'one', box(0, 0, 100, 50), 20);
    text(page, 'two', box(50, 0, 100, 50), 20);
    expect(() => checkPages([page])).toThrow(/overlap/);
    page.items.pop();
    text(page, 'three', box(0, 701, 100, 50), 20);
    expect(() => checkPages([page])).toThrow(/outside/);
    page.items = tableParts({ headers: ['A'], rows: [[{ text: '1' }]] }, box(50, 100, 700, 400), []);
    page.items[0].pos.h = 12;
    expect(() => checkPages([page])).toThrow(/geometry/);
  });
});
