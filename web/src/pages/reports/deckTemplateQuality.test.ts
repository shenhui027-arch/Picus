import { describe, expect, it } from 'vitest';
import { chartAppearance } from './deckChartLayout';
import { deriveFigureNotes } from './deckNotes';
import { planPptx } from './pptxPlan';
import { renderTopologyToSvg } from './topologyFigure';
import { tables } from './deckEvidence';
import type { Context } from './deckFrames';
import { brand, deckStyles, selectTemplate, slots } from './deckTemplates';
import { plotTracks } from './deckTracks';
import { formatChangeAmount, formatScore } from './format';
import { checkPages, newPage, type Sheet } from './pptxLayout';
import { buildReportDoc, createReportTranslator } from './reportDoc';
import { categoryExtremes } from './reportDocSections';
import type { ChartBlockData, ResolvedBlock, TopologyBlockData } from './types';

const doc = buildReportDoc({ header: { title: 'SLO' }, blocks: [], sources: [] }, 'weekly', 'en', 'UTC');
const ctx: Context = { doc, zone: 'UTC', t: createReportTranslator('en'), template: selectTemplate() };
const sheet: Sheet = { headers: ['Span', 'Duration'], rows: [
  [{ text: 'request' }, { text: '25 ms' }], [{ text: 'cached' }, { text: '0 ms' }],
] };

describe('measured template slots', () => {
  it('keeps the four edges invariant across reads, coverage notes, tall continuations and templates', () => {
    for (const style of deckStyles) {
      const context = { ...ctx, template: selectTemplate(undefined, style) };
      for (const count of [1, 2, 7, 8, 17, 50]) {
        const rows = Array.from({ length: count }, (_, i) => [{ text: 'id-' + i }, { text: i + ' ms' }]);
        const pages = tables(context, 'Volume', 'Data', { ...sheet, rows }, 'A-1', count % 2 ? ['Zero failures'] : []);
        checkPages(pages);
        const values = pages.flatMap(p => {
          const part = p.items.find(item => item.kind === 'table')!;
          expect(part.pos).toEqual(slots.table.full);
          expect(part.widths.reduce((a, b) => a + b)).toBe(part.pos.w);
          expect(part.heights.reduce((a, b) => a + b)).toBe(part.pos.h);
          return part.rows.slice(1).map(row => row[0].text);
        });
        expect(values).toEqual(rows.map(r => r[0].text));
      }
    }
    const [page] = tables(ctx, 'Volume', 'Data', sheet);
    page.items.find(item => item.kind === 'table')!.widths[0]++;
    expect(() => checkPages([page])).toThrow(/table geometry/);
  });

  it('keeps real offsets and zero duration without manufacturing an interval', () => {
    const rows = [{ duration_ms: 25, offset_ms: 25 }, { duration_ms: 0, offset_ms: 80 }];
    const block: ResolvedBlock = { type: 'waterfall', key: 'spans', width: 'full', state: 'ok', data: { duration_ms: 100, rows } };
    const page = newPage('Evidence');
    expect(plotTracks(page, ctx, block, sheet, slots.table.full)).toBe(true);
    checkPages([page]);
    const tracks = page.items.flatMap(item => item.kind === 'rule' && item.color === brand.surface ? [item.pos] : []);
    const bars = page.items.flatMap(item => item.kind === 'rule' && item.color === brand.cobalt ? [item.pos] : []);
    expect(tracks).toHaveLength(2);
    expect(bars).toHaveLength(1);
    expect(bars[0].w).toBeCloseTo(tracks[0].w / 4);
    expect(bars[0].x).toBeCloseTo(tracks[0].x + bars[0].w);
    for (const data of [{ rows, partial: true }, { rows: [{ duration_ms: 25 }, rows[1]] }]) {
      const blank = newPage('Evidence');
      expect(plotTracks(blank, ctx, { ...block, data }, sheet, slots.table.full)).toBe(false);
      expect(blank.items).toHaveLength(0);
    }
  });

  it('distinguishes group totals, individual series, missing observations and zeroes', () => {
    const categories = [
      { label: 'api', series: 'a', value: 4 }, { label: 'api', series: 'b', value: 5 },
      { label: 'web', series: 'a', value: 7 }, { label: 'web', series: 'b', value: 0 },
    ];
    const stack = { kind: 'stacked_bar' as const, categories, unit: 'count' };
    expect(categoryExtremes(stack)?.high).toMatchObject({ label: 'api', count: 2, value: 9, stacked: true });
    const grouped = categoryExtremes({ kind: 'bar', categories });
    expect(grouped?.high).toMatchObject({ label: 'web · a', count: 2, value: 7 });
    expect(grouped?.low).toMatchObject({ label: 'web · b', value: 0 });
    for (const data of [categories.slice(0, 3), [...categories, categories[0]], [{ ...categories[0], unit: 'ms' }, ...categories.slice(1)]]) {
      expect(categoryExtremes({ ...stack, categories: data })).toBeUndefined();
    }
  });

  it('uses percentage points for absolute differences without losing the scale of rates', () => {
    expect(formatChangeAmount(.0035 - .0245, 'ratio')).toBe('−2.10 pp');
    expect(formatChangeAmount(.35 - 2.45, '%', '个百分点')).toBe('−2.10 个百分点');
    expect(formatChangeAmount(0, 'pct')).toBe('0.00 pp');
    expect(formatScore(87.65, '—')).toBe('87.65 / 100');
    expect(formatScore(null, '—')).toBe('—');
  });
});

