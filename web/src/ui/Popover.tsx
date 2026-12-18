import * as Primitive from '@radix-ui/react-popover';
import type { ComponentProps } from 'react';
import { cx } from './cx';

export const Popover = Primitive.Root;
export const PopoverTrigger = Primitive.Trigger;

/** A small floating panel for a few controls (a filter, a quick form); for anything bigger use a Dialog. */
export function PopoverContent({ className, overflow, ...props }: ComponentProps<typeof Primitive.Content> & { overflow?: 'auto' | 'visible' }) {
  return (
    <Primitive.Portal>
      <Primitive.Content
        align="start"
        sideOffset={6}
        collisionPadding={8}
        data-overflow={overflow}
        {...props}
        className={cx('ui-pop ui-surface-float ui-popover z-50', className)}
      />
    </Primitive.Portal>
  );
}
