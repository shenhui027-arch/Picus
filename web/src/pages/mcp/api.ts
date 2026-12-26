import { keepPreviousData, useMutation, useQueries, useQuery, useQueryClient } from '@tanstack/react-query';
import { api } from '../../lib/api';

export type Transport = 'http' | 'stdio';
export type ServerStatus = 'unknown' | 'connected' | 'failed';
export type ToolKind = 'read' | 'write';
export type KindSource = 'default' | 'annotation' | 'manual';

/** An external MCP service as the server shows it; credentials are never part of it. */
export interface McpServer {
  id: number;
  name: string;
  transport: Transport;
  url: string;
  command: string;
  args: string[];
  has_credentials: boolean;
  enabled: boolean;
  status: ServerStatus;
  last_error: string;
  last_checked_at: string | null;
  tool_count: number;
  /** Tools left out of what the model is offered because they exceed the total tool-definition budget. */
  omitted_tools: number;
  last_called_at: string | null;
  created_at: string;
  updated_at: string;
}

interface McpServerList {
  items: McpServer[];
  total: number;
  stdio_allowed: boolean;
}

export interface McpTool {
  id: number;
  server_id: number;
  name: string;
  description: string;
  kind: ToolKind;
  kind_source: KindSource;
  enabled: boolean;
  /** Why an enabled tool was switched off for an administrator to look at again: the server re-labelled it ('kind') or the server itself was changed ('server'). */
  reconfirm: '' | 'kind' | 'server';
  last_called_at: string | null;
  /** The JSON Schema of the arguments; servers built before it was returned leave it out. */
  schema?: unknown;
}

interface ServerInput {
  name: string;
  transport: Transport;
  url: string;
  command: string;
  args: string[];
  /** Omitted on an edit keeps the stored credentials; a map replaces all of them. */
  headers?: Record<string, string>;
  env?: Record<string, string>;
  clear_credentials?: boolean;
  enabled: boolean;
}

export type TokenScope = 'read_only' | 'propose_rules';

export interface EndpointTool {
  name: string;
  description: string;
  scope?: TokenScope | string;
}

export interface Endpoint {
  url: string;
  tools: EndpointTool[];
  proposal_tools?: EndpointTool[];
}

export interface AccessToken {
  id: number;
  name: string;
  scopes?: TokenScope[];
  created_by_name?: string;
  created_by?: string;
  created_at: string;
  last_used_at: string | null;
}

export interface NewAccessToken extends AccessToken {
  /** The plaintext, returned once at creation. */
  token: string;
}

export interface CreateTokenInput {
  name: string;
  scopes?: TokenScope[];
}

/** Normalizes token creation scopes: always includes read_only, adds propose_rules only when opted in. */
export function buildTokenScopes(allowProposeRules: boolean): TokenScope[] {
  return allowProposeRules ? ['read_only', 'propose_rules'] : ['read_only'];
}

/** The server list; admins only (the API answers 403 to anyone else), so others pass `false` and nothing is requested. */
export function useServers(enabled: boolean) {
  return useQuery({ queryKey: ['mcp', 'servers'], queryFn: () => api<McpServerList>('/mcp/servers'), enabled, retry: false });
}

export type McpStatsDays = 7 | 14 | 30;
export const mcpStatsDaysOptions: McpStatsDays[] = [7, 14, 30];

export interface McpStatsTotals {
  calls: number;
  ok: number;
  error: number;
  denied: number;
  distinct_tools: number;
}

export interface McpStatsDaily {
  date: string;
  ok: number;
  error: number;
  denied: number;
  total: number;
}

export interface McpTopTool {
  name: string;
  calls: number;
  errors: number;
  denied: number;
  avg_ms: number | null;
  p95_ms: number | null;
}

export interface McpStats {
  days: number;
  matched_by: 'name_prefix';
  prefix: string;
  totals: McpStatsTotals;
  daily: McpStatsDaily[];
  top_tools: McpTopTool[];
}

export function useMcpStats(days: McpStatsDays, enabled: boolean) {
  return useQuery({
    queryKey: ['mcp', 'stats', days],
    queryFn: () => api<McpStats>(`/mcp/stats?days=${days}`),
    enabled,
    placeholderData: keepPreviousData,
    retry: false,
    staleTime: 30_000,
  });
}

export function useServerTools(serverID: number | null) {
  return useQuery({
    queryKey: ['mcp', 'tools', serverID],
    queryFn: () => api<{ items: McpTool[]; total: number }>(`/mcp/servers/${serverID}/tools`),
    enabled: serverID !== null,
    retry: false,
  });
}

const toolsQuery = (serverID: number) => ({
  queryKey: ['mcp', 'tools', serverID],
  queryFn: () => api<{ items: McpTool[]; total: number }>(`/mcp/servers/${serverID}/tools`),
  retry: false,
});

export interface ToolStats {
  enabled: number;
  writes: number;
}

/** How many tools are enabled and how many write, per listed server (the list itself only carries the total); shares the drawer's cache. */
export function useToolStats(serverIDs: number[]): Map<number, ToolStats> {
  return useQueries({
    queries: serverIDs.map(toolsQuery),
    combine: results => new Map(results.flatMap((result, index) => (result.data ? [[serverIDs[index], { enabled: result.data.items.filter(tool => tool.enabled).length, writes: result.data.items.filter(tool => tool.kind === 'write').length }] as const] : []))),
  });
}

export function useEndpoint() {
  return useQuery({ queryKey: ['mcp', 'endpoint'], queryFn: () => api<Endpoint>('/mcp/endpoint'), retry: false });
}

export function useTokens(enabled: boolean) {
  return useQuery({
    queryKey: ['mcp', 'tokens'],
    queryFn: () => api<{ items: AccessToken[]; total: number }>('/mcp/tokens'),
    enabled,
    retry: false,
  });
}

/** A mutation on the mcp module; on success everything under it is refetched. */
function useMcpMutation<Input, Output>(request: (input: Input) => Promise<Output>) {
  const client = useQueryClient();
  return useMutation({ mutationFn: request, onSuccess: () => client.invalidateQueries({ queryKey: ['mcp'] }) });
}

export const useCreateServer = () => useMcpMutation((input: ServerInput) => api<McpServer>('/mcp/servers', { method: 'POST', body: input }));
export const useUpdateServer = (id: number) => useMcpMutation((input: ServerInput) => api<McpServer>(`/mcp/servers/${id}`, { method: 'PUT', body: input }));
export const useDeleteServer = (id: number) => useMcpMutation(() => api<void>(`/mcp/servers/${id}`, { method: 'DELETE' }));
export const useConnectServer = () => useMcpMutation((id: number) => api<McpServer>(`/mcp/servers/${id}/connect`, { method: 'POST', body: {} }));
export const useUpdateTool = (serverID: number, toolID: number) =>
  // seen_kind and seen_reconfirm are what the page showed: the server refuses the change if either has moved on since.
  useMcpMutation((input: { enabled: boolean; kind: ToolKind; seen_kind: ToolKind; seen_reconfirm: McpTool['reconfirm'] }) => api<McpTool>(`/mcp/servers/${serverID}/tools/${toolID}`, { method: 'PUT', body: input }));
export const useCreateToken = () =>
  useMcpMutation((input: CreateTokenInput) =>
    api<NewAccessToken>('/mcp/tokens', {
      method: 'POST',
      body: { name: input.name, scopes: input.scopes ?? ['read_only'] },
    }));
export const useDeleteToken = (id: number) => useMcpMutation(() => api<void>(`/mcp/tokens/${id}`, { method: 'DELETE' }));
