import { useQuery } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { api } from '../../lib/api';
import { tryCatalog, useCatalogEntries } from '../../lib/catalog';

export const toolsetsDir = 'toolsets';

export interface ToolsetMatch {
  object_kinds?: string[];
  has_labels?: string[];
  labels?: Record<string, string>;
  rules?: string[];
  families?: string[];
}

/** One rule of the catalog of resident tools. */
export interface ToolsetRule {
  id: string;
  match?: ToolsetMatch;
  resident?: string[];
  on_demand?: string[];
  samples?: unknown[];
}

export const objectKinds = ['pod', 'workload', 'service', 'container', 'process', 'unit', 'host', 'instance', 'device'] as const;

export interface InvestigationTool {
  name: string;
  /** builtin, skill, or mcp:<server>. */
  source: string;
  brief: string;
}

/** The tools an investigation can have, as the platform collects them now. */
export function useInvestigationTools() {
  return useQuery({
    queryKey: ['investigate', 'tools'],
    queryFn: () => api<{ items: InvestigationTool[] | null }>('/investigations/tools').then(r => r.items ?? []),
    staleTime: 60_000,
    retry: false,
  });
}

/** The component families the topology knows (mysql, redis, kafka…), for the family condition. */
export function useComponentFamilies() {
  const entries = useCatalogEntries('components');
  return entries.data?.map(e => e.key).sort() ?? [];
}

export interface ToolsetsTryResult {
  matched: { id: string; because: { kind: 'object_kind' | 'has_label' | 'label' | 'rule' | 'family'; value: string }[] }[];
  family: string;
  resident: { name: string; by: string[] }[];
  on_demand: { name: string; by: string[] }[];
  tools_known: boolean;
}

export function tryToolsets(value: ToolsetRule, input: { object_kind?: string; labels: Record<string, string>; rule?: string }) {
  return tryCatalog<ToolsetsTryResult>(toolsetsDir, { key: value.id, value, input });
}

/**
 * How a tool name reads: built-in tools by their translated name and sentence, the others (skills,
 * MCP) by their own name and the server's brief. `mcp:<server>` and `mcp:*` stand for groups.
 */
export function useToolText(tools: InvestigationTool[] | undefined) {
  const { t } = useTranslation('toolsets');
  const byName = new Map((tools ?? []).map(tool => [tool.name, tool]));
  return {
    name(word: string): string {
      if (word === 'mcp:*') return t('tool.allMcp');
      if (word.startsWith('mcp:')) return t('tool.mcpServer', { server: word.slice(4) });
      return t(`tools.${word}.name`, { defaultValue: word });
    },
    brief(word: string): string {
      if (word === 'mcp:*') return t('tool.allMcpBrief');
      if (word.startsWith('mcp:')) return t('tool.mcpServerBrief', { server: word.slice(4) });
      return t(`tools.${word}.desc`, { defaultValue: byName.get(word)?.brief ?? '' });
    },
    known: (word: string) => word.startsWith('mcp:') || byName.has(word),
  };
}
