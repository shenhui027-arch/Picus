import { keepPreviousData, useInfiniteQuery, useMutation, useQuery, useQueryClient, type QueryClient } from '@tanstack/react-query';
import { useEffect, useRef } from 'react';
import { api, ApiError, apiError } from '../../lib/api';
import type { InputLimitSource } from '../llm/api';

export type DocType = 'sop' | 'runbook' | 'case' | 'manual' | 'code';
export type DocFormat = 'markdown' | 'text' | 'docx' | 'pdf';

export const docTypes: DocType[] = ['sop', 'runbook', 'case', 'manual', 'code'];
/** The types a file can be imported as; `code` only comes from repository sources. */
export const importTypes = docTypes.filter(type => type !== 'code');

export interface KnowledgeExportInput {
  types: DocType[];
  path_prefix: string;
  repos: string[];
  vectors: boolean;
  passphrase: string;
}

export interface KnowledgeImportPlan {
  documents: { new: number; update: number; same: number; conflict: number; conflict_paths: string[] };
  mirror: { count: number; paths: string[] };
  repos: { name: string; decision: 'new' | 'update' | 'skip'; files: number; vector_enabled: boolean }[];
  vectors: { decision: 'adopt' | 'discard' | 'none'; reason: string; min_cosine: number; adoptable_ratio: number };
}

export interface KnowledgeImportJob {
  id: number;
  state: 'checked' | 'running' | 'done' | 'failed' | 'cancelled' | 'interrupted';
  pack_id: string;
  origin: string;
  plan: KnowledgeImportPlan;
  progress: { done: number; total: number; current_path: string };
  result?: { new: number; updated: number; skipped: number; conflicts: number; failed: number; failures: { path: string; error: string }[]; deleted: number; repos: number; vectors_inserted: number; vectors_decision: 'adopt' | 'discard' | 'none' };
  error: string;
  mirror: boolean;
  created_by: string;
  created_at: string;
  started_at: string | null;
  finished_at: string | null;
}

async function packFetch(path: string, init: RequestInit): Promise<Response> {
  let response: Response;
  try {
    response = await fetch(`/api/v1/knowledge/${path}`, { ...init, credentials: 'same-origin' });
  } catch {
    throw new ApiError(0, '', 'network.unreachable');
  }
  if (!response.ok) throw apiError(response.status, await response.json().catch(() => null));
  return response;
}

export async function exportKnowledgePack(input: KnowledgeExportInput): Promise<void> {
  const response = await packFetch('export', { method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(input) });
  const url = URL.createObjectURL(await response.blob());
  const link = document.createElement('a');
  link.href = url;
  link.download = response.headers.get('Content-Disposition')?.match(/filename="([^"]+)"/)?.[1] ?? `picus-knowledge-${new Date().toISOString().slice(0, 10)}.tar.gz`;
  document.body.appendChild(link);
  link.click();
  link.remove();
  setTimeout(() => URL.revokeObjectURL(url), 0);
}

export async function uploadKnowledgePack(file: File, passphrase: string): Promise<KnowledgeImportJob> {
  // Fetch headers are byte strings; UTF-8 bytes preserve a Chinese passphrase for Go's header reader.
  const header = Array.from(new TextEncoder().encode(passphrase), byte => String.fromCharCode(byte)).join('');
  const response = await packFetch('import', { method: 'POST', headers: { 'Content-Type': 'application/gzip', ...(header ? { 'X-Picus-Passphrase': header } : {}) }, body: file });
  return response.json() as Promise<KnowledgeImportJob>;
}

