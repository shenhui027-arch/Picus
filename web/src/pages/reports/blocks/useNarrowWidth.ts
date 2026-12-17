import { useLayoutEffect, useState, type RefObject } from 'react';

export function useContainerWidth(ref: RefObject<HTMLElement | null>): number {
  const [width, setWidth] = useState(0);
  useLayoutEffect(() => {
    const el = ref.current;
    if (!el || typeof ResizeObserver === 'undefined') return;
    const update = (width: number) => setWidth(Math.floor(width));
    update(el.getBoundingClientRect().width);
    const observer = new ResizeObserver(entries => update(entries[0]?.contentRect.width ?? 0));
    observer.observe(el);
    return () => observer.disconnect();
  }, [ref]);
  return width;
}

export function useNarrowWidth(ref: RefObject<HTMLElement | null>, threshold: number): boolean {
  const width = useContainerWidth(ref);
  return width > 0 && width < threshold;
}
