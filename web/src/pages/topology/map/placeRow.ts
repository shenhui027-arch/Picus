/** Least-squares placement (pool adjacent violators) keeping at least `gap` between consecutive items. */
export function placeRow(desired: number[], sizes: number[], gap: number): number[] {
  if (desired.length === 0) return [];
  const blocks: { start: number; count: number; offsetSum: number; desiredSum: number; totalSpan: number }[] = [];
  let cursor = 0;
  const prefix: number[] = [];
  for (let i = 0; i < sizes.length; i += 1) {
    prefix.push(cursor);
    cursor += sizes[i] + gap;
  }
  desired.forEach((want, index) => {
    blocks.push({
      start: index,
      count: 1,
      offsetSum: prefix[index],
      desiredSum: want,
      totalSpan: sizes[index] + gap,
    });
    while (blocks.length > 1) {
      const last = blocks[blocks.length - 1];
      const prev = blocks[blocks.length - 2];
      const prevFirst = (prev.desiredSum - prev.offsetSum + prev.count * prefix[prev.start]) / prev.count;
      const lastFirst = (last.desiredSum - last.offsetSum + last.count * prefix[last.start]) / last.count;
      const prevLastEnd = prevFirst + (prev.totalSpan - gap) + gap;
      if (prevLastEnd <= lastFirst) break;
      prev.count += last.count;
      prev.offsetSum += last.offsetSum;
      prev.desiredSum += last.desiredSum;
      prev.totalSpan += last.totalSpan;
      blocks.pop();
    }
  });
  const result = new Array<number>(desired.length);
  for (const block of blocks) {
    const base = (block.desiredSum - block.offsetSum) / block.count;
    for (let i = 0; i < block.count; i += 1) {
      const idx = block.start + i;
      result[idx] = base + prefix[idx];
    }
  }
  return result;
}