export const getKnowledgeImport = (id: number) => api<KnowledgeImportJob>(`/knowledge/import/${id}`);
export const getLatestKnowledgeImport = () => api<KnowledgeImportJob | null>('/knowledge/import');
export const startKnowledgeImport = (id: number, mirror: boolean) => api<KnowledgeImportJob>(`/knowledge/import/${id}/start`, { method: 'POST', body: { mirror } });
export const cancelKnowledgeImport = (id: number) => api<KnowledgeImportJob>(`/knowledge/import/${id}/cancel`, { method: 'POST' });
export const updateOfflineRepo = (id: number, name: string, vectorEnabled?: boolean) =>
  api<Repo>(`/knowledge/repos/${id}`, { method: 'PUT', body: { name, vector_enabled: vectorEnabled } });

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
  /** Changes with every new content; a citation carries the one it quoted. */
  version: string;
  needs_review: boolean;
  /** The incident a case was written from (its postmortem); null for every other document. */
  incident_id: number | null;
  /** The investigation report an investigation case was saved from; absent for other documents. */
  report_id?: number;
  /** The code repository a `code` document was indexed from; null for every other document. */
  repo_id: number | null;
  /** The file's path inside the repository. */
  repo_path: string;
  /** The full commit SHA the file was indexed at. */
  repo_commit: string;
  /** '' when not set. */
  service: string;
  environment: string;
  /** The day the content was last checked against reality, YYYY-MM-DD. */
  verified_at: string | null;
  /** Last checked over 180 days ago; false when never checked. */
  needs_verification: boolean;
}

export interface DocumentSection {
  ordinal: number;
  heading: string;
  /** Index of the heading among all headings of the Markdown body (0-based), or -1. */
  section: number;
  content: string;
  /** The lines of a repository file this section covers, from 1, both ends included; null elsewhere. */
  start_line: number | null;
  end_line: number | null;
}

/** Enough of a document to name it and link to it. */
export type DocumentRef = Pick<KnowledgeDocument, 'id' | 'title' | 'path'>;

/** A link written in a document, in the order it appears. */
export interface OutgoingLink {
  label: string;
  /** As written; for an external link, its address. */
  target: string;
  anchor: string;
  external: boolean;
  /** The document it points to; null when external or not found. */
  document: DocumentRef | null;
}

/** A document that links to this one, with the first such link in it. */
export interface Backlink {
  document: DocumentRef;
  /** The section of the source document the link is in, as DocumentSection.section; -1 before the first heading. */
  section: number;
  heading: string;
  label: string;
}

export interface DocumentDetail extends KnowledgeDocument {
  body: string;
  sections: DocumentSection[];
  links: OutgoingLink[];
  backlinks: Backlink[];
}

/** A link inside the knowledge base that points to no document. */
export interface UnresolvedLink {
  document: DocumentRef;
  label: string;
  target: string;
  target_path: string;
}

/** Half-open [start, end) ranges counted in Unicode code points. */
export type Highlights = [number, number][];

export interface SearchHit {
  document: KnowledgeDocument;
  chunk: { id: number; ordinal: number; heading: string; heading_path?: string; section: number; start_line: number | null; end_line: number | null };
  snippet: string;
  section_body?: {
    content: string;
    hit_start: number;
    hit_end: number;
    chunks: number;
    truncated: boolean;
    first_ordinal: number;
    last_ordinal: number;
  };
  highlights: Highlights;
  title_highlights: Highlights;
  heading_highlights: Highlights;
  more_hits: number;
  score: number;
  /** Which routes found it; a hit only the vector route found has no highlights. */
  via: SearchRoute[];
}

export type SearchRoute = 'keyword' | 'vector';
export type IndexState = 'off' | 'unavailable' | 'building' | 'partial' | 'ready';
export type RerankReason = 'not_configured' | 'timeout' | 'failed' | 'not_confirmed' | 'key_lost';

/** How the vector route took part in one search. */
export interface SearchSemantic {
  state: IndexState;
  used: boolean;
  /** Share of passages that have a vector, 0 to 1; null when not known. */
  coverage: number | null;
  pending: number;
  model: string;
  reason: string;
  /** The vector service's output no longer matches the index (reason 'fingerprint_mismatch'): results may be unreliable. */
  unreliable?: boolean;
  reranked: boolean;
  rerank_reason: RerankReason | '';
}

export interface SearchResponse {
  items: SearchHit[];
  total: number;
  facets: Record<DocType, number>;
  match: 'all' | 'any' | 'fuzzy';
  /** Keywords beyond the limit that took no part in the search. */
  ignored_keywords: number;
  terms: string[];
  took_ms: number;
  semantic: SearchSemantic;
  /** Only when asked for, on the first page: documents one link away from the top hits. */
  neighbors?: SearchNeighbor[];
}

