import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { api, ApiError, apiError, download } from '../../lib/api';

export interface Finding {
  rule: string;
  level: 'error' | 'warning';
  file: string;
  field?: string;
  line?: number;
  message: Record<'zh-CN' | 'zh-TW' | 'en', string>;
}

export interface SkillToolParam {
  name: string;
  type: 'string' | 'int' | 'enum' | 'bool';
  required: boolean;
  description: string;
  pattern: string;
  min: number;
  max: number;
  values: string[];
  default: string;
}

export interface SkillTool {
  name: string;
  title: string;
  description: string;
  component: string;
  kind: 'command' | 'script' | 'builtin';
  runtimes: ('process' | 'container' | 'pod')[];
  timeout_seconds: number;
  max_output_kb: number;
  params: SkillToolParam[];
  content: string;
  script_file: string;
  checks: { line: number; rule: string; text: string }[];
  blocked: boolean;
  hash: string;
  enabled: boolean;
  stale: boolean;
  updated_by: string;
  updated_at: string | null;
  runs: number;
  last_run_at: string | null;
}

export interface SkillToolRun {
  id: number;
  host: string;
  container: string;
  connection: string;
  actor: string;
  agent_run_id: number | null;
  args: Record<string, unknown>;
  status: 'ok' | 'failed' | 'timeout' | 'refused' | 'unknown';
  detail: string;
  exit_code: number;
  duration_ms: number;
  output_bytes: number;
  truncated: boolean;
  created_at: string;
}

export interface Skill {
  name: string;
  title: string;
  description: string;
  display_title: string;
  display_description: string;
  category: string;
  tools: string[];
  skill_tools: SkillTool[];
  source: 'builtin' | 'user';
  overrides_builtin: boolean;
  change_revision?: number;
  enabled: boolean;
  uses: number;
  last_used_at: string | null;
  updated_at: string;
  files: string[];
  instructions?: string;
  findings?: Finding[];
}

export interface SkillInput {
  name: string;
  title: string;
  description: string;
  category: string;
  tools: string[];
  instructions: string;
}

type SkillRequestError = ApiError & { findings?: Finding[] };

/** The limits the server enforces; the form shows them so a long text is caught before saving. */
export const limits = { name: 64, description: 1024, category: 20, instructions: 60000, tools: 20 } as const;

const reservedSkillNames = new Set(['new', 'upload']);

export const isValidSkillName = (s: string) =>
  !reservedSkillNames.has(s) && /^[a-z0-9]+(-[a-z0-9]+)*$/.test(s) && s.length <= 64;

export const isValidToolName = (name: string) => /^[a-zA-Z0-9_-]{1,64}$/.test(name);

/** Length as the server counts it: characters, not UTF-16 units. */
export const lengthOf = (text: string) => Array.from(text).length;

const listKey = ['skills'] as const;
const skillKey = (name: string) => ['skills', 'one', name] as const;

async function skillRequest<T>(path: string, init: RequestInit): Promise<T> {
  let response: Response;
  let text: string;
  try {
    response = await fetch(`/api/v1${path}`, { ...init, credentials: 'same-origin' });
    text = await response.text();
  } catch {
    throw new ApiError(0, '', 'network.unreachable');
  }
  if (!response.ok) {
    let payload: unknown = null;
    try { payload = text ? JSON.parse(text) : null; } catch { payload = null; }
    const error: SkillRequestError = apiError(response.status, payload);
    if (payload && typeof payload === 'object' && Array.isArray((payload as { findings?: unknown }).findings)) {
      error.findings = (payload as { findings: Finding[] }).findings;
    }
    throw error;
  }
  if (!text) return undefined as T;
  try {
    return JSON.parse(text) as T;
  } catch {
    throw new ApiError(response.status, '', 'request.failed');
  }
}

/** Built-in skills are shown in the console's language; `name` stays the key either way. */
export function useSkills() {
  const { i18n } = useTranslation();
  const lang = encodeURIComponent(i18n.language);
  return useQuery({ queryKey: [...listKey, 'list', lang], queryFn: () => api<{ items: Skill[]; total: number }>(`/skills?lang=${lang}`), retry: 1 });
}

