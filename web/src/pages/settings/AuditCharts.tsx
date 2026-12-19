import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { ChevronDown, ChevronUp } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { api, ApiError } from '../../lib/api';
import { formatNumber } from '../../lib/format';
import {
  HorizontalBarChart, IconButton, MatrixHeatmapChart, Panel, TrendComboChart,
  type HorizontalBarItem, type MatrixHeatmapCell, type Tone, type TrendSeries,
} from '../../ui';
import type { AuditRange, AuditRow } from './api';

export type AuditSummaryRange = Exclude<AuditRange, 'all'>;

export interface AuditBucketPoint {
  label: string;
  start: string;
  end: string;
  total: number;
  by_module: Record<string, number>;
}

export interface AuditCountItem {
  key: string;
  count: number;
}

export interface AuditHeatCell {
  dow: number;
  hour: number;
  count: number;
}

export interface AuditActorModuleCell {
  actor: string;
  module: string;
  count: number;
}

export interface AuditSummary {
  range: AuditSummaryRange;
  total: number;
  truncated: boolean;
  bucket_unit: '5m' | '1h' | 'day';
  modules: string[];
  buckets: AuditBucketPoint[];
  actors: AuditCountItem[];
  actions: AuditCountItem[];
  sources: AuditCountItem[];
  activity_heatmap?: AuditHeatCell[];
  actor_module_matrix?: AuditActorModuleCell[];
}

const maxVisibleModules = 6;
const moduleTones: Tone[] = ['accent', 'info', 'ok', 'warn', 'bad', 'neutral'];
const hourLabels = Array.from({ length: 24 }, (_, h) => String(h).padStart(2, '0'));
const weekdayKeys = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'] as const;

function pad2(n: number): string {
  return String(n).padStart(2, '0');
}

function localDayKey(date: Date): string {
  return `${date.getFullYear()}-${pad2(date.getMonth() + 1)}-${pad2(date.getDate())}`;
}

function shortBucketLabel(label: string): string {
  return /^\d{4}-\d{2}-\d{2}$/.test(label) ? label.slice(5) : label;
}

export function actionModulePrefix(action: string): string {
  const dot = action.indexOf('.');
  if (dot > 0) return action.slice(0, dot);
  if (dot === 0 || !action) return 'other';
  return action;
}

function topN(counts: Map<string, number>, limit: number): AuditCountItem[] {
  return [...counts.entries()]
    .sort((a, b) => (b[1] !== a[1] ? b[1] - a[1] : a[0].localeCompare(b[0])))
    .slice(0, limit)
    .map(([key, count]) => ({ key, count }));
}

function buildLocalBuckets(now: Date, range: AuditSummaryRange): { unit: AuditSummary['bucket_unit']; defs: { label: string; start: Date; end: Date }[] } {
  if (range === '1h') {
    const stepMs = 5 * 60_000;
    const count = 12;
    const curMs = Math.floor(now.getTime() / stepMs) * stepMs;
    const defs = Array.from({ length: count }, (_, i) => {
      const start = new Date(curMs - (count - 1 - i) * stepMs);
      return { label: `${pad2(start.getHours())}:${pad2(start.getMinutes())}`, start, end: new Date(start.getTime() + stepMs) };
    });
    return { unit: '5m', defs };
  }
  if (range === '24h') {
    const count = 24;
    const cur = new Date(now.getFullYear(), now.getMonth(), now.getDate(), now.getHours());
    const defs = Array.from({ length: count }, (_, i) => {
      const start = new Date(cur.getTime() - (count - 1 - i) * 3_600_000);
      return { label: `${pad2(start.getHours())}:00`, start, end: new Date(start.getTime() + 3_600_000) };
    });
    return { unit: '1h', defs };
  }
  const days = range === '30d' ? 30 : 7;
  const todayStart = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const defs = Array.from({ length: days }, (_, i) => {
    const start = new Date(todayStart);
    start.setDate(todayStart.getDate() - (days - 1) + i);
    const end = new Date(start);
    end.setDate(start.getDate() + 1);
    return { label: localDayKey(start), start, end };
  });
  return { unit: 'day', defs };
}

