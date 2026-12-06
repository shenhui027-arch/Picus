import { describe, expect, it } from 'vitest';
import { dropIntoOrder, flowLayoutScope, laneAt, layoutHints, positionsFromOrder } from './flowEdit';

const box = (x: number, y: number) => ({ x, y, w: 100, h: 40 });

describe('flow edit layout', () => {
  it('round-trips an order through saved positions', () => {
    const order = new Map([[0, ['a', 'b']], [1, ['c']]]);
    const hints = layoutHints(positionsFromOrder(order, () => true));
    expect(hints.memory).toEqual(order);
    expect(hints.ranks.get('c')).toBe(1);
  });

  it('skips broken positions', () => {
    const hints = layoutHints({ a: { x: Number.NaN, y: 0 }, b: { x: 2, y: 1 } });
    expect([...hints.ranks]).toEqual([['b', 2]]);
  });

  it('drops a card into the nearest column at its height', () => {
    const order = new Map([[0, ['a', 'b']], [1, ['c', 'd']]]);
    const boxes = new Map([['a', box(0, 0)], ['b', box(0, 100)], ['c', box(300, 0)], ['d', box(300, 100)]]);
    const next = dropIntoOrder(order, boxes, 'a', { x: 340, y: 60 });
    expect(next.get(0)).toEqual(['b']);
    expect(next.get(1)).toEqual(['c', 'a', 'd']);
  });

  it('appends below the last card', () => {
    const order = new Map([[0, ['a', 'b']]]);
    const boxes = new Map([['a', box(0, 0)], ['b', box(0, 100)]]);
    expect(dropIntoOrder(order, boxes, 'a', { x: 40, y: 400 }).get(0)).toEqual(['b', 'a']);
  });

  it('finds the lane under a point', () => {
    const groups = new Map([['lane:1', { x: 0, y: 0, w: 200, h: 100 }], ['lane:2', { x: 0, y: 120, w: 200, h: 100 }]]);
    expect(laneAt(groups, { x: 50, y: 150 })).toBe('lane:2');
    expect(laneAt(groups, { x: 500, y: 50 })).toBeNull();
  });

  it('keeps scopes to safe characters', () => {
    expect(flowLayoutScope('app:12')).toBe('flow:app:12');
    const a = flowLayoutScope('manual:订单中心');
    expect(a).toMatch(/^[A-Za-z0-9:_.-]+$/);
    expect(a).not.toBe(flowLayoutScope('manual:支付中心'));
  });
});