export function useSkill(name: string | undefined, enabled = true) {
  const { i18n } = useTranslation();
  const lang = encodeURIComponent(i18n.language);
  return useQuery({
    queryKey: [...skillKey(name ?? ''), lang],
    queryFn: () => api<Skill>(`/skills/${encodeURIComponent(name ?? '')}?lang=${lang}`),
    enabled: !!name && enabled,
    retry: (count, error) => !(error instanceof ApiError && error.status === 404) && count < 2,
  });
}

export function useSaveSkill(name?: string) {
  const { i18n } = useTranslation();
  const client = useQueryClient();
  const lang = encodeURIComponent(i18n.language);
  return useMutation<Skill, SkillRequestError, SkillInput>({
    mutationFn: input =>
      skillRequest<Skill>(name === undefined ? `/skills?lang=${lang}` : `/skills/${encodeURIComponent(name)}?lang=${lang}`, {
        method: name === undefined ? 'POST' : 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(input),
      }),
    onSuccess: saved => {
      if (name !== undefined && saved.name !== name) {
        client.removeQueries({ queryKey: skillKey(name) });
      }
      return client.invalidateQueries({ queryKey: listKey });
    },
  });
}

export function useSkillAction(name: string) {
  const { i18n } = useTranslation();
  const client = useQueryClient();
  const lang = encodeURIComponent(i18n.language);
  const encoded = encodeURIComponent(name);
  return useMutation({
    // Copy and enable/disable answer with the skill; delete answers with 204.
    mutationFn: async (action: 'enable' | 'disable' | 'copy' | 'delete'): Promise<Skill | undefined> => {
      if (action === 'delete') return api<undefined>(`/skills/${encoded}`, { method: 'DELETE' });
      return api<Skill>(`/skills/${encoded}/${action}?lang=${lang}`, { method: 'POST', body: {} });
    },
    onSuccess: (_data, action) => {
      if (action === 'delete') {
        client.removeQueries({ queryKey: skillKey(name) });
      }
      return client.invalidateQueries({ queryKey: listKey });
    },
  });
}

export function useSkillToolToggle(skill: string) {
  const { i18n } = useTranslation();
  const client = useQueryClient();
  const lang = encodeURIComponent(i18n.language);
  const encoded = encodeURIComponent(skill);
  return useMutation<Skill, ApiError, { tool: string; enabled: boolean; hash: string }>({
    mutationFn: ({ tool, enabled, hash }) =>
      api<Skill>(`/skills/${encoded}/tools/${encodeURIComponent(tool)}?lang=${lang}`, {
        method: 'PUT',
        body: { enabled, hash },
      }),
    onSuccess: saved => {
      client.setQueryData([...skillKey(skill), lang], saved);
      void client.invalidateQueries({ queryKey: skillKey(skill), predicate: query => query.queryKey[3] !== lang });
      return client.invalidateQueries({ queryKey: [...listKey, 'list'] });
    },
  });
}

export function useSkillToolRuns(skill: string, tool: Pick<SkillTool, 'name' | 'runs' | 'last_run_at'>, enabled: boolean) {
  return useQuery({
    queryKey: [...skillKey(skill), 'runs', tool.name, tool.runs, tool.last_run_at],
    queryFn: () =>
      api<{ items: SkillToolRun[] }>(`/skills/${encodeURIComponent(skill)}/tools/${encodeURIComponent(tool.name)}/runs?limit=20`),
    enabled: Boolean(skill && tool.name && enabled),
    retry: (count, error) => !(error instanceof ApiError && error.status === 404) && count < 1,
  });
}

export function useUploadSkill() {
  const { i18n } = useTranslation();
  const client = useQueryClient();
  const lang = encodeURIComponent(i18n.language);
  return useMutation<{ skill: Skill; findings: Finding[] }, SkillRequestError, { file: File; overwrite: boolean }>({
    mutationFn: async ({ file, overwrite }) => {
      const data = await skillRequest<{ skill: Skill; findings?: Finding[] }>(
        `/skills/upload?lang=${lang}${overwrite ? '&overwrite=true' : ''}`,
        {
          method: 'POST',
          headers: { 'Content-Type': 'application/zip' },
          body: file,
        },
      );
      return { skill: data.skill, findings: data.findings ?? [] };
    },
    onSuccess: () => client.invalidateQueries({ queryKey: listKey }),
  });
}

export function downloadSkill(name: string): Promise<void> {
  return download(`/skills/${encodeURIComponent(name)}/download`, `${name}.zip`);
}
