import type { ComponentProps } from 'react';
import { cx } from './cx';

const buttonStyles = {
  primary: 'bg-accent font-semibold text-on-accent hover:brightness-110',
  secondary: 'border border-line-strong bg-panel font-medium text-fg hover:bg-panel-2 disabled:border-line disabled:text-dim',
  ghost: 'font-medium text-accent-fg hover:bg-panel',
  success: 'border border-ok-line bg-ok-soft font-medium text-ok hover:brightness-125',
  danger: 'border border-bad-line bg-bad-soft font-medium text-bad-text hover:brightness-125',
};

type ButtonLook = { variant?: keyof typeof buttonStyles; size?: 'sm' | 'md' | 'lg' };

/** A button's look, for a link that should read as one. */
export function buttonClass({ variant = 'secondary', size = 'md' }: ButtonLook = {}) {
  return cx(
    'inline-flex shrink-0 items-center justify-center gap-1.5 rounded-lg motion-fast transition-[filter,background-color,transform] active:scale-[0.98] disabled:cursor-not-allowed disabled:opacity-60 disabled:active:scale-100',
    size === 'sm' ? 'h-7 px-2.5 text-[13px]' : size === 'lg' ? 'h-10 px-4 text-sm' : 'h-[34px] px-3 text-[13px]',
    buttonStyles[variant],
  );
}

/** One solid `primary` button per screen; everything else is `secondary` or `ghost`. */
export function Button({ variant, size, className, ...props }: ComponentProps<'button'> & ButtonLook) {
  return <button type="button" {...props} className={cx(buttonClass({ variant, size }), className)} />;
}
