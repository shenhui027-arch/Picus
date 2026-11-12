import * as Primitive from '@radix-ui/react-tooltip';
import type { ReactNode } from 'react';

/** Mount once near the app root so tooltips share one open delay. */
export function TooltipProvider({ children }: { children: ReactNode }) {
  return <Primitive.Provider delayDuration={300} skipDelayDuration={200}>{children}</Primitive.Provider>;
}

/** A short label for a control that has no visible text. `children` must be a single element that takes a ref (a button, a link). */
export function Tooltip({ content, side = 'top', children }: { content: ReactNode; side?: 'top' | 'right' | 'bottom' | 'left'; children: ReactNode }) {
  return (
    <Primitive.Root>
      <Primitive.Trigger asChild>{children}</Primitive.Trigger>
      <Primitive.Portal>
        <Primitive.Content side={side} sideOffset={6} collisionPadding={8} className="ui-pop z-50 max-w-[280px] rounded-md border border-line-strong bg-panel-2 px-2 py-1 text-xs leading-4 text-fg shadow-lg shadow-black/50">
          {content}
        </Primitive.Content>
      </Primitive.Portal>
    </Primitive.Root>
  );
}
