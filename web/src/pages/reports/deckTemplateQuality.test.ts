import { describe, expect, it } from 'vitest';
import { tables } from './deckEvidence';
import type { Context } from './deckFrames';
import { brand, deckStyles, selectTemplate, slots } from './deckTemplates';
import { plotTracks } from './deckTracks';
import { formatChangeAmount, formatScore } from './format';
import { checkPages, newPage, type Sheet } from './pptxLayout';
import { buildReportDoc, createReportTranslator } from './reportDoc';
import { categoryExtremes } from './reportDocSections';
import type { ResolvedBlock } from './types';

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