/**
 * Fallback derivation when `/audit/summary` returns HTTP 404 on an older backend.
 * Returns null if the loaded rows do not cover the full result set (`total > rows.length`).
 */
export function deriveAuditSummaryFromRows(
  rows: AuditRow[],
  total: number,
  range: AuditSummaryRange,
  now = new Date(),
): AuditSummary | null {
  if (total > rows.length) return null;
  const { unit, defs } = buildLocalBuckets(now, range);
  const buckets: AuditBucketPoint[] = defs.map(d => ({
    label: d.label,
    start: d.start.toISOString(),
    end: d.end.toISOString(),
    total: 0,
    by_module: {},
  }));
  const modCounts = new Map<string, number>();
  const actorCounts = new Map<string, number>();
  const actionCounts = new Map<string, number>();
  const sourceCounts = new Map<string, number>();
  const heatCounts = new Map<string, number>();
  const actorModCounts = new Map<string, number>();

  for (const row of rows) {
    const ts = Date.parse(row.at);
    if (!Number.isFinite(ts)) continue;
    const idx = defs.findIndex(d => ts >= d.start.getTime() && ts < d.end.getTime());
    if (idx < 0) continue;
    const mod = actionModulePrefix(row.action);
    buckets[idx].total += 1;
    buckets[idx].by_module[mod] = (buckets[idx].by_module[mod] ?? 0) + 1;
    modCounts.set(mod, (modCounts.get(mod) ?? 0) + 1);
    if (row.actor) {
      actorCounts.set(row.actor, (actorCounts.get(row.actor) ?? 0) + 1);
      const amKey = `${row.actor}\0${mod}`;
      actorModCounts.set(amKey, (actorModCounts.get(amKey) ?? 0) + 1);
    }
    if (row.action) actionCounts.set(row.action, (actionCounts.get(row.action) ?? 0) + 1);
    if (row.source) sourceCounts.set(row.source, (sourceCounts.get(row.source) ?? 0) + 1);
    const d = new Date(ts);
    const dow = (d.getDay() + 6) % 7;
    const hour = d.getHours();
    heatCounts.set(`${dow}:${hour}`, (heatCounts.get(`${dow}:${hour}`) ?? 0) + 1);
  }

  const topActors = topN(actorCounts, 8);
  const topActorSet = new Set(topActors.map(a => a.key));
  const activity_heatmap: AuditHeatCell[] = [];
  for (let dow = 0; dow < 7; dow++) {
    for (let hour = 0; hour < 24; hour++) {
      activity_heatmap.push({ dow, hour, count: heatCounts.get(`${dow}:${hour}`) ?? 0 });
    }
  }
  const actor_module_matrix: AuditActorModuleCell[] = [];
  for (const [k, count] of actorModCounts) {
    const [act, module] = k.split('\0');
    if (topActorSet.has(act)) actor_module_matrix.push({ actor: act, module, count });
  }

  return {
    range,
    total: rows.length,
    truncated: false,
    bucket_unit: unit,
    modules: topN(modCounts, modCounts.size).map(m => m.key),
    buckets,
    actors: topActors,
    actions: topN(actionCounts, 8),
    sources: topN(sourceCounts, 8),
    activity_heatmap,
    actor_module_matrix,
  };
}

export function useAuditSummary(params: { actor: string; action: string; range: AuditRange }) {
  const effectiveRange: AuditSummaryRange = params.range === 'all' ? '30d' : params.range;
  return useQuery({
    queryKey: ['audit', 'summary', effectiveRange, params.actor, params.action],
    queryFn: () => {
      const query = new URLSearchParams({ range: effectiveRange });
      if (params.actor) query.set('actor', params.actor);
      if (params.action) query.set('action', params.action);
      return api<AuditSummary>(`/audit/summary?${query}`);
    },
    placeholderData: keepPreviousData,
    retry: false,
    staleTime: 30_000,
  });
}

