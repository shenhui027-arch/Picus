import { forwardRef, type ComponentProps } from 'react';
import type { ControlSize } from '../../packages/ui/src/controls.js';
import { cx } from './cx';
import { Spinner } from './Spinner';
import { Tooltip } from './Tooltip';

const iconButtonSizes: Record<ControlSize, string> = {
  xs: 'size-[calc(var(--control-height)-8px)]',
  sm: 'size-[calc(var(--control-height)-4px)]',
  md: 'size-[var(--control-height)]',
  lg: 'size-[calc(var(--control-height)+4px)]',
};

const spinnerSizes: Record<ControlSize, number> = { xs: 12, sm: 14, md: 14, lg: 16 };

/**
 * A quiet square button with only an icon, at the end of a row or in a header. `label` is both its
 * accessible name and its tooltip. `tone="danger"` reddens it on hover. It forwards its ref, so it
 * can be a menu trigger (`asChild`); then pass `tooltip={false}` and let the menu speak.
 */
export const IconButton = forwardRef<HTMLButtonElement, ComponentProps<'button'> & { label: string; size?: ControlSize; tone?: 'danger'; tooltip?: boolean; loading?: boolean }>(
  function IconButton({ label, size = 'sm', tone, tooltip = true, loading = false, disabled, className, children, ...props }, ref) {
    const isDisabled = Boolean(loading || disabled);
    const button = (
      <button
        ref={ref}
        type="button"
        aria-label={label}
        {...props}
        disabled={isDisabled}
        aria-busy={loading || props['aria-busy'] || undefined}
        className={cx(
          'motion-fast grid shrink-0 place-items-center rounded-[var(--picus-radius)] text-muted transition-[background-color,color,transform] motion-safe:active:scale-95 data-[state=open]:bg-accent-soft data-[state=open]:text-accent-text',
          loading ? 'cursor-progress disabled:opacity-80' : 'disabled:pointer-events-none disabled:opacity-50',
          iconButtonSizes[size],
          tone === 'danger' ? 'hover:bg-bad-soft hover:text-bad-text' : 'hover:bg-panel-2 hover:text-fg',
          className,
        )}
      >
        {loading ? <Spinner size={spinnerSizes[size]} /> : children}
      </button>
    );
    if (!tooltip) return button;
    // A disabled button gets no pointer events, so its tooltip (often the reason) hangs on a wrapper.
    return <Tooltip content={label}>{isDisabled ? <span tabIndex={0} className="inline-flex rounded-[var(--picus-radius)]">{button}</span> : button}</Tooltip>;
  },
);
