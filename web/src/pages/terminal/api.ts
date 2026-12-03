import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError, apiError } from '../../lib/api';
import type { ActionRequest } from '../actions/api';

export type WindowFilter = 'all' | 'active' | 'ended';

/** One remote shell session: who asked, who approved, where, and how it ended. */
export interface TerminalSession {
  id: number;
  request_id: number;
  /** The window (approval) the session ran in; the same number as `request_id`. */
  window_id: number;
  /** False when the approver chose not to record: nothing to replay. */
  recorded: boolean;
  device_id: number;
  device_name: string;
  username: string;
  user_display_name: string;
  approved_by: string;
  reason: string;
  login_user: string;
  shell: string;
  cols: number;
  rows: number;
  max_seconds: number;
  /** `opening`: its place is taken and the Edge is starting the shell. */
  status: 'opening' | 'active' | 'ended';
  started_at: string;
  ended_at: string | null;
  /** The code the console translates; `detail` carries the exit code or the Edge's refusal code. */
  end_reason: string;
  end_detail: string;
  ended_by: string;
  recording_bytes: number;
  recording_purged_at: string | null;
  can_replay: boolean;
  can_terminate: boolean;
  change_id?: number | null;
}

/** One file moved through a window. Only the facts about it: never its content. */
export interface TerminalTransfer {
  id: number;
  window_id: number;
  direction: 'upload' | 'download';
  path: string;
  bytes: number;
  sha256: string;
  /** `done`, `cancelled`, `corrupt`, or the refusal / failure code. */
  result: string;
  overwrite: boolean;
  started_at: string;
  ended_at: string | null;
}

/** One approval: a span of time in which the requester may open terminals and move files. */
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
  /** The device's current limits; 0 = unknown. */
  max_file_bytes: number;
  max_window_bytes: number;
  transferred_bytes: number;
  /** The approver's cap on file transfers in the window; null = unlimited. */
  max_transfers: number | null;
  /** Transfers done plus running, counted against `max_transfers`. */
  transfers_used: number;
  /** The approver's choice: false means no session of the window is recorded. */
  recorded: boolean;
  starts_at: string;
  expires_at: string;
  ended_at: string | null;
  /** Why it ended before its time: `user_revoked`, `terminated`, `ended_by_user`, `device_removed`, `scope_changed`. */
  end_reason: string;
  ended_by: string;
  status: 'active' | 'ended';
  session_count: number;
  active_sessions: number;
  transfer_count: number;
  can_use: boolean;
  can_end: boolean;
}

interface TerminalWindowDetail extends TerminalWindow {
  sessions: TerminalSession[];
  transfers: TerminalTransfer[];
}

interface WindowList {
  items: TerminalWindow[];
  total: number;
}

export const pageSize = 20;

/** What a person can choose for how long a terminal approval lasts. */
export const durations = [30, 60, 120, 240, 480] as const;
/** What an approver can cut a window down to; only those shorter than what was asked are offered, beside "as asked". */
export const approveDurations = [15, 60, 240] as const;
export const defaultMinutes = 60;

/** The window's end as a moment: the time it was cut short, or its scheduled end. */
export const windowEnd = (window: Pick<TerminalWindow, 'ended_at' | 'expires_at'>): string => window.ended_at ?? window.expires_at;

/** One page of windows; quick polling while one is active so its end shows up, slower otherwise. */
export function useWindows(filter: WindowFilter, page: number) {
  return useQuery({
    queryKey: ['terminal', 'windows', filter, page],
    queryFn: () => api<WindowList>(`/terminal/windows?page=${page}&page_size=${pageSize}${filter === 'all' ? '' : `&status=${filter}`}`),
    placeholderData: keepPreviousData,
    // A refusal (no right to see terminals) stays one; asking again changes nothing.
    retry: (count, error) => !(error instanceof ApiError && error.status >= 400 && error.status < 500) && count < 3,
    refetchInterval: query => (query.state.data?.items.some(item => item.status === 'active') ? 5000 : 15_000),
  });
}

