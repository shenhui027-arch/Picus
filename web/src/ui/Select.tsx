import * as Primitive from '@radix-ui/react-select';
import { Check, ChevronDown } from 'lucide-react';
import type { ComponentProps } from 'react';
import { useTranslation } from 'react-i18next';
import type { ControlSize } from '../../packages/ui/src/controls.js';
import { cx } from './cx';

export const Select = Primitive.Root;

const sizeHeights: Record<ControlSize, string> = {
  xs: 'h-[calc(var(--control-height)-8px)]',
  sm: 'h-[calc(var(--control-height)-4px)]',
  md: 'h-[var(--control-height)]',
  lg: 'h-[calc(var(--control-height)+4px)]',
};

const sizePaddings: Record<ControlSize, string> = {
  xs: 'px-2',
  sm: 'px-2',
  md: 'px-2.5',
  lg: 'px-3',
};

const sizeText: Record<ControlSize, string> = {
  xs: 'text-xs leading-4',
  sm: 'text-[13px] leading-5',
  md: 'text-[13px] leading-5',
  lg: 'text-sm leading-5',
};

/**
 * Size and fill defaults a caller may replace. Class order does not decide which of two
 * Tailwind utilities wins, so a default the caller overrides is left out instead.
 */
export function triggerDefaultsFor(className: string | undefined, size: ControlSize = 'md') {
  const tokens = (className ?? '').split(/\s+/).filter(Boolean);
  const triggerDefaults: [RegExp, string][] = [
    [/^!?w-|^flex-1!?$/, 'w-full'],
    [/^!?h-/, sizeHeights[size]],
    [/^!?px-/, sizePaddings[size]],
    [/^!?bg-/, 'bg-field'],
  ];
  return triggerDefaults.filter(([pattern]) => !tokens.some(token => pattern.test(token))).map(([, value]) => value).join(' ');
}

/** The closed control. Give it the Field's `id` / aria props, like an Input. */
export function SelectTrigger({ className, size = 'md', children, ...props }: ComponentProps<typeof Primitive.Trigger> & { size?: ControlSize }) {
  return (
    <Primitive.Trigger
      {...props}
      className={cx(
        'motion-fast inline-flex items-center justify-between gap-2 min-w-0 rounded-[var(--picus-radius)] border border-line-strong text-left text-fg transition-colors hover:border-dim focus-visible:border-accent-fg disabled:cursor-not-allowed disabled:opacity-50 aria-invalid:border-bad data-[placeholder]:text-muted data-[state=open]:border-accent-fg [&>span]:min-w-0 [&>span]:truncate',
        sizeText[size],
        triggerDefaultsFor(className, size),
        className,
      )}
    >
      {children}
      <Primitive.Icon asChild><ChevronDown size={size === 'xs' ? 12 : 14} aria-hidden className="shrink-0 text-muted" /></Primitive.Icon>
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
