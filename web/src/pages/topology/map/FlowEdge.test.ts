import { expect, it } from 'vitest';
import { edgeLabelChoices, fitPill } from './FlowEdge';
import { computeFitViewport } from './mapViewport';

it('shortens an edge label to what fits between the cards, then drops it', () => {
  const choices = edgeLabelChoices({ onPath: true, label: '41/s · P95 76ms', errorLabel: '7.00%' });
  expect(choices).toEqual(['41/s · P95 76ms · 7.00%', '7.00%']);
  expect(fitPill(choices, 400).text).toBe('41/s · P95 76ms · 7.00%');
  expect(fitPill(choices, 80).text).toBe('7.00%');
  expect(fitPill(choices, 30).text).toBe('');

  const rateOnly = edgeLabelChoices({ onPath: true, label: '20/s · P95 40ms' });
  expect(rateOnly).toEqual(['20/s · P95 40ms', '20/s']);
  expect(fitPill(rateOnly, 70).text).toBe('20/s');
  expect(edgeLabelChoices({ onPath: false, label: '20/s · P95 40ms' })).toEqual([]);
});

it('pans only as far as a fault on the far side needs', () => {
  const container = { width: 1000, height: 600 };
  const padding = { x: 24, top: 28, bottom: 28 };
  const bounds = { minX: 0, minY: 0, width: 1300, height: 300 };
  const entryAligned = computeFitViewport(container, bounds, padding)!;
  const focus = { minX: 1120, minY: 100, width: 180, height: 44 };
  const vp = computeFitViewport(container, bounds, padding, undefined, focus)!;
  const right = (focus.minX + focus.width) * vp.zoom + vp.x;
  expect(right).toBeCloseTo(container.width - padding.x, 1);
  // Less of the entry side is lost than centring the fault would cost.
  const centred = container.width / 2 - (focus.minX + focus.width / 2) * vp.zoom;
  expect(vp.x).toBeGreaterThan(centred);
  expect(vp.x).toBeLessThan(entryAligned.x);
});
