import { useRef } from 'react';
import { useTranslation } from 'react-i18next';
import type { ControlSize } from '../../packages/ui/src/controls.js';
import { IconButton } from './IconButton';
import { Search, X } from 'lucide-react';
import { cx } from './cx';
import { Input } from './Input';

const searchPadding: Record<ControlSize, { icon: number; iconPos: string; input: string; clearPad: string; clearSize: ControlSize }> = {
  xs: { icon: 13, iconPos: 'left-2', input: 'pl-7', clearPad: 'pr-7', clearSize: 'xs' },
  sm: { icon: 14, iconPos: 'left-2', input: 'pl-8', clearPad: 'pr-8', clearSize: 'xs' },
  md: { icon: 15, iconPos: 'left-2.5', input: 'pl-[34px]', clearPad: 'pr-9', clearSize: 'sm' },
  lg: { icon: 16, iconPos: 'left-3', input: 'pl-9', clearPad: 'pr-9', clearSize: 'sm' },
};

/** A search field: a magnifier and a text box. */
export function SearchBox({ value, onChange, label, placeholder, size = 'md', disabled = false, className }: {
  value: string;
  onChange: (value: string) => void;
  label: string;
  placeholder: string;
  size?: ControlSize;
  disabled?: boolean;
  className?: string;
}) {
  const { t } = useTranslation('common');
  const input = useRef<HTMLInputElement>(null);
  const spec = searchPadding[size];
  return (
    <div className={cx('ui-search relative min-w-0', className)}>
      <Search size={spec.icon} aria-hidden className={cx('pointer-events-none absolute top-1/2 -translate-y-1/2 text-dim', spec.iconPos, disabled && 'opacity-50')} />
      <Input
        ref={input}
        type="search"
        size={size}
        disabled={disabled}
        aria-label={label}
        value={value}
        onChange={event => onChange(event.target.value)}
        placeholder={placeholder}
        className={cx(spec.input, value && !disabled && spec.clearPad)}
      />
      {value && !disabled && (
        <IconButton label={t('commandPalette.clear')} tooltip={false}
          size={spec.clearSize}
          className="absolute right-0.5 top-1/2 -translate-y-1/2"
          onClick={() => {
            input.current?.focus({ preventScroll: true });
            onChange('');
          }}
        >
          <X size={size === 'xs' ? 12 : 14} aria-hidden />
        </IconButton>
      )}
    </div>
  );
}
