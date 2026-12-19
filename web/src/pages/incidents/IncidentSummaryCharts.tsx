import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { dayKey } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import {
  Donut,
  HorizontalBarChart,
  InteractiveChartFrame,
  LegendItem,
  Segmented,
  StackBar,
  TrendComboChart,
  type ChartSegment,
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

function shortDay(ymd: string): string {
  return ymd.length >= 10 ? ymd.slice(5) : ymd;
}

function isNotFound(err: unknown): boolean {
  return err instanceof ApiError && err.status === 404;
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
}: {
  groups?: IncidentGroup[];
  total: number;
  activeSeverity: string;
  onSeveritySelect: (severity: string) => void;
}) {
  const { t } = useTranslation('incidents');
  const { t: tInv } = useTranslation('investigate');
  const timezone = useTimezone();
  const [days, setDays] = useState<SummaryDays>(14);
  const summary = useIncidentSummary(days, true);
  const missingApi = isNotFound(summary.error);

  const fallback = useMemo(() => {
    if (!missingApi || !groups) return null;
    return deriveIncidentSummaryFromGroups(groups, total, days, timezone);
  }, [days, groups, missingApi, timezone, total]);

  const effective = summary.data ?? fallback;
  const dates = useMemo(() => effective?.daily.map(p => shortDay(p.date)) ?? [], [effective]);

  const trendSeries = useMemo<TrendSeries[]>(() => {
    if (!effective) return [];
    return [
      { name: 'P1', type: 'bar', stack: 'sev', tone: 'bad', data: effective.daily.map(p => p.p1) },
      { name: 'P2', type: 'bar', stack: 'sev', tone: 'warn', data: effective.daily.map(p => p.p2) },
      { name: 'P3', type: 'bar', stack: 'sev', tone: 'info', data: effective.daily.map(p => p.p3) },
      { name: 'P4', type: 'bar', stack: 'sev', tone: 'neutral', data: effective.daily.map(p => p.p4) },
      {
        name: t('charts.mttr'),
        type: 'line',
        yAxisIndex: 1,
        tone: 'accent',
        data: effective.daily.map(p => (p.avg_mttr_seconds === null ? null : Number((p.avg_mttr_seconds / 60).toFixed(1)))),
        showSymbol: effective.daily.length <= 14,
      },
    ];
  }, [effective, t]);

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

  // Silent when initial request is pending with no data yet, or on non-404 errors (list stays primary).
  if (summary.isPending || (summary.isError && !missingApi)) return null;

  const statusTotal = statusSegments.reduce((s, x) => s + x.value, 0);

  return (
    <div className="border-b border-line bg-panel px-4 py-3">
      <InteractiveChartFrame
        title={t('charts.incidentsTitle')}
        collapsible
        showTableToggle={false}
        extra={<DaysSwitch days={days} onChange={setDays} />}
      >
        {missingApi && !fallback ? (
          <p className="m-0 py-2 text-xs text-muted">{t('charts.unavailable')}</p>
        ) : effective ? (
          <div className="space-y-3">
            {missingApi && fallback && (
              <p className="m-0 text-xs text-muted">{t('charts.fallback')}</p>
            )}
            <div className="grid gap-4 @[900px]:grid-cols-[minmax(0,1.6fr)_minmax(0,1fr)]">
              <div className="min-w-0">
                <TrendComboChart
                  sourceKey={`incidents-summary-${days}`}
                  ariaLabel={t('charts.incidentsTitle')}
                  dates={dates}
                  series={trendSeries}
                  height={210}
                  yAxis={[{ minInterval: 1 }, { name: 'min', minInterval: 1 }]}
                  emptyText={t('charts.empty')}
                  onPointClick={(_date, _idx, seriesIndex) => {
                    const sev = severityKeys[seriesIndex];
                    if (sev) onSeveritySelect(activeSeverity === sev ? '' : sev);
                  }}
                />
              </div>
              <div className="flex min-w-0 flex-col gap-3">
                <div className="flex items-center gap-3">
                  <Donut segments={statusSegments} size={60} thickness={7} center={statusTotal} />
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
                  <div className="space-y-1.5">
                    <div className="text-xs font-medium text-muted">{t('charts.byInvestigation')}</div>
                    <StackBar subject={t('charts.byInvestigation')} segments={invSegments} />
                    <div className="flex flex-wrap gap-x-3 gap-y-1">
                      {invSegments.map(seg => (
                        <LegendItem key={seg.label} segment={seg} />
                      ))}
                    </div>
                  </div>
                )}
                {serviceItems.length > 0 && (
                  <HorizontalBarChart
                    sourceKey={`incidents-services-${days}`}
                    ariaLabel={t('charts.topServices')}
                    title={t('charts.topServices')}
                    items={serviceItems}
                    stackedSeries={severityKeys.map(k => ({ name: k, tone: severityTones[k] }))}
                    height={Math.max(150, Math.min(240, serviceItems.length * 26 + 44))}
                  />
                )}
              </div>
            </div>
          </div>
        ) : null}
      </InteractiveChartFrame>
    </div>
  );
}

export function AlertStormStrip() {
  const { t } = useTranslation('incidents');
  const [days, setDays] = useState<SummaryDays>(14);
  const summary = useIncidentSummary(days, true);
  const missingApi = isNotFound(summary.error);

  const dates = useMemo(() => summary.data?.alerts_daily.map(p => shortDay(p.date)) ?? [], [summary.data]);
  const stormSeries = useMemo<TrendSeries[]>(() => {
    if (!summary.data) return [];
    return [
      { name: t('charts.triggered'), type: 'bar', tone: 'warn', data: summary.data.alerts_daily.map(p => p.triggered) },
      { name: t('charts.suppressed'), type: 'bar', tone: 'neutral', data: summary.data.alerts_daily.map(p => p.suppressed) },
      {
        name: t('charts.cycles'),
        type: 'line',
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

  if (summary.isPending || (summary.isError && !missingApi)) return null;

  return (
    <div className="border-b border-line bg-panel px-4 py-3">
      <InteractiveChartFrame
        title={t('charts.alertsTitle')}
        collapsible
        showTableToggle={false}
        extra={<DaysSwitch days={days} onChange={setDays} />}
      >
        {missingApi ? (
          <p className="m-0 py-2 text-xs text-muted">{t('charts.unavailable')}</p>
        ) : summary.data ? (
          <div className="grid gap-4 @[900px]:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
            <TrendComboChart
              sourceKey={`alerts-storm-${days}`}
              ariaLabel={t('charts.alertsTitle')}
              dates={dates}
              series={stormSeries}
              height={210}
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
              emptyText={t('charts.empty')}
            />
          </div>
        ) : null}
      </InteractiveChartFrame>
    </div>
  );
}