/** `out`: the hit `via_document` links to it; `in`: it links to the hit. */
export interface SearchNeighbor {
  document: KnowledgeDocument;
  via_document: DocumentRef;
  direction: 'out' | 'in';
}

export interface KnowledgeStats {
  documents: number;
  by_type: Record<DocType, number>;
  added_this_week: number;
  chunks: number;
  needs_review: number;
  last_imported_at: string | null;
  unresolved_links: number;
}

export interface ImportItem {
  file: string;
  ok: boolean;
  replaced?: boolean;
  document?: KnowledgeDocument;
  error?: string;
  /** Stable reason code behind `error`, when the server has one. */
  code?: string;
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

/** The attribute filters the list and the search share; '' is no filter. */
export interface AttrFilter {
  service: string;
  environment: string;
}

export function useDocumentList(params: AttrFilter & { type: DocType | ''; repo: number | ''; q: string; page: number }) {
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
export function useSearch(params: AttrFilter & { q: string; type: DocType | ''; repo: number | ''; semantic: boolean; neighbors: boolean }) {
  // The server's default is semantic on; only turning it off is sent. Neighbors are off unless sent.
  const { semantic, neighbors, ...rest } = params;
  return useInfiniteQuery({
    queryKey: ['knowledge', 'search', params],
    queryFn: ({ pageParam }) => api<SearchResponse>(`/knowledge/search${query({ ...rest, semantic: semantic ? undefined : 'false', neighbors: neighbors ? 'true' : undefined, page: pageParam, page_size: searchPageSize })}`),
    initialPageParam: 1,
    getNextPageParam: (last, all) => (last.items.length > 0 && all.reduce((count, page) => count + page.items.length, 0) < last.total ? all.length + 1 : undefined),
    enabled: params.q.trim() !== '',
    placeholderData: keepPreviousData,
  });
}

/** Links inside the knowledge base that point to no document, one page at a time; operators and above. */
export function useUnresolvedLinks(page: number) {
  return useQuery({
    queryKey: ['knowledge', 'links', 'unresolved', page],
    queryFn: () => api<{ items: UnresolvedLink[]; total: number }>(`/knowledge/links/unresolved${query({ page, page_size: listPageSize })}`),
    placeholderData: keepPreviousData,
  });
}

export interface FacetValue {
  value: string;
  count: number;
}

/** The values each attribute holds across all documents, most used first. */
export interface DocumentFacets {
  service: FacetValue[];
  environment: FacetValue[];
  owner: FacetValue[];
}

export function useDocumentFacets() {
  return useQuery({ queryKey: ['knowledge', 'facets'], queryFn: () => api<DocumentFacets>('/knowledge/facets') });
}

/** What can be set on an imported document; only the keys sent are changed. */
export interface DocumentAttrs {
  service?: string;
  environment?: string;
  type?: DocType;
  owner?: string;
  verified_at?: string | null;
}

export function useUpdateDocumentAttrs(id: number) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (body: DocumentAttrs) => api<DocumentDetail>(`/knowledge/documents/${id}`, { method: 'PATCH', body }),
    onSuccess: doc => {
      client.setQueryData(['knowledge', 'document', id], doc);
      // Lists, results, totals and filter values show these attributes; the text and its vectors are unchanged.
      const affected = ['documents', 'search', 'facets', 'stats'];
      void client.invalidateQueries({ queryKey: ['knowledge'], predicate: query => affected.includes(String(query.queryKey[1])) });
    },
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
    throw new ApiError(0, '', 'network.unreachable');
  }
  const payload: unknown = await response.json().catch(() => null);
  if (!response.ok) throw apiError(response.status, payload);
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

/** The first characters of a commit SHA, as people quote it. */
export function shortCommit(sha: string): string {
  return sha.slice(0, 7);
}

/** The link to a document's full text; for a repository file, to the given lines. */
export function documentLink(id: number, lines?: { start: number | null; end: number | null } | null): string {
  return lines?.start != null ? `/knowledge/documents/${id}?lines=${lines.start}-${lines.end ?? lines.start}` : `/knowledge/documents/${id}`;
}

/** The link to where a search hit is, in the version it was found in: the page says when that changed. */
export function hitLink(hit: Pick<SearchHit, 'document' | 'chunk'>): string {
  const query = new URLSearchParams({ version: hit.document.version });
  const { section, ordinal, start_line: start, end_line: end } = hit.chunk;
  if (start != null) query.set('lines', `${start}-${end ?? start}`);
  else if (section >= 0) query.set('section', String(section));
  else query.set('ordinal', String(ordinal));
  return `/knowledge/documents/${hit.document.id}?${query}`;
}

export type RepoStatus = 'pending' | 'syncing' | 'ok' | 'partial' | 'failed';

export interface Repo {
  id: number;
  offline: boolean;
  name: string;
  url: string;
  branch: string;
  /** The tag of the release in use: code is indexed at it, release notes (notes_paths) at the branch. '' follows the branch. */
  version: string;
  notes_paths: string[];
  /** The version the index holds (last_commit is its commit); differs from version until a change of it has synced. */
  indexed_version: string;
  notes_commit: string;
  /** Whether the Git server can serve version history on demand: '' not checked, 'ok', 'unsupported' (detail: what it lacks), 'failed' (detail: the reason code). */
  history: { status: '' | 'ok' | 'unsupported' | 'failed' | 'unavailable'; detail: string; reason?: string; checked_at: string | null };
  has_token: boolean;
  include_paths: string[];
  exclude_paths: string[];
  extensions: string[];
  /** 0 = synced by hand only. */
  interval_minutes: number;
  /** Whether this repository's code passages are sent to the vector model. */
  vector_enabled: boolean;
  status: RepoStatus;
  last_commit: string;
  /** The commit the code graph is published at; '' before the first graph. */
  graph_commit: string;
  graph?: RepoGraph;
  /** The last sync that succeeded. */
  last_synced_at: string | null;
  last_attempt_at: string | null;
  error_code: string;
  error_detail: string;
  stats: {
    files: number;
    chunks: number;
    skipped_large: number;
    skipped_long_lines: number;
    skipped_conflict: number;
    skipped_binary: number;
    limits_hit: ('files' | 'chunks' | 'notes_files' | 'notes_chunks')[];
    /** The top-level folders ("/" for files at the top) a code limit left out, with how many files. */
    unindexed: { dir: string; files: number }[];
    /** How the indexed files were cut: at declarations, at headings, by lines; syntax_failed have a parser but did not parse and were cut by lines. */
    syntax_files: number;
    markdown_files: number;
    line_files: number;
    syntax_failed: number;
    /** The first of the syntax_failed files. */
    syntax_failed_paths: string[];
    /** Release notes read from the branch, with a version in use; notes_error is why they could not be read this time (the code index is unaffected). */
    notes_files: number;
    notes_chunks: number;
    /** Release notes files left out (too large, binary, a too long line, a path taken). */
    notes_skipped: number;
    notes_error: string;
    /** Why the graph could not be built this time (the published one, if any, stays). */
    graph_error?: string;
  };
  documents: number;
  created_by: string;
  created_at: string;
  updated_at: string;
}

export interface RepoLimits {
  file_bytes: number;
  files: number;
  chunks: number;
  notes_files: number;
  notes_chunks: number;
  transfer_bytes: number;
  timeout_seconds: number;
}

/** What a non-admin gets of a source: enough to name it, show its status and name the release its documents are at. */
export type RepoSummary = Pick<Repo, 'id' | 'name' | 'status' | 'offline' | 'indexed_version' | 'last_commit'>;

export interface RepoDefaults {
  extensions: string[];
  exclude_paths: string[];
  notes_paths: string[];
  interval_minutes: number;
}

/** Admins get full sources plus `defaults` and `limits`; everyone else gets summaries only. */
export interface ReposResponse {
  items: (Repo | RepoSummary)[];
  total: number;
  defaults?: RepoDefaults;
  limits?: RepoLimits;
}

export function isFullRepo(repo: Repo | RepoSummary): repo is Repo {
  return 'url' in repo;
}

export interface RepoInput {
  name: string;
  url: string;
  branch: string;
  version: string;
  notes_paths: string[];
  token?: string;
  clear_token?: boolean;
  include_paths: string[];
  exclude_paths: string[];
  extensions: string[];
  interval_minutes: number;
  vector_enabled: boolean;
}

/** commit is what the code would be indexed at; tags are the versions to choose from, newest first. */
export type RepoCheck = { ok: true; commit: string; branch_commit: string; tags: string[]; estimate?: { files: number; limit: number } } | { ok: false; code: string; detail: string; tags?: string[] };

/** Everything a repository sync can change: documents, search results, totals (not the source list itself). */
function invalidateIndexed(client: QueryClient) {
  return client.invalidateQueries({ queryKey: ['knowledge'], predicate: query => query.queryKey[1] !== 'repos' });
}

/**
 * The repository sources. While any of them syncs, the list is polled every 3 seconds; when a
 * sync ends, documents, search results and totals are refreshed.
 */
export function useRepos() {
  const client = useQueryClient();
  const repos = useQuery({
    queryKey: ['knowledge', 'repos'],
    queryFn: () => api<ReposResponse>('/knowledge/repos'),
    refetchInterval: query => (query.state.data?.items.some(repo => repo.status === 'syncing') ? 3000 : false),
  });
  const syncing = useRef<Set<number> | null>(null);
  useEffect(() => {
    if (!repos.data) return;
    const now = new Set(repos.data.items.filter(repo => repo.status === 'syncing').map(repo => repo.id));
    const before = syncing.current;
    syncing.current = now;
    if (before && [...before].some(id => !now.has(id))) void invalidateIndexed(client);
  }, [repos.data, client]);
  return repos;
}

export function useCheckRepo() {
  return useMutation({ mutationFn: (body: { id?: number; url: string; branch: string; version?: string; token?: string; include_paths?: string[]; exclude_paths?: string[]; extensions?: string[]; notes_paths?: string[] }) => api<RepoCheck>('/knowledge/repos/check', { method: 'POST', body }) });
}

/** Creates a source (`id` null) or updates one. */
export function useSaveRepo(id: number | null) {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (body: RepoInput) => (id === null ? api<Repo>('/knowledge/repos', { method: 'POST', body }) : api<Repo>(`/knowledge/repos/${id}`, { method: 'PUT', body })),
    onSuccess: () => client.invalidateQueries({ queryKey: ['knowledge'] }),
  });
}

