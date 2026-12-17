import { expect, it } from 'vitest';
import { scatterBox } from './scatterBox';

it('selects only visible points within both axes of the drawn rectangle in either direction', () => {
  const projected = [[20, 15], [25, 9], undefined, [25, 15], [31, 15], [30, 20], [30, 21]];
  for (const box of [scatterBox([20, 10], [30, 20]), scatterBox([30, 20], [20, 10])]) {
    expect(box).toMatchObject({ left: 20, top: 10, width: 10, height: 10 });
    expect(projected.flatMap((point, i) => box.contains(point) ? [i] : [])).toEqual([0, 3, 5]);
  }
});
