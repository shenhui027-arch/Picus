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
              'motion-fast inline-flex items-center gap-1.5 rounded-md border px-2.5 text-[13px] transition-[background-color,border-color,color,transform] active:scale-[0.97] disabled:cursor-not-allowed disabled:opacity-60',
              size === 'sm' ? 'h-7' : 'h-8',
              on ? 'border-accent bg-accent-soft font-medium text-accent-text' : cx('bg-bg text-muted hover:border-dim hover:text-fg', invalid ? 'border-bad' : 'border-line-strong'),
            )}
          >
            {option.label}
          </button>
        );
      })}
    </div>
  );
}
