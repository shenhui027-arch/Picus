import { Check, ChevronDown, ChevronRight, Gauge, Search } from 'lucide-react';
import { useEffect, useId, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { formatTokens, fullTokens } from '../../lib/tokens';
import { Popover, PopoverContent, PopoverTrigger, Tooltip } from '../../ui';
import type { ModelOption } from './api';
import type { Reasoning } from './types';

/** Past this many models the menu opens on a search box. */
const searchFrom = 7;
/** The levels panel's width, in pixels. */
const levelsWidth = 240;

/**
 * The model the next reply uses and how hard it thinks, in one menu: a button with "model ·
 * effort", opening the models (grouped by provider, searchable when there are many) and below them
 * the thinking effort, whose levels open beside it. Arrow keys move through the list, Enter takes
 * the highlighted one; on the effort row, the right arrow opens the levels.
 */
export function ModelPicker({ models, value, defaultId, disabled, loading, failed, reasoning, onChange, onReasoning, onClosed }: {
  models: ModelOption[];
  value: number | null;
  defaultId: number | null;
  disabled: boolean;
  loading: boolean;
  /** The list could not be read: nothing is said about whether models exist. */
  failed: boolean;
  reasoning: Reasoning;
  onChange: (id: number) => void;
  onReasoning: (value: Reasoning) => void;
  onClosed: () => void;
}) {
  const { t } = useTranslation('assistant');
  const [open, setOpen] = useState(false);
  const [levelsOpen, setLevelsOpen] = useState(false);
  // Where the levels open: beside the menu on whichever side has room (the menu may sit in the
  // assistant drawer at the right edge), else over it (a phone).
  const [place, setPlace] = useState<'right' | 'left' | 'over'>('right');
  const [query, setQuery] = useState('');
  const [active, setActive] = useState(0);
  const listRef = useRef<HTMLDivElement>(null);
  const searchRef = useRef<HTMLInputElement>(null);
  const effortRef = useRef<HTMLButtonElement>(null);
  const levelsRef = useRef<HTMLDivElement>(null);
  const levelsId = useId();
  const listId = useId();
  const current = models.find(model => model.id === value);
  const searchable = models.length >= searchFrom;
  const supported = !!current?.reasoning && current.reasoning_levels.length > 0;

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

  useEffect(() => {
    if (!levelsOpen) return;
    const panel = levelsRef.current;
    (panel?.querySelector<HTMLElement>('[aria-checked="true"]') ?? panel?.querySelector<HTMLElement>('[role="menuitemradio"]'))?.focus();
  }, [levelsOpen]);
  function openLevels() {
    const menu = effortRef.current?.closest<HTMLElement>('[data-radix-popper-content-wrapper]')?.getBoundingClientRect();
    const need = levelsWidth + 6 + 8;
    setPlace(!menu ? 'over' : window.innerWidth - menu.right >= need ? 'right' : menu.left >= need ? 'left' : 'over');
    setLevelsOpen(true);
  }
  function closeLevels() {
    setLevelsOpen(false);
    effortRef.current?.focus();
  }

  function choose(model: ModelOption | undefined) {
    if (!model) return;
    onChange(model.id);
    setOpen(false);
  }
  function pickLevel(level: Reasoning) {
    onReasoning(level);
    setLevelsOpen(false);
    setOpen(false);
  }
  function listKeys(event: KeyboardEvent) {
    if (event.nativeEvent.isComposing) return;
    if (event.key === 'ArrowDown') {
      if (active >= flat.length - 1 && supported) effortRef.current?.focus();
      else setActive(index => Math.min(flat.length - 1, index + 1));
    } else if (event.key === 'ArrowUp') setActive(index => Math.max(0, index - 1));
    else if (event.key === 'Home') setActive(0);
    else if (event.key === 'End') setActive(flat.length - 1);
    else if (event.key === 'Enter') choose(flat[active]);
    else return;
    event.preventDefault();
  }

  const levelName = (level: Reasoning) => (level ? t(`reasoning.${level}`) : t('reasoning.auto'));
  let label = current?.name ?? '';
  if (loading) label = t('model.loading');
  else if (models.length === 0) label = failed ? t('model.label') : t('model.empty');

  return (
    <Popover
      open={open}
      onOpenChange={next => {
        setOpen(next);
        if (next) setQuery('');
        else setLevelsOpen(false);
      }}
    >
      <PopoverTrigger asChild>
        <button
          type="button"
          disabled={disabled}
          aria-label={supported ? `${t('model.label')}: ${label} · ${levelName(reasoning)}` : `${t('model.label')}: ${label}`}
          className="inline-flex h-8 min-w-0 max-w-[260px] items-center gap-1 rounded-lg px-2.5 text-[13px] font-medium text-muted motion-fast transition-colors hover:bg-panel-2 hover:text-fg disabled:cursor-not-allowed disabled:opacity-50 disabled:hover:bg-transparent data-[state=open]:bg-panel-2 data-[state=open]:text-fg"
        >
          <span className="truncate">{label}</span>
          {supported && !loading && (
            <span className={`shrink-0 font-normal ${reasoning ? 'text-accent-fg' : 'text-dim'}`}>· {levelName(reasoning)}</span>
          )}
          <ChevronDown size={14} aria-hidden className="shrink-0 text-dim" />
        </button>
      </PopoverTrigger>
      <PopoverContent
        side="top"
        sideOffset={8}
        className="relative flex w-[min(288px,calc(100vw-24px))] flex-col p-0"
        // Escape and a click elsewhere in the menu first close the levels, then the menu.
        onEscapeKeyDown={event => {
          if (levelsOpen) {
            event.preventDefault();
            closeLevels();
          }
        }}
        onPointerDown={event => {
          if (levelsOpen && !levelsRef.current?.contains(event.target as Node) && !effortRef.current?.contains(event.target as Node)) setLevelsOpen(false);
        }}
        onOpenAutoFocus={event => {
          event.preventDefault();
          (searchable ? searchRef.current : listRef.current)?.focus();
        }}
        onCloseAutoFocus={event => {
          event.preventDefault();
          onClosed();
        }}
      >
        {searchable && (
          <label className="flex h-10 items-center gap-2 border-b border-line px-3">
            <Search size={14} aria-hidden className="shrink-0 text-dim" />
            <input
              ref={searchRef}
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
              onKeyDown={listKeys}
              className="h-full min-w-0 flex-1 border-0 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim"
            />
          </label>
        )}
        <div
          ref={listRef}
          id={listId}
          role="listbox"
          aria-label={t('model.label')}
          // Without a search box the list itself takes the keys.
          tabIndex={searchable ? -1 : 0}
          aria-activedescendant={!searchable && flat[active] ? `${listId}-${flat[active].id}` : undefined}
          onKeyDown={searchable ? undefined : listKeys}
          className="flex max-h-72 flex-col overflow-y-auto p-1 outline-none"
        >
          {flat.length === 0 && <p className="m-0 px-2.5 py-3 text-[13px] text-dim">{t('model.noMatch')}</p>}
          {groups.map(([provider, items]) => (
            <div key={provider} role="group" aria-label={provider} className="flex flex-col">
              {groups.length > 1 && <span className="truncate px-2.5 pb-1 pt-2 text-[11px] font-medium leading-4 text-dim">{provider}</span>}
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
                    {model.id === defaultId && <span className="shrink-0 text-[11px] text-dim">{t('model.default')}</span>}
                    <span className="ml-auto flex shrink-0 items-center gap-2 text-[11px] tabular-nums text-dim">
                      {model.context_window > 0 && (
                        <Tooltip content={t('model.window', { size: fullTokens(model.context_window) })}>
                          <span>{formatTokens(model.context_window)}</span>
                        </Tooltip>
                      )}
                      <Check size={14} aria-hidden className={`text-accent-fg ${selected ? '' : 'invisible'}`} />
                    </span>
                  </div>
                );
              })}
            </div>
          ))}
        </div>

        <div className="border-t border-line p-1">
          <button
            ref={effortRef}
            type="button"
            disabled={!supported}
            aria-haspopup="menu"
            aria-expanded={levelsOpen && supported}
            aria-controls={levelsOpen ? levelsId : undefined}
            onClick={() => (levelsOpen ? setLevelsOpen(false) : openLevels())}
            onKeyDown={event => {
              if (event.key === 'ArrowRight' || event.key === 'Enter' || event.key === ' ') {
                event.preventDefault();
                openLevels();
              } else if (event.key === 'ArrowUp') {
                event.preventDefault();
                (searchable ? searchRef.current : listRef.current)?.focus();
              }
            }}
            className={`flex h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-[13px] text-fg outline-none motion-fast transition-colors hover:bg-panel-2 focus-visible:bg-panel-2 disabled:cursor-not-allowed disabled:text-dim disabled:hover:bg-transparent ${levelsOpen && supported ? 'bg-panel-2' : ''}`}
          >
            <Gauge size={14} aria-hidden className={reasoning && supported ? 'text-accent-fg' : 'text-dim'} />
            <span>{t('reasoning.label')}</span>
            <span className="ml-auto truncate text-xs text-muted">{supported ? levelName(reasoning) : ''}</span>
            <ChevronRight size={14} aria-hidden className={`shrink-0 text-dim motion-fast transition-transform ${levelsOpen && supported && place === 'over' ? '-rotate-90' : ''}`} />
          </button>
          {levelsOpen && supported && current && (
            <div
              ref={levelsRef}
              id={levelsId}
              style={place === 'over' ? undefined : { width: levelsWidth }}
              className={`ui-pop absolute z-10 flex flex-col rounded-lg border border-line-strong bg-panel p-1 shadow-xl shadow-black/50 ${place === 'right' ? 'bottom-0 left-[calc(100%+6px)]' : place === 'left' ? 'bottom-0 right-[calc(100%+6px)]' : 'inset-x-1 bottom-11'}`}
            >
              <p className="m-0 px-2.5 pb-1.5 pt-1.5 text-xs leading-[18px] text-dim">{t('reasoning.hint')}</p>
              <div
                role="menu"
                aria-label={t('reasoning.label')}
                onKeyDown={event => {
                  const items = [...event.currentTarget.querySelectorAll<HTMLElement>('[role="menuitemradio"]')];
                  const at = items.indexOf(document.activeElement as HTMLElement);
                  let next: number;
                  if (event.key === 'ArrowDown') next = Math.min(items.length - 1, at + 1);
                  else if (event.key === 'ArrowUp') next = Math.max(0, at - 1);
                  else if (event.key === 'Home') next = 0;
                  else if (event.key === 'End') next = items.length - 1;
                  else if (event.key === 'ArrowLeft') {
                    event.preventDefault();
                    closeLevels();
                    return;
                  } else return;
                  event.preventDefault();
                  items[next]?.focus();
                }}
                className="flex flex-col"
              >
                {(['', ...current.reasoning_levels] as Reasoning[]).map(level => (
                  <div key={level || 'auto'} role="none" className={level === '' ? 'mb-1 border-b border-line pb-1' : ''}>
                    <button
                      type="button"
                      role="menuitemradio"
                      aria-checked={reasoning === level}
                      onClick={() => pickLevel(level)}
                      className="flex h-8 w-full items-center gap-2 rounded-md px-2.5 text-left text-[13px] text-fg outline-none motion-fast transition-colors hover:bg-panel-2 focus-visible:bg-panel-2"
                    >
                      <span>{levelName(level)}</span>
                      {/* The vendor's own default is what "auto" comes to: marked as in the reference. */}
                      {level !== '' && level === current.reasoning_default && (
                        <span className="rounded bg-panel-2 px-1.5 text-[11px] leading-[18px] text-muted">{t('reasoning.vendorDefault')}</span>
                      )}
                      <Check size={14} aria-hidden className={`ml-auto text-accent-fg ${reasoning === level ? '' : 'invisible'}`} />
                    </button>
                  </div>
                ))}
              </div>
            </div>
          )}
          {current && !supported && <p className="m-0 px-2.5 pb-1.5 pt-0.5 text-[11px] leading-4 text-dim">{t('reasoning.unsupported')}</p>}
        </div>
      </PopoverContent>
    </Popover>
  );
}
