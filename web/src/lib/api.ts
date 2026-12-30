import i18n from '../i18n';

/**
 * A failed API call. `message` is ready to show to the user and is read fresh each time, so an
 * error already on screen follows a change of language. `code` is the server's stable error code,
 * when it sent one; the text the server sent is the fallback for a code nobody has translated.
 */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    private readonly fallback: string,
    readonly code?: string,
    /** The values the server's sentence was built from (its `params`). */
    readonly details?: Record<string, unknown>,
  ) {
    super(fallback);
    // Error puts `message` on the instance; it has to go for the getter below to be seen.
    delete (this as { message?: string }).message;
  }

  override get message(): string {
    return errorText(this.code, { ...this.details, status: this.status }, this.fallback);
  }
}

/** An error in the user's language, from its code and values; `fallback` (the server's own sentence) when the code has no translation. For errors that arrive inside a response rather than as one. */
export function errorText(code: string | undefined, details: Record<string, unknown> | null | undefined, fallback: string): string {
  return translate(code, withCause(details ?? {})) ?? fallback;
}

/** An error that wraps another one (`cause_code`, `cause_params`) has that one, in the reader's language, as its `detail`; the server's words stay when it has no translation. */
function withCause(details: Record<string, unknown>): Record<string, unknown> {
  if (typeof details.cause_code !== 'string') return details;
  const params = details.cause_params && typeof details.cause_params === 'object' ? (details.cause_params as Record<string, unknown>) : {};
  const cause = translate(details.cause_code, withCause(params));
  return cause === undefined ? details : { ...details, detail: cause };
}

/**
 * The translation of an error code, if there is one. Codes the shell itself raises live in the
 * `errors` namespace; a module's code "devices.not_found" is "errors.not_found" in that module's
 * own namespace, which is loaded whenever one of its pages is on screen.
 */
function translate(code: string | undefined, details: Record<string, unknown>): string | undefined {
  if (!code) return undefined;
  if (i18n.exists(code, { ns: 'errors' })) return i18n.t(code, { ...details, ns: 'errors' });
  const dot = code.indexOf('.');
  const [ns, key] = [code.slice(0, dot), `errors.${code.slice(dot + 1)}`];
  return dot > 0 && i18n.exists(key, { ns }) ? i18n.t(key, { ...details, ns }) : undefined;
}

export const sessionGenerationHeader = 'X-Picus-Session-Generation';

// Installed once by the console. The guard reads the identity that owns this document,
// never the identity returned by a different tab or by a later cookie.
interface SessionGuard {
  current(): string | undefined;
  verify(): Promise<void> | undefined;
  changed(): void;
}

let sessionGuard: SessionGuard | undefined;

export function installSessionGuard(guard: SessionGuard) {
  sessionGuard = guard;
  return () => { if (sessionGuard === guard) sessionGuard = undefined; };
}

/** Router history outlives a React tree, including when Back restores an older draft. */
export interface SessionDraft<T> { generation?: string; value: T }

export function sessionDraft<T>(value: T): SessionDraft<T> {
  return { generation: sessionGuard?.current(), value };
}

export function readSessionDraft<T>(draft: SessionDraft<T> | undefined): T | undefined {
  return draft?.generation && draft.generation === sessionGuard?.current() ? draft.value : undefined;
}

/** Capture the draft owner before waiting for a focus check. Never replay under a new identity. */
export async function sessionForWrite(): Promise<string | undefined> {
  const guard = sessionGuard;
  if (!guard) return;
  const expected = guard.current();
  if (!expected) throw new ApiError(409, '', 'auth.session_changed');
  const check = guard.verify();
  if (check) await check;
  if (expected !== guard.current() || guard !== sessionGuard) throw new ApiError(409, '', 'auth.session_changed');
  return expected;
}

/** Also used by multipart uploads, binary endpoints and SSE. Never set a FormData content type here. */
export async function sessionFetch(url: string, init: RequestInit): Promise<Response> {
  try {
    if (sessionGuard && url !== '/api/v1/auth/login' && url !== '/api/v1/auth/me' && url !== '/api/v1/system/public') {
      const expected = !init.method || init.method === 'GET' ? sessionGuard.current() : await sessionForWrite();
      if (!expected) throw new ApiError(409, '', 'auth.session_changed');
      const headers = new Headers(init.headers);
      headers.set(sessionGenerationHeader, expected);
      init = { ...init, headers };
    }
    init.signal?.throwIfAborted();
    return await fetch(url, init);
  } catch (error) {
    if (error instanceof ApiError || init.signal?.aborted || (error as { name?: unknown } | null)?.name === 'AbortError') throw error;
    throw new ApiError(0, '', 'network.unreachable');
  }
}

