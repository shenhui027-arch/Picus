import { Check, History, Search } from 'lucide-react';
import { useId, useMemo, useRef, useState, type KeyboardEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { formatRecent } from '../../lib/format';
import { Button, IconButton, Popover, PopoverContent, PopoverTrigger, Tooltip } from '../../ui';
import { useTimezone } from '../incidents/time';
import { useConversations } from './api';

const searchFrom = 6;

/** Opens any stored conversation (up to the server's 100-item window), with search when the list grows. */
export function HistoryMenu({ currentId, onOpen }: { currentId: string | undefined; onOpen: (id: string) => void }) {
  const { t } = useTranslation('assistant');
  const timezone = useTimezone();
  const [open, setOpen] = useState(false);
  const [query, setQuery] = useState('');
  const [active, setActive] = useState(0);
  const searchRef = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const listId = useId();
  const recent = useConversations(100, open);
  const items = recent.data?.items ?? [];
  const searchable = items.length >= searchFrom;

  const shown = useMemo(() => {
    const needle = query.trim().toLowerCase();
    if (!needle) return items;
    const untitled = t('newConversation').toLowerCase();
    return items.filter(item => (item.title ? item.title.toLowerCase() : untitled).includes(needle));
  }, [items, query, t]);

  function pick(id: number) {
    onOpen(String(id));
    setOpen(false);
  }

  function onKeyDown(event: KeyboardEvent) {
    if (event.nativeEvent.isComposing || shown.length === 0) return;
    let next = active;
    if (event.key === 'ArrowDown') next = Math.min(shown.length - 1, active + 1);
    else if (event.key === 'ArrowUp') next = Math.max(0, active - 1);
    else if (event.key === 'Enter' && shown[active]) {
      event.preventDefault();
      pick(shown[active].id);
      return;
    } else return;
    event.preventDefault();
    setActive(next);
    listRef.current?.querySelector(`[data-index="${next}"]`)?.scrollIntoView({ block: 'nearest' });
  }

  return (
    <Popover
      open={open}
      onOpenChange={next => {
        setOpen(next);
        if (next) {
          setQuery('');
          setActive(0);
        }
      }}
    >
      <Tooltip content={t('drawer.recent')}>
        <PopoverTrigger asChild>
          <IconButton label={t('drawer.recent')} tooltip={false}>
            <History size={15} aria-hidden />
          </IconButton>
        </PopoverTrigger>
      </Tooltip>
      <PopoverContent
        align="end"
        sideOffset={6}
        className="flex max-h-[min(420px,65vh)] w-[min(320px,calc(100vw-24px))] flex-col p-0"
        onOpenAutoFocus={event => {
          event.preventDefault();
          (searchable ? searchRef.current : listRef.current)?.focus();
        }}
      >
        {searchable && (
          <label className="flex h-9 shrink-0 items-center gap-2 border-b border-line px-3">
            <Search size={14} aria-hidden className="shrink-0 text-dim" />
            <input
              ref={searchRef}
              type="search"
              role="combobox"
              data-quiet-focus=""
              aria-expanded
              aria-controls={listId}
              aria-activedescendant={shown[active] ? `${listId}-${shown[active].id}` : undefined}
              placeholder={t('drawer.search')}
              aria-label={t('drawer.search')}
              value={query}
              onChange={event => {
                setQuery(event.target.value);
                setActive(0);
              }}
              onKeyDown={onKeyDown}
              className="h-full min-w-0 flex-1 border-0 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim [&::-webkit-search-cancel-button]:hidden"
            />
          </label>
        )}
        <div
          ref={listRef}
          id={listId}
          role="listbox"
          aria-label={t('drawer.recent')}
          tabIndex={searchable ? -1 : 0}
          data-quiet-focus=""
          aria-activedescendant={!searchable && shown[active] ? `${listId}-${shown[active].id}` : undefined}
          onKeyDown={searchable ? undefined : onKeyDown}
          className="flex flex-col overflow-y-auto p-1 outline-none"
        >
          {recent.isError ? (
            <div role="alert" className="flex flex-col items-start gap-2 px-2.5 py-2.5">
              <p className="m-0 text-[13px] leading-5 text-bad">{t('drawer.recentFailed', { error: recent.error.message })}</p>
              <Button size="sm" onClick={() => void recent.refetch()}>{t('page.retry')}</Button>
            </div>
          ) : shown.length === 0 ? (
            <p className="m-0 px-2.5 py-2.5 text-[13px] text-dim">
              {recent.isPending ? t('tools.loading') : items.length === 0 ? t('drawer.noRecent') : t('drawer.noMatch')}
            </p>
          ) : (
            shown.map((item, index) => {
              const current = String(item.id) === currentId;
              return (
                <div
                  key={item.id}
                  id={`${listId}-${item.id}`}
                  role="option"
                  aria-selected={current}
                  data-index={index}
                  onPointerMove={() => setActive(index)}
                  onClick={() => pick(item.id)}
                  className={`motion-fast flex min-h-8 cursor-pointer select-none items-center gap-2 rounded-md px-2.5 py-1 text-[13px] transition-colors ${index === active ? 'bg-panel-2' : ''}`}
                >
                  <span className={`min-w-0 flex-1 truncate ${current ? 'font-medium text-fg' : 'text-fg'}`}>
                    {item.title || t('newConversation')}
                  </span>
                  <span className="shrink-0 text-xs tabular-nums text-dim">{formatRecent(item.updated_at, timezone)}</span>
                  {current && <Check size={14} aria-hidden className="shrink-0 text-accent-fg" />}
                </div>
              );
            })
          )}
        </div>
      </PopoverContent>
    </Popover>
  );
}
