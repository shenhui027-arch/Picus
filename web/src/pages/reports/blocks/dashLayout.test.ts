import { expect, it } from 'vitest';
import type { BlockType, BlockWidth, ResolvedBlock } from '../types';
import { dashTier, estimateBodyHeight, packDashboardBlocks, topologyLinkPath, topologyShape } from './dashLayout';

function block(type: BlockType, key: string, width: BlockWidth, data: unknown = {}, fold = false): ResolvedBlock {
  return { type, key, width, data, fold, state: 'ok' };
}

const layout = (blocks: ResolvedBlock[], empty: string[] = []) =>
  packDashboardBlocks(blocks, new Set(empty)).map(p => `${p.block.key}:${p.span}`);

const events = (count: number) =>
  Array.from({ length: count }, (_, i) => ({ at: 1_700_000_000_000 + i * 60_000, kind: 'alert', label: `event ${i}` }));
const chain = (count: number) => ({
  center: 'n0',
  nodes: Array.from({ length: count }, (_, i) => ({ id: `n${i}`, name: `svc-${i}` })),
  edges: Array.from({ length: count - 1 }, (_, i) => ({ from: `n${i + 1}`, to: `n${i}` })),
});
const fanIn = (callers: number) => ({
  center: 'c',
  nodes: [{ id: 'c', name: 'center' }, ...Array.from({ length: callers }, (_, i) => ({ id: `u${i}`, name: `caller-${i}` }))],
  edges: Array.from({ length: callers }, (_, i) => ({ from: `u${i}`, to: 'c' })),
});
const candidates = (count: number) => ({
  verdict: 'ranked',
  items: Array.from({ length: count }, (_, i) => ({ id: `c${i}`, object: `svc-${i}`, ranks: {} })),
});
const chart = (key: string, width: BlockWidth) => block('chart', key, width, { kind: 'line', series: [] });

it('lays one chart across the row, two side by side, three as one large and two small', () => {
  expect(layout([chart('a', 'one-third')])).toEqual(['a:12']);
  expect(layout([chart('a', 'one-third'), chart('b', 'one-third')])).toEqual(['a:6', 'b:6']);
  expect(layout([chart('a', 'one-third'), chart('b', 'one-third'), chart('c', 'one-third')])).toEqual([
    'a:12',
    'b:6',
    'c:6',
  ]);
  expect(layout([chart('a', 'half'), chart('b', 'half'), chart('c', 'half'), chart('d', 'half')])).toEqual([
    'a:6',
    'b:6',
    'c:6',
    'd:6',
  ]);
});

it('routes a direct dependency around the intervening card in either orientation and direction', () => {
  const card = (rank: number) => ({ rank, x: 12 + rank * 148, y: 12 + rank * 52, w: 124, h: 28 });
  const start = card(0);
  const end = card(2);
  for (const vertical of [false, true]) {
    const target = vertical ? { ...end, x: start.x } : { ...end, y: start.y };
    for (const [a, b] of [[start, target], [target, start]]) {
      const path = topologyLinkPath(a, b, vertical, vertical ? 148 : 52);
      const points = [...path.matchAll(/[ML]([\d.]+) ([\d.]+)/g)].map(([, x, y]) =>
        vertical ? [Number(y), Number(x)] : [Number(x), Number(y)]);
      const middle = vertical ? 78 : 222;
      const crossing = points.find(([x], i) => i > 0 && (points[i - 1][0] - middle) * (x - middle) < 0);
      expect(crossing).toBeDefined();
      expect(crossing![1]).toBeLessThan(12);
    }
  }
});

it('draws a short path as a low band and pairs it with a short neighbour', () => {
  const two = topologyShape(chain(2));
  expect(two.maxRows).toBe(1);
  expect(two.height).toBeLessThan(80);
  expect(topologyShape(fanIn(7)).height).toBeGreaterThan(two.height * 3);

  // Two nodes and a single candidate are both a line or two tall: they share a row, the long timeline gets the width.
  expect(
    layout([
      block('topology', 'topology', 'two-thirds', chain(2)),
      block('ranking', 'candidates', 'two-thirds', candidates(1)),
      block('timeline', 'timeline', 'one-third', { events: events(11) }),
    ]),
  ).toEqual(['topology:4', 'candidates:8', 'timeline:12']);
});

