import { MoreHorizontal, PanelLeftClose, Pencil, Search, SquarePen, Trash2 } from 'lucide-react';
import { useEffect, useMemo, useRef, useState, useSyncExternalStore } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { dayKey } from '../../lib/format';
import { Button, ConfirmDialog, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger, IconButton, toast } from '../../ui';
import { useTimezone } from '../incidents/time';
import { useConversations, useDeleteConversation, useRenameConversation } from './api';
import type { Conversation } from './types';

/**
 * Whether the conversation pane is folded away. Kept per browser; storage that is blocked or
 * cleared simply starts it open.
 */
const storageKey = 'picus.assistant.paneOpen';

function stored() {
  try {
    return localStorage.getItem(storageKey) !== '1';
  } catch {
    return true;
  }
}

let folded = stored();
const listeners = new Set<() => void>();

export const paneFold = {
  open() {
    if (!folded) return;
    folded = false;
    try {
      localStorage.setItem(storageKey, '1');
    } catch {
      // Not remembered past this page; it still opens.
    }
    for (const listener of listeners) listener();
  },
  toggle() {
    folded = !folded;
    try {
      localStorage.setItem(storageKey, folded ? '0' : '1');
    } catch {
      // Not remembered past this page; it still folds.
    }
    for (const listener of listeners) listener();
  },
};

function subscribe(onChange: () => void) {
  listeners.add(onChange);
  return () => listeners.delete(onChange);
}

export const usePaneFolded = () => useSyncExternalStore(subscribe, () => folded);

// Below this the conversation gets too little room beside the pane: the pane becomes a drawer.
const narrowQuery = '(width < 64rem)';
function subscribeNarrow(onChange: () => void) {
  const media = window.matchMedia(narrowQuery);
  media.addEventListener('change', onChange);
  return () => media.removeEventListener('change', onChange);
}
export const usePaneNarrow = () => useSyncExternalStore(subscribeNarrow, () => window.matchMedia(narrowQuery).matches);

/** The pane's width; its content keeps it while the pane folds, so nothing reflows on the way. */
export const paneWidth = 'w-[264px]';

type Group = 'today' | 'yesterday' | 'earlier';
const groupOrder: Group[] = ['today', 'yesterday', 'earlier'];

function groupByDay(items: Conversation[], timezone: string | undefined) {
  const today = dayKey(new Date(), timezone);
  const yesterday = dayKey(Date.now() - 86_400_000, timezone);
  const groups = new Map<Group, Conversation[]>();
  for (const item of items) {
    const day = dayKey(item.updated_at, timezone);
    const group: Group = day === today ? 'today' : day === yesterday ? 'yesterday' : 'earlier';
    groups.set(group, [...(groups.get(group) ?? []), item]);
  }
  return groupOrder.filter(group => groups.has(group)).map(group => ({ group, items: groups.get(group) ?? [] }));
}

