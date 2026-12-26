import { keepPreviousData, useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ApiError, api } from '../../lib/api';
import type {
  CustomTemplate,
  CustomTemplateLayoutSpec,
  GalleryResult,
  PageDetail,
  PageSubscription,
  PageTab,
  PageTemplate,
  PageVisibility,
  PersonalTemplate,
  RevisePageBlocksInput,
  SlotSource,
  TemplateCategory,
  TemplateScope,
  TemplateTheme,
  VersionDiff,
  VersionExport,
} from './types';

export interface GalleryQueryParams {
  tab?: PageTab;
  q?: string;
  source?: string;
  sourceId?: number;
  mine?: boolean;
  from?: string;
  to?: string;
  page?: number;
}

export function usePagesGallery(params: GalleryQueryParams, enabled = true) {
  const qs = new URLSearchParams();
  if (params.tab && params.tab !== 'all') qs.set('tab', params.tab);
  if (params.q && params.q.trim()) qs.set('q', params.q.trim().slice(0, 100));
  if (params.source) qs.set('source', params.source);
  if (params.sourceId) qs.set('source_id', String(params.sourceId));
  if (params.mine) qs.set('mine', 'true');
  if (params.from) qs.set('from', params.from);
  if (params.to) qs.set('to', params.to);
  if (params.page && params.page > 1) qs.set('page', String(params.page));
  const suffix = qs.toString();

  return useQuery({
    queryKey: ['pages', 'gallery', params],
    queryFn: () => api<GalleryResult>(`/pages${suffix ? `?${suffix}` : ''}`),
    enabled,
    placeholderData: keepPreviousData,
    retry: false,
  });
}

export function usePageDetail(id: number | null, version?: number | null, enabled = true) {
  return useQuery({
    queryKey: ['pages', 'detail', id, version ?? 'current'],
    queryFn: () =>
      api<PageDetail>(version ? `/pages/${id}/versions/${version}` : `/pages/${id}`),
    enabled: enabled && id !== null && id > 0,
    staleTime: version ? 5 * 60_000 : undefined,
    retry: false,
  });
}

/**
 * Fetches the page snapshot associated with an investigation report or inspection run.
 * Gracefully resolves to undefined when no snapshot has been projected yet.
 */
export function usePageBySource(
  source: 'report' | 'inspection_run',
  sourceId: number | null,
  enabled = true,
) {
  const lookup = useQuery({
    queryKey: ['pages', 'by-source', source, sourceId],
    queryFn: () => api<GalleryResult>(`/pages?source=${source}&source_id=${sourceId}`),
    enabled: enabled && sourceId !== null && sourceId > 0,
    staleTime: 30_000,
    retry: false,
  });
  const summary = lookup.data?.items[0] ?? null;
  const detail = usePageDetail(summary?.id ?? null, null, enabled && summary !== null);
  return {
    summary,
    detail: detail.data ?? null,
    isPending: lookup.isPending || (summary !== null && detail.isPending),
    isError: lookup.isError || detail.isError,
    refetch: () => {
      void lookup.refetch();
      if (summary) void detail.refetch();
    },
  };
}

export function usePageTemplates(enabled = true, entrypoint?: 'assistant') {
  const qs = entrypoint ? `?entrypoint=${encodeURIComponent(entrypoint)}` : '';
  return useQuery({
    queryKey: ['pages', 'templates', entrypoint ?? 'all'],
    queryFn: () => api<{ items: PageTemplate[] }>(`/pages/templates${qs}`),
    enabled,
    staleTime: 5 * 60_000,
    retry: false,
  });
}

export function usePersonalTemplates(enabled = true, entrypoint?: 'assistant') {
  const qs = entrypoint ? `?entrypoint=${encodeURIComponent(entrypoint)}` : '';
  return useQuery({
    queryKey: ['pages', 'personal-templates', entrypoint ?? 'all'],
    queryFn: () => api<{ items: PersonalTemplate[] }>(`/pages/personal-templates${qs}`),
    enabled,
    staleTime: 60_000,
    retry: false,
  });
}

export function useSavePersonalTemplate(pageId: number) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: { name: string; version?: number }) =>
      api<PersonalTemplate>(`/pages/${pageId}/templates`, {
        method: 'POST',
        body: input,
      }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['pages', 'personal-templates'] });
      void client.invalidateQueries({ queryKey: ['pages', 'custom-templates'] });
    },
  });
}

export interface CustomTemplatesQueryParams {
  entrypoint?: 'assistant';
  scope?: TemplateScope;
  category?: TemplateCategory;
}

