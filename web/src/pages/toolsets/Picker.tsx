import { Check, Plus, Search } from 'lucide-react';
import { useId, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Popover, PopoverContent, PopoverTrigger } from '../../ui';
import { cx } from '../../ui/cx';

export interface PickerOption {
  value: string;
  label: string;
  hint?: string;
  group?: string;
}

/**
 * The "+ 添加" at the end of a chip list: a searchable list of what can be added, by name and one
 * sentence; picked ones stay open for picking more. Fits `AppendTags`'s `adder`.
 */
export function Picker({ options, taken, onPick, label, disabled, empty }: {
  options: PickerOption[];
  taken: string[];
  onPick: (value: string) => void;
  label: string;
  disabled?: boolean;
  empty?: string;
}) {
  const { t } = useTranslation('toolsets');
  const listId = useId();
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const [active, setActive] = useState(0);
  const shown = useMemo(() => {
    const q = query.trim().toLowerCase();
    return options.filter(o => !q || o.value.toLowerCase().includes(q) || o.label.toLowerCase().includes(q) || o.hint?.toLowerCase().includes(q));
  }, [options, query]);
  const current = Math.min(active, shown.length - 1);
  const move = (delta: number) => {
    if (current < 0) return;
    const next = Math.max(0, Math.min(current + delta, shown.length - 1));
    setActive(next);
    document.getElementById(`${listId}-${next}`)?.scrollIntoView({ block: 'nearest' });
  };
  const pick = (o: PickerOption | undefined) => { if (o && !taken.includes(o.value)) onPick(o.value); };
  let lastGroup: string | undefined;
  return (
    <Popover open={open} onOpenChange={next => { setOpen(next); if (!next) { setQuery(''); setActive(0); } }}>
      <PopoverTrigger asChild>
        <button type="button" disabled={disabled}
          className="motion-fast inline-flex h-6 items-center gap-1 rounded-md px-1.5 text-xs text-muted transition-colors hover:bg-panel-2 hover:text-fg disabled:pointer-events-none disabled:opacity-50 data-[state=open]:bg-panel-2 data-[state=open]:text-fg">
          <Plus size={12} aria-hidden />{label}
        </button>
      </PopoverTrigger>
      <PopoverContent className="w-[min(380px,calc(100vw-32px))] p-0" onOpenAutoFocus={e => { e.preventDefault(); (e.currentTarget as HTMLElement).querySelector('input')?.focus(); }}>
        <div className="motion-fast flex items-center gap-2 border-b border-line px-3 transition-colors focus-within:border-accent-fg">
          <Search size={14} aria-hidden className="text-dim" />
          <input role="combobox" aria-autocomplete="list" aria-controls={listId} aria-expanded={open}
            aria-activedescendant={current >= 0 ? `${listId}-${current}` : undefined}
            value={query} onChange={e => { setQuery(e.target.value); setActive(0); }} placeholder={t('picker.search')} aria-label={t('picker.search')} spellCheck={false} data-quiet-focus
            onKeyDown={e => {
              if (e.nativeEvent.isComposing || e.key === 'Process') return;
              if (e.key === 'ArrowDown') { e.preventDefault(); move(1); }
              if (e.key === 'ArrowUp') { e.preventDefault(); move(-1); }
              if (e.key === 'Enter') { e.preventDefault(); pick(shown[current]); }
            }}
            className="h-10 min-w-0 flex-1 border-0 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim" />
        </div>
        <ul id={listId} role="listbox" aria-multiselectable aria-label={label} className="m-0 max-h-80 list-none overflow-y-auto p-1">
          {shown.length === 0 && <li className="px-3 py-6 text-center text-xs text-dim">{empty ?? t('picker.none')}</li>}
          {shown.map((o, i) => {
            const on = taken.includes(o.value);
            const header = o.group !== lastGroup ? o.group : undefined;
            lastGroup = o.group;
            return (
              <li key={o.value} role="presentation" className="contents">
                {header && <div className="px-2.5 pb-1 pt-2.5 text-[11px] font-medium uppercase tracking-wide text-dim">{header}</div>}
                <button type="button" role="option" id={`${listId}-${i}`} tabIndex={-1} aria-selected={on} aria-disabled={on}
                  onMouseMove={() => setActive(i)} onMouseDown={e => e.preventDefault()} onClick={() => pick(o)}
                  className={cx('motion-fast flex w-full items-start gap-2.5 rounded-md px-2.5 py-2 text-left transition-colors', i === current && 'bg-selected', on && 'cursor-default')}>
                  <span className={cx('mt-0.5 grid size-4 shrink-0 place-items-center rounded border', on ? 'border-accent bg-accent text-on-accent' : 'border-line-strong')}>
                    {on && <Check size={11} aria-hidden />}
                  </span>
                  <span className="flex min-w-0 flex-col gap-0.5">
                    <span className="flex items-baseline gap-2">
                      <span className={cx('text-[13px]', i === current ? 'font-medium text-accent-text' : on ? 'text-muted' : 'text-fg')}>{o.label}</span>
                      {o.label !== o.value && <span className="truncate font-mono text-[11px] text-dim">{o.value}</span>}
                    </span>
                    {o.hint && <span className="line-clamp-2 text-xs leading-4 text-dim">{o.hint}</span>}
                  </span>
                </button>
              </li>
            );
          })}
        </ul>
      </PopoverContent>
    </Popover>
  );
}
