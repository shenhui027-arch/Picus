import * as Primitive from '@radix-ui/react-popover';
import type { ComponentProps } from 'react';
import { cx } from './cx';

export const Popover = Primitive.Root;
export const PopoverTrigger = Primitive.Trigger;

/** A small floating panel for a few controls (a filter, a quick form); for anything bigger use a Dialog. */
export function PopoverContent({ className, ...props }: ComponentProps<typeof Primitive.Content>) {
  return (
    <Primitive.Portal>
      <Primitive.Content
        align="start"
        sideOffset={6}
        collisionPadding={8}
        {...props}
        className={cx('ui-pop z-50 w-72 rounded-lg border border-line-strong bg-panel p-3 text-[13px] shadow-xl shadow-black/50', className)}
      />
    </Primitive.Portal>
  );
}
