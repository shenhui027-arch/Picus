import { describe, expect, it } from 'vitest';
import { getExportChartTheme } from '../../ui/chart/exportTheme';
import type { Context } from './deckFrames';
import { placeHeatmap } from './deckHeatmap';
import { selectTemplate } from './deckTemplates';
import { box, checkPages, newPage, text, type Page } from './pptxLayout';
import { createReportTranslator } from './reportDocLocalization';
import type { ChartBlockData } from './types';

const area = box(48, 224, 1184, 372);
function context(style: 'atlas' | 'signal' = 'atlas'): Context {
  return { template: selectTemplate(undefined, style), zone: 'Asia/Shanghai',
    t: createReportTranslator('zh-CN'), doc: {} as Context['doc'] };
}

const causes = ['支付超时', '库存冲突', '鉴权拒绝', '其他原因'];
const readings = [
  [410, 510, 520, 690, 1540, 830, 540],
  [350, 330, 340, 350, 590, 450, 390],
  [225, 240, 245, 270, 390, 330, 260],
  [170, 160, 180, 190, 280, 220, 200],
];
const gallery: ChartBlockData = { kind: 'heatmap', unit: 'count',
  points: readings.flatMap((values, j) => values.map((value, i) => ({ x: '12/' + (14 + i), y: causes[j], value }))) };

function cell(page: Page, column: string, row: string) {
  const labels = page.items.filter(item => item.kind === 'text');
  const { x, w } = labels.find(item => item.text === column)!.pos;
  const { y, h } = labels.find(item => item.text === row)!.pos;
  const label = labels.find(item => item.pos.x === x && item.pos.y === y)!;
  const paint = page.items.find(item => item.kind === 'rule' && item.pos.x === x && item.pos.y === y);
  expect(label.pos).toEqual({ x, y, w, h });
  if (paint) expect(paint.pos).toEqual(label.pos);
  return { label, fill: paint?.kind === 'rule' ? paint.color : undefined };
}

