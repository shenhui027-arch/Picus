import { expect, it, vi } from 'vitest';
import { exportPanel } from './exportPanel';

vi.mock('../../i18n', () => ({ default: { language: 'en' } }));

it('rasterizes a single chart panel at 2x and at least 1920 px wide', async () => {
  const drawImage = vi.fn();
  const canvas = {
    width: 0,
    height: 0,
    getContext: () => ({
      measureText: (text: string) => ({ width: text.length * 7 }),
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
