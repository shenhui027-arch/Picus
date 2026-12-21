import { describe, expect, it } from 'vitest';
import { deriveFigureNotes } from './deckNotes';
import { selectTemplate, slots } from './deckTemplates';
import { checkPages } from './pptxLayout';
import { planPptx } from './pptxPlan';
import { buildReportDoc, createReportTranslator } from './reportDoc';
import { categoryExtremes } from './reportDocSections';
import type { ChartBlockData } from './types';

function report(data: ChartBlockData, language: string, takeaway?: string) {
  return buildReportDoc({ header: { title: 'Volume' }, sources: [], blocks: [
    { type: 'chart', state: 'ok', key: 'requests', width: 'full', title: 'Requests', takeaway, data },
  ] }, 'general-analysis', language, 'UTC');
}

describe('bar chart readings', () => {
  it.each(['atlas', 'signal'] as const)('keeps both owners of the same minimum and uses neutral values on %s', style => {
    const categories = ['移动端', '网页端', '小程序', '合作方'].flatMap((label, i) => [
      { label, series: '上周', value: [540, 400, 230, 130][i] },
      { label, series: '本周', value: [620, 380, 270, 130][i] },
    ]);
    const doc = report({ kind: 'bar', unit: '万次', categories }, 'zh-CN', '移动端增加 80 万次，网页端减少 20 万次');
    const pages = planPptx(doc, 'zh-CN', 'UTC', style).pages;
    checkPages(pages);
    const slide = pages.find(p => p.items.some(i => i.kind === 'figure' && i.chart?.kind === 'bar'))!;
    const items = slide.items.filter(i => i.kind === 'text').filter(i => i.pos.y >= slots.chart.notes.y);
    expect(items.map(i => i.text)).toEqual(expect.arrayContaining(['移动端 · 本周', '620 万次', '合作方 · 上周和本周', '130 万次']));
    expect(slide.notes.some(n => n.includes('合作方 · 上周和本周') && n.includes('130 万次'))).toBe(true);
    for (const value of ['620 万次', '130 万次']) {
      expect(items.find(i => i.text === value)?.color).toBe(selectTemplate(undefined, style).sheets.Briefing.ink);
    }
  });

  it.each([
    ['zh-CN', '甲和乙', '5 组并列'], ['zh-TW', '甲和乙', '5 組並列'], ['en', '甲 and 乙', '5 tied groups'],
  ])('uses the same tied totals in captions and notes, with a bounded summary in %s', (lang, owners, compact) => {
    const group = (label: string, a: number, b: number) => [
      { label, series: 'ok', value: a }, { label, series: 'retry', value: b },
    ];
    const groups = [...group('甲', 4, 2), ...group('乙', 5, 1)];
    const figure = (categories: ChartBlockData['categories']) =>
      report({ kind: 'stacked_bar', categories, unit: 'count' }, lang).sections.flatMap(s => s.figures)[0];
    const short = figure([...groups, ...group('丙', 0, 0)]);
    const t = createReportTranslator(lang);
    expect(short.caption).toContain(owners);
    expect(short.caption).toContain('6');
    expect(deriveFigureNotes(short, [], '', t)[0]).toContain(owners);
    const many = figure([...groups, ...['丙', '丁', '戊'].flatMap(label => group(label, 3, 3)), ...group('己', 0, 0)]);
    expect(many.caption).toContain(compact);
    expect(deriveFigureNotes(many, [], '', t)[0]).toContain(compact);
    const partial = figure(groups.slice(0, 3));
    expect(partial.caption).toBe('Requests');
    expect(deriveFigureNotes(partial, [], '', t)).toEqual([]);
  });

  it('never merges distinct observations merely because they round to the same displayed number', () => {
    const categories = [{ label: 'A', value: 120.01 }, { label: 'B', value: 120.02 }];
    const data = { kind: 'bar' as const, categories, unit: 'req/s' };
    expect(categoryExtremes(data)?.high).toMatchObject({ label: 'B', value: 120.02, ties: 1 });
    const doc = report(data, 'en');
    const pages = planPptx(doc, 'en', 'UTC').pages;
    expect(pages.flatMap(p => p.items).some(i => i.kind === 'text' && i.text === 'Minimum')).toBe(false);
  });

  it('fits many tied observations in the strip without picking one representative or losing a chart value', () => {
    const categories = ['Mobile', 'Desktop', 'Partner'].flatMap((label, i) => [
      { label, series: 'Previous', value: 0 }, { label, series: 'Current', value: i === 0 ? 9 : 0 },
    ]);
    const pages = planPptx(report({ kind: 'bar', categories }, 'en'), 'en', 'UTC').pages;
    checkPages(pages);
    const slide = pages.find(p => p.items.some(i => i.kind === 'figure' && i.chart?.kind === 'bar'))!;
    const figure = slide.items.find(i => i.kind === 'figure')!;
    expect(figure.chart?.data.map(d => d.values)).toEqual([[0, 0, 0], [9, 0, 0]]);
    expect(slide.items.some(i => i.kind === 'text' && i.text === '5 tied readings')).toBe(true);
    expect(slide.items.some(i => i.kind === 'text' && i.text.includes('…'))).toBe(false);
  });

  it('compares decimal stack totals exactly and never presents an all-equal plot as a unique lead', () => {
    const categories = [
      { label: 'Alpha', series: 'a', value: .1 }, { label: 'Alpha', series: 'b', value: .2 },
      { label: 'Beta', series: 'a', value: .3 }, { label: 'Beta', series: 'b', value: 0 },
    ];
    const data = { kind: 'stacked_bar' as const, categories, unit: 'req/s' };
    const fig = report(data, 'en').sections.flatMap(s => s.figures)[0];
    expect(fig.caption).toContain('Alpha and Beta');
    expect(fig.caption).toContain('2 tied groups');
    expect(fig.caption).toContain('0.3 req/s');
    categories[2].value = .300001;
    expect(categoryExtremes(data)?.high).toMatchObject({ label: 'Beta', value: .300001, ties: 1 });
  });
});