const t = createReportTranslator('en');

function report(data: ChartBlockData | TopologyBlockData) {
  return buildReportDoc({ header: { title: 'Checkout' }, sources: [], blocks: [
    { type: 'center' in data ? 'topology' : 'chart', state: 'ok', key: 'graph', title: 'Gateway', width: 'full', data },
  ] }, 'general-analysis', 'en', 'UTC');
}

describe('presentation evidence', () => {
  it('packs short appendix groups on a single native grid with aligned margins', () => {
    const overview = buildReportDoc({ header: { title: 'Audit' }, sources: [], blocks: [] }, 'general-analysis', 'en', 'UTC');
    overview.appendices = (['B', 'C'] as const).map(letter => ({ letter, title: 'Items ' + letter,
      items: [{ id: letter + '-1', title: 'Cache', body: 'Verified ' + letter }] }));
    const appendix = planPptx(overview, 'en', 'UTC').pages.filter(p => p.appendices?.length);
    expect(appendix).toHaveLength(1);
    expect(appendix[0].appendices).toEqual(['B', 'C']);
    const tables = appendix[0].items.filter(i => i.kind === 'table');
    expect(tables).toHaveLength(1);
    expect(tables[0].pos).toEqual(slots.table.full);
    for (const letter of ['B', 'C']) {
      const row = tables[0].rows.find(r => r[1].text === letter + '-1')!;
      expect(row[0].text).toContain('Appendix ' + letter);
      expect(row.at(-1)?.text).toBe('Verified ' + letter);
    }
  });

  it('assigns distinct series and keeps reserved status colours for every template', () => {
    const ring = { kind: 'donut' as const, unit: '', data: [{ name: 'Services',
      labels: Array.from('abcdefgh'), values: [1, 2, 3, 4, 5, 6, 7, 8] }] };
    for (const id of deckStyles) {
      const { series, scheme } = selectTemplate(undefined, id).interior;
      for (const sliceTones of [undefined, [undefined, 'info' as const, 'danger' as const]]) {
        const { palette, ink } = chartAppearance({ ...ring, sliceTones }, 1184, series, scheme);
        if (sliceTones) expect(palette.slice(1, 3)).toEqual([ink.info, ink.danger]);
        for (const [i, value] of palette.entries()) for (const prev of palette.slice(0, i)) {
          const diff = (j: number) => parseInt(value.slice(j, j + 2), 16) - parseInt(prev.slice(j, j + 2), 16);
          expect(Math.hypot(diff(1), diff(3), diff(5)), [id, value, prev].join(' ')).toBeGreaterThanOrEqual(32);
        }
      }
    }
  });

  it('reports an observed value across gaps and reads the newest timestamp at the right precision', () => {
    const line = (points: [number, number | null][], unit = 'ms') =>
      report({ kind: 'line', series: [{ label: 'API', unit, points }] }).sections.flatMap(s => s.figures)[0];
    const missing = line([[1000, 0], [2000, null], [3000, 0]]);
    expect(missing.caption).toContain('Incomplete coverage');
    expect(missing.caption).toContain('n = 2');
    expect(deriveFigureNotes(missing, [], 'API', t)).toEqual([]);
    const tiny = line([[3000, 0.002], [2000, 0.004], [1000, 0.001]]);
    expect(tiny.caption).toContain('0.004 ms');
    expect(deriveFigureNotes(tiny, [], 'API', t)).toEqual(['API: peak 0.004 ms, latest 0.002 ms']);
    expect(line([[1000, 0.00001], [2000, 0.00004]], 'ratio').caption).toContain('0.004%');
  });

  it('binds long public names and each directed link to a stable ordinal in the next editable table', () => {
    const data = {
      center: '2', nodes: [{ id: '1', name: '2' },
        { id: '2', name: 'cluster-eu-payments-shard-0001'.repeat(2), status: 'ok' },
        { id: '3', name: 'cluster-eu-payments-shard-0002'.repeat(2), status: 'warn' }],
      edges: [{ from: '1', to: '2', relation: 'calls' }, { from: '2', to: '3', relation: 'replicates' }],
    };
    const pages = planPptx(report(data), 'en', 'UTC', 'pulse').pages;
    const index = pages.findIndex(p => p.directories?.length);
    expect(index).toBeGreaterThan(0);
    const sheet = pages[index + 1].items.find(item => item.kind === 'table');
    const cells = sheet?.rows.flatMap(row => row.map(c => c.text.replaceAll('\n', ''))) ?? [];
    for (const item of ['calls', 'replicates', data.nodes[1].name, data.nodes[2].name]) {
      expect(cells.some(s => s.includes(item)), item).toBe(true);
    }
    expect(cells.filter(s => s.includes('Focus'))).toHaveLength(1);
    expect(cells.find(s => s.includes('Focus'))).toContain('N2');
    const svg = renderTopologyToSvg(data, 850, t, 'dark')!.svg;
    expect(svg.match(/stroke-width="3"/g)).toHaveLength(1);
    for (const tag of ['N1', 'N2', 'N3', '…0001', '…0002', 'Unknown', 'Focus']) expect(svg).toContain(tag);
  });
});