export interface CreateCustomTemplateInput {
  name: string;
  description?: string;
  category?: TemplateCategory;
  scope?: TemplateScope;
  theme?: TemplateTheme;
  base_template_key?: string;
  layout_spec?: CustomTemplateLayoutSpec;
  bindings?: Record<string, SlotSource>;
}

export interface UpdateCustomTemplateInput {
  id: number;
  /** Use the original timestamp verbatim. Date would drop the server's microseconds. */
  expected_updated_at: string;
  name?: string;
  description?: string;
  category?: TemplateCategory;
  scope?: TemplateScope;
  theme?: TemplateTheme;
  layout_spec?: CustomTemplateLayoutSpec;
  bindings?: Record<string, SlotSource>;
}

export interface ForkTemplateInput {
  id: string | number;
  name?: string;
  description?: string;
  theme?: TemplateTheme;
}

export function useCustomTemplates(params?: CustomTemplatesQueryParams, enabled = true) {
  const qs = new URLSearchParams();
  if (params?.entrypoint) qs.set('entrypoint', params.entrypoint);
  if (params?.scope) qs.set('scope', params.scope);
  if (params?.category) qs.set('category', params.category);
  const suffix = qs.toString();

  return useQuery({
    queryKey: ['pages', 'custom-templates', params ?? {}],
    queryFn: () =>
      api<{ items: CustomTemplate[]; total: number }>(`/pages/templates/custom${suffix ? `?${suffix}` : ''}`),
    enabled,
    staleTime: 60_000,
    retry: false,
  });
}

export function useCreateCustomTemplate() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: CreateCustomTemplateInput) =>
      api<CustomTemplate>('/pages/templates/custom', {
        method: 'POST',
        body: input,
      }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['pages', 'custom-templates'] });
      void client.invalidateQueries({ queryKey: ['pages', 'personal-templates'] });
    },
  });
}

export function useUpdateCustomTemplate() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ id, ...body }: UpdateCustomTemplateInput) =>
      api<CustomTemplate>(`/pages/templates/custom/${id}`, {
        method: 'PUT',
        body,
      }),
    onError: error => {
      if (error instanceof ApiError && error.code === 'pages.template_conflict') {
        void client.invalidateQueries({ queryKey: ['pages', 'custom-templates'] });
      }
    },
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['pages', 'custom-templates'] });
      void client.invalidateQueries({ queryKey: ['pages', 'personal-templates'] });
    },
  });
}

export function useDeleteCustomTemplate() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) =>
      api<void>(`/pages/templates/custom/${id}`, {
        method: 'DELETE',
      }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['pages', 'custom-templates'] });
      void client.invalidateQueries({ queryKey: ['pages', 'personal-templates'] });
    },
  });
}

export function useForkTemplate() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ id, ...body }: ForkTemplateInput) =>
      api<CustomTemplate>(`/pages/templates/custom/${encodeURIComponent(String(id))}/fork`, {
        method: 'POST',
        body,
      }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['pages', 'custom-templates'] });
      void client.invalidateQueries({ queryKey: ['pages', 'personal-templates'] });
    },
  });
}

export function useRevisePageBlocks(pageId: number) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (input: RevisePageBlocksInput) =>
      api<{ version: number }>(`/pages/${pageId}/revisions`, {
        method: 'POST',
        body: input,
      }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['pages', 'detail', pageId] });
      void client.invalidateQueries({ queryKey: ['pages', 'gallery'] });
      void client.invalidateQueries({ queryKey: ['pages', 'export', pageId] });
    },
  });
}

export function usePreviewPageRevision(pageId: number) {
  return useMutation({
    mutationFn: (input: RevisePageBlocksInput) =>
      api<VersionDiff>(`/pages/${pageId}/revisions/preview`, {
        method: 'POST',
        body: input,
      }),
  });
}

export function useUpdateVisibility(id: number) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (visibility: PageVisibility) =>
      api<{ id: number; visibility: PageVisibility; path: string }>(`/pages/${id}/visibility`, {
        method: 'PATCH',
        body: { visibility },
      }),
    onSuccess: result => {
      client.setQueriesData<PageDetail>({ queryKey: ['pages', 'detail', id] }, page =>
        page && { ...page, ...result });
      client.setQueriesData<GalleryResult>({ queryKey: ['pages', 'gallery'] }, gallery =>
        gallery && { ...gallery, items: gallery.items.map(item => item.id === id ? { ...item, ...result } : item) });
      void client.invalidateQueries({ queryKey: ['pages', 'gallery'] });
      void client.invalidateQueries({ queryKey: ['nav', 'counts'] });
    },
  });
}

export function useDeletePage() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<void>(`/pages/${id}`, { method: 'DELETE' }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['pages'] });
      void client.invalidateQueries({ queryKey: ['nav', 'counts'] });
    },
  });
}