export function AuditCharts({
  actor,
  action,
  range,
  rows,
  total,
  onSelectActor,
  onSelectAction,
}: {
  actor: string;
  action: string;
  range: AuditRange;
  rows: AuditRow[];
  total: number;
  onSelectActor: (value: string) => void;
  onSelectAction: (value: string) => void;
}) {
  const { t } = useTranslation('audit');
  const [open, setOpen] = useState(false);
  const effectiveRange: AuditSummaryRange = range === 'all' ? '30d' : range;
  const query = useAuditSummary({ actor, action, range });
  const isNotFound = query.error instanceof ApiError && query.error.status === 404;

  const fallback = useMemo(
    () => (isNotFound ? deriveAuditSummaryFromRows(rows, total, effectiveRange) : null),
    [effectiveRange, isNotFound, rows, total],
  );
  const summary = query.data ?? fallback;

  const dates = useMemo(() => (summary?.buckets ?? []).map(b => shortBucketLabel(b.label)), [summary]);

  const series = useMemo<TrendSeries[]>(() => {
    if (!summary) return [];
    const primary = summary.modules.slice(0, maxVisibleModules);
    const hasOther = summary.modules.length > maxVisibleModules;
    const primarySet = new Set(primary);
    const out: TrendSeries[] = primary.map((mod, idx) => ({
      name: mod,
      type: 'bar',
      stack: 'audit',
      tone: moduleTones[idx % moduleTones.length],
      data: summary.buckets.map(b => b.by_module[mod] ?? 0),
    }));
    if (hasOther) {
      out.push({
        name: t('summary.otherModule'),
        type: 'bar',
        stack: 'audit',
        tone: 'neutral',
        data: summary.buckets.map(b =>
          Object.entries(b.by_module).reduce((sum, [k, v]) => (primarySet.has(k) ? sum : sum + v), 0),
        ),
      });
    }
    return out;
  }, [summary, t]);

  const actorItems = useMemo<HorizontalBarItem[]>(
    () => (summary?.actors ?? []).map(item => ({ key: item.key, label: item.key, value: item.count, tone: 'accent' })),
    [summary],
  );

  const actionItems = useMemo<HorizontalBarItem[]>(
    () =>
      (summary?.actions ?? []).map(item => ({
        key: item.key,
        label: t(`actions.${item.key.replaceAll('.', '_')}`, { defaultValue: item.key }),
        value: item.count,
        tone: 'info',
        detail: `${item.key}: ${formatNumber(item.count)}`,
      })),
    [summary, t],
  );

  const sourceItems = useMemo<HorizontalBarItem[]>(
    () => (summary?.sources ?? []).map(item => ({ key: item.key, label: item.key, value: item.count, tone: 'neutral' })),
    [summary],
  );

  const dayLabels = useMemo(() => weekdayKeys.map(k => t(`summary.weekdays.${k}`)), [t]);

  const activityCells = useMemo<MatrixHeatmapCell[]>(() => {
    const heat = summary?.activity_heatmap ?? [];
    if (!heat.some(c => c.count > 0)) return [];
    return heat.map(c => ({ x: c.hour, y: c.dow, value: c.count }));
  }, [summary?.activity_heatmap]);

  const actorModuleMatrix = useMemo(() => {
    const rows = summary?.actor_module_matrix ?? [];
    if (rows.length === 0) return null;
    const actors = (summary?.actors ?? [])
      .map(a => a.key)
      .filter(actor => rows.some(r => r.actor === actor));
    const yActors = actors.length > 0 ? actors : [...new Set(rows.map(r => r.actor))];
    const modTotals = new Map<string, number>();
    for (const r of rows) modTotals.set(r.module, (modTotals.get(r.module) ?? 0) + r.count);
    const xModules = [...modTotals.entries()].sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0])).slice(0, 8).map(([m]) => m);
    const xIdx = new Map(xModules.map((m, i) => [m, i]));
    const yIdx = new Map(yActors.map((a, i) => [a, i]));
    const cells: MatrixHeatmapCell[] = [];
    for (const r of rows) {
      const xi = xIdx.get(r.module);
      const yi = yIdx.get(r.actor);
      if (xi === undefined || yi === undefined) continue;
      cells.push({ x: xi, y: yi, value: r.count });
    }
    if (cells.length === 0) return null;
    return { xLabels: xModules, yLabels: yActors, cells };
  }, [summary?.actor_module_matrix, summary?.actors]);

  if (isNotFound && !fallback) return null;
  if (query.isError && !summary) return null;
  if (!summary && query.isPending) return null;
  if (!summary || summary.buckets.every(b => b.total === 0)) return null;

  const captionParts: string[] = [];
  if (range === 'all') captionParts.push(t('summary.allUses30d'));
  if (isNotFound && fallback) captionParts.push(t('summary.localFallback'));
  if (summary.truncated) captionParts.push(t('summary.truncated', { total: formatNumber(summary.total) }));

  return (
    <Panel
      title={(
        <span className="flex flex-wrap items-center gap-2">
          <span>{t('summary.title')}</span>
          {captionParts.length > 0 && (
            <span className="text-[11px] font-normal text-dim">{captionParts.join(' · ')}</span>
          )}
        </span>
      )}
      actions={(
        <IconButton
          size="sm"
          label={t(open ? 'summary.collapse' : 'summary.expand')}
          aria-expanded={open}
          onClick={() => setOpen(v => !v)}
        >
          {open ? <ChevronUp size={15} aria-hidden /> : <ChevronDown size={15} aria-hidden />}
        </IconButton>
      )}
    >
      {open && (
        <div className="@container flex flex-col gap-4 px-[var(--panel-gutter)] py-4">
          <TrendComboChart
            sourceKey={`audit-trend-${effectiveRange}-${actor}-${action}`}
            dates={dates}
            series={series}
            height={190}
            ariaLabel={t('summary.histogramTitle')}
            title={t('summary.histogramTitle')}
            emptyText={t('summary.empty')}
          />
          <div className={`grid gap-4 ${sourceItems.length > 0 ? '@3xl:grid-cols-3 @lg:grid-cols-2' : '@lg:grid-cols-2'}`}>
            <HorizontalBarChart
              sourceKey={`audit-actors-${effectiveRange}-${actor}-${action}`}
              items={actorItems}
              ariaLabel={t('summary.topActors')}
              title={t('summary.topActors')}
              hint={t('summary.clickToFilter')}
              onItemClick={onSelectActor}
            />
            <HorizontalBarChart
              sourceKey={`audit-actions-${effectiveRange}-${actor}-${action}`}
              items={actionItems}
              ariaLabel={t('summary.topActions')}
              title={t('summary.topActions')}
              hint={t('summary.clickToFilter')}
              onItemClick={onSelectAction}
            />
            {sourceItems.length > 0 && (
              <HorizontalBarChart
                sourceKey={`audit-sources-${effectiveRange}-${actor}-${action}`}
                items={sourceItems}
                ariaLabel={t('summary.topSources')}
                title={t('summary.topSources')}
              />
            )}
          </div>
          {(activityCells.length > 0 || actorModuleMatrix) && (
            <div className="grid gap-4 border-t border-panel-2 pt-3 @3xl:grid-cols-2">
              {activityCells.length > 0 && (
                <div className={!actorModuleMatrix ? '@3xl:col-span-2' : ''}>
                  <MatrixHeatmapChart
                    sourceKey={`audit-activity-heat-${effectiveRange}-${actor}-${action}`}
                    title={t('summary.activityHeatmap')}
                    ariaLabel={t('summary.activityHeatmap')}
                    xLabels={hourLabels}
                    yLabels={dayLabels}
                    cells={activityCells}
                    mode="continuous"
                    height={240}
                  />
                </div>
              )}
              {actorModuleMatrix && (
                <div className={activityCells.length === 0 ? '@3xl:col-span-2' : ''}>
                  <MatrixHeatmapChart
                    sourceKey={`audit-actor-module-${effectiveRange}-${actor}-${action}`}
                    title={t('summary.actorModuleMatrix')}
                    ariaLabel={t('summary.actorModuleMatrix')}
                    xLabels={actorModuleMatrix.xLabels}
                    yLabels={actorModuleMatrix.yLabels}
                    cells={actorModuleMatrix.cells}
                    mode="continuous"
                    showValues
                    height={Math.max(200, actorModuleMatrix.yLabels.length * 28 + 84)}
                    onCellClick={(_x, y) => {
                      const pickedActor = actorModuleMatrix.yLabels[y];
                      if (pickedActor) onSelectActor(pickedActor);
                    }}
                  />
                </div>
              )}
            </div>
          )}
        </div>
      )}
    </Panel>
  );
}
