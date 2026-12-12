import type { ReactNode } from 'react';
import { cx } from './cx';
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from './Select';

/** A labelled value in a filter bar, such as 时间 / 最近 1 小时. */
export function FilterBox({ label, children, className }: { label: string; children: ReactNode; className?: string }) {
  return (
    <span className={cx('motion-fast inline-flex h-[var(--control-height)] max-w-full items-center gap-2 rounded-[var(--picus-radius)] border border-line-strong bg-field px-2.5 text-[13px] leading-5 transition-colors hover:border-dim focus-within:border-accent-fg', className)}>
      <span className="shrink-0 whitespace-nowrap text-muted">{label}</span>
      {children}
    </span>
  );
}

/** Radix items cannot have an empty value, so "no filter" travels as this marker. */
const noFilter = '__all__';
const filterTrigger = 'h-auto w-auto gap-1.5 border-0 bg-transparent px-0 font-medium';

/** A labelled drop-down for filter bars, built on FilterBox. An option with value '' means "no filter". */
export function FilterSelect<T extends string = string>({
  label,
  value,
  onChange,
  options,
  placeholder,
  className,
}: {
  label: string;
  value: T;
  onChange: (value: T) => void;
  options: { value: T; label: string }[];
  placeholder?: string;
  className?: string;
}) {
  return (
    <FilterBox label={label} className={className}>
      <Select value={value === '' ? noFilter : value} onValueChange={next => onChange((next === noFilter ? '' : next) as T)}>
        <SelectTrigger aria-label={label} className={filterTrigger}>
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
