import { useQuery } from '@tanstack/react-query';
import { api } from '../../lib/api';
import type { Conversation } from './types';

export const conversationsKey = ['assistant', 'conversations'] as const;

interface ConversationList {
  items: Conversation[];
  total: number;
}

/** The signed-in user's conversations, most recently updated first. */
export function useConversations(limit: number, enabled = true) {
  return useQuery({ queryKey: [...conversationsKey, limit], queryFn: () => api<ConversationList>(`/assistant/conversations?limit=${limit}`), enabled, retry: 1 });
}
