import { strFromU8, unzipSync } from 'fflate';
import PptxGenJS from 'pptxgenjs';
import { describe, expect, it } from 'vitest';
import { addOfficeChart, canShareChart, splitOfficeChart } from './deckCharts';
import type { OfficeChart } from './exportPlan';
import { REPORT_PALETTE } from './layoutTokens';

const colors = [...REPORT_PALETTE.series, REPORT_PALETTE.text, REPORT_PALETTE.muted].map(c => c.slice(1));
const bar = (labels: string[], values = labels.map((_, i) => 211 - 7 * i)): OfficeChart =>
  ({ kind: 'bar', unit: 'req/s', data: [{ name: 'Traffic', labels, values }] });
const line = (names: string[]): OfficeChart => ({
  kind: 'line', unit: 'ms', data: names.map((name, i) => ({
    name, labels: ['09:30:00', '09:30:01', '09:30:02'], values: [i - 4, 0.00321, i + 10],
  })),
});

async function encode(parts: OfficeChart[]) {
  const deck = new PptxGenJS();
  deck.layout = 'LAYOUT_WIDE';
  for (const part of parts) addOfficeChart(deck, deck.addSlide(), part, { x: 0.5, y: 1, w: 1184 / 96, h: 370 / 96 }, colors);
  const blob = await deck.write({ outputType: 'blob', compression: true }) as Blob;
  const zip = Object.entries(unzipSync(new Uint8Array(await blob.arrayBuffer())));
  return {
    charts: zip.filter(([k]) => /^ppt\/charts\/chart\d+\.xml$/.test(k)).map(([, v]) => strFromU8(v)),
    slides: zip.filter(([k]) => /^ppt\/slides\/slide\d+\.xml$/.test(k)).map(([, v]) => strFromU8(v)),
    books: zip.filter(([k]) => k.endsWith('.xlsx')).map(([, v]) => strFromU8(unzipSync(v)['xl/sharedStrings.xml'])),
  };
}

describe('native PowerPoint charts', () => {
  it('preserves every category, value and unit in source order, with one common scale and a label on every bar', async () => {
    const labels = Array.from({ length: 22 }, (_, i) => 'checkout-service-production-east-02-pod-' + i);
    const chart = bar(labels);
    const parts = splitOfficeChart(chart);
    expect(canShareChart(chart)).toBe(false);
    expect(parts.map(p => p.data[0].labels.length)).toEqual([11, 11]);
    expect(parts.flatMap(p => p.data[0].labels)).toEqual(labels);
    expect(parts.flatMap(p => p.data[0].values)).toEqual(chart.data[0].values);
    expect(parts.every(p => p.horizontal && !canShareChart(p) && p.unit === chart.unit)).toBe(true);
    expect(parts[0].axis).toEqual(parts[1].axis);
    expect(parts[0].axis?.min).toBe(0);
    expect(parts[0].axis?.max).toBeGreaterThanOrEqual(211);
    const before = structuredClone(parts);
    const { charts, books } = await encode(parts);
    expect(parts).toEqual(before);
    expect(charts).toHaveLength(2);
    for (const [i, xml] of charts.entries()) {
      expect(xml).toContain('<c:orientation val="maxMin"');
      expect(xml).toContain('<c:tickLblSkip val="1"');
      expect(xml).toContain('<c:max val="' + parts[i].axis!.max + '"');
      expect(xml).toContain('req/s');
      for (const label of parts[i].data[0].labels) expect(books[i]).toContain('>' + label + '<');
    }
  });

  it('partitions dense legends without slicing time, changing colours or mutating the reusable preview data', async () => {
    const chart = line(Array.from({ length: 8 }, (_, i) => 'service-catalog-blue-east-2-data-plane-' + i));
    const original = structuredClone(chart);
    const parts = splitOfficeChart(chart);
    expect(parts.length).toBeGreaterThan(1);
    expect(canShareChart(chart)).toBe(false);
    expect(parts.flatMap(p => p.data)).toEqual(original.data);
    expect(parts[0].axis?.min).toBeLessThanOrEqual(-4);
    expect(parts[0].axis?.max).toBeGreaterThanOrEqual(17);
    const { charts } = await encode(parts);
    expect(chart).toEqual(original);
    expect(charts).toHaveLength(parts.length);
    let offset = 0;
    for (const [i, part] of parts.entries()) {
      expect(part.axis).toEqual(parts[0].axis);
      expect(part.part).toEqual({ index: i + 1, count: parts.length });
      expect(part.seriesOffset).toBe(offset);
      expect(canShareChart(part)).toBe(false);
      expect(charts[i]).toContain('<c:legend>');
      expect(charts[i]).toContain('<c:v>0.00321</c:v>');
      for (const s of part.data) {
        expect(charts[i]).toContain(s.name);
        expect(charts[i].toLowerCase()).toContain(colors[offset++].toLowerCase());
      }
    }
  });

  it('prints a category beyond the width of a full axis separately while leaving the original in the workbook', async () => {
    const id = 'NODE-'.repeat(38) + 'END';
    const parts = splitOfficeChart(bar(['api', id, 'gateway']));
    expect(parts.map(p => p.data[0].labels)).toEqual([['api'], [id], ['gateway']]);
    expect(parts[1].detailLabel).toBe(id);
    const { books, slides } = await encode(parts);
    expect(books[1]).toContain(id);
    expect(slides[1].replaceAll(/<[^>]+>/g, '')).toContain(id);
  });

  it('keeps only complete readable charts in smaller slots and covers constant, negative and fractional ranges', () => {
    expect(canShareChart(line(['read', 'write']))).toBe(true);
    expect(canShareChart(bar(['api', 'web']))).toBe(true);
    expect(canShareChart(line(['X'.repeat(200)]))).toBe(false);
    expect(splitOfficeChart(line(['X'.repeat(200)]))[0].detailLabel).toBe('X'.repeat(200));
    for (const n of [0, -82, 0.0000012]) {
      const parts = splitOfficeChart(bar(Array(13).fill('service'), Array(13).fill(n)));
      expect(parts.map(p => p.data[0].labels.length)).toEqual([7, 6]);
      const axis = parts[0].axis!;
      expect(axis.max).toBeGreaterThan(axis.min);
      expect(axis.step).toBeGreaterThan(0);
      expect(axis.min).toBeLessThanOrEqual(Math.min(n, 0));
      expect(axis.max).toBeGreaterThanOrEqual(Math.max(n, 0));
    }
  });
});
