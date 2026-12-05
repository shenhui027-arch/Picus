import * as Primitive from '@radix-ui/react-tabs';
import { forwardRef, useCallback, useEffect, useRef, useState, type ComponentProps, type CSSProperties } from 'react';
import { cx } from './cx';

export const Tabs = Primitive.Root;

/** Underlined tabs, the same look as the device-type strip on the list pages, with edge fade masks on horizontal overflow. */
export const TabsList = forwardRef<HTMLDivElement, ComponentProps<typeof Primitive.List>>(
  function TabsList({ className, style, onScroll, ...props }, forwardedRef) {
    const innerRef = useRef<HTMLDivElement | null>(null);
    const [fadeEdges, setFadeEdges] = useState<{ left: boolean; right: boolean }>({ left: false, right: false });

    const updateFade = useCallback(() => {
      const el = innerRef.current;
      if (!el) return;
      const left = el.scrollLeft > 2;
      const right = el.scrollWidth - el.clientWidth - el.scrollLeft > 2;
      setFadeEdges(prev => (prev.left === left && prev.right === right ? prev : { left, right }));
    }, []);

    useEffect(() => {
      updateFade();
    });

    useEffect(() => {
      const el = innerRef.current;
      if (!el || typeof ResizeObserver === 'undefined') return;
      const observer = new ResizeObserver(updateFade);
      observer.observe(el);
      return () => observer.disconnect();
    }, [updateFade]);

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
          updateFade();
          onScroll?.(event);
        }}
        style={mergedStyle}
        className={cx('flex gap-1 overflow-x-auto overflow-y-hidden border-b border-line [scrollbar-width:none] [&::-webkit-scrollbar]:hidden', className)}
      />
    );
  },
);

export function TabsTrigger({ className, ...props }: ComponentProps<typeof Primitive.Trigger>) {
  return (
    <Primitive.Trigger
      {...props}
      className={cx(
        'motion-fast inline-flex min-h-[34px] shrink-0 items-center gap-1.5 whitespace-nowrap rounded-t-md border-b-2 border-transparent px-3 text-muted transition-colors hover:text-fg focus-visible:-outline-offset-2 disabled:cursor-not-allowed disabled:opacity-60 data-[state=active]:border-accent-fg data-[state=active]:font-semibold data-[state=active]:text-fg',
        className,
      )}
    />
  );
}

export function TabsContent({ className, ...props }: ComponentProps<typeof Primitive.Content>) {
  return <Primitive.Content {...props} className={cx('pt-4', className)} />;
}
