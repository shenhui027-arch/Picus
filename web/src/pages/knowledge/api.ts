import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError } from '../../lib/api';

export type DocType = 'sop' | 'runbook' | 'case' | 'manual';
export type DocFormat = 'markdown' | 'text' | 'docx' | 'pdf';

export const docTypes: DocType[] = ['sop', 'runbook', 'case', 'manual'];

export const docTypeLabel: Record<DocType, string> = { sop: 'SOP', runbook: 'Runbook', case: '历史案例', manual: '产品手册' };

export interface KnowledgeDocument {
  id: number;
  title: string;
  type: DocType;
  format: DocFormat;
  source: string;
  owner: string;
  path: string;
  size_bytes: number;
  chunks: number;
  updated_at: string;
  imported_at: string;
  imported_by: string;
  needs_review: boolean;
}

export interface DocumentSection {
  ordinal: number;
  heading: string;
  /** Index of the heading among all headings of the Markdown body (0-based), or -1. */
  section: number;
  content: string;
}

export interface DocumentDetail extends KnowledgeDocument {
  body: string;
  sections: DocumentSection[];
}

/** Half-open [start, end) ranges counted in Unicode code points. */
export type Highlights = [number, number][];

export interface SearchHit {
  document: KnowledgeDocument;
  chunk: { id: number; ordinal: number; heading: string; section: number };
  snippet: string;
  highlights: Highlights;
  title_highlights: Highlights;
  heading_highlights: Highlights;
  more_hits: number;
  score: number;
}

export interface SearchResponse {
  items: SearchHit[];
  total: number;
  facets: Record<DocType, number>;
  match: 'all' | 'any';
  /** Keywords beyond the limit that took no part in the search. */
  ignored_keywords: number;
  terms: string[];
  took_ms: number;
  semantic: { available: boolean; used: boolean; note: string };
}

export interface KnowledgeStats {
  documents: number;
  by_type: Record<DocType, number>;
  added_this_week: number;
  chunks: number;
  needs_review: number;
  last_imported_at: string | null;
  semantic: { available: boolean };
}

export interface ImportItem {
  file: string;
  ok: boolean;
  replaced?: boolean;
  document?: KnowledgeDocument;
  error?: string;
}

export interface ImportResponse {
  items: ImportItem[];
  imported: number;
  failed: number;
}

export const searchPageSize = 10;
export const listPageSize = 20;

function query(params: Record<string, string | number | boolean | undefined>): string {
  const search = new URLSearchParams();
  for (const [key, value] of Object.entries(params)) {
    if (value !== undefined && value !== '' && value !== false) search.set(key, String(value));
  }
  const text = search.toString();
  return text ? `?${text}` : '';
}

export function useKnowledgeStats() {
  return useQuery({ queryKey: ['knowledge', 'stats'], queryFn: () => api<KnowledgeStats>('/knowledge/stats') });
}

export function useDocumentList(params: { type: DocType | ''; q: string; page: number }) {
  return useQuery({
    queryKey: ['knowledge', 'documents', params],
    queryFn: () => api<{ items: KnowledgeDocument[]; total: number }>(`/knowledge/documents${query({ ...params, page_size: listPageSize })}`),
    placeholderData: keepPreviousData,
  });
}

export function useDocument(id: number | null) {
  return useQuery({
    queryKey: ['knowledge', 'document', id],
    queryFn: () => api<DocumentDetail>(`/knowledge/documents/${id}`),
    enabled: id !== null,
  });
}

/** Keyword search, one page of documents at a time. Stays idle while `q` is empty. */
export function useSearch(params: { q: string; type: DocType | ''; semantic: boolean }) {
  return useInfiniteQuery({
    queryKey: ['knowledge', 'search', params],
    queryFn: ({ pageParam }) => api<SearchResponse>(`/knowledge/search${query({ ...params, page: pageParam, page_size: searchPageSize })}`),
    initialPageParam: 1,
    getNextPageParam: (last, all) => (last.items.length > 0 && all.reduce((count, page) => count + page.items.length, 0) < last.total ? all.length + 1 : undefined),
    enabled: params.q.trim() !== '',
    placeholderData: keepPreviousData,
  });
}

export function useDeleteDocument() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<void>(`/knowledge/documents/${id}`, { method: 'DELETE' }),
    onSuccess: () => client.invalidateQueries({ queryKey: ['knowledge'] }),
  });
}

/** Uploads files as multipart form data; errors follow the same rules as `api()`. */
async function uploadDocuments(input: { files: File[]; type: DocType | ''; owner: string }): Promise<ImportResponse> {
  const form = new FormData();
  for (const file of input.files) {
    form.append('files', file);
    form.append('paths', file.webkitRelativePath || file.name);
  }
  if (input.type) form.append('type', input.type);
  if (input.owner.trim()) form.append('owner', input.owner.trim());
  let response: Response;
  try {
    response = await fetch('/api/v1/knowledge/documents', { method: 'POST', body: form, credentials: 'same-origin' });
  } catch {
    throw new ApiError(0, '连不上服务器，请检查网络后重试');
  }
  const payload: unknown = await response.json().catch(() => null);
  if (!response.ok) {
    const message = payload && typeof payload === 'object' && 'error' in payload ? String(payload.error) : `请求失败（${response.status}）`;
    throw new ApiError(response.status, message);
  }
  return payload as ImportResponse;
}

/** Imports files, then refreshes everything the knowledge pages show. */
export function useImportDocuments() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: uploadDocuments,
    onSuccess: () => client.invalidateQueries({ queryKey: ['knowledge'] }),
  });
}

export function fileUrl(id: number): string {
  return `/api/v1/knowledge/documents/${id}/file`;
}
