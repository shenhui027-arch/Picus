import { expect, it, vi } from 'vitest';
import { escapeXml } from '../../lib/format';
import { exportPanel } from './exportPanel';
import { REPORT_PALETTE } from './layoutTokens';

vi.mock('../../i18n', () => ({ default: { language: 'en' } }));

it('rasterizes a single chart panel at 2x and at least 1920 px wide', async () => {
  const drawImage = vi.fn();
  const canvas = {
    width: 0,
    height: 0,
    getContext: () => ({
      measureText: (text: string) => ({ width: text.length * 7, actualBoundingBoxRight: text.length * 7 }),
      fillRect: vi.fn(),
      drawImage,
    }),
    toBlob: vi.fn((encode: (blob: Blob) => void) => encode(new Blob())),
  };
  const link = { href: '', download: '', click: vi.fn(), remove: vi.fn() };
  class LoadedImage {
    onload?: () => void;
    set src(_url: string) {
      this.onload?.();
    }
  }
  vi.stubGlobal('Image', LoadedImage);
  vi.stubGlobal('document', {
    createElement: (tag: string) => tag === 'canvas' ? canvas : link,
    body: { appendChild: vi.fn() },
  });
  vi.stubGlobal('window', { setTimeout: vi.fn() });
  const createObjectURL = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:panel');

  try {
    const outcome = await exportPanel({
      key: 'requests', type: 'chart', width: 'full', state: 'ok',
      data: { kind: 'bar', categories: [{ label: 'Checkout API', value: 42 }] },
    }, null, 'png-2x', { timezone: 'UTC' }, {
      title: 'Checkout health',
      resolveSliceLabel: (key, fallback) => fallback ?? key ?? '',
      legendLabels: { series: 'Series', last: 'Last', peak: 'Peak', avg: 'Average' },
    });

    expect(canvas.width).toBeGreaterThanOrEqual(1920);
    expect(canvas.width / canvas.height).toBe(16 / 9);
    expect(drawImage).toHaveBeenCalledWith(expect.any(LoadedImage), 0, 0, canvas.width, canvas.height);
    expect(canvas.toBlob).toHaveBeenCalledWith(expect.any(Function), 'image/png');
    expect(outcome).toBe('downloaded');
    expect(link.download).toBe('Checkout-health-2x.png');
    expect(link.click).toHaveBeenCalledOnce();
  } finally {
    createObjectURL.mockRestore();
    vi.unstubAllGlobals();
  }
});

it.each([
  { title: '报告图表'.repeat(12), glyphWidth: 20, truncated: true },
  { title: '報告圖表'.repeat(12), glyphWidth: 20, truncated: true },
  { title: 'Max Rate'.repeat(6), glyphWidth: 12, truncated: false },
])('fits the 48-character chart title $title within the exported SVG', async ({ title, glyphWidth, truncated }) => {
  // The mock shares one context across canvases. Capture the font when each
  // string is measured, before the next line changes it.
  const measured = new Map<string, { font: string; width: number }>();
  const ctx = {
    font: '',
    measureText(text: string) {
      const width = Array.from(text).length * (this.font.startsWith('11px ') ? 6 : glyphWidth);
      measured.set(text, { font: this.font, width });
      return { width, actualBoundingBoxRight: width };
    },
  };
  const sourceSummary = 'AI example · Unverified · Shown 8/10';
  const link = { click: vi.fn(), remove: vi.fn() };
  vi.stubGlobal('document', {
    createElement: (tag: string) => tag === 'canvas' ? { getContext: () => ctx } : link,
    body: { appendChild: vi.fn() },
  });
  vi.stubGlobal('window', { setTimeout: vi.fn() });
  const createObjectURL = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:panel-title');

  try {
    await exportPanel({
      key: 'title', type: 'chart', width: 'full', state: 'ok',
      data: { kind: 'bar', categories: [{ label: 'Test', value: 1 }] },
    }, null, 'svg', { timezone: 'UTC', sourceSummary }, {
      title,
      resolveSliceLabel: (key, fallback) => fallback ?? key ?? '',
      legendLabels: { series: 'Series', last: 'Last', peak: 'Peak', avg: 'Average' },
    });

    const output = createObjectURL.mock.calls[0][0];
    expect(output).toBeInstanceOf(Blob);
    const svg = await (output as Blob).text();
    const heading = svg.match(/<text x="(\d+)" y="54"[^>]* font-size="(\d+)" font-weight="(\d+)" font-family="([^"]+)">([^<]+)<\/text>/);
    expect(heading).not.toBeNull();
    const [, left, size, weight, family, rendered] = heading!;
    expect(family).toBe(escapeXml(REPORT_PALETTE.fontSans));
    const titleFont = `${weight} ${size}px ${REPORT_PALETTE.fontSans}`;
    expect(measured.get(title)?.font).toBe(titleFont);
    expect(measured.get(rendered)?.font).toBe(titleFont);
    expect(measured.get(rendered)?.width).toBeLessThanOrEqual(960 - Number(left) * 2);
    const source = svg.match(/<text x="\d+" y="526" text-anchor="end"[^>]* font-size="(\d+)" font-family="([^"]+)">([^<]+)<\/text>/);
    expect(source).not.toBeNull();
    const [, sourceSize, sourceFamily, footer] = source!;
    expect(footer).toContain(sourceSummary);
    expect(sourceFamily).toBe(family);
    expect(measured.get(footer)?.font).toBe(`${sourceSize}px ${REPORT_PALETTE.fontSans}`);
    if (truncated) {
      expect(rendered.endsWith('…')).toBe(true);
      expect(title.startsWith(rendered.slice(0, -1))).toBe(true);
    } else {
      expect(rendered).toBe(title);
    }
  } finally {
    createObjectURL.mockRestore();
    vi.unstubAllGlobals();
  }
});

