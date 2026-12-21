import { strFromU8, unzipSync } from 'fflate';
import { describe, expect, it } from 'vitest';
import { buildPptx } from './reportPptx';
import { buildVersionExportDoc } from './reportDoc';
import { planPptx } from './pptxPlan';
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

async function unpack(data: VersionExport) {
  const result = await buildPptx(null, data, 'America/Chicago');
  const parts = unzipSync(new Uint8Array(await result.blob.arrayBuffer()));
  const read = (pattern: RegExp) => Object.entries(parts).filter(([key]) => pattern.test(key)).map(([, bytes]) => strFromU8(bytes));
  const slides = read(/^ppt\/slides\/slide\d+\.xml$/);
  const notes = read(/^ppt\/notesSlides\/notesSlide\d+\.xml$/);
  const workbooks = Object.entries(parts).filter(([key]) => key.endsWith('.xlsx')).flatMap(([, bytes]) =>
    Object.values(unzipSync(bytes)).map(value => strFromU8(value)));
  return { result, slides, notes, workbooks, xml: read(/\.xml$|\.rels$/).join('\n') };
}

describe('PowerPoint report', () => {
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
