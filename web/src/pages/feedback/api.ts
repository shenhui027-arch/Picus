import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../lib/api';
import type { Feedback } from './state';

export interface Give {
  useful: boolean;
  correction: string;
}

const conversationKey = (conversationId: number) => ['feedback', 'conversation', conversationId];
const reportKey = (reportId: number) => ['feedback', 'report', reportId];

/** The signed-in user's feedback on the replies of one of their conversations. */
export function useConversationFeedback(conversationId: number | undefined) {
  return useQuery({
    queryKey: conversationKey(conversationId ?? 0),
    queryFn: () => api<{ items: Feedback[] }>(`/feedback/conversations/${conversationId}`),
    enabled: conversationId !== undefined,
    retry: false,
    staleTime: 60_000,
  });
}

/** Gives or takes back feedback on reply `messageId` of conversation `conversationId`. */
export function useReplyFeedback(conversationId: number, messageId: number) {
  const client = useQueryClient();
  const key = conversationKey(conversationId);
  const put = (next: Feedback | null) =>
    client.setQueryData<{ items: Feedback[] }>(key, old => {
      const items = (old?.items ?? []).filter(item => item.message_id !== messageId);
      return { items: next ? [...items, next] : items };
    });
  return useMutation({
    mutationFn: (give: Give | null) =>
      give
        ? api<Feedback>(`/feedback/messages/${messageId}`, { method: 'PUT', body: give })
        : api<undefined>(`/feedback/messages/${messageId}`, { method: 'DELETE' }).then(() => null),
    onSuccess: next => put(next ?? null),
    // The list is read again behind the change: a first read still on its way (or one that failed) would leave it wrong.
    onSettled: () => { void client.invalidateQueries({ queryKey: key }); },
  });
}

/** The signed-in user's feedback on a report, and how to give or take it back. */
export function useReportFeedback(reportId: number) {
  const client = useQueryClient();
  const key = reportKey(reportId);
  const query = useQuery({
    queryKey: key,
    queryFn: () => api<{ feedback: Feedback | null }>(`/feedback/reports/${reportId}`),
    retry: false,
    staleTime: 60_000,
  });
  const mutation = useMutation({
    mutationFn: (give: Give | null) =>
      give
        ? api<Feedback>(`/feedback/reports/${reportId}`, { method: 'PUT', body: give })
        : api<undefined>(`/feedback/reports/${reportId}`, { method: 'DELETE' }).then(() => null),
    onSuccess: next => client.setQueryData(key, { feedback: next ?? null }),
  });
  return { query, mutation };
}
