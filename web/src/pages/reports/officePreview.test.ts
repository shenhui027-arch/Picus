import { describe, expect, it } from 'vitest';
import { splitOfficeChart } from './deckCharts';
import type { OfficeChart } from './exportPlan';
import { REPORT_PALETTE } from './layoutTokens';
import { officePreview } from './officePreview';

const colors = [...REPORT_PALETTE.series, REPORT_PALETTE.text, REPORT_PALETTE.muted].map(c => c.slice(1));

function textPosition(svg: string, label: string) {
  const node = Array.from(svg.matchAll(/<text\b([^>]*)>([^<]*)<\/text>/g)).find(([, , s]) => s === label);
  const coords = node?.[1].match(/translate\(([-.\d]+) ([-.\d]+)\)/);
  if (!coords) throw new Error('Missing visible chart label ' + label);
  return { x: Number(coords[1]), y: Number(coords[2]) };
}

describe('PowerPoint chart preview', () => {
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
