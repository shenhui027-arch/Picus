import { ArrowDownToLine, ArrowUpFromLine, ShieldAlert } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { formatDuration } from '../../lib/format';
import { Badge, Tooltip, type Tone } from '../../ui';
import { formatBytes } from '../devices/format';
import { CopyButton } from '../mcp/parts';
import type { TerminalTransfer } from './api';

const endTones: Record<string, Tone> = {
  exit: 'neutral',
  client_closed: 'neutral',
  idle_timeout: 'neutral',
  max_duration: 'neutral',
  expired: 'neutral',
  window_expired: 'neutral',
  window_ended: 'neutral',
  ended_by_user: 'neutral',
  device_removed: 'warn',
  terminated: 'warn',
  user_revoked: 'warn',
  device_offline: 'warn',
  not_enabled_on_device: 'warn',
  terminal_not_requester: 'warn',
  terminal_not_approved: 'warn',
  not_found: 'warn',
  scope_changed: 'warn',
  too_many_sessions: 'warn',
};

/** Why a session ended, as a label; a reason nobody translated shows as its code, and anything unexpected reads as a fault. */
export function EndReasonBadge({ reason }: { reason: string }) {
  const { t } = useTranslation('terminal');
  return <Badge tone={endTones[reason] ?? 'bad'}>{t(`end.${reason}`, { defaultValue: reason })}</Badge>;
}

interface Ended { end_reason: string; end_detail: string; ended_by?: string }

/** The one-line particulars of an ending: the exit code, who forced it, the refusal code. '' when there are none. */
export function useEndDetail(): (session: Ended) => string {
  const { t } = useTranslation('terminal');
  return ({ end_reason: reason, end_detail: detail, ended_by: by }) => {
    if (reason === 'exit') return detail ? t('detail.exit', { code: detail }) : '';
    if (reason === 'terminated') return by ? t('detail.terminatedBy', { name: by }) : '';
    // A window ended early carries the window's own reason as the detail.
    if (reason === 'window_ended') return detail ? (windowEndCodes.includes(detail) ? t(`window.end.${detail}`) : t('window.ended')) : '';
    // A detail is a code (a refusal) or a number, never the server's own wording; a code nobody translated shows as it came.
    return detail ? t(`refused.${detail}`, { defaultValue: detail }) : '';
  };
}

/** How a window ended: by the clock, or early for a reason (a code the console translates). */
export function WindowEndBadge({ reason }: { reason: string }) {
  const { t } = useTranslation('terminal');
  if (!reason || reason === 'expired') return <Badge>{t('window.expired')}</Badge>;
  // A reason this console does not know reads as a plain ending, never as a raw code.
  if (!windowEndCodes.includes(reason)) return <Badge>{t('window.ended')}</Badge>;
  return <Badge tone={endTones[reason] ?? 'warn'}>{t(`window.end.${reason}`)}</Badge>;
}

const windowEndCodes = ['user_revoked', 'terminated', 'ended_by_user', 'device_removed', 'scope_changed'];

/** What a terminal request says about itself on one line: `ops · /bin/sh · 2 小时`, with quiet marks for file directions asked. */
export function TerminalSummary({ params }: { params: Record<string, string> }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'scope' });
  const minutes = Number(params.minutes);
  const parts = [params.user, params.shell, minutes > 0 ? formatDuration(minutes * 60_000) : ''].filter(Boolean);
  return (
    <span className="inline-flex max-w-full items-center gap-1.5">
      <span className="truncate">{parts.join(' · ')}</span>
      {params.upload === 'true' && <ArrowUpFromLine size={11} aria-label={t('upload')} className="shrink-0" />}
      {params.download === 'true' && <ArrowDownToLine size={11} aria-label={t('download')} className="shrink-0" />}
    </span>
  );
}

/** Which directions of file transfer a window has (or a device offers), as quiet badges; nothing when neither. */
export function ScopeBadges({ upload, download }: { upload?: boolean; download?: boolean }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'scope' });
  if (!upload && !download) return null;
  return (
    <span className="inline-flex flex-wrap items-center gap-1">
      {upload && <Badge><span className="inline-flex items-center gap-1"><ArrowUpFromLine size={11} aria-hidden />{t('upload')}</span></Badge>}
      {download && <Badge><span className="inline-flex items-center gap-1"><ArrowDownToLine size={11} aria-hidden />{t('download')}</span></Badge>}
    </span>
  );
}

