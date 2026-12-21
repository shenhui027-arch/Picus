import { createContext, useContext, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { z } from 'zod';
import { formatDateTime } from '../lib/format';
import { seriesName } from '../lib/format';
import { useA2uiReply } from './context';
import { SourceContext } from './source';
import type { Json, UiArgs } from './format';

export const chartRanges = { '15m': 900, '1h': 3600, '6h': 21600, '24h': 86400, '7d': 604800 } as const;

const snapshot = z.object({
  start: z.number().int().nonnegative(),
  end: z.number().int().max(8_640_000_000_000),
  query: z.string().trim().min(1),
  bucket_reduce: z.literal('last').optional(),
  source: z.string().trim().min(1),
  items: z.array(z.object({
    labels: z.record(z.string()),
    points: z.array(z.tuple([z.number().int(), z.number().finite().nullable()])).min(1).max(241),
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
  let positive = false;
  for (const { labels, points } of result.items) {
    const label = snapshotSeriesName(typeof c.legend === 'string' ? c.legend : '', labels);
    if (names.has(label)) return;
    names.add(label);
    if (current) {
      const [at, value] = points[points.length - 1];
      if (at !== result.end * 1000 || value === null || (pie && value < 0)) return;
      positive ||= value > 0;
    }
    if (!points.some(([, v]) => v !== null)) return;
    if (points.some(([t], i) => t < result.start * 1000 || t > result.end * 1000 || (i > 0 && t <= points[i - 1][0]))) return;
  }
  if (pie && !positive) return;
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

export function SnapshotNote({ evidence }: { evidence?: Snapshot }) {
  const { t } = useTranslation('assistant');
  const { timezone } = useA2uiReply();
  if (!evidence) return <p className="m-0 py-2 text-xs text-muted">{t('a2ui.noSnapshot')}</p>;
  const date = (seconds: number) => formatDateTime(seconds * 1000, timezone, { dateStyle: 'short', timeStyle: 'medium' });
  return (
    <span className="text-xs break-words text-dim">
      {t('a2ui.snapshot', { source: evidence.source, start: date(evidence.start), end: date(evidence.end) })}
    </span>
  );
}

export const lastValue = (points: [number, number | null][]): number | null => {
  for (let i = points.length - 1; i >= 0; i -= 1) if (points[i][1] !== null) return points[i][1];
  return null;
};
