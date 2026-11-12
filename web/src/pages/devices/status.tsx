import { StatusPill } from '../../ui';
import type { Device, DeviceMetrics } from './api';

/** The status label of a device: online, warning with the resources at fault, or Edge offline. */
export function DeviceStatus({ device }: { device: Device }) {
  if (device.health === 'ok') return <StatusPill tone="ok">在线</StatusPill>;
  if (device.health === 'warn') return <StatusPill tone="warn">{device.warnings.length > 0 ? `警告 · ${device.warnings.join('、')}` : '警告'}</StatusPill>;
  return <StatusPill tone="neutral">{device.last_seen_at === null ? '等待首次上报' : 'Edge 离线'}</StatusPill>;
}

/** The metrics to show for a device, or null when it is offline or has none: a stale value is never shown as current. */
export function currentMetrics(device: Device) {
  return device.status === 'online' ? device.metrics : null;
}

/** Disk usage, or undefined when the Edge could not read any filesystem (it then reports no mount point). */
export function diskPercent(metrics: DeviceMetrics | null): number | undefined {
  return metrics && metrics.disk_mountpoint ? metrics.disk_percent : undefined;
}