/** One window with its terminals and transfers; follows the window while it is active. */
export function useWindow(id: number, enabled = true) {
  return useQuery({
    queryKey: ['terminal', 'window', id],
    queryFn: () => api<TerminalWindowDetail>(`/terminal/windows/${id}`),
    enabled: enabled && id > 0,
    retry: false,
    refetchInterval: query => (query.state.data?.status === 'active' ? 5000 : false),
  });
}

export function useEndWindow() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<TerminalWindow>(`/terminal/windows/${id}/end`, { method: 'POST', body: {} }),
    onSettled: () => {
      void client.invalidateQueries({ queryKey: ['terminal'] });
      void client.invalidateQueries({ queryKey: ['actions'] });
    },
  });
}

export function useSession(id: number) {
  return useQuery({ queryKey: ['terminal', 'session', id], queryFn: () => api<TerminalSession>(`/terminal/sessions/${id}`), retry: false });
}

export function useTerminate() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<TerminalSession>(`/terminal/sessions/${id}/terminate`, { method: 'POST', body: {} }),
    onSettled: () => client.invalidateQueries({ queryKey: ['terminal'] }),
  });
}

export interface TerminalRequestInput {
  device_id: number;
  reason: string;
  minutes: number;
  upload: boolean;
  download: boolean;
  root: boolean;
  /** A change to record the terminal into: a new one to create, or the id of an open one. */
  change?: NewChange | number;
}

/** Files a terminal request. A new change is created first so the request can be linked to it; if the
 * request then fails, the open change stays and the next request can join it. */
export async function requestTerminal({ change, ...input }: TerminalRequestInput): Promise<ActionRequest> {
  const changeId = typeof change === 'object' ? (await api<{ id: number }>('/changes', { method: 'POST', body: change })).id : change;
  return api<ActionRequest>('/terminal/requests', { method: 'POST', body: changeId ? { ...input, change_id: changeId } : input });
}

export function useRequestTerminal() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: requestTerminal,
    onSuccess: (_, input) => {
      void client.invalidateQueries({ queryKey: ['actions', 'approvals'] });
      if (input.change !== undefined) void client.invalidateQueries({ queryKey: ['changes'] });
    },
  });
}

/** What POST /changes takes. */
export interface NewChange {
  title: string;
  component: string;
  from_version: string;
  to_version: string;
}

export interface RecordingHeader {
  version: number;
  cols: number;
  rows: number;
  started_at: string;
  duration_ms: number;
}

/** An event of a recording: output bytes at an offset, or the terminal changing size. */
export type RecordingEvent = { at: number; kind: 'o'; data: Uint8Array } | { at: number; kind: 'r'; cols: number; rows: number };

/** A stretch of a session in which its keys were typed for all the panes of a tab at once; `to` is null when it lasted to the end. */
export interface BroadcastSpan { from: number; to: number | null }

export interface Recording {
  header: RecordingHeader;
  events: RecordingEvent[];
  broadcasts: BroadcastSpan[];
}

/** The stretches between the "on" and "off" marks of a recording; a mark that repeats the state changes nothing. */
export function broadcastSpans(marks: { at: number; on: boolean }[]): BroadcastSpan[] {
  const spans: BroadcastSpan[] = [];
  let open: BroadcastSpan | null = null;
  for (const mark of marks) {
    if (mark.on && !open) {
      open = { from: mark.at, to: null };
      spans.push(open);
    } else if (!mark.on && open) {
      open.to = mark.at;
      open = null;
    }
  }
  return spans;
}

export function isBroadcasting(spans: BroadcastSpan[], at: number): boolean {
  return spans.some(span => at >= span.from && (span.to === null || at < span.to));
}

function fromBase64(text: string): Uint8Array {
  const binary = atob(text);
  const bytes = new Uint8Array(binary.length);
  for (let index = 0; index < binary.length; index++) bytes[index] = binary.charCodeAt(index);
  return bytes;
}

