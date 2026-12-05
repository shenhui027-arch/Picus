import type { ComponentProps } from 'react';
import { cx } from './cx';

/**
 * Native table elements with the console's look. Put the table inside a bordered, `overflow-x-auto` section
 * (or a Panel); the first and last cells carry the section's side padding.
 */
export function Table({ className, ...props }: ComponentProps<'table'>) {
  return <table {...props} className={cx('w-full border-collapse text-[13px] leading-5', className)} />;
}

export function THead({ className, ...props }: ComponentProps<'thead'>) {
  return <thead {...props} className={cx('text-left text-xs text-muted', className)} />;
}

export function TBody({ className, ...props }: ComponentProps<'tbody'>) {
  return <tbody {...props} className={cx('tabular-nums', className)} />;
}

/** In a body, rows are divided by a line; `selected` marks the row whose detail is open. A row in THead gets no line. */
export function Tr({ selected, className, onClick, onKeyDown, tabIndex, ...props }: ComponentProps<'tr'> & { selected?: boolean }) {
  const interactive = Boolean(onClick);
  return (
    <tr
      tabIndex={tabIndex ?? (interactive ? 0 : undefined)}
      data-quiet-focus={interactive || undefined}
      onClick={onClick}
      onKeyDown={
        interactive || onKeyDown
          ? event => {
              onKeyDown?.(event);
              if (!event.defaultPrevented && onClick && event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) {
                event.preventDefault();
                event.currentTarget.click();
              }
            }
          : undefined
      }
      {...props}
      className={cx(
        'border-panel-2 [tbody>&]:border-t',
        selected ? 'bg-selected shadow-[inset_3px_0_0_var(--color-accent-fg)]' : interactive && 'hover:bg-panel-2 focus-visible:bg-panel-2',
        interactive && 'cursor-pointer focus-visible:outline-none focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]',
        className,
      )}
    />
  );
}

export function Th({ className, ...props }: ComponentProps<'th'>) {
  return <th scope="col" {...props} className={cx('whitespace-nowrap px-2 py-2.5 font-medium first:pl-4 last:pr-4', className)} />;
}

export function Td({ className, ...props }: ComponentProps<'td'>) {
  return <td {...props} className={cx('px-2 py-2.5 first:pl-4 last:pr-4', className)} />;
}