/** One conversation in the list: a link, with rename and delete behind the row's menu (hover, or a right click). */
function Row({ item, current, onDelete }: { item: Conversation; current: boolean; onDelete: (item: Conversation) => void }) {
  const { t } = useTranslation('assistant');
  const [menu, setMenu] = useState(false);
  const [editing, setEditing] = useState(false);
  const [text, setText] = useState('');
  // The menu would hand focus back to its button as it closes; the rename field takes it instead.
  const renamingRef = useRef(false);
  const inputRef = useRef<HTMLInputElement>(null);
  const rename = useRenameConversation(String(item.id));
  const title = item.title || t('newConversation');

  useEffect(() => {
    if (editing) inputRef.current?.select();
  }, [editing]);

  function save() {
    // Enter, then the blur of the field as it is disabled, must not send the name twice.
    if (!editing || rename.isPending) return;
    const next = text.trim();
    if (next === '' || next === item.title) return setEditing(false);
    rename.mutate(next, {
      onSuccess: () => setEditing(false),
      onError: error => toast({ title: t('title.renameFailed', { error: error.message }), tone: 'bad' }),
    });
  }

  if (editing) {
    return (
      <li className="relative">
        <input
          ref={inputRef}
          data-quiet-focus=""
          aria-label={t('title.field')}
          value={text}
          maxLength={100}
          disabled={rename.isPending}
          onChange={event => setText(event.target.value)}
          onBlur={save}
          onKeyDown={event => {
            if (event.nativeEvent.isComposing) return;
            if (event.key === 'Enter') {
              event.preventDefault();
              save();
            } else if (event.key === 'Escape') {
              event.preventDefault();
              setEditing(false);
            }
          }}
          className="ui-reveal h-8 w-full rounded-lg border border-accent-fg/50 bg-panel px-2.5 text-[13px] text-fg outline-none"
        />
      </li>
    );
  }

  return (
    <li
      data-conversation-row=""
      className="group/row relative"
      onContextMenu={event => {
        event.preventDefault();
        setMenu(true);
      }}
    >
      <Link
        to={`/assistant/${item.id}`}
        aria-current={current ? 'page' : undefined}
        title={title}
        className={`motion-fast flex h-8 items-center rounded-lg pl-2.5 pr-2 text-[13px] transition-[background-color,color,padding] group-hover/row:pr-8 group-focus-within/row:pr-8 ${
          current ? 'bg-bubble font-medium text-fg' : 'text-muted hover:bg-panel hover:text-fg'
        } ${menu ? 'bg-panel pr-8 text-fg' : ''}`}
      >
        <span className="min-w-0 truncate">{title}</span>
      </Link>
      <DropdownMenu open={menu} onOpenChange={setMenu}>
        <DropdownMenuTrigger asChild>
          <button
            type="button"
            aria-label={t('pane.actions', { title })}
            className="motion-fast absolute right-1 top-1/2 grid size-6 -translate-y-1/2 place-items-center rounded-md text-dim opacity-0 transition-[opacity,background-color,color] hover:bg-line hover:text-fg focus-visible:opacity-100 group-hover/row:opacity-100 data-[state=open]:bg-line data-[state=open]:text-fg data-[state=open]:opacity-100"
          >
            <MoreHorizontal size={15} aria-hidden />
          </button>
        </DropdownMenuTrigger>
        <DropdownMenuContent
          align="start"
          className="min-w-36"
          onCloseAutoFocus={event => {
            if (!renamingRef.current) return;
            renamingRef.current = false;
            event.preventDefault();
          }}
        >
          <DropdownMenuItem
            onSelect={() => {
              renamingRef.current = true;
              rename.reset();
              setText(item.title);
              setEditing(true);
            }}
          >
            <Pencil size={14} aria-hidden className="text-dim" />
            {t('pane.rename')}
          </DropdownMenuItem>
          <DropdownMenuItem tone="danger" onSelect={() => onDelete(item)}>
            <Trash2 size={14} aria-hidden />
            {t('pane.delete')}
          </DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </li>
  );
}

interface ConversationPaneProps {
  /** The conversation open on the page; undefined is a blank new one. */
  currentId: string | undefined;
  onNew: () => void;
  /** Cuts the open conversation's stream before it is deleted. */
  onBeforeDelete: () => void;
  onDeletedCurrent: () => void;
  /** Folds the pane, or closes the drawer it sits in. */
  onClose: () => void;
  closeLabel: string;
}

