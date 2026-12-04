import { ArrowUp, Download, Eye, EyeOff, File, FileQuestion, FileSymlink, Folder, FolderSymlink, House, Pencil, RefreshCw, Upload, X } from 'lucide-react';
import { useEffect, useMemo, useRef, useState, useSyncExternalStore, type DragEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../../lib/api';
import { formatRecent } from '../../../lib/format';
import { useTimezone } from '../../../lib/session';
import { Button, ConfirmDialog, EmptyState, Tooltip } from '../../../ui';
import { cx } from '../../../ui/cx';
import { joinPath, parentPath, reasonOf, useFiles, type FileEntry, type WindowDetail } from './api';
import { BarButton } from './bits';
import { displayName, displayPath, editablePath, parseTyped } from './rawpath';
import type { TransferItem, TransferQueue } from './transfers';
import { TransferList } from './TransferList';
import { formatBytes } from './util';

const collator = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });

const kindOrder = (entry: FileEntry) => (entry.kind === 'dir' || (entry.kind === 'link' && entry.link_kind === 'dir') ? 0 : 1);

function EntryIcon({ entry }: { entry: FileEntry }) {
  const className = 'shrink-0';
  if (entry.kind === 'dir') return <Folder size={14} aria-hidden className={cx(className, 'text-accent-fg')} />;
  if (entry.kind === 'link') return entry.link_kind === 'dir' ? <FolderSymlink size={14} aria-hidden className={cx(className, 'text-accent-fg')} /> : <FileSymlink size={14} aria-hidden className={cx(className, 'text-info')} />;
  if (entry.kind === 'other') return <FileQuestion size={14} aria-hidden className={cx(className, 'text-dim')} />;
  return <File size={14} aria-hidden className={cx(className, 'text-muted')} />;
}

function Breadcrumb({ path, onGo, onEdit }: { path: string; onGo: (path: string) => void; onEdit: () => void }) {
  const { t } = useTranslation('terminalWorkspace');
  const parts = path.split('/').filter(Boolean);
  const list = useRef<HTMLOListElement>(null);
  useEffect(() => { list.current?.scrollTo({ left: list.current.scrollWidth }); }, [path]);
  return (
    <nav aria-label={t('files.breadcrumb')} className="flex min-w-0 flex-1 cursor-text items-center rounded-md hover:bg-panel-2/60" onClick={event => { if (event.target === event.currentTarget || event.target === list.current) onEdit(); }}>
      <ol ref={list} className="m-0 flex min-w-0 list-none items-center overflow-x-auto p-0 font-mono text-xs [scrollbar-width:none]">
        <li className="shrink-0"><button type="button" onClick={() => onGo('/')} className="rounded px-1 py-0.5 text-dim hover:bg-panel-2 hover:text-fg">/</button></li>
        {parts.map((part, index) => {
          const target = `/${parts.slice(0, index + 1).join('/')}`;
          const last = index === parts.length - 1;
          return (
            <li key={target} className="flex shrink-0 items-center">
              {index > 0 && <span aria-hidden className="text-line-strong">/</span>}
              <button type="button" aria-current={last ? 'location' : undefined} onClick={() => onGo(target)} className={cx('max-w-[160px] truncate rounded px-1 py-0.5 hover:bg-panel-2', last ? 'text-fg' : 'text-dim hover:text-fg')}>{displayName(part)}</button>
            </li>
          );
        })}
        <li aria-hidden className="w-6 shrink-0 self-stretch" />
      </ol>
    </nav>
  );
}

/**
 * The remote files of the window: browse, download and upload (each only when the approval allows it).
 * Transfers run in the workspace's queue, so they go on when the panel closes.
 */
