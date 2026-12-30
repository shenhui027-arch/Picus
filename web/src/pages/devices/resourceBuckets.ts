import { formatPercent } from '../../lib/format';
import type { BubblePoint } from '../../ui';
import type { Device, MiddlewareInstance, MiddlewareSummary } from './api';
import { currentMetrics } from './status';

export interface UsageBuckets {
  lt50: number;
  mid: number;
  warn: number;
  high: number;
  measured: number;
}

/**
 * Splits finite percentage readings into <50%, 50-79%, 80-89%, and >=90% buckets.
 * Null, undefined, and non-finite values are excluded instead of coerced to zero.
 */
export function bucketUsagePercent(values: (number | null | undefined)[]): UsageBuckets {
  const result: UsageBuckets = { lt50: 0, mid: 0, warn: 0, high: 0, measured: 0 };
  for (const raw of values) {
    if (raw === null || raw === undefined || !Number.isFinite(raw)) continue;
    result.measured += 1;
    if (raw >= 90) result.high += 1;
    else if (raw >= 80) result.warn += 1;
    else if (raw >= 50) result.mid += 1;
    else result.lt50 += 1;
  }
  return result;
}

export interface HostResourceDistribution {
  cpu: UsageBuckets;
  memory: UsageBuckets;
  disk: UsageBuckets;
  hasAny: boolean;
}

/** Each resource counts only its own fresh readings from connected hosts. */
export function buildHostResourceBuckets(devices: Device[]): HostResourceDistribution {
  const metrics = devices.map(device => currentMetrics(device));
  const cpu = bucketUsagePercent(metrics.map(m => m?.cpu_percent));
  const memory = bucketUsagePercent(metrics.map(m => m?.memory_percent));
  const disk = bucketUsagePercent(metrics.map(m => m?.disk_percent));
  return {
    cpu,
    memory,
    disk,
    hasAny: cpu.measured > 0 || memory.measured > 0 || disk.measured > 0,
  };
}

/** A missing disk reading has no bubble size and cannot establish a healthy host. */
export function buildHostQuadrant(devices: Device[], diskLabel: string) {
  const points: BubblePoint[] = [];
  for (const device of devices) {
    const m = currentMetrics(device);
    if (!m) continue;
    const { cpu_percent: cpu, memory_percent: memory, disk_percent: disk } = m;
    if (cpu === null || !Number.isFinite(cpu) || memory === null || !Number.isFinite(memory)) continue;
    const hasDisk = disk !== null && Number.isFinite(disk);
    const peak = hasDisk ? Math.max(cpu, memory, disk) : Math.max(cpu, memory);
    points.push({
      key: String(device.id),
      label: device.name,
      x: cpu,
      y: memory,
      size: hasDisk ? Math.max(6, disk) : undefined,
      tone: peak >= 90 ? 'bad' : peak >= 75 ? 'warn' : hasDisk ? 'ok' : 'neutral',
      detail: `${diskLabel}: ${formatPercent(disk, 'percent')}`,
    });
  }
  return { points, missingCount: devices.length - points.length };
}

/**
 * Client-side fallback summary for middleware instances ONLY when the server
 * omitted `summary` and returned the full result set (`total <= items.length`).
 */
export function deriveMiddlewareSummary(items: MiddlewareInstance[]): MiddlewareSummary {
  const liveness: Record<string, number> = { up: 0, down: 0, unknown: 0 };
  const subtypeMap = new Map<string, number>();
  let stale = 0;
  for (const item of items) {
    if (item.liveness === 'up' || item.liveness === 'down' || item.liveness === 'unknown') {
      liveness[item.liveness] += 1;
    } else {
      liveness.unknown += 1;
    }
    if (item.stale) stale += 1;
    const key = (item.subtype ?? '').trim().toLowerCase();
    subtypeMap.set(key, (subtypeMap.get(key) ?? 0) + 1);
  }
  const subtypes = Array.from(subtypeMap, ([subtype, count]) => ({ subtype, count }))
    .sort((a, b) => (b.count !== a.count ? b.count - a.count : a.subtype.localeCompare(b.subtype)));
  return { liveness, subtypes, stale };
}

export interface PlatformSlice {
  key: string;
  label: string;
  count: number;
}

/**
 * Groups hosts by reported platform name (top 4 + other), falling back to edge_runtime
 * only when no host reports a platform name.
 */
export function groupHostPlatforms(devices: Device[], otherLabel: string, runtimeLabel: (rt: string) => string): PlatformSlice[] {
  const hasPlatform = devices.some(d => Boolean(d.facts?.platform?.trim()));
  const counts = new Map<string, { label: string; count: number }>();
  for (const d of devices) {
    if (hasPlatform) {
      const raw = d.facts?.platform?.trim();
      const key = raw ? raw.toLowerCase() : '__other__';
      const label = raw || otherLabel;
      const cur = counts.get(key);
      if (cur) cur.count += 1;
      else counts.set(key, { label, count: 1 });
    } else {
      const rt = d.edge_runtime ?? 'unknown';
      const cur = counts.get(rt);
      if (cur) cur.count += 1;
      else counts.set(rt, { label: runtimeLabel(rt), count: 1 });
    }
  }
  const sorted = Array.from(counts, ([key, value]) => ({ key, ...value }))
    .sort((a, b) => (b.count !== a.count ? b.count - a.count : a.label.localeCompare(b.label)));
  if (sorted.length <= 5) return sorted;
  const top = sorted.slice(0, 4);
  const rest = sorted.slice(4).reduce((sum, item) => sum + item.count, 0);
  return [...top, { key: '__other__', label: otherLabel, count: rest }];
}
