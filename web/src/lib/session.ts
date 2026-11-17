import { useMutation, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query';
import { api, ApiError } from './api';
import { assistantDock } from './assistantDock';

export interface User {
  id: number;
  username: string;
  display_name: string;
  role: 'admin' | 'operator' | 'viewer';
  /** True while the account still uses the factory password; a change is suggested, not required. */
  initial_password: boolean;
  /** True while the account has a password an administrator set; the API refuses everything but the change until then. */
  must_change_password: boolean;
}

/** What the login page may show before anyone has signed in. */
export interface PublicInfo {
  site: { name: string };
}

export interface SystemInfo {
  name: string;
  version: string;
  site: { name: string; timezone: string };
}

const meKey = ['me'];

const skipKey = ['password-prompt-skipped'];
const skipStorage = 'picus.skipPasswordPrompt';

/** Whether the user dismissed the change-password prompt. Kept for the browser tab, so a reload does not ask again; sign-out forgets it. */
export function usePasswordPromptSkipped() {
  const client = useQueryClient();
  const { data: skipped = false } = useQuery({ queryKey: skipKey, queryFn: () => sessionStorage.getItem(skipStorage) === '1', staleTime: Infinity });
  const skip = () => {
    sessionStorage.setItem(skipStorage, '1');
    client.setQueryData(skipKey, true);
  };
  return [skipped, skip] as const;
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
      client.setQueryData(meKey, null);
      sessionStorage.removeItem(skipStorage);
      // The drawer's conversation belongs to the account that just left.
      assistantDock.reset();
      client.removeQueries({ predicate: query => query.queryKey[0] !== meKey[0] });
    },
  });
}

/** Changing the password ends the account's sessions elsewhere; this one stays signed in. */
export function useChangePassword() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (passwords: { current_password: string; new_password: string }) => api<void>('/auth/password', { method: 'POST', body: passwords }),
    onSuccess: () => client.setQueryData<User | null>(meKey, user => (user ? { ...user, initial_password: false, must_change_password: false } : user)),
  });
}

/**
 * For the query client's error hooks: when the server refuses a call because the password must be
 * changed first, the cached user says so, and the app shows the change instead of the console.
 */
export function onPasswordChangeRequired(client: QueryClient, error: unknown) {
  if (error instanceof ApiError && error.code === 'auth.password_change_required') {
    client.setQueryData<User | null>(meKey, user => (user ? { ...user, must_change_password: true } : user));
  }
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
