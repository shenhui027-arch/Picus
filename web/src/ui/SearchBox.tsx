import { Search } from 'lucide-react';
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
  return (
    <div className={cx('relative', className)}>
      <Search size={15} aria-hidden className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-dim" />
      <Input
        type="search"
        aria-label={label}
        value={value}
        onChange={event => onChange(event.target.value)}
        placeholder={placeholder}
        className="pl-[34px]"
      />
    </div>
  );
}
