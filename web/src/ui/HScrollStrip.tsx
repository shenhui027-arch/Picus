import { forwardRef, type ComponentPropsWithoutRef } from 'react';
import { cx } from './cx';
import { useHorizontalFade } from './useHorizontalFade';

export interface HScrollStripProps extends ComponentPropsWithoutRef<'div'> {
  /** Edge fade width in pixels on overflowing sides. */
  fadeSize?: number;
}

/**
 * Horizontal snap-scroll strip for compact KPI or module card rows on narrow viewports.
 * Hides native scrollbars and applies subtle edge fades only when more items lie off-screen.
 */
export const HScrollStrip = forwardRef<HTMLDivElement, HScrollStripProps>(
  function HScrollStrip({ className, style, fadeSize = 24, children, ...props }, forwardedRef) {
    const fade = useHorizontalFade(forwardedRef, children, fadeSize, style);
    return (
      <div
        role={props['aria-label'] || props['aria-labelledby'] ? 'region' : undefined}
        {...props}
        ref={fade.ref}
        style={fade.style}
        className={cx(
          // Keep absolutely positioned content (including sr-only labels) in the strip's scroll area.
          'relative flex gap-2.5 overflow-x-auto snap-x snap-mandatory [scrollbar-width:none] [&::-webkit-scrollbar]:hidden',
          className,
        )}
      >
        {children}
      </div>
    );
  },
);
