import { queryOptions, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError, apiError, sessionFetch, sessionForWrite, sessionGenerationHeader } from '../../../lib/api';
import { fromWire, toQuery } from './rawpath';

/**
 * The network layer of the terminal workspace: the window, its files, its transfers and the address
 * of a shell's socket. Everything the workspace sends or receives goes through this file.
 */

/** One approved terminal request: a span of time in which its requester may open shells and move files. */
export interface TerminalWindow {
  id: number;
  device_id: number;
  device_name: string;
  username: string;
  user_display_name: string;
  approved_by: string;
  reason: string;
  login_user: string;
  shell: string;
  privileged: boolean;
  /** The approver granted root: every shell of the window runs as root. */
  root: boolean;
  upload: boolean;
  download: boolean;
  /** Whether the shells of this window are recorded (the approver's choice). */
  recorded: boolean;
  /** The device's current limits; 0 = unknown. */
  max_file_bytes: number;
  max_window_bytes: number;
  transferred_bytes: number;
  /** How many transfers the approver allows in this window; null = no limit. */
  max_transfers: number | null;
  /** Transfers done plus running, counted against `max_transfers`. */
  transfers_used: number;
  starts_at: string;
  expires_at: string;
  ended_at: string | null;
  end_reason: string;
  ended_by: string;
  status: 'active' | 'ended';
  session_count: number;
  active_sessions: number;
  transfer_count: number;
  can_use: boolean;
  can_end: boolean;
}

export interface WindowSession {
  id: number;
  window_id: number;
  status: 'opening' | 'active' | 'ended';
  started_at: string;
  ended_at: string | null;
  end_reason: string;
  end_detail: string;
}

export interface Transfer {
  id: number;
  window_id: number;
  direction: 'upload' | 'download';
  path: string;
  bytes: number;
  sha256: string;
  result: string;
  overwrite: boolean;
  started_at: string;
  ended_at: string | null;
}

export interface WindowDetail extends TerminalWindow {
  sessions: WindowSession[];
  transfers: Transfer[];
}

export interface FileEntry {
  /** The name as a console path string (rawpath.ts): bytes that are not UTF-8 are kept as they are. */
  name: string;
  /** Base64 of the name when it is not UTF-8; folded into `name` on arrival. */
  name_raw?: string;
  kind: 'file' | 'dir' | 'link' | 'other';
  /** What a link points at; '' when it is broken. */
  link_kind?: 'file' | 'dir' | 'other' | '';
  size: number;
  mode: string;
  /** Unix seconds. */
  mtime: number;
}

interface FileListing {
  /** The absolute directory listed (the home directory resolved when none was asked for), as a console path string. */
  path: string;
  path_raw?: string;
  entries: FileEntry[];
  truncated: boolean;
}

/** The longest a window may hold at once: the Edge refuses a seventh shell. */
export const maxShells = 6;

const base = (id: number) => `/terminal/windows/${id}`;

export const windowKey = (id: number) => ['terminal', 'window', id] as const;

/** How the workspace reads a window: refreshed now and then so its counters and its end show up. */
export const windowQuery = (id: number) => queryOptions({
  queryKey: windowKey(id),
  queryFn: () => api<WindowDetail>(base(id)),
  retry: (count, error) => !(error instanceof ApiError && error.status > 0 && error.status < 500) && count < 2,
  refetchInterval: query => (query.state.data?.status === 'active' ? 15_000 : false),
});

/** The window with its sessions and transfers. */
export function useWindow(id: number) {
  return useQuery(windowQuery(id));
}

/** Ends the window with the id it is called with: a workspace may hold windows of several hosts. */
export function useEndWindow() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<TerminalWindow>(`${base(id)}/end`, { method: 'POST', body: {} }),
    onSettled: (_data, _error, id) => client.invalidateQueries({ queryKey: windowKey(id) }),
  });
}

/** The windows this person may open shells in right now: what a workspace can add a host from. */
export function useUsableWindows(enabled: boolean) {
  return useQuery({
    queryKey: ['terminal', 'windows', 'usable'],
    queryFn: () => api<{ items: TerminalWindow[] }>('/terminal/windows?status=active&page=1&page_size=100'),
    select: data => data.items.filter(item => item.can_use && item.status === 'active'),
    enabled,
    staleTime: 0,
  });
}

/** A directory on the device; `path` '' is the login user's home. */
export function useFiles(id: number, path: string, enabled: boolean) {
  return useQuery({
    queryKey: ['terminal', 'files', id, path],
    queryFn: async () => {
      const listing = await api<FileListing>(`${base(id)}/files?path=${toQuery(path)}`);
      return { ...listing, path: fromWire(listing.path, listing.path_raw), entries: listing.entries.map(entry => ({ ...entry, name: fromWire(entry.name, entry.name_raw) })) };
    },
    enabled,
    retry: false,
    staleTime: 5_000,
  });
}

/**
 * The address of a new shell in the window: same origin as the console, so the session cookie
 * authenticates it. With `resume` it asks for a running shell back after its connection was lost:
 * the session, and how many bytes of its output already arrived.
 */
export function connectUrl(id: number, cols: number, rows: number, resume?: { session: number; received: number }): string {
  const scheme = location.protocol === 'https:' ? 'wss' : 'ws';
  const back = resume ? `&resume=${resume.session}&received=${resume.received}` : '';
  return `${scheme}://${location.host}/api/v1${base(id)}/connect?cols=${cols}&rows=${rows}${back}`;
}

