type Pixel = readonly number[];

/** Preview and hit testing use the same bounds in chart-local pixels. */
export function scatterBox([x, y]: Pixel, [u, v]: Pixel) {
  const left = Math.min(x, u), top = Math.min(y, v);
  const right = Math.max(x, u), bottom = Math.max(y, v);
  return {
    left, top, width: right - left, height: bottom - top,
    contains(point?: Pixel) {
      return !!point && point[0] >= left && point[0] <= right && point[1] >= top && point[1] <= bottom;
    },
  };
}
