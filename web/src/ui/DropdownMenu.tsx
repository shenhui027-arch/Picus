import * as Primitive from '@radix-ui/react-dropdown-menu';
import { Check } from 'lucide-react';
import type { ComponentProps } from 'react';
import { cx } from './cx';

export const DropdownMenu = Primitive.Root;
export const DropdownMenuTrigger = Primitive.Trigger;
export const DropdownMenuRadioGroup = Primitive.RadioGroup;

const itemBase = 'ui-item ui-menu-item gap-2.5 px-2.5';

/** Opens below its trigger, aligned to the trigger's right edge: menus here mostly sit at the end of a row or a header. */
export function DropdownMenuContent({ className, ...props }: ComponentProps<typeof Primitive.Content>) {
  return (
    <Primitive.Portal>
      <Primitive.Content
        align="end"
        sideOffset={6}
        collisionPadding={8}
        {...props}
        className={cx('ui-pop ui-surface-float z-50 max-h-[var(--radix-dropdown-menu-content-available-height)] min-w-40 max-w-[calc(100vw-1rem)] overflow-y-auto overscroll-contain p-1', className)}
      />
    </Primitive.Portal>
  );
}

/** `tone="danger"` for the destructive entry (delete, remove); it still needs a confirmation step. */
export function DropdownMenuItem({ tone, className, ...props }: ComponentProps<typeof Primitive.Item> & { tone?: 'danger' }) {
  return <Primitive.Item {...props} className={cx(itemBase, tone === 'danger' ? 'text-bad-text data-[highlighted]:bg-bad-soft' : 'text-fg', className)} />;
}

export function DropdownMenuRadioItem({ className, children, ...props }: ComponentProps<typeof Primitive.RadioItem>) {
  return (
    <Primitive.RadioItem {...props} className={cx(itemBase, 'pl-8', className)}>
      <Primitive.ItemIndicator className="absolute left-2.5 inline-flex"><Check size={14} aria-hidden className="text-accent-fg" /></Primitive.ItemIndicator>
      {children}
    </Primitive.RadioItem>
  );
}

export function DropdownMenuLabel({ className, ...props }: ComponentProps<typeof Primitive.Label>) {
  return <Primitive.Label {...props} className={cx('px-2.5 pb-1 pt-2 text-xs font-medium text-dim', className)} />;
}

export function DropdownMenuSeparator({ className, ...props }: ComponentProps<typeof Primitive.Separator>) {
  return <Primitive.Separator {...props} className={cx('mx-1 my-1 h-px bg-line-strong/65', className)} />;
}