export function FilesPanel({ window: win, queue, onClose, onRefreshWindow }: { window: WindowDetail; queue: TransferQueue; onClose: () => void; onRefreshWindow: () => void }) {
  const { t } = useTranslation('terminalWorkspace');
  const timezone = useTimezone();
  const [path, setPath] = useState('');
  const [editing, setEditing] = useState(false);
  const [hidden, setHidden] = useState(false);
  const [dropping, setDropping] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);
  const [cursor, setCursor] = useState(0);
  const [ask, setAsk] = useState<{ names: string[]; confirm: () => void } | null>(null);
  const files = useFiles(win.id, path, true);
  // None left under the approver's cap: nothing more can be sent either way.
  const exhausted = useSyncExternalStore(queue.subscribe, () => queue.left() <= 0);
  // Until the first listing is in, the directory (the home one) is not known: nothing can go into it yet.
  const canUpload = win.upload && !exhausted && !!files.data;
  const mayDownload = win.download && !exhausted;
  const fileInput = useRef<HTMLInputElement>(null);
  const listRef = useRef<HTMLDivElement>(null);
  const current = files.data?.path ?? path;

  // Names and times are worked out once per listing, not on every move of the cursor.
  const entries = useMemo(() => (files.data?.entries ?? [])
    .filter(entry => hidden || !entry.name.startsWith('.'))
    .map(entry => ({ entry, name: displayName(entry.name), modified: entry.mtime ? formatRecent(entry.mtime * 1000, timezone) : '' }))
    .sort((a, b) => kindOrder(a.entry) - kindOrder(b.entry) || collator.compare(a.name, b.name)), [files.data, hidden, timezone]);

  useEffect(() => { setCursor(0); }, [current, hidden]);
  useEffect(() => {
    if (!notice) return;
    const timer = window.setTimeout(() => setNotice(null), 4000);
    return () => window.clearTimeout(timer);
  }, [notice]);

  const quotaLeft = () => (win.max_window_bytes > 0 ? win.max_window_bytes - win.transferred_bytes - queue.pendingBytes() : Infinity);

  /** Size and quota checks before anything is sent; a refusal shows in the queue like any failure. */
  function check(direction: 'upload' | 'download', name: string, target: string, size: number): boolean {
    if (win.max_file_bytes > 0 && size > win.max_file_bytes) { queue.refuse(direction, name, target, size, 'too_large'); return false; }
    if (size > quotaLeft()) { queue.refuse(direction, name, target, size, 'window_quota'); return false; }
    return true;
  }

  function upload(list: File[]) {
    if (!canUpload || list.length === 0) return;
    const dir = current;
    const names = new Set((files.data?.entries ?? []).map(entry => entry.name));
    const send = (file: File, overwrite: boolean) => {
      const target = joinPath(dir, file.name);
      if (check('upload', file.name, target, file.size)) queue.upload(file, target, overwrite);
    };
    const clashes = list.filter(file => names.has(file.name));
    list.filter(file => !names.has(file.name)).forEach(file => send(file, false));
    if (clashes.length) setAsk({ names: clashes.map(file => file.name), confirm: () => clashes.forEach(file => send(file, true)) });
  }

  function download(entry: FileEntry) {
    if (!mayDownload || !isFile(entry)) return;
    const target = joinPath(current, entry.name);
    if (check('download', displayName(entry.name), target, entry.size)) queue.download(target, displayName(entry.name), entry.size);
  }

  // The server found the name taken after all: the same question, then the same upload with overwrite.
  useEffect(() => {
    conflictHandler.current = (item: TransferItem) => setAsk({ names: [item.name], confirm: () => queue.retry(item.key, true) });
    return () => { conflictHandler.current = null; };
  }, [queue]);

  function open(entry: FileEntry) {
    if (isDir(entry)) setPath(joinPath(current, entry.name));
    else download(entry);
  }

  function onDrop(event: DragEvent) {
    event.preventDefault();
    setDropping(false);
    if (!canUpload) return;
    const items = Array.from(event.dataTransfer.items ?? []);
    const folders = items.some(item => item.kind === 'file' && item.webkitGetAsEntry?.()?.isDirectory);
    const list = Array.from(event.dataTransfer.files).filter((_, index) => !items[index]?.webkitGetAsEntry?.()?.isDirectory);
    if (folders) setNotice(t('files.noFolders'));
    upload(list);
  }

  // A file operation's refusal reads like the same refusal of a transfer; anything else as the server put it.
  const listError = (error: Error) => (error instanceof ApiError && error.code?.startsWith('terminal.transfer_') ? t(`reason.${reasonOf(error)}`, { defaultValue: error.message }) : error.message);

  const rowId = (index: number) => `file-row-${win.id}-${index}`;

  return (
    <aside
      aria-label={t('files.title')}
      className="relative flex h-full min-h-0 flex-col bg-panel"
      onDragEnter={event => { if (win.upload && event.dataTransfer.types.includes('Files')) { event.preventDefault(); setDropping(canUpload); } }}
      onDragOver={event => { if (win.upload && event.dataTransfer.types.includes('Files')) { event.preventDefault(); event.dataTransfer.dropEffect = canUpload ? 'copy' : 'none'; } }}
      onDragLeave={event => { if (!event.currentTarget.contains(event.relatedTarget as Node | null)) setDropping(false); }}
      onDrop={onDrop}
    >
      <div className="flex h-9 shrink-0 items-center gap-0.5 border-b border-panel-2 pl-3 pr-1.5">
        <h2 className="min-w-0 flex-1 truncate text-[13px] font-semibold">{t('files.title')}</h2>
        <BarButton label={t(hidden ? 'files.hideHidden' : 'files.showHidden')} active={hidden} onClick={() => setHidden(value => !value)}>{hidden ? <Eye size={14} aria-hidden /> : <EyeOff size={14} aria-hidden />}</BarButton>
        <BarButton label={t('files.refresh')} onClick={() => void files.refetch()}><RefreshCw size={13} aria-hidden className={cx(files.isFetching && 'animate-spin')} /></BarButton>
        {win.upload && <BarButton label={exhausted ? t('transfers.limitReached') : t('files.upload')} disabled={!canUpload} onClick={() => fileInput.current?.click()}><Upload size={14} aria-hidden /></BarButton>}
        <BarButton label={t('cmd.files')} shortcut="E" onClick={onClose}><X size={14} aria-hidden /></BarButton>
        <input ref={fileInput} type="file" multiple hidden onChange={event => { upload(Array.from(event.target.files ?? [])); event.target.value = ''; }} />
      </div>

      <div className="flex h-8 shrink-0 items-center gap-0.5 border-b border-panel-2 px-1.5">
        <BarButton label={t('files.home')} className="size-6" onClick={() => setPath('')}><House size={13} aria-hidden /></BarButton>
        <BarButton label={t('files.up')} className="size-6" disabled={!current || current === '/'} onClick={() => setPath(parentPath(current))}><ArrowUp size={13} aria-hidden /></BarButton>
        {editing ? (
          <input
            autoFocus
            aria-label={t('files.path')}
            defaultValue={editablePath(current)}
            spellCheck={false}
            onFocus={event => event.currentTarget.select()}
            onKeyDown={event => {
              if (event.key === 'Enter') { setPath(normalPath(parseTyped(event.currentTarget.value.trim()))); setEditing(false); }
              if (event.key === 'Escape') { event.stopPropagation(); setEditing(false); }
            }}
            onBlur={() => setEditing(false)}
            data-quiet-focus
            className="h-6 min-w-0 flex-1 rounded-md border border-accent-fg bg-bg px-1.5 font-mono text-xs text-fg outline-none"
          />
        ) : (
          <>
            <Breadcrumb path={current} onGo={setPath} onEdit={() => setEditing(true)} />
            <BarButton label={t('files.editPath')} className="size-6" onClick={() => setEditing(true)}><Pencil size={12} aria-hidden /></BarButton>
          </>
        )}
      </div>

      <div className="flex h-7 shrink-0 items-center gap-2 border-b border-panel-2 px-3 text-[11px] text-dim">
        <span className="min-w-0 flex-1">{t('files.name')}</span><span className="w-14 shrink-0 text-right">{t('files.size')}</span><span className="w-[76px] shrink-0 text-right">{t('files.modified')}</span>
      </div>

      <div className="relative min-h-0 flex-1">
        {files.isPending ? (
          <div role="status" aria-label={t('files.loading')} className="flex flex-col gap-2 px-3 py-2.5">
            {[68, 52, 80, 44, 60, 72].map((width, index) => <span key={index} className="ui-skeleton h-3.5 rounded" style={{ width: `${width}%` }} />)}
          </div>
        ) : files.isError && !files.data ? (
          <EmptyState
            compact
            tone="bad"
            title={listError(files.error)}
            action={(
              <div className="flex gap-2">
                <Button size="sm" onClick={() => void files.refetch()}>{t('files.retry')}</Button>
                {path !== '' && <Button size="sm" variant="ghost" onClick={() => setPath('')}>{t('files.home')}</Button>}
              </div>
            )}
          />
        ) : entries.length === 0 ? (
          <EmptyState compact title={t('files.empty')} />
        ) : (
          <div
            ref={listRef}
            role="listbox"
            aria-label={displayPath(current)}
            tabIndex={0}
            aria-activedescendant={rowId(cursor)}
            className="ui-swap h-full overflow-y-auto py-1 outline-none"
            data-quiet-focus
            key={current}
            onKeyDown={event => {
              const last = entries.length - 1;
              let next = cursor;
              if (event.key === 'ArrowDown') next = Math.min(last, cursor + 1);
              else if (event.key === 'ArrowUp') next = Math.max(0, cursor - 1);
              else if (event.key === 'Home') next = 0;
              else if (event.key === 'End') next = last;
              else if (event.key === 'PageDown') next = Math.min(last, cursor + 10);
              else if (event.key === 'PageUp') next = Math.max(0, cursor - 10);
              else if (event.key === 'Enter') { event.preventDefault(); if (entries[cursor]) open(entries[cursor].entry); return; }
              else if (event.key === 'Backspace') { event.preventDefault(); setPath(parentPath(current)); return; }
              else return;
              event.preventDefault();
              setCursor(next);
              document.getElementById(rowId(next))?.scrollIntoView({ block: 'nearest' });
            }}
          >
            {entries.map(({ entry, name, modified }, index) => {
              const file = isFile(entry);
              const dir = isDir(entry);
              const canDownload = mayDownload && file;
              const rowTip = entry.kind === 'link' && !entry.link_kind
                ? t('files.brokenLink')
                : entry.kind === 'other'
                  ? t('files.notRegular')
                  : undefined;
              const row = (
                <div
                  key={entry.name}
                  id={rowId(index)}
                  role="option"
                  aria-selected={index === cursor}
                  onClick={() => setCursor(index)}
                  onDoubleClick={() => open(entry)}
                  className={cx(
                    'group flex h-7 cursor-default select-none items-center gap-2 px-3 text-xs',
                    index === cursor ? 'bg-selected' : 'hover:bg-panel-2/60',
                    entry.kind === 'other' || (entry.kind === 'link' && !entry.link_kind) ? 'text-dim' : 'text-fg',
                  )}
                >
                  <span className="relative flex min-w-0 flex-1 items-center gap-2">
                    <EntryIcon entry={entry} />
                    <Tooltip content={name}>
                      <span className={cx('min-w-0 flex-1 truncate font-mono', entry.kind === 'link' && 'italic')}>{name}</span>
                    </Tooltip>
                    {canDownload && (
                      <button
                        type="button"
                        tabIndex={-1}
                        aria-label={t('files.download', { name })}
                        onClick={event => { event.stopPropagation(); download(entry); }}
                        className="motion-fast absolute right-0 grid size-5 place-items-center rounded bg-panel-2 text-muted opacity-0 transition-opacity hover:text-fg group-hover:opacity-100 group-aria-selected:opacity-100"
                      >
                        <Download size={12} aria-hidden />
                      </button>
                    )}
                  </span>
                  <span className="w-14 shrink-0 text-right text-[11px] tabular-nums text-dim">{dir ? '' : formatBytes(entry.size)}</span>
                  <span className="w-[76px] shrink-0 truncate text-right text-[11px] tabular-nums text-dim">{modified}</span>
                </div>
              );
              return rowTip ? <Tooltip key={entry.name} content={rowTip}>{row}</Tooltip> : row;
            })}
            {files.data?.truncated && <p role="status" className="px-3 py-2 text-[11px] text-warn">{t('files.truncated')}</p>}
          </div>
        )}

        <div
          aria-hidden={!dropping}
          className={cx('motion-fast pointer-events-none absolute inset-1.5 grid place-items-center rounded-lg border border-dashed border-accent-fg bg-accent-soft/80 transition-opacity', dropping ? 'opacity-100' : 'opacity-0')}
        >
          <span className="flex max-w-[80%] flex-col items-center gap-1 text-center text-[13px] text-accent-text">
            <Upload size={18} aria-hidden />
            <span className="break-all font-mono text-xs">{displayPath(current)}</span>
          </span>
        </div>
        {notice && <p role="status" className="ui-reveal absolute inset-x-2 bottom-2 rounded-md border border-warn/40 bg-warn-soft px-2.5 py-1.5 text-xs text-warn">{notice}</p>}
      </div>

      <TransferList queue={queue} transfers={win.transfers ?? []} max={win.max_transfers ?? null} />

      <ConfirmDialog
        open={!!ask}
        onOpenChange={value => { if (!value) setAsk(null); }}
        title={ask && ask.names.length > 1 ? t('files.overwriteMany', { n: ask.names.length }) : t('files.overwriteOne', { name: ask?.names[0] ?? '' })}
        confirm={t('files.overwrite')}
        onConfirm={() => { ask?.confirm(); setAsk(null); onRefreshWindow(); }}
      >
        {ask && ask.names.length > 1 ? <span className="break-all font-mono text-xs">{ask.names.join(', ')}</span> : t('files.overwriteText')}
      </ConfirmDialog>
    </aside>
  );
}

/** A typed path as the device takes it: no doubled or trailing slashes (the root stays). */
function normalPath(path: string): string {
  return path.replace(/\/{2,}/g, '/').replace(/(.)\/$/, '$1') || '/';
}

function isDir(entry: FileEntry) {
  return entry.kind === 'dir' || (entry.kind === 'link' && entry.link_kind === 'dir');
}

function isFile(entry: FileEntry) {
  return entry.kind === 'file' || (entry.kind === 'link' && entry.link_kind === 'file');
}

/** Where the workspace's queue reports a 409 from the server: the open panel asks about it. */
export const conflictHandler: { current: ((item: TransferItem) => void) | null } = { current: null };
