import type { Sheet, measure } from './pptxLayout';

// Includes both 10px cell margins and a little room for Office font substitution.
export const cellInset = 26;

// Round the grid lines, not the size of each cell. Both renderers see the
// same coordinates and the last grid line lands exactly on the frame edge.
export function distributePixels(total: number, weights: number[]): number[] {
  const sum = weights.reduce((a, b) => a + b, 0);
  let used = 0, edge = 0;
  return weights.map((weight, i) => {
    used += weight;
    const prev = edge;
    const fraction = sum ? used / sum : (i + 1) / weights.length;
    edge = i === weights.length - 1 ? total : Math.min(total, Math.round(total * fraction));
    return edge - prev;
  });
}

// Count the minimum pages needed by each suffix, then stop each page near
// the remaining average without creating an orphan or adding another page.
export function pageEnds(lengths: number[], capacity: number): number[] {
  const suffix: number[] = [];
  let pages = 0, used = 0, total = 0;
  for (let i = lengths.length - 1; i >= 0; i--) {
    if (!used || used + lengths[i] > capacity) {
      used = 0;
      pages++;
    }
    used += lengths[i];
    total += lengths[i];
    suffix[i] = pages;
  }
  const ends: number[] = [];
  for (let i = 0; i < lengths.length; pages--) {
    const target = total / pages;
    used = lengths[i++];
    while (i < lengths.length && used + lengths[i] <= capacity) {
      if (suffix[i] < pages && target <= used + lengths[i] / 2) break;
      used += lengths[i++];
    }
    ends.push(i);
    total -= used;
  }
  return ends;
}

type Column = { min: number; ideal: number; ratio: number };

function fitColumns(cols: Column[], width: number) {
  const spare = width - cols.reduce((sum, c) => sum + c.min, 0);
  const wanted = cols.map(c => c.ideal - c.min);
  const growth = Math.min(spare, wanted.reduce((a, b) => a + b, 0));
  const extra = distributePixels(growth, wanted);
  const rest = distributePixels(spare - growth, cols.map(c => c.ratio || c.min));
  return cols.map((c, i) => c.min + extra[i] + rest[i]);
}

export function tableGrid(sheet: Sheet, width: number, measureText: typeof measure) {
  const size = sheet.dense || sheet.headers.length > 5 || width < 700 ? 16 : 18;
  const ratios = sheet.colRatios;
  const ratioSum = ratios?.reduce((a, b) => a + b, 0) ?? 0;
  const columns = sheet.headers.map((label, i): Column => {
    // Keep compact values (including timestamps, units and IDs) on one
    // line. Long prose competes for the remaining space by measured demand.
    // Headings that cannot fit even in three full lines are printed in the
    // continuation text. Do not give an otherwise short field the whole page.
    const heading = measureText(label, size, { bold: true });
    let widest = heading > 3 * (width - cellInset) ? 0 : heading;
    for (const row of sheet.rows) {
      const cell = row[i];
      for (const line of cell.text.split(/\r?\n/)) widest = Math.max(widest, measureText(line, size, cell));
    }
    const natural = Math.ceil(widest + cellInset);
    const min = Math.min(Math.floor(width / 3), size * 20, Math.max(size * 4, natural));
    const ratio = ratios?.[i] ?? 0;
    const suggested = ratioSum ? Math.round(width * ratio / ratioSum) : 0;
    // A single exceptional value should not claim all the whitespace on
    // every page. Share space beyond half a frame with the compact fields.
    const ideal = Math.max(min, suggested, Math.min(natural, Math.floor(width / 2)));
    return { min, ideal, ratio };
  });

  // A horizontal continuation repeats the key column. Balance the remaining
  // columns by their measured widths, so a long field has room to wrap.
  const room = width - columns[0].min;
  const spans = columns.slice(1).map(c => Math.max(c.min, Math.min(room, 8 * size)));
  const ends = spans.length ? pageEnds(spans, room) : [0];
  const groups = ends.map((end, i) => {
    const start = ends[i - 1] ?? 0;
    const cols = [0, ...Array.from({ length: end - start }, (_, j) => start + 1 + j)];
    return { cols, widths: fitColumns(cols.map(c => columns[c]), width) };
  });
  if (groups.length > 1) {
    const key = Math.min(...groups.map(group => group.widths[0]));
    for (const group of groups) {
      const rest = group.cols.slice(1).map(c => columns[c]);
      group.widths = [key, ...fitColumns(rest, width - key)];
    }
  }
  return { size, groups };
}
