import { ChevronDown, ChevronUp } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { formatNumber } from '../../lib/format';
import {
  Button, EmptyState, HorizontalBarChart, IconButton, Panel, Segmented, SkeletonRows, TrendComboChart,
  type HorizontalBarItem, type HorizontalBarSeries, type TrendAxisOption, type TrendSeries,
} from '../../ui';
import { llmUsageDaysOptions, useLlmUsage, type LlmUsageDays } from './api';

type OverlayMetric = 'cacheHit' | 'p95' | 'errors';
type BreakdownTab = 'model' | 'kind' | 'users';

function shortDateLabel(ymd: string): string {
  return ymd.length >= 10 ? ymd.slice(5) : ymd;
}

function formatCompactTokens(value: number): string {
  if (!Number.isFinite(value)) return '—';
  if (Math.abs(value) >= 1_000_000) return `${(value / 1_000_000).toFixed(1).replace(/\.0$/, '')}M`;
  if (Math.abs(value) >= 1_000) return `${(value / 1_000).toFixed(1).replace(/\.0$/, '')}k`;
  return String(Math.round(value));
}

function formatMs(value: number | null | undefined): string {
  if (value === null || value === undefined || !Number.isFinite(value)) return '—';
  return value >= 1000 ? `${(value / 1000).toFixed(2).replace(/\.?0+$/, '')}s` : `${Math.round(value)}ms`;
}

function formatPct(ratio: number | null | undefined): string {
  if (ratio === null || ratio === undefined || !Number.isFinite(ratio)) return '—';
  return `${(ratio * 100).toFixed(1).replace(/\.0$/, '')}%`;
}

