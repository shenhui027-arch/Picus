import * as Primitive from '@radix-ui/react-select';
import { Check, ChevronDown } from 'lucide-react';
import type { ComponentProps } from 'react';
import { useTranslation } from 'react-i18next';
import { cx } from './cx';

export const Select = Primitive.Root;

/** The closed control. Give it the Field's `id` / aria props, like an Input. */
export function SelectTrigger({ className, children, ...props }: ComponentProps<typeof Primitive.Trigger>) {
  return (
    <Primitive.Trigger
      {...props}
      className={cx(
        'motion-fast inline-flex h-8 w-full items-center justify-between gap-2 rounded-lg border border-line-strong bg-bg px-2.5 text-left text-[13px] text-fg transition-colors hover:border-dim focus-visible:border-accent-fg disabled:cursor-not-allowed disabled:opacity-60 aria-invalid:border-bad data-[placeholder]:text-dim [&>span]:min-w-0 [&>span]:truncate',
        className,
      )}
    >
      {children}
      <Primitive.Icon asChild><ChevronDown size={14} aria-hidden className="shrink-0 text-muted" /></Primitive.Icon>
    </Primitive.Trigger>
  );
}

export function SelectValue({ placeholder, ...props }: ComponentProps<typeof Primitive.Value>) {
  const { t } = useTranslation('ui');
  return <Primitive.Value {...props} placeholder={placeholder ?? t('select.placeholder')} />;
}

export function SelectContent({ className, children, ...props }: ComponentProps<typeof Primitive.Content>) {
  return (
    <Primitive.Portal>
      <Primitive.Content
        position="popper"
        sideOffset={4}
        {...props}
        className={cx('ui-pop z-50 max-h-[min(320px,var(--radix-select-content-available-height))] min-w-[var(--radix-select-trigger-width)] overflow-hidden rounded-lg border border-line-strong bg-panel shadow-xl shadow-black/50', className)}
      >
        <Primitive.Viewport className="p-1">{children}</Primitive.Viewport>
      </Primitive.Content>
    </Primitive.Portal>
  );
}

export function SelectItem({ className, children, ...props }: ComponentProps<typeof Primitive.Item>) {
  return (
    <Primitive.Item
      {...props}
      className={cx('relative flex h-8 cursor-default select-none items-center rounded-md pl-7 pr-2.5 text-[13px] text-fg ui-item data-[disabled]:opacity-50 data-[highlighted]:bg-panel-2', className)}
    >
      <Primitive.ItemIndicator className="absolute left-2 inline-flex"><Check size={14} aria-hidden className="text-accent-fg" /></Primitive.ItemIndicator>
      <Primitive.ItemText>{children}</Primitive.ItemText>
    </Primitive.Item>
  );
}

/** Items under a heading, such as the models of one provider. */
export const SelectGroup = Primitive.Group;

export function SelectLabel({ className, ...props }: ComponentProps<typeof Primitive.Label>) {
  return <Primitive.Label {...props} className={cx('truncate px-2.5 pb-1 pt-2 text-xs text-dim', className)} />;
}

export function SelectSeparator({ className, ...props }: ComponentProps<typeof Primitive.Separator>) {
  return <Primitive.Separator {...props} className={cx('-mx-1 my-1 h-px bg-line', className)} />;
}
