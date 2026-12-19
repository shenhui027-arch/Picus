import { ChevronDown, ChevronUp } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { formatNumber } from '../../lib/format';
import {
  Badge, Button, EmptyState, HorizontalBarChart, IconButton, Panel, QuadrantScatterChart,
  Segmented, SkeletonRows, TrendComboChart,
  type BubblePoint, type HorizontalBarItem, type TrendSeries,
} from '../../ui';
import { mcpStatsDaysOptions, useMcpStats, type McpStatsDays } from './api';

type ToolMetric = 'calls' | 'p95';

function shortDateLabel(ymd: string): string {
  return ymd.length >= 10 ? ymd.slice(5) : ymd;
}

function formatMs(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '—';
  return value >= 1000 ? `${(value / 1000).toFixed(2).replace(/\.?0+$/, '')}s` : `${Math.round(value)}ms`;
}

/** Collapsible MCP tool-call trend and Top 10 tools panel (honestly matched by `mcp_` name prefix). */
export function McpStatsPanel({ enabled, hasServers = true }: { enabled: boolean; hasServers?: boolean }) {
  const { t } = useTranslation('mcp');
  const [open, setOpen] = useState(false);
  const [days, setDays] = useState<McpStatsDays>(14);
  const [metric, setMetric] = useState<ToolMetric>('calls');
  const stats = useMcpStats(days, enabled && hasServers);

  const data = stats.data;
  const isNotFound = stats.error instanceof ApiError && stats.error.status === 404;

  const dates = useMemo(() => (data?.daily ?? []).map(p => shortDateLabel(p.date)), [data]);
  const trendSeries = useMemo<TrendSeries[]>(() => {
    const daily = data?.daily ?? [];
    return [
      { name: t('stats.status.ok'), type: 'bar', stack: 'calls', tone: 'ok', data: daily.map(p => p.ok) },
      { name: t('stats.status.error'), type: 'bar', stack: 'calls', tone: 'bad', data: daily.map(p => p.error) },
      { name: t('stats.status.denied'), type: 'bar', stack: 'calls', tone: 'warn', data: daily.map(p => p.denied) },
    ];
  }, [data, t]);

  const toolItems = useMemo<HorizontalBarItem[]>(() => {
    const tools = data?.top_tools ?? [];
    if (metric === 'p95') {
      return tools
        .filter((tool): tool is typeof tool & { p95_ms: number } => tool.p95_ms !== null && Number.isFinite(tool.p95_ms))
        .map(tool => ({
          key: tool.name,
          label: tool.name,
          value: Math.round(tool.p95_ms),
          tone: 'warn',
          detail: t('stats.toolDetail', {
            calls: formatNumber(tool.calls),
            errors: formatNumber(tool.errors),
            avg: formatMs(tool.avg_ms),
            p95: formatMs(tool.p95_ms),
          }),
        }));
    }
    return tools.map(tool => ({
      key: tool.name,
      label: tool.name,
      value: tool.calls,
      tone: tool.errors > 0 ? 'bad' : 'ok',
      detail: t('stats.toolDetail', {
        calls: formatNumber(tool.calls),
        errors: formatNumber(tool.errors),
        avg: formatMs(tool.avg_ms),
        p95: formatMs(tool.p95_ms),
      }),
    }));
  }, [data, metric, t]);

  const scatterPoints = useMemo<BubblePoint[]>(() => {
    const tools = data?.top_tools ?? [];
    return tools
      .filter((tool): tool is typeof tool & { p95_ms: number } => tool.p95_ms !== null && Number.isFinite(tool.p95_ms))
      .map(tool => ({
        key: tool.name,
        label: tool.name,
        x: tool.calls,
        y: Math.round(tool.p95_ms),
        size: Math.max(1, tool.errors),
        tone: tool.errors > 0 ? 'bad' : tool.p95_ms >= 1000 ? 'warn' : 'ok',
        detail: t('stats.toolDetail', {
          calls: formatNumber(tool.calls),
          errors: formatNumber(tool.errors),
          avg: formatMs(tool.avg_ms),
          p95: formatMs(tool.p95_ms),
        }),
      }));
  }, [data, t]);

  const scatterThresholds = useMemo(() => {
    if (scatterPoints.length === 0) return { x: 10, y: 500 };
    const xs = scatterPoints.map(p => p.x).sort((a, b) => a - b);
    const ys = scatterPoints.map(p => p.y).sort((a, b) => a - b);
    const mid = Math.floor(xs.length / 2);
    return { x: xs[mid] ?? 10, y: ys[mid] ?? 500 };
  }, [scatterPoints]);

  if (!enabled || !hasServers || isNotFound || (!data && !stats.isError) || (data && data.totals.calls === 0)) return null;

  return (
    <Panel
      title={(
        <span className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
          <span>{t('stats.title')}</span>
          {data?.matched_by === 'name_prefix' && (
            <Badge tone="neutral">{t('stats.prefixHint', { prefix: data.prefix })}</Badge>
          )}
          {!open && data && (
            <span className="inline-flex flex-wrap items-center gap-x-3 gap-y-0.5 text-xs font-normal tabular-nums text-muted">
              <span>
                {t('stats.kpi.calls')}{' '}
                <strong className="font-medium text-fg">{formatNumber(data.totals.calls)}</strong>
              </span>
              <span>
                {t('stats.status.error')}{' '}
                <strong className={data.totals.error > 0 ? 'font-medium text-bad' : 'font-medium text-fg'}>
                  {formatNumber(data.totals.error)}
                </strong>
              </span>
              <span>
                {t('stats.kpi.tools')}{' '}
                <strong className="font-medium text-fg">{formatNumber(data.totals.distinct_tools)}</strong>
              </span>
            </span>
          )}
        </span>
      )}
      actions={(
        <div className="flex flex-wrap items-center gap-2">
          {open && (
            <Segmented
              size="sm"
              label={t('stats.rangeLabel')}
              value={String(days)}
              onChange={v => setDays(Number(v) as McpStatsDays)}
              options={mcpStatsDaysOptions.map(d => ({ value: String(d), label: t('stats.days', { count: d }) }))}
            />
          )}
          <IconButton
            size="sm"
            label={t(open ? 'stats.collapse' : 'stats.expand')}
            aria-expanded={open}
            onClick={() => setOpen(v => !v)}
          >
            {open ? <ChevronUp size={15} aria-hidden /> : <ChevronDown size={15} aria-hidden />}
          </IconButton>
        </div>
      )}
    >
      {open && (
        <div className="@container flex flex-col gap-4 px-[var(--panel-gutter)] py-4">
          {stats.isPending && <SkeletonRows rows={3} label={t('stats.loading')} />}
          {stats.isError && !data && (
            <EmptyState compact title={t('stats.failed')} action={<Button size="sm" onClick={() => void stats.refetch()}>{t('retry')}</Button>}>
              {stats.error.message}
            </EmptyState>
          )}
          {data && (
            <>
              <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-5">
                <StatCard label={t('stats.kpi.calls')} value={formatNumber(data.totals.calls)} />
                <StatCard label={t('stats.status.ok')} value={formatNumber(data.totals.ok)} />
                <StatCard label={t('stats.status.error')} value={formatNumber(data.totals.error)} />
                <StatCard label={t('stats.status.denied')} value={formatNumber(data.totals.denied)} />
                <StatCard label={t('stats.kpi.tools')} value={formatNumber(data.totals.distinct_tools)} className="col-span-2 sm:col-span-1" />
              </div>

              {data.totals.calls > 0 && (
                <div className="flex flex-col gap-5">
                  <div className="grid gap-5 @3xl:grid-cols-[minmax(0,1.3fr)_minmax(0,1fr)]">
                    <TrendComboChart
                      sourceKey={`mcp-stats-${days}`}
                      dates={dates}
                      series={trendSeries}
                      height={220}
                      ariaLabel={t('stats.trendTitle')}
                      title={t('stats.trendTitle')}
                    />
                    <HorizontalBarChart
                      sourceKey={`mcp-tools-${days}-${metric}`}
                      items={toolItems}
                      unit={metric === 'p95' ? 'ms' : ''}
                      height={220}
                      ariaLabel={t('stats.topToolsTitle')}
                      title={t('stats.topToolsTitle')}
                      emptyText={t('stats.noLatency')}
                      extra={(
                        <Segmented
                          size="sm"
                          label={t('stats.metricLabel')}
                          value={metric}
                          onChange={v => setMetric(v as ToolMetric)}
                          options={[
                            { value: 'calls', label: t('stats.metric.calls') },
                            { value: 'p95', label: t('stats.metric.p95') },
                          ]}
                        />
                      )}
                    />
                  </div>
                  {scatterPoints.length > 0 && (
                    <div className="border-t border-panel-2 pt-4">
                      <QuadrantScatterChart
                        sourceKey={`mcp-quadrant-${days}`}
                        title={t('stats.quadrantTitle')}
                        ariaLabel={t('stats.quadrantTitle')}
                        points={scatterPoints}
                        xName={t('stats.metric.calls')}
                        yName={t('stats.metric.p95')}
                        xThreshold={scatterThresholds.x}
                        yThreshold={scatterThresholds.y}
                        yFormat={formatMs}
                        quadrantLabels={{
                          topRight: t('stats.quadrant.hotSlow'),
                          topLeft: t('stats.quadrant.coldSlow'),
                          bottomRight: t('stats.quadrant.hotFast'),
                          bottomLeft: t('stats.quadrant.coldFast'),
                        }}
                        quadrantTones={{ topRight: 'bad', topLeft: 'warn', bottomRight: 'ok', bottomLeft: 'neutral' }}
                        height={240}
                      />
                    </div>
                  )}
                </div>
              )}
            </>
          )}
        </div>
      )}
    </Panel>
  );
}

function StatCard({ label, value, className = '' }: { label: string; value: string; className?: string }) {
  return (
    <div className={`rounded-[var(--picus-radius)] border border-line bg-panel-2/40 px-3 py-2 ${className}`}>
      <div className="truncate text-[11px] text-dim">{label}</div>
      <div className="mt-0.5 truncate text-sm font-semibold tabular-nums text-fg">{value}</div>
    </div>
  );
}