/** Reads a recording: the first line is the header, every other line is one event. A line that does not parse is skipped. */
function parseRecording(text: string): Recording {
  const lines = text.split('\n');
  let header: RecordingHeader | null = null;
  try {
    header = JSON.parse(lines[0]) as RecordingHeader;
  } catch {
    // Checked below.
  }
  // Without its header (cut off, or damaged) a recording cannot be laid out at all.
  if (!(header && header.cols > 0 && header.rows > 0)) throw new ApiError(0, '', 'terminal.recording_damaged');
  // The server ends a whole replay with a completion line; one without it was cut short and must not be kept.
  const last = lines.filter(Boolean).at(-1);
  if (last !== '{"type":"complete"}') throw new ApiError(0, '', 'terminal.recording_incomplete');
  const events: RecordingEvent[] = [];
  const marks: { at: number; on: boolean }[] = [];
  for (let index = 1; index < lines.length; index++) {
    if (!lines[index]) continue;
    try {
      const [at, kind, payload] = JSON.parse(lines[index]) as [number, string, string];
      if (kind === 'o') events.push({ at, kind, data: fromBase64(payload) });
      else if (kind === 'r') {
        const [cols, rows] = payload.split('x').map(Number);
        if (cols > 0 && rows > 0) events.push({ at, kind, cols, rows });
      } else if (kind === 'b') marks.push({ at, on: payload === 'on' });
    } catch {
      // A damaged line costs that moment of the replay, not the whole of it.
    }
  }
  return { header, events, broadcasts: broadcastSpans(marks) };
}

/** Downloads and parses a session's recording. Opening it is audited server-side, so it is fetched once and kept. */
export function useRecording(id: number) {
  return useQuery({
    queryKey: ['terminal', 'recording', id],
    queryFn: async () => {
      let response: Response;
      try {
        response = await fetch(`/api/v1/terminal/sessions/${id}/recording`, { credentials: 'same-origin' });
      } catch {
        throw new ApiError(0, '', 'network.unreachable');
      }
      if (!response.ok) throw apiError(response.status, await response.json().catch(() => null));
      return parseRecording(await response.text());
    },
    retry: false,
    staleTime: Infinity,
    gcTime: 5 * 60_000,
    refetchOnWindowFocus: false,
  });
}

export interface ChangeEvent {
  id: number;
  window_id: number;
  session_id: number;
  device_id: number;
  device_name: string;
  seq: number;
  kind: 'command' | 'gap' | string;
  started_at: string;
  ended_at?: string | null;
  cwd?: string;
  command?: string;
  exit_code?: number | null;
  gap?: string;
}

export interface ChangeDetail {
  id: number;
  title: string;
  component: string;
  from_version: string;
  to_version: string;
  status: string;
  events: ChangeEvent[];
}

/** Resolves any linked change_id from the window's underlying approval request when not already provided. */
export function useSessionChangeId(windowId: number, explicitChangeId = 0): number {
  const query = useQuery({
    queryKey: ['actions', 'approval', windowId],
    queryFn: () => api<ActionRequest>(`/approvals/${windowId}`),
    enabled: explicitChangeId <= 0 && windowId > 0,
    retry: false,
    staleTime: Infinity,
    refetchOnWindowFocus: false,
  });
  if (explicitChangeId > 0) return explicitChangeId;
  const parsed = Number(query.data?.params?.change_id ?? 0);
  return Number.isInteger(parsed) && parsed > 0 ? parsed : 0;
}

export function useChangeDetail(changeId: number) {
  return useQuery({
    queryKey: ['changes', 'detail', changeId],
    queryFn: () => api<ChangeDetail>(`/changes/${changeId}`),
    enabled: changeId > 0,
    retry: false,
    staleTime: 60_000,
    refetchOnWindowFocus: false,
  });
}
