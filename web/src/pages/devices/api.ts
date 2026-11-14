import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../lib/api';

export interface DeviceDisk {
  mountpoint: string;
  device: string;
  fstype: string;
  total_bytes: number;
}

export interface DeviceInterface {
  name: string;
  mac: string;
  /** CIDR addresses. Go serializes an empty slice as null. */
  addrs: string[] | null;
  up: boolean;
}

export interface DeviceFacts {
  hostname: string;
  os: string;
  platform: string;
  platform_version: string;
  kernel_version: string;
  arch: string;
  cpu_model: string;
  cpu_cores: number;
  memory_bytes: number;
  boot_time: string;
  disks: DeviceDisk[] | null;
  interfaces: DeviceInterface[] | null;
  /** What the machine's owner lets the platform do there (Edge flags); missing from an Edge too old to report it. Lists may be null. */
  scope?: DeviceScope | null;
  /** Whether the machine's owner opened remote terminals, and as which system user; missing from an Edge too old to report it. */
  terminal?: { enabled: boolean; user: string; shell: string; /** The user is root or in a group that is as good as root. */ privileged?: boolean;
    /** Which directions of file transfer the owner opened, and the limits (0 or missing = not reported). */
    upload?: boolean; download?: boolean; max_file_bytes?: number; max_window_bytes?: number;
  } | null;
}

export interface DeviceScope {
  /** --allow-actions: the master switch for actions. */
  actions: boolean;
  /** Restartable systemd units; a trailing "*" is a wildcard. */
  units: string[] | null;
  /** Directories files may be cleaned under. */
  clean_dirs: string[] | null;
  /** host:port the certificate check may connect to (loopback always). */
  cert_targets: string[] | null;
}

/** A percentage is null when the Edge could not read that item; it is never filled in with 0. */
export interface DeviceMetrics {
  at: string;
  cpu_percent: number | null;
  memory_percent: number | null;
  disk_percent: number | null;
  disk_mountpoint: string;
}

export interface Device {
  id: number;
  name: string;
  status: 'online' | 'offline';
  health: 'ok' | 'warn' | 'offline';
  /** The readings over the warning line: "cpu", "memory", "disk". */
  warning_codes: string[];
  primary_ip: string;
  edge_version: string;
  enrolled_at: string;
  last_seen_at: string | null;
  facts: DeviceFacts;
  /** The last snapshot. Still returned while the device is offline, but then it is no longer current. */
  metrics: DeviceMetrics | null;
}

export interface DeviceList {
  items: Device[];
  total: number;
  /** The server's clock; relative times are measured against it, not the browser's. */
  now: string;
}

const devicesKey = ['devices'];

/** All devices, refreshed every 10 seconds so online status stays current. */
export function useDevices() {
  return useQuery({ queryKey: devicesKey, queryFn: () => api<DeviceList>('/devices'), refetchInterval: 10_000 });
}

/** Removes a device; its Edge credential stops working at once. */
export function useRemoveDevice() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<void>(`/devices/${id}`, { method: 'DELETE' }),
    onSuccess: () => client.invalidateQueries({ queryKey: devicesKey }),
  });
}

export interface ContainerPort {
  protocol: string;
  host_ip?: string;
  /** 0 when the port is exposed but not published. */
  host_port: number;
  container_port: number;
}

export interface HostContainer {
  /** The topology node id. */
  id: number;
  container_id: string;
  name: string;
  image: string;
  state: string;
  runtime: string;
  started_at: string | null;
  /** null when the runtime does not expose ports (CRI); empty when there are none. */
  ports: ContainerPort[] | null;
  pod: string;
  namespace: string;
}

/**
 * How container collection stands on one host: `collected` (items is the full list), `not_enabled`
 * (the owner left it off), `failed` (reason / detail say why), `unknown` (never reported, or an Edge too old).
 */
export interface HostContainers {
  state: 'collected' | 'not_enabled' | 'failed' | 'unknown';
  reason: string;
  detail: string;
  observed_at: string | null;
  stale: boolean;
  dropped: number;
  items: HostContainer[];
  total: number;
}

/** The containers the Edge of one device last reported, refreshed with discovery. */
export function useHostContainers(deviceId: number) {
  return useQuery({
    queryKey: ['devices', deviceId, 'containers'],
    queryFn: () => api<HostContainers>(`/topology/hosts/${deviceId}/containers`),
    refetchInterval: 30_000,
  });
}

export interface EnrollmentToken {
  id: number;
  token: string;
  expires_at: string;
  uses: number;
}

/** Creates an enrollment token, one-time unless options ask for more uses. It is only ever returned by this call. */
export function useCreateEnrollmentToken() {
  const client = useQueryClient();
  return useMutation({ mutationFn: (options?: { uses: number; ttl_hours: number }) => api<EnrollmentToken>('/devices/enrollment-tokens', { method: 'POST', body: options ?? {} }), onSuccess: () => client.invalidateQueries({ queryKey: tokensKey }) });
}

/** An enrollment token still usable: not used up, not expired. The token itself is never listed. */
export interface PendingToken {
  id: number;
  created_by: string;
  created_at: string;
  uses: number;
  max_uses: number;
  expires_at: string;
}

const tokensKey = ['devices', 'enrollment-tokens'];

/** The enrollment tokens that can still be used (admin only). */
export function usePendingTokens(enabled: boolean) {
  return useQuery({ queryKey: tokensKey, queryFn: () => api<{ items: PendingToken[]; total: number }>('/devices/enrollment-tokens'), enabled });
}

/** Revokes a token: machines that have not enrolled with it yet can no longer do so. */
export function useRevokeEnrollmentToken() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<void>(`/devices/enrollment-tokens/${id}`, { method: 'DELETE' }),
    onSuccess: () => client.invalidateQueries({ queryKey: tokensKey }),
  });
}
