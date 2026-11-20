import { FileCode2, FlaskConical, History, MoreHorizontal, RotateCcw, Undo2 } from 'lucide-react';
import { useEffect, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import {
  compareVersions, diffValues, issuesOf, previewRollback, useCatalogDomain, useCatalogRestore, useCatalogRollback, useCatalogSave, useCatalogVersions,
  type ApplyMode, type CatalogEntry, type CatalogIssue, type CatalogVersion, type FieldChange, type Layer, type SaveResult,
} from '../../lib/catalog';
import { useSystemInfo } from '../../lib/session';
import { Badge, type Tone } from '../Badge';
import { Button } from '../Button';
import { cx } from '../cx';
import { Dialog, DialogContent, DialogFooter } from '../Dialog';
import { Drawer, useKept } from '../Drawer';
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from '../DropdownMenu';
import { IconButton } from '../IconButton';
import { Input } from '../Input';
import { Spinner } from '../Spinner';
import { Ago } from '../Time';
import { toast } from '../Toast';
import { Tooltip } from '../Tooltip';
import { ChangeList, type FieldSpec } from './describe';

/** Whether the signed-in user may write this category; the server decides per category (some need admin). */
export function useCanEditCatalog(dir: string): boolean {
  return useCatalogDomain(dir).data?.can_edit ?? false;
}

const sourceTone: Record<Layer, Tone> = { builtin: 'neutral', file: 'info', ui: 'accent' };

/** Where the setting in effect comes from: 系统默认 / 服务器文件 / 界面修改. */
export function SourceBadge({ source }: { source: Layer }) {
  const { t } = useTranslation('catalog');
  return (
    <Tooltip content={t(`source.${source}Hint`)}>
      <span tabIndex={0} className="inline-flex rounded outline-offset-2"><Badge tone={sourceTone[source]}>{t(`source.${source}`)}</Badge></span>
    </Tooltip>
  );
}

/** "已生效" / "下次检查时生效" … for a save of this category. */
export function useAppliedText() {
  const { t } = useTranslation('catalog');
  return (mode: ApplyMode) => t(`applied.${mode}`);
}

/** The toast after a save, a restore or a rollback: saved, and when it takes effect. */
export function useSavedToast() {
  const { t } = useTranslation('catalog');
  const applied = useAppliedText();
  return (result: SaveResult, title = t('saved')) => {
    toast({ title, description: result.warnings[0]?.message ?? applied(result.apply_mode), tone: result.warnings.length ? 'warn' : 'ok' });
  };
}

/** Which layer "restore" goes back to, by the layers below the console's. */
export function restoreTarget(entry: Pick<CatalogEntry, 'layers'>): 'file' | 'builtin' | 'none' {
  if (entry.layers.file.length > 0) return 'file';
  return entry.layers.builtin ? 'builtin' : 'none';
}

function NoteInput({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const { t } = useTranslation('catalog');
  return <Input value={value} onChange={e => onChange(e.target.value)} placeholder={t('note.placeholder')} aria-label={t('note.label')} maxLength={500} />;
}

/**
 * The confirmation before saving: what will change, in words, and an optional note for the history.
 * Open it with the form's initial and current values; on confirm, call the save mutation with the note.
 */
export function SaveDialog({ open, onOpenChange, title, changes, fields, pending, error, onConfirm, confirmLabel }: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title?: string;
  changes: FieldChange[];
  fields: FieldSpec[];
  pending?: boolean;
  /** A failure that is not about a field (field problems close the dialog and land on the form). */
  error?: string;
  onConfirm: (note: string) => void;
  confirmLabel?: string;
}) {
  const { t } = useTranslation('catalog');
  const [note, setNote] = useState('');
  useEffect(() => { if (open) setNote(''); }, [open]);
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent title={title ?? t('save.title')} size="md">
        <div className="rounded-lg border border-line bg-bg px-3 py-2.5"><ChangeList changes={changes} fields={fields} /></div>
        <NoteInput value={note} onChange={setNote} />
        {error && <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">{error}</p>}
        <DialogFooter>
          <Button onClick={() => onOpenChange(false)}>{t('cancel')}</Button>
          <Button data-autofocus variant="primary" disabled={pending || changes.length === 0} onClick={() => onConfirm(note.trim())}>
            {pending && <Spinner />}
            {confirmLabel ?? t('save.confirm')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/**
 * Drops the console's layer, previewing what goes back. The wording follows what is below:
 * "恢复为服务器文件中的设置", "恢复默认", or "删除" for an entry only the console has.
 */
export function RestoreDialog<T>({ open, onOpenChange, dir, entry, fields, onDone }: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  dir: string;
  entry: CatalogEntry<T>;
  fields: FieldSpec[];
  onDone?: (result: SaveResult) => void;
}) {
  const { t } = useTranslation('catalog');
  const savedToast = useSavedToast();
  const target = restoreTarget(entry);
  const [note, setNote] = useState('');
  useEffect(() => { if (open) setNote(''); }, [open]);
  const restore = useCatalogRestore(dir, result => {
    onOpenChange(false);
    savedToast(result, t(`restore.done.${target}`));
    onDone?.(result);
  });
  const changes = diffValues(entry.effective, entry.below_value);
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent title={t(`restore.title.${target}`)} size="md">
        {target !== 'none' && <div className="rounded-lg border border-line bg-bg px-3 py-2.5"><ChangeList changes={changes} fields={fields} /></div>}
        {target === 'none' && <p className="m-0 text-[13px] leading-5 text-muted">{t('restore.deleteConsequence')}</p>}
        <NoteInput value={note} onChange={setNote} />
        {restore.error && <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">{restore.error.message}</p>}
        <DialogFooter>
          <Button onClick={() => onOpenChange(false)}>{t('cancel')}</Button>
          <Button data-autofocus variant={target === 'none' ? 'danger' : 'primary'} disabled={restore.isPending}
            onClick={() => restore.mutate({ key: entry.key, note: note.trim(), base_version: entry.version })}>
            {restore.isPending && <Spinner />}
            {t(`restore.confirm.${target}`)}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** For checking against the server: the files behind an entry, read only. Kept out of the main flow. */
export function ConfigFileDialog<T>({ open, onOpenChange, dir, entry }: { open: boolean; onOpenChange: (open: boolean) => void; dir: string; entry: CatalogEntry<T> }) {
  const { t } = useTranslation('catalog');
  const blocks: { label: string; file?: string; yaml: string }[] = [
    { label: t('file.effective'), yaml: entry.effective_yaml ?? '' },
    ...(entry.layers.ui ? [{ label: t('source.ui'), file: `${dir}/${entry.layers.ui.file}`, yaml: entry.layers.ui.yaml }] : []),
    ...entry.layers.file.map(f => ({ label: t('source.file'), file: `${dir}/${f.file}${f.index >= 0 ? `[${f.index}]` : ''}`, yaml: f.yaml })),
    ...(entry.layers.builtin ? [{ label: t('source.builtin'), file: entry.layers.builtin.file, yaml: entry.layers.builtin.yaml }] : []),
  ];
  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent title={t('file.title')} size="lg" align="top">
        <div data-autofocus tabIndex={-1} className="flex flex-col gap-3 outline-none">
          {blocks.map((b, i) => (
            <section key={i} className="flex flex-col gap-1">
              <div className="flex items-baseline gap-2 text-xs">
                <span className="font-medium text-muted">{b.label}</span>
                {b.file && <span className="truncate font-mono text-dim">{b.file}</span>}
              </div>
              <pre className="m-0 max-h-72 overflow-auto rounded-lg border border-line bg-code-bg px-3 py-2 font-mono text-[12px] leading-5 text-code-fg">{b.yaml || ' '}</pre>
            </section>
          ))}
        </div>
      </DialogContent>
    </Dialog>
  );
}

function actorOf(v: CatalogVersion, t: (k: string) => string) {
  if (v.source === 'file') return t('actor.file');
  if (v.source === 'upgrade') return t('actor.upgrade');
  if (!v.actor || v.actor === 'system') return t('actor.system');
  return v.actor;
}

const opTone: Record<CatalogVersion['op'], Tone> = {
  create: 'ok', update: 'accent', delete: 'bad', restore: 'neutral', rollback: 'warn', file_change: 'info', import: 'neutral',
};

/** The rollback confirmation: which fields go back, then an optional note. */
function RollbackDialog({ dir, entryKey, baseVersion, version, fields, onClose }: {
  dir: string; entryKey: string; baseVersion: number; version: CatalogVersion | null; fields: FieldSpec[]; onClose: () => void;
}) {
  const { t } = useTranslation('catalog');
  const savedToast = useSavedToast();
  const kept = useKept(version);
  const [changes, setChanges] = useState<FieldChange[] | null>(null);
  const [failed, setFailed] = useState('');
  const [note, setNote] = useState('');
  const rollback = useCatalogRollback(dir, result => { onClose(); savedToast(result, t('rollback.done', { version: kept?.version })); });
  useEffect(() => {
    if (!version) return;
    setChanges(null); setFailed(''); setNote('');
    previewRollback(dir, entryKey, version.id).then(setChanges, (e: Error) => setFailed(e.message));
  }, [dir, entryKey, version]);
  return (
    <Dialog open={version != null} onOpenChange={next => { if (!next) onClose(); }}>
      <DialogContent title={t('rollback.title', { version: kept?.version })} size="md">
        <div className="min-h-10 rounded-lg border border-line bg-bg px-3 py-2.5">
          {changes ? <ChangeList changes={changes} fields={fields} className="ui-reveal" /> : failed ? <p className="m-0 text-[13px] text-bad">{failed}</p> : <Spinner />}
        </div>
        <NoteInput value={note} onChange={setNote} />
        {rollback.error && <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">{rollback.error.message}</p>}
        <DialogFooter>
          <Button onClick={onClose}>{t('cancel')}</Button>
          <Button data-autofocus variant="primary" disabled={rollback.isPending || !changes || changes.length === 0}
            onClick={() => kept && rollback.mutate({ key: entryKey, version_id: kept.id, note: note.trim(), base_version: baseVersion })}>
            {rollback.isPending && <Spinner />}
            {t('rollback.confirm')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/**
 * The history of one entry: who changed what and when, in words. Tick two versions to compare
 * them; roll back to any version after a preview. Keep it mounted and flip `open`.
 */
export function VersionHistory({ open, onClose, dir, entryKey, title, fields, baseVersion }: {
  open: boolean;
  onClose: () => void;
  dir: string;
  entryKey: string | null;
  /** The entry's name as people know it. */
  title: ReactNode;
  fields: FieldSpec[];
  /** The entry's latest version number (from the entry), sent with a rollback. */
  baseVersion: number;
}) {
  const { t } = useTranslation('catalog');
  const timezone = useSystemInfo().data?.site.timezone;
  const canEdit = useCanEditCatalog(dir);
  const key = useKept(entryKey);
  const versions = useCatalogVersions(dir, open ? key : null);
  const [picked, setPicked] = useState<number[]>([]);
  const [comparison, setComparison] = useState<{ ids: string; changes: FieldChange[] | null; error?: string } | null>(null);
  const [rollingBack, setRollingBack] = useState<CatalogVersion | null>(null);
  useEffect(() => { if (!open) { setPicked([]); setComparison(null); } }, [open]);
  const items = versions.data ?? [];
  const latest = items[0]?.version;

  useEffect(() => {
    if (picked.length !== 2 || !key) { setComparison(null); return; }
    if (items.find(v => v.id === picked[0])?.layer !== items.find(v => v.id === picked[1])?.layer) { setComparison(null); return; }
    const [a, b] = [...picked].sort((x, y) => (items.find(v => v.id === x)?.version ?? 0) - (items.find(v => v.id === y)?.version ?? 0));
    const ids = `${a}-${b}`;
    setComparison({ ids, changes: null });
    compareVersions(dir, key, a, b).then(
      changes => setComparison(c => (c?.ids === ids ? { ids, changes } : c)),
      (e: Error) => setComparison(c => (c?.ids === ids ? { ids, changes: [], error: e.message } : c)),
    );
    // `items` only orders the pair; refetches do not change it.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [picked, dir, key]);

  const toggle = (id: number) => setPicked(p => (p.includes(id) ? p.filter(x => x !== id) : [...p.slice(-1), id]));
  // Only versions of the same layer compare: the console's edits with each other, a file's with the file's.
  const pickedLayer = picked.length ? items.find(v => v.id === picked[picked.length - 1])?.layer : undefined;
  const pickedVersions = picked.map(id => items.find(v => v.id === id)?.version).filter(Boolean).sort((a, b) => a! - b!);

  return (
    <>
      <Drawer open={open} onClose={onClose} width="w-[min(560px,100vw)]"
        title={<span className="flex items-center gap-2"><History size={16} aria-hidden className="text-dim" />{t('history.title')}</span>}
        meta={<span className="text-[13px] text-muted">{title}</span>}>
        {comparison && (
          <div className="ui-reveal sticky top-0 z-10 border-b border-line bg-panel/95 px-5 py-3 backdrop-blur">
            <div className="mb-2 flex items-center gap-2 text-xs text-muted">
              <span className="font-medium text-fg">{t('history.compare', { from: pickedVersions[0], to: pickedVersions[1] })}</span>
              <button type="button" className="motion-fast ml-auto rounded px-1.5 text-dim transition-colors hover:text-fg" onClick={() => setPicked([])}>{t('history.clear')}</button>
            </div>
            {comparison.changes ? <ChangeList changes={comparison.changes} fields={fields} /> : <Spinner />}
            {comparison.error && <p className="m-0 mt-1 text-[13px] text-bad">{comparison.error}</p>}
          </div>
        )}
        {versions.isPending && (
          <div className="flex flex-col gap-3 p-5">{[0, 1, 2].map(i => <div key={i} className="ui-skeleton h-16 rounded-lg" />)}</div>
        )}
        {versions.isError && <p className="m-0 p-5 text-[13px] text-bad">{versions.error.message}</p>}
        {versions.isSuccess && items.length === 0 && <p className="m-0 p-5 text-[13px] text-dim">{t('history.empty')}</p>}
        <ol className="m-0 list-none p-0">
          {items.map(v => {
            const on = picked.includes(v.id);
            return (
              <li key={v.id} className={cx('group relative flex gap-3 border-b border-panel-2 px-5 py-3.5 motion-fast transition-colors', on ? 'bg-selected' : 'hover:bg-panel-2/40')}>
                <label className="mt-0.5 flex shrink-0 cursor-pointer items-start">
                  <input type="checkbox" checked={on} onChange={() => toggle(v.id)} aria-label={t('history.pick', { version: v.version })}
                    disabled={!on && picked.length === 1 && pickedLayer !== undefined && v.layer !== pickedLayer}
                    title={!on && picked.length === 1 && pickedLayer !== undefined && v.layer !== pickedLayer ? t('history.otherLayer') : undefined}
                    className="size-3.5 cursor-pointer accent-[var(--color-accent)]" />
                </label>
                <div className="flex min-w-0 flex-1 flex-col gap-1.5">
                  <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px]">
                    <Badge tone={opTone[v.op]}>{t(`op.${v.op}`)}</Badge>
                    <span className="font-medium tabular-nums text-fg">v{v.version}</span>
                    {v.version === latest && <span className="text-xs text-accent-fg">{t('history.current')}</span>}
                    <span className="text-muted">{actorOf(v, t)}</span>
                    <Ago at={v.created_at} timezone={timezone} className="whitespace-nowrap text-xs tabular-nums text-dim" />
                  </div>
                  {v.note && <p className="m-0 text-[13px] leading-5 text-fg">{v.note}</p>}
                  <ChangeList changes={v.changes} fields={fields} limit={5} />
                </div>
                {canEdit && v.layer === 'ui' && v.version !== latest && (
                  <div className="shrink-0 opacity-0 motion-fast transition-opacity group-focus-within:opacity-100 group-hover:opacity-100">
                    <IconButton label={t('rollback.action')} onClick={() => setRollingBack(v)}><Undo2 size={15} aria-hidden /></IconButton>
                  </div>
                )}
              </li>
            );
          })}
        </ol>
      </Drawer>
      {key && <RollbackDialog dir={dir} entryKey={key} baseVersion={baseVersion} version={rollingBack} fields={fields} onClose={() => setRollingBack(null)} />}
    </>
  );
}

/**
 * The "⋯" menu of an entry: history, restore (worded by what is below), and the config file for
 * checking against the server. Renders its own dialogs.
 */
export function EntryMenu<T>({ dir, entry, title, fields, onTry, extra }: {
  dir: string;
  entry: CatalogEntry<T>;
  title: ReactNode;
  fields: FieldSpec[];
  /** Adds "试一下" for modules that open it from here. */
  onTry?: () => void;
  /** More items for the module, placed first. */
  extra?: ReactNode;
}) {
  const { t } = useTranslation('catalog');
  const canEdit = useCanEditCatalog(dir);
  const [dialog, setDialog] = useState<'history' | 'restore' | 'file' | null>(null);
  const target = restoreTarget(entry);
  return (
    <>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <IconButton label={t('menu.more')} tooltip={false}><MoreHorizontal size={16} aria-hidden /></IconButton>
        </DropdownMenuTrigger>
        <DropdownMenuContent>
          {extra}
          {onTry && <DropdownMenuItem onSelect={onTry}><FlaskConical size={14} aria-hidden className="text-dim" />{t('try.title')}</DropdownMenuItem>}
          <DropdownMenuItem onSelect={() => setDialog('history')}><History size={14} aria-hidden className="text-dim" />{t('history.title')}</DropdownMenuItem>
          {canEdit && entry.layers.ui && (
            <DropdownMenuItem tone={target === 'none' ? 'danger' : undefined} onSelect={() => setDialog('restore')}>
              <RotateCcw size={14} aria-hidden className={target === 'none' ? undefined : 'text-dim'} />{t(`restore.title.${target}`)}
            </DropdownMenuItem>
          )}
          <DropdownMenuSeparator />
          <DropdownMenuItem onSelect={() => setDialog('file')} className="text-muted"><FileCode2 size={14} aria-hidden className="text-dim" />{t('file.title')}</DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      <VersionHistory open={dialog === 'history'} onClose={() => setDialog(null)} dir={dir} entryKey={entry.key} title={title} fields={fields} baseVersion={entry.version} />
      <RestoreDialog open={dialog === 'restore'} onOpenChange={o => setDialog(o ? 'restore' : null)} dir={dir} entry={entry} fields={fields} />
      <ConfigFileDialog open={dialog === 'file'} onOpenChange={o => setDialog(o ? 'file' : null)} dir={dir} entry={entry} />
    </>
  );
}

/**
 * The frame of a module's "试一下": inputs on top, a run button, the result below. The module
 * calls `tryCatalog(dir, {key, value, input})` (or its own endpoint) and renders the result.
 */
export function TryPanel({ inputs, onRun, running, result, error, className }: {
  inputs: ReactNode;
  onRun: () => void;
  running?: boolean;
  result?: ReactNode;
  error?: string;
  className?: string;
}) {
  const { t } = useTranslation('catalog');
  return (
    <section className={cx('flex flex-col gap-3 rounded-xl border border-line bg-bg/60 p-4', className)} aria-label={t('try.title')}>
      <div className="flex items-center gap-2 text-[13px] font-medium text-fg"><FlaskConical size={14} aria-hidden className="text-accent-fg" />{t('try.title')}</div>
      <div className="flex flex-col gap-3">{inputs}</div>
      <div><Button size="sm" onClick={onRun} disabled={running}>{running && <Spinner />}{t('try.run')}</Button></div>
      {error && <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">{error}</p>}
      {result != null && <div className="ui-reveal">{result}</div>}
    </section>
  );
}

/**
 * The save flow of a module form: `request` opens the confirmation with what will change; on
 * confirm it saves; a refusal about fields closes the dialog and leaves `issues` for the form
 * (`issueAt(issues, 'params.used_pct')`); success shows when it takes effect. Render `dialog` once.
 *
 *   const saver = useEntrySave({ dir: 'host-checks', fields });
 *   saver.request({ key, value: uiLayer, base_version: entry.version, before: entry.effective, after: formValue });
 *   {saver.dialog}
 */
export function useEntrySave({ dir, fields, title, onSaved }: { dir: string; fields: FieldSpec[]; title?: string; onSaved?: (result: SaveResult) => void }) {
  const savedToast = useSavedToast();
  const [pending, setPending] = useState<{ key: string; value: unknown; base_version: number; changes: FieldChange[] } | null>(null);
  const [issues, setIssues] = useState<CatalogIssue[]>([]);
  const save = useCatalogSave(dir, result => {
    setPending(null);
    setIssues([]);
    savedToast(result);
    onSaved?.(result);
  });
  const fieldIssues = issuesOf(save.error);
  useEffect(() => {
    if (fieldIssues.length) { setIssues(fieldIssues); setPending(null); }
    // Only a new error matters, not a new array of the same issues.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [save.error]);
  return {
    request(args: { key: string; value: unknown; base_version: number; before: unknown; after: unknown }) {
      save.reset();
      setPending({ key: args.key, value: args.value, base_version: args.base_version, changes: diffValues(args.before, args.after) });
    },
    /** Problems the server found, for the form's fields; cleared by the next successful save. */
    issues,
    clearIssues: () => setIssues([]),
    saving: save.isPending,
    dialog: (
      <SaveDialog open={pending != null} onOpenChange={o => { if (!o) setPending(null); }} title={title} changes={pending?.changes ?? []} fields={fields}
        pending={save.isPending} error={save.error && !fieldIssues.length ? save.error.message : undefined}
        onConfirm={note => pending && save.mutate({ key: pending.key, value: pending.value, note, base_version: pending.base_version })} />
    ),
  };
}

/** Problems no field claimed (a broken server file, a key clash): a short list above the save button. */
export function IssueList({ issues }: { issues: CatalogIssue[] }) {
  if (issues.length === 0) return null;
  return (
    <ul role="alert" className="ui-reveal m-0 flex list-none flex-col gap-1 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] text-bad-text">
      {issues.map((i, n) => <li key={n}>{i.message}</li>)}
    </ul>
  );
}
