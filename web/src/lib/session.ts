import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useSyncExternalStore } from 'react';
import { api, ApiError } from './api';

export interface User {
  id: number;
  username: string;
  display_name: string;
  role: 'admin' | 'operator' | 'viewer';
  /** True while the account still uses the factory password. */
  initial_password: boolean;
}

/** What the login page may show before anyone has signed in. */
export interface PublicInfo {
  name: string;
  version: string;
  site: { name: string };
}

export interface SystemInfo {
  name: string;
  version: string;
  site: { name: string; timezone: string };
}

const meKey = ['me'];

const skipKey = 'picus.skipPasswordPrompt';
const skipListeners = new Set<() => void>();

function readSkipped() {
  try {
    return sessionStorage.getItem(skipKey) === '1';
  } catch {
    return false;
  }
}

function writeSkipped(skipped: boolean) {
  try {
    if (skipped) sessionStorage.setItem(skipKey, '1');
    else sessionStorage.removeItem(skipKey);
  } catch {
    // Storage blocked: the prompt then simply comes back on the next page load.
  }
  skipListeners.forEach(listener => listener());
}

/** Whether the user dismissed the change-password prompt in this browser tab; the choice ends with the tab or a sign-out. */
export function usePasswordPromptSkipped() {
  const skipped = useSyncExternalStore(
    listener => {
      skipListeners.add(listener);
      return () => { skipListeners.delete(listener); };
    },
    readSkipped,
  );
  return [skipped, () => writeSkipped(true)] as const;
}

/** The signed-in user, or null when there is no session. */
export function useMe() {
  return useQuery({
    queryKey: meKey,
    queryFn: async () => {
      try {
        return await api<User>('/auth/me');
      } catch (error) {
        if (error instanceof ApiError && error.status === 401) return null;
        throw error;
      }
    },
    staleTime: 60_000,
    retry: false,
  });
}

export function useLogin() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (credentials: { username: string; password: string }) => api<User>('/auth/login', { method: 'POST', body: credentials }),
    onSuccess: (user) => client.setQueryData(meKey, user),
  });
}

export function useLogout() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () => api<void>('/auth/logout', { method: 'POST', body: {} }),
    // Everything cached belongs to the session that just ended. The "me" query stays, set to
    // signed-out, because the app is watching it to decide between the console and the login page.
    onSuccess: () => {
      writeSkipped(false);
      client.setQueryData(meKey, null);
      client.removeQueries({ predicate: query => query.queryKey[0] !== meKey[0] });
    },
  });
}

/** Changing the password ends the account's sessions elsewhere; this one stays signed in. */
export function useChangePassword() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (passwords: { current_password: string; new_password: string }) => api<void>('/auth/password', { method: 'POST', body: passwords }),
    onSuccess: () => client.setQueryData<User | null>(meKey, user => (user ? { ...user, initial_password: false } : user)),
  });
}

export interface ComponentStatus {
  name: string;
  role: string;
  status: 'ok' | 'down' | 'not_configured';
  detail: string;
  /** Stable code for `detail`, translated by the home page; `value` fills its placeholder. */
  code?: string;
  value?: number;
}

/** Live state of the database and the observability components, re-checked every 15 seconds. */
export function useComponents() {
  return useQuery({ queryKey: ['system-components'], queryFn: () => api<ComponentStatus[]>('/system/components'), refetchInterval: 15_000 });
}

export function useSystemInfo() {
  return useQuery({ queryKey: ['system-info'], queryFn: () => api<SystemInfo>('/system/info'), staleTime: 5 * 60_000 });
}

/** Product name and version for the login page. Failing is fine: the page just leaves them out. */
export function usePublicInfo() {
  return useQuery({ queryKey: ['system-public'], queryFn: () => api<PublicInfo>('/system/public'), staleTime: 5 * 60_000, retry: false });
}
