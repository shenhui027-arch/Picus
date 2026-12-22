import { strFromU8, unzipSync } from 'fflate';
import { describe, expect, it, vi } from 'vitest';
import { analyticalPage } from './deckAnalytical';
import { pageFurniture, type Context } from './deckFrames';
import { deckStyles, selectTemplate, type DeckStyle } from './deckTemplates';
import { blockSheet } from './pptxContent';
import { checkPages, type Page } from './pptxLayout';
import * as planner from './pptxPlan';
import { buildReportDoc, createReportTranslator, type ReportTable } from './reportDoc';
import { buildPptx } from './reportPptx';
import type { ComparisonItem, ResolvedBlock } from './types';
import { BAD, OK, WARN } from './wordStyles';

const zone = 'UTC';
const snapshot = { header: { title: 'Checkout', generated_at: '2026-12-20T02:00:00Z' }, blocks: [], sources: [] };
const doc = buildReportDoc(snapshot, 'before-after', 'en', zone);

function endpoint(value: number, unit: string) {
  return { state: 'ok', ref: 'E1', pick: 'metric_peak', value, unit };
}

function pair(label: string, from: number, to: number, unit = 'ms'): ComparisonItem {
  return {
    label, state: 'ok', direction: 'neutral', before: endpoint(from, unit), after: endpoint(to, unit),
    delta: to - from, tone: 'info',
  };
}

function render(type: ResolvedBlock['type'], data: unknown, style: DeckStyle = 'atlas', source = 'Table 1 · E1') {
  const language = { atlas: 'en', signal: 'zh-CN', review: 'zh-TW', pulse: 'en', folio: 'zh-CN' }[style];
  const ctx: Context = { doc, zone, t: createReportTranslator(language), template: selectTemplate(undefined, style) };
  const table: ReportTable = { number: 1, caption: 'Checkout', block: { key: 'block', type, state: 'ok', width: 'full', data } };
  const sheet = blockSheet(table, ctx.t, zone)!;
  const page = analyticalPage(ctx, table, sheet, table.caption, 'Gateway', source);
  if (page) {
    pageFurniture(ctx, [page]);
    checkPages([page]);
    const labels = texts(page);
    for (const cell of sheet.rows.flat()) expect(labels).toContain(cell.text);
    expect(page.items.find(item => item.kind === 'text' && item.role === 'source')).toMatchObject({
      text: source, pos: { x: 48, y: 588, w: 1184, h: 52 },
    });
    expect(page.notes).toContain(source);
    expect(page.items.every(item => item.kind === 'text' || item.kind === 'event' || item.kind === 'rule')).toBe(true);
  }
  return { page, ctx };
}

function texts(p: Page) {
  return p.items.flatMap(item => item.kind === 'text' ? [item.text] : []);
}

function dots(p: Page) {
  return p.items.filter(item => item.kind === 'event').filter(item => item.pos.y > 240);
}

function scorecard(...scores: (number | null)[]) {
  return {
    score: 94.5,
    dimensions: scores.map((score, i) => ({ key: ['hosts', 'services', 'security', 'kube', 'DNS', 'API'][i], score })),
    coverage: { passed: 19, judged: 20, unknown: 2, devices: 8, covered_devices: 7 },
  };
}

