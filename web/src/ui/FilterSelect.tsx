import type { ComponentProps, ReactNode } from 'react';
import type { ControlSize } from '../../packages/ui/src/controls.js';
import { cx } from './cx';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from './Select';

const boxSizes: Record<ControlSize, { height: string; pad: string; text: string }> = {
  xs: { height: 'h-[calc(var(--control-height)-8px)]', pad: 'px-2', text: 'text-xs leading-4' },
  sm: { height: 'h-[calc(var(--control-height)-4px)]', pad: 'px-2', text: 'text-[13px] leading-5' },
  md: { height: 'h-[var(--control-height)]', pad: 'px-2.5', text: 'text-[13px] leading-5' },
  lg: { height: 'h-[calc(var(--control-height)+4px)]', pad: 'px-3', text: 'text-sm leading-5' },
};

/** A labelled value in a filter bar, such as 时间 / 最近 1 小时. */
export function FilterBox({
  label,
  size = 'md',
  disabled = false,
  children,
  className,
  ...props
}: Omit<ComponentProps<'span'>, 'children'> & {
  label: string;
  size?: ControlSize;
  disabled?: boolean;
  children: ReactNode;
}) {
  const tokens = (className ?? '').split(/\s+/).filter(Boolean);
  const hasHeight = tokens.some(token => /^!?h-/.test(token));
  const hasPad = tokens.some(token => /^!?px-/.test(token));
  const sizing = boxSizes[size];
  return (
    <span
      {...props}
      aria-disabled={disabled || undefined}
      className={cx(
        'motion-fast inline-flex max-w-full items-center gap-2 rounded-[var(--picus-radius)] border border-line-strong bg-field transition-colors focus-within:border-accent-fg has-[:focus-visible]:border-accent-fg has-[:focus-visible]:outline-2 has-[:focus-visible]:outline-offset-2 has-[:focus-visible]:outline-accent-fg',
        !hasHeight && sizing.height,
        !hasPad && sizing.pad,
        sizing.text,
        disabled
          ? 'cursor-not-allowed opacity-50'
          : 'hover:border-dim has-[:disabled]:cursor-not-allowed has-[:disabled]:opacity-50 has-[:disabled]:hover:border-line-strong',
        className,
      )}
    >
      <span className="shrink-0 whitespace-nowrap text-muted">{label}</span>
      {children}
    </span>
  );
}

/** Radix items cannot have an empty value, so "no filter" travels as this marker. */
const noFilter = '__all__';
const filterTrigger = 'h-auto w-auto gap-1.5 border-0 bg-transparent px-0 font-medium disabled:opacity-100';

/** A labelled drop-down for filter bars, built on FilterBox. An option with value '' means "no filter". */
export function FilterSelect<T extends string = string>({
  label,
  value,
  onChange,
  options,
  placeholder,
  size = 'md',
  disabled = false,
  className,
}: {
  label: string;
  value: T;
  onChange: (value: T) => void;
  options: { value: T; label: string }[];
  placeholder?: string;
  size?: ControlSize;
  disabled?: boolean;
  className?: string;
}) {
  return (
    <FilterBox label={label} size={size} disabled={disabled} className={className}>
      <Select disabled={disabled} value={value === '' ? noFilter : value} onValueChange={next => onChange((next === noFilter ? '' : next) as T)}>
        <SelectTrigger aria-label={label} size={size} data-quiet-focus="" className={filterTrigger}>
          <SelectValue placeholder={placeholder} />
        </SelectTrigger>
        <SelectContent>
          {options.map(option => (
            <SelectItem key={option.value || noFilter} value={option.value === '' ? noFilter : option.value}>
              {option.label}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </FilterBox>
  );
}