it('pairs a tall topology with the timeline across an empty block', () => {
  expect(
    layout(
      [
        block('topology', 'topology', 'two-thirds', fanIn(7)),
        block('ranking', 'candidates', 'two-thirds', { verdict: 'no_anomaly', items: [] }),
        block('timeline', 'timeline', 'one-third', { events: events(9) }),
      ],
      ['candidates'],
    ),
  ).toEqual(['topology:6', 'timeline:6', 'candidates:12']);
});

it('keeps long and cited timelines in one reading order even on wide screens', () => {
  const timeline = block('timeline', 'timeline', 'one-third', { events: events(12) });
  const narrow = estimateBodyHeight(timeline, 4)!;
  const wide = estimateBodyHeight(timeline, 12)!;
  expect(wide).toEqual(narrow);
  const cited = events(5).map(event => ({ ...event, ref: 'E1' }));
  expect(estimateBodyHeight(block('timeline', 't', 'full', { events: cited }), 12)).toBeGreaterThan(100);
  // Up to six events ride a horizontal rail once the card is wide enough.
  expect(estimateBodyHeight(block('timeline', 't', 'full', { events: events(5) }), 12)).toBeLessThan(100);
});

it('keeps a template row whose cards match and breaks one that would leave a hollow card', () => {
  const kv = (key: string, pairs: number) =>
    block('kv', key, 'one-third', { pairs: Array.from({ length: pairs }, (_, i) => ({ key: `k${i}`, text: 'v' })) });
  expect(layout([kv('a', 3), kv('b', 3), kv('c', 2)])).toEqual(['a:4', 'b:4', 'c:4']);
  expect(
    layout([
      block('ranking', 'candidates', 'two-thirds', candidates(1)),
      block('timeline', 'timeline', 'one-third', { events: events(11) }),
    ]),
  ).toEqual(['candidates:12', 'timeline:12']);
  // Blocks the layout does not model keep the widths the template asked for.
  expect(layout([block('table', 't', 'half'), block('text', 'x', 'half')])).toEqual(['t:6', 'x:6']);
});

it('reaches one block ahead for a better fit but never past written findings', () => {
  const impact = block('kv', 'impact', 'one-third', { pairs: [{ key: 'a', text: '1' }, { key: 'b', text: '2' }] });
  expect(
    layout([
      block('ranking', 'candidates', 'two-thirds', candidates(1)),
      block('timeline', 'timeline', 'one-third', { events: events(9) }),
      impact,
    ]),
  ).toEqual(['candidates:8', 'impact:4', 'timeline:12']);

  const checklist = block('checklist', 'verification', 'full', { items: [{ text: 'a', result: 'pass' }] });
  const actions = block('action_list', 'actions', 'full', {
    items: Array.from({ length: 6 }, (_, i) => ({ kind: 'manual', title: `step ${i}` })),
  });
  expect(layout([block('timeline', 'timeline', 'one-third', { events: events(11) }), checklist, actions])).toEqual([
    'timeline:12',
    'verification:12',
    'actions:12',
  ]);
});

it('moves folded detail to the end and gives empty blocks a full-width line', () => {
  expect(
    layout(
      [
        block('evidence', 'evidence', 'full', {}, true),
        block('table', 'services', 'half'),
        block('chart', 'waterline', 'half'),
        block('action_list', 'actions', 'full', { items: [{ kind: 'manual', title: 'do' }] }),
      ],
      ['waterline'],
    ),
  ).toEqual(['services:12', 'waterline:12', 'actions:12', 'evidence:12']);
});

/* ---------- Measured, responsive packing ---------- */

const measuredFrom = (table: Record<string, number>) => (key: string, span: number) => table[`${key}:${span}`];
const cells = (blocks: ResolvedBlock[], width: number, table: Record<string, number> = {}) =>
  packDashboardBlocks(blocks, new Set(), { width, measured: measuredFrom(table) }).map(
    p => `${p.block.key}@r${p.row}c${p.col} ${p.span}x${p.rowSpan}`,
  );

