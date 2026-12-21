import { describe, expect, it } from 'vitest';
import { getExportChartTheme } from '../../ui/chart/exportTheme';
import { prerenderSnapshotCharts } from './blocks/chart/ssrChart';
import type { ResolvedBlock } from './types';
import { splitOfficeChart } from './deckCharts';
import { editableChart, type OfficeChart } from './exportPlan';
import { REPORT_PALETTE } from './layoutTokens';
import { measure } from './pptxLayout';
import { officePreview } from './officePreview';

const colors = [...REPORT_PALETTE.series, REPORT_PALETTE.text, REPORT_PALETTE.muted].map(c => c.slice(1));

function textPosition(svg: string, label: string) {
  const node = Array.from(svg.matchAll(/<text\b([^>]*)>([^<]*)<\/text>/g)).find(([, , s]) => s === label);
  const coords = node?.[1].match(/translate\(([-.\d]+) ([-.\d]+)\)/)
    ?? node?.[1].match(/matrix\(0,-1,1,0,([-.\d]+),([-.\d]+)\)/);
  if (!coords) throw new Error('Missing visible chart label ' + label);
  return { x: Number(coords[1]), y: Number(coords[2]) };
}

const project = (data: object) => editableChart({
  key: 'chart', title: 'Breakdown', type: 'chart', width: 'full', state: 'ok', data,
}, 'UTC')!;