/** Calls the JSON API under /api/v1 with the session cookie and returns the decoded body. */
export async function api<T>(path: string, init?: { method?: string; body?: unknown; signal?: AbortSignal }): Promise<T> {
  return (await apiWithStatus<T>(path, init)).data;
}

/** Like api, for callers that distinguish successful response statuses. */
export async function apiWithStatus<T>(path: string, init?: { method?: string; body?: unknown; signal?: AbortSignal }): Promise<{ data: T; status: number }> {
  let response: Response;
  let text: string;
  try {
    response = await sessionFetch(`/api/v1${path}`, {
      method: init?.method ?? 'GET',
      credentials: 'same-origin',
      headers: init?.body === undefined ? undefined : { 'Content-Type': 'application/json' },
      body: init?.body === undefined ? undefined : JSON.stringify(init.body),
      signal: init?.signal,
    });
    if (response.status === 204) return { data: undefined as T, status: response.status };
    text = await response.text();
  } catch (error) {
    if (error instanceof ApiError || (error as { name?: unknown } | null)?.name === 'AbortError') throw error;
    throw new ApiError(0, '', 'network.unreachable');
  }
  init?.signal?.throwIfAborted();
  if (!response.ok) {
    let payload: unknown = null;
    try { payload = text ? JSON.parse(text) : null; } catch { payload = null; }
    throw apiError(response.status, payload);
  }
  try {
    return { data: text ? JSON.parse(text) as T : undefined as T, status: response.status };
  } catch {
    throw new ApiError(response.status, '', 'request.failed');
  }
}

/** The error for a failed response body; for callers that make their own request (uploads, streams). */
export function apiError(status: number, payload: unknown): ApiError {
  const body = (payload && typeof payload === 'object' ? payload : {}) as Record<string, unknown>;
  if (typeof body.error !== 'string') return new ApiError(status, '', 'request.failed');
  // `params` holds the values the server's sentence was built from (a store's name, its own wording, a number).
  const params = body.params && typeof body.params === 'object' ? (body.params as Record<string, unknown>) : undefined;
  const error = new ApiError(status, body.error, typeof body.code === 'string' ? body.code : undefined, params);
  if (error.code === 'auth.session_changed') sessionGuard?.changed();
  if (isPasswordChangeRequired(error)) passwordChangeListeners.forEach(listener => listener());
  if (isSessionExpired(error)) sessionExpiredListeners.forEach(listener => listener());
  return error;
}

const passwordChangeListeners = new Set<() => void>();
const sessionExpiredListeners = new Set<() => void>();

/** Whether the server refused the call because the account must change its password first. */
export function isPasswordChangeRequired(error: unknown): boolean {
  return error instanceof ApiError && error.code === 'auth.password_change_required';
}

/** Whether the server refused the call because there is no active session anymore. */
function isSessionExpired(error: unknown): boolean {
  return error instanceof ApiError && error.status === 401 && (error.code === 'auth.session_expired' || error.code === 'auth.required');
}

/**
 * Calls `listener` whenever a response says the account must change its password first. Every
 * request made through `api`, `download` or `apiError` is seen, whoever made it. Returns the unsubscribe.
 */
export function onPasswordChangeRequired(listener: () => void): () => void {
  passwordChangeListeners.add(listener);
  return () => passwordChangeListeners.delete(listener);
}

/** Calls `listener` whenever a response says the session is missing or expired. Returns the unsubscribe. */
export function onSessionExpired(listener: () => void): () => void {
  sessionExpiredListeners.add(listener);
  return () => sessionExpiredListeners.delete(listener);
}

/** Downloads a file the API serves with the session cookie (a plain link would not carry the login of an API route that wants one) and hands it to the browser as `filename`. */
export async function download(path: string, filename: string): Promise<void> {
  let blob: Blob;
  try {
    const response = await sessionFetch(`/api/v1${path}`, { credentials: 'same-origin' });
    if (!response.ok) throw apiError(response.status, await response.json().catch(() => null));
    blob = await response.blob();
  } catch (cause) {
    if (cause instanceof ApiError) throw cause;
    throw new ApiError(0, '', 'network.unreachable');
  }
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  link.click();
  setTimeout(() => URL.revokeObjectURL(url), 60_000);
}