const adopted = {
  verdict: 'ranked',
  items: [{ id: 'c0', object: 'svc', ranks: {}, status: 'adopted', supports: ['a', 'b', 'c'] }],
};
const pairsOf = (count: number) => ({ pairs: Array.from({ length: count }, (_, i) => ({ key: `k${i}`, text: 'v' })) });

it('stacks two short cards beside a tall one instead of leaving the short card hollow', () => {
  const blocks = [
    block('ranking', 'candidates', 'two-thirds', adopted),
    block('timeline', 'timeline', 'one-third', { events: events(20) }),
    block('kv', 'impact', 'one-third', pairsOf(2)),
  ];
  // Measured: the candidate card is far taller than the timeline, and the timeline plus the impact card make up for it.
  expect(cells(blocks, 1140, { 'candidates:8': 600, 'timeline:4': 400, 'impact:4': 140 })).toEqual([
    'candidates@r1c1 8x2',
    'timeline@r1c9 4x1',
    'impact@r2c9 4x1',
  ]);
  // Reading order in the DOM is untouched: the stack only places cards, it does not reorder them.
  expect(
    packDashboardBlocks(blocks, new Set(), {
      width: 1140,
      measured: measuredFrom({ 'candidates:8': 600, 'timeline:4': 400, 'impact:4': 140 }),
    }).map(p => p.block.key),
  ).toEqual(['candidates', 'timeline', 'impact']);
});

it('trusts a measured height over the estimate', () => {
  const blocks = [
    block('topology', 'topology', 'two-thirds', chain(2)),
    block('ranking', 'candidates', 'two-thirds', candidates(1)),
  ];
  // By estimate the two are a line or two each and share a row.
  expect(cells(blocks, 1140)).toEqual(['topology@r1c1 4x1', 'candidates@r1c5 8x1']);
  // Once drawn, the candidate turns out to be opened and long: the pair is dropped.
  expect(cells(blocks, 1140, { 'topology:4': 200, 'candidates:8': 640, 'candidates:6': 700 })).toEqual([
    'topology@r1c1 12x1',
    'candidates@r2c1 12x1',
  ]);
});

it('works in halves between the two breakpoints and keeps thirds for a wide container', () => {
  expect(dashTier(390)).toBe('narrow');
  expect(dashTier(760)).toBe('medium');
  expect(dashTier(1140)).toBe('wide');

  const thirds = [
    block('kv', 'a', 'one-third', pairsOf(3)),
    block('kv', 'b', 'one-third', pairsOf(3)),
    block('kv', 'c', 'one-third', pairsOf(3)),
  ];
  expect(cells(thirds, 1140)).toEqual(['a@r1c1 4x1', 'b@r1c5 4x1', 'c@r1c9 4x1']);
  expect(cells(thirds, 760)).toEqual(['a@r1c1 6x1', 'b@r1c7 6x1', 'c@r2c1 12x1']);

  // A two-node path and a single candidate still share a row at 760px, as halves.
  expect(
    cells(
      [block('topology', 'topology', 'two-thirds', chain(2)), block('ranking', 'candidates', 'two-thirds', candidates(1))],
      760,
    ),
  ).toEqual(['topology@r1c1 6x1', 'candidates@r1c7 6x1']);
});

it('separates degraded charts from full charts and breaks unbalanced measured non-flexible rows', () => {
  const activeChart = block('chart', 'active', 'half', {
    kind: 'line',
    series: [{ label: 'rps', points: [[1_700_000_000_000, 1], [1_700_000_060_000, 5], [1_700_000_120_000, 2]] }],
  });
  const emptyChart = block('chart', 'empty', 'half', { kind: 'line', series: [] });
  expect(packDashboardBlocks([activeChart, emptyChart]).map(p => `${p.block.key}:${p.span}:${p.stretch}`)).toEqual([
    'active:12:false',
    'empty:12:false',
  ]);

  const measuredUnbalanced = packDashboardBlocks(
    [block('table', 'tbl', 'half'), block('text', 'txt', 'half')],
    new Set(),
    { width: 1140, measured: measuredFrom({ 'tbl:6': 440, 'txt:6': 120 }) },
  );
  expect(measuredUnbalanced.map(p => `${p.block.key}:${p.span}:${p.stretch}`)).toEqual([
    'tbl:12:false',
    'txt:12:false',
  ]);
});
