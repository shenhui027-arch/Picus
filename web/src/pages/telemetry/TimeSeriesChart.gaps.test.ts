import { expect, it } from 'vitest';
import { withGapMarkers } from './TimeSeriesChart';

it('breaks the line where samples stop for longer than three steps', () => {
  expect(withGapMarkers([0, 60, 120, 180, 1800, 1860, 1920])).toEqual([0, 60, 120, 180, 240, 1800, 1860, 1920]);
  expect(withGapMarkers([0, 60, 120, 180])).toEqual([0, 60, 120, 180]);
  expect(withGapMarkers([0, 60])).toEqual([0, 60]);
});
