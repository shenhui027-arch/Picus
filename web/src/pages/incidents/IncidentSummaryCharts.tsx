import { BarChart3, ChevronDown, ChevronUp } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { dayKey, formatDuration, formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import {
  Button,
  Donut,
  HorizontalBarChart,
  LegendItem,
  MatrixHeatmapChart,
  QuadrantScatterChart,
  Segmented,
  StackBar,
  TrendComboChart,
  type BubblePoint,
  type ChartSegment,
  type HorizontalBarItem,
  type MatrixHeatmapCell,
  type TrendSeries,
} from '../../ui';
import {
  useIncidentSummary,
  type IncidentGroup,
  type IncidentSummary,
  type Severity,
  type SummaryDays,
} from './api';

const dayOptions: SummaryDays[] = [7, 14, 30];
const severityKeys: Severity[] = ['P1', 'P2', 'P3', 'P4'];
const severityTones = { P1: 'bad', P2: 'warn', P3: 'info', P4: 'neutral' } as const;
const hourLabels = Array.from({ length: 24 }, (_, h) => String(h).padStart(2, '0'));
const weekdayKeys = ['mon', 'tue', 'wed', 'thu', 'fri', 'sat', 'sun'] as const;

function shortDay(ymd: string): string {
  return ymd.length >= 10 ? ymd.slice(5) : ymd;
}

function isNotFound(err: unknown): boolean {
  return err instanceof ApiError && err.status === 404;
}

function medianOf(values: number[]): number {
  const sorted = [...values].sort((a, b) => a - b);
  if (sorted.length === 0) return 0;
  const mid = Math.floor(sorted.length / 2);
  return sorted.length % 2 === 0 ? (sorted[mid - 1] + sorted[mid]) / 2 : sorted[mid];
}

function buildLocalDates(days: number, timezone: string | undefined, now = new Date()): string[] {
  const out: string[] = [];
  for (let i = days - 1; i >= 0; i--) {
    const d = new Date(now.getTime() - i * 86_400_000);
    out.push(dayKey(d, timezone));
  }
  return out;
}

/**
 * Derives incident summary stats from loaded fault groups ONLY when every group is present.
 * Returns null when the list is paginated so partial trends are never misrepresented.
 */
export function deriveIncidentSummaryFromGroups(
  groups: IncidentGroup[],
  total: number,
  days: number,
  timezone: string | undefined,
  now = new Date(),
): Pick<IncidentSummary, 'daily' | 'by_status' | 'top_services' | 'total'> | null {
  if (total > groups.length) return null;
  const dates = buildLocalDates(days, timezone, now);
  const byDate = new Map(dates.map(date => [date, { date, p1: 0, p2: 0, p3: 0, p4: 0, mttrSum: 0, mttrCount: 0 }]));
  const byStatus: Record<string, number> = { firing: 0, acknowledged: 0, resolved: 0, closed: 0 };
  const svcMap = new Map<string, { service: string; total: number; p1: number; p2: number; p3: number; p4: number }>();

  for (const group of groups) {
    const members = group.members.length > 0 ? group.members : [];
    for (const m of members) {
      byStatus[m.status] = (byStatus[m.status] ?? 0) + 1;
      const key = dayKey(m.started_at, timezone);
      const bucket = byDate.get(key);
      if (bucket) {
        if (m.severity === 'P1') bucket.p1 += 1;
        else if (m.severity === 'P2') bucket.p2 += 1;
        else if (m.severity === 'P3') bucket.p3 += 1;
        else bucket.p4 += 1;
      }
      if (m.resolved_at) {
        const resKey = dayKey(m.resolved_at, timezone);
        const resBucket = byDate.get(resKey);
        const sec = (Date.parse(m.resolved_at) - Date.parse(m.started_at)) / 1000;
        if (resBucket && Number.isFinite(sec) && sec >= 0) {
          resBucket.mttrSum += sec;
          resBucket.mttrCount += 1;
        }
      }
      if (m.service) {
        const svc = svcMap.get(m.service) ?? { service: m.service, total: 0, p1: 0, p2: 0, p3: 0, p4: 0 };
        svc.total += 1;
        if (m.severity === 'P1') svc.p1 += 1;
        else if (m.severity === 'P2') svc.p2 += 1;
        else if (m.severity === 'P3') svc.p3 += 1;
        else svc.p4 += 1;
        svcMap.set(m.service, svc);
      }
    }
  }

  return {
    total: groups.reduce((s, g) => s + Math.max(g.members.length, 1), 0),
    daily: dates.map(date => {
      const b = byDate.get(date)!;
      return {
        date,
        p1: b.p1,
        p2: b.p2,
        p3: b.p3,
        p4: b.p4,
        avg_mttr_seconds: b.mttrCount > 0 ? b.mttrSum / b.mttrCount : null,
      };
    }),
    by_status: byStatus,
    top_services: [...svcMap.values()].sort((a, b) => b.total - a.total || a.service.localeCompare(b.service)).slice(0, 8),
  };
}

function DaysSwitch({ days, onChange }: { days: SummaryDays; onChange: (d: SummaryDays) => void }) {
  const { t } = useTranslation('incidents');
  return (
    <Segmented
      label={t('charts.incidentsTitle')}
      value={String(days)}
      onChange={v => onChange(Number(v) as SummaryDays)}
      options={dayOptions.map(d => ({ value: String(d), label: t('charts.days', { count: d }) }))}
    />
  );
}

export function IncidentTrendsStrip({
  groups,
  total,
  activeSeverity,
  onSeveritySelect,
  defaultExpanded = false,
}: {
  groups?: IncidentGroup[];
  total: number;
  activeSeverity: string;
  onSeveritySelect: (severity: string) => void;
  defaultExpanded?: boolean;
}) {
  const { t } = useTranslation('incidents');
  const { t: tInv } = useTranslation('investigate');
  const timezone = useTimezone();
  const [days, setDays] = useState<SummaryDays>(14);
  const [expanded, setExpanded] = useState(defaultExpanded);
  const summary = useIncidentSummary(days, true);
  const missingApi = isNotFound(summary.error);

  const fallback = useMemo(() => {
    if (!missingApi || !groups) return null;
    return deriveIncidentSummaryFromGroups(groups, total, days, timezone);
  }, [days, groups, missingApi, timezone, total]);

  const effective = summary.data ?? fallback;
  const dates = useMemo(() => effective?.daily.map(p => shortDay(p.date)) ?? [], [effective]);

  const hasMttr = useMemo(
    () => Boolean(effective?.daily.some(p => p.avg_mttr_seconds !== null && Number.isFinite(p.avg_mttr_seconds))),
    [effective],
  );

  const trendSeries = useMemo<TrendSeries[]>(() => {
    if (!effective) return [];
    const base: TrendSeries[] = [
      { name: 'P1', type: 'bar', aggregate: 'sum', stack: 'sev', tone: 'bad', data: effective.daily.map(p => p.p1) },
      { name: 'P2', type: 'bar', aggregate: 'sum', stack: 'sev', tone: 'warn', data: effective.daily.map(p => p.p2) },
      { name: 'P3', type: 'bar', aggregate: 'sum', stack: 'sev', tone: 'info', data: effective.daily.map(p => p.p3) },
      { name: 'P4', type: 'bar', aggregate: 'sum', stack: 'sev', tone: 'neutral', data: effective.daily.map(p => p.p4) },
    ];
    if (hasMttr) {
      base.push({
        name: t('charts.mttr'),
        type: 'line',
        yAxisIndex: 1,
        tone: 'accent',
        data: effective.daily.map(p => (p.avg_mttr_seconds === null ? null : Number((p.avg_mttr_seconds / 60).toFixed(1)))),
        showSymbol: effective.daily.length <= 14,
      });
    }
    return base;
  }, [effective, hasMttr, t]);

  const statusSegments = useMemo<ChartSegment[]>(() => {
    const map = effective?.by_status ?? {};
    return [
      { label: t('status.firing'), value: map.firing ?? 0, tone: 'bad' },
      { label: t('status.acknowledged'), value: map.acknowledged ?? 0, tone: 'warn' },
      { label: t('status.resolved'), value: map.resolved ?? 0, tone: 'ok' },
      { label: t('status.closed'), value: map.closed ?? 0, tone: 'neutral' },
    ];
  }, [effective?.by_status, t]);

  const invSegments = useMemo<ChartSegment[]>(() => {
    const map = summary.data?.by_investigation_status ?? {};
    const ordered: [string, ChartSegment['tone']][] = [
      ['confirmed', 'ok'],
      ['awaiting_review', 'accent'],
      ['investigating', 'info'],
      ['queued', 'info'],
      ['inconclusive', 'warn'],
      ['failed', 'bad'],
      ['rejected', 'neutral'],
      ['none', 'neutral'],
    ];
    return ordered
      .map(([key, tone]) => ({
        label: key === 'none' ? t('charts.invNone') : tInv(`status.${key}`, { defaultValue: key }),
        value: map[key] ?? 0,
        tone,
      }))
      .filter(seg => seg.value > 0);
  }, [summary.data?.by_investigation_status, t, tInv]);

  const serviceItems = useMemo(
    () =>
      (effective?.top_services ?? []).map(svc => ({
        key: svc.service,
        label: svc.service,
        values: [svc.p1, svc.p2, svc.p3, svc.p4],
        detail: `${svc.total} · P1 ${svc.p1} / P2 ${svc.p2} / P3 ${svc.p3} / P4 ${svc.p4}`,
      })),
    [effective?.top_services],
  );

  const counts = summary.data?.funnel;
  const showCounts = counts && (counts.generations > 0 || counts.incidents > 0 || counts.cycles > 0);
  const alertCounts: HorizontalBarItem[] = counts ? [
    { key: 'generations', label: t('charts.funnel.generations'), value: counts.generations, tone: 'neutral' },
    { key: 'cycles', label: t('charts.funnel.cycles'), value: counts.cycles, tone: 'warn' },
    { key: 'fault_groups', label: t('charts.funnel.faultGroups'), value: counts.fault_groups, tone: 'info' },
  ] : [];
  const coverage: HorizontalBarItem[] = counts ? [
    { key: 'incidents', label: t('charts.funnel.incidents'), value: counts.incidents, tone: 'info' },
    { key: 'investigated', label: t('charts.funnel.investigated'), value: counts.investigated, tone: 'accent' },
    { key: 'human_confirmed', label: t('charts.funnel.humanConfirmed'), value: counts.human_confirmed, tone: 'ok' },
    { key: 'postmortems', label: t('charts.funnel.postmortems'), value: counts.postmortems, tone: 'ok' },
  ] : [];

  if (summary.isPending && !summary.data) {
    return <div role="status" aria-label={t('charts.incidentsTitle')} className="ui-skeleton h-[32px] rounded-md" />;
  }
  if (summary.isError && !missingApi && !summary.data) return null;
  // Hide empty fallback notice when the list is paginated on an older backend without summary data.
  if (missingApi && !fallback) return null;

  const statusTotal = statusSegments.reduce((s, x) => s + x.value, 0);
  const resolvedCount = summary.data?.resolved_total ?? effective?.by_status?.resolved ?? 0;
  const mttrMinutes =
    summary.data?.avg_mttr_seconds !== null && summary.data?.avg_mttr_seconds !== undefined
      ? Number((summary.data.avg_mttr_seconds / 60).toFixed(1))
      : null;

  return (
    <section className={expanded ? 'rounded-[var(--radius-panel)] border border-line bg-panel px-4 py-2.5' : 'px-1 py-0.5'}>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5">
        <span className="text-xs font-medium text-muted">{t('charts.incidentsTitle')}</span>
        {effective && (
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted tabular-nums">
            <span>
              {t('charts.summaryTotal')} <strong className="font-semibold text-fg">{formatNumber(effective.total)}</strong>
            </span>
            <span>
              {t('status.resolved')} <strong className="font-semibold text-ok">{formatNumber(resolvedCount)}</strong>
            </span>
            {mttrMinutes !== null && (
              <span>
                {t('charts.mttrShort')} <strong className="font-semibold text-fg">{mttrMinutes}m</strong>
              </span>
            )}
            {missingApi && fallback && <span className="text-dim">{t('charts.fallback')}</span>}
          </div>
        )}
        <div className="ml-auto flex shrink-0 items-center gap-2">
          {expanded && <DaysSwitch days={days} onChange={setDays} />}
          <Button
            size="sm"
            variant="ghost"
            aria-expanded={expanded}
            onClick={() => setExpanded(v => !v)}
          >
            <BarChart3 size={14} aria-hidden />
            <span>{t(expanded ? 'charts.collapse' : 'charts.expand')}</span>
            {expanded ? <ChevronUp size={14} aria-hidden /> : <ChevronDown size={14} aria-hidden />}
          </Button>
        </div>
      </div>

      {expanded && effective && (
        <div className="mt-3 space-y-4 border-t border-panel-2 pt-3">
          <div className={invSegments.length > 0 ? 'grid items-center gap-4 border-b border-panel-2 pb-3 @[760px]:grid-cols-[minmax(0,1fr)_minmax(0,1fr)]' : 'flex flex-wrap items-center gap-4 border-b border-panel-2 pb-3'}>
            <div className="flex min-w-0 items-center gap-3">
              <Donut segments={statusSegments} size={56} thickness={7} center={statusTotal} />
              <div className="min-w-0 flex-1 space-y-1">
                <div className="text-xs font-medium text-muted">{t('charts.byStatus')}</div>
                <div className="flex flex-wrap gap-x-3 gap-y-1">
                  {statusSegments.filter(s => s.value > 0).map(seg => (
                    <LegendItem key={seg.label} segment={seg} />
                  ))}
                </div>
              </div>
            </div>
            {invSegments.length > 0 && (
              <div className="min-w-0 space-y-1.5">
                <div className="text-xs font-medium text-muted">{t('charts.byInvestigation')}</div>
                <StackBar subject={t('charts.byInvestigation')} segments={invSegments} />
                <div className="flex flex-wrap gap-x-3 gap-y-1">
                  {invSegments.map(seg => (
                    <LegendItem key={seg.label} segment={seg} />
                  ))}
                </div>
              </div>
            )}
          </div>
          <div className={serviceItems.length > 0 ? 'grid gap-4 @[900px]:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]' : 'grid gap-4'}>
            <div className="min-w-0">
              <TrendComboChart
                sourceKey={`incidents-summary-${days}`}
                ariaLabel={t('charts.incidentsTitle')}
                dates={dates}
                series={trendSeries}
                height={220}
                yAxis={hasMttr ? [{ minInterval: 1 }, { name: 'min', minInterval: 1 }] : [{ minInterval: 1 }]}
                emptyText={t('charts.empty')}
                onPointClick={(_date, _idx, seriesIndex) => {
                  const sev = severityKeys[seriesIndex];
                  if (sev) onSeveritySelect(activeSeverity === sev ? '' : sev);
                }}
              />
            </div>
            {serviceItems.length > 0 && (
              <div className="min-w-0">
                <HorizontalBarChart
                  sourceKey={`incidents-services-${days}`}
                  ariaLabel={t('charts.topServices')}
                  title={t('charts.topServices')}
                  items={serviceItems}
                  stackedSeries={severityKeys.map(k => ({ name: k, tone: severityTones[k] }))}
                  height={220}
                />
              </div>
            )}
          </div>

          {showCounts && (
            <div className="@container border-t border-panel-2 pt-3">
              <div className="grid min-w-0 gap-4 @[720px]:grid-cols-2">
                <HorizontalBarChart
                  sourceKey={`incidents-counts-${days}`}
                  title={t('charts.funnel.title')}
                  ariaLabel={t('charts.funnel.title')}
                  items={alertCounts}
                  height={150}
                />
                <HorizontalBarChart
                  sourceKey={`incidents-coverage-${days}`}
                  title={t('charts.funnel.coverage')}
                  ariaLabel={t('charts.funnel.coverage')}
                  items={coverage}
                  height={150}
                />
              </div>
            </div>
          )}
        </div>
      )}
    </section>
  );
}

export function AlertStormStrip({ defaultExpanded = false }: { defaultExpanded?: boolean } = {}) {
  const { t } = useTranslation('incidents');
  const [days, setDays] = useState<SummaryDays>(14);
  const [expanded, setExpanded] = useState(defaultExpanded);
  const summary = useIncidentSummary(days, true);
  const missingApi = isNotFound(summary.error);

  const dates = useMemo(() => summary.data?.alerts_daily.map(p => shortDay(p.date)) ?? [], [summary.data]);
  const totals = useMemo(() => {
    const list = summary.data?.alerts_daily ?? [];
    return {
      triggered: list.reduce((s, p) => s + p.triggered, 0),
      suppressed: list.reduce((s, p) => s + p.suppressed, 0),
      cycles: list.reduce((s, p) => s + p.cycles, 0),
    };
  }, [summary.data]);

  const stormSeries = useMemo<TrendSeries[]>(() => {
    if (!summary.data) return [];
    return [
      { name: t('charts.triggered'), type: 'bar', aggregate: 'sum', tone: 'warn', data: summary.data.alerts_daily.map(p => p.triggered) },
      { name: t('charts.suppressed'), type: 'bar', aggregate: 'sum', tone: 'neutral', data: summary.data.alerts_daily.map(p => p.suppressed) },
      {
        name: t('charts.cycles'),
        type: 'line',
        aggregate: 'sum',
        yAxisIndex: 1,
        tone: 'accent',
        data: summary.data.alerts_daily.map(p => p.cycles),
        showSymbol: summary.data.alerts_daily.length <= 14,
      },
    ];
  }, [summary.data, t]);

  const ruleItems = useMemo(
    () =>
      (summary.data?.top_rules ?? []).map(r => ({
        key: r.rule,
        label: r.rule,
        values: [r.triggers, r.suppressed],
        detail: `${r.incidents} ${t('charts.incidentsUnit')} · ${r.triggers} ${t('charts.triggersUnit')} · ${t('charts.suppressed')} ${r.suppressed}`,
      })),
    [summary.data?.top_rules, t],
  );

  const heatmapCells = useMemo<MatrixHeatmapCell[]>(() => {
    const list = summary.data?.storm_heatmap ?? [];
    if (!list.some(c => c.count > 0)) return [];
    return list.map(c => ({ x: c.hour, y: c.dow, value: c.count }));
  }, [summary.data?.storm_heatmap]);

  const dayLabels = useMemo(() => weekdayKeys.map(k => t(`charts.weekdays.${k}`)), [t]);

  const flappingPoints = useMemo<BubblePoint[]>(() => {
    const rows = summary.data?.flapping_rules ?? [];
    return rows.map(r => ({
      key: r.rule,
      label: r.rule,
      x: Number(r.avg_trigger_count.toFixed(2)),
      y: Number((r.suppressed_ratio * 100).toFixed(1)),
      size: Math.max(1, r.incident_count),
      tone: r.avg_trigger_count >= 3 && r.suppressed_ratio < 0.3 ? 'bad' : r.suppressed_ratio >= 0.5 ? 'info' : 'warn',
      detail: t('charts.flappingDetail', {
        avg: r.avg_trigger_count.toFixed(1),
        ratio: `${(r.suppressed_ratio * 100).toFixed(0)}%`,
        count: r.incident_count,
      }),
    }));
  }, [summary.data?.flapping_rules, t]);

  const flappingThresholds = useMemo(() => {
    if (flappingPoints.length === 0) return { x: 2, y: 50 };
    return {
      x: Math.max(1.5, Number(medianOf(flappingPoints.map(p => p.x)).toFixed(1))),
      y: 50,
    };
  }, [flappingPoints]);

  const shadowItems = useMemo(
    () =>
      (summary.data?.shadow_rules ?? []).map(r => ({
        key: r.rule,
        label: r.rule,
        value: r.firings,
        tone: 'info' as const,
        detail: r.median_duration_seconds !== null
          ? t('charts.shadowDetail', { firings: formatNumber(r.firings), duration: formatDuration(r.median_duration_seconds * 1000) })
          : t('charts.shadowDetailNoDuration', { firings: formatNumber(r.firings) }),
      })),
    [summary.data?.shadow_rules, t],
  );

  if (summary.isPending && !summary.data) {
    return <div role="status" aria-label={t('charts.alertsTitle')} className="ui-skeleton h-[32px] rounded-md" />;
  }
  if (summary.isError || missingApi || !summary.data) return null;

  const extraCount = (heatmapCells.length > 0 ? 1 : 0) + (flappingPoints.length > 0 ? 1 : 0) + (shadowItems.length > 0 ? 1 : 0);
  const hasExtraAnalytics = extraCount > 0;

  return (
    <section className={expanded ? 'rounded-[var(--radius-panel)] border border-line bg-panel px-4 py-2.5' : 'px-1 py-0.5'}>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5">
        <span className="text-xs font-medium text-muted">{t('charts.alertsTitle')}</span>
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted tabular-nums">
          <span>
            {t('charts.triggered')} <strong className="font-semibold text-warn">{formatNumber(totals.triggered)}</strong>
          </span>
          <span>
            {t('charts.suppressed')} <strong className="font-semibold text-fg">{formatNumber(totals.suppressed)}</strong>
          </span>
          <span>
            {t('charts.cycles')} <strong className="font-semibold text-accent-fg">{formatNumber(totals.cycles)}</strong>
          </span>
        </div>
        <div className="ml-auto flex shrink-0 items-center gap-2">
          {expanded && <DaysSwitch days={days} onChange={setDays} />}
          <Button
            size="sm"
            variant="ghost"
            aria-expanded={expanded}
            onClick={() => setExpanded(v => !v)}
          >
            <BarChart3 size={14} aria-hidden />
            <span>{t(expanded ? 'charts.collapse' : 'charts.expand')}</span>
            {expanded ? <ChevronUp size={14} aria-hidden /> : <ChevronDown size={14} aria-hidden />}
          </Button>
        </div>
      </div>

      {expanded && (
        <div className="mt-3 space-y-4 border-t border-panel-2 pt-3">
          <div className="grid gap-4 @[900px]:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
            <TrendComboChart
              sourceKey={`alerts-storm-${days}`}
              ariaLabel={t('charts.alertsTitle')}
              dates={dates}
              series={stormSeries}
              height={220}
              yAxis={[{ minInterval: 1 }, { minInterval: 1 }]}
              emptyText={t('charts.empty')}
            />
            <HorizontalBarChart
              sourceKey={`alerts-rules-${days}`}
              ariaLabel={t('charts.topRules')}
              title={t('charts.topRules')}
              items={ruleItems}
              stackedSeries={[
                { name: t('charts.triggered'), tone: 'warn' },
                { name: t('charts.suppressed'), tone: 'neutral' },
              ]}
              height={220}
              emptyText={t('charts.empty')}
            />
          </div>

          {hasExtraAnalytics && (
            <div className={extraCount >= 2 ? 'grid gap-4 border-t border-panel-2 pt-3 @[960px]:grid-cols-2' : 'grid gap-4 border-t border-panel-2 pt-3'}>
              {heatmapCells.length > 0 && (
                <div className="min-w-0">
                  <MatrixHeatmapChart
                    sourceKey={`alerts-heatmap-${days}`}
                    title={t('charts.stormHeatmap')}
                    ariaLabel={t('charts.stormHeatmap')}
                    xLabels={hourLabels}
                    yLabels={dayLabels}
                    cells={heatmapCells}
                    mode="continuous"
                    height={250}
                  />
                </div>
              )}
              {flappingPoints.length > 0 && (
                <div className="min-w-0">
                  <QuadrantScatterChart
                    sourceKey={`alerts-flapping-${days}`}
                    title={t('charts.flappingQuadrant')}
                    ariaLabel={t('charts.flappingQuadrant')}
                    points={flappingPoints}
                    xName={t('charts.avgTriggers')}
                    yName={t('charts.suppressedPct')}
                    xThreshold={flappingThresholds.x}
                    yThreshold={flappingThresholds.y}
                    yFormat={v => `${Math.round(v)}%`}
                    quadrantLabels={{
                      topRight: t('charts.quadrant.noisySuppressed'),
                      topLeft: t('charts.quadrant.stableSuppressed'),
                      bottomRight: t('charts.quadrant.noisyUnsuppressed'),
                      bottomLeft: t('charts.quadrant.normal'),
                    }}
                    quadrantTones={{ topRight: 'info', topLeft: 'neutral', bottomRight: 'bad', bottomLeft: 'ok' }}
                    height={250}
                  />
                </div>
              )}
              {shadowItems.length > 0 && (
                <div className={extraCount === 3 ? 'min-w-0 @[960px]:col-span-2' : 'min-w-0'}>
                  <HorizontalBarChart
                    sourceKey={`alerts-shadow-${days}`}
                    title={t('charts.shadowRules')}
                    ariaLabel={t('charts.shadowRules')}
                    items={shadowItems}
                    height={extraCount === 2 ? 250 : Math.max(150, Math.min(260, shadowItems.length * 28 + 36))}
                  />
                </div>
              )}
            </div>
          )}
        </div>
      )}
    </section>
  );
}
