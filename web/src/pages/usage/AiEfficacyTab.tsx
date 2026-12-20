import { ArrowRight } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatNumber } from '../../lib/format';
import {
  Button, ChartSkeleton, Donut, EmptyState, HorizontalBarChart, HScrollStrip,
  KpiSparkCard, LegendItem, Panel, QuadrantScatterChart, Table, TableScroll,
  TBody, Td, Th, THead, Tr, TrendComboChart,
  type BubblePoint, type ChartSegment, type HorizontalBarItem, type Tone, type TrendAxisOption, type TrendSeries,
} from '../../ui';
import {
  formatCompactTokens, formatMs, formatPct, medianOf, shortDateLabel,
  useInvestigationAnalytics, type AiAnalyticsDays,
} from './api';

const RCA_TONE: Record<string, Tone> = {
  top: 'ok',
  lower: 'info',
  outside: 'bad',
  no_candidates: 'warn',
  uncompared: 'neutral',
};

const RUN_STATUS_TONE: Record<string, Tone> = {
  confirmed: 'ok',
  awaiting_review: 'info',
  inconclusive: 'warn',
  rejected: 'bad',
  failed: 'bad',
  investigating: 'accent',
};

export function AiEfficacyTab({ days, tz, clampedFrom90 }: { days: AiAnalyticsDays; tz: string; clampedFrom90: boolean }) {
  const { t } = useTranslation('usage');
  const navigate = useNavigate();
  const analytics = useInvestigationAnalytics(days, tz);
  const data = analytics.data;
  const totals = data?.totals;

  const scatter = useMemo(() => {
    const raw = data?.scatter_runs ?? [];
    const drillByKey = new Map<string, string>();
    const points: BubblePoint[] = raw.map(r => {
      const key = String(r.report_id);
      if (r.drill_url && r.incident_id) drillByKey.set(key, `/incidents/${r.incident_id}?report=${r.report_id}#investigation`);
      return {
        key,
        label: `#${r.report_id} · ${r.model_name || '—'}`,
        x: r.steps,
        y: Math.round(r.duration_ms / 100) / 10,
        size: Math.max(1, r.total_tokens),
        tone: RUN_STATUS_TONE[r.status] ?? 'neutral',
        detail: `${formatCompactTokens(r.total_tokens)} · ${r.tool_calls} ${t('ai.toolsUnit')} · ${t(`ai.rca.${r.rca_agreement || 'uncompared'}`)}`,
      };
    });
    return {
      points,
      drillByKey,
      xThreshold: points.length >= 2 ? Math.round(medianOf(points.map(p => p.x)) * 10) / 10 : 5,
      yThreshold: points.length >= 2 ? Math.round(medianOf(points.map(p => p.y)) * 10) / 10 : 30,
    };
  }, [data, t]);

  const contextDates = useMemo(() => (data?.context_parts_daily ?? []).map(p => shortDateLabel(p.date)), [data]);
  const { contextSeries, contextUnit } = useMemo<{ contextSeries: TrendSeries[]; contextUnit: string }>(() => {
    const rows = data?.context_parts_daily ?? [];
    const maxCtxBytes = rows.reduce(
      (max, r) => Math.max(max, r.system + r.tools + r.prefetch + r.history + r.tool_results + r.thinking),
      0,
    );
    const unit = maxCtxBytes >= 1024 * 1024 ? 'MB' : maxCtxBytes >= 1024 ? 'KB' : 'B';
    const div = unit === 'MB' ? 1024 * 1024 : unit === 'KB' ? 1024 : 1;
    const scale = (v: number) => (unit === 'MB' ? Math.round((v / div) * 100) / 100 : unit === 'KB' ? Math.round((v / div) * 10) / 10 : Math.round(v));
    return {
      contextUnit: unit,
      contextSeries: [
        { name: t('ai.context.system'), type: 'bar', aggregate: 'values', stack: 'ctx', tone: 'neutral', data: rows.map(r => r.sample_runs ? scale(r.system) : null) },
        { name: t('ai.context.tools'), type: 'bar', aggregate: 'values', stack: 'ctx', tone: 'info', data: rows.map(r => r.sample_runs ? scale(r.tools) : null) },
        { name: t('ai.context.prefetch'), type: 'bar', aggregate: 'values', stack: 'ctx', tone: 'accent', data: rows.map(r => r.sample_runs ? scale(r.prefetch) : null) },
        { name: t('ai.context.history'), type: 'bar', aggregate: 'values', stack: 'ctx', tone: 'warn', data: rows.map(r => r.sample_runs ? scale(r.history) : null) },
        { name: t('ai.context.toolResults'), type: 'bar', aggregate: 'values', stack: 'ctx', tone: 'ok', data: rows.map(r => r.sample_runs ? scale(r.tool_results) : null) },
        { name: t('ai.context.thinking'), type: 'bar', aggregate: 'values', stack: 'ctx', tone: 'bad', data: rows.map(r => r.sample_runs ? scale(r.thinking) : null) },
      ],
    };
  }, [data, t]);

  const toolItems = useMemo<HorizontalBarItem[]>(() => (
    (data?.top_tools ?? []).map(tl => ({
      key: tl.tool,
      label: tl.tool,
      value: tl.calls,
      tone: (tl.error_rate ?? 0) >= 0.2 ? 'bad' : Math.max(tl.denied_rate ?? 0, tl.truncated_rate ?? 0) >= 0.2 ? 'warn' : 'accent',
      detail: `${formatNumber(tl.calls)} ${t('units.calls')} · P95 ${formatMs(tl.p95_ms)} · ${t('ai.tools.errorRate')} ${formatPct(tl.error_rate)} · ${t('ai.tools.deniedRate')} ${formatPct(tl.denied_rate)} · ${t('ai.tools.truncatedRate')} ${formatPct(tl.truncated_rate)}`,
    }))
  ), [data, t]);

  const rcaSegments = useMemo<ChartSegment[]>(() => (
    (data?.rca_agreement ?? []).map(item => ({
      label: t(`ai.rca.${item.agreement}`, { defaultValue: item.agreement }),
      value: item.count,
      tone: RCA_TONE[item.agreement] ?? 'neutral',
    }))
  ), [data, t]);

  const feedbackDates = useMemo(() => (data?.feedback_daily ?? []).map(p => shortDateLabel(p.date)), [data]);
  const contextYAxis = useMemo<[TrendAxisOption]>(() => [{ name: contextUnit, minInterval: 1, formatLabel: v => `${v} ${contextUnit}` }], [contextUnit]);
  const feedbackYAxis = useMemo<[TrendAxisOption]>(() => [{ name: t('metrics.countAxis'), minInterval: 1 }], [t]);
  const feedbackSeries = useMemo<TrendSeries[]>(() => {
    const rows = data?.feedback_daily ?? [];
    return [
      { name: t('ai.feedback.useful'), type: 'bar', aggregate: 'sum', stack: 'fb', tone: 'ok', data: rows.map(r => r.useful) },
      { name: t('ai.feedback.notUseful'), type: 'bar', aggregate: 'sum', stack: 'fb', tone: 'bad', data: rows.map(r => r.not_useful) },
    ];
  }, [data, t]);

  if (analytics.isError && !data) {
    const missingApi = analytics.error instanceof ApiError && analytics.error.status === 404;
    return (
      <Panel>
        <EmptyState
          tone={missingApi ? undefined : 'bad'}
          title={missingApi ? t('apiUnavailableTitle') : t('ai.failed')}
          action={<Button size="sm" onClick={() => void analytics.refetch()}>{t('retry')}</Button>}
        >
          {missingApi ? t('apiUnavailableBody') : analytics.error.message}
        </EmptyState>
      </Panel>
    );
  }

  const mttr = data?.mttr_comparison;
  const kpiCards = (
    <>
      <KpiSparkCard
        loading={analytics.isPending}
        label={t('ai.kpi.confirmRate')}
        value={totals?.confirm_rate != null ? totals.confirm_rate * 100 : null}
        unit="%"
        formatValue={v => v.toFixed(1).replace(/\.0$/, '')}
        visual={{ kind: 'bar', ratio: totals?.confirm_rate ?? null, tone: 'ok' }}
        footnote={totals ? `${formatNumber(totals.confirmed)} / ${formatNumber(totals.confirmed + totals.rejected)}` : undefined}
      />
      <KpiSparkCard
        loading={analytics.isPending}
        label={t('ai.kpi.limitFailRate')}
        value={totals?.limit_or_fail_rate != null ? totals.limit_or_fail_rate * 100 : null}
        unit="%"
        formatValue={v => v.toFixed(1).replace(/\.0$/, '')}
        visual={{
          kind: 'bar',
          ratio: totals?.limit_or_fail_rate ?? null,
          tone: (totals?.limit_or_fail_rate ?? 0) === 0 ? 'ok' : (totals?.limit_or_fail_rate ?? 0) > 0.15 ? 'bad' : 'warn',
        }}
        footnote={totals ? `${t('ai.kpi.failedCount', { count: totals.failed })} · ${t('ai.kpi.limitCount', { count: totals.limit_hits })}` : undefined}
      />
      <KpiSparkCard
        loading={analytics.isPending}
        label={t('ai.kpi.rcaTopRate')}
        value={totals?.rca_top_rate != null ? totals.rca_top_rate * 100 : null}
        unit="%"
        formatValue={v => v.toFixed(1).replace(/\.0$/, '')}
        visual={{ kind: 'bar', ratio: totals?.rca_top_rate ?? null, tone: 'accent' }}
        footnote={totals ? `${formatNumber(totals.rca_top_count)} / ${formatNumber(totals.rca_compared)}` : undefined}
      />
      <KpiSparkCard
        loading={analytics.isPending}
        label={t('ai.kpi.feedbackUseful')}
        visual={{ kind: 'bar', ratio: totals?.feedback_useful_rate ?? null, tone: 'accent' }}
        value={totals?.feedback_useful_rate != null ? totals.feedback_useful_rate * 100 : null}
        unit="%"
        formatValue={v => v.toFixed(1).replace(/\.0$/, '')}
        footnote={totals ? (
          <Link to="/settings/site-notes" className="inline-flex items-center gap-1 text-accent-fg hover:underline">
            <span>{t('ai.kpi.pendingNotes', { count: totals.pending_site_notes })}</span>
            <ArrowRight size={12} aria-hidden />
          </Link>
        ) : undefined}
      />
      <KpiSparkCard
        loading={analytics.isPending}
        label={t('ai.kpi.duration')}
        value={totals ? formatMs(totals.p50_duration_ms) : null}
        footnote={totals ? `P95 ${formatMs(totals.p95_duration_ms)} · ${t('ai.kpi.avgSteps', { value: totals.avg_steps != null ? totals.avg_steps.toFixed(1) : '—' })}` : undefined}
      />
      <KpiSparkCard
        loading={analytics.isPending}
        className="[&_.tabular-nums]:whitespace-normal"
        label={t('ai.kpi.mttr')}
        value={mttr ? `${formatMs(mttr.with_ai_avg_ms)} / ${formatMs(mttr.without_ai_avg_ms)}` : null}
        footnote={mttr ? (
          <span className="flex flex-col gap-0.5">
            <span>P95 {formatMs(mttr.with_ai_p95_ms)} / {formatMs(mttr.without_ai_p95_ms)}</span>
            <span>{t('ai.kpi.mttrNote', { withCount: mttr.with_ai_count, withoutCount: mttr.without_ai_count })}</span>
          </span>
        ) : undefined}
      />
    </>
  );

  const zeroAi =
    totals !== undefined &&
    totals.total_reports === 0 &&
    !mttr?.without_ai_count && !mttr?.with_ai_count &&
    (data?.top_tools.length ?? 0) === 0 &&
    (data?.scatter_runs.length ?? 0) === 0 &&
    rcaSegments.length === 0 &&
    (data?.feedback_daily.every(d => d.useful === 0 && d.not_useful === 0) ?? true);
  if (!analytics.isPending && zeroAi) {
    return (
      <Panel>
        <EmptyState title={t('ai.empty')} />
      </Panel>
    );
  }

  const toolsHeight = Math.max(150, Math.min(340, toolItems.length * 28 + 24));

  return (
    <div className="@container/usage flex min-w-0 flex-col gap-4">
      {clampedFrom90 && (
        <p className="m-0 text-xs text-muted">{t('ai.clampedNotice')}</p>
      )}

      <HScrollStrip aria-label={t('ai.kpi.stripLabel')} className="pb-1 [&>*]:min-w-[205px] [&>*]:shrink-0 [&>*]:snap-start [&>*>div:last-child]:whitespace-normal @min-[640px]/usage:[&>*]:min-w-0 @min-[640px]/usage:grid @min-[640px]/usage:grid-cols-3 @min-[640px]/usage:gap-3 @min-[640px]/usage:overflow-visible @min-[640px]/usage:pb-0 @min-[980px]/usage:grid-cols-[repeat(5,minmax(0,1fr))_minmax(0,1.35fr)]">
        {kpiCards}
      </HScrollStrip>

      {/* Scatter + Context Parts */}
      <div className="grid gap-4 @min-[980px]/usage:grid-cols-2">
        <Panel title={t('ai.scatter.title')}>
          <div className="px-[var(--panel-gutter)] py-4">
            {analytics.isPending ? (
              <ChartSkeleton variant="radar" height={280} />
            ) : (
              <QuadrantScatterChart
                sourceKey={`ai-scatter-${days}-${tz}`}
                points={scatter.points}
                xName={t('ai.scatter.xSteps')}
                yName={t('ai.scatter.yDuration')}
                xThreshold={scatter.xThreshold}
                yThreshold={scatter.yThreshold}
                xFormat={v => `${v}`}
                yFormat={v => `${v}s`}
                quadrantLabels={{
                  topLeft: t('ai.scatter.qTopLeft'),
                  topRight: t('ai.scatter.qTopRight'),
                  bottomLeft: t('ai.scatter.qBottomLeft'),
                  bottomRight: t('ai.scatter.qBottomRight'),
                }}
                quadrantTones={{ topLeft: 'warn', topRight: 'bad', bottomLeft: 'ok', bottomRight: 'info' }}
                height={280}
                ariaLabel={t('ai.scatter.title')}
                emptyText={t('ai.empty')}
                onPointClick={key => {
                  const drillUrl = scatter.drillByKey.get(key);
                  if (drillUrl) void navigate(drillUrl);
                }}
              />
            )}
          </div>
        </Panel>

        <Panel title={t('ai.context.title')}>
          <div className="px-[var(--panel-gutter)] py-4">
            {analytics.isPending ? (
              <ChartSkeleton variant="bar" height={280} />
            ) : (
              <TrendComboChart
                sourceKey={`ai-context-${days}-${tz}`}
                dates={contextDates}
                selectionLabels={data?.context_parts_daily.map(r => r.date)}
                series={contextSeries}
                yAxis={contextYAxis}
                height={280}
                ariaLabel={t('ai.context.title')}
                emptyText={t('ai.empty')}
              />
            )}
          </div>
        </Panel>
      </div>

      {/* Top Tools */}
      <Panel title={t('ai.tools.title')}>
        <div className="grid items-start gap-4 px-[var(--panel-gutter)] py-4 @min-[980px]/usage:grid-cols-[minmax(0,1fr)_minmax(0,1.1fr)]">
          {analytics.isPending ? (
            <ChartSkeleton variant="bar" height={240} className="@min-[980px]/usage:col-span-2" />
          ) : (data?.top_tools.length ?? 0) === 0 ? (
            <div className="@min-[980px]/usage:col-span-2"><EmptyState compact title={t('ai.empty')} /></div>
          ) : (
            <>
              <HorizontalBarChart
                sourceKey={`ai-tools-${days}-${tz}`}
                items={toolItems}
                height={toolsHeight}
                unit={t('units.calls')}
                ariaLabel={t('ai.tools.title')}
                emptyText={t('ai.empty')}
              />
              {/* In a shared row the chart, including its toolbar, sets the scroll viewport. */}
              <TableScroll
                aria-label={t('ai.tools.tableLabel')}
                className="max-h-[340px] @min-[980px]/usage:max-h-none @min-[980px]/usage:self-stretch @min-[980px]/usage:[contain:size]"
              >
                <Table aria-label={t('ai.tools.tableLabel')} className="text-xs">
                  <THead className="sticky top-0 z-10 bg-panel">
                    <tr>
                      <Th>{t('ai.tools.colTool')}</Th>
                      <Th align="right">{t('units.calls')}</Th>
                      <Th align="right">P95</Th>
                      <Th align="right">{t('ai.tools.errorRate')}</Th>
                      <Th align="right">{t('ai.tools.deniedRate')}</Th>
                      <Th align="right">{t('ai.tools.truncatedRate')}</Th>
                    </tr>
                  </THead>
                  <TBody>
                    {(data?.top_tools ?? []).map(tl => (
                      <Tr key={tl.tool}>
                        <Td className="max-w-[180px] truncate font-mono">{tl.tool}</Td>
                        <Td align="right" className="tabular-nums">{formatNumber(tl.calls)}</Td>
                        <Td align="right" className="tabular-nums">{formatMs(tl.p95_ms)}</Td>
                        <Td align="right" className="tabular-nums">{formatPct(tl.error_rate)}</Td>
                        <Td align="right" className="tabular-nums">{formatPct(tl.denied_rate)}</Td>
                        <Td align="right" className="tabular-nums">{formatPct(tl.truncated_rate)}</Td>
                      </Tr>
                    ))}
                  </TBody>
                </Table>
              </TableScroll>
            </>
          )}
        </div>
      </Panel>

      {/* Bottom: RCA Agreement Donut + Feedback Daily */}
      <div className="grid gap-4 @min-[980px]/usage:grid-cols-2">
        <Panel title={t('ai.rca.title')} className="flex flex-col">
          <div className="flex flex-1 items-center justify-center px-[var(--panel-gutter)] py-4">
            {analytics.isPending ? (
              <ChartSkeleton variant="donut" height={200} />
            ) : rcaSegments.length === 0 ? (
              <div className="flex min-h-[200px] items-center justify-center">
                <EmptyState compact title={t('ai.empty')} />
              </div>
            ) : (
              <div className="flex w-full flex-wrap items-center justify-center gap-6">
                <Donut
                  segments={rcaSegments}
                  size={168}
                  thickness={20}
                  center={(
                    <span className="flex flex-col items-center tabular-nums">
                      <span className="text-lg font-semibold text-fg">{formatNumber(rcaSegments.reduce((sum, seg) => sum + seg.value, 0))}</span>
                      <span className="text-[11px] text-dim">{t('ai.rca.reports')}</span>
                    </span>
                  )}
                />
                <div className="flex min-w-[180px] flex-1 flex-col gap-2">
                  {rcaSegments.map(seg => (
                    <LegendItem key={seg.label} segment={seg} />
                  ))}
                </div>
              </div>
            )}
          </div>
        </Panel>

        <Panel
          title={t('ai.feedback.title')}
          actions={totals ? (
            <Link to="/settings/site-notes" className="text-xs font-medium text-accent-fg hover:underline">
              {t('ai.kpi.pendingNotes', { count: totals.pending_site_notes })}
            </Link>
          ) : undefined}
        >
          <div className="px-[var(--panel-gutter)] py-4">
            {analytics.isPending ? (
              <ChartSkeleton variant="bar" height={200} />
            ) : (
              <TrendComboChart
                sourceKey={`ai-feedback-${days}-${tz}`}
                dates={feedbackDates}
                selectionLabels={data?.feedback_daily.map(r => r.date)}
                series={feedbackSeries}
                yAxis={feedbackYAxis}
                height={200}
                ariaLabel={t('ai.feedback.title')}
                emptyText={t('ai.empty')}
              />
            )}
          </div>
        </Panel>
      </div>

      <footer className="px-1 text-xs leading-5 text-dim">
        {t('ai.footnote')}
      </footer>
    </div>
  );
}
