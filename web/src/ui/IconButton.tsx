import { forwardRef, type ComponentProps } from 'react';
import { cx } from './cx';
import { Tooltip } from './Tooltip';

/**
 * A quiet square button with only an icon, at the end of a row or in a header. `label` is both its
 * accessible name and its tooltip. `tone="danger"` reddens it on hover. It forwards its ref, so it
 * can be a menu trigger (`asChild`); then pass `tooltip={false}` and let the menu speak.
 */
export const IconButton = forwardRef<HTMLButtonElement, ComponentProps<'button'> & { label: string; size?: 'sm' | 'md'; tone?: 'danger'; tooltip?: boolean }>(
  function IconButton({ label, size = 'sm', tone, tooltip = true, className, ...props }, ref) {
    const button = (
      <button
        ref={ref}
        type="button"
        aria-label={label}
        {...props}
        className={cx(
          'motion-fast grid shrink-0 place-items-center rounded-md text-dim transition-[background-color,color,transform] active:scale-95 disabled:pointer-events-none disabled:opacity-40 data-[state=open]:bg-panel-2 data-[state=open]:text-fg',
          size === 'md' ? 'size-8' : 'size-7',
          tone === 'danger' ? 'hover:bg-bad-soft hover:text-bad-text' : 'hover:bg-panel-2 hover:text-fg',
          className,
        )}
      />
    );
    if (!tooltip) return button;
    // A disabled button gets no pointer events, so its tooltip (often the reason) hangs on a wrapper.
    return <Tooltip content={label}>{props.disabled ? <span tabIndex={0} className="inline-flex rounded-md">{button}</span> : button}</Tooltip>;
  },
);
