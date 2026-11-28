import type { ReactNode } from 'react';
import { cx } from './cx';

/** One choice of a few, as a row of joined buttons. */
export function Segmented<T extends string>({
  value,
  options,
  onChange,
  label,
  className,
}: {
  value: T;
  options: { value: T; label: ReactNode }[];
  onChange: (value: T) => void;
  label: string;
  className?: string;
}) {
  return (
    <div
      role="radiogroup"
      aria-label={label}
      className={cx(
        'inline-flex h-8 w-fit max-w-full items-center gap-0.5 overflow-x-auto rounded-lg border border-line bg-panel p-0.5 [scrollbar-width:none]',
        className,
      )}
    >
      {options.map(option => (
        <button
          key={option.value}
          type="button"
          role="radio"
          aria-checked={value === option.value}
          onClick={() => onChange(option.value)}
          className={cx(
            'motion-fast h-full shrink-0 whitespace-nowrap rounded-md px-2.5 text-[13px] transition-[background-color,color]',
            value === option.value
              ? 'bg-panel-2 font-medium text-fg shadow-[inset_0_0_0_1px_var(--color-line-strong)]'
              : 'text-muted hover:text-fg',
          )}
        >
          {option.label}
        </button>
      ))}
    </div>
  );
}
