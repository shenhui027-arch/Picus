import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { api, ApiError } from '../../lib/api';
import { strings as s } from './strings';

export interface Skill {
  id: number;
  name: string;
  description: string;
  category: string;
  /** Absent in the list; present on a single skill. */
  instructions?: string;
  tools: string[];
  builtin: boolean;
  enabled: boolean;
  uses: number;
  last_used_at: string | null;
  owner: string;
  created_at: string;
  updated_at: string;
}

export interface SkillInput {
  name: string;
  description: string;
  category: string;
  instructions: string;
  tools: string[];
}

/** The limits the server enforces; the form shows them so a long text is caught before saving. */
export const limits = { name: 60, description: 200, category: 20, instructions: 20000 } as const;

/** Length as the server counts it: characters, not UTF-16 units. */
export const lengthOf = (text: string) => Array.from(text).length;

export interface ImportResult {
  name: string;
  status: 'created' | 'skipped';
  reason?: string;
}

const listKey = ['skills'] as const;
const skillKey = (id: string | number) => ['skills', 'one', String(id)] as const;

export function useSkills() {
  return useQuery({ queryKey: listKey, queryFn: () => api<{ items: Skill[]; total: number }>('/skills'), retry: 1 });
}

export function useSkill(id: string | undefined) {
  return useQuery({
    queryKey: skillKey(id ?? ''),
    queryFn: () => api<Skill>(`/skills/${id}`),
    enabled: id !== undefined,
    retry: (count, error) => !(error instanceof ApiError && error.status === 404) && count < 2,
  });
}

/** Everything under ['skills'] (the list and every opened skill) is stale after a change. */
function useInvalidate() {
  const client = useQueryClient();
  return () => client.invalidateQueries({ queryKey: listKey });
}

export function useSaveSkill(id?: number) {
  const invalidate = useInvalidate();
  return useMutation({
    mutationFn: (input: SkillInput) => (id === undefined ? api<Skill>('/skills', { method: 'POST', body: input }) : api<Skill>(`/skills/${id}`, { method: 'PUT', body: input })),
    onSuccess: invalidate,
  });
}

export function useSkillAction(id: number) {
  const invalidate = useInvalidate();
  return useMutation({
    // Copy answers with the new skill; the other actions answer with nothing useful.
    mutationFn: async (action: 'enable' | 'disable' | 'copy' | 'delete'): Promise<Skill | undefined> => {
      if (action === 'delete') return api<undefined>(`/skills/${id}`, { method: 'DELETE' });
      return api<Skill | undefined>(`/skills/${id}/${action}`, { method: 'POST', body: {} });
    },
    onSuccess: invalidate,
  });
}

export function useImportSkills() {
  const invalidate = useInvalidate();
  return useMutation({
    mutationFn: (bundle: unknown) => api<{ results: ImportResult[] }>('/skills/import', { method: 'POST', body: bundle }),
    onSuccess: invalidate,
  });
}

/** Downloads the export with the session cookie; `ids` empty exports every custom skill. */
export async function downloadExport(ids: number[]): Promise<void> {
  let response: Response;
  try {
    response = await fetch(`/api/v1/skills/export${ids.length ? `?ids=${ids.join(',')}` : ''}`, { credentials: 'same-origin' });
  } catch {
    throw new Error(s.networkError);
  }
  if (!response.ok) {
    const payload: unknown = await response.json().catch(() => null);
    throw new Error(payload && typeof payload === 'object' && 'error' in payload ? String(payload.error) : s.exportFailed(response.status));
  }
  const blob = await response.blob();
  const match = /filename\*?=(?:UTF-8'')?"?([^";]+)"?/i.exec(response.headers.get('Content-Disposition') ?? '');
  let filename = 'picus-skills.json';
  if (match) {
    try {
      filename = decodeURIComponent(match[1]);
    } catch {
      filename = match[1];
    }
  }
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  document.body.append(link);
  link.click();
  link.remove();
  URL.revokeObjectURL(url);
}
