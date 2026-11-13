import { ShieldAlert } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Badge, type Tone } from '../../ui';

const endTones: Record<string, Tone> = {
  exit: 'neutral',
  client_closed: 'neutral',
  idle_timeout: 'neutral',
  max_duration: 'neutral',
  expired: 'neutral',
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
    // A detail is a code (a refusal) or a number, never the server's own wording; a code nobody translated shows as it came.
    return detail ? t(`refused.${detail}`, { defaultValue: detail }) : '';
  };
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
