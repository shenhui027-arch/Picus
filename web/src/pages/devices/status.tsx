import { useTranslation } from 'react-i18next';
import { StatusPill } from '../../ui';
import type { Device } from './api';

/** The status label of a device: online, warning with the resources at fault, or Edge offline. */
export function DeviceStatus({ device }: { device: Device }) {
  const { t } = useTranslation('devices');
  if (device.health === 'ok') return <StatusPill tone="ok">{t('status.online')}</StatusPill>;
  if (device.health === 'warn') {
    const readings = device.warning_codes.map(code => t(`status.readings.${code}`, { defaultValue: code }));
    return <StatusPill tone="warn">{readings.length > 0 ? t('status.warningWith', { items: readings.join(t('status.separator')) }) : t('status.warning')}</StatusPill>;
  }
  return <StatusPill tone={device.last_seen_at === null ? 'neutral' : 'bad'}>{device.last_seen_at === null ? t('status.waiting') : t('status.offline')}</StatusPill>;
}

/** The metrics to show for a device, or null when it is offline or has none: a stale value is never shown as current. */
export function currentMetrics(device: Device) {
  return device.status === 'online' ? device.metrics : null;
}
