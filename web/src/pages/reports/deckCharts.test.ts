import { strFromU8, unzipSync } from 'fflate';
import PptxGenJS from 'pptxgenjs';
import { describe, expect, it } from 'vitest';
import { getExportChartTheme } from '../../ui/chart/exportTheme';
import { addOfficeChart, canShareChart, splitOfficeChart } from './deckCharts';
import { editableChart, type OfficeChart } from './exportPlan';
import { REPORT_PALETTE } from './layoutTokens';

const colors = [...REPORT_PALETTE.series, REPORT_PALETTE.text, REPORT_PALETTE.muted].map(c => c.slice(1));
const bar = (labels: string[], values = labels.map((_, i) => 211 - 7 * i)): OfficeChart =>
  ({ kind: 'bar', unit: 'req/s', data: [{ name: 'Traffic', labels, values }] });
const line = (names: string[]): OfficeChart => ({
  kind: 'line', unit: 'ms', data: names.map((name, i) => ({
    name, labels: ['09:30:00', '09:30:01', '09:30:02'], values: [i - 4, 0.00321, i + 10],
  })),
});

async function encode(parts: OfficeChart[], theme: 'light' | 'dark' = 'light') {
  const deck = new PptxGenJS();
  deck.layout = 'LAYOUT_WIDE';
  for (const part of parts) addOfficeChart(deck, deck.addSlide(), part, { x: 0.5, y: 1, w: 1184 / 96, h: 370 / 96 }, colors, theme);
  const blob = await deck.write({ outputType: 'blob', compression: true }) as Blob;
  const zip = Object.entries(unzipSync(new Uint8Array(await blob.arrayBuffer())));
  const books = zip.filter(([k]) => k.endsWith('.xlsx')).map(([, v]) => unzipSync(v));
  return {
    charts: zip.filter(([k]) => /^ppt\/charts\/chart\d+\.xml$/.test(k)).map(([, v]) => strFromU8(v)),
    slides: zip.filter(([k]) => /^ppt\/slides\/slide\d+\.xml$/.test(k)).map(([, v]) => strFromU8(v)),
    books: books.map(b => strFromU8(b['xl/sharedStrings.xml'])),
    sheets: books.map(b => strFromU8(b['xl/worksheets/sheet1.xml'])),
  };
}

const project = (data: object) => editableChart({
  key: 'volume', title: 'Volume', type: 'chart', width: 'full', state: 'ok', data,
}, 'UTC', key => key === 'pages.inspection.pass' ? 'Passed' : undefined)!;

