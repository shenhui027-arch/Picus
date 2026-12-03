import { AlertTriangle, Ban, Check, CheckCircle2, Clock, Loader2, MoreHorizontal, Plus, Send, Server, ShieldAlert, Trash2, X, XCircle } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { errorText } from '../../lib/api';
import { formatRecent } from '../../lib/format';
import { useMe } from '../../lib/session';
import {
  Badge, Button, ConfirmDialog, Dialog, DialogContent, DialogFooter, Drawer, DropdownMenu, DropdownMenuContent, DropdownMenuItem,
  DropdownMenuSeparator, DropdownMenuTrigger, EmptyState, Field, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Switch,
  Textarea, toast, Tooltip, type Tone,
} from '../../ui';
import { cx } from '../../ui/cx';
import { useTimezone } from '../incidents/time';
import {
  useAddTarget, useDecide, useDeliverNow, useManaged, useRemoveTarget, useUpdateTarget,
  type Delivery, type DeliveryStatus, type ManagedCandidate, type ManagedKind, type ManagedOverview, type ManagedTarget,
} from './api';

/**
 * "Deliver through Edge" for a generated file: a button for the bar that offers the file for
 * download, and the drawer it opens with the machines it goes to and the deliveries waiting for
 * approval or done.
 */
export function ManagedDeliveryButton({ kind }: { kind: ManagedKind }) {
  const { t } = useTranslation(['managed', 'actions']);
  const [open, setOpen] = useState(false);
  const overview = useManaged(kind);
  const o = overview.data;
  const last = o?.deliveries?.find(d => d.status !== 'superseded' && d.status !== 'cancelled');
  const busy = last?.status === 'approved' || last?.status === 'running';
  return (
    <>
      <Button size="sm" variant="ghost" onClick={() => setOpen(true)} aria-haspopup="dialog">
        {busy ? <Loader2 size={14} aria-hidden className="animate-spin" /> : <Send size={14} aria-hidden />}
        {t('button')}
        {o && o.pending > 0 && <span className="grid h-4 min-w-4 place-items-center rounded-full bg-warn px-1 text-[10px] font-semibold leading-none text-bg">{o.pending}</span>}
        {o && o.pending === 0 && last?.status === 'failed' && <span className="size-1.5 rounded-full bg-bad" aria-label={t('status.failed')} />}
        {o && o.pending === 0 && last?.status === 'unknown' && <span className="size-1.5 rounded-full bg-warn" aria-label={t('actions:status.unknown')} />}
      </Button>
      <Drawer open={open} onClose={() => setOpen(false)} title={t(`title.${kind}`)} width="w-[min(560px,100vw)]">
        <ManagedBody kind={kind} overview={overview.data} loading={overview.isPending} error={overview.error?.message} />
      </Drawer>
    </>
  );
}

function ManagedBody({ kind, overview: o, loading, error }: { kind: ManagedKind; overview?: ManagedOverview; loading: boolean; error?: string }) {
  const { t } = useTranslation('managed');
  const me = useMe();
  const admin = me.data?.role === 'admin';
  if (loading) return <div className="flex flex-col gap-2 px-5 py-4">{[0, 1, 2].map(i => <div key={i} className="ui-skeleton h-14 rounded-lg" />)}</div>;
  if (error || !o) return <EmptyState tone="bad" title={t('loadFailed')}>{error}</EmptyState>;
  const targets = o.targets ?? [];
  const deliveries = o.deliveries ?? [];
  return (
    <div className="flex flex-col gap-5 px-5 py-4">
      {o.ready && (
        <div role="status" className="flex items-start gap-2.5 rounded-lg border border-warn/30 bg-warn-soft/40 px-3 py-2.5 text-[13px]">
          <AlertTriangle size={15} aria-hidden className="mt-0.5 shrink-0 text-warn" />
          <span className="flex flex-col gap-0.5">
            <span>{errorText(o.ready, null, o.message ?? '')}</span>
            <span className="text-xs text-dim">{t('downloadStill')}</span>
          </span>
        </div>
      )}

      <section className="flex flex-col gap-2" aria-label={t('targets')}>
        <h3 className="m-0 text-xs font-medium uppercase tracking-wide text-dim">{t('targets')}</h3>
        {targets.length === 0 && !admin && <p className="m-0 text-[13px] text-muted">{t('noTargets')}</p>}
        <ul className="m-0 flex list-none flex-col gap-2 p-0">
          {targets.map((target, i) => <TargetRow key={target.id} kind={kind} target={target} admin={admin} selfApproval={o.self_approval} index={i} />)}
        </ul>
        {admin && !o.ready && <AddTarget kind={kind} candidates={o.candidates ?? []} selfApproval={o.self_approval} first={targets.length === 0} />}
      </section>

      <section className="flex flex-col gap-2" aria-label={t('deliveries')}>
        <h3 className="m-0 flex items-baseline gap-2 text-xs font-medium uppercase tracking-wide text-dim">
          {t('deliveries')}
          {o.pending > 0 && <Badge tone="warn">{t('pendingCount', { count: o.pending })}</Badge>}
        </h3>
        {deliveries.length === 0
          ? <p className="m-0 text-[13px] text-muted">{t('noDeliveries')}</p>
          : <ol className="m-0 flex list-none flex-col p-0">{deliveries.map((d, i) => <DeliveryRow key={d.id} kind={kind} delivery={d} me={me.data?.username} index={i} last={i === deliveries.length - 1} />)}</ol>}
      </section>
    </div>
  );
}

