import { expect, it } from 'vitest';
import type { Context } from './deckFrames';
import { brand, selectTemplate } from './deckTemplates';
import { placeTopology } from './deckTopology';
import { topologyStatus } from './blocks/dashLayout';
import { box, checkPages, newPage, text } from './pptxLayout';
import { buildReportDoc, createReportTranslator } from './reportDoc';
import type { TopologyBlockData } from './types';
import { toneHex } from './wordStyles';

const area = box(48, 224, 1184, 372);
const doc = buildReportDoc({ header: { title: 'Dependencies' }, sources: [], blocks: [] }, 'general-analysis', 'en', 'UTC');
const ctx: Context = { doc, zone: 'UTC', template: selectTemplate(), t: createReportTranslator('en') };
const diamond: TopologyBlockData = {
  center: 'api',
  nodes: [
    { id: '1', name: 'api', status: 'ok' },
    { id: '2', name: 'checkout-eu', status: 'degraded' },
    { id: '3', name: 'checkout-us', status: 'traffic_unknown' },
    { id: '4', name: 'mysql@node-2:3306', status: 'offline' },
  ],
  edges: [
    { from: '1', to: '2', relation: 'calls', state: 'ok' },
    { from: '1', to: '3', relation: 'calls', state: 'unknown' },
    { from: '2', to: '4', relation: 'writes', state: 'warn' },
    { from: '3', to: '4', relation: 'reads', state: 'bad' },
  ],
};

it('draws a complete editable split and merge, keeping full names, directions, focus and state labels', () => {
  const page = newPage('Briefing');
  text(page, 'Existing caption', box(48, 176, 1184, 44), 18);
  expect(placeTopology(page, diamond, area, ctx)).toBe(true);
  checkPages([page]);
  const labels = page.items.flatMap(item => item.kind === 'text' ? [item] : []);
  const strings = labels.map(label => label.text);
  for (const node of diamond.nodes!) expect(strings).toContain(node.name);
  expect(strings.filter(s => s === 'calls')).toHaveLength(2);
  expect(strings).toContain('reads');
  expect(strings).toContain('writes');
  expect(strings.filter(s => s === '→')).toHaveLength(4);
  expect(strings).toContain(ctx.t.tr('deck.topologyLegendCenter'));
  expect(labels.find(l => l.text === 'api')?.color).toBe(brand.cobalt);
  expect(strings).toEqual(expect.arrayContaining(['Unknown', 'Normal', 'Warn', 'Abnormal']));
  expect(page.items.filter(item => item.kind === 'event').map(i => i.color))
    .toEqual(expect.arrayContaining([brand.muted, toneHex('ok'), toneHex('warn'), toneHex('bad')]));
  for (const item of page.items.slice(1)) {
    expect(['rule', 'text', 'event']).toContain(item.kind);
    expect(item.pos.x).toBeGreaterThanOrEqual(area.x);
    expect(item.pos.y).toBeGreaterThanOrEqual(area.y);
    expect(item.pos.x + item.pos.w).toBeLessThanOrEqual(area.x + area.w);
    expect(item.pos.y + item.pos.h).toBeLessThanOrEqual(area.y + area.h);
  }
});

it('keeps opaque, absent and idle statuses out of the healthy legend and resolves a focus ID before a name', () => {
  for (const raw of [undefined, '', 'idle', 'traffic_unknown', 'unrecognized']) expect(topologyStatus(raw)).toBe('unknown');
  const page = newPage('Briefing');
  expect(placeTopology(page, {
    center: '2', nodes: [{ id: 1, name: '2' }, { id: 2, name: '订单服务' }],
    edges: [{ from: '1', to: '2' }],
  }, box(48, 224, 576, 270), ctx)).toBe(true);
  const labels = page.items.flatMap(item => item.kind === 'text' ? [item] : []);
  expect(labels.find(l => l.text === '订单服务')?.color).toBe(brand.cobalt);
  expect(labels.find(l => l.text === '2')?.color).toBe(brand.ink);
  expect(labels.map(l => l.text)).not.toContain('Normal');
  expect(page.items.filter(item => item.kind === 'event').every(item => item.color === brand.muted)).toBe(true);
});

it('rejects unsuitable layers, crossings, missing endpoints, long labels and occupied space without changing the page', () => {
  const nodes = ['a', 'b', 'c', 'd', 'e'].map(id => ({ id, name: id }));
  const graph = (...pairs: string[]): TopologyBlockData => ({
    nodes, center: 'a', edges: pairs.map(([from, to]) => ({ from, to })),
  });
  const page = newPage('Briefing', 'Existing note');
  text(page, 'Caption', box(48, 176, 1184, 44), 18);
  const before = structuredClone(page);
  for (const data of [
    graph('ab', 'ac', 'be', 'cd'), graph('ab', 'ac', 'bc'), graph('ab', 'bc', 'cd', 'ad'),
    graph('ab', 'ba'), graph('ab', 'ab'), graph('ab', 'ax'), {},
    { ...diamond, nodes: diamond.nodes!.map(n => ({ ...n, name: n.name.repeat(50) })), center: '1' },
    { ...diamond, edges: diamond.edges!.map(e => ({ ...e, relation: 'very-long-relation'.repeat(10) })) },
  ]) {
    expect(placeTopology(page, data, area, ctx)).toBe(false);
    expect(page).toEqual(before);
  }
  for (const slot of [box(48, 224, 180, 100), box(48, 80, 1184, 300)]) {
    expect(placeTopology(page, diamond, slot, ctx)).toBe(false);
    expect(page).toEqual(before);
  }
});
