import * as Primitive from '@radix-ui/react-tabs';
import { forwardRef, useCallback, useEffect, useRef, useState, type ComponentProps, type CSSProperties } from 'react';
import { cx } from './cx';
import { anchorFor, useActiveIndicator } from './motion';

export const Tabs = Primitive.Root;

/** Underlined tabs, the same look as the device-type strip on the list pages, with edge fade masks on horizontal overflow. */
export const TabsList = forwardRef<HTMLDivElement, ComponentProps<typeof Primitive.List>>(
  function TabsList({ className, style, onScroll, children, ...props }, forwardedRef) {
    const innerRef = useRef<HTMLDivElement | null>(null);
    const rafRef = useRef<number | null>(null);
    const indicator = useActiveIndicator(innerRef, '[role="tab"][data-state="active"]', props['aria-label']);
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

    const fade = 28;
    const maskGradient =
      fadeEdges.left && fadeEdges.right
        ? `linear-gradient(to right, transparent, black ${fade}px, black calc(100% - ${fade}px), transparent)`
        : fadeEdges.left
          ? `linear-gradient(to right, transparent, black ${fade}px)`
          : fadeEdges.right
            ? `linear-gradient(to right, black calc(100% - ${fade}px), transparent)`
            : undefined;

    const mergedStyle: CSSProperties | undefined = maskGradient
      ? { ...style, maskImage: maskGradient, WebkitMaskImage: maskGradient }
      : style;

    return (
      <Primitive.List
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
        className={cx(anchorFor(className), 'flex gap-5 overflow-x-auto overflow-y-hidden border-b border-line [scrollbar-width:none] [&::-webkit-scrollbar]:hidden', className)}
      >
        {children}
        {/* The underline slides from the old tab to the new one instead of jumping. */}
        {indicator.box && (
          <span
            aria-hidden
            className={cx(
              'pointer-events-none absolute bottom-0 left-0 h-0.5 rounded-full bg-accent-fg',
              indicator.animate && 'motion-base transition-[transform,width]',
            )}
            style={{ transform: `translateX(${indicator.box.left}px)`, width: indicator.box.width }}
          />
        )}
      </Primitive.List>
    );
  },
);

export function TabsTrigger({ className, ...props }: ComponentProps<typeof Primitive.Trigger>) {
  return (
    <Primitive.Trigger
      {...props}
      className={cx(
        'motion-fast inline-flex min-h-[38px] shrink-0 items-center gap-1.5 whitespace-nowrap rounded-t-sm pb-1 text-[14px] font-medium leading-5 text-muted transition-colors hover:text-fg focus-visible:-outline-offset-2 disabled:cursor-not-allowed disabled:opacity-50 data-[state=active]:text-fg',
        className,
      )}
    />
  );
}

export function TabsContent({ className, ...props }: ComponentProps<typeof Primitive.Content>) {
  return <Primitive.Content {...props} className={cx('pt-4', className)} />;
}
