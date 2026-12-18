import { cx } from './cx';

/**
 * An icon spot made from a name: its first letter on one of the series colors, picked by the name so
 * it never changes. A provider's mark, a user's avatar (`round`).
 */
export function Monogram({ name, size = 'md', muted = false, round = false, className }: { name: string; size?: 'sm' | 'md' | 'lg'; muted?: boolean; round?: boolean; className?: string }) {
  let hash = 0;
  for (const char of name) hash = (hash * 31 + char.codePointAt(0)!) >>> 0;
  const color = `var(--color-series-${(hash % 6) + 1})`;
  const letter = [...name.trim()][0]?.toUpperCase() ?? '?';
  const sizes = { sm: 'size-5 rounded text-[11px]', md: 'size-6 rounded-md text-xs', lg: 'size-9 rounded-lg text-base' };
  return (
    <span
      aria-hidden
      className={cx(
        'motion-base grid shrink-0 place-items-center font-semibold transition-opacity',
        sizes[size],
        round && '!rounded-full',
        muted && 'opacity-45',
        className,
      )}
      style={{ color: `color-mix(in srgb, ${color} 54%, var(--color-fg))`, background: `color-mix(in srgb, ${color} 16%, transparent)` }}
    >
      {letter}
    </span>
  );
}
