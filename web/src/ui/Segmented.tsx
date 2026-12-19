import { useRef, type ReactNode } from 'react';
import type { ControlSize } from '../../packages/ui/src/controls.js';
import { cx } from './cx';
import { anchorFor, useActiveIndicator } from './motion';

const segmentedHeights: Record<ControlSize, string> = {
  xs: 'h-[calc(var(--control-height)-8px)]',
  sm: 'h-[calc(var(--control-height)-4px)]',
  md: 'h-[var(--control-height)]',
  lg: 'h-[calc(var(--control-height)+4px)]',
};

const segmentedOptionPadding: Record<ControlSize, string> = {
  xs: 'px-2 text-xs leading-4',
  sm: 'px-2.5 text-[13px] leading-5',
  md: 'px-3 text-[13px] leading-5',
  lg: 'px-3.5 text-sm leading-5',
};

export interface SegmentedOption<T extends string> {
  value: T;
  label: ReactNode;
  disabled?: boolean;
}

/** One choice of a few, as a row of joined buttons. */
export function Segmented<T extends string>({
  value,
  options,
  onChange,
  label,
  size = 'md',
  disabled = false,
  className,
}: {
  value: T;
  options: readonly SegmentedOption<T>[];
  onChange: (value: T) => void;
  label: string;
  size?: ControlSize;
  disabled?: boolean;
  className?: string;
}) {
  const strip = useRef<HTMLDivElement | null>(null);
  const thumb = useActiveIndicator(strip, '[role="radio"][aria-checked="true"]', label);
  const hasHeight = (className ?? '').split(/\s+/).some(token => /^!?h-/.test(token));
  return (
    <div
      ref={strip}
      role="radiogroup"
      aria-label={label}
      aria-disabled={disabled || undefined}
      className={cx(
        anchorFor(className),
        'inline-flex w-fit max-w-full items-center gap-0.5 overflow-x-auto rounded-[var(--picus-radius)] bg-panel-2 p-[3px] [scrollbar-width:none]',
        !hasHeight && segmentedHeights[size],
        disabled && 'cursor-not-allowed opacity-50',
        className,
      )}
    >
      {/* The highlight slides to the new choice; the buttons sit above it. */}
      {thumb.box && (
        <span
          aria-hidden
          className={cx(
            'pointer-events-none absolute left-0 top-0 rounded-[max(2px,calc(var(--picus-radius)-2px))] ui-segment-thumb',
            thumb.animate && 'motion-base transition-[transform,width,height]',
          )}
          style={thumb.style}
        />
      )}
      {segmentedRadios({ value, options, onChange, thumbShown: !!thumb.box, size, groupDisabled: disabled })}
    </div>
  );
}

/** The radio buttons of a segmented strip: one tab stop, arrow keys move both focus and the choice. */
export function segmentedRadios<T extends string>({
  value,
  options,
  onChange,
  thumbShown,
  size = 'md',
  groupDisabled = false,
}: {
  value: T;
  options: readonly SegmentedOption<T>[];
  onChange: (value: T) => void;
  /** The sliding highlight is drawn; without it the chosen button paints its own. */
  thumbShown: boolean;
  size?: ControlSize;
  groupDisabled?: boolean;
}) {
  const selected = options.findIndex(option => option.value === value);
  const firstEnabled = options.findIndex(option => !option.disabled);
  const tabStop = selected >= 0 && !options[selected].disabled ? selected : Math.max(0, firstEnabled);
  return options.map((option, index) => {
    const itemDisabled = groupDisabled || Boolean(option.disabled);
    return (
      <button
        key={option.value}
        type="button"
        role="radio"
        aria-checked={selected === index}
        tabIndex={!groupDisabled && index === tabStop ? 0 : -1}
        disabled={itemDisabled}
        onClick={() => onChange(option.value)}
        onKeyDown={event => {
          const { key } = event;
          if (event.altKey || event.ctrlKey || event.metaKey || groupDisabled) return;
          let targetIndex = -1;
          if (key === 'Home') {
            targetIndex = options.findIndex(o => !o.disabled);
          } else if (key === 'End') {
            for (let i = options.length - 1; i >= 0; i--) {
              if (!options[i].disabled) { targetIndex = i; break; }
            }
          } else {
            const step = key === 'ArrowRight' || key === 'ArrowDown' ? 1
              : key === 'ArrowLeft' || key === 'ArrowUp' ? -1 : 0;
            if (!step) return;
            for (let offset = 1; offset <= options.length; offset++) {
              const candidate = (index + step * offset + options.length) % options.length;
              if (!options[candidate].disabled) { targetIndex = candidate; break; }
            }
          }
          if (targetIndex < 0) return;
          event.preventDefault();
          const radios = event.currentTarget.parentElement?.querySelectorAll<HTMLButtonElement>('[role="radio"]');
          const target = radios?.[targetIndex];
          target?.focus();
          target?.click();
        }}
        className={cx(
          'motion-fast relative inline-flex h-full shrink-0 items-center justify-center gap-1.5 whitespace-nowrap rounded-[max(2px,calc(var(--picus-radius)-2px))] font-medium transition-colors focus-visible:-outline-offset-2 disabled:cursor-not-allowed',
          segmentedOptionPadding[size],
          !groupDisabled && 'disabled:opacity-50',
          selected === index
            ? cx('text-accent-fg', !thumbShown && 'ui-segment-thumb')
            : 'text-muted enabled:hover:text-fg',
        )}
      >
        {option.label}
      </button>
    );
  });
}
