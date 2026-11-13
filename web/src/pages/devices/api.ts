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

export interface EnrollmentToken {
  token: string;
  expires_at: string;
}

/** Creates a one-time enrollment token. It is only ever returned by this call. */
export function useCreateEnrollmentToken() {
  return useMutation({ mutationFn: () => api<EnrollmentToken>('/devices/enrollment-tokens', { method: 'POST', body: {} }) });
}
