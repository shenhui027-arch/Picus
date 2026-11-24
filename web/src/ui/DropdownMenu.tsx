import * as Primitive from '@radix-ui/react-dropdown-menu';
import { Check } from 'lucide-react';
import type { ComponentProps } from 'react';
import { cx } from './cx';

export const DropdownMenu = Primitive.Root;
export const DropdownMenuTrigger = Primitive.Trigger;
export const DropdownMenuRadioGroup = Primitive.RadioGroup;

const itemBase = 'ui-item relative flex min-h-8 py-1.5 cursor-default select-none items-center gap-2 rounded-md px-2.5 text-[13px] data-[disabled]:pointer-events-none data-[disabled]:opacity-50';

/** Opens below its trigger, aligned to the trigger's right edge: menus here mostly sit at the end of a row or a header. */
export function DropdownMenuContent({ className, ...props }: ComponentProps<typeof Primitive.Content>) {
  return (
    <Primitive.Portal>
      <Primitive.Content
        align="end"
        sideOffset={4}
        collisionPadding={8}
        {...props}
        className={cx('ui-pop z-50 min-w-40 overflow-hidden rounded-lg border border-line-strong bg-panel p-1 shadow-xl shadow-black/50', className)}
      />
    </Primitive.Portal>
  );
}

/** `tone="danger"` for the destructive entry (delete, remove); it still needs a confirmation step. */
export function DropdownMenuItem({ tone, className, ...props }: ComponentProps<typeof Primitive.Item> & { tone?: 'danger' }) {
  return <Primitive.Item {...props} className={cx(itemBase, tone === 'danger' ? 'text-bad-text data-[highlighted]:bg-bad-soft' : 'text-fg data-[highlighted]:bg-panel-2', className)} />;
}

export function DropdownMenuRadioItem({ className, children, ...props }: ComponentProps<typeof Primitive.RadioItem>) {
  return (
    <Primitive.RadioItem {...props} className={cx(itemBase, 'pl-7 text-fg data-[highlighted]:bg-panel-2', className)}>
      <Primitive.ItemIndicator className="absolute left-2 inline-flex"><Check size={14} aria-hidden className="text-accent-fg" /></Primitive.ItemIndicator>
      {children}
    </Primitive.RadioItem>
  );
}

export function DropdownMenuLabel({ className, ...props }: ComponentProps<typeof Primitive.Label>) {
  return <Primitive.Label {...props} className={cx('px-2.5 py-1.5 text-xs text-dim', className)} />;
}

export function DropdownMenuSeparator({ className, ...props }: ComponentProps<typeof Primitive.Separator>) {
  return <Primitive.Separator {...props} className={cx('-mx-1 my-1 h-px bg-line', className)} />;
}