/** Deletes a source together with everything indexed from it. */
export function useDeleteRepo() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<void>(`/knowledge/repos/${id}`, { method: 'DELETE' }),
    onSuccess: () => client.invalidateQueries({ queryKey: ['knowledge'] }),
  });
}

export function useSyncRepo() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<Repo>(`/knowledge/repos/${id}/sync`, { method: 'POST' }),
    onSuccess: repo => {
      client.setQueryData<ReposResponse>(['knowledge', 'repos'], data => data && { ...data, items: data.items.map(item => (item.id === repo.id ? repo : item)) });
    },
  });
}

/** Asks the source's Git server again whether it can serve version history. */
export function useCheckHistory() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: (id: number) => api<Repo>(`/knowledge/repos/${id}/history/check`, { method: 'POST' }),
    onSuccess: repo => {
      client.setQueryData<ReposResponse>(['knowledge', 'repos'], data => data && { ...data, items: data.items.map(item => (item.id === repo.id ? repo : item)) });
    },
  });
}

export type SpaceState = 'active' | 'building' | 'retired';

export interface IndexCounts {
  indexed: number;
  pending: number;
  retrying: number;
  /** The embedding service is too slow for these passages; they are retried automatically and not given up on. */
  slow: number;
  gave_up: number;
  excluded: number;
}

