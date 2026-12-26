import { expect, it, vi } from 'vitest';
import { observeHorizontalFade } from './useHorizontalFade';

it('fades only clipped edges on mount, scroll and resize, and cancels pending work on detach', () => {
  const strip = Object.assign(new EventTarget(), { scrollWidth: 300, clientWidth: 100, scrollLeft: 0 });
  let paint!: FrameRequestCallback;
  let resize!: () => void;
  const frame = vi.fn((callback: FrameRequestCallback) => { paint = callback; return 0; });
  const cancel = vi.fn();
  const observe = vi.fn();
  const disconnect = vi.fn();
  vi.stubGlobal('requestAnimationFrame', frame);
  vi.stubGlobal('cancelAnimationFrame', cancel);
  vi.stubGlobal('ResizeObserver', class {
    constructor(callback: () => void) { resize = callback; }
    observe = observe;
    disconnect = disconnect;
  });
  try {
    const mask = vi.fn();
    const tracker = observeHorizontalFade(strip as HTMLElement, 28, mask);
    expect(observe).toHaveBeenCalledWith(strip);
    paint(0);
    expect(mask).toHaveBeenLastCalledWith('linear-gradient(to right, black calc(100% - 28px), transparent)');
    strip.scrollLeft = 40;
    strip.dispatchEvent(new Event('scroll'));
    resize();
    expect(frame).toHaveBeenCalledTimes(2);
    paint(16);
    expect(mask).toHaveBeenLastCalledWith('linear-gradient(to right, transparent, black 28px, black calc(100% - 28px), transparent)');
    strip.scrollLeft = 198;
    strip.dispatchEvent(new Event('scroll'));
    paint(32);
    expect(mask).toHaveBeenLastCalledWith('linear-gradient(to right, transparent, black 28px)');
    strip.scrollLeft = 0;
    strip.clientWidth = 300;
    resize();
    paint(48);
    expect(mask).toHaveBeenLastCalledWith(undefined);

    tracker.schedule();
    tracker.disconnect();
    expect(disconnect).toHaveBeenCalledOnce();
    expect(cancel).toHaveBeenCalledWith(0);
    strip.dispatchEvent(new Event('scroll'));
    expect(frame).toHaveBeenCalledTimes(5);
  } finally {
    vi.unstubAllGlobals();
  }
});