/** The assistant page's left column: new conversation, search, and the conversations grouped by day. */
export function ConversationPane({ currentId, onNew, onBeforeDelete, onDeletedCurrent, onClose, closeLabel }: ConversationPaneProps) {
  const { t } = useTranslation('assistant');
  const timezone = useTimezone();
  const [query, setQuery] = useState('');
  // The server lists up to 100; the search runs over those.
  const conversations = useConversations(100);
  const items = conversations.data?.items ?? [];
  const [target, setTarget] = useState<Conversation | null>(null);
  const remove = useDeleteConversation(target ? String(target.id) : '');

  const groups = useMemo(() => {
    const needle = query.trim().toLowerCase();
    const untitled = t('newConversation').toLowerCase();
    const shown = needle ? items.filter(item => (item.title ? item.title.toLowerCase() : untitled).includes(needle)) : items;
    return groupByDay(shown, timezone);
  }, [items, query, t, timezone]);

  let list;
  if (conversations.isPending) {
    list = (
      <div aria-hidden className="flex flex-col gap-1.5 px-1 pt-7">
        {[72, 56, 64, 48].map(width => <div key={width} className="ui-skeleton h-6 rounded-md" style={{ width: `${width}%` }} />)}
      </div>
    );
  } else if (conversations.isError) {
    list = (
      <div role="alert" className="flex flex-col items-start gap-2 px-2.5 pt-3">
        <p className="m-0 text-[13px] leading-5 text-bad">{t('drawer.recentFailed', { error: conversations.error.message })}</p>
        <Button size="sm" onClick={() => void conversations.refetch()}>{t('page.retry')}</Button>
      </div>
    );
  } else if (groups.length === 0) {
    list = <p className="m-0 px-2.5 pt-3 text-[13px] text-dim">{items.length === 0 ? t('drawer.noRecent') : t('drawer.noMatch')}</p>;
  } else {
    list = groups.map(({ group, items: rows }) => (
      <section key={group} aria-label={t(`pane.groups.${group}`)} className="flex flex-col">
        <h3 className="m-0 px-2.5 pb-1 pt-4 text-[11px] font-medium leading-4 text-dim first:pt-2">{t(`pane.groups.${group}`)}</h3>
        <ul className="m-0 flex list-none flex-col gap-px p-0">
          {rows.map(item => <Row key={item.id} item={item} current={String(item.id) === currentId} onDelete={next => { remove.reset(); setTarget(next); }} />)}
        </ul>
      </section>
    ));
  }

  return (
    <div className={`flex h-full ${paneWidth} shrink-0 flex-col`}>
      <div className="flex h-12 shrink-0 items-center gap-1 px-2">
        <button
          type="button"
          onClick={onNew}
          className="motion-fast flex h-8 min-w-0 flex-1 items-center gap-2 rounded-lg px-2.5 text-[13px] font-medium text-fg transition-[background-color,transform] hover:bg-panel active:scale-[0.98]"
        >
          <SquarePen size={15} aria-hidden className="shrink-0 text-accent-fg" />
          <span className="truncate">{t('newConversation')}</span>
        </button>
        <IconButton label={closeLabel} onClick={onClose}>
          <PanelLeftClose size={16} strokeWidth={1.8} aria-hidden />
        </IconButton>
      </div>
      <div className="shrink-0 px-2 pb-1">
        <label className="motion-fast flex h-8 items-center gap-2 rounded-lg border border-line bg-panel/60 px-2.5 transition-colors focus-within:border-line-strong focus-within:bg-panel">
          <Search size={14} aria-hidden className="shrink-0 text-dim" />
          <input
            type="search"
            data-quiet-focus=""
            placeholder={t('drawer.search')}
            aria-label={t('drawer.search')}
            value={query}
            onChange={event => setQuery(event.target.value)}
            onKeyDown={event => event.key === 'Escape' && query !== '' && (event.preventDefault(), setQuery(''))}
            className="h-full min-w-0 flex-1 border-0 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim [&::-webkit-search-cancel-button]:hidden"
          />
        </label>
      </div>
      <nav aria-label={t('drawer.recent')} className="min-h-0 flex-1 overflow-y-auto overflow-x-hidden px-2 pb-3 [scrollbar-color:var(--color-line-strong)_transparent] [scrollbar-width:thin]">
        {list}
      </nav>
      <ConfirmDialog
        open={target !== null}
        onOpenChange={open => {
          if (!open) setTarget(null);
        }}
        title={t('title.delete')}
        confirm={t('title.deleteAction')}
        pending={remove.isPending}
        error={remove.isError ? t('title.deleteFailed', { error: remove.error.message }) : undefined}
        onConfirm={() => {
          if (!target) return;
          const isCurrent = String(target.id) === currentId;
          if (isCurrent) onBeforeDelete();
          remove.mutate(undefined, {
            onSuccess: () => {
              setTarget(null);
              if (isCurrent) onDeletedCurrent();
            },
          });
        }}
      >
        {t('title.confirm')}
      </ConfirmDialog>
    </div>
  );
}