function luminance(color: string) {
  const [r, g, b] = color.match(/../g)!.map(part => parseInt(part, 16) / 255)
    .map(v => v <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
}

describe('editable slide heatmap', () => {
  it.each(['atlas', 'signal'] as const)('aligns every gallery value and colour to both axes on %s', style => {
    const page = newPage('Briefing');
    const ctx = context(style);
    const before = structuredClone(gallery);
    expect(placeHeatmap(page, gallery, area, ctx)).toBe(true);
    expect(gallery).toEqual(before);
    checkPages([page]);
    expect(page.items.every(i => (i.kind === 'rule' || i.kind === 'text') && i.role === 'heatmap')).toBe(true);
    expect(page.items.some(i => i.kind === 'text' && i.text === '次数')).toBe(true);
    const scale = getExportChartTheme(ctx.template.interior.scheme).sequential.map(c => c.slice(1).toUpperCase());
    const legend = page.items.filter(i => i.kind === 'rule').filter(i => i.pos.h === 12);
    expect(legend.map(i => i.color)).toEqual(scale);
    const left = cell(page, '12/14', causes[0]).label.pos.x;
    const last = cell(page, '12/20', causes[0]).label.pos;
    expect(legend[0].pos.x - left).toBeCloseTo(last.x + last.w - legend.at(-1)!.pos.x - legend.at(-1)!.pos.w);
    for (const { x, y, value } of gallery.points!) {
      const { label, fill } = cell(page, String(x), String(y));
      expect(label.text).toBe(String(value));
      expect(scale).toContain(fill);
      const ink = luminance(label.color!), bg = luminance(fill!);
      expect((Math.max(ink, bg) + 0.05) / (Math.min(ink, bg) + 0.05)).toBeGreaterThanOrEqual(4.5);
    }
    expect(cell(page, '12/15', '其他原因').fill).toBe(scale[0]);
    expect(cell(page, '12/18', '支付超时').fill).toBe(scale.at(-1));
    for (const { pos } of page.items) {
      expect(pos.x).toBeGreaterThanOrEqual(area.x);
      expect(pos.y).toBeGreaterThanOrEqual(area.y);
      expect(pos.x + pos.w).toBeLessThanOrEqual(area.x + area.w + 0.001);
      expect(pos.y + pos.h).toBeLessThanOrEqual(area.y + area.h + 0.001);
    }
  });

  it('keeps every label on a single line in a narrower summary slot and never overlaps prior content', () => {
    const page = newPage('Briefing');
    const small = box(672, 360, 560, 236);
    const ctx = { ...context(), t: createReportTranslator('en') };
    expect(placeHeatmap(page, gallery, small, ctx)).toBe(true);
    checkPages([page]);
    expect(cell(page, '12/18', '支付超时').label.text).toBe('1540');
    expect(page.items.some(i => i.kind === 'text' && i.text.includes('\n'))).toBe(false);
    const before = structuredClone(page);
    expect(placeHeatmap(page, gallery, small, ctx)).toBe(false);
    expect(page).toEqual(before);
  });

  it('distinguishes absent cells, explicit gaps and zero, and respects numeric Y buckets and percentage scales', () => {
    for (const [unit, value] of [['ratio', 0.0123], ['%', 1.23]] as const) {
      const page = newPage('Briefing');
      const data: ChartBlockData = { kind: 'heatmap', unit, points: [
        { x: 'A', y: '10ms', value: 0 }, { x: 'B', y: '1s', value }, { x: 'B', y: '10ms' },
      ] };
      expect(placeHeatmap(page, data, area, context())).toBe(true);
      checkPages([page]);
      const zero = cell(page, 'A', '10ms'), high = cell(page, 'B', '1s');
      expect(zero.label.text).toBe('0.00');
      expect(zero.fill).toBeDefined();
      expect(high.label.text).toBe('1.23');
      expect(high.label.pos.y).toBeLessThan(zero.label.pos.y);
      expect(page.items.some(i => i.kind === 'text' && i.text === '%')).toBe(true);
      for (const gap of [cell(page, 'A', '1s'), cell(page, 'B', '10ms')]) {
        expect(gap.label.text).toBe('缺失');
        expect(gap.fill).toBeUndefined();
      }
    }
  });

  it('keeps the frozen time zone, sorts times and avoids inventing a range for a constant measure', () => {
    const page = newPage('Briefing');
    const data: ChartBlockData = { kind: 'heatmap', unit: 'ms', time_x: true, points: [
      { x: Date.UTC(2026, 11, 14, 1), y: 'api', value: 0.0037 },
      { x: Date.UTC(2026, 11, 14, 0), y: 'api', value: 0.0037 },
    ] };
    expect(placeHeatmap(page, data, area, context())).toBe(true);
    checkPages([page]);
    const labels = page.items.filter(i => i.kind === 'text').map(i => i.text);
    expect(labels).toEqual(['ms', '2026-12-14 08:00', '2026-12-14 09:00', 'api', '0.0037', '0.0037']);
    expect(page.items.filter(i => i.kind === 'rule')).toHaveLength(2);
  });

  it('leaves an existing page unchanged for ambiguous, unsafe or oversized inputs', () => {
    const page = newPage('Briefing', 'Original note');
    text(page, 'Title', box(48, 72, 1184, 80), 24);
    const before = structuredClone(page);
    const p = gallery.points![0];
    for (const changes of [
      { kind: 'scatter' }, { points: [] }, { points: [p, p] }, { points: [{ ...p, value: undefined }] },
      { points: [{ ...p, value: Infinity }] }, { points: [{ ...p, series: 'second axis' }] },
      { points: [{ ...p, y: 'row\nlabel' }] }, { points: [{ ...p, x: 'column'.repeat(100) }] },
      { points: [{ ...p, x: 1 }, { ...p, x: '1', y: 'other' }] }, { time_x: true },
      { unit: 'ratio', points: [{ ...p, value: 0.0000001 }] }, { threshold: { value: 5, state: 'ok' } },
      { annotations: [{ at: 4 }] }, { palette: 'signals' }, { coverage: { partial: 1, total: 3, observed: [1, 2] } },
    ] as Partial<ChartBlockData>[]) {
      expect(placeHeatmap(page, { ...gallery, ...changes }, area, context())).toBe(false);
      expect(page).toEqual(before);
    }
    for (const small of [box(48, 224, 340, 300), box(48, 224, 1184, 100), box(48, 224, NaN, 300), box(-1, 224, 1184, 300)]) {
      expect(placeHeatmap(page, gallery, small, context())).toBe(false);
      expect(page).toEqual(before);
    }
  });
});