const capTone: Record<ManagedTarget['capability']['state'], Tone> = { ok: 'ok', degraded: 'warn', unavailable: 'bad', missing: 'neutral' };

function TargetRow({ kind, target, admin, selfApproval, index }: { kind: ManagedKind; target: ManagedTarget; admin: boolean; selfApproval: boolean; index: number }) {
  const { t } = useTranslation('managed');
  const update = useUpdateTarget(kind);
  const remove = useRemoveTarget(kind);
  const deliver = useDeliverNow(kind);
  const [confirmAuto, setConfirmAuto] = useState(false);
  const [confirmRemove, setConfirmRemove] = useState(false);
  const cap = target.capability;
  const usable = target.enabled && cap.state !== 'missing' && cap.state !== 'unavailable';
  // Auto approval is self approval: without it, a target can only have auto approval turned off.
  const autoLocked = !selfApproval && !target.auto_approve;
  const fail = (e: Error) => toast({ title: e.message, tone: 'bad' });
  const sendNow = () => deliver.mutate(target.id, {
    onSuccess: d => toast({ title: d && d.id ? t(d.status === 'pending' ? 'sent.pending' : 'sent.approved') : t('sent.unchanged'), tone: 'ok' }),
    onError: fail,
  });
  return (
    <li className={cx('ui-reveal flex flex-col gap-2 rounded-lg border border-line bg-panel/40 px-3 py-2.5 transition-opacity motion-base', !target.enabled && 'opacity-60')}
      style={{ animationDelay: `${index * 30}ms` }}>
      <div className="flex items-center gap-3">
        <span className="relative grid size-8 shrink-0 place-items-center rounded-lg bg-panel-2 text-muted">
          <Server size={15} aria-hidden />
          <span className={cx('absolute -bottom-0.5 -right-0.5 size-2.5 rounded-full border-2 border-panel', target.online ? 'bg-ok' : 'bg-dim')}
            aria-label={t(target.online ? 'online' : 'offline')} />
        </span>
        <div className="flex min-w-0 flex-1 flex-col">
          <span className="flex flex-wrap items-center gap-2 text-[13px] font-medium">
            {target.device_name}
            {!target.enabled && <Badge tone="neutral">{t('disabled')}</Badge>}
            {cap.state !== 'ok' && (
              <Tooltip content={cap.detail || t(`reason.${cap.reason ?? 'missing'}`, { defaultValue: cap.reason })}>
                <span className="inline-flex"><Badge tone={capTone[cap.state]}>{t(`cap.${cap.state}`)}</Badge></span>
              </Tooltip>
            )}
          </span>
          <span className="truncate font-mono text-[11px] text-dim" title={target.path}>{target.path || t('noPath')}</span>
        </div>
        {admin && (
          <div className="flex shrink-0 items-center gap-1">
            <Tooltip content={usable ? t('deliverNow') : t('cannotDeliver')}>
              <span className="inline-flex">
                <Button size="sm" variant="ghost" disabled={!usable || deliver.isPending} onClick={sendNow} aria-label={t('deliverNow')}>
                  {deliver.isPending ? <Loader2 size={14} aria-hidden className="animate-spin" /> : <Send size={14} aria-hidden />}
                  <span className="max-sm:hidden">{t('deliverNow')}</span>
                </Button>
              </span>
            </Tooltip>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <button type="button" aria-label={t('more')} className="motion-fast grid size-8 place-items-center rounded-md text-muted transition-colors hover:bg-panel-2 hover:text-fg">
                  <MoreHorizontal size={15} aria-hidden />
                </button>
              </DropdownMenuTrigger>
              <DropdownMenuContent align="end">
                <DropdownMenuItem onSelect={() => update.mutate({ id: target.id, enabled: !target.enabled }, { onError: fail })} className="items-start">
                  {target.enabled ? <Ban size={14} aria-hidden className="mt-0.5" /> : <CheckCircle2 size={14} aria-hidden className="mt-0.5" />}
                  <span className="flex flex-col gap-0.5">
                    <span>{t(target.enabled ? 'disable' : 'enable')}</span>
                    <span className="max-w-56 text-[11px] leading-snug text-dim">{t(target.enabled ? 'disableHint' : 'enableHint')}</span>
                  </span>
                </DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem onSelect={() => { remove.reset(); setConfirmRemove(true); }}><Trash2 size={14} aria-hidden />{t('remove')}</DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </div>
        )}
      </div>
      <label className={cx('flex items-center gap-2.5 border-t border-line pt-2 text-xs', admin && !autoLocked ? 'cursor-pointer' : 'cursor-default')}>
        <Switch checked={target.auto_approve} disabled={!admin || autoLocked || update.isPending}
          onCheckedChange={on => on ? setConfirmAuto(true) : update.mutate({ id: target.id, auto_approve: false }, { onError: fail })} />
        <span className={target.auto_approve ? 'text-warn' : 'text-muted'}>{t(target.auto_approve ? 'autoOn' : 'autoOff')}</span>
        {admin && autoLocked && <span className="text-dim">· {t('autoLocked')}</span>}
        {target.auto_approve && <ShieldAlert size={13} aria-hidden className="text-warn" />}
        {target.applied_sha256 && <span className="ml-auto font-mono text-[11px] text-dim" title={target.applied_sha256}>{t('applied', { sha: target.applied_sha256.slice(0, 8) })}</span>}
      </label>
      <ConfirmDialog open={confirmAuto} onOpenChange={setConfirmAuto} title={t('autoConfirmTitle')} confirm={t('autoConfirm')}
        pending={update.isPending} error={update.error?.message}
        onConfirm={() => update.mutate({ id: target.id, auto_approve: true }, { onSuccess: () => setConfirmAuto(false) })}>
        {t(`autoRisk.${kind}`)}
      </ConfirmDialog>
      <ConfirmDialog open={confirmRemove} onOpenChange={setConfirmRemove} title={t('removeTitle', { name: target.device_name })} confirm={t('remove')}
        pending={remove.isPending} error={remove.error?.message} onConfirm={() => remove.mutate(target.id, { onSuccess: () => setConfirmRemove(false) })}>
        {t('removeBody')}
      </ConfirmDialog>
    </li>
  );
}