/** Collapsible LLM usage and performance panel (real tokens/latency/errors only, never fake cost). */
export function UsagePanel({ isAdmin }: { isAdmin: boolean }) {
  const { t } = useTranslation('llm');
  const [open, setOpen] = useState(true);
  const [days, setDays] = useState<LlmUsageDays>(14);
  const [overlay, setOverlay] = useState<OverlayMetric>('cacheHit');
  const [tab, setTab] = useState<BreakdownTab>('model');
  const usage = useLlmUsage(days);

  const data = usage.data;
  const isNotFound = usage.error instanceof ApiError && usage.error.status === 404;

  const dates = useMemo(() => (data?.daily ?? []).map(p => shortDateLabel(p.date)), [data]);
  const hasCacheWrite = useMemo(() => (data?.daily ?? []).some(p => p.cache_write > 0), [data]);
  const hasThinking = useMemo(() => (data?.daily ?? []).some(p => p.thinking > 0), [data]);

  const trendSeries = useMemo<TrendSeries[]>(() => {
    const daily = data?.daily ?? [];
    const base: TrendSeries[] = [
      { name: t('usage.tokens.input'), type: 'bar', stack: 'tokens', tone: 'info', data: daily.map(p => p.input) },
      { name: t('usage.tokens.cacheRead'), type: 'bar', stack: 'tokens', tone: 'ok', data: daily.map(p => p.cache_read) },
    ];
    if (hasCacheWrite) {
      base.push({ name: t('usage.tokens.cacheWrite'), type: 'bar', stack: 'tokens', tone: 'warn', data: daily.map(p => p.cache_write) });
    }
    base.push({ name: t('usage.tokens.output'), type: 'bar', stack: 'tokens', tone: 'accent', data: daily.map(p => p.output) });
    if (hasThinking) {
      base.push({ name: t('usage.tokens.thinking'), type: 'bar', stack: 'tokens', tone: 'neutral', data: daily.map(p => p.thinking) });
    }
    if (overlay === 'cacheHit') {
      base.push({
        name: t('usage.metrics.cacheHit'),
        type: 'line',
        yAxisIndex: 1,
        tone: 'ok',
        data: daily.map(p => (p.cache_hit_ratio === null ? null : Math.round(p.cache_hit_ratio * 1000) / 10)),
      });
    } else if (overlay === 'p95') {
      base.push({
        name: t('usage.metrics.p95'),
        type: 'line',
        yAxisIndex: 1,
        tone: 'warn',
        data: daily.map(p => (p.p95_ms === null ? null : Math.round(p.p95_ms))),
      });
    } else {
      base.push(
        { name: t('usage.metrics.errors'), type: 'line', yAxisIndex: 1, tone: 'bad', data: daily.map(p => p.errors) },
        { name: t('usage.metrics.retries'), type: 'line', yAxisIndex: 1, tone: 'warn', dashed: true, data: daily.map(p => p.retries) },
        { name: t('usage.metrics.limitHits'), type: 'line', yAxisIndex: 1, tone: 'neutral', dashed: true, data: daily.map(p => p.limit_hits) },
      );
    }
    return base;
  }, [data, hasCacheWrite, hasThinking, overlay, t]);

  const yAxis = useMemo<[TrendAxisOption, TrendAxisOption]>(() => {
    const left: TrendAxisOption = { name: 'Tokens', minInterval: 1, formatLabel: formatCompactTokens };
    if (overlay === 'cacheHit') {
      return [left, { name: '%', minInterval: 1, max: 100, formatLabel: v => `${v}%` }];
    }
    if (overlay === 'p95') {
      return [left, { name: 'ms', minInterval: 1, formatLabel: v => (v >= 1000 ? `${(v / 1000).toFixed(1)}s` : `${v}ms`) }];
    }
    return [left, { name: t('usage.metrics.countAxis'), minInterval: 1 }];
  }, [overlay, t]);

  const stackedTokenSeries = useMemo<HorizontalBarSeries[]>(() => {
    const cols: HorizontalBarSeries[] = [
      { name: t('usage.tokens.input'), tone: 'info' },
      { name: t('usage.tokens.cacheRead'), tone: 'ok' },
    ];
    if (hasCacheWrite) cols.push({ name: t('usage.tokens.cacheWrite'), tone: 'warn' });
    cols.push({ name: t('usage.tokens.output'), tone: 'accent' });
    if (hasThinking) cols.push({ name: t('usage.tokens.thinking'), tone: 'neutral' });
    return cols;
  }, [hasCacheWrite, hasThinking, t]);

  const breakdownItems = useMemo<HorizontalBarItem[]>(() => {
    const valuesOf = (row: { input: number; cache_read: number; cache_write: number; output: number; thinking: number }) => {
      const vals = [row.input, row.cache_read];
      if (hasCacheWrite) vals.push(row.cache_write);
      vals.push(row.output);
      if (hasThinking) vals.push(row.thinking);
      return vals;
    };
    if (tab === 'model') {
      return (data?.by_model ?? []).map(m => ({
        key: m.model,
        label: m.model,
        values: valuesOf(m),
        detail: t('usage.modelDetail', {
          calls: formatNumber(m.calls),
          errors: formatNumber(m.errors),
          cache: formatPct(m.cache_hit_ratio),
          p95: formatMs(m.p95_ms),
        }),
      }));
    }
    if (tab === 'kind') {
      return (data?.by_kind ?? []).map(k => ({
        key: k.kind,
        label: t(`usage.kinds.${k.kind}`, { defaultValue: k.kind }),
        values: valuesOf(k),
        detail: t('usage.kindDetail', {
          runs: formatNumber(k.runs),
          calls: formatNumber(k.calls),
          limits: formatNumber(k.limit_hits),
        }),
      }));
    }
    return (data?.top_users ?? []).map(u => ({
      key: u.username,
      label: u.username,
      values: valuesOf(u),
      detail: t('usage.userDetail', {
        runs: formatNumber(u.runs),
        tokens: formatCompactTokens(u.total_tokens),
      }),
    }));
  }, [data, hasCacheWrite, hasThinking, t, tab]);

  if (isNotFound) return null;

  const totals = data?.totals;
  const totalTokens = totals ? totals.input + totals.cache_read + totals.cache_write + totals.output + totals.thinking : 0;
  const showUsersTab = isAdmin && ((data?.top_users.length ?? 0) > 0 || !data);
  const activeTab: BreakdownTab = tab === 'users' && !showUsersTab ? 'model' : tab;

  return (
    <Panel
      title={t('usage.title')}
      actions={(
        <div className="flex flex-wrap items-center gap-2">
          {open && (
            <Segmented
              size="sm"
              label={t('usage.rangeLabel')}
              value={String(days)}
              onChange={v => setDays(Number(v) as LlmUsageDays)}
              options={llmUsageDaysOptions.map(d => ({ value: String(d), label: t('usage.days', { count: d }) }))}
            />
          )}
          <IconButton
            size="sm"
            label={t(open ? 'usage.collapse' : 'usage.expand')}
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
          {usage.isPending && <SkeletonRows rows={3} label={t('usage.loading')} />}
          {usage.isError && !data && (
            <EmptyState compact title={t('usage.failed')} action={<Button size="sm" onClick={() => void usage.refetch()}>{t('retry')}</Button>}>
              {usage.error.message}
            </EmptyState>
          )}
          {data && (
            <>
              <div className="grid grid-cols-2 gap-2.5 sm:grid-cols-3 lg:grid-cols-6">
                <StatCard label={t('usage.kpi.tokens')} value={formatCompactTokens(totalTokens)} />
                <StatCard label={t('usage.kpi.cacheHit')} value={formatPct(data.totals.cache_hit_ratio)} />
                <StatCard label={t('usage.kpi.calls')} value={formatNumber(data.totals.calls)} />
                <StatCard label={t('usage.kpi.errorsRetries')} value={`${formatNumber(data.totals.errors)} / ${formatNumber(data.totals.retries)}`} />
                <StatCard label={t('usage.kpi.limitHits')} value={formatNumber(data.totals.limit_hits)} />
                <StatCard label={t('usage.kpi.latency')} value={`${formatMs(data.totals.p50_ms)} / ${formatMs(data.totals.p95_ms)}`} />
              </div>

              {data.totals.calls === 0 && data.totals.compactions === 0 ? (
                <EmptyState compact title={t('usage.empty')} />
              ) : (
                <div className="grid gap-5 @3xl:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
                  <TrendComboChart
                    sourceKey={`llm-usage-${days}-${overlay}`}
                    dates={dates}
                    series={trendSeries}
                    yAxis={yAxis}
                    height={230}
                    ariaLabel={t('usage.trendTitle')}
                    title={t('usage.trendTitle')}
                    extra={(
                      <Segmented
                        size="sm"
                        label={t('usage.overlayLabel')}
                        value={overlay}
                        onChange={v => setOverlay(v as OverlayMetric)}
                        options={[
                          { value: 'cacheHit', label: t('usage.overlay.cacheHit') },
                          { value: 'p95', label: t('usage.overlay.p95') },
                          { value: 'errors', label: t('usage.overlay.errors') },
                        ]}
                      />
                    )}
                  />
                  <HorizontalBarChart
                    sourceKey={`llm-breakdown-${days}-${activeTab}`}
                    items={breakdownItems}
                    stackedSeries={stackedTokenSeries}
                    ariaLabel={t('usage.breakdownTitle')}
                    title={t('usage.breakdownTitle')}
                    emptyText={t('usage.empty')}
                    extra={(
                      <Segmented
                        size="sm"
                        label={t('usage.breakdownLabel')}
                        value={activeTab}
                        onChange={v => setTab(v as BreakdownTab)}
                        options={[
                          { value: 'model', label: t('usage.tabs.model') },
                          { value: 'kind', label: t('usage.tabs.kind') },
                          ...(showUsersTab ? [{ value: 'users', label: t('usage.tabs.users') }] : []),
                        ]}
                      />
                    )}
                  />
                </div>
              )}
            </>
          )}
        </div>
      )}
    </Panel>
  );
}

function StatCard({ label, value }: { label: string; value: string }) {
  return (
    <div className="rounded-[var(--picus-radius)] border border-line bg-panel-2/40 px-3 py-2">
      <div className="truncate text-[11px] text-dim">{label}</div>
      <div className="mt-0.5 truncate text-sm font-semibold tabular-nums text-fg">{value}</div>
    </div>
  );
}
