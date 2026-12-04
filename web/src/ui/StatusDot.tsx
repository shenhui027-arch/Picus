import type { Tone } from './Badge';
import { cx } from './cx';

const toneFills: Record<Tone, string> = {
  ok: 'bg-ok',
  warn: 'bg-warn',
  bad: 'bg-bad',
  info: 'bg-info',
  accent: 'bg-accent-fg',
  neutral: 'bg-line-strong',
};

const sizes = {
  xs: 'size-1.5',
  sm: 'size-2',
};

/** A small semantic status dot; breathes via `.home-pulse` when `pulse` is set (respecting reduced motion). */
export function StatusDot({
  tone = 'neutral',
  pulse = false,
  size = 'sm',
  label,
  className,
}: {
  tone?: Tone;
  pulse?: boolean;
  size?: 'xs' | 'sm';
  label?: string;
  className?: string;
}) {
  return (
    <span
      role={label ? 'img' : undefined}
      aria-label={label}
      aria-hidden={label ? undefined : true}
      className={cx(
        'motion-base inline-block shrink-0 rounded-full transition-colors',
        sizes[size],
        toneFills[tone],
        pulse && 'home-pulse',
        className,
      )}
    />
  );
}
