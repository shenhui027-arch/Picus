import { CircleCheck, ShieldAlert, TerminalSquare } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router';
import { formatDuration } from '../../lib/format';
import { Button, Dialog, DialogContent, DialogFooter, DialogTrigger, Field, Spinner, Switch, Textarea, toast, ToggleChips, Tooltip } from '../../ui';
import type { Device } from '../devices/api';
import { defaultMinutes, durations, useRequestTerminal } from './api';
import { RootRisk, useRootBlock } from './ApprovalCard';
import { TerminalWho } from './parts';

function Form({ device, onClose }: { device: Device; onClose: () => void }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'request' });
  const navigate = useNavigate();
  const create = useRequestTerminal();
  const [reason, setReason] = useState('');
  const [minutes, setMinutes] = useState<number>(defaultMinutes);
  const [upload, setUpload] = useState(false);
  const [download, setDownload] = useState(false);
  const [root, setRoot] = useState(false);
  const [tried, setTried] = useState(false);
  const scope = device.facts.terminal;
  const rootBlock = useRootBlock()(device);

  function submit(event: FormEvent) {
    event.preventDefault();
    setTried(true);
    if (!reason.trim()) return;
    create.mutate(
      { device_id: device.id, reason: reason.trim(), minutes, upload: !!scope?.upload && upload, download: !!scope?.download && download, root: !rootBlock && root },
      { onSuccess: () => toast({ title: t('done'), tone: 'ok' }) },
    );
  }

  if (create.isSuccess) {
    return (
      <>
        <p className="ui-reveal flex items-start gap-2 text-[13px] leading-5">
          <CircleCheck size={16} aria-hidden className="mt-0.5 shrink-0 text-ok" />
          <span>{t('doneText')}</span>
        </p>
        <DialogFooter>
          <Button onClick={onClose}>{t('close')}</Button>
          <Button variant="primary" onClick={() => navigate(`/approvals?scope=mine&id=${create.data.id}`)}>{t('toApprovals')}</Button>
        </DialogFooter>
      </>
    );
  }
  return (
    <form onSubmit={submit} noValidate className="flex flex-col gap-3.5">
      <TerminalWho user={root && !rootBlock ? 'root' : scope?.user} shell={root && !rootBlock ? undefined : scope?.shell} root={root && !rootBlock} privileged={scope?.privileged} groups={scope?.privileged_groups} />
      <p className="m-0 text-[13px] leading-5 text-muted">{t('note')}</p>
      <Field label={t('reason')} error={tried && !reason.trim() ? t('required') : undefined}>
        {control => <Textarea {...control} data-autofocus rows={3} maxLength={500} value={reason} onChange={event => setReason(event.target.value)} />}
      </Field>
      <div className="flex flex-col gap-1">
        <span id="terminal-minutes" className="text-[13px] font-medium">{t('duration')}</span>
        <ToggleChips
          single aria-labelledby="terminal-minutes" value={[String(minutes)]} options={durations.map(value => ({ value: String(value), label: formatDuration(value * 60_000) }))}
          onChange={([next]) => setMinutes(Number(next))}
        />
      </div>
      <div className="flex flex-col gap-1.5">
        <label className={`flex items-center gap-2.5 text-[13px] ${rootBlock ? 'text-dim' : ''}`}>
          <Switch checked={!rootBlock && root} disabled={!!rootBlock} onCheckedChange={setRoot} />
          <ShieldAlert size={13} aria-hidden className={root && !rootBlock ? 'text-bad' : 'text-dim'} />{t('root')}
        </label>
        {rootBlock ? <p className="m-0 pl-[46px] text-xs leading-[18px] text-dim">{rootBlock}</p>
          : root && <RootRisk className="ui-reveal rounded-r-md" />}
      </div>
      {(scope?.upload || scope?.download) && (
        <div className="flex flex-col gap-2">
          {scope.upload && <label className="flex items-center gap-2.5 text-[13px]"><Switch checked={upload} onCheckedChange={setUpload} />{t('upload')}</label>}
          {scope.download && <label className="flex items-center gap-2.5 text-[13px]"><Switch checked={download} onCheckedChange={setDownload} />{t('download')}</label>}
        </div>
      )}
      {create.isError && <p role="alert" className="ui-reveal text-[13px] text-bad">{create.error.message}</p>}
      <DialogFooter>
        <Button onClick={onClose}>{t('cancel')}</Button>
        <Button type="submit" variant="primary" disabled={create.isPending}>{create.isPending && <Spinner />}{t('submit')}</Button>
      </DialogFooter>
    </form>
  );
}

/** The device's "request a terminal" button: a secondary action, disabled (with the reason on hover) for a machine that has not opened one or cannot open one now. */
export function RequestTerminal({ device }: { device: Device }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'request' });
  const [open, setOpen] = useState(false);
  // Each opening starts a fresh form, so the last request's text and result are not still there.
  const [round, setRound] = useState(0);
  const terminal = device.facts.terminal;
  const enabled = !!terminal?.enabled && !terminal.unavailable;
  const button = <Button disabled={!enabled}><TerminalSquare size={14} aria-hidden />{t('open')}</Button>;
  if (!enabled) {
    const why = terminal?.enabled ? t('unavailable', { reason: terminal.unavailable }) : t('notEnabled');
    return <Tooltip content={why}><span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">{button}</span></Tooltip>;
  }
  return (
    <Dialog open={open} onOpenChange={next => { if (next) setRound(round + 1); setOpen(next); }}>
      <DialogTrigger asChild>{button}</DialogTrigger>
      <DialogContent size="sm" title={t('title', { name: device.name })}>
        <Form key={round} device={device} onClose={() => setOpen(false)} />
      </DialogContent>
    </Dialog>
  );
}
