import * as Primitive from '@radix-ui/react-tooltip';
import { useState, type ReactNode } from 'react';

/** Mount once near the app root so tooltips share one open delay. */
export function TooltipProvider({ children }: { children: ReactNode }) {
  return <Primitive.Provider delayDuration={300} skipDelayDuration={200}>{children}</Primitive.Provider>;
}

/**
 * A short label for a control that has no visible text. `children` must be a single element that takes a ref (a button, a link).
 * `disabled` keeps it closed while the control's own text is showing (a folded sidebar's entries).
 */
export function Tooltip({ content, side = 'top', sideOffset = 6, disabled, children }: { content: ReactNode; side?: 'top' | 'right' | 'bottom' | 'left'; sideOffset?: number; disabled?: boolean; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  return (
    <Primitive.Root open={open && !disabled} onOpenChange={setOpen}>
      <Primitive.Trigger asChild>{children}</Primitive.Trigger>
      <Primitive.Portal>
        <Primitive.Content side={side} sideOffset={sideOffset} collisionPadding={8} className="ui-pop z-50 max-w-[min(300px,calc(100vw-1rem))] rounded-md border border-line-strong bg-float px-2.5 py-1.5 text-xs leading-[18px] text-fg shadow-float">
          {content}
        </Primitive.Content>
      </Primitive.Portal>
    </Primitive.Root>
  );
}
