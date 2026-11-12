import i18n from '../i18n';

/**
 * A failed API call: the HTTP status and a message ready to show to the user.
 * `code` is the server's stable error code, when it sent one.
 */
export class ApiError extends Error {
  constructor(
    readonly status: number,
    message: string,
    readonly code?: string,
  ) {
    super(message);
  }
}

/** Calls the JSON API under /api/v1 with the session cookie and returns the decoded body. */
export async function api<T>(path: string, init?: { method?: string; body?: unknown }): Promise<T> {
  let response: Response;
  try {
    response = await fetch(`/api/v1${path}`, {
      method: init?.method ?? 'GET',
      credentials: 'same-origin',
      headers: init?.body === undefined ? undefined : { 'Content-Type': 'application/json' },
      body: init?.body === undefined ? undefined : JSON.stringify(init.body),
    });
  } catch {
    throw unreachable();
  }
  if (response.status === 204) return undefined as T;
  const payload: unknown = await response.json().catch(() => null);
  if (!response.ok) throw failure(response.status, payload);
  return payload as T;
}

/** The error for a request that never got an answer. */
export function unreachable(): ApiError {
  return new ApiError(0, i18n.t('network.unreachable', { ns: 'errors' }), 'network.unreachable');
}

/** Prefers the translation of the server's error code; falls back to its own text, which has no code in older modules. */
export function failure(status: number, payload: unknown): ApiError {
  const body = (payload && typeof payload === 'object' ? payload : {}) as Record<string, unknown>;
  const code = typeof body.code === 'string' ? body.code : undefined;
  if (code && i18n.exists(code, { ns: 'errors' })) return new ApiError(status, i18n.t(code, { ...body, status, ns: 'errors' }), code);
  if ('error' in body) return new ApiError(status, String(body.error), code);
  return new ApiError(status, i18n.t('request.failed', { status, ns: 'errors' }), 'request.failed');
}
