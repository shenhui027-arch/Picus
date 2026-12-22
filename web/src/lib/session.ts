import { useMutation, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query';
import { api, ApiError, onPasswordChangeRequired, onSessionExpired } from './api';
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
interface PublicInfo {
  site: { name: string };
}

interface SystemInfo {
  name: string;
  version: string;
  build?: { commit?: string; time?: string } | string;
  site: { name: string; timezone: string };
  /** server.public_url from application.yaml; empty when not set. */
  public_url?: string;
}

const meKey = ['me'];

const skipKey = ['password-prompt-skipped'];
const skipStorage = 'picus.skipPasswordPrompt';

function readSkipStorage(): boolean {
  try { return sessionStorage.getItem(skipStorage) === '1'; } catch { return false; }
}

function clearSkipStorage() {
  try { sessionStorage.removeItem(skipStorage); } catch { /* storage off */ }
}

/** Clears cached data and tab state belonging to the previous session while keeping auth/public queries alive. */
function resetSessionState(client: QueryClient) {
  clearSkipStorage();
  client.setQueryData(skipKey, false);
  assistantDock.reset();
  client.removeQueries({
    predicate: query => query.queryKey[0] !== meKey[0] && query.queryKey[0] !== skipKey[0] && query.queryKey[0] !== 'system-public',
  });
}

/** Whether the user dismissed the change-password prompt. Kept for the browser tab, so a reload does not ask again; sign-out forgets it. */
export function usePasswordPromptSkipped() {
  const client = useQueryClient();
  const { data: skipped = false } = useQuery({ queryKey: skipKey, queryFn: readSkipStorage, staleTime: Infinity });
  const skip = () => {
    try { sessionStorage.setItem(skipStorage, '1'); } catch { /* storage off */ }
    client.setQueryData(skipKey, true);
  };
  return [skipped, skip] as const;
}

/** The signed-in user, or null when there is no session. */
export function useMe() {
  return useQuery({
    queryKey: meKey,
    queryFn: async ({ client, signal }) => {
      try {
        const user = await api<User>('/auth/me', { signal });
        const previous = client.getQueryData<User | null>(meKey);
        // A different tab can change the session cookie. Never reuse the previous
        // account's queries, drafts or page selections after an access change.
        if (!signal.aborted && previous && (previous.id !== user.id || previous.role !== user.role)) resetSessionState(client);
        return user;
      } catch (error) {
        if (error instanceof ApiError && error.status === 401) {
          clearSkipStorage();
          assistantDock.reset();
          return null;
        }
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
    onSuccess: user => {
      resetSessionState(client);
      client.setQueryData(meKey, user);
    },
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
      resetSessionState(client);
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
 * From now on, any response saying the password must be changed first (a reset while this tab was
 * open, say) marks the cached user, and the app shows the change instead of the console.
 */
export function followPasswordChangeRequired(client: QueryClient) {
  return onPasswordChangeRequired(() => client.setQueryData<User | null>(meKey, user => (user ? { ...user, must_change_password: true } : user)));
}

/** Returns to the login page and clears the ended session's cache whenever an API call reports an expired session. */
export function followSessionExpired(client: QueryClient) {
  return onSessionExpired(() => {
    if (!client.getQueryData<User | null>(meKey)) return;
    client.setQueryData(meKey, null);
    resetSessionState(client);
  });
}

export interface ComponentStatus {
  name: string;
  role: string;
  status: 'ok' | 'down' | 'not_configured';
  /** Only the live data source poll reports lifecycle. Database and draft probes omit it. */
  lifecycle?: 'not_configured' | 'pending' | 'connected' | 'error' | 'disabled';
  detail: string;
  /** Stable code for `detail`, translated by the home page; `value` fills its placeholder. */
  code?: string;
  value?: number;
}

/** Live state of the database and the observability components, re-checked every 15 seconds. */
export function useComponents(enabled = true) {
  return useQuery({ queryKey: ['system-components'], queryFn: () => api<ComponentStatus[]>('/system/components'), enabled, staleTime: 10_000, refetchInterval: 15_000 });
}

export function useSystemInfo() {
  return useQuery({ queryKey: ['system-info'], queryFn: () => api<SystemInfo>('/system/info'), staleTime: 5 * 60_000 });
}

/** Product name and version for the login page. Failing is fine: the page just leaves them out. */
export function usePublicInfo() {
  return useQuery({ queryKey: ['system-public'], queryFn: () => api<PublicInfo>('/system/public'), staleTime: 5 * 60_000, retry: false });
}

/** Operators and admins may perform mutating operations; viewers only read. */
export function useCanOperate(): boolean {
  const role = useMe().data?.role;
  return role === 'admin' || role === 'operator';
}

/** Only admins manage platform configuration, skills, and MCP servers. */
export function useIsAdmin(): boolean {
  return useMe().data?.role === 'admin';
}

/** The site's time zone; times are shown in it, not in the browser's. */
export function useTimezone(): string | undefined {
  return useSystemInfo().data?.site.timezone;
}