/** What a terminal request asks for, from its params (all strings): the length and the file directions. */
export function TerminalAsk({ params, className = '' }: { params: Record<string, string>; className?: string }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'scope' });
  const minutes = Number(params.minutes) || 60;
  const upload = params.upload === 'true';
  const download = params.download === 'true';
  return (
    <div className={`flex flex-wrap items-center gap-1.5 text-[13px] ${className}`}>
      <Badge tone="accent">{formatDuration(minutes * 60_000)}</Badge>
      <ScopeBadges upload={upload} download={download} />
      {!upload && !download && <span className="text-xs text-dim">{t('noTransfer')}</span>}
    </div>
  );
}

/** The device's terminal scope on its detail: which transfer directions are open and the limits it reported. */
export function DeviceTerminalScope({ terminal }: { terminal: { enabled: boolean; upload?: boolean; download?: boolean; max_file_bytes?: number; max_window_bytes?: number } | null | undefined }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'scope' });
  if (!terminal?.enabled) return null;
  const { upload, download, max_file_bytes: file, max_window_bytes: total } = terminal;
  return (
    <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted">
      <Badge tone="accent">{t('terminal')}</Badge>
      {upload || download ? <ScopeBadges upload={upload} download={download} /> : <span className="text-dim">{t('noTransfer')}</span>}
      {(upload || download) && !!file && <span className="tabular-nums">{t('maxFile', { size: formatBytes(file) })}</span>}
      {(upload || download) && !!total && <span className="tabular-nums">{t('maxWindow', { size: formatBytes(total) })}</span>}
    </div>
  );
}

/** A quiet "not recorded" mark, where a replay link would otherwise be. */
export function NotRecorded() {
  const { t } = useTranslation('terminal');
  return <span className="whitespace-nowrap text-xs text-dim">{t('recording.off')}</span>;
}

const resultTones: Record<string, Tone> = { done: 'ok', cancelled: 'neutral' };

/** One transfer as a line: direction, path, size, a short SHA-256 that copies whole, result. Never the file itself. */
export function TransferLine({ transfer, time }: { transfer: TerminalTransfer; time?: string }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'transfer' });
  const Icon = transfer.direction === 'upload' ? ArrowUpFromLine : ArrowDownToLine;
  // The file name in full; a very long one is cut in the middle so its ending (the extension) stays.
  const name = transfer.path.replace(/\/+$/, '').split(/[\\/]/).pop() || transfer.path;
  const cut = name.length > 28 ? name.length - 10 : name.length;
  return (
    <div tabIndex={0} className="group flex min-w-0 items-center gap-2 rounded text-[13px] leading-5 outline-offset-2">
      <Tooltip content={t(transfer.direction)}><span className="inline-flex shrink-0 text-muted"><Icon size={14} aria-label={t(transfer.direction)} /></span></Tooltip>
      <span title={transfer.path} className="flex min-w-0 flex-1 font-mono text-xs">
        <span className="truncate">{name.slice(0, cut)}</span>
        <span className="shrink-0">{name.slice(cut)}</span>
      </span>
      <span className="shrink-0 tabular-nums text-muted">{transfer.bytes > 0 ? formatBytes(transfer.bytes) : '—'}</span>
      {transfer.sha256 && (
        <span className="hidden shrink-0 items-center gap-0.5 group-focus-within:inline-flex group-hover:inline-flex">
          <Tooltip content={transfer.sha256}><span tabIndex={0} className="font-mono text-xs text-dim">{transfer.sha256.slice(0, 8)}</span></Tooltip>
          <CopyButton text={transfer.sha256} label={t('copyHash')} showText={false} />
        </span>
      )}
      <Badge tone={resultTones[transfer.result] ?? 'bad'}>{t(`result.${transfer.result}`, { defaultValue: transfer.result })}</Badge>
      {time && <span className="shrink-0 whitespace-nowrap text-right tabular-nums text-dim">{time}</span>}
    </div>
  );
}

/** Who the shell will run as, so a person approving or opening it sees that; running as root (or as good as) is a warning of its own. */
export function TerminalWho({ user, shell, privileged, className = '' }: { user?: string; shell?: string; privileged?: boolean; className?: string }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'who' });
  if (!user && !privileged) return null;
  return (
    <div className={`flex flex-col gap-1.5 ${className}`}>
      {user && <p className="m-0 text-[13px] leading-5">{t('loginAs', { user })}{shell && <span className="font-mono text-xs text-muted"> · {shell}</span>}</p>}
      {privileged && (
        <p role="alert" className="m-0 flex items-start gap-2 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] font-medium leading-5 text-bad-text">
          <ShieldAlert size={15} aria-hidden className="mt-0.5 shrink-0" />{t('privileged')}
        </p>
      )}
    </div>
  );
}