/** The server's text frames on the socket; output and keystrokes are binary frames. */
type ServerFrame =
  | {
    type: 'ready';
    session_id: number;
    window?: TerminalWindow;
    idle_timeout_seconds: number;
    /** How long the server keeps the shell after the connection is lost; 0 or absent: it does not. */
    resume_seconds?: number;
    /** A shell that was running, taken over again; the output that was missed follows. */
    resumed?: boolean;
    /** Where in the shell's output what follows starts. */
    offset?: number;
    /** More was missed than the server kept. */
    gap?: boolean;
  }
  | { type: 'end'; reason: string; detail?: string };

export function parseFrame(text: string): ServerFrame | null {
  try {
    const frame = JSON.parse(text) as { type?: unknown };
    return frame.type === 'ready' || frame.type === 'end' ? (frame as ServerFrame) : null;
  } catch {
    return null;
  }
}

export interface Progress {
  loaded: number;
  total: number;
}

/** A transfer that did not finish: the server's code when it sent one, `network` or `aborted` otherwise. */
export class TransferError extends Error {
  constructor(readonly code: string, readonly api?: ApiError) {
    super(code);
  }
}

/** The short reason of a transfer code: "terminal.transfer_exists" → "exists". */
export function reasonOf(error: ApiError): string {
  const code = error.code ?? '';
  return code.startsWith('terminal.transfer_') ? code.slice('terminal.transfer_'.length) : code.startsWith('terminal.') ? code.slice('terminal.'.length) : code || 'failed';
}

/**
 * Sends a file to `path` (the full remote path of the new file). The body is the File itself, so the
 * browser sends its Content-Length and streams it from disk. Resolves to the recorded transfer.
 */
export async function uploadFile(id: number, path: string, file: File, overwrite: boolean, onProgress: (progress: Progress) => void, signal: AbortSignal): Promise<Transfer> {
  const generation = await sessionForWrite();
  if (signal.aborted) throw new TransferError('cancelled');
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open('POST', `/api/v1${base(id)}/upload?path=${toQuery(path)}${overwrite ? '&overwrite=true' : ''}`);
    xhr.withCredentials = true;
    xhr.setRequestHeader('Content-Type', 'application/octet-stream');
    if (generation) xhr.setRequestHeader(sessionGenerationHeader, generation);
    xhr.upload.onprogress = event => onProgress({ loaded: event.loaded, total: event.lengthComputable ? event.total : file.size });
    xhr.onload = () => {
      let payload: unknown = null;
      try { payload = JSON.parse(xhr.responseText); } catch { /* not JSON */ }
      if (xhr.status >= 200 && xhr.status < 300) resolve(payload as Transfer);
      else {
        const error = apiError(xhr.status, payload);
        reject(new TransferError(reasonOf(error), error));
      }
    };
    xhr.onerror = () => reject(new TransferError('network'));
    xhr.onabort = () => reject(new TransferError('cancelled'));
    signal.addEventListener('abort', () => xhr.abort(), { once: true });
    xhr.send(file);
  });
}

/**
 * Reads a remote file into memory with progress (the device's per-file limit keeps it small: 100 MiB by
 * default). A connection cut before Content-Length bytes arrived is a failure, never a short file.
 */
export async function downloadFile(id: number, path: string, onProgress: (progress: Progress) => void, signal: AbortSignal): Promise<{ blob: Blob; transferId: number | null }> {
  let response: Response;
  try {
    response = await sessionFetch(`/api/v1${base(id)}/download?path=${toQuery(path)}`, { credentials: 'same-origin', signal });
  } catch {
    throw new TransferError(signal.aborted ? 'cancelled' : 'network');
  }
  if (!response.ok) {
    const error = apiError(response.status, await response.json().catch(() => null));
    throw new TransferError(reasonOf(error), error);
  }
  const total = Number(response.headers.get('Content-Length')) || 0;
  const transferId = Number(response.headers.get('X-Picus-Transfer-Id')) || null;
  const reader = response.body?.getReader();
  if (!reader) throw new TransferError('network');
  const chunks: Uint8Array<ArrayBuffer>[] = [];
  let loaded = 0;
  try {
    for (;;) {
      const { done, value } = await reader.read();
      if (done) break;
      chunks.push(value);
      loaded += value.byteLength;
      onProgress({ loaded, total });
    }
  } catch {
    throw new TransferError(signal.aborted ? 'cancelled' : 'broken');
  }
  if (total > 0 && loaded !== total) throw new TransferError('broken');
  return { blob: new Blob(chunks, { type: 'application/octet-stream' }), transferId };
}

/** Hands a downloaded file to the browser to save. */
export function saveBlob(blob: Blob, name: string) {
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = name;
  link.rel = 'noopener';
  document.body.append(link);
  link.click();
  link.remove();
  window.setTimeout(() => URL.revokeObjectURL(url), 30_000);
}

/** Path helpers for the device's (POSIX) paths. */
export function joinPath(dir: string, name: string): string {
  return dir.endsWith('/') ? `${dir}${name}` : `${dir}/${name}`;
}

export function parentPath(path: string): string {
  if (path === '/' || !path) return '/';
  const trimmed = path.replace(/\/+$/, '');
  const index = trimmed.lastIndexOf('/');
  return index <= 0 ? '/' : trimmed.slice(0, index);
}