/** One set of vectors made with one model; a model change builds a second one beside the active one. */
export interface IndexSpace {
  id: number;
  state: SpaceState;
  model: string;
  host: string;
  dimensions: number;
  batch_host: string;
  created_at: string;
  activated_at: string | null;
  retired_at: string | null;
  rollback_until: string | null;
  /** A building space the configuration has moved away from: since when, and when the server deletes it. Null while it is still wanted. */
  abandoned_at: string | null;
  purge_at: string | null;
  counts: IndexCounts;
  coverage: number;
  tokens: number;
  requests: number;
  last_error: string;
  last_error_at: string | null;
  /** last_error as a code and its values when the platform wrote it in a known form; absent for a service's own words. */
  last_error_code?: string;
  last_error_params?: Record<string, string | number>;
  unreachable_since: string | null;
  paused_until: string | null;
  last_check: null | IndexCheck;
  /** The input limit of the model this space was made with, and how it came about; absent or empty when unknown. */
  max_input_tokens?: number;
  input_limit_source?: InputLimitSource | '';
  can_switch: boolean;
  /** Why a building space that is indexed cannot be switched to yet: still being embedded or retried, or too many chunks left out. */
  switch_block?: 'pending' | 'left_out';
  /** With switch_block "left_out": chunks left out and how many may be, as the server decides. */
  switch_left_out?: number;
  switch_allowed?: number;
  /** Whether this space is still being filled; a retired or unused one is not. */
  fillable: boolean;
  /** Set when the embedding service's vectors no longer match the ones the index was built with; search keeps using the index. */
  fingerprint_mismatch_at: string | null;
  fingerprint_min_cosine: number | null;
}

