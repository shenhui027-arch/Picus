import { useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { IconButton } from './IconButton';
import { Search, X } from 'lucide-react';
import { cx } from './cx';
import { Input } from './Input';

/** A search field: a magnifier and a text box. */
export function SearchBox({ value, onChange, label, placeholder, className }: {
  value: string;
  onChange: (value: string) => void;
  label: string;
  placeholder: string;
  className?: string;
}) {
  const { t } = useTranslation('common');
  const input = useRef<HTMLInputElement>(null);
  return (
    <div className={cx('ui-search relative min-w-0', className)}>
      <Search size={15} aria-hidden className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-dim" />
      <Input
        ref={input}
        type="search"
        aria-label={label}
        value={value}
        onChange={event => onChange(event.target.value)}
        placeholder={placeholder}
        className={cx('pl-[34px]', value && 'pr-9')}
      />
      {value && (
        <IconButton label={t('commandPalette.clear')} tooltip={false}
          className="absolute right-0.5 top-1/2 -translate-y-1/2"
          onClick={() => {
            input.current?.focus({ preventScroll: true });
            onChange('');
          }}
        >
          <X size={14} aria-hidden />
        </IconButton>
      )}
    </div>
  );
}
