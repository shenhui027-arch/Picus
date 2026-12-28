import { useTranslation } from 'react-i18next';
import { StatusPill, Tooltip } from '../../ui';
import type { Device, DeviceMetrics, MetricsStatus } from './api';

type Readings = Partial<Pick<DeviceMetrics, 'cpu_percent' | 'memory_percent' | 'disk_percent'>>;

/** Device and topology snapshots use the server's freshness decision, independent of the last heartbeat. */
export function currentMetrics<T extends Readings>(
  host: ({ status: Device['status'] } | { online: boolean }) & { metrics_status?: MetricsStatus; metrics?: T | null },
): T | null {
  const online = 'online' in host ? host.online : host.status === 'online';
  const m = host.metrics;
  if (!online || host.metrics_status !== 'fresh' || !m) return null;
  return [m.cpu_percent, m.memory_percent, m.disk_percent].some(Number.isFinite) ? m : null;
}

export function sampleIssue(status: MetricsStatus | undefined, current: Readings | null) {
  if (status === 'stale') return 'metricsStale';
  if (!current) return 'metricsMissing';
  if (![current.cpu_percent, current.memory_percent, current.disk_percent].every(Number.isFinite)) return 'metricsPartial';
}

/** A live Edge can report no readings, a partial sample, or an independent resource warning. */
export function DeviceStatus({ device, compact }: { device: Device; compact?: boolean }) {
  const { t } = useTranslation('devices');
  if (device.status === 'offline') {
    if (device.last_seen_at === null) return <StatusPill tone="neutral">{t(compact ? 'status.awaiting' : 'status.waiting')}</StatusPill>;
    return <StatusPill tone="bad">{t('status.offline')}</StatusPill>;
  }
  const metrics = currentMetrics(device);
  const issue = sampleIssue(device.metrics_status, metrics);
  const warning = device.health === 'warn' && metrics !== null;
  const healthy = device.health === 'ok' && !issue;
  const readings = warning ? device.warning_codes.map(code => t(`status.readings.${code}`, { defaultValue: code })) : [];
  const health = warning
    ? (readings.length ? t('status.warningWith', { items: readings.join(t('status.separator')) }) : t('status.warning'))
    : t(healthy ? 'status.healthy' : 'status.healthUnknown');
  const reason = issue && t(`status.${issue}`);
  const tone = warning ? 'warn' : healthy ? 'ok' : 'neutral';
  if (compact) {
    const detail = [health, reason].filter(Boolean).join(' · ');
    const short = warning ? t('status.warning') : reason ?? health;
    return (
      <span className="inline-flex flex-col items-start">
        {issue || readings.length > 0 ? (
          <Tooltip content={detail}>
            <span tabIndex={0} data-row-tooltip="" aria-label={detail} className="inline-flex cursor-help rounded outline-offset-2">
              <StatusPill tone={tone}>{short}</StatusPill>
            </span>
          </Tooltip>
        ) : <StatusPill tone={tone}>{short}</StatusPill>}
        <span className="text-xs text-muted">{t('status.online')}</span>
      </span>
    );
  }
  return (
    <span className="inline-flex flex-wrap items-center gap-x-2 gap-y-0.5">
      <StatusPill tone={tone}>{health}</StatusPill>
      <span className="text-xs text-muted">{t('status.online')}{reason && ` · ${reason}`}</span>
    </span>
  );
}