export function useRestorePage() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<void>(`/pages/${id}/restore`, { method: 'POST', body: {} }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['pages'] });
      void client.invalidateQueries({ queryKey: ['nav', 'counts'] });
    },
  });
}

export interface DeletedPageMemo {
  id: number;
  title: string;
  deletedAt: string;
}

const deletedStorageKey = 'picus.reports.deleted';
const sevenDaysMs = 7 * 24 * 60 * 60 * 1000;

export function loadDeletedPages(): DeletedPageMemo[] {
  try {
    const raw = sessionStorage.getItem(deletedStorageKey);
    if (!raw) return [];
    const parsed = JSON.parse(raw) as DeletedPageMemo[];
    if (!Array.isArray(parsed)) return [];
    const cutoff = Date.now() - sevenDaysMs;
    return parsed.filter(item => item && typeof item.id === 'number' && Date.parse(item.deletedAt) > cutoff);
  } catch {
    return [];
  }
}

export function rememberDeletedPage(item: DeletedPageMemo): DeletedPageMemo[] {
  const next = [item, ...loadDeletedPages().filter(entry => entry.id !== item.id)].slice(0, 12);
  try {
    sessionStorage.setItem(deletedStorageKey, JSON.stringify(next));
  } catch {
    // Ignore storage errors in restricted environments.
  }
  return next;
}

export function forgetDeletedPage(id: number): DeletedPageMemo[] {
  const next = loadDeletedPages().filter(entry => entry.id !== id);
  try {
    sessionStorage.setItem(deletedStorageKey, JSON.stringify(next));
  } catch {
    // Ignore storage errors.
  }
  return next;
}

/** Extracts a localized user-facing message from an API or network error. */
export function describeError(error: unknown, fallback: string): string {
  // A bare 404 carries the server's English "not found"; the caller's sentence says more.
  if (error instanceof ApiError && error.status === 404 && !error.code) return fallback;
  if (!(error instanceof Error)) return fallback;
  const message = error.message?.trim();
  return message && !/^not found$/i.test(message) ? message : fallback;
}

export function usePageDiff(
  id: number | null,
  from: number | null,
  to: number | null,
  previousIssue = false,
) {
  return useQuery({
    queryKey: previousIssue ? ['pages', 'diff', id, 'previous'] : ['pages', 'diff', id, from, to],
    queryFn: () => api<VersionDiff>(`/pages/${id}/diff?${previousIssue ? 'previous=1' : `from=${from}&to=${to}`}`),
    enabled:
      id !== null &&
      id > 0 &&
      (previousIssue || (from !== null && from > 0 && to !== null && to > 0 && from !== to)),
    staleTime: 5 * 60_000,
    retry: false,
  });
}

export function usePageSubscription(id: number | null, enabled = true) {
  return useQuery({
    queryKey: ['pages', 'subscription', id],
    queryFn: () => api<PageSubscription>(`/pages/${id}/subscription`),
    enabled: enabled && id !== null && id > 0,
    retry: false,
  });
}

export function useSubscribePage(id: number) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () =>
      api<PageSubscription>(`/pages/${id}/subscription`, {
        method: 'PUT',
      }),
    onSuccess: data => {
      void client.invalidateQueries({ queryKey: ['pages', 'subscription'], refetchType: 'none' });
      client.setQueryData(['pages', 'subscription', id], data);
    },
  });
}

export function useUnsubscribePage(id: number) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: () =>
      api<void>(`/pages/${id}/subscription`, {
        method: 'DELETE',
      }),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['pages', 'subscription'] });
    },
  });
}

export function fetchVersionExport(id: number, version: number): Promise<VersionExport> {
  return api<VersionExport>(`/pages/${id}/versions/${version}/export`);
}

export function useVersionExport(id: number | null, version: number | null, enabled = true) {
  return useQuery({
    queryKey: ['pages', 'export', id, version],
    queryFn: () => fetchVersionExport(id!, version!),
    enabled: enabled && id !== null && id > 0 && version !== null && version > 0,
    retry: false,
  });
}

export interface FillChartsResult {
  published: boolean;
  reason?: 'no_new_charts' | 'requery_failed';
  failed_queries?: number;
}

/** Admin: re-queries an investigation report's missing metric charts and publishes them on the current version. */
export function useFillReportCharts() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (reportId: number) =>
      api<FillChartsResult>(`/investigations/${reportId}/republish`, { method: 'POST', body: {} }),
    onSuccess: result => {
      if (!result.published) return;
      void client.invalidateQueries({ queryKey: ['pages'] });
      void client.invalidateQueries({ queryKey: ['nav', 'counts'] });
    },
  });
}
