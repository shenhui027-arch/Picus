import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError, apiError } from '../../lib/api';
import type { ActionRequest } from '../actions/api';

export type SessionFilter = 'all' | 'active' | 'ended';

/** One remote shell session: who asked, who approved, where, and how it ended. */
export interface TerminalSession {
  id: number;
  request_id: number;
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
  status: 'active' | 'ended';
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
}

export interface SessionList {
  items: TerminalSession[];
  total: number;
}

export const pageSize = 20;

/** What a person can choose for how long a terminal approval lasts. */
export const durations = [15, 30, 60, 120] as const;

/** One page of sessions; quick polling while one is running so its end shows up, slower otherwise. */
export function useSessions(filter: SessionFilter, page: number) {
  return useQuery({
    queryKey: ['terminal', 'sessions', filter, page],
    queryFn: () => api<SessionList>(`/terminal/sessions?page=${page}&page_size=${pageSize}${filter === 'all' ? '' : `&status=${filter}`}`),
    placeholderData: keepPreviousData,
    refetchInterval: query => (query.state.data?.items.some(item => item.status === 'active') ? 5000 : 15_000),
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

export function useRequestTerminal() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: { device_id: number; reason: string; minutes: number }) => api<ActionRequest>('/terminal/requests', { method: 'POST', body: input }),
    onSuccess: () => void client.invalidateQueries({ queryKey: ['actions', 'approvals'] }),
  });
}

/** The address of the connect socket: same origin as the console, so the session cookie authenticates it. */
export function connectUrl(requestId: number, cols: number, rows: number): string {
  const scheme = location.protocol === 'https:' ? 'wss' : 'ws';
  return `${scheme}://${location.host}/api/v1/terminal/requests/${requestId}/connect?cols=${cols}&rows=${rows}`;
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

export interface Recording {
  header: RecordingHeader;
  events: RecordingEvent[];
}

function fromBase64(text: string): Uint8Array {
  const binary = atob(text);
  const bytes = new Uint8Array(binary.length);
  for (let index = 0; index < binary.length; index++) bytes[index] = binary.charCodeAt(index);
  return bytes;
}

/** Reads a recording: the first line is the header, every other line is one event. A line that does not parse is skipped. */
export function parseRecording(text: string): Recording {
  const lines = text.split('\n');
  const header = JSON.parse(lines[0]) as RecordingHeader;
  const events: RecordingEvent[] = [];
  for (let index = 1; index < lines.length; index++) {
    if (!lines[index]) continue;
    try {
      const [at, kind, payload] = JSON.parse(lines[index]) as [number, string, string];
      if (kind === 'o') events.push({ at, kind, data: fromBase64(payload) });
      else if (kind === 'r') {
        const [cols, rows] = payload.split('x').map(Number);
        if (cols > 0 && rows > 0) events.push({ at, kind, cols, rows });
      }
    } catch {
      // A damaged line costs that moment of the replay, not the whole of it.
    }
  }
  return { header, events };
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
