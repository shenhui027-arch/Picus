import { expect, it } from 'vitest';
import type { BlockType, BlockWidth, ResolvedBlock } from '../types';
import { estimateBodyHeight, packDashboardBlocks, topologyShape } from './dashLayout';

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

it('gives a long timeline columns instead of height', () => {
  const timeline = block('timeline', 'timeline', 'one-third', { events: events(12) });
  const narrow = estimateBodyHeight(timeline, 4)!;
  const wide = estimateBodyHeight(timeline, 12)!;
  expect(wide).toBeLessThan(narrow / 2);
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
