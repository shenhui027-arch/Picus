import * as DialogPrimitive from '@radix-ui/react-dialog';
import {
  BarChart2,
  Bell,
  CircleX,
  Compass,
  CornerDownLeft,
  HardDrive,
  MessageSquare,
  Search,
  X,
} from 'lucide-react';
import { useEffect, useId, useMemo, useRef, useState, useSyncExternalStore, type KeyboardEvent as ReactKeyboardEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { incidentTitle } from '../pages/incidents/parts';
import { useNavigate } from 'react-router';
import type { User } from '../lib/session';
import { Button, Spinner, Tooltip, WarningBanner } from '../ui';
import { allNavItems, canAccessItem, canVisitPath, navItemByKey, type NavItem } from './nav';
import { useNavSearch, type NavSearchItem, type NavSearchKind } from './navApi';
import { isMac, searchShortcut } from './sidebarFold';

// Palette open state lives in a lightweight store so both ⌘K/Ctrl+K and sidebar buttons control it cleanly.
let paletteOpen = false;
const paletteListeners = new Set<() => void>();

export const commandPalette = {
  open() {
    if (paletteOpen) return;
    paletteOpen = true;
    for (const listener of paletteListeners) listener();
  },
  close() {
    if (!paletteOpen) return;
    paletteOpen = false;
    for (const listener of paletteListeners) listener();
  },
  toggle() {
    paletteOpen = !paletteOpen;
    for (const listener of paletteListeners) listener();
  },
};

function subscribePalette(onChange: () => void) {
  paletteListeners.add(onChange);
  return () => paletteListeners.delete(onChange);
}

const usePaletteOpen = () => useSyncExternalStore(subscribePalette, () => paletteOpen);

const kindOrder: NavSearchKind[] = ['route', 'incident', 'device', 'report', 'conversation'];

function kindIcon(kind: NavSearchKind, key?: string) {
  if (kind === 'route' && key) {
    const nav = navItemByKey(key);
    if (nav) return nav.icon;
  }
  switch (kind) {
    case 'incident':
      return Bell;
    case 'device':
      return HardDrive;
    case 'report':
      return BarChart2;
    case 'conversation':
      return MessageSquare;
    case 'route':
    default:
      return Compass;
  }
}

function routeCategoryLabel(item: Pick<NavItem, 'key' | 'group'>, t: (key: string) => string) {
  if (item.group && item.group !== item.key) return t(`nav.${item.group}`);
  if (item.key === 'settings') return t('nav.settings');
  if (item.group === item.key || item.key === 'knowledge') return t('nav.tools');
  return t('nav.workspace');
}

interface PaletteEntry {
  id: string;
  kind: NavSearchKind;
  key?: string;
  title: string;
  subtitle?: string;
  subtitleMono?: boolean;
  path: string;
}

/** Global search/jump trigger button placed in the sidebar header. */
export function CommandPaletteTrigger({ folded }: { folded?: boolean }) {
  const { t } = useTranslation();
  const label = t('commandPalette.trigger');
  const button = (
    <button
      type="button"
      onClick={commandPalette.open}
      aria-label={label}
      aria-keyshortcuts={isMac ? 'Meta+K' : 'Control+K'}
      className="nav-action nav-search"
    >
      <Search size={16} strokeWidth={1.8} aria-hidden />
      {!folded && <>
        <span className="truncate">{label}</span>
        <kbd aria-hidden>{searchShortcut}</kbd>
      </>}
    </button>
  );

  if (folded) {
    return (
      <Tooltip
        side="right"
        sideOffset={14}
        content={
          <span className="flex items-center gap-2">
            {label}
            <span className="font-mono text-dim">{searchShortcut}</span>
          </span>
        }
      >
        {button}
      </Tooltip>
    );
  }
  return button;
}

/** Global ⌘K / Ctrl+K command palette backed by GET /api/v1/nav/search. */
export function CommandPalette({ user }: { user: User }) {
  const { t } = useTranslation(['common', 'ui']);
  const navigate = useNavigate();
  const open = usePaletteOpen();
  // Search may need translated incident titles. Keep shortcuts and quick routes usable while they load.
  const { ready: titlesReady } = useTranslation(open ? 'incidents' : 'common', { useSuspense: false });
  const [query, setQuery] = useState('');
  const [debounced, setDebounced] = useState('');
  const [activeIndex, setActiveIndex] = useState(0);
  const inputRef = useRef<HTMLInputElement>(null);
  const returnFocus = useRef<HTMLElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const listId = useId();

  useEffect(() => {
    const timer = window.setTimeout(() => setDebounced(query), 180);
    return () => window.clearTimeout(timer);
  }, [query]);

  useEffect(() => {
    if (!open) {
      setQuery('');
      setDebounced('');
      setActiveIndex(0);
    }
  }, [open]);

  // Global ⌘K / Ctrl+K handler; yields only to interactive terminal / code editors and IME composition.
  useEffect(() => {
    function onKeyDown(event: KeyboardEvent) {
      if (event.defaultPrevented || event.isComposing || event.shiftKey || event.altKey || event.repeat) return;
      if (event.key.toLowerCase() !== 'k' && event.code !== 'KeyK') return;
      if (!(isMac ? event.metaKey && !event.ctrlKey : event.ctrlKey && !event.metaKey)) return;
      const target = event.target as HTMLElement | null;
      if (target?.closest?.('.xterm, .cm-editor, .monaco-editor')) return;
      event.preventDefault();
      commandPalette.toggle();
    }
    window.addEventListener('keydown', onKeyDown);
    return () => window.removeEventListener('keydown', onKeyDown);
  }, []);

  const search = useNavSearch(debounced, open, 5);
  const trimmed = query.trim();
  const isQueryActive = trimmed.length > 0;
  const isCurrentQuery = isQueryActive && trimmed === debounced.trim();
  const searching = isQueryActive && (!isCurrentQuery || search.isFetching);

  const quickEntries = useMemo<PaletteEntry[]>(
    () =>
      allNavItems
        .filter(item => canAccessItem(item, user.role))
        .map(item => ({
          id: `quick:${item.key}`,
          kind: 'route' as const,
          key: item.key,
          title: t(item.labelKey),
          subtitle: routeCategoryLabel(item, t),
          subtitleMono: false,
          path: item.path,
        })),
    [user.role, t],
  );

  const groupedResults = useMemo<{ kind: NavSearchKind; items: PaletteEntry[] }[]>(() => {
    if (!isQueryActive) {
      return quickEntries.length > 0 ? [{ kind: 'route', items: quickEntries }] : [];
    }
    if (!isCurrentQuery) return [];
    const rawItems: NavSearchItem[] = search.data?.items ?? [];
    const byKind = new Map<NavSearchKind, PaletteEntry[]>();
    for (const k of kindOrder) byKind.set(k, []);

    rawItems.forEach((item, index) => {
      if (!canVisitPath(item.path, user.role)) return;
      const nav = item.kind === 'route' && item.key ? navItemByKey(item.key) : undefined;
      const localizedTitle = nav ? t(nav.labelKey, { defaultValue: item.title }) : titlesReady ? incidentTitle(item, t) : item.title;
      const subtitle = nav ? routeCategoryLabel(nav, t) : item.path;
      const bucket = byKind.get(item.kind);
      if (bucket) {
        bucket.push({
          id: `${item.kind}:${item.path}:${index}`,
          kind: item.kind,
          key: item.key,
          title: localizedTitle,
          subtitle,
          subtitleMono: !nav,
          path: item.path,
        });
      }
    });

    const groups: { kind: NavSearchKind; items: PaletteEntry[] }[] = [];
    for (const k of kindOrder) {
      const entries = byKind.get(k);
      if (entries && entries.length > 0) groups.push({ kind: k, items: entries });
    }
    return groups;
  }, [isQueryActive, isCurrentQuery, quickEntries, search.data?.items, user.role, t, titlesReady]);

  const flatEntries = useMemo(() => groupedResults.flatMap(g => g.items), [groupedResults]);
  const entryIndexMap = useMemo(() => {
    const map = new Map<string, number>();
    flatEntries.forEach((entry, index) => map.set(entry.id, index));
    return map;
  }, [flatEntries]);

  useEffect(() => {
    setActiveIndex(0);
  }, [debounced, isQueryActive]);

  useEffect(() => {
    if (activeIndex >= flatEntries.length && flatEntries.length > 0) {
      setActiveIndex(0);
    }
  }, [activeIndex, flatEntries.length]);

  useEffect(() => {
    const active = flatEntries[activeIndex];
    if (!active || !listRef.current) return;
    const node = listRef.current.querySelector<HTMLElement>(`[data-entry-id="${CSS.escape(active.id)}"]`);
    node?.scrollIntoView({ block: 'nearest' });
  }, [activeIndex, flatEntries]);

  function selectEntry(entry: PaletteEntry) {
    commandPalette.close();
    void navigate(entry.path);
  }

  function handleKeyDown(event: ReactKeyboardEvent<HTMLInputElement>) {
    if (event.nativeEvent.isComposing || event.key === 'Process') return;
    if (flatEntries.length === 0) return;

    if (event.key === 'ArrowDown') {
      event.preventDefault();
      setActiveIndex(i => (i + 1) % flatEntries.length);
    } else if (event.key === 'ArrowUp') {
      event.preventDefault();
      setActiveIndex(i => (i - 1 + flatEntries.length) % flatEntries.length);
    } else if (event.key === 'Home') {
      event.preventDefault();
      setActiveIndex(0);
    } else if (event.key === 'End') {
      event.preventDefault();
      setActiveIndex(flatEntries.length - 1);
    } else if (event.key === 'Enter') {
      const target = flatEntries[activeIndex];
      if (target) {
        event.preventDefault();
        selectEntry(target);
      }
    }
  }

  const failedKinds = search.data?.failed ?? [];
  const showEmpty = isCurrentQuery && !searching && !search.isError && flatEntries.length === 0;
  const activeEntry = flatEntries[activeIndex];

  return (
    <DialogPrimitive.Root open={open} onOpenChange={next => (next ? commandPalette.open() : commandPalette.close())}>
      <DialogPrimitive.Portal>
        <DialogPrimitive.Overlay className="ui-overlay fixed inset-0 z-50 bg-scrim" />
        <DialogPrimitive.Content
          aria-describedby={undefined}
          onOpenAutoFocus={event => {
            event.preventDefault();
            returnFocus.current = document.activeElement instanceof HTMLElement ? document.activeElement : null;
            inputRef.current?.focus();
          }}
          onCloseAutoFocus={event => {
            if (!returnFocus.current?.isConnected) return;
            event.preventDefault();
            returnFocus.current.focus({ preventScroll: true });
          }}
          className="ui-pop command-palette"
        >
          <DialogPrimitive.Title className="sr-only">{t('commandPalette.title')}</DialogPrimitive.Title>

          <div className="command-input">
            <Search size={19} strokeWidth={1.8} aria-hidden className="shrink-0 text-accent-fg" />
            <input
              ref={inputRef}
              type="text"
              role="combobox"
              aria-autocomplete="list"
              autoComplete="off"
              data-quiet-focus
              aria-expanded={open}
              aria-controls={listId}
              aria-activedescendant={activeEntry ? `${listId}-${activeEntry.id}` : undefined}
              aria-label={t('commandPalette.placeholder')}
              value={query}
              onChange={event => setQuery(event.target.value)}
              onKeyDown={handleKeyDown}
              maxLength={100}
              placeholder={t('commandPalette.placeholder')}
              className="min-w-0 flex-1 bg-transparent text-sm text-fg outline-none placeholder:text-dim"
            />
            {searching && (
              <span className="shrink-0 text-dim">
                <Spinner size={15} />
              </span>
            )}
            {query && (
              <button
                type="button"
                aria-label={t('commandPalette.clear')}
                onClick={() => {
                  setQuery('');
                  setDebounced('');
                  inputRef.current?.focus();
                }}
                className="command-clear"
              >
                <CircleX size={15} aria-hidden />
              </button>
            )}
            <DialogPrimitive.Close aria-label={t('ui:dialog.close')}>
              <X size={17} aria-hidden />
            </DialogPrimitive.Close>
          </div>

          {isCurrentQuery && failedKinds.length > 0 && (
            <div className="border-b border-panel-2 px-3 py-2">
              <WarningBanner
                title={t('commandPalette.partialFailed', {
                  sources: failedKinds.map(k => t(`commandPalette.kinds.${k}`, { defaultValue: k })).join('、'),
                })}
              />
            </div>
          )}

          {isCurrentQuery && search.isError && (
            <div className="border-b border-panel-2 px-3 py-2">
              <WarningBanner title={t('commandPalette.error')} actions={
                <Button size="sm" loading={search.isFetching} onClick={() => void search.refetch()}>{t('retry')}</Button>
              } />
            </div>
          )}

          <div ref={listRef} id={listId} role="listbox" aria-label={t('commandPalette.title')} aria-busy={searching} className="command-list">
            {showEmpty && (
              <div role="status" className="break-words px-3 py-8 text-center text-sm text-dim">
                {t('commandPalette.empty', { query: trimmed })}
              </div>
            )}

            {searching && flatEntries.length === 0 && (
              <div className="space-y-1.5 p-2">
                {[0, 1, 2].map(n => (
                  <div key={n} className="h-9 animate-pulse rounded-lg bg-panel-2/60" />
                ))}
              </div>
            )}

            {groupedResults.map(group => {
              return (
                <div key={group.kind} role="group" aria-labelledby={`${listId}-group-${group.kind}`}>
                  <div id={`${listId}-group-${group.kind}`} className="command-heading">
                    {isQueryActive ? t(`commandPalette.kinds.${group.kind}`, { defaultValue: group.kind }) : t('commandPalette.quickRoutes')}
                    <span>{group.items.length}</span>
                  </div>
                  {group.items.map(entry => {
                    const index = entryIndexMap.get(entry.id) ?? -1;
                    const isActive = index === activeIndex;
                    const Icon = kindIcon(entry.kind, entry.key);
                    return (
                      <button
                        key={entry.id}
                        id={`${listId}-${entry.id}`}
                        type="button"
                        role="option"
                        tabIndex={-1}
                        aria-selected={isActive}
                        data-entry-id={entry.id}
                        onMouseMove={() => { if (!isActive) setActiveIndex(index); }}
                        onClick={() => selectEntry(entry)}
                        className="command-option"
                      >
                        <Icon size={16} strokeWidth={1.8} aria-hidden />
                        <span className="min-w-0 flex-1 truncate">{entry.title}</span>
                        {entry.subtitle && (
                          <span title={entry.path} className={entry.subtitleMono ? 'command-path font-mono' : 'command-path'}>{entry.subtitle}</span>
                        )}
                        <CornerDownLeft size={14} aria-hidden />
                      </button>
                    );
                  })}
                </div>
              );
            })}
          </div>

          <div className="command-footer">
            <div className="flex items-center gap-3">
              <span>{t('commandPalette.hints.navigate')}</span>
              <span>{t('commandPalette.hints.select')}</span>
              <span>{t('commandPalette.hints.close')}</span>
            </div>
            <kbd>{searchShortcut}</kbd>
          </div>
        </DialogPrimitive.Content>
      </DialogPrimitive.Portal>
    </DialogPrimitive.Root>
  );
}
