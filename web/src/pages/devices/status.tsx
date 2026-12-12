import { useTranslation } from 'react-i18next';
import { StatusPill, Tooltip } from '../../ui';
import type { Device } from './api';

/** The status label of a device: online, warning with the resources at fault, or Edge offline. */
export function DeviceStatus({ device, compact }: { device: Device; compact?: boolean }) {
  const { t } = useTranslation('devices');
  if (device.health === 'ok') return <StatusPill tone="ok">{t('status.online')}</StatusPill>;
  if (device.health === 'warn') {
    const readings = device.warning_codes.map(code => t(`status.readings.${code}`, { defaultValue: code }));
    const warning = readings.length ? t('status.warningWith', { items: readings.join(t('status.separator')) }) : t('status.warning');
    if (compact && readings.length) {
      return (
        <Tooltip content={warning}>
          <span tabIndex={0} aria-label={warning} className="inline-flex cursor-help rounded outline-offset-2">
            <StatusPill tone="warn">{t('status.warning')}</StatusPill>
          </span>
        </Tooltip>
      );
    }
    return <StatusPill tone="warn">{warning}</StatusPill>;
  }
  if (device.last_seen_at === null) return <StatusPill tone="neutral">{t(compact ? 'status.awaiting' : 'status.waiting')}</StatusPill>;
  return <StatusPill tone="bad">{t('status.offline')}</StatusPill>;
}

/** The metrics to show for a device, or null when it is offline or has none: a stale value is never shown as current. */
export function currentMetrics(device: Device) {
  return device.status === 'online' ? device.metrics : null;
}