it('localizes the exported summary without inventing a peak time for sample indices', async () => {
  vi.stubGlobal('document', {
    createElement: () => ({ getContext: () => null, click: vi.fn(), remove: vi.fn() }),
    body: { appendChild: vi.fn() },
  });
  vi.stubGlobal('window', { setTimeout: vi.fn() });
  const createObjectURL = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:panel-samples');
  try {
    await exportPanel({
      key: 'samples', type: 'chart', width: 'full', state: 'ok',
      data: { kind: 'line', time_x: false, series: [{ label: 'API', points: [[0, 1], [1, 7], [2, 0]] }] },
    }, null, 'svg', { timezone: 'UTC' }, {
      title: '樣本',
      resolveSliceLabel: (key, fallback) => fallback ?? key ?? '',
      legendLabels: { series: '序列', last: '最新', peak: '峰值', avg: '平均' },
    });
    const svg = await (createObjectURL.mock.calls[0][0] as Blob).text();
    expect(svg).toContain('API: 峰值 7 · 最新 0');
  } finally {
    createObjectURL.mockRestore();
    vi.unstubAllGlobals();
  }
});

it.each([
  { canvas: true, segmenter: true },
  { canvas: true, segmenter: false },
  { canvas: false, segmenter: true },
])('fits a full-width subtitle within the chart width (canvas $canvas, Intl.Segmenter $segmenter)', async ({ canvas, segmenter }) => {
  const subtitle = '峰值出现在结账服务'.repeat(12);
  const title = '报告图表'.repeat(12);
  // Full-width glyphs measure one font size wide.
  const ctx = {
    font: '',
    measureText(text: string) {
      const width = Array.from(text).length * Number.parseFloat(/([\d.]+)px/.exec(this.font)![1]);
      return { width, actualBoundingBoxRight: width };
    },
  };
  const link = { click: vi.fn(), remove: vi.fn() };
  vi.stubGlobal('document', {
    createElement: (tag: string) => tag === 'canvas' ? { getContext: () => canvas ? ctx : null } : link,
    body: { appendChild: vi.fn() },
  });
  vi.stubGlobal('window', { setTimeout: vi.fn() });
  const createObjectURL = vi.spyOn(URL, 'createObjectURL').mockReturnValue('blob:panel-subtitle');
  const Segmenter = Intl.Segmenter;
  if (!segmenter) Reflect.deleteProperty(Intl, 'Segmenter');

  try {
    await exportPanel({
      key: 'subtitle', type: 'chart', width: 'full', state: 'ok',
      data: { kind: 'bar', categories: [{ label: 'Test', value: 1 }], highlight: { text: subtitle } },
    }, null, 'svg', { timezone: 'UTC' }, {
      title,
      resolveSliceLabel: (key, fallback) => fallback ?? key ?? '',
      legendLabels: { series: 'Series', last: 'Last', peak: 'Peak', avg: 'Average' },
    });

    const svg = await (createObjectURL.mock.calls[0][0] as Blob).text();
    const line = svg.match(/<text x="(\d+)" y="72"[^>]* font-size="([\d.]+)"[^>]*>([^<]+)<\/text>/);
    expect(line).not.toBeNull();
    const [, left, size, rendered] = line!;
    expect(Array.from(rendered).length * Number(size)).toBeLessThanOrEqual(960 - Number(left) * 2);
    expect(rendered.endsWith('…')).toBe(true);
    expect(subtitle.startsWith(rendered.slice(0, -1))).toBe(true);
    const heading = svg.match(/<text x="\d+" y="54"[^>]*>([^<]+)<\/text>/);
    expect(Array.from(heading![1]).length * 20).toBeLessThanOrEqual(960 - Number(left) * 2);
  } finally {
    if (!segmenter) Object.defineProperty(Intl, 'Segmenter', { value: Segmenter, configurable: true, writable: true });
    createObjectURL.mockRestore();
    vi.unstubAllGlobals();
  }
});
