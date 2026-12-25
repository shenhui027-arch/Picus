import { z } from 'zod';
import type { ReportSelectionRef } from '../../genui/selection';

const key = z.string().trim().min(1).max(256);
const coordinate = z.number().int().nonnegative().safe();
const proposal = z.object({
  id: coordinate.positive(),
  version: coordinate.positive(),
  edits: z.array(z.object({
    key,
    title: z.string().trim().min(1).max(96).optional(),
    takeaway: z.string().trim().min(1).max(480).optional(),
    width: z.enum(['full', 'half', 'two-thirds', 'one-third']).optional(),
    before: key.optional(),
    after: key.optional(),
    hidden: z.boolean().optional(),
    section: z.string().trim().max(64).optional(),
    kind: z.enum(['line', 'area', 'pie', 'donut', 'gauge', 'progress']).optional(),
    series: z.array(coordinate).min(1).max(64).optional(),
    window: z.object({ from_ms: coordinate.max(253402300799999), to_ms: coordinate.max(253402300799999) }).strict().optional(),
    sort: z.object({ field: key, desc: z.boolean() }).strict().optional(),
  }).strict()).min(1).max(15),
}).strict();

export type ReportProposal = z.infer<typeof proposal>;
export type ProposalEdit = ReportProposal['edits'][number];
export type EditScope = Pick<ReportProposal, 'id' | 'version'> & { keys: string[] };

export function revisionTitleLimit(type: string, language: string) {
  if (type === 'chart') return 48;
  if (type === 'callout') return 30;
  return language === 'en' ? 32 : 16;
}

export function editScopes(refs: readonly ReportSelectionRef[]) {
  const unique = new Map<string, EditScope>();
  for (const { report: { id, version, key } } of refs) {
    const slot = id + '/' + version;
    const scope = unique.get(slot) ?? { id, version, keys: [] as string[] };
    if (!scope.keys.includes(key)) scope.keys.push(key);
    unique.set(slot, scope);
  }
  return [...unique.values()];
}

// Hide only our own reserved block. It is data, never executable Markdown.
// An incomplete block during streaming must not flash the raw edit protocol.
const start = /^[ \t]*```picus-edit[ \t]*\r?$/m;
const end = /^[ \t]*```[ \t]*\r?$/m;
export function stripReportProposal(reply: string) {
  let text = '';
  let tail = reply;
  for (let fence = start.exec(tail); fence; fence = start.exec(tail)) {
    text += tail.slice(0, fence.index).trimEnd();
    tail = tail.slice(fence.index + fence[0].length);
    const close = end.exec(tail);
    if (!close) return text.trimEnd();
    tail = tail.slice(close.index + close[0].length);
  }
  return tail === reply ? reply : (text + tail).trimEnd();
}

export function parseReportProposal(reply: string, scope: EditScope) {
  const fence = start.exec(reply);
  if (!fence) return { mode: 'manual' } as const;
  const invalid = { mode: 'invalid' } as const;
  const tail = reply.slice(fence.index + fence[0].length);
  const close = end.exec(tail);
  if (!close || close.index > 16384 || tail.slice(close.index + close[0].length).trim()) return invalid;
  try {
    const out = proposal.safeParse(JSON.parse(tail.slice(0, close.index)));
    if (!out.success || out.data.id !== scope.id || out.data.version !== scope.version) return invalid;
    const seen = new Set<string>();
    for (const edit of out.data.edits) {
      if (!scope.keys.includes(edit.key) || seen.has(edit.key) || Object.keys(edit).length === 1) return invalid;
      if (edit.before && edit.after) return invalid;
      if (edit.before && (!scope.keys.includes(edit.before) || edit.before === edit.key)) return invalid;
      if (edit.after && (!scope.keys.includes(edit.after) || edit.after === edit.key)) return invalid;
      if (edit.section !== undefined && /[\r\n<>{}[\]]/.test(edit.section)) return invalid;
      if (edit.series && new Set(edit.series).size !== edit.series.length) return invalid;
      if (edit.window && edit.window.from_ms > edit.window.to_ms) return invalid;
      seen.add(edit.key);
    }
    return { mode: 'proposal', edits: out.data.edits } as const;
  } catch {
    return invalid;
  }
}
