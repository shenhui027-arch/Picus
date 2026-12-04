import { ArrowDownToLine, ArrowUpFromLine, ShieldAlert, UserRound } from 'lucide-react';
import type { TFunction } from 'i18next';
import { useTranslation } from 'react-i18next';
import { formatDuration } from '../../lib/format';
import { Badge, CopyButton, Tooltip, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { formatBytes } from '../devices/format';
import type { ActionRequest } from '../actions/api';
import type { TerminalTransfer } from './api';

const endTones: Record<string, Tone> = {
  exit: 'neutral',
  client_closed: 'neutral',
  idle_timeout: 'neutral',
  max_duration: 'neutral',
  expired: 'neutral',
  window_expired: 'neutral',
  window_ended: 'neutral',
  window_not_active: 'neutral',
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
  window_full: 'warn',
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

/** What a terminal request says about itself on one line: `ops · /bin/sh · 2 小时` (a red `root` for root), with quiet marks for the file directions; once decided, what was granted. */
export function TerminalSummary({ request }: { request: Pick<ActionRequest, 'params' | 'granted_root' | 'granted_upload' | 'granted_download'> }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'scope' });
  const { params } = request;
  const minutes = Number(params.minutes);
  const root = request.granted_root ?? params.root === 'true';
  const upload = request.granted_upload ?? params.upload === 'true';
  const download = request.granted_download ?? params.download === 'true';
  const parts = [root ? '' : params.user, params.shell, minutes > 0 ? formatDuration(minutes * 60_000) : ''].filter(Boolean);
  return (
    <span className="inline-flex max-w-full items-center gap-1.5">
      {root && <span className="inline-flex shrink-0 items-center gap-0.5 font-mono font-semibold text-bad-text"><ShieldAlert size={11} aria-hidden />root<span aria-hidden className="font-sans font-normal text-dim"> ·</span></span>}
      <span className="truncate">{parts.join(' · ')}</span>
      {upload && <ArrowUpFromLine size={11} aria-label={t('upload')} className="shrink-0" />}
      {download && <ArrowDownToLine size={11} aria-label={t('download')} className="shrink-0" />}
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

/** A quiet "not recorded" mark, where a replay link would otherwise be. */
export function NotRecorded() {
  const { t } = useTranslation('terminal');
  return <span className="whitespace-nowrap text-xs text-dim">{t('recording.off')}</span>;
}

const resultTones: Record<string, Tone> = { done: 'ok', cancelled: 'neutral', running: 'info', uncertain: 'warn' };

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
      <Tooltip content={transfer.path}>
        <span tabIndex={0} className="flex min-w-0 flex-1 rounded-sm font-mono text-xs outline-offset-2">
          <span className="truncate">{name.slice(0, cut)}</span>
          <span className="shrink-0">{name.slice(cut)}</span>
        </span>
      </Tooltip>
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

const sudoGroups = new Set(['sudo', 'wheel', 'admin']);

/** Why a non-root login is still as good as root, in one sentence naming the user: sudo rights, Docker, or any other such group. */
export function privilegeText(t: TFunction<'terminal', 'who'>, user: string, groups: readonly string[] = []): string {
  if (groups.length === 0) return t('privilegedUnknown', { user: user || '—' });
  const sudo = groups.filter(g => sudoGroups.has(g));
  const docker = groups.filter(g => g === 'docker');
  const other = groups.filter(g => !sudoGroups.has(g) && g !== 'docker');
  const parts = [
    sudo.length ? t('privSudo') : '',
    docker.length ? t('privDocker') : '',
    other.length ? t('privOther', { groups: other.join(t('listJoin')) }) : '',
  ].filter(Boolean);
  return t('privLead', { user: user || '—', parts: parts.join(t('partJoin')) });
}

/** The quiet amber note for a user who is not root but can become it: says exactly why. */
export function PrivilegeNote({ user, groups, className = '' }: { user?: string; groups?: readonly string[]; className?: string }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'who' });
  return (
    <p role="note" className={`m-0 flex items-start gap-2 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2 text-[13px] leading-5 text-fg ${className}`}>
      <ShieldAlert size={15} aria-hidden className="mt-0.5 shrink-0 text-warn" />{privilegeText(t, user ?? '', groups)}
    </p>
  );
}

/** Who the shells run as: a red-edged `root` mark, an amber privileged mark, or the system user in quiet monospace. */
export function Identity({
  root,
  user,
  demoted = false,
  privileged = false,
  size = 'md',
  className,
}: {
  root: boolean;
  user: string;
  demoted?: boolean;
  privileged?: boolean;
  size?: 'sm' | 'md';
  className?: string;
}) {
  const { t } = useTranslation('terminal', { keyPrefix: 'card' });
  const pad = size === 'sm' ? 'h-5 px-1.5 text-[11px]' : 'h-6 px-2 text-xs';
  const iconSize = size === 'sm' ? 11 : 12;
  if (root) {
    return (
      <span className={cx('inline-flex shrink-0 items-center gap-1 rounded-md border border-bad-line bg-bad-soft font-mono font-semibold text-bad-text', pad, className)}>
        <ShieldAlert size={iconSize} aria-hidden />root
      </span>
    );
  }
  if (privileged) {
    return (
      <span className={cx('inline-flex min-w-0 items-center gap-1 rounded-md border border-warn/40 bg-warn-soft font-mono font-medium text-warn', pad, className)}>
        <ShieldAlert size={iconSize} aria-hidden className="shrink-0" />
        <span className="truncate">{user || '—'}</span>
      </span>
    );
  }
  return (
    <span className={cx('inline-flex min-w-0 shrink-0 items-center gap-1.5', className)}>
      <span className={cx('inline-flex min-w-0 items-center gap-1 rounded-md border border-line bg-panel-2 font-mono text-muted', pad)}>
        <UserRound size={iconSize} aria-hidden className="shrink-0" />
        <span className="truncate">{user || '—'}</span>
      </span>
      {demoted && <span className="text-xs text-dim max-sm:hidden">{t('demoted')}</span>}
    </span>
  );
}

/** Who the shell will run as, so a person approving or opening it sees that. Root asked for is a red warning; a user who can become root shows an amber note saying why. */
export function TerminalWho({ user, shell, root = false, privileged, groups, className = '' }: { user?: string; shell?: string; root?: boolean; privileged?: boolean; groups?: readonly string[]; className?: string }) {
  const { t } = useTranslation('terminal', { keyPrefix: 'who' });
  if (!user && !root && !privileged) return null;
  return (
    <div className={`flex flex-col gap-1.5 ${className}`}>
      {user && <p className="m-0 text-[13px] leading-5">{t('loginAs', { user })}{shell && <span className="font-mono text-xs text-muted"> · {shell}</span>}</p>}
      {root ? (
        <p role="alert" className="m-0 flex items-start gap-2 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] font-medium leading-5 text-bad-text">
          <ShieldAlert size={15} aria-hidden className="mt-0.5 shrink-0" />{t('privileged')}
        </p>
      ) : privileged && <PrivilegeNote user={user} groups={groups} />}
    </div>
  );
}
