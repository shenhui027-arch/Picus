import { AlertTriangle, CheckCircle2, Download, FileUp, History, Import, RefreshCw, Server } from 'lucide-react';
import { useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { formatDateTime } from '../../lib/format';
import { useIsAdmin, useTimezone } from '../../lib/session';
import { Badge, Button, buttonClass, ConfirmDialog, Dialog, DialogContent, DialogFooter, Drawer, EmptyState, IconButton, Input, Spinner, StaleStrip, Textarea, toast, ToggleChips, Tooltip, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { ManagedDeliveryButton } from '../managed/ManagedDelivery';
import {
  configFileURL, previewImport, useAmStatus, useConfirmImport, useImports, useResolveImport, useRollbackImport,
  type ChannelConflict, type EntryRef, type ImportPreview, type ImportRecord, type ImportSource, type ReportItem, type RevertIssue,
} from './api';

/**
 * Where the generated Alertmanager configuration stands: written to the bundled Alertmanager, or
 * a file to download for an external one, and whether what runs there still matches. Admins
 * import an existing alertmanager.yml from here.
 */
export function AlertmanagerBar() {
  const { t } = useTranslation('alertpolicy');
  const status = useAmStatus();
  const admin = useIsAdmin();
  const [importing, setImporting] = useState(false);
  const [history, setHistory] = useState(false);
  const [open, setOpen] = useState(false);
  const s = status.data;
  // The bundled Alertmanager is checked down to its secrets, so it can differ while the drift list is empty.
  const runtime = s?.mode === 'bundled' && s.runtime.state !== 'in_sync' ? s.runtime : null;

  let tone: Tone = 'neutral';
  let state = '';
  if (s) {
    if (s.mode === 'none') { tone = 'neutral'; state = t('am.state.none'); }
    else if (s.mode === 'bundled' && !s.managed) { tone = 'warn'; state = t('am.state.unmanaged'); }
    else if (s.last_publish && !s.last_publish.ok) { tone = 'bad'; state = t('am.state.publishFailed'); }
    else if (runtime) { tone = 'warn'; state = t(runtime.state === 'drifted' ? 'am.state.runtimeDrifted' : 'am.state.runtimeUnconfirmed'); }
    else if (s.drift.state === 'in_sync') { tone = 'ok'; state = t('am.state.inSync'); }
    else if (s.drift.state === 'drifted') { tone = 'warn'; state = t('am.state.drifted', { count: s.drift.differences?.length ?? 0 }); }
    else { tone = 'warn'; state = t(`am.state.${s.drift.state === 'generate_failed' ? 'generateFailed' : 'unreadable'}`); }
  }
  const unmanaged = s?.mode === 'bundled' && !s.managed;
  const runtimeReason = runtime?.reason && runtime.reason !== 'unmanaged' ? t(`am.runtimeReason.${runtime.reason}`) : null;
  const detail = s && (unmanaged ? t('am.unmanagedHint') : s.last_publish && !s.last_publish.ok ? s.last_publish.message : runtimeReason ?? (s.drift.state === 'drifted' ? null : s.drift.message));
  // Until it is taken over, the running file is the site's own: comparing it with the generated one says nothing.
  const differences = s?.drift.state === 'drifted' && !(s.mode === 'bundled' && !s.managed) ? s.drift.differences ?? [] : [];

  return (
    <section aria-label={t('am.title')} className="rounded-xl border border-line bg-panel/40">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2 px-3.5 py-2.5">
        <span className="grid size-8 shrink-0 place-items-center rounded-lg bg-panel-2 text-muted"><Server size={15} aria-hidden /></span>
        <div className="flex min-w-0 flex-1 flex-col">
          <span className="flex flex-wrap items-center gap-2 text-[13px] font-medium">
            {t('am.title')}
            {status.isPending ? <span className="ui-skeleton h-4 w-16 rounded" /> : s ? <Badge tone="neutral">{t(`am.mode.${s.mode}`)}</Badge> : null}
            {s && (
              <button type="button" disabled={differences.length === 0 && !detail} onClick={() => setOpen(o => !o)} aria-expanded={open}
                className="motion-fast inline-flex rounded outline-offset-2 transition-opacity enabled:hover:opacity-80">
                <Badge tone={tone}>{state}</Badge>
              </button>
            )}
          </span>
          <span className="truncate text-xs text-dim">
            {status.isError ? status.error.message : s ? t(`am.modeHint.${s.mode}`) : ' '}
          </span>
        </div>
        <div className="flex flex-wrap items-center gap-1.5">
          <IconButton size="sm" label={t('am.refresh')} onClick={() => void status.refetch()}>
            <RefreshCw size={14} aria-hidden className={cx(status.isFetching && 'animate-spin')} />
          </IconButton>
          <Button size="sm" variant="ghost" onClick={() => setHistory(true)}><History size={14} aria-hidden />{t('am.history')}</Button>
          {admin && s && s.mode !== 'none' && (
            s.public_url_set || s.mode === 'bundled'
              ? <a href={configFileURL} download className={buttonClass({ size: 'sm', variant: 'ghost' })}><Download size={14} aria-hidden />{t('am.download')}</a>
              : <Tooltip content={t('am.publicUrlMissing')}><span tabIndex={0} className="inline-flex [&>button:disabled]:pointer-events-none"><Button size="sm" variant="ghost" disabled><Download size={14} aria-hidden />{t('am.download')}</Button></span></Tooltip>
          )}
          {s?.mode === 'external' && <ManagedDeliveryButton kind="alertmanager" />}
          {admin && <Button size="sm" variant={unmanaged ? 'primary' : undefined} onClick={() => setImporting(true)}><Import size={14} aria-hidden />{t('am.import')}</Button>}
        </div>
      </div>
      <div className={cx('motion-base grid transition-[grid-template-rows,opacity]', open ? 'grid-rows-[1fr] opacity-100' : 'grid-rows-[0fr] opacity-0')} aria-hidden={!open}>
        <div className="overflow-hidden">
          <div className="flex flex-col gap-1 border-t border-line px-3.5 py-2.5 text-xs">
            {detail && <p className={cx('m-0', unmanaged ? 'text-warn' : 'text-bad-text')}>{detail}</p>}
            {differences.map((d, i) => <p key={i} className="m-0 flex gap-2 text-muted"><span className="text-warn" aria-hidden>•</span>{d}</p>)}
            {s?.mode === 'external' && differences.length > 0 && <p className="m-0 pt-1 text-dim">{t('am.driftHint')}</p>}
          </div>
        </div>
      </div>
      {importing && <ImportDialog canReadRunning={s?.mode !== 'none'} onClose={() => setImporting(false)} />}
      <ImportHistory open={history} onClose={() => setHistory(false)} admin={admin} />
    </section>
  );
}

const actionTone: Record<ReportItem['action'], Tone> = { converted: 'ok', passthrough: 'info', kept: 'neutral', dropped: 'warn' };

function ImportDialog({ canReadRunning, onClose }: { canReadRunning: boolean; onClose: () => void }) {
  const { t } = useTranslation('alertpolicy');
  const [source, setSource] = useState<'file' | 'paste' | 'alertmanager'>('file');
  const [text, setText] = useState('');
  const [fileName, setFileName] = useState('');
  const [preview, setPreview] = useState<ImportPreview | null>(null);
  const [input, setInput] = useState<ImportSource | null>(null);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);
  const [note, setNote] = useState('');
  const [dragging, setDragging] = useState(false);
  const picker = useRef<HTMLInputElement>(null);
  const confirm = useConfirmImport(id => {
    toast({ title: t('import.done'), description: t('import.doneHint', { id }), tone: 'ok' });
    onClose();
  });

  const readFile = (file: File | undefined) => {
    if (!file) return;
    if (file.size > 1 << 20) { setError(t('import.tooLarge')); return; }
    void file.text().then(content => { setText(content); setFileName(file.name); setError(''); });
  };
  const ready = source === 'alertmanager' || text.trim() !== '';
  const runPreview = () => {
    const body: ImportSource = source === 'alertmanager' ? { source: 'alertmanager' } : { source: 'text', yaml: text };
    setLoading(true);
    setError('');
    previewImport(body).then(
      p => { setPreview(p); setInput(body); setLoading(false); },
      (e: Error) => { setError(e.message); setLoading(false); },
    );
  };

  return (
    <Dialog open onOpenChange={o => { if (!o) onClose(); }}>
      <DialogContent size="lg" align="top" title={preview ? t('import.previewTitle') : t('import.title')}>
        {!preview ? (
          <div className="flex flex-col gap-3">
            <ToggleChips single aria-label={t('import.source')} value={[source]} onChange={([v]) => { setSource(v); setError(''); }}
              options={[
                { value: 'file', label: t('import.fromFile') },
                { value: 'paste', label: t('import.fromPaste') },
                ...(canReadRunning ? [{ value: 'alertmanager' as const, label: t('import.fromRunning') }] : []),
              ]} />
            {source === 'file' && (
              <>
                <button type="button" onClick={() => picker.current?.click()}
                  onDragOver={e => { e.preventDefault(); setDragging(true); }} onDragLeave={() => setDragging(false)}
                  onDrop={e => { e.preventDefault(); setDragging(false); readFile(e.dataTransfer.files[0]); }}
                  className={cx('motion-base flex h-36 flex-col items-center justify-center gap-2 rounded-xl border border-dashed text-[13px] transition-colors',
                    dragging ? 'border-accent bg-accent-soft/40 text-fg' : 'border-line-strong text-muted hover:border-dim hover:text-fg')}>
                  <FileUp size={20} aria-hidden className="text-dim" />
                  {fileName ? <span className="font-mono text-xs text-fg">{fileName}</span> : t('import.drop')}
                </button>
                <input ref={picker} type="file" accept=".yml,.yaml,text/yaml,text/plain" aria-label={t('import.fromFile')} className="hidden"
                  onChange={e => { readFile(e.target.files?.[0]); e.target.value = ''; }} />
              </>
            )}
            {source === 'paste' && (
              <Textarea editor rows={12} value={text} onChange={e => setText(e.target.value)} spellCheck={false} aria-label={t('import.fromPaste')} placeholder={t('import.pastePlaceholder')} className="max-h-[50vh] text-xs" />
            )}
            {source === 'alertmanager' && (
              <p className="m-0 flex gap-2 rounded-lg bg-warn-soft px-3 py-2.5 text-xs leading-5 text-warn"><AlertTriangle size={14} aria-hidden className="mt-0.5 shrink-0" />{t('import.runningHint')}</p>
            )}
            <p className="m-0 text-xs text-dim">{t('import.replaceHint')}</p>
            {error && <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">{error}</p>}
            <DialogFooter>
              <Button onClick={onClose}>{t('cancel')}</Button>
              <Button variant="primary" disabled={!ready || loading} onClick={runPreview}>{loading && <Spinner />}{t('import.preview')}</Button>
            </DialogFooter>
          </div>
        ) : (
          <div className="flex flex-col gap-4">
            <PreviewBody preview={preview} />
            <Input value={note} onChange={e => setNote(e.target.value)} placeholder={t('import.note')} aria-label={t('import.note')} maxLength={500} />
            {confirm.error && <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">{confirm.error.message}</p>}
            <DialogFooter>
              <Button onClick={() => { setPreview(null); confirm.reset(); }}>{t('import.back')}</Button>
              <Button variant="primary" disabled={confirm.isPending} onClick={() => input && confirm.mutate({ ...input, digest: preview.digest, note })}>
                {confirm.isPending && <Spinner />}{t('import.confirm')}
              </Button>
            </DialogFooter>
          </div>
        )}
      </DialogContent>
    </Dialog>
  );
}

function PreviewBody({ preview }: { preview: ImportPreview }) {
  const { t } = useTranslation('alertpolicy');
  const [all, setAll] = useState(false);
  const p = preview.preview;
  const report = p.report ?? [];
  const passthrough = report.filter(r => r.action === 'passthrough' && r.kind === 'receiver');
  const dropped = report.filter(r => r.action === 'dropped');
  const tiles: { label: string; value: number; tone?: string }[] = [
    { label: t('import.tiles.policies'), value: p.policies.length },
    { label: t('import.tiles.channels'), value: p.channels.length },
    { label: t('import.tiles.passthrough'), value: passthrough.length },
    { label: t('import.tiles.inhibits'), value: p.inhibits.length },
    { label: t('import.tiles.intervals'), value: p.intervals.length },
    { label: t('import.tiles.dropped'), value: dropped.length, tone: dropped.length ? 'text-warn' : undefined },
  ];
  const removes = preview.removes ?? [];
  const keeps = preview.keeps ?? [];
  return (
    <div className="flex max-h-[62vh] flex-col gap-4 overflow-y-auto pr-1">
      {(p.warnings ?? []).map((w, i) => (
        <p key={i} className="m-0 flex gap-2 rounded-lg bg-warn-soft px-3 py-2 text-xs leading-5 text-warn"><AlertTriangle size={14} aria-hidden className="mt-0.5 shrink-0" />{w}</p>
      ))}
      <div className="grid grid-cols-3 gap-2 max-sm:grid-cols-2">
        {tiles.map((tile, i) => (
          <div key={tile.label} className="ui-reveal flex flex-col gap-0.5 rounded-lg border border-line bg-panel/50 px-3 py-2" style={{ animationDelay: `${Math.min(i, 4) * 20}ms` }}>
            <span className={cx('text-lg font-semibold tabular-nums', tile.tone)}>{tile.value}</span>
            <span className="text-xs text-dim">{tile.label}</span>
          </div>
        ))}
      </div>
      {p.channels.length > 0 && (
        <PreviewSection title={t('import.channels')}>
          {p.channels.map(c => (
            <li key={c.name} className="flex flex-wrap items-center gap-2 py-1.5 text-[13px]">
              <Badge tone="neutral">{t(`kind.${c.kind}`, { defaultValue: c.kind })}</Badge>
              <span className="font-medium">{c.name}</span>
              <span className="truncate font-mono text-[11.5px] text-dim">{c.url}</span>
              {c.missing_secret && <span className="text-xs text-warn">{t('import.missingSecret')}</span>}
            </li>
          ))}
        </PreviewSection>
      )}
      {passthrough.length > 0 && (
        <PreviewSection title={t('import.passthrough')} hint={t('import.passthroughHint')}>
          {passthrough.map(r => <ReportLine key={r.kind + r.name} item={r} />)}
        </PreviewSection>
      )}
      {dropped.length > 0 && (
        <PreviewSection title={t('import.dropped')}>{dropped.map(r => <ReportLine key={r.kind + r.name} item={r} />)}</PreviewSection>
      )}
      {(removes.length > 0 || keeps.length > 0) && (
        <PreviewSection title={t('import.existing')}>
          {removes.map(r => <li key={'r' + r.dir + r.key} className="py-1 text-xs text-muted">{t('import.removes', { what: t(`dir.${r.dir}`), name: r.key })}</li>)}
          {keeps.map(r => <li key={'k' + r.dir + r.key} className="py-1 text-xs text-muted">{t('import.keeps', { what: t(`dir.${r.dir}`), name: r.key })}</li>)}
        </PreviewSection>
      )}
      <div className="flex flex-col gap-1">
        <button type="button" onClick={() => setAll(a => !a)} aria-expanded={all} className="motion-fast flex items-center gap-1.5 self-start text-[13px] text-muted transition-colors hover:text-fg">
          <span className={cx('motion-fast inline-block transition-transform', all && 'rotate-90')} aria-hidden>›</span>{t('import.report', { count: report.length })}
        </button>
        {all && <ul className="ui-reveal m-0 flex list-none flex-col divide-y divide-line p-0">{report.map((r, i) => <ReportLine key={i} item={r} />)}</ul>}
      </div>
    </div>
  );
}

function PreviewSection({ title, hint, children }: { title: string; hint?: string; children: ReactNode }) {
  return (
    <section className="flex flex-col gap-1">
      <h3 className="m-0 flex items-baseline gap-2 text-[13px] font-medium">{title}{hint && <span className="text-xs font-normal text-dim">{hint}</span>}</h3>
      <ul className="m-0 flex list-none flex-col divide-y divide-line p-0">{children}</ul>
    </section>
  );
}

function ReportLine({ item }: { item: ReportItem }) {
  const { t } = useTranslation('alertpolicy');
  return (
    <li className="flex flex-wrap items-baseline gap-x-2 gap-y-0.5 py-1.5 text-[13px]">
      <Badge tone={actionTone[item.action]}>{t(`import.action.${item.action}`)}</Badge>
      <span className="text-xs text-dim">{t(`import.kind.${item.kind}`, { defaultValue: item.kind })}</span>
      <span className="font-mono text-xs">{item.name}</span>
      {item.reason && <span className="basis-full text-xs text-muted">{item.reason}</span>}
    </li>
  );
}

/** "通知策略 critical、渠道 值班群（导入后改过）": the entries and channels an undo could not touch. */
function useConflictText() {
  const { t } = useTranslation('alertpolicy');
  return (entries: EntryRef[], channels: ChannelConflict[]) => [
    ...entries.map(e => t('history.entry', { what: t(`dir.${e.dir}`), name: e.key })),
    ...channels.map(c => t(`history.channel.${c.reason}`, { name: c.name })),
  ].join(t('history.separator'));
}

/** A rollback refused because something it would undo has changed since: the refusal, then what changed. */
function useRollbackError() {
  const { i18n } = useTranslation('alertpolicy');
  const conflictText = useConflictText();
  return (error: Error | null) => {
    if (!error) return undefined;
    if (error instanceof ApiError && error.code === 'alertpolicy.rollback_conflict') {
      const d = error.details ?? {};
      const list = conflictText((d.entries as EntryRef[] | undefined) ?? [], (d.channels as ChannelConflict[] | undefined) ?? []);
      if (list) return `${error.message}${i18n.language.startsWith('en') ? ': ' : '：'}${list}`;
    }
    return error.message;
  };
}

function RevertIssueNote({ issue, accepted }: { issue: RevertIssue; accepted: boolean }) {
  const { t } = useTranslation('alertpolicy');
  const conflictText = useConflictText();
  const changed = conflictText(issue.conflicts ?? [], issue.kept_channels ?? []);
  const failed = conflictText(issue.failed ?? [], []);
  return (
    <div className={cx('mt-1 flex flex-col gap-0.5 rounded-md px-2.5 py-1.5 text-xs leading-5', accepted ? 'bg-panel-2 text-muted' : 'bg-warn-soft text-warn')}>
      <span className="font-medium">{t(accepted ? 'history.issue.accepted' : 'history.issue.pending')}</span>
      {changed && <span>{t('history.issue.changed', { list: changed })}</span>}
      {failed && <span>{t('history.issue.failed', { list: failed })}</span>}
    </div>
  );
}

function ImportHistory({ open, onClose, admin }: { open: boolean; onClose: () => void; admin: boolean }) {
  const { t } = useTranslation('alertpolicy');
  const timezone = useTimezone();
  const list = useImports(open);
  const rollbackError = useRollbackError();
  const [target, setTarget] = useState<ImportRecord | null>(null);
  const [accepting, setAccepting] = useState<ImportRecord | null>(null);
  const rollback = useRollbackImport(() => {
    setTarget(null);
    toast({ title: t('history.rolledBack'), tone: 'ok' });
  });
  const resolve = useResolveImport(() => {
    setAccepting(null);
    toast({ title: t('history.resolved'), tone: 'ok' });
  });
  const retry = (r: ImportRecord) => resolve.mutate({ id: r.id, accept: false }, {
    onError: e => toast(e instanceof ApiError && e.code === 'alertpolicy.revert_incomplete'
      ? { title: t('history.stillPending'), tone: 'warn' }
      : { title: e.message, tone: 'bad' }),
  });
  return (
    <Drawer open={open} onClose={onClose} title={t('history.title')} width="w-[min(520px,100vw)]">
      <div className="flex flex-col gap-2 px-5 py-4">
      {list.isPending && !list.data && <div className="flex flex-col gap-2">{[0, 1, 2].map(i => <div key={i} className="ui-skeleton h-14 rounded-lg" />)}</div>}
      {list.isError && !list.data && <EmptyState icon={<AlertTriangle size={20} />} tone="bad" title={t('history.failed')} action={<Button size="sm" onClick={() => void list.refetch()}>{t('retry')}</Button>}>{list.error.message}</EmptyState>}
      {list.isError && list.data && <StaleStrip onRetry={() => void list.refetch()} />}
      {list.data?.length === 0 && <EmptyState icon={<History size={20} />} title={t('history.empty')} />}
      <ol className="m-0 flex list-none flex-col gap-2 p-0">
        {list.data?.map((r, i) => {
          const stuck = r.status === 'applying' && r.revert_issue != null;
          const bad = r.status === 'failed' || stuck;
          const retrying = resolve.isPending && resolve.variables?.id === r.id && !resolve.variables.accept;
          return (
            <li key={r.id} className="ui-reveal flex items-start gap-3 rounded-lg border border-line bg-panel/40 px-3 py-2.5" style={{ animationDelay: `${Math.min(i, 4) * 20}ms` }}>
              <span className={cx('mt-0.5 grid size-6 shrink-0 place-items-center rounded-md',
                stuck ? 'bg-warn-soft text-warn' : bad ? 'bg-bad-soft text-bad-text' : r.kind === 'rollback' ? 'bg-panel-2 text-muted' : 'bg-accent-soft text-accent-fg')}>
                {bad ? <AlertTriangle size={13} aria-hidden /> : r.kind === 'rollback' ? <History size={13} aria-hidden /> : <CheckCircle2 size={13} aria-hidden />}
              </span>
              <div className="flex min-w-0 flex-1 flex-col gap-0.5">
                <span className="flex flex-wrap items-center gap-2 text-[13px]">
                  <span className="font-medium">{t(`history.kind.${r.kind}`, { id: r.id })}</span>
                  {stuck && <Badge tone="warn">{t('history.stuckBadge')}</Badge>}
                  {r.status === 'applying' && !stuck && <Badge tone="neutral">{t('history.applyingBadge')}</Badge>}
                  {r.status === 'failed' && <Badge tone="bad">{t('history.failedBadge')}</Badge>}
                  {r.rolled_back_at && <Badge tone="neutral">{t('history.rolledBackBadge')}</Badge>}
                </span>
                <span className="text-xs text-dim">{formatDateTime(r.created_at, timezone)} · {r.created_by}</span>
                {r.kind === 'import' && <span className="text-xs text-muted">{t('history.counts', { entries: r.entries, channels: r.channels })}</span>}
                {r.revert_issue && <RevertIssueNote issue={r.revert_issue} accepted={r.status === 'failed'} />}
                {admin && stuck && (
                  <span className="mt-1.5 flex flex-wrap gap-1.5">
                    <Button size="sm" disabled={resolve.isPending} onClick={() => retry(r)}>{retrying && <Spinner />}{t('history.retry')}</Button>
                    <Button size="sm" variant="ghost" disabled={resolve.isPending} onClick={() => { resolve.reset(); setAccepting(r); }}>{t('history.accept')}</Button>
                  </span>
                )}
              </div>
              {admin && r.can_rollback && <Button size="sm" variant="ghost" onClick={() => { rollback.reset(); setTarget(r); }}>{t('history.rollback')}</Button>}
            </li>
          );
        })}
      </ol>
      <ConfirmDialog open={target != null} onOpenChange={o => { if (!o) setTarget(null); }} title={t('history.confirmTitle', { id: target?.id })}
        confirm={t('history.rollback')} pending={rollback.isPending} error={rollbackError(rollback.error)} onConfirm={() => target && rollback.mutate(target.id)}>
        {t('history.confirmBody', { channels: target?.channels ?? 0 })}
      </ConfirmDialog>
      <ConfirmDialog open={accepting != null} onOpenChange={o => { if (!o) setAccepting(null); }} title={t('history.acceptTitle', { id: accepting?.id })}
        confirm={t('history.accept')} tone="primary" pending={resolve.isPending} error={resolve.error?.message} onConfirm={() => accepting && resolve.mutate({ id: accepting.id, accept: true })}>
        {t('history.acceptBody')}
      </ConfirmDialog>
      </div>
    </Drawer>
  );
}
