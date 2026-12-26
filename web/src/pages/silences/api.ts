import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../lib/api';

/** One condition: the label equals (or, `is_equal` false, does not equal) the value. The console never makes a regex one; Alertmanager may hold some. */
export interface Matcher {
  name: string;
  value: string;
  is_equal: boolean;
  is_regex: boolean;
}

export interface Silence {
  id: string;
  status: 'active' | 'pending' | 'expired';
  matchers: Matcher[];
  starts_at: string;
  ends_at: string;
  updated_at: string;
  created_by: string;
  comment: string;
}

export interface SilenceList {
  /** False when no Alertmanager is set: silences then cannot be made at all. */
  configured: boolean;
  silences: Silence[];
}

export interface PreviewAlert {
  fingerprint: string;
  labels: Record<string, string>;
  starts_at: string;
  state: 'active' | 'suppressed' | 'unprocessed';
  silenced_by: string[];
}

export interface SilencePreview {
  alerts: PreviewAlert[];
  total: number;
}

export interface NewSilence {
  matchers: Matcher[];
  starts_at?: string;
  ends_at: string;
  comment: string;
}

export function useSilences(enabled = true) {
  return useQuery({
    queryKey: ['silences'],
    queryFn: () => api<SilenceList>('/silences'),
    enabled,
    refetchInterval: 30_000,
    retry: false,
  });
}

/** The label names and values on the alerts Alertmanager holds, to pick conditions from. */
export function useSilenceLabels(enabled: boolean) {
  return useQuery({
    queryKey: ['silences', 'labels'],
    queryFn: () => api<{ labels: Record<string, string[]> }>('/silences/labels'),
    enabled,
    staleTime: 30_000,
    retry: false,
  });
}

/** The current alerts the conditions hit; nothing is asked while there are none. */
export function useSilencePreview(matchers: Matcher[], enabled: boolean) {
  return useQuery({
    queryKey: ['silences', 'preview', matchers],
    queryFn: () => api<SilencePreview>('/silences/preview', { method: 'POST', body: { matchers } }),
    enabled: enabled && matchers.length > 0,
    retry: false,
  });
}

export interface PreviewConfirmation {
  matchers: Matcher[];
  errorUpdateCount: number;
}

export function silencePreviewState(
  matchers: Matcher[],
  settled: Matcher[],
  result: Pick<ReturnType<typeof useSilencePreview>, 'status' | 'fetchStatus' | 'data' | 'isPlaceholderData' | 'errorUpdateCount'>,
  confirmation: PreviewConfirmation | null,
) {
  // The debounced value is the same array once it catches up with the current form.
  if (matchers !== settled || result.fetchStatus !== 'idle' || result.isPlaceholderData || result.status === 'pending') {
    return { status: 'loading', canSubmit: false } as const;
  }
  if (result.status === 'error') {
    return {
      status: 'error',
      canSubmit: confirmation?.matchers === matchers && confirmation.errorUpdateCount === result.errorUpdateCount,
    } as const;
  }
  return { status: 'success', data: result.data, canSubmit: true } as const;
}

export function useCreateSilence() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (body: NewSilence) => api<{ id: string }>('/silences', { method: 'POST', body }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['silences'] });
      void client.invalidateQueries({ queryKey: ['incidents'] });
    },
  });
}

export function useExpireSilence() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: string) => api<void>(`/silences/${encodeURIComponent(id)}`, { method: 'DELETE' }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['silences'] });
      void client.invalidateQueries({ queryKey: ['incidents'] });
    },
  });
}

/** Whether a silence still holds anything back: running now, or set to start later. */
export const isLive = (silence: Silence) => silence.status !== 'expired';
