import { useCallback, useEffect, useRef, useState, type ReactNode } from 'react';
import { cx } from './cx';

/** `fill`: on a wide screen the panel takes its cell's height (a one-screen overview); below that it is capped like `md`. */
export type PanelHeight = 'xs' | 'sm' | 'md' | 'lg' | 'fill';
export type PanelHeightBreak = 'always' | 'sm' | 'md' | 'lg' | 'xl' | 'cq-md' | 'cq-lg' | 'max';

const heightClasses: Record<Exclude<PanelHeight, 'fill'>, Record<PanelHeightBreak, string>> = {
  xs: {
    always: 'h-[240px]',
    sm: 'max-h-[240px] sm:h-[240px]',
    md: 'max-h-[240px] md:h-[240px]',
    lg: 'max-h-[240px] lg:h-[240px]',
    xl: 'max-h-[240px] xl:h-[240px]',
    'cq-md': 'max-h-[240px] @[680px]:h-[240px]',
    'cq-lg': 'max-h-[240px] @[1100px]:h-[240px]',
    max: 'max-h-[240px]',
  },
  sm: {
    always: 'h-[288px]',
    sm: 'max-h-[288px] sm:h-[288px]',
    md: 'max-h-[288px] md:h-[288px]',
    lg: 'max-h-[288px] lg:h-[288px]',
    xl: 'max-h-[288px] xl:h-[288px]',
    'cq-md': 'max-h-[288px] @[680px]:h-[288px]',
    'cq-lg': 'max-h-[288px] @[1100px]:h-[288px]',
    max: 'max-h-[288px]',
  },
  md: {
    always: 'h-[360px]',
    sm: 'max-h-[360px] sm:h-[360px]',
    md: 'max-h-[360px] md:h-[360px]',
    lg: 'max-h-[360px] lg:h-[360px]',
    xl: 'max-h-[360px] xl:h-[360px]',
    'cq-md': 'max-h-[360px] @[680px]:h-[360px]',
    'cq-lg': 'max-h-[360px] @[1100px]:h-[360px]',
    max: 'max-h-[360px]',
  },
  lg: {
    always: 'h-[416px]',
    sm: 'max-h-[416px] sm:h-[416px]',
    md: 'max-h-[416px] md:h-[416px]',
    lg: 'max-h-[416px] lg:h-[416px]',
    xl: 'max-h-[416px] xl:h-[416px]',
    'cq-md': 'max-h-[416px] @[680px]:h-[416px]',
    'cq-lg': 'max-h-[416px] @[1100px]:h-[416px]',
    max: 'max-h-[416px]',
  },
};

/** Returns static Tailwind classes for a fixed-height or max-height scrollable panel tier. */
export function panelHeightClass(height: PanelHeight, at: PanelHeightBreak = 'always'): string {
  if (height === 'fill') return 'max-h-[360px] xl:h-full xl:max-h-none';
  return heightClasses[height][at];
}

const fadeSurface: Record<'panel' | 'sidebar' | 'bg', string> = {
  panel: 'from-panel via-panel/75',
  sidebar: 'from-sidebar via-sidebar/75',
  bg: 'from-bg via-bg/75',
};

/**
 * Scrollable container with thin scrollbar and a bottom gradient fade while more content lies below.
 * Only overflowing cards own the wheel at both edges. Short cards leave page scrolling alone.
 */
export function ScrollFade({
  children,
  className,
  contentClassName,
  surface = 'panel',
}: {
  children: ReactNode;
  className?: string;
  contentClassName?: string;
  surface?: 'panel' | 'sidebar' | 'bg';
}) {
  const scrollerRef = useRef<HTMLDivElement>(null);
  const contentRef = useRef<HTMLDivElement>(null);
  const [hasMoreBelow, setHasMoreBelow] = useState(false);
  const [overflows, setOverflows] = useState(false);

  const checkOverflow = useCallback(() => {
    const el = scrollerRef.current;
    if (!el) return;
    const range = el.scrollHeight - el.clientHeight;
    setOverflows(range > 0);
    setHasMoreBelow(range - el.scrollTop > 4);
  }, []);

  useEffect(() => {
    checkOverflow();
  });

  useEffect(() => {
    const scroller = scrollerRef.current;
    const content = contentRef.current;
    if (!scroller || typeof ResizeObserver === 'undefined') return;
    const observer = new ResizeObserver(checkOverflow);
    observer.observe(scroller);
    if (content) observer.observe(content);
    return () => observer.disconnect();
  }, [checkOverflow]);

  return (
    <div className={cx('relative flex min-h-0 flex-1 flex-col overflow-hidden', className)}>
      <div
        ref={scrollerRef}
        onScroll={checkOverflow}
        className={cx('ui-scroll flex min-h-0 flex-1 flex-col overflow-y-auto', surface === 'panel' && overflows && 'overscroll-y-contain')}
      >
        <div ref={contentRef} className={cx('flex min-h-full flex-col', contentClassName)}>
          {children}
        </div>
      </div>
      <div
        aria-hidden
        className={cx(
          'pointer-events-none absolute inset-x-0 bottom-0 h-8 bg-linear-to-t to-transparent motion-fast transition-opacity',
          fadeSurface[surface],
          hasMoreBelow ? 'opacity-100' : 'opacity-0',
        )}
      />
    </div>
  );
}