/** What one inspection did: vectors collected, wrong-sized ones removed, whether the index was rebuilt, and hash spot checks that did not match. */
export interface IndexCheck {
  at: string;
  collected: number;
  bad_dimensions: number;
  index_rebuilt: boolean;
  /** The index was unusable; its rebuild runs as a job of its own. */
  index_queued?: boolean;
  key_mismatches: number;
  /** The inspection ran out of time; the rest is checked next time. */
  incomplete?: boolean;
}

export interface IndexSource {
  source: 'imported' | 'case' | 'repo';
  repo_id?: number;
  name?: string;
  vector_enabled?: boolean;
  counts: IndexCounts;
  coverage: number;
}

export interface VectorIndex {
  state: IndexState;
  reason: string;
  extension: { available: boolean; reason?: 'extension_missing' | 'extension_create_failed' | 'extension_too_old'; version?: string; required?: string; command?: string; package_too_old?: boolean };
  spaces: IndexSpace[];
  sources: IndexSource[];
  errors: { error: string; count: number; last_at: string; documents?: { id: number; title: string }[] }[];
  /** The configured model while no index exists for it yet; `error` is its last failed first attempt. */
  pending?: { model: string; host: string; error?: string; error_code?: string; error_params?: Record<string, string | number>; last_at?: string };
  /** With reason not_confirmed: where the model's provider now points, which nobody confirmed yet. */
  unconfirmed_host?: string;
}

/** The reply to an action; an inspection also carries what it did. */
export type IndexActionResult = VectorIndex & { last_check?: IndexCheck | null };

export type IndexAction = 'retry' | 'recheck' | 'check' | 'rebuild' | 'accept' | 'switch' | 'rollback';

/** The vector index: polled every 5 seconds while a space still being filled has anything waiting to be indexed, else every minute. */
export function useVectorIndex() {
  return useQuery({
    queryKey: ['knowledge', 'index'],
    queryFn: () => api<VectorIndex>('/knowledge/index'),
    refetchInterval: query => (query.state.data?.spaces.some(space => space.fillable && (space.counts.pending > 0 || space.counts.retrying > 0)) ? 5000 : 60_000),
    placeholderData: keepPreviousData,
  });
}

export function useIndexAction() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: ({ action, space_id }: { action: IndexAction; space_id?: number }) => api<IndexActionResult>(`/knowledge/index/${action}`, { method: 'POST', body: space_id === undefined ? {} : { space_id } }),
    onSuccess: data => {
      client.setQueryData(['knowledge', 'index'], data);
      // Switching or rolling back changes what searches return.
      void client.invalidateQueries({ queryKey: ['knowledge'], predicate: query => query.queryKey[1] !== 'index' });
    },
  });
}

export type SymbolKind = 'function' | 'method' | 'class' | 'interface' | 'struct' | 'type' | 'enum' | 'const' | 'var';

export const referencesShown = 100;