function AddTarget({ kind, candidates, selfApproval, first }: { kind: ManagedKind; candidates: ManagedCandidate[]; selfApproval: boolean; first: boolean }) {
  const { t } = useTranslation('managed');
  const add = useAddTarget(kind);
  const [device, setDevice] = useState('');
  const [auto, setAuto] = useState(false);
  const [open, setOpen] = useState(first);
  const supported = candidates.filter(c => c.supported);
  if (candidates.length === 0) {
    return (
      <div className="flex flex-col gap-1.5 rounded-lg border border-dashed border-line-strong px-3 py-3 text-[13px] text-muted">
        <span>{t('noCandidates')}</span>
        <code className="w-fit rounded bg-panel-2 px-1.5 py-0.5 font-mono text-[11px] text-fg">{t(`installFlag.${kind}`)}</code>
      </div>
    );
  }
  if (!open) {
    return (
      <button type="button" onClick={() => setOpen(true)}
        className="motion-fast flex items-center justify-center gap-1.5 rounded-lg border border-dashed border-line-strong py-2 text-[13px] text-muted transition-colors hover:border-dim hover:text-fg">
        <Plus size={14} aria-hidden />{t('add')}
      </button>
    );
  }
  const submit = () => add.mutate({ device_id: Number(device), auto_approve: auto && selfApproval }, {
    onSuccess: () => { setDevice(''); setAuto(false); setOpen(false); toast({ title: t('added'), tone: 'ok' }); },
  });
  return (
    <div className="ui-reveal flex flex-col gap-3 rounded-lg border border-line-strong bg-panel/60 px-3 py-3">
      <Field label={t('device')} error={add.error?.message}>
        {control => (
          <Select value={device} onValueChange={setDevice}>
            <SelectTrigger {...control}><SelectValue placeholder={t('pickDevice')} /></SelectTrigger>
            <SelectContent>
              {candidates.map(c => (
                <SelectItem key={c.device_id} value={String(c.device_id)} disabled={!c.supported}>
                  <span className="flex min-w-0 items-center gap-1.5">
                    <span className={cx('size-1.5 shrink-0 rounded-full', c.online ? 'bg-ok' : 'bg-dim')} aria-hidden />
                    <span className="shrink-0">{c.name}</span>
                    <span className="min-w-0 truncate font-mono text-[11px] text-dim">{c.supported ? c.path : c.capability.detail || t(`reason.${c.capability.reason ?? 'missing'}`, { defaultValue: c.capability.reason })}</span>
                  </span>
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
      </Field>
      <label className={cx('flex items-start gap-2.5 text-xs', selfApproval ? 'cursor-pointer' : 'cursor-default')}>
        <Switch checked={auto && selfApproval} onCheckedChange={setAuto} disabled={!selfApproval} className="mt-0.5" />
        <span className="flex flex-col gap-0.5">
          <span className={auto ? 'text-warn' : selfApproval ? 'text-fg' : 'text-muted'}>{t('autoApprove')}</span>
          <span className={cx('motion-base transition-colors', auto ? 'text-warn/80' : 'text-dim')}>{selfApproval ? t(`autoRisk.${kind}`) : t('autoLocked')}</span>
        </span>
      </label>
      <div className="flex justify-end gap-2">
        <Button size="sm" variant="ghost" onClick={() => { setOpen(false); add.reset(); }}>{t('cancel')}</Button>
        <Button size="sm" disabled={!device || supported.length === 0 || add.isPending} onClick={submit}>
          {add.isPending ? <Loader2 size={14} aria-hidden className="animate-spin" /> : <Plus size={14} aria-hidden />}{t('add')}
        </Button>
      </div>
    </div>
  );
}

const statusTone: Record<DeliveryStatus, Tone> = {
  pending: 'warn', approved: 'info', running: 'info', applied: 'ok', failed: 'bad', unknown: 'warn', rejected: 'neutral', superseded: 'neutral', cancelled: 'neutral',
};

function StatusIcon({ status }: { status: DeliveryStatus }) {
  const Icon = { pending: Clock, approved: Clock, running: Loader2, applied: CheckCircle2, failed: XCircle, unknown: AlertTriangle, rejected: Ban, superseded: Ban, cancelled: Ban }[status];
  const tint = { pending: 'bg-warn-soft text-warn', approved: 'bg-info-soft text-info', running: 'bg-info-soft text-info', applied: 'bg-ok-soft text-ok',
    failed: 'bg-bad-soft text-bad-text', unknown: 'bg-warn-soft text-warn', rejected: 'bg-panel-2 text-muted', superseded: 'bg-panel-2 text-dim', cancelled: 'bg-panel-2 text-muted' }[status];
  return (
    <span className={cx('relative z-10 grid size-6 shrink-0 place-items-center rounded-full', tint)}>
      <Icon size={13} aria-hidden className={status === 'running' ? 'animate-spin' : undefined} />
    </span>
  );
}

function DeliveryRow({ kind, delivery: d, me, index, last }: { kind: ManagedKind; delivery: Delivery; me?: string; index: number; last: boolean }) {
  const { t } = useTranslation(['managed', 'actions']);
  const timezone = useTimezone();
  const decide = useDecide(kind);
  const [rejecting, setRejecting] = useState(false);
  const [note, setNote] = useState('');
  const own = d.status === 'pending' && !d.may_decide && d.requested_by === me;
  const who = d.auto_approved ? t('autoApproved') : d.decided_by;
  return (
    <li className={cx('ui-reveal relative flex gap-3 pb-3', (d.status === 'superseded' || d.status === 'cancelled') && 'opacity-60')} style={{ animationDelay: `${index * 25}ms` }}>
      {!last && <span aria-hidden className="absolute bottom-0 left-3 top-6 w-px bg-line" />}
      <StatusIcon status={d.status} />
      <div className="flex min-w-0 flex-1 flex-col gap-0.5 pt-0.5">
        <span className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px]">
          <Badge tone={statusTone[d.status]}>{d.status === 'unknown' ? t('actions:status.unknown') : t(`status.${d.status}`)}</Badge>
          <span className="font-medium">{d.device_name}</span>
          <span className="font-mono text-[11px] text-dim" title={d.sha256}>{d.sha256.slice(0, 8)}</span>
          {d.result_code === 'unchanged' && <span className="text-xs text-dim">{t('unchanged')}</span>}
        </span>
        <span className="text-xs text-dim">
          {formatRecent(d.requested_at, timezone)} · {t(`trigger.${d.trigger}`, { who: d.requested_by })}
          {who && d.status !== 'pending' && d.status !== 'superseded' && d.status !== 'cancelled' && <> · {t(d.status === 'rejected' ? 'rejectedBy' : 'approvedBy', { who })}</>}
        </span>
        {d.status === 'failed' && (d.result_message || d.result_code) && (
          <p className="m-0 mt-1 rounded-md bg-bad-soft/40 px-2 py-1.5 text-xs text-bad-text">
            {t(`result.${d.result_code}`, { defaultValue: '' }) || d.result_message}
            {d.result_message && t(`result.${d.result_code}`, { defaultValue: '' }) && <span className="mt-0.5 block text-muted">{d.result_message}</span>}
          </p>
        )}
        {d.status === 'unknown' && <p className="m-0 mt-1 text-xs text-warn">{t(d.result_code === 'interrupted' ? 'actions:failure.interrupted' : 'actions:failure.no_answer')}</p>}
        {d.status === 'applied' && d.result_message && <p className="m-0 mt-1 text-xs text-warn">{d.result_message}</p>}
        {d.status === 'cancelled' && <p className="m-0 text-xs text-muted">{t(`result.${d.result_code}`, { defaultValue: d.result_message || d.result_code })}</p>}
        {d.started_before_disable && <p className="m-0 text-xs text-warn">{t('inFlight')}</p>}
        {d.status === 'rejected' && d.decision_note && <p className="m-0 text-xs text-muted">“{d.decision_note}”</p>}
        {d.may_decide && (
          <div className="mt-1.5 flex gap-1.5">
            <Button size="sm" variant="success" disabled={decide.isPending} onClick={() => decide.mutate({ id: d.id, approve: true }, { onError: e => toast({ title: e.message, tone: 'bad' }) })}>
              <Check size={14} aria-hidden />{t('approve')}
            </Button>
            <Button size="sm" variant="ghost" disabled={decide.isPending} onClick={() => { decide.reset(); setNote(''); setRejecting(true); }}>
              <X size={14} aria-hidden />{t('reject')}
            </Button>
          </div>
        )}
        {own && <span className="text-xs text-warn">{t('needsOther')}</span>}
      </div>
      <Dialog open={rejecting} onOpenChange={setRejecting}>
        <DialogContent title={t('rejectTitle')}>
          <Field label={t('rejectNote')} error={decide.error?.message}>
            {control => <Textarea {...control} value={note} onChange={e => setNote(e.target.value)} rows={3} maxLength={500} autoFocus />}
          </Field>
          <DialogFooter>
            <Button variant="ghost" onClick={() => setRejecting(false)}>{t('cancel')}</Button>
            <Button variant="danger" disabled={!note.trim() || decide.isPending}
              onClick={() => decide.mutate({ id: d.id, approve: false, note }, { onSuccess: () => setRejecting(false) })}>{t('reject')}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </li>
  );
}
