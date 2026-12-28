import { describe, expect, it } from 'vitest';
import type { Device, MiddlewareInstance } from './api';
import { bucketUsagePercent, buildHostQuadrant, buildHostResourceBuckets, deriveMiddlewareSummary, groupHostPlatforms } from './resourceBuckets';

const baseHost: Device = {
  id: 1,
  name: 'host-1',
  edge_runtime: 'host',
  edge_version: '0.1.0',
  status: 'online',
  health: 'unknown',
  metrics_status: 'missing',
  warning_codes: [],
  primary_ip: '10.0.0.1',
  enrolled_at: '2026-12-19T00:00:00Z',
  last_seen_at: '2026-12-19T00:00:00Z',
  edge_runtimes: ['host'],
  agents: [],
  machine_conflict: false,
  metrics: null,
  facts: {
    hostname: 'host-1',
    os: 'linux',
    platform: 'Ubuntu',
    platform_version: '24.04',
    kernel_version: '',
    arch: 'amd64',
    cpu_model: '',
    cpu_cores: 4,
    memory_bytes: 8192,
    boot_time: '',
    disks: null,
    interfaces: null,
  },
};

describe('resourceBuckets', () => {
  it('excludes null and non-finite values instead of coercing them to zero', () => {
    expect(bucketUsagePercent([null, undefined, NaN, Infinity, 0, 49.9, 50, 79.9, 80, 89.9, 90, 100])).toEqual({
      lt50: 2,
      mid: 2,
      warn: 2,
      high: 2,
      measured: 8,
    });
  });

  it('counts each fresh reading independently, excluding retained snapshots and empty reports', () => {
    const online: Device = {
      ...baseHost,
      metrics_status: 'fresh',
      metrics: { at: '2026-12-19T00:00:00Z', cpu_percent: 25, memory_percent: 82, disk_percent: null, disk_mountpoint: '/' },
    };
    const offline: Device = {
      ...baseHost,
      id: 2,
      status: 'offline',
      health: 'offline',
      metrics_status: 'fresh',
      metrics: { at: '2026-12-18T00:00:00Z', cpu_percent: 99, memory_percent: 99, disk_percent: 99, disk_mountpoint: '/' },
    };
    const stale: Device = { ...baseHost, id: 3, metrics_status: 'stale', metrics: offline.metrics };
    const empty: Device = {
      ...baseHost, id: 4,
      metrics: { at: '2026-12-19T00:00:00Z', cpu_percent: null, memory_percent: null, disk_percent: null, disk_mountpoint: '' },
    };
    const dist = buildHostResourceBuckets([online, offline, stale, empty]);
    expect(dist.hasAny).toBe(true);
    expect(dist.cpu).toEqual({ lt50: 1, mid: 0, warn: 0, high: 0, measured: 1 });
    expect(dist.memory).toEqual({ lt50: 0, mid: 0, warn: 1, high: 0, measured: 1 });
    expect(dist.disk).toEqual({ lt50: 0, mid: 0, warn: 0, high: 0, measured: 0 });
    expect(buildHostResourceBuckets([offline, stale, empty]).hasAny).toBe(false);
  });

  it('keeps an incomplete point neutral and omits stale or unmeasured axes from both host quadrants', () => {
    const metrics = { at: '2026-12-19T00:00:00Z', cpu_percent: 0, memory_percent: 35, disk_percent: null, disk_mountpoint: '' };
    const fresh: Device = { ...baseHost, metrics_status: 'fresh', metrics };
    const { points, missingCount } = buildHostQuadrant([
      fresh, { ...fresh, id: 2, metrics_status: 'stale' }, { ...fresh, id: 3, metrics: { ...metrics, cpu_percent: null } },
      { ...fresh, id: 4, health: 'warn', metrics: { ...metrics, memory_percent: 90 } },
    ], 'Disk');
    expect(missingCount).toBe(2);
    expect(points).toHaveLength(2);
    expect(points[0]).toMatchObject({ x: 0, y: 35, tone: 'neutral', detail: 'Disk: —' });
    expect(points[0].size).toBeUndefined();
    expect(points[1]).toMatchObject({ x: 0, y: 90, tone: 'bad' });
  });

  it('derives middleware liveness, stale count, and sorted subtypes', () => {
    const baseMw: MiddlewareInstance = {
      id: 1, kind: 'middleware', name: 'db', subtype: 'MySQL', status: 'ok', stale: false, reason: null,
      host: null, address: '', protocol: '', port: 0, process: '', dependents: null, liveness: 'up',
      liveness_reason: '', sources: null, last_seen_at: null, environment: '', peer_endpoints: null, joined: null,
    };
    expect(deriveMiddlewareSummary([
      baseMw,
      { ...baseMw, id: 2, subtype: 'redis', liveness: 'down', stale: true },
      { ...baseMw, id: 3, subtype: 'mysql', liveness: 'unknown', stale: true },
    ])).toEqual({
      liveness: { up: 1, down: 1, unknown: 1 },
      subtypes: [
        { subtype: 'mysql', count: 2 },
        { subtype: 'redis', count: 1 },
      ],
      stale: 2,
    });
  });

  it('groups platforms or falls back to edge_runtime when platforms are empty', () => {
    const noPlatform = [
      { ...baseHost, edge_runtime: 'host' as const, facts: { ...baseHost.facts, platform: '' } },
      { ...baseHost, id: 2, edge_runtime: 'k8s' as const, facts: { ...baseHost.facts, platform: '' } },
    ];
    expect(groupHostPlatforms(noPlatform, 'Other', rt => rt.toUpperCase())).toEqual([
      { key: 'host', label: 'HOST', count: 1 },
      { key: 'k8s', label: 'K8S', count: 1 },
    ]);
  });
});
