import { Check, Copy } from 'lucide-react';
import { useEffect, useRef, useState, type MouseEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { copyToClipboard } from '../lib/clipboard';
import { Button } from './Button';
import { cx } from './cx';
import { IconButton } from './IconButton';

/** Copies text and shows transient feedback. */
export function CopyButton({
  text,
  label,
  actionText,
  variant = 'secondary',
  showText = true,
  stopPropagation = false,
  size = 'sm',
  disabled = false,
  className,
}: {
  text: string;
  label: string;
  /** Idle button text when `showText` is true; defaults to the generic "Copy" label. */
  actionText?: string;
  variant?: 'secondary' | 'primary';
  showText?: boolean;
  /** Stops click propagation when placed inside a clickable row. */
  stopPropagation?: boolean;
  /** Icon-button size when `showText` is false (`xs` = 24px / 12px icon, `sm` = 28px, `md` = 32px). */
  size?: 'xs' | 'sm' | 'md';
  disabled?: boolean;
  className?: string;
}) {
  const { t } = useTranslation('ui', { keyPrefix: 'copy' });
  const [state, setState] = useState<'idle' | 'done' | 'failed'>('idle');
  const timer = useRef<number>(undefined);
  useEffect(() => () => window.clearTimeout(timer.current), []);

  async function copy() {
    const copied = await copyToClipboard(text);
    // The button may unmount (or the test environment tear down) while the clipboard call is pending.
    if (typeof window === 'undefined') return;
    setState(copied ? 'done' : 'failed');
    window.clearTimeout(timer.current);
    timer.current = window.setTimeout(() => setState('idle'), 2000);
  }

  function handleClick(event: MouseEvent<HTMLButtonElement>) {
    if (stopPropagation) event.stopPropagation();
    void copy();
  }

  const iconSize = !showText && size === 'xs' ? 12 : 14;
  const icon = (
    <span key={state} className="ui-swap grid place-items-center">
      {state === 'done' ? <Check size={iconSize} aria-hidden className="text-ok" /> : <Copy size={iconSize} aria-hidden />}
    </span>
  );

  if (!showText) {
    return (
      <IconButton
        label={state === 'done' ? t('done') : state === 'failed' ? t('failed') : label}
        size={size === 'md' ? 'md' : 'sm'}
        disabled={disabled}
        onClick={handleClick}
        className={cx(size === 'xs' && '!size-6', className)}
      >
        {icon}
      </IconButton>
    );
  }

  return (
    <Button
      size={size === 'md' ? 'md' : 'sm'}
      variant={variant}
      aria-label={label}
      disabled={disabled}
      onClick={handleClick}
      className={className}
    >
      {icon}
      <span>{state === 'done' ? t('done') : state === 'failed' ? t('failed') : (actionText ?? t('action'))}</span>
    </Button>
  );
}
