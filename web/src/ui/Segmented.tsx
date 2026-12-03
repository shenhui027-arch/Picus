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
  const selected = options.findIndex(option => option.value === value);
  return (
    <div
      role="radiogroup"
      aria-label={label}
      className={cx(
        'inline-flex h-8 w-fit max-w-full items-center gap-0.5 overflow-x-auto rounded-lg border border-line bg-panel p-0.5 [scrollbar-width:none]',
        className,
      )}
    >
      {options.map((option, index) => (
        <button
          key={option.value}
          type="button"
          role="radio"
          aria-checked={selected === index}
          tabIndex={index === Math.max(0, selected) ? 0 : -1}
          onClick={() => onChange(option.value)}
          onKeyDown={event => {
            const { key } = event;
            if (event.altKey || event.ctrlKey || event.metaKey) return;
            const next = key === 'ArrowRight' || key === 'ArrowDown' ? 1
              : key === 'ArrowLeft' || key === 'ArrowUp' ? -1 : 0;
            if (!next) return;
            event.preventDefault();
            const radios = event.currentTarget.parentElement?.querySelectorAll<HTMLButtonElement>('[role="radio"]');
            const target = radios?.[(index + next + options.length) % options.length];
            target?.focus();
            target?.click();
          }}
          className={cx(
            'motion-fast h-full shrink-0 whitespace-nowrap rounded-md px-2.5 text-[13px] transition-[background-color,color]',
            selected === index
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