describe('PowerPoint chart preview', () => {
  it('shows sub-hundredth shares honestly and keeps the total in the ring aperture', async () => {
    const chart = { ...project({ kind: 'donut', unit: 'count',
      slices: [{ label: 'OK', value: 99999 }, { label: 'Mismatch', value: 1 }] }), totalLabel: 'Total shown' };
    const svg = await officePreview(chart, 1184, 372, colors, 'dark');
    for (const label of ['100,000', 'Total shown', '&lt;0.01%', '&gt;99.99%']) expect(svg).toContain('>' + label + '<');
  });

  it('renders complete circular charts with readable names and unscaled measurements in both slide sizes', async () => {
    const ink = getExportChartTheme('dark');
    const slices = [{ label: 'Ready', key: 'pass', value: 5040 }, { label: 'B & C', value: 0 },
      { label: '<script>', key: 'warn', value: 15 }, { label: 'Dropped', key: 'fail', value: 1 }];
    for (const kind of ['pie', 'donut']) {
      const chart = project({ kind, unit: 'count', slices });
      for (const [width, height] of [[540, 216], [1184, 370]]) {
        const svg = await officePreview(chart, width, height, colors, 'dark');
        expect(svg).not.toMatch(/NaN|Infinity|<script>| count</);
        expect(svg).toContain('>B &amp; C<');
        expect(svg).toContain('>&lt;script&gt;<');
        expect(svg).toContain('>5,040<');
        expect(svg).toContain('>0<');
        for (const swatch of [ink.ok, ink.warn, ink.danger]) expect(svg.toLowerCase()).toContain(swatch.toLowerCase());
        const points = Array.from(svg.matchAll(/<text x="([\d.]+)" y="([\d.]+)"[^>]*text-anchor="end"/g),
          m => ({ x: Number(m[1]), y: Number(m[2]) }));
        expect(points).toHaveLength(slices.length);
        expect(points.every(({ x, y }, i) => x < width && x > width / 2 && y < height && y - (points[i - 1]?.y ?? 0) > 18)).toBe(true);
      }
    }
  });

  it('keeps area fill, grouped columns, stacked totals and scatter markers distinct', async () => {
    const svg = (data: object) => officePreview(project(data), 1184, 370, colors);
    const area = await svg({ kind: 'area', unit: 's',
      series: [{ label: 'worker', points: [[0, 12], [60000, 25], [120000, 10]] }] });
    expect(area).toContain('fill-opacity="0.58"');
    expect(area).toContain('>s<');
    const categories = ['A', 'B'].flatMap(label => [{ label, series: 'read', value: 24.7 }, { label, series: 'write', value: 12.1 }]);
    const grouped = await svg({ kind: 'bar', categories });
    const stacked = await svg({ kind: 'stacked_bar', categories });
    for (const s of [grouped, stacked]) {
      for (const label of ['A', 'B', 'read', 'write']) expect(s).toContain('>' + label + '<');
      expect(s.match(/ecmeta_ssr_type="chart"/g)).toHaveLength(4);
    }
    expect(grouped).toContain('>24.7<');
    expect(grouped).toContain('>12.1<');
    expect(stacked).toContain('>40<');
    const xy = await svg({ kind: 'scatter', points: [
      { series: 'edge', x: 0, y: 0 }, { series: 'edge', x: 4, y: 1 }, { series: 'edge', x: 4.5, y: 2 },
    ] });
    const markers = Array.from(xy.matchAll(/matrix\([^,]+,0,0,[^,]+,([\d.]+),[\d.]+\)"[^>]*ecmeta_series_index=/g), m => Number(m[1]));
    expect(markers).toHaveLength(3);
    expect((markers[1] - markers[0]) / (markers[2] - markers[1])).toBeCloseTo(8, 2);
  });

  it('renders every horizontal category in source order with identical axis bounds on each part', async () => {
    const labels = Array.from({ length: 22 }, (_, i) => 'checkout-service-production-east-02-pod-' + i);
    const parts = splitOfficeChart({ kind: 'bar', unit: 'req/s',
      data: [{ name: 'Traffic', labels, values: labels.map((_, i) => 211 - 7 * i) }] });
    for (const part of parts) {
      const svg = await officePreview(part, 1184, 370, colors);
      expect(svg).toContain('viewBox="0 0 1184 370"');
      expect(svg).toContain('>req/s<');
      expect(svg).toContain('>' + parts[0].axis!.max + '<');
      const ys = part.data[0].labels.map(s => textPosition(svg, s).y);
      expect(ys.every((y, i) => y > (ys[i - 1] ?? 0) && y < 370)).toBe(true);
      for (const value of part.data[0].values) expect(svg).toContain('>' + value + '<');
    }
  });

  it('keeps series colours, duplicate legend names, and local timestamp precision on a later shard', async () => {
    const labels = ['2026-12-17 17:46:00.021', '2026-12-17 17:46:01.021'];
    const part: OfficeChart = { kind: 'line', unit: 'ms', seriesOffset: 4, part: { index: 3, count: 4 },
      axis: { min: -4, max: 8, step: 2 },
      data: [{ name: 'P99 & API', labels, values: [1, 4] }, { name: 'P99 & API', labels, values: [3, 0] }] };
    const before = structuredClone(part);
    const svg = await officePreview(part, 1184, 370, colors);
    expect(part).toEqual(before);
    expect(svg.match(/>P99 &amp; API</g)).toHaveLength(2);
    expect(svg).toContain('>2026-12-17<');
    expect(svg).toContain('>17:46:01.021<');
    expect(svg).toContain('>ms<');
    for (const color of colors.slice(4, 6)) expect(svg.toLowerCase()).toContain('stroke="#' + color.toLowerCase() + '"');
    for (const tick of [-4, -2, 0, 2, 4, 6, 8]) expect(svg).toContain('>' + tick + '<');
  });

  it('reserves space between negative values and category labels in the compact slot', async () => {
    const svg = await officePreview({ kind: 'bar', unit: 'count', horizontal: true,
      data: [{ name: 'Delta', labels: ['checkout', 'api'], values: [-2000, 3400] }] }, 536, 216, colors);
    expect(textPosition(svg, '-2000').x - textPosition(svg, 'checkout').x).toBeGreaterThan(35);
    expect(svg).toContain('viewBox="0 0 536 216"');
  });

  it('uses the selected deck palette for native and sparse-series plots independently of the console', async () => {
    const ink = getExportChartTheme('dark');
    const light = getExportChartTheme('light');
    const block: ResolvedBlock = { key: 'traffic', title: 'Traffic', state: 'ok', type: 'chart', width: 'full',
      data: { kind: 'line', unit: 'ms', series: [{ label: 'gateway', points: [[1797501000000, 40]] }] } };
    const chart: OfficeChart = { kind: 'line', unit: 'ms',
      data: [{ name: 'gateway', labels: ['2026-12-17 08:30:00'], values: [40] }] };
    const item = { block, width: 536, height: 216, deckTheme: 'dark' as const, colors: [ink.warn.slice(1)] };
    const result = await prerenderSnapshotCharts([], {
      theme: 'light', mode: 'slide-16x9', resolveSliceLabel: key => key ?? '',
      extraCharts: [{ ...item, key: 'dark', chart }, { ...item, key: 'static' },
        { ...item, key: 'default-dark', chart, colors: undefined }, { ...item, key: 'light', chart, deckTheme: undefined }],
    });
    const dark = result.get('dark')!.svg.toLowerCase();
    for (const color of [ink.bg, ink.muted, ink.lineStrong, ink.gridLine ?? ink.line, ink.warn]) {
      expect(dark).toContain(color.toLowerCase());
    }
    expect(dark).toContain('>ms<');
    expect(result.get('default-dark')!.svg.toLowerCase()).toContain(ink.series[0].toLowerCase());
    expect(result.get('light')!.svg.toLowerCase()).toContain(light.bg.toLowerCase());
    expect(result.get('static')!.svg.toLowerCase()).toContain(ink.series[0].toLowerCase());
    expect(result.get('static')!.svg.toLowerCase()).not.toContain(light.series[0].toLowerCase());
  });

  it('renders tiny shared ticks and compact decimal labels without changing the original values', async () => {
    const values = Array.from({ length: 13 }, (_, i) => (i - 7) * 1.23456789e-26);
    const parts = splitOfficeChart({ kind: 'bar', unit: 's',
      data: [{ name: 'delay', labels: values.map((_, i) => 'node-' + i), values: [...values] }] });
    for (const part of parts) {
      const svg = await officePreview(part, 1184, 370, colors);
      expect(svg).not.toMatch(/NaN|Infinity/);
      expect(svg).toContain('>-1.0E-25<');
      expect(svg).toContain('>1.0E-25<');
      expect(svg).toContain('>0<');
    }
    expect(parts.flatMap(p => p.data[0].values)).toEqual(values);
    const decimal = await officePreview({ kind: 'bar', unit: '%',
      data: [{ name: 'errors', labels: ['read', 'write'], values: [0.1 + 0.2, 0.61] }] }, 536, 216, colors);
    expect(decimal).not.toContain(String(0.1 + 0.2));
    expect(decimal).toContain('>0.3<');
    expect(decimal).toContain('>0.61<');
  });

  it('keeps a vertical unit clear of scientific ticks and preserves narrow ranges above a large baseline', async () => {
    const labels = ['2026-12-18 08:45:00.123', '2026-12-18 08:45:01.123', '2026-12-18 08:45:02.123'];
    const parts = splitOfficeChart({ kind: 'line', unit: 'bytes', data: Array.from({ length: 5 }, (_, i) => ({
      name: 'storage-' + i, labels, values: [1e12 + i, 1e12 + i + 1, 1e12 + i + 2],
    })) });
    const svg = await officePreview(parts[0], 1184, 370, colors);
    const ticks = Array.from(svg.matchAll(/>(-?[\d.]+E\+[\d]+)</g), m => m[1]);
    expect(ticks.length).toBeGreaterThan(2);
    expect(new Set(ticks).size).toBe(ticks.length);
    const unit = textPosition(svg, 'B');
    for (const label of ticks) {
      expect(textPosition(svg, label).x - measure(label, 14)).toBeGreaterThan(unit.x + 6);
    }
  });

  it('keeps every displayed value for six compact categories that qualify for the summary', async () => {
    const values = [4, 8, 11, 13, 17, 19];
    const svg = await officePreview({ kind: 'bar', unit: 's',
      data: [{ name: 'Delay', labels: values.map(n => 'id-' + n), values }] }, 536, 216, colors);
    for (const value of values) expect(svg).toContain('>' + value + '<');
  });

  it('escapes oversized captions, units and ordinary labels without accepting external paint servers or raw markup', async () => {
    const name = '<image href="x"/>' + 'NODE-'.repeat(38) + 'END';
    const parts = splitOfficeChart({ kind: 'bar', unit: '<script>', horizontal: true,
      data: [{ name: 'Group', labels: [name, '<foreignObject>'], values: [124, 32] }] });
    const svgs = await Promise.all(parts.map(c => officePreview(c, 1184, 370, ['url(https://example.invalid)'])));
    const svg = svgs.join('');
    expect(svg).not.toMatch(/<(?:image|foreignObject|script|a)\b|<[^>]*\s(?:xlink:)?href=|example\.invalid/i);
    expect(svg).toContain('&lt;image href=&quot;x&quot;/&gt;');
    expect(svg).toContain('&lt;foreignObject&gt;');
    expect(svg).toContain('&lt;script&gt;');
    expect(svg).toContain('END</text>');
  });
});
