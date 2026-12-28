import { queryOptions, useMutation, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query';
import { api, ApiError, installSessionGuard, onPasswordChangeRequired, onSessionExpired } from './api';
import { assistantDock } from './assistantDock';

export interface User {
  id: number;
  username: string;
  display_name: string;
  role: 'admin' | 'operator' | 'viewer';
  /** Opaque write precondition returned by login and me. It cannot authenticate a request. */
  session_generation?: string;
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
const sessionStateKey = ['session-state'];
const changeNotice = 'picus.sessionChanged';
const tabOwner = 'picus.tabOwner';

const skipKey = ['password-prompt-skipped'];
const skipStorage = 'picus.skipPasswordPrompt';

function readSkipStorage(): boolean {
  try { return sessionStorage.getItem(skipStorage) === '1'; } catch { return false; }
}

function clearTabStorage() {
  try {
    sessionStorage.removeItem(skipStorage);
    sessionStorage.removeItem(tabOwner);
  } catch { /* storage off */ }
}

/** Clears cached data and tab state belonging to the previous session while keeping auth/public queries alive. */
function resetSessionState(client: QueryClient) {
  clearTabStorage();
  client.setQueryData(skipKey, false);
  assistantDock.reset();
  client.getMutationCache().clear();
  client.removeQueries({
    predicate: query => ![meKey[0], skipKey[0], sessionStateKey[0], 'system-public'].includes(String(query.queryKey[0])),
  });
}

function endSession(client: QueryClient, state: 'ended' | 'changed') {
  if (client.getQueryData(sessionStateKey) === 'changed') return;
  client.setQueryData(sessionStateKey, state);
  client.setQueryData(meKey, null);
  resetSessionState(client);
}

/** A changed document stays locked until an explicit reload, including outstanding callbacks. */
export function useSessionChanged() {
  return useQuery<'ended' | 'changed' | null>({ queryKey: sessionStateKey, queryFn: () => null, enabled: false, gcTime: Infinity }).data === 'changed';
}

/** A hard reload can miss the other tab's logout. Do not restore its open assistant conversation. */
function rememberTabOwner(client: QueryClient, user: User) {
  const owner = `${user.id}:${user.role}`;
  try {
    const previous = sessionStorage.getItem(tabOwner);
    if (previous && previous !== owner) resetSessionState(client);
    sessionStorage.setItem(tabOwner, owner);
  } catch { /* storage off */ }
}

function announceSessionChange() {
  // Only a wake-up signal. Neither identity nor a credential is stored or trusted here.
  try { localStorage.setItem(changeNotice, String(Math.random())); } catch { /* focus and server checks still apply */ }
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

const meQuery = queryOptions({
  queryKey: meKey,
  queryFn: async ({ client, signal }) => {
    try {
      const user = await api<User>('/auth/me', { signal });
      signal.throwIfAborted();
      const previous = client.getQueryData<User | null>(meKey);
      if (previous === null || (previous && (previous.id !== user.id || previous.role !== user.role || previous.session_generation !== user.session_generation))) {
        endSession(client, 'changed');
        return null;
      }
      if (previous === undefined) rememberTabOwner(client, user);
      return user;
    } catch (error) {
      if (error instanceof ApiError && error.status === 401) {
        if (client.getQueryData(meKey)) endSession(client, 'ended');
        else if (client.getQueryData(meKey) === undefined) {
          clearTabStorage();
          assistantDock.reset();
        }
        return null;
      }
      throw error;
    }
  },
  staleTime: 60_000,
  retry: false,
});

/** The signed-in user, or null when there is no session. */
export function useMe() {
  return useQuery(meQuery);
}

/** Recheck after a tab switch even while me is fresh. Writes share a pending check and fail closed
 * if it fails. Active tabs do not make a second round trip for every POST. */
export function followSessionChanges(client: QueryClient) {
  let dirty = false;
  let checking: Promise<void> | undefined;
  const locked = () => client.getQueryData(sessionStateKey) === 'changed';
  const verify = () => {
    if (!dirty || locked()) return;
    if (!checking) {
      const request = client.fetchQuery({ ...meQuery, staleTime: 0, networkMode: 'always' }).then(() => {
        if (checking === request) dirty = false;
      }).finally(() => { if (checking === request) checking = undefined; });
      checking = request;
    }
    return checking;
  };
  const stop = installSessionGuard({
    current: () => client.getQueryData(sessionStateKey) ? undefined : client.getQueryData<User | null>(meKey)?.session_generation,
    verify,
    changed: () => endSession(client, 'changed'),
  });
  const invalidate = () => {
    dirty = true;
    // A response from before the tab was hidden or the cookie changed cannot verify the next write.
    if (client.getQueryData(meKey) !== undefined) void client.cancelQueries({ queryKey: meKey });
    checking = undefined;
  };
  const focus = () => {
    dirty = true;
    void verify()?.catch(() => { /* keep dirty; the next write must try again */ });
  };
  const visibility = () => document.visibilityState === 'visible' ? focus() : invalidate();
  const pageshow = (event: PageTransitionEvent) => { if (event.persisted) focus(); };
  const storage = (event: StorageEvent) => {
    if (event.key !== changeNotice || locked()) return;
    invalidate();
    focus();
  };
  window.addEventListener('storage', storage);
  window.addEventListener('blur', invalidate);
  window.addEventListener('focus', focus);
  window.addEventListener('pageshow', pageshow);
  document.addEventListener('visibilitychange', visibility);
  return () => {
    stop();
    window.removeEventListener('storage', storage);
    window.removeEventListener('blur', invalidate);
    window.removeEventListener('focus', focus);
    window.removeEventListener('pageshow', pageshow);
    document.removeEventListener('visibilitychange', visibility);
  };
}

export function useLogin() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (credentials: { username: string; password: string }) => api<User>('/auth/login', { method: 'POST', body: credentials }),
    onSuccess: user => {
      void client.cancelQueries({ queryKey: meKey });
      announceSessionChange();
      // A prior console may still have async continuations. Never give that document a new owner.
      if (client.getQueryData(sessionStateKey) || client.getQueryData(meKey)) {
        if (client.getQueryData(meKey)) endSession(client, 'changed');
        window.location.replace('/');
        return;
      }
      resetSessionState(client);
      rememberTabOwner(client, user);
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
      void client.cancelQueries({ queryKey: meKey });
      endSession(client, 'ended');
      announceSessionChange();
    },
  });
}

/** Changing the password ends the account's sessions elsewhere; this one stays signed in. */
export function useChangePassword() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (passwords: { current_password: string; new_password: string }) => api<void>('/auth/password', { method: 'POST', body: passwords }),
    onSuccess: () => {
      void client.cancelQueries({ queryKey: meKey });
      client.setQueryData<User | null>(meKey, user => (user ? { ...user, initial_password: false, must_change_password: false } : user));
      announceSessionChange();
    },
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
    endSession(client, 'ended');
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
