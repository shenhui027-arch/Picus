import * as Primitive from '@radix-ui/react-select';
import { Check, ChevronDown } from 'lucide-react';
import type { ComponentProps } from 'react';
import { useTranslation } from 'react-i18next';
import { cx } from './cx';

export const Select = Primitive.Root;

/** The closed control. Give it the Field's `id` / aria props, like an Input. */
/**
 * Size and fill defaults a caller may replace. Class order does not decide which of two
 * Tailwind utilities wins, so a default the caller overrides is left out instead.
 */
const triggerDefaults: [RegExp, string][] = [
  [/^!?w-|^flex-1!?$/, 'w-full'],
  [/^!?h-/, 'h-[var(--control-height)]'],
  [/^!?px-/, 'px-2.5'],
  [/^!?bg-/, 'bg-field'],
];

export function triggerDefaultsFor(className: string | undefined) {
  const tokens = (className ?? '').split(/\s+/).filter(Boolean);
  return triggerDefaults.filter(([pattern]) => !tokens.some(token => pattern.test(token))).map(([, value]) => value).join(' ');
}

export function SelectTrigger({ className, children, ...props }: ComponentProps<typeof Primitive.Trigger>) {
  return (
    <Primitive.Trigger
      {...props}
      className={cx(
        'motion-fast inline-flex items-center justify-between gap-2 min-w-0 rounded-[var(--picus-radius)] border border-line-strong text-left text-[13px] leading-5 text-fg transition-colors hover:border-dim focus-visible:border-accent-fg disabled:cursor-not-allowed disabled:opacity-60 aria-invalid:border-bad data-[placeholder]:text-muted data-[state=open]:border-accent-fg [&>span]:min-w-0 [&>span]:truncate',
        triggerDefaultsFor(className),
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
        sideOffset={6}
        collisionPadding={8}
        {...props}
        className={cx('ui-pop ui-surface-float z-50 max-h-[min(340px,var(--radix-select-content-available-height))] min-w-[var(--radix-select-trigger-width)] max-w-[calc(100vw-1rem)] overflow-hidden', className)}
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
      className={cx('ui-item ui-menu-item pl-8 pr-2.5', className)}
    >
      <Primitive.ItemIndicator className="absolute left-2.5 inline-flex"><Check size={14} aria-hidden className="text-accent-fg" /></Primitive.ItemIndicator>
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
  return <Primitive.Separator {...props} className={cx('mx-1 my-1 h-px bg-line-strong/65', className)} />;
}
