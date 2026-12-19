import { forwardRef, useCallback, useEffect, useRef, useState, type ComponentPropsWithoutRef, type CSSProperties } from 'react';
import { cx } from './cx';

export interface HScrollStripProps extends ComponentPropsWithoutRef<'div'> {
  /** Edge fade width in pixels on overflowing sides. */
  fadeSize?: number;
}

/**
 * Horizontal snap-scroll strip for compact KPI or module card rows on narrow viewports.
 * Hides native scrollbars and applies subtle edge fades only when more items lie off-screen.
 */
export const HScrollStrip = forwardRef<HTMLDivElement, HScrollStripProps>(
  function HScrollStrip({ className, style, onScroll, fadeSize = 24, children, ...props }, forwardedRef) {
    const innerRef = useRef<HTMLDivElement | null>(null);
    const rafRef = useRef<number | null>(null);
    const [fadeEdges, setFadeEdges] = useState<{ left: boolean; right: boolean }>({ left: false, right: false });

    const updateFade = useCallback(() => {
      const el = innerRef.current;
      if (!el) return;
      const left = el.scrollLeft > 2;
      const right = el.scrollWidth - el.clientWidth - el.scrollLeft > 2;
      setFadeEdges(prev => (prev.left === left && prev.right === right ? prev : { left, right }));
    }, []);

    const scheduleFade = useCallback(() => {
      if (rafRef.current !== null) return;
      rafRef.current = window.requestAnimationFrame(() => {
        rafRef.current = null;
        updateFade();
      });
    }, [updateFade]);

    useEffect(() => {
      scheduleFade();
    }, [children, scheduleFade]);

    useEffect(() => {
      const el = innerRef.current;
      if (!el || typeof ResizeObserver === 'undefined') {
        return () => {
          if (rafRef.current !== null) {
            window.cancelAnimationFrame(rafRef.current);
            rafRef.current = null;
          }
        };
      }
      const observer = new ResizeObserver(scheduleFade);
      observer.observe(el);
      return () => {
        observer.disconnect();
        if (rafRef.current !== null) {
          window.cancelAnimationFrame(rafRef.current);
          rafRef.current = null;
        }
      };
    }, [scheduleFade]);

    const maskGradient =
      fadeEdges.left && fadeEdges.right
        ? `linear-gradient(to right, transparent, black ${fadeSize}px, black calc(100% - ${fadeSize}px), transparent)`
        : fadeEdges.left
          ? `linear-gradient(to right, transparent, black ${fadeSize}px)`
          : fadeEdges.right
            ? `linear-gradient(to right, black calc(100% - ${fadeSize}px), transparent)`
            : undefined;

    const mergedStyle: CSSProperties | undefined = maskGradient
      ? { ...style, maskImage: maskGradient, WebkitMaskImage: maskGradient }
      : style;

    return (
      <div
        role={props['aria-label'] || props['aria-labelledby'] ? 'region' : undefined}
        {...props}
        ref={node => {
          innerRef.current = node;
          if (typeof forwardedRef === 'function') forwardedRef(node);
          else if (forwardedRef) forwardedRef.current = node;
        }}
        onScroll={event => {
          scheduleFade();
          onScroll?.(event);
        }}
        style={mergedStyle}
        className={cx(
          'flex gap-2.5 overflow-x-auto snap-x snap-mandatory [scrollbar-width:none] [&::-webkit-scrollbar]:hidden',
          className,
        )}
      >
        {children}
      </div>
    );
  },
);
