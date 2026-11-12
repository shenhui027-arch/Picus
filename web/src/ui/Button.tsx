import type { ComponentProps } from 'react';
import { cx } from './cx';

const buttonStyles = {
  primary: 'bg-accent font-semibold text-white hover:brightness-110',
  secondary: 'border border-line-strong bg-panel font-medium text-fg hover:bg-panel-2',
  ghost: 'font-medium text-accent-fg hover:bg-panel',
  success: 'border border-ok-line bg-ok-soft font-medium text-ok hover:brightness-125',
  danger: 'border border-bad-line bg-bad-soft font-medium text-bad-text hover:brightness-125',
};

/** One solid `primary` button per screen; everything else is `secondary` or `ghost`. */
export function Button({ variant = 'secondary', size = 'md', className, ...props }: ComponentProps<'button'> & { variant?: keyof typeof buttonStyles; size?: 'sm' | 'md' }) {
  return (
    <button
      type="button"
      {...props}
      className={cx(
        'inline-flex shrink-0 items-center justify-center gap-1.5 rounded-lg text-[13px] disabled:cursor-not-allowed disabled:opacity-60',
        size === 'sm' ? 'h-7 px-2.5' : 'h-[34px] px-3',
        buttonStyles[variant],
        className,
      )}
    />
  );
}
