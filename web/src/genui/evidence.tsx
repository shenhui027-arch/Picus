import { Clock, ShieldAlert, ShieldCheck, Sparkles } from 'lucide-react';
import { createContext, useContext, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { z } from 'zod';
import { formatDateTime, seriesName } from '../lib/format';
import { Tooltip, TooltipProvider } from '../ui/Tooltip';
import { useA2uiReply } from './context';
import { SourceContext } from './source';
import type { Json, UiArgs } from './format';

export const chartRanges = { '15m': 900, '1h': 3600, '6h': 21600, '24h': 86400, '7d': 604800 } as const;

const snapshot = z.object({
  start: z.number().int().nonnegative(),
  end: z.number().int().max(8_640_000_000_000),
  query: z.string().trim().min(1),
  bucket_reduce: z.literal('last').optional(),
  denominator: z.number().positive().finite().optional(),
  source: z.string().trim().min(1),
  items: z.array(z.object({
    labels: z.record(z.string()),
    points: z.array(z.tuple([z.number().int(), z.number().finite().nullable()])).min(1).max(241),
    step_ms: z.number().int().nonnegative().optional(),
    sampling: z.literal('irregular').optional(),
    coverage: z.object({
      queried: z.tuple([z.number().int(), z.number().int()]),
      observed: z.tuple([z.number().int(), z.number().int()]),
      partial: z.boolean(),
      gaps: z.array(z.tuple([z.number().int(), z.number().int()])).optional(),
    }).optional(),
  })).min(1).max(8),
});

export type Snapshot = z.infer<typeof snapshot>;
export const RankingWarnings = createContext(new Set<string>());
export const FailureContext = createContext<NonNullable<UiArgs['presentation']>['failures']>(undefined);
export const EvidenceContext = createContext(new Map<string, Snapshot>());

// Keep fallback label ordering identical to the server even after a JSONB round trip.
export function snapshotSeriesName(legend: string, labels: Record<string, string>) {
  const sorted = Object.fromEntries(Object.keys(labels).sort().map(key => [key, labels[key]]));
  return seriesName(legend, sorted);
}

/** Match by both component and request. Missing or invalid evidence never falls back to a live query. */
export function readSnapshot(args: UiArgs, c: Json): Snapshot | undefined {
  if (typeof c.id !== 'string' || typeof c.query !== 'string') return;
  if (args.presentation?.failures && Object.hasOwn(args.presentation.failures, c.id)) return;
  const parsed = snapshot.safeParse(args.presentation?.snapshots[c.id]);
  if (!parsed.success) return;
  const result = parsed.data;
  const range = (c.range ?? '1h') as keyof typeof chartRanges;
  if (result.query !== c.query.trim() || result.end - result.start !== chartRanges[range]) return;
  if ((c.component === 'Sparkline' || c.kind === 'gauge' || c.kind === 'progress') && result.items.length !== 1) return;
  const names = new Set<string>();
  const pie = c.kind === 'pie' || c.kind === 'donut';
  const current = pie || c.component === 'BarList' || ['bar', 'stacked_bar', 'gauge', 'progress'].includes(String(c.kind));
  let total = 0;
  for (const { labels, points } of result.items) {
    const label = snapshotSeriesName(typeof c.legend === 'string' ? c.legend : '', labels);
    if (names.has(label)) return;
    names.add(label);
    if (current) {
      const [at, value] = points[points.length - 1];
      if (at !== result.end * 1000 || value === null || (pie && value < 0)) return;
      if (pie) total += value;
    }
    if (!points.some(([, v]) => v !== null)) return;
    if (points.some(([t], i) => t < result.start * 1000 || t > result.end * 1000 || (i > 0 && t <= points[i - 1][0]))) return;
  }
  if (pie && (!Number.isFinite(total) || total <= 0 || result.denominator !== undefined && total !== result.denominator)) return;
  return result;
}

// A server-declared gap must never acquire a selection target or fall back to a model value.
export function SnapshotSlot({ id, title, children }: { id: string; title?: string; children: ReactNode }) {
  const failures = useContext(FailureContext);
  const key = useContext(SourceContext)?.originals.get(id) ?? id;
  const { t } = useTranslation('assistant');
  if (!failures || !Object.hasOwn(failures, key)) return children;
  return (
    <div role="status" className="flex min-w-0 flex-col gap-1 picus-a2ui-card p-3 text-xs text-muted">
      {title && <strong className="text-fg">{title}</strong>}
      <span>{t(`a2ui.failure.${failures[key]}`)}</span>
    </div>
  );
}

const seconds = z.number().int().positive().max(8_640_000_000_000);
const reference = z.string().regex(/^E[1-9]\d*$/);
export const binding = z.object({
  ref: reference, tool: z.enum(['get_service_overview', 'log_stats', 'query_promql']),
  metric: z.string().min(1), start: seconds, end: seconds, origin: z.enum(['source', 'derived']),
  filter: z.record(z.string()).optional(), filtered: z.boolean().optional(),
  aggregate: z.enum(['sum', 'avg', 'min', 'max', 'count', 'share']).optional(),
  inputs: z.number().int().positive(), denominator: z.number().positive().finite().optional(),
  row_keys: z.array(z.string().min(1)).min(1),
  datasource_id: z.string().min(1).optional(), unit: z.string().optional(),
}).refine(b => b.end >= b.start && new Set(b.row_keys).size === b.row_keys.length &&
  (b.aggregate !== 'share' && b.aggregate !== 'avg' || b.denominator !== undefined));
const ranking = z.object({ ref: reference, end: seconds, seconds, table_id: z.string().optional(), rows: z.array(z.unknown()).min(1) });

/** A shared caption belongs to exactly one verified group, never the whole reply. */
export const SharedNote = createContext(false);

// Only server projections can identify a source. An E-number in a model's
// caption or hint is ordinary text, even when a matching tool step exists.
export function SourceNote({ componentId }: { componentId: string }) {
  const source = useContext(SourceContext);
  const { t } = useTranslation(['assistant', 'reports']);
  const { timezone } = useA2uiReply();
  const shared = useContext(SharedNote);
  if (shared || !source) return null;
  const id = source.originals.get(componentId) ?? componentId;
  const raw = source.bindings && Object.hasOwn(source.bindings, id) ? source.bindings[id] : undefined;
  const bound = binding.safeParse(raw);
  const date = (s: number) => formatDateTime(s * 1000, timezone, { dateStyle: 'short', timeStyle: 'medium' });
  const tool = (name: string) => t(`reports:evidence.tools.${name}`, { defaultValue: name });
  const parts: string[] = [];
  let kind: 'verified' | 'model' | 'unavailable' = 'model';
  if (bound.success) {
    kind = 'verified';
    const b = bound.data;
    const metric = ['avg', 'min', 'max'].includes(b.metric) ? t(`a2ui.provenance.${b.metric}`)
      : t(`reports:pages.slots.${b.metric}`, { defaultValue: b.metric });
    parts.push(`[${b.ref}] ${tool(b.tool)}`);
    if (b.metric !== 'value') parts.push(metric);
    if (b.filter || b.filtered) parts.push(t('a2ui.provenance.filtered'));
    if (b.aggregate) parts.push(t(`a2ui.provenance.${b.aggregate}`));
    if (b.denominator !== undefined) parts.push(t('a2ui.provenance.denominator', { value: b.denominator }));
    parts.push(b.start === b.end ? date(b.end) : `${date(b.start)} – ${date(b.end)}`);
  } else {
    for (const [key, value] of Object.entries(source.rankings ?? {})) {
      const result = ranking.safeParse(value);
      if (!result.success || (key !== id && result.data.table_id !== id)) continue;
      const { ref, end, seconds } = result.data;
      kind = 'verified';
      parts.push(t('a2ui.snapshot', { source: `[${ref}] ${tool('get_service_overview')}`, start: date(end - seconds), end: date(end) }));
      break;
    }
    if (!parts.length) {
      kind = raw === undefined ? 'model' : 'unavailable';
      parts.push(t(raw === undefined ? 'a2ui.provenance.model' : 'a2ui.provenance.unavailable'));
    }
  }
  const fullText = parts.join(' · ');
  const pillClass = kind === 'verified'
    ? 'inline-flex w-fit max-w-full items-center gap-1.5 rounded-md border border-line/60 bg-panel-2/45 px-2 py-0.5 text-[11px] leading-4 text-muted tabular-nums'
    : kind === 'unavailable'
      ? 'inline-flex w-fit max-w-full items-center gap-1 rounded-full border border-warn/30 bg-warn-soft/55 px-2 py-0.5 text-[10.5px] font-medium leading-4 text-warn'
      : 'inline-flex w-fit max-w-full items-center gap-1 rounded-full border border-line/70 bg-panel-2/50 px-2 py-0.5 text-[10.5px] font-medium leading-4 text-dim';
  return (
    <TooltipProvider>
      <Tooltip content={<span className="tabular-nums [overflow-wrap:anywhere]">{fullText}</span>}>
        <span tabIndex={0} title={fullText} data-provenance={kind} className={pillClass}>
          {kind === 'verified' ? (
            <ShieldCheck size={11} aria-hidden className="shrink-0 text-ok/85" />
          ) : kind === 'unavailable' ? (
            <ShieldAlert size={10} aria-hidden className="shrink-0" />
          ) : (
            <Sparkles size={10} aria-hidden className="shrink-0 opacity-80" />
          )}
          <span className="min-w-0 truncate">{fullText}</span>
        </span>
      </Tooltip>
    </TooltipProvider>
  );
}

export function SnapshotNote({ evidence, unit }: { evidence?: Snapshot; unit?: string }) {
  const { t } = useTranslation('assistant');
  const { timezone } = useA2uiReply();
  if (useContext(SharedNote)) return null;
  if (!evidence) {
    return (
      <p className="m-0 inline-flex w-fit items-center gap-1 rounded-full border border-line/70 bg-panel-2/50 px-2 py-0.5 text-[11px] leading-4 text-muted">
        <ShieldAlert size={11} aria-hidden className="shrink-0 text-dim" />
        <span>{t('a2ui.noSnapshot')}</span>
      </p>
    );
  }
  const date = (seconds: number) => formatDateTime(seconds * 1000, timezone, { dateStyle: 'short', timeStyle: 'medium' });
  const parts = [t('a2ui.snapshot', { source: evidence.source, start: date(evidence.start), end: date(evidence.end) })];
  if (evidence.denominator !== undefined) parts.push(t('a2ui.provenance.denominator', { value: evidence.denominator }));
  if (unit?.trim()) parts.push(t('a2ui.provenance.unit'));
  const fullText = parts.join(' · ');
  return (
    <TooltipProvider>
      <Tooltip content={<span className="tabular-nums [overflow-wrap:anywhere]">{fullText}</span>}>
        <span
          tabIndex={0}
          title={fullText}
          data-provenance="snapshot"
          className="inline-flex w-fit max-w-full items-center gap-1.5 rounded-md border border-line/60 bg-panel-2/45 px-2 py-0.5 text-[11px] leading-4 text-dim tabular-nums"
        >
          <Clock size={11} aria-hidden className="shrink-0 text-muted" />
          <span className="min-w-0 truncate">{fullText}</span>
        </span>
      </Tooltip>
    </TooltipProvider>
  );
}

export const lastValue = (points: [number, number | null][]): number | null => {
  for (let i = points.length - 1; i >= 0; i -= 1) if (points[i][1] !== null) return points[i][1];
  return null;
};
