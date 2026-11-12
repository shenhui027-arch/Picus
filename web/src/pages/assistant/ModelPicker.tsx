import { Brain, Check, ChevronDown, Search } from 'lucide-react';
import { useEffect, useId, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { Popover, PopoverContent, PopoverTrigger } from '../../ui';
import type { ModelOption } from './api';

/** "128K", "1M": a context window as people say it. */
export function compactTokens(value: number): string {
  return formatNumber(value, { notation: 'compact', maximumSignificantDigits: 3 });
}

/**
 * The model the next reply uses: a button with its name, opening a searchable list grouped by
 * provider. Arrow keys move through the list from the search box, Enter takes the highlighted one.
 */
export function ModelPicker({ models, value, defaultId, disabled, loading, onChange, onClosed }: { models: ModelOption[]; value: number | null; defaultId: number | null; disabled: boolean; loading: boolean; onChange: (id: number) => void; onClosed: () => void }) {
  const { t } = useTranslation('assistant');
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const [active, setActive] = useState(0);
  const listRef = useRef<HTMLDivElement>(null);
  const listId = useId();
  const current = models.find(model => model.id === value);

  const groups = useMemo(() => {
    const needle = query.trim().toLowerCase();
    const byProvider = new Map<string, ModelOption[]>();
    for (const model of models) {
      if (needle && !model.name.toLowerCase().includes(needle) && !model.provider.toLowerCase().includes(needle)) continue;
      byProvider.set(model.provider, [...(byProvider.get(model.provider) ?? []), model]);
    }
    return [...byProvider.entries()];
  }, [models, query]);
  const flat = groups.flatMap(([, items]) => items);

  // Opening starts on the current model; typing starts on the first match.
  useEffect(() => {
    if (open) setActive(Math.max(0, flat.findIndex(model => model.id === value)));
  }, [open]);
  useEffect(() => {
    listRef.current?.querySelector(`[data-index="${active}"]`)?.scrollIntoView({ block: 'nearest' });
  }, [active, open]);

  function choose(model: ModelOption | undefined) {
    if (!model) return;
    onChange(model.id);
    setOpen(false);
  }

  let label = current?.name ?? '';
  if (loading) label = t('model.loading');
  else if (models.length === 0) label = t('model.empty');

  return (
    <Popover
      open={open}
      onOpenChange={next => {
        setOpen(next);
        if (next) setQuery('');
      }}
    >
      <PopoverTrigger asChild>
        <button
          type="button"
          disabled={disabled}
          aria-label={t('model.label')}
          className="inline-flex h-8 min-w-0 max-w-[240px] items-center gap-1 rounded-lg px-2.5 text-[13px] font-medium text-muted motion-fast transition-colors hover:bg-panel-2 hover:text-fg disabled:cursor-not-allowed disabled:opacity-50 disabled:hover:bg-transparent data-[state=open]:bg-panel-2 data-[state=open]:text-fg"
        >
          <span className="truncate">{label}</span>
          <ChevronDown size={14} aria-hidden className="shrink-0 text-dim" />
        </button>
      </PopoverTrigger>
      <PopoverContent
        side="top"
        sideOffset={8}
        className="flex w-[300px] flex-col overflow-hidden p-0"
        onCloseAutoFocus={event => {
          event.preventDefault();
          onClosed();
        }}
      >
        <label className="flex h-10 items-center gap-2 border-b border-line px-3">
          <Search size={14} aria-hidden className="shrink-0 text-dim" />
          <input
            autoFocus
            role="combobox"
            aria-expanded
            aria-controls={listId}
            aria-activedescendant={flat[active] ? `${listId}-${flat[active].id}` : undefined}
            placeholder={t('model.search')}
            aria-label={t('model.search')}
            value={query}
            style={{ outline: 'none' }}
            onChange={event => {
              setQuery(event.target.value);
              setActive(0);
            }}
            onKeyDown={event => {
              if (event.nativeEvent.isComposing) return;
              if (event.key === 'ArrowDown') setActive(index => Math.min(flat.length - 1, index + 1));
              else if (event.key === 'ArrowUp') setActive(index => Math.max(0, index - 1));
              else if (event.key === 'Home') setActive(0);
              else if (event.key === 'End') setActive(flat.length - 1);
              else if (event.key === 'Enter') choose(flat[active]);
              else return;
              event.preventDefault();
            }}
            className="h-full min-w-0 flex-1 border-0 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim"
          />
        </label>
        <div ref={listRef} id={listId} role="listbox" aria-label={t('model.label')} className="flex max-h-72 flex-col overflow-y-auto p-1">
          {flat.length === 0 && <p className="m-0 px-2.5 py-3 text-[13px] text-dim">{t('model.noMatch')}</p>}
          {groups.map(([provider, items]) => (
            <div key={provider} role="group" aria-label={provider} className="flex flex-col">
              <span className="truncate px-2.5 pb-1 pt-2 text-[11px] font-medium leading-4 text-dim">{provider}</span>
              {items.map(model => {
                const index = flat.indexOf(model);
                const selected = model.id === value;
                return (
                  <div
                    key={model.id}
                    id={`${listId}-${model.id}`}
                    role="option"
                    aria-selected={selected}
                    data-index={index}
                    onPointerMove={() => setActive(index)}
                    onClick={() => choose(model)}
                    className={`flex h-8 cursor-default select-none items-center gap-2 rounded-md px-2.5 text-[13px] motion-fast transition-colors ${index === active ? 'bg-panel-2' : ''}`}
                  >
                    <span className={`min-w-0 truncate ${selected ? 'font-medium text-fg' : 'text-fg'}`}>{model.name}</span>
                    {model.id === defaultId && <span className="shrink-0 rounded bg-panel-2 px-1.5 text-[11px] leading-[18px] text-muted">{t('model.default')}</span>}
                    <span className="ml-auto flex shrink-0 items-center gap-2 text-[11px] tabular-nums text-dim">
                      {model.reasoning && (
                        <span role="img" aria-label={t('model.reasoning')} title={t('model.reasoning')}>
                          <Brain size={12} aria-hidden />
                        </span>
                      )}
                      {model.context_window > 0 && <span title={t('model.window', { size: compactTokens(model.context_window) })}>{compactTokens(model.context_window)}</span>}
                      <Check size={14} aria-hidden className={`text-accent-fg ${selected ? '' : 'invisible'}`} />
                    </span>
                  </div>
                );
              })}
            </div>
          ))}
        </div>
      </PopoverContent>
    </Popover>
  );
}
