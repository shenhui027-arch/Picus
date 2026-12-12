import type { ReactNode } from 'react';
import { cx } from './cx';

interface ChipOption<T extends string> {
  value: T;
  label: ReactNode;
}

/**
 * A row of pressable chips: several may be on (`multiple`, the default), or exactly one (a small
 * segmented choice). Label the group with `aria-label`; each chip's text is its name.
 */
export function ToggleChips<T extends string>({ options, value, onChange, single, size = 'md', disabled, invalid, className, ...props }: {
  options: ChipOption<T>[];
  value: T[];
  onChange: (value: T[]) => void;
  single?: boolean;
  size?: 'sm' | 'md';
  disabled?: boolean;
  invalid?: boolean;
  className?: string;
  'aria-label'?: string;
  'aria-labelledby'?: string;
}) {
  const toggle = (option: T) => {
    if (single) onChange([option]);
    else onChange(value.includes(option) ? value.filter(item => item !== option) : [...value, option]);
  };
  return (
    <div role="group" {...props} className={cx('flex flex-wrap gap-1.5', className)}>
      {options.map(option => {
        const on = value.includes(option.value);
        return (
          <button
            key={option.value} type="button" aria-pressed={on} disabled={disabled} onClick={() => toggle(option.value)}
            className={cx(
              'motion-fast inline-flex items-center justify-center gap-1.5 rounded-[var(--picus-radius)] border px-2.5 text-[13px] font-medium leading-5 transition-[background-color,border-color,color,transform] motion-safe:enabled:active:scale-[0.98] disabled:cursor-not-allowed disabled:opacity-50',
              size === 'sm' ? 'h-[calc(var(--control-height)-4px)]' : 'h-[var(--control-height)]',
              on ? 'border-accent-fg/40 bg-accent-soft text-accent-text' : cx('bg-field text-muted enabled:hover:border-dim enabled:hover:text-fg', invalid ? 'border-bad' : 'border-line-strong'),
            )}
          >
            {option.label}
          </button>
        );
      })}
    </div>
  );
}
