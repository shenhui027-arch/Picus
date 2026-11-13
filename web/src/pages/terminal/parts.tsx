import { useTranslation } from 'react-i18next';
import { Badge, type Tone } from '../../ui';
import { useMe } from '../../lib/session';

/** Operators and admins may open terminals; viewers only see. */
export function useCanOpenTerminal(): boolean {
  const role = useMe().data?.role;
  return role === 'admin' || role === 'operator';
}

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
};

/** Why a session ended, as a label; a reason nobody translated shows as its code, and anything unexpected reads as a fault. */
export function EndReasonBadge({ reason }: { reason: string }) {
  const { t } = useTranslation('terminal');
  return <Badge tone={endTones[reason] ?? 'bad'}>{t(`end.${reason}`, { defaultValue: reason })}</Badge>;
}

interface Ended { end_reason: string; end_detail: string; ended_by?: string }

/** The one-line particulars of an ending: the exit code, who forced it, the Edge's own refusal. '' when there are none. */
export function useEndDetail(): (session: Ended) => string {
  const { t } = useTranslation('terminal');
  return ({ end_reason: reason, end_detail: detail, ended_by: by }) => {
    if (reason === 'exit') return detail ? t('detail.exit', { code: detail }) : '';
    if (reason === 'terminated') return by ? t('detail.terminatedBy', { name: by }) : '';
    if (reason === 'edge_refused') return detail ? t(`refused.${detail}`, { defaultValue: detail }) : '';
    return detail;
  };
}
