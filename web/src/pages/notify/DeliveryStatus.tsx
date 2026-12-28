import { useTranslation } from 'react-i18next';
import { errorText } from '../../lib/api';
import { StatusPill, type Tone } from '../../ui';
import type { DeliveryResult, DeliveryStatus } from './api';

const statusTone: Record<DeliveryStatus, Tone> = { pending: 'neutral', retrying: 'warn', sent: 'ok', failed: 'bad', held: 'warn', digested: 'neutral', muted: 'neutral', skipped: 'neutral' };

export function DeliveryBadge({ delivery, last }: { delivery: DeliveryResult; last?: boolean }) {
  const { t } = useTranslation('notify');
  const { status, error_code, error_params } = delivery;
  if (status === 'skipped' && error_code === 'notify.delivery_unknown') {
    return <StatusPill tone="warn">{t('status.unknown')}</StatusPill>;
  }
  if (status === 'failed' && error_code === 'notify.delivery_abandoned') {
    return <StatusPill tone="neutral">{t(error_params?.reason === 'workflow_cancelled' ? 'status.cancelled' : 'status.stopped')}</StatusPill>;
  }
  return <StatusPill tone={statusTone[status]}>{last && status === 'sent' ? t('channels.lastOk') : t(`status.${status}`)}</StatusPill>;
}

export function DeliveryError({ delivery, placeholder }: { delivery: DeliveryResult; placeholder?: boolean }) {
  const { t } = useTranslation('notify');
  const { status, error_code, error_params, error } = delivery;
  const stopped = error_code === 'notify.delivery_abandoned';
  const unknown = error_code === 'notify.delivery_unknown';
  const reason = (stopped || unknown) && error_params?.reason
    ? t(`stopReason.${error_params.reason}`, { defaultValue: '' }) : '';
  const text = stopped
    ? reason || error || t('errors.delivery_abandoned')
    : unknown ? [reason, t('errors.delivery_unknown')].filter(Boolean).join(' · ') : errorText(error_code, error_params, error);
  if (status === 'sent' || !text) return placeholder ? <span className="text-dim">—</span> : null;
  return <span className={unknown ? 'text-warn' : stopped ? 'text-muted' : 'text-bad'}>{text}</span>;
}
