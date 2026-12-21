import { describe, expect, it } from 'vitest';
import { planFlow } from './deckFlow';
import type { Context } from './deckFrames';
import { selectTemplate, slots } from './deckTemplates';
import { box, checkPages, newPage } from './pptxLayout';
import { createReportTranslator } from './reportDocLocalization';
import type { ChartBlockData } from './types';

function context(style: 'atlas' | 'signal' = 'atlas'): Context {
  return { template: selectTemplate(undefined, style), zone: 'Asia/Shanghai',
    t: createReportTranslator('zh-CN'), doc: {} as Context['doc'] };
}

const data: ChartBlockData = {
  kind: 'sankey', unit: 'count', nodes: ['移动端', '网页端', '下单', '查询', '退款'],
  links: [
    { from: '移动端', to: '查询', value: 1600 }, { from: '网页端', to: '退款', value: 900 },
    { from: '网页端', to: '查询', value: 2300 }, { from: '移动端', to: '下单', value: 4200 },
  ],
};

describe('editable two-column flow', () => {
  it.each([['atlas', slots.chart.full], ['signal', slots.overview.row.chart]] as const)(
    'aligns splits and merges to both bars with one scale on %s', (style, slot) => {
      const ctx = context(style);
      const area = box(slot.x, slot.y + 48, slot.w, slot.h - 92);
      const before = structuredClone(data);
      const { items, bands } = planFlow(data, area, ctx)!;
      expect(data).toEqual(before);
      checkPages([{ ...newPage('Briefing'), items }]);
      const bars = items.filter(i => i.kind === 'rule'), labels = items.filter(i => i.kind === 'text');
      expect(labels.map(i => i.text)).toEqual([
        '移动端', '次数 5800', '网页端', '次数 3200', '下单', '次数 4200', '查询', '次数 3900', '退款', '次数 900',
      ]);
      expect(bars).toHaveLength(5);
      expect(bands).toHaveLength(4);
      for (const { pos } of [...items, ...bands]) {
        expect(pos.x).toBeGreaterThanOrEqual(area.x);
        expect(pos.y).toBeGreaterThanOrEqual(area.y);
        expect(pos.x + pos.w).toBeLessThanOrEqual(area.x + area.w + .001);
        expect(pos.y + pos.h).toBeLessThanOrEqual(area.y + area.h + .001);
      }
      const scale = bars[0].pos.h / 5800;
      const cursor = bars.map(bar => bar.pos.y);
      [[0, 2, 4200], [0, 3, 1600], [1, 3, 2300], [1, 4, 900]].forEach(([a, b, weight], i) => {
        const { pos, left, right, thickness, color } = bands[i];
        expect(color).toBe(ctx.template.interior.series[a]);
        expect(color).toMatch(/^[0-9A-F]{6}$/);
        expect(thickness).toBeCloseTo(scale * weight);
        expect(pos.x).toBe(bars[a].pos.x + bars[a].pos.w);
        expect(pos.x + pos.w).toBe(bars[b].pos.x);
        expect(Math.min(left, right)).toBe(0);
        expect(Math.max(left, right) + thickness).toBeCloseTo(pos.h);
        expect(pos.y + left).toBeCloseTo(cursor[a]);
        expect(pos.y + right).toBeCloseTo(cursor[b]);
        cursor[a] += thickness;
        cursor[b] += thickness;
      });
      bars.forEach(({ pos }, i) => {
        expect(cursor[i]).toBeCloseTo(pos.y + pos.h);
        const start = labels[2 * i].pos, end = labels[2 * i + 1].pos;
        expect(start.y + start.h).toBeCloseTo(end.y);
        expect((start.y + end.y + end.h) / 2).toBeCloseTo(pos.y + pos.h / 2);
      });
    });

  it('combines parallel observations exactly and assigns a distinct colour to each branch of a single source', () => {
    const links = [
      { from: 'API', to: 'read', value: .1 }, { from: 'API', to: 'write', value: .125 },
      { from: 'API', to: 'read', value: .2 },
    ];
    const { items, bands } = planFlow({ kind: 'sankey', unit: 'req/s', links }, slots.body, context())!;
    expect(items.filter(i => i.kind === 'text').map(i => i.text)).toEqual([
      'API', '0.425 req/s', 'read', '0.3 req/s', 'write', '0.125 req/s',
    ]);
    expect(bands).toHaveLength(2);
    expect(bands[0].color).not.toBe(bands[1].color);
    expect(bands[0].thickness / bands[1].thickness).toBeCloseTo(.3 / .125);
  });

  it('avoids an unnecessary crossing only when the target order is unspecified', () => {
    const links = data.links!.filter(link => link.to !== '退款');
    const targets = (nodes?: string[]) => planFlow({ ...data, nodes, links }, slots.body, context())!.items
      .filter(i => i.kind === 'text').filter(i => i.bold).slice(2).map(i => i.text);
    expect(targets()).toEqual(['下单', '查询']);
    expect(targets(['移动端', '网页端', '查询', '下单'])).toEqual(['查询', '下单']);
  });

  it('defers ambiguous levels, missing readings, unsafe units and unreadable geometry', () => {
    const edge = { from: 'a', to: 'b', value: 3 };
    const simple: ChartBlockData = { kind: 'sankey', unit: 'count', links: [edge] };
    for (const patch of [
      { kind: 'bar' }, { unit: undefined }, { unit: 'unknown' }, { unit: 'ratio' }, { links: [] },
      { links: [edge, { from: 'b', to: 'c', value: 3 }] }, { links: [edge, { from: 'b', to: 'a', value: 3 }] },
      { nodes: ['a', 'a', 'b'] }, { nodes: ['a', 'c'] }, { nodes: ['a', 'b', 'orphan'] },
      ...[NaN, Infinity, 0, -1, undefined, Number.MAX_SAFE_INTEGER + 1].map(value => ({ links: [{ ...edge, value }] })),
      { links: [{ ...edge, unit: 'bytes' }] }, { links: [{ ...edge, from: 'a\nb' }] },
      { links: [edge, { ...edge, to: 'c', value: .0001 }] }, { links: [{ ...edge, to: 'long'.repeat(80) }] },
      { coverage: { partial: 1, total: 2, observed: [1, 2] } }, { points: [{ x: 1, y: 4 }] },
    ] as Partial<ChartBlockData>[]) {
      expect(planFlow({ ...simple, ...patch }, slots.body, context())).toBeUndefined();
    }
    for (const area of [box(48, 220, 280, 330), box(48, 220, 900, 100), box(48, 220, NaN, 400), box(0, -2, 960, 300)]) {
      expect(planFlow(data, area, context())).toBeUndefined();
    }
  });
});
