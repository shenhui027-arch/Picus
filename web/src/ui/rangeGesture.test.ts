import { expect, it, vi } from 'vitest';
import { bindRangeGesture } from './rangeGesture';

it('opts in only horizontal touch drags, preserving taps, native vertical panning and cancellation', () => {
  const doc = new EventTarget();
  const host = Object.assign(new EventTarget(), { hasPointerCapture: () => false, setPointerCapture: vi.fn() });
  const move = vi.fn(() => true);
  const finish = vi.fn();
  const start = vi.fn(() => ({ move, finish }));
  const pointer = (type: string, x: number, y: number) => {
    const event = Object.assign(new Event(type, { cancelable: true }), {
      isPrimary: true, pointerType: 'touch', pointerId: 1, button: 0, buttons: 1, clientX: x, clientY: y,
    });
    (type === 'pointerdown' ? host : doc).dispatchEvent(event);
    expect(event.defaultPrevented).toBe(false);
  };
  vi.stubGlobal('document', doc);
  vi.stubGlobal('window', Object.assign(new EventTarget(), { getSelection: () => null }));
  try {
    const detach = bindRangeGesture(host as unknown as HTMLElement, start);
    pointer('pointerdown', 0, 0);
    expect(start).not.toHaveBeenCalled();
    detach();
    const release = bindRangeGesture(host as unknown as HTMLElement, start, true);
    pointer('pointerdown', 0, 0);
    pointer('pointermove', 3, 2);
    pointer('pointerup', 3, 2);
    pointer('pointerdown', 0, 0);
    pointer('pointermove', 4, 15);
    pointer('pointermove', 20, 16);
    expect(move).not.toHaveBeenCalled();
    expect(finish).toHaveBeenLastCalledWith(null);
    expect(host.setPointerCapture).not.toHaveBeenCalled();
    pointer('pointerdown', 0, 0);
    pointer('pointermove', 18, 2);
    pointer('pointercancel', 20, 2);
    expect(host.setPointerCapture).toHaveBeenCalledOnce();
    expect(finish).toHaveBeenLastCalledWith(null);
    pointer('pointerdown', 5, 5);
    pointer('pointermove', 22, 9);
    pointer('pointerup', 25, 10);
    expect(move).toHaveBeenCalledTimes(2);
    expect(finish).toHaveBeenLastCalledWith(expect.objectContaining({ clientX: 25, clientY: 10 }));
    release();
  } finally {
    vi.unstubAllGlobals();
  }
});
