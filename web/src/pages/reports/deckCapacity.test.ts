import { expect, it } from 'vitest';
import { placeCapacity } from './deckCapacity';
import { deriveFigureNotes } from './deckNotes';
import { pageFurniture, type Context } from './deckFrames';
import { deckStyles, selectTemplate, type DeckStyle } from './deckTemplates';
import { box, checkPages, newPage, text, type Page } from './pptxLayout';
import { buildReportDoc, createReportTranslator } from './reportDoc';
import type { ChartBlockData } from './types';
import { BAD, WARN } from './wordStyles';

const doc = buildReportDoc({ header: { title: 'Pool usage' }, sources: [], blocks: [] }, 'general-analysis', 'en', 'UTC');
const full = box(48, 224, 1184, 372);
const narrow = box(672, 360, 536, 216);
const value = (n: number, unit = '%') => ({ ref: 'E1', pick: 'value', state: 'ok', value: n, unit });
const usage: ChartBlockData = { kind: 'gauge', palette: 'capacity', unit: '%', field: value(73.42), threshold: value(85) };
const ctx = (style: DeckStyle = 'atlas', lang = 'en'): Context =>
  ({ doc, zone: 'UTC', t: createReportTranslator(lang), template: selectTemplate(undefined, style) });

it('keeps ambiguous gauge scales and incompatible thresholds out of captions and speaker notes', () => {
  const report = buildReportDoc({ header: { title: 'Capacity' }, sources: [], blocks: [
    { key: 'pool', type: 'chart', width: 'full', state: 'ok', data: { ...usage, field: value(.95, 'ratio') } },
    { key: 'connections', type: 'chart', width: 'full', state: 'ok', data: { ...usage, threshold: value(731, 'ms') } },
    { key: 'disk', type: 'chart', width: 'full', state: 'ok', data: usage },
  ] }, 'general-analysis', 'en', 'UTC');
  const [ambiguous, mixed, normal] = report.sections.flatMap(s => s.figures);
  const notes = (figure: typeof normal) => deriveFigureNotes(figure, [], figure.caption, ctx().t);
  expect(ambiguous.caption).toContain('0.95 ratio');
  expect(notes(ambiguous)).toEqual([]);
  expect(notes(mixed)).toEqual([]);
  expect(notes(normal)).toEqual(['Threshold 85.00%']);
});

function labels(page: Page) {
  return page.items.flatMap(item => item.kind === 'text' ? [item.text] : []);
}

it.each(deckStyles)('uses one percentage axis for the reading, fill and supplied threshold in %s', style => {
  const before = structuredClone(usage);
  for (const [area, lang] of [[full, 'en'], [narrow, 'zh-CN'], [box(48, 224, 360, 164), 'zh-TW']] as const) {
    const page = newPage('Briefing');
    const context = ctx(style, lang);
    expect(placeCapacity(page, usage, area, context)).toBe(true);
    checkPages([page]);
    expect(page.items.every(item => ['text', 'rule', 'event'].includes(item.kind))).toBe(true);
    for (const { pos } of page.items) {
      expect(pos.x).toBeGreaterThanOrEqual(area.x);
      expect(pos.y).toBeGreaterThanOrEqual(area.y);
      expect(pos.x + pos.w).toBeLessThanOrEqual(area.x + area.w + .01);
      expect(pos.y + pos.h).toBeLessThanOrEqual(area.y + area.h + .01);
    }
    expect(labels(page)).toEqual(expect.arrayContaining(['73.42%', '0%', '25%', '50%', '75%', '100%',
      context.t.tr('chart.table.current'), context.t.tr('chart.threshold', { value: '85.00%' })]));
    pageFurniture(context, [page]);
    checkPages([page]);
    const [track, bar] = page.items.filter(item => item.kind === 'rule' && item.pos.h >= 20 && item.pos.w > 10);
    const mark = page.items.find(item => item.kind === 'event')!.pos;
    const peer = newPage('Briefing');
    expect(placeCapacity(peer, { kind: 'progress', field: value(75) }, area, context)).toBe(true);
    expect(peer.items.find(item => item.kind === 'rule')!.pos).toEqual(track.pos);
    expect(peer.items[0].pos.y).toBe(page.items.find(item => item.kind === 'text' && item.text === '73.42%')!.pos.y);
    expect(bar.pos.x).toBe(track.pos.x);
    expect(bar.pos.w / track.pos.w).toBeCloseTo(.7342, 9);
    expect((mark.x + mark.w / 2 - track.pos.x) / track.pos.w).toBeCloseTo(.85, 9);
    expect(bar).toMatchObject({ color: context.template.sheets.Briefing.accent });
  }
  expect(usage).toEqual(before);
});

it('keeps precise ratios, empty and full tracks without inferred thresholds or risk colours', () => {
  for (const [n, reading] of [[0, '0.00%'], [.612345, '61.2345%'], [1, '100.00%']] as const) {
    const page = newPage('Briefing');
    expect(placeCapacity(page, { kind: 'progress', field: value(n, 'ratio') }, narrow, ctx())).toBe(true);
    expect(labels(page)).toEqual([reading, 'Current', '0%', '25%', '50%', '75%', '100%']);
    expect(page.items.some(item => item.kind === 'event')).toBe(false);
    const bars = page.items.filter(item => item.kind === 'rule' && item.pos.h > 15);
    expect(bars).toHaveLength(n === 0 ? 1 : 2);
    if (n) expect(bars[1].pos.w / bars[0].pos.w).toBeCloseTo(n, 9);
  }
});

it('places only supplied, same-unit thresholds and keeps their explicit colours in the dark template', () => {
  const page = newPage('Briefing');
  const context = ctx('pulse');
  const chart: ChartBlockData = { kind: 'progress', unit: 'pct', field: value(93.7, 'percent'),
    thresholds: [{ value: 90, unit: '%', tone: 'bad' }, { value: 80, unit: 'pct', tone: 'warn' }] };
  expect(placeCapacity(page, chart, narrow, context)).toBe(true);
  pageFurniture(context, [page]);
  checkPages([page]);
  const markers = page.items.filter(item => item.kind === 'event');
  expect(markers.map(m => m.color)).toEqual([WARN, BAD].map(context.template.interior.semanticInk));
  expect(labels(page)).toEqual(expect.arrayContaining(['Threshold 80.00%', '90.00%', '93.70%']));
});

it('declines ambiguous units, missing data, clipping and occupied frames without modifying the slide', () => {
  const page = newPage('Briefing', 'Existing note');
  text(page, 'Caption', box(48, 176, 1184, 44), 18);
  const before = structuredClone(page);
  for (const change of [
    { kind: 'line' }, { field: undefined }, { field: { ...value(2), state: 'missing' } },
    { field: value(-1) }, { field: value(101) }, { field: value(NaN) }, { field: value(.8, 'ratio') },
    { field: value(40, 'ms'), unit: 'ms' }, { field: value(65, ''), unit: '' },
    { threshold: value(0.85, 'ratio') }, { threshold: value(102) }, { threshold: { ...value(85), state: 'missing' } },
    { thresholds: [{ value: 85.001, unit: '%' }] }, { annotations: [{ at: 1 }] },
    { coverage: { partial: 1, observed: [1, 3], total: 5 } },
  ] as Partial<ChartBlockData>[]) {
    expect(placeCapacity(page, { ...usage, ...change }, full, ctx())).toBe(false);
  }
  for (const area of [box(48, 176, 1184, 240), box(48, 224, 190, 100), box(80, 224, 1250, 340)]) {
    expect(placeCapacity(page, usage, area, ctx())).toBe(false);
  }
  expect(page).toEqual(before);
});
