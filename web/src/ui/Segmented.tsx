import { useRef, type ReactNode } from 'react';
import { cx } from './cx';
import { anchorFor, useActiveIndicator } from './motion';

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
  const strip = useRef<HTMLDivElement | null>(null);
  const thumb = useActiveIndicator(strip, '[role="radio"][aria-checked="true"]', label);
  return (
    <div
      ref={strip}
      role="radiogroup"
      aria-label={label}
      className={cx(
        anchorFor(className),
        'inline-flex h-[var(--control-height)] w-fit max-w-full items-center gap-0.5 overflow-x-auto rounded-lg bg-panel-2 p-[3px] [scrollbar-width:none]',
        className,
      )}
    >
      {/* The highlight slides to the new choice; the buttons sit above it. */}
      {thumb.box && (
        <span
          aria-hidden
          className={cx(
            'pointer-events-none absolute left-0 top-0 rounded-md ui-segment-thumb',
            thumb.animate && 'motion-base transition-[transform,width,height]',
          )}
          style={thumb.style}
        />
      )}
      {segmentedRadios({ value, options, onChange, thumbShown: !!thumb.box })}
    </div>
  );
}

/** The radio buttons of a segmented strip: one tab stop, arrow keys move both focus and the choice. */
export function segmentedRadios<T extends string>({
  value,
  options,
  onChange,
  thumbShown,
}: {
  value: T;
  options: { value: T; label: ReactNode }[];
  onChange: (value: T) => void;
  /** The sliding highlight is drawn; without it the chosen button paints its own. */
  thumbShown: boolean;
}) {
  const selected = options.findIndex(option => option.value === value);
  return options.map((option, index) => (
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
        'motion-fast relative inline-flex h-full shrink-0 items-center justify-center gap-1.5 whitespace-nowrap rounded-md px-3 text-[13px] font-medium leading-5 transition-colors focus-visible:-outline-offset-2',
        selected === index
          ? cx('text-accent-fg', !thumbShown && 'ui-segment-thumb')
          : 'text-muted hover:text-fg',
      )}
    >
      {option.label}
    </button>
  ));
}