/** What one build of a source's code graph read, by language too. */
export interface RepoGraphStats {
  files: number;
  parsed: number;
  reused: number;
  failed: number;
  large: number;
  binary: number;
  long_lines: number;
  no_parser: number;
  symbols: number;
  calls: number;
  imports: number;
  languages: Record<string, { files: number; parsed: number; symbols: number; calls: number; imports: number }>;
  /** More files than a graph takes: the first ones in tree order were read. */
  truncated: boolean;
}

/** A source's published code graph: the commit it describes and what it holds. */
export interface RepoGraph {
  commit: string;
  ref: string;
  published_at: string;
  stats: RepoGraphStats;
}

/** A file read at a version from the Git server; `commit` is the full commit it was read at. */
export interface CodeFile {
  commit: string;
  path: string;
  size: number;
  text: string;
  too_large?: boolean;
  binary?: boolean;
}

export interface CodeTree {
  commit: string;
  path: string;
  entries: { name: string; dir: boolean }[];
  truncated: boolean;
}

/** A declaration in the code graph. */
export interface GraphSymbol {
  path: string;
  lang: string;
  name: string;
  kind: SymbolKind;
  container?: string;
  start_line: number;
  end_line: number;
  /** Its first line, read from the Git server; absent when the server could not be read. */
  signature?: string;
}

export interface GraphReferences {
  commit: string;
  references: { path: string; lines: { line: number; symbol?: string; text?: string }[] }[];
  truncated: boolean;
  source_error?: string;
}

/** The code page's link: a file at a commit, with lines marked. */
export function codeLink(repo: number, rev: string, path: string, start?: number, end?: number): string {
  const params = new URLSearchParams();
  if (rev) params.set('rev', rev);
  if (path) params.set('path', path);
  if (start) params.set('lines', end && end > start ? `${start}-${end}` : `${start}`);
  const text = params.toString();
  return `/knowledge/repos/${repo}/code${text ? `?${text}` : ''}`;
}

/** A whole file at a version ('' = the version in use). Never refetched: a commit's file does not change. */
export function useCodeFile(repo: number | null, rev: string, path: string) {
  return useQuery({
    queryKey: ['code', repo, 'file', rev, path],
    queryFn: () => api<CodeFile>(`/knowledge/repos/${repo}/file${query({ rev, path, full: 1 })}`),
    enabled: repo !== null && path !== '',
    staleTime: Infinity,
    retry: false,
  });
}

/** One directory at a version, fetched when `enabled` (an open folder). */
export function useCodeTree(repo: number | null, rev: string, dir: string, enabled = true) {
  return useQuery({
    queryKey: ['code', repo, 'tree', rev, dir],
    queryFn: () => api<CodeTree>(`/knowledge/repos/${repo}/tree${query({ rev, path: dir })}`),
    enabled: repo !== null && enabled,
    staleTime: Infinity,
    retry: false,
  });
}

/** The declarations of one file in the code graph, at `commit`. */
export function useFileSymbols(repo: number | null, commit: string, path: string) {
  return useQuery({
    queryKey: ['code', repo, 'symbols', commit, path],
    queryFn: () => api<{ commit: string; status: string; symbols: GraphSymbol[] }>(`/knowledge/repos/${repo}/graph/symbols${query({ rev: commit, path })}`),
    enabled: repo !== null && commit !== '' && path !== '',
    staleTime: Infinity,
    retry: false,
  });
}

/** Where a name is declared and where it occurs, in the code graph at `commit`. Idle while `name` is null. */
export function useGraphLookup(repo: number | null, commit: string, name: string | null) {
  const enabled = repo !== null && commit !== '' && name !== null;
  const params = { rev: commit, name: name ?? '', lines: 1 };
  const definitions = useQuery({
    queryKey: ['code', repo, 'definitions', params],
    queryFn: () => api<{ definitions: GraphSymbol[]; truncated: boolean; source_error?: string }>(`/knowledge/repos/${repo}/graph/definitions${query({ ...params, limit: 50 })}`),
    enabled,
    staleTime: Infinity,
  });
  const references = useQuery({
    queryKey: ['code', repo, 'references', params],
    queryFn: () => api<GraphReferences>(`/knowledge/repos/${repo}/graph/references${query({ ...params, limit: referencesShown })}`),
    enabled,
    staleTime: Infinity,
  });
  return { definitions, references };
}
