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

export interface Skill {
  name: string;
  title: string;
  description: string;
  display_title: string;
  display_description: string;
  category: string;
  tools: string[];
  source: 'builtin' | 'user';
  overrides_builtin: boolean;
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
