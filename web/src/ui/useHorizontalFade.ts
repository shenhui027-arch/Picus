import { useCallback, useEffect, useRef, useState, type CSSProperties, type ForwardedRef, type ReactNode } from 'react';

/** Measure once per frame, allowing for subpixel rounding at either end of the strip. */
export function observeHorizontalFade(element: HTMLElement, size: number, setMask: (mask?: string) => void) {
  let frame: number | undefined;
  function schedule() {
    if (frame !== undefined) return;
    frame = requestAnimationFrame(() => {
      frame = undefined;
      const { scrollLeft, scrollWidth, clientWidth } = element;
      const left = scrollLeft > 2;
      const right = scrollWidth - clientWidth - scrollLeft > 2;
      setMask(left && right
        ? `linear-gradient(to right, transparent, black ${size}px, black calc(100% - ${size}px), transparent)`
        : left
          ? `linear-gradient(to right, transparent, black ${size}px)`
          : right
            ? `linear-gradient(to right, black calc(100% - ${size}px), transparent)`
            : undefined);
    });
  }
  const observer = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(schedule);
  observer?.observe(element);
  element.addEventListener('scroll', schedule);
  schedule();
  return {
    schedule,
    disconnect() {
      observer?.disconnect();
      element.removeEventListener('scroll', schedule);
      if (frame !== undefined) cancelAnimationFrame(frame);
    },
  };
}

export function useHorizontalFade(forwardedRef: ForwardedRef<HTMLDivElement>, children: ReactNode, size: number, style?: CSSProperties) {
  const container = useRef<HTMLDivElement>(null);
  const refresh = useRef<() => void>(null);
  const [mask, setMask] = useState<string>();
  const ref = useCallback((node: HTMLDivElement | null) => {
    container.current = node;
    if (typeof forwardedRef === 'function') forwardedRef(node);
    else if (forwardedRef) forwardedRef.current = node;
  }, [forwardedRef]);

  useEffect(() => {
    if (!container.current) return;
    const tracker = observeHorizontalFade(container.current, size, setMask);
    refresh.current = tracker.schedule;
    return tracker.disconnect;
  }, [size]);
  useEffect(() => refresh.current?.(), [children]);

  return { container, ref, style: mask ? { ...style, maskImage: mask, WebkitMaskImage: mask } : style };
}