describe('native PowerPoint charts', () => {
  it('embeds native area, grouped column, stacked bar and XY charts with all series and the original worksheet values', async () => {
    const categories = ['edge', 'worker'].flatMap((label, i) => [
      { label, series: 'served', value: i ? 0 : 31.401 },
      { label, series: 'rejected', value: i ? 11 : 0.1 + 0.2, semantic: 'error' },
    ]);
    const area = project({ kind: 'area', unit: 'ms', series: [{ label: 'delay', step_ms: 1000, points: [[0, 11], [1000, 12.001]] }] });
    const vertical = project({ kind: 'bar', orientation: 'vertical', categories });
    const stacked = project({ kind: 'stacked_bar', orientation: 'horizontal', categories });
    const scatter = project({ kind: 'scatter', unit: 'ms', points: [
      { series: 'one', x: -1.25, y: 3 }, { series: 'one', x: 0, y: 0 },
      { series: 'two', x: -1.25, y: 5 }, { series: 'two', x: 0, y: 6.25 },
    ] });
    const source = [area, vertical, stacked, scatter];
    const before = structuredClone(source);
    const { charts, sheets, books } = await encode(source, 'dark');
    expect(source).toEqual(before);
    expect(charts[0]).toContain('<c:areaChart>');
    expect(charts[0]).toContain('<c:v>12.001</c:v>');
    expect(charts[0]).toContain('<a:alpha val="58000"/>');
    expect(charts[1]).toContain('<c:barDir val="col"/>');
    expect(charts[1]).toContain('<c:grouping val="clustered"/>');
    expect(charts[2]).toContain('<c:barDir val="bar"/>');
    expect(charts[2]).toContain('<c:grouping val="stacked"/>');
    expect(charts[2]).toContain('<c:overlap val="100"/>');
    for (const i of [1, 2]) {
      expect(charts[i].match(/<c:ser>/g)).toHaveLength(2);
      expect(charts[i]).toContain('<c:legend>');
      expect(charts[i]).toContain(getExportChartTheme('dark').danger.slice(1).toUpperCase());
      expect(charts[i]).toContain('<c:v>0.30000000000000004</c:v>');
      expect(sheets[i]).toContain('<c r="C2"><v>0.30000000000000004</v></c>');
      expect(sheets[i]).toContain('<c r="B3"><v>0</v></c>');
      expect(books[i]).toContain('>rejected<');
    }
    expect(charts[3]).toContain('<c:scatterChart>');
    expect(charts[3].match(/<c:xVal>/g)).toHaveLength(2);
    expect(charts[3]).toContain('<a:ln><a:noFill/></a:ln>');
    expect(charts[3]).toContain('Sheet1!$A$2:$A$3');
    expect(charts[3]).toContain('Sheet1!$C$2:$C$3');
    expect(sheets[3]).toContain('<c r="A2"><v>-1.25</v></c>');
    expect(sheets[3]).toContain('<c r="B3"><v>0</v></c>');
    expect(sheets[3]).toContain('<c r="C3"><v>6.25</v></c>');
  });

  it('gives complete count rings an editable total and shares without changing workbook values', async () => {
    const slices = [{ label: 'Applied', value: 11 }, { label: 'Other', value: 7 }, { label: 'Queued', value: 6 }];
    const ring = (unit: string) => editableChart({ key: 'events', type: 'chart', state: 'ok', width: 'full',
      data: { kind: 'donut', unit, slices } }, 'UTC', key => key === 'deck.plottedTotal' ? 'Total shown' : undefined)!;
    const { slides, sheets } = await encode([ring('count'), ring('ms')]);
    for (const s of ['Total shown', '24', '45.83%', '29.17%', '25.00%']) expect(slides[0]).toContain('>' + s + '<');
    expect(sheets[0]).not.toContain('>24<');
    expect(slides[1]).not.toMatch(/Total shown|45\.83%/);
  });

  it('keeps all pie and donut slices in one chart, with localized, editable keys even when the measure is zero', async () => {
    const slices = [{ key: 'pass', label: 'pass', value: 41 }, { label: 'B & C', value: 0 }, { label: 'Other', value: 1.75 }];
    const parts = ['pie', 'donut'].flatMap(kind => splitOfficeChart(project({ kind, slices, unit: 'ms' })));
    const { charts, slides, sheets, books } = await encode(parts);
    expect(charts).toHaveLength(2);
    expect(charts[0]).toContain('<c:pieChart>');
    expect(charts[1]).toContain('<c:doughnutChart>');
    expect(charts[1]).toContain('<c:holeSize val="64"/>');
    for (const [i, xml] of charts.entries()) {
      expect(xml.match(/<c:dPt>/g)).toHaveLength(3);
      expect(xml).toContain(getExportChartTheme('light').ok.slice(1).toUpperCase());
      expect(xml).toContain('Sheet1!$B$2:$B$4');
      expect(books[i]).toContain('>Passed<');
      expect(books[i]).toContain('>B &amp; C<');
      expect(sheets[i]).toContain('<c r="B3"><v>0</v></c>');
      expect(slides[i]).toContain('>0 ms<');
      expect(slides[i]).toContain('>1.75 ms<');
      expect(slides[i]).not.toContain('<p:pic>');
    }
  });

  it('preserves series and uses separate positive and negative totals for every page of a dense stack', () => {
    const categories = Array.from({ length: 22 }, (_, i) => [22, 18, -16, -12].map((value, j) => ({
      label: 'node-' + i, series: 'queue-' + j, value: i === 0 ? value : value / 2,
    }))).flat();
    const parts = splitOfficeChart(project({ kind: 'stacked_bar', orientation: 'vertical', categories }));
    expect(parts.length).toBeGreaterThan(1);
    for (const part of parts) {
      expect(part.data).toHaveLength(4);
      expect(part.axis).toEqual(parts[0].axis);
      expect(part.axis!.max).toBeGreaterThanOrEqual(40);
      expect(part.axis!.min).toBeLessThanOrEqual(-28);
      expect(part.horizontal).toBe(false);
    }
    expect(parts.flatMap(c => c.data[0].labels)).toEqual([...new Set(categories.map(c => c.label))]);
  });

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

  it('paints a one-point series, legend, axes and a wrapped caption on the dark master', async () => {
    const ink = getExportChartTheme('dark');
    const chart = line(['edge-1', 'edge-2']);
    chart.data.forEach((s, i) => {
      s.labels = ['2026-12-17 08:30:00.041'];
      s.values = [i + 1];
    });
    const caption = 'edge\n' + 'request-bytes-'.repeat(13);
    const { charts, slides } = await encode([chart, ...splitOfficeChart(bar([caption]))], 'dark');
    const xml = charts[0].toUpperCase();
    expect(charts[0]).toContain('<c:marker val="1"/>');
    expect(charts[0].match(/<c:symbol val="circle"\/>/g)).toHaveLength(2);
    expect(charts[0].match(/<c:size val="8"\/>/g)).toHaveLength(2);
    for (const color of [ink.bg, ink.muted, ink.lineStrong, ink.gridLine ?? ink.line]) {
      expect(xml).toContain(color.slice(1).toUpperCase());
    }
    expect(charts[0].match(/<c:legend>.*?<\/c:legend>/s)?.[0].toUpperCase()).toContain(ink.muted.slice(1).toUpperCase());
    expect(slides[1].toUpperCase()).toContain(ink.text.slice(1).toUpperCase());
    expect(charts[1].toUpperCase()).toContain(ink.text.slice(1).toUpperCase());
  });

  it('applies numeric formats only to labels and preserves each cached value and worksheet cell', async () => {
    const values = [0.1 + 0.2, -12.3456789012345, 0];
    const tiny = Array.from({ length: 13 }, (_, i) => (i - 7) * 1.23456789e-26);
    const parts = splitOfficeChart(bar(tiny.map((_, i) => 'node-' + i), tiny));
    const { charts, sheets } = await encode([{ ...bar(['a', 'b', 'c'], values), unit: '%' }, ...parts]);
    expect(charts[0]).toContain('formatCode="0.0##;-0.0##;0"');
    expect(charts[0]).not.toMatch(/formatCode="[^"]*%/);
    for (const [i, sample] of [values, ...parts.map(p => p.data[0].values)].entries()) {
      for (const n of sample) {
        expect(charts[i]).toContain('<c:v>' + n + '</c:v>');
        expect(sheets[i]).toContain('<v>' + n + '</v>');
      }
      if (i) {
        expect(charts[i]).toContain('E+00');
        expect(charts[i]).toContain('<c:min val="' + parts[0].axis!.min + '"');
        expect(charts[i]).toContain('<c:majorUnit val="' + parts[0].axis!.step + '"');
      }
    }
  });

  it('preserves all timestamps while thinning long tick labels and isolating multiline legends', async () => {
    const chart = line(['east', 'gateway\nwest', 'north']);
    const times = Array.from({ length: 37 }, (_, i) => '2026-12-17 11:15:' + String(i).padStart(2, '0') + '.001');
    chart.data.forEach((s, i) => {
      s.labels = [...times];
      s.values = times.map((_, j) => 1e12 + i + j);
    });
    const parts = splitOfficeChart(chart);
    expect(parts.map(p => p.detailLabel)).toEqual([undefined, 'gateway\nwest', undefined]);
    expect(canShareChart(chart)).toBe(false);
    const { charts, books } = await encode(parts);
    for (const [i, xml] of charts.entries()) {
      expect(Number(xml.match(/<c:tickLblSkip val="(\d+)"/)?.[1])).toBeGreaterThanOrEqual(7);
      for (const time of times) expect(books[i]).toContain('>' + time + '<');
    }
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