describe('editable analytical pages', () => {
  it.each(deckStyles)('shares a scale, including ties and missing fields, in %s', style => {
    const gap = pair('Storage', 9_876, 36);
    gap.before.state = 'missing';
    gap.state = 'missing';
    const items = [pair('Gateway', 100, 100), pair('Cache', 60, 100), pair('API', 20, 40),
      pair('Queue', 20, 80), gap, pair('Worker', 5, 0)];
    const { page } = render('comparison', { items }, style);
    expect(page?.layout).toBe('comparison');
    const marks = dots(page!);
    expect(marks).toHaveLength(5);
    expect(marks[0].pos.x).toBeCloseTo(marks[1].pos.x);
    expect(marks[2].pos.x - marks[4].pos.x).toBeCloseTo((marks[3].pos.x - marks[4].pos.x) / 2);
    expect(texts(page!)).not.toContain('9.88 s');
  });

  it.each(deckStyles)('compares unlike units only by reported relative changes and preserves their tones in %s', style => {
    const items = [
      { ...pair('Error rate', 0.0245, 0.0035, 'ratio'), change: -0.857, tone: 'ok' },
      { ...pair('P99 latency', 352, 152), change: -0.568, tone: 'bad' },
      { ...pair('Request rate', 2140, 2290, 'rps'), change: 0.07, tone: 'ok' },
    ];
    const { page, ctx } = render('comparison', { items }, style);
    const marks = dots(page!);
    expect(marks).toHaveLength(3);
    expect(marks.map(m => m.color)).toEqual([OK, BAD, OK].map(ctx.template.interior.semanticInk));
    const [a, b, c] = marks.map(m => m.pos.x);
    expect((b - a) / (c - a)).toBeCloseTo((0.857 - 0.568) / (0.857 + 0.07));
  });

  it.each(deckStyles)('keeps score, coverage, missing, zero and proportional bars separate in %s', style => {
    const { page, ctx } = render('scorecard', scorecard(100, 75, 25, null, 0, 50), style);
    expect(page?.layout).toBe('metrics');
    expect(texts(page!)).toContain(ctx.t.tr('scorecard.deviceCoverage', { covered: 7, total: 8 }));
    const bars = page!.items.filter(item => item.kind === 'rule').filter(item => item.pos.h === 14);
    const tracks = bars.filter(r => r.color === ctx.template.interior.line);
    expect(tracks).toHaveLength(5);
    const fills = bars.filter(r => r.color !== ctx.template.interior.line);
    expect(fills.map(b => b.pos.w / tracks[0].pos.w)).toEqual([1, 0.75, 0.25, 0.5]);
    expect(fills.map(b => b.color)).toEqual([OK, WARN, BAD, BAD].map(ctx.template.interior.semanticInk));
    const missing = render('scorecard', { ...scorecard(null, 42), score: null }, style).page!;
    expect(texts(missing)).toContain(ctx.t.tr('scorecard.insufficient'));
  });

  it('keeps half ticks exact and writes editable shapes and original precision into the PPTX', async () => {
    const { page, ctx } = render('comparison', { items: [pair('Web', 1, 3), pair('Cache', 4, 5)] });
    expect(texts(page!)).toContain('2.5 ms');
    const score = render('scorecard', { ...scorecard(100 / 3, 70), score: 73.123 }).page!;
    const stub = vi.spyOn(planner, 'planPptx').mockReturnValueOnce({ ...ctx, pages: [page!, score] });
    try {
      const result = await buildPptx(null, {
        snapshot, timezone: zone, language: 'en', status: 'done', id: 4, version: 1, exported_at: snapshot.header.generated_at,
      }, zone);
      const files = unzipSync(new Uint8Array(await result.blob.arrayBuffer()));
      const xml = strFromU8(files['ppt/slides/slide1.xml']);
      expect(xml).toContain('prst="ellipse"');
      expect(xml).toContain('prst="rect"');
      expect(xml).toContain('<a:t>Cache</a:t>');
      expect(xml).not.toContain('<p:pic>');
      const notes = strFromU8(files['ppt/notesSlides/notesSlide2.xml']);
      expect(notes).toContain('73.123 / 100');
      expect(notes).toContain((100 / 3) + '%');
    } finally {
      stub.mockRestore();
    }
  });

  it('declines ambiguous scales, unusable relative baselines, out-of-range scores and overfull content', () => {
    const item = pair('Latency', 200, 100);
    const rate = pair('Rate', 10, 12, 'rps');
    for (const items of [
      [item], Array(7).fill(item), [item, rate],
      [{ ...item, change: -0.5 }, { ...pair('Rate', 0, 12, 'rps'), change: 1 }],
      [{ ...item, change: -0.5 }, { ...rate, change: -0.4 }], [item, { ...item, delta: 99 }],
      [item, { ...item, after: endpoint(200, 's') }], [item, pair('Unknown', Infinity, 1)],
      [item, { ...item, label: 'checkout-service-'.repeat(25) }],
    ]) expect(render('comparison', { items }).page).toBeUndefined();
    expect(render('scorecard', scorecard(101, 5)).page).toBeUndefined();
    expect(render('scorecard', scorecard(100, 20), 'atlas', 'E1 '.repeat(400)).page).toBeUndefined();
  });
});
