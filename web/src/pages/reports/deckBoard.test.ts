import { describe, expect, it } from 'vitest';
import { boardCellWidth, deckBodyHeight, packBoards, type BoardItem } from './deckBoard';
import type { ResolvedBlock } from './types';

function kv(key: string, pairs: number, width: ResolvedBlock['width'] = 'half'): BoardItem {
  const block = {
    type: 'kv',
    key,
    title: key,
    width,
    state: 'ok',
    data: { pairs: Array.from({ length: pairs }, (_, i) => ({ key: `k${i}`, text: `v${i}` })) },
  } as ResolvedBlock;
  return { block, title: key };
}

function table(key: string, rows: number): BoardItem {
  const block = {
    type: 'table',
    key,
    title: key,
    width: 'full',
    state: 'ok',
    data: { columns: [{ key: 'a', label: 'A' }], rows: Array.from({ length: rows }, (_, i) => ({ a: String(i) })) },
  } as ResolvedBlock;
  return { block, title: key };
}

describe('deckBoard', () => {
  it('fits the printed candidate table and its short countercheck together without reserving expanded evidence', () => {
    const candidates = {
      type: 'ranking', key: 'candidates', width: 'full', state: 'ok',
      data: { verdict: 'candidates', items: [
        { object: 'payment', status: 'excluded' },
        { object: 'ledger', status: 'adopted', supports: ['lag', 'queue'] },
      ] },
    } as ResolvedBlock;
    const checks = {
      type: 'checklist', key: 'verification', width: 'full', state: 'ok',
      data: { items: [{ text: 'Queue tracks load', result: 'fail' }] },
    } as ResolvedBlock;
    expect(packBoards([{ block: candidates, title: 'Candidates' }, { block: checks, title: 'Checks' }]))
      .toMatchObject([[{ block: { key: 'candidates' } }, { block: { key: 'verification' } }]]);
    const long = { ...candidates, data: { items: [{ object: 'ledger', reason: '较长的说明'.repeat(80) }] } } as ResolvedBlock;
    expect(deckBodyHeight(long, 6)!).toBeGreaterThan(220);
  });

  it('packs small blocks side by side on one slide', () => {
    const out = packBoards([kv('a', 2), kv('b', 2)]);
    expect(out).toHaveLength(1);
    const cells = out[0];
    expect(Array.isArray(cells)).toBe(true);
    if (Array.isArray(cells)) {
      expect(cells.map(c => [c.block.key, c.row, c.col, c.span])).toEqual([
        ['a', 1, 1, 6],
        ['b', 1, 7, 6],
      ]);
    }
  });

  it('cuts rows into slides by the content height and returns a lone leftover as an item', () => {
    const out = packBoards([table('t1', 6), table('t2', 6), table('t3', 6)]);
    expect(out.length).toBeGreaterThan(1);
    const flat = out.flatMap(slide => (Array.isArray(slide) ? slide.map(c => c.block.key) : [slide.block.key]));
    expect(flat).toEqual(['t1', 't2', 't3']);
  });

  it('keeps blocks too tall for a board out of it', () => {
    expect(deckBodyHeight(table('big', 3).block, 12)).toBe(52 + 3 * 48);
    const longLog = { type: 'log_excerpt', key: 'log', width: 'full', state: 'ok', data: { lines: Array(9).fill({ text: 'x' }) } } as unknown as ResolvedBlock;
    expect(deckBodyHeight(longLog, 12)).toBeNull();
  });

  it('measures cell widths on the 12-column content field', () => {
    expect(boardCellWidth(12)).toBe(1184);
    expect(boardCellWidth(6)).toBe(580);
  });
});
