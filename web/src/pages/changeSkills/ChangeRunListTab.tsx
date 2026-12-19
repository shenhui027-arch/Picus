import { Play } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router';
import { useTimezone } from '../../lib/session';
import {
  Ago,
  Badge,
  Button,
  EmptyState,
  FunnelChart,
  LegendItem,
  SkeletonRows,
  StackBar,
  Table,
  TBody,
  Td,
  Th,
  THead,
  ToggleChips,
  Tr,
  TrendComboChart,
  type ChartSegment,
  type FunnelStage,
  type TrendSeries,
} from '../../ui';
import { formatSpan } from '../investigate/format';
import { useChangeRuns, type ChangeRunSummary, type RunStatus } from './runsApi';
import { formatRunVersions } from './runsModel';
import { RunStatusBadge } from './runsParts';

type RunFilter = 'all' | RunStatus;

const runStatusFilters: RunFilter[] = [
  'all',
  'ready',
  'running',
  'paused',
  'unknown',
  'failed',
  'succeeded',
  'rolling_back',
  'manual',
  'precheck_failed',
  'cancelled',
];

function localDayKey(date: Date): string {
  const y = date.getFullYear();
  const m = String(date.getMonth() + 1).padStart(2, '0');
  const d = String(date.getDate()).padStart(2, '0');
  return `${y}-${m}-${d}`;
}

function aggregateChangeRuns(items: ChangeRunSummary[], days = 14) {
  const now = new Date();
  const today = new Date(now.getFullYear(), now.getMonth(), now.getDate());
  const keys: string[] = [];
  const buckets = new Map<string, { succeeded: number; failed: number; active: number; other: number }>();
  for (let i = 0; i < days; i++) {
    const day = new Date(today);
    day.setDate(today.getDate() - (days - 1) + i);
    const key = localDayKey(day);
    keys.push(key);
    buckets.set(key, { succeeded: 0, failed: 0, active: 0, other: 0 });
  }
  let stepwise = 0;
  let group = 0;
  let durSum = 0;
  let durCount = 0;
  for (const item of items) {
    if (item.mode === 'group') group += 1;
    else stepwise += 1;
    if (item.finished_at) {
      const start = Date.parse(item.created_at);
      const end = Date.parse(item.finished_at);
      if (Number.isFinite(start) && Number.isFinite(end) && end >= start) {
        durSum += end - start;
        durCount += 1;
      }
    }
    const ts = Date.parse(item.created_at);
    if (!Number.isFinite(ts)) continue;
    const b = buckets.get(localDayKey(new Date(ts)));
    if (!b) continue;
    if (item.status === 'succeeded') b.succeeded += 1;
    else if (item.status === 'failed' || item.status === 'precheck_failed' || item.status === 'rollback_failed') b.failed += 1;
    else if (item.status === 'running' || item.status === 'prechecking' || item.status === 'rolling_back' || item.status === 'ready' || item.status === 'paused') b.active += 1;
    else b.other += 1;
  }
  return {
    dates: keys.map(k => k.slice(5)),
    succeeded: keys.map(k => buckets.get(k)!.succeeded),
    failed: keys.map(k => buckets.get(k)!.failed),
    active: keys.map(k => buckets.get(k)!.active),
    other: keys.map(k => buckets.get(k)!.other),
    stepwise,
    group,
    avgDurationMs: durCount > 0 ? durSum / durCount : null,
  };
}

export function ChangeRunListTab({ revisionId = 0 }: { revisionId?: number }) {
  const { t } = useTranslation('changeRuns');
  const { t: tc } = useTranslation('common');
  const navigate = useNavigate();
  const timezone = useTimezone();
  const [status, setStatus] = useState<RunFilter>('all');

  const list = useChangeRuns({
    status: status === 'all' ? '' : status,
    revisionId,
  });
  const allRuns = useChangeRuns({ revisionId }, status !== 'all');
  const chartItems = useMemo(
    () => (status === 'all' ? list.data?.items : allRuns.data?.items) ?? [],
    [allRuns.data?.items, list.data?.items, status],
  );
  const agg = useMemo(() => aggregateChangeRuns(chartItems, 14), [chartItems]);
  const trendSeries = useMemo<TrendSeries[]>(() => [
    { name: t('status.succeeded'), type: 'bar', stack: 'runs', tone: 'ok', data: agg.succeeded, barMaxWidth: 16 },
    { name: t('status.failed'), type: 'bar', stack: 'runs', tone: 'bad', data: agg.failed, barMaxWidth: 16 },
    { name: t('charts.active'), type: 'bar', stack: 'runs', tone: 'info', data: agg.active, barMaxWidth: 16 },
    { name: t('charts.other'), type: 'bar', stack: 'runs', tone: 'neutral', data: agg.other, barMaxWidth: 16 },
  ], [agg, t]);
  const modeSegments = useMemo<ChartSegment[]>(() => [
    { value: agg.stepwise, tone: 'neutral', label: t('mode.stepwise') },
    { value: agg.group, tone: 'info', label: t('mode.group') },
  ], [agg.group, agg.stepwise, t]);

  const lifecycleStages = useMemo<FunnelStage[]>(() => {
    if (chartItems.length === 0) return [];
    const total = chartItems.length;
    const passedPrecheck = chartItems.filter(r => r.status !== 'precheck_failed' && r.status !== 'prechecking').length;
    const executed = chartItems.filter(r =>
      ['running', 'paused', 'unknown', 'failed', 'succeeded', 'rolling_back', 'rollback_failed', 'manual'].includes(r.status),
    ).length;
    const succeeded = chartItems.filter(r => r.status === 'succeeded').length;
    const rolledBackOrFailed = chartItems.filter(r =>
      ['failed', 'rollback_failed', 'rolling_back', 'precheck_failed'].includes(r.status),
    ).length;
    return [
      { key: 'created', label: t('charts.funnel.created'), value: total, tone: 'info' },
      { key: 'prechecked', label: t('charts.funnel.prechecked'), value: passedPrecheck, tone: 'accent' },
      { key: 'executed', label: t('charts.funnel.executed'), value: executed, tone: 'neutral' },
      { key: 'succeeded', label: t('status.succeeded'), value: succeeded, tone: 'ok' },
      { key: 'failed', label: t('charts.funnel.failedOrRollback'), value: rolledBackOrFailed, tone: 'bad' },
    ];
  }, [chartItems, t]);

  const items = list.data?.items ?? [];

  return (
    <div className="flex flex-col gap-3">
      {chartItems.length > 0 && (
        <section className="mx-4 mt-3 flex flex-col gap-3 rounded-[var(--radius-panel)] border border-line bg-panel px-4 py-3">
          <div className="flex flex-wrap items-center gap-x-5 gap-y-2">
            <div className="flex min-w-[180px] flex-1 flex-col gap-1">
              <div className="flex items-center justify-between text-[11px]">
                <span className="font-medium text-muted">{t('charts.modeBreakdown')}</span>
                <div className="flex items-center gap-2.5">
                  {modeSegments.filter(s => s.value > 0).map(s => <LegendItem key={s.label} segment={s} />)}
                </div>
              </div>
              <StackBar subject={t('charts.modeBreakdown')} segments={modeSegments} className="h-2" />
            </div>
            {agg.avgDurationMs !== null && (
              <Badge tone="neutral">
                {t('charts.avgDuration')} <span className="ml-1 tabular-nums text-fg">{formatSpan(agg.avgDurationMs)}</span>
              </Badge>
            )}
            <span className="text-[11px] text-dim">{t('charts.loadedScope', { count: chartItems.length })}</span>
          </div>
          <div className="grid grid-cols-1 gap-4 lg:grid-cols-[minmax(0,1.4fr)_minmax(0,1fr)]">
            <TrendComboChart
              sourceKey={`change-runs-${revisionId}`}
              title={t('charts.dailyTrend')}
              ariaLabel={t('charts.dailyTrend')}
              dates={agg.dates}
              series={trendSeries}
              yAxis={[{ minInterval: 1 }]}
              height={190}
            />
            <FunnelChart
              sourceKey={`change-runs-funnel-${revisionId}`}
              title={t('charts.funnel.title')}
              ariaLabel={t('charts.funnel.title')}
              stages={lifecycleStages}
              mode="conversion"
              height={190}
            />
          </div>
        </section>
      )}
      <div className="px-4 pt-3">
        <ToggleChips<RunFilter>
          single
          aria-label={t('list.columns.status')}
          value={[status]}
          options={runStatusFilters.map(item => ({
            value: item,
            label: item === 'all' ? t('list.all') : t(`status.${item}`),
          }))}
          onChange={([picked]) => setStatus(picked ?? 'all')}
        />
      </div>

      {list.isPending && <SkeletonRows rows={5} />}
      {list.isError && !list.data && (
        <EmptyState
          tone="bad"
          title={t('list.loadFailed')}
          action={
            <Button size="sm" onClick={() => void list.refetch()}>
              {tc('retry')}
            </Button>
          }
        >
          {list.error.message}
        </EmptyState>
      )}
      {list.data && items.length === 0 && (
        <EmptyState icon={<Play size={18} strokeWidth={1.8} />} title={t('list.empty')} />
      )}
      {items.length > 0 && (
        <div className={`motion-fast transition-opacity ${list.isPlaceholderData ? 'opacity-60' : ''}`}>
          <Table className="min-w-[880px]">
            <THead>
              <Tr>
                <Th>{t('list.columns.skill')}</Th>
                <Th>{t('list.columns.versions')}</Th>
                <Th>{t('list.columns.hosts')}</Th>
                <Th>{t('list.columns.mode')}</Th>
                <Th>{t('list.columns.requester')}</Th>
                <Th>{t('list.columns.created')}</Th>
                <Th>{t('list.columns.status')}</Th>
                <Th className="text-right">{t('list.waitingColumn')}</Th>
              </Tr>
            </THead>
            <TBody>
              {items.map(item => (
                <Tr
                  key={item.id}
                  onClick={() => void navigate(`/change-skills/runs/${item.id}`)}
                  className="motion-fast h-[58px] transition-colors"
                >
                  <Td className="max-w-[260px]">
                    <div className="flex flex-wrap items-center gap-1.5">
                      <span className="truncate font-medium text-fg">{item.skill_name}</span>
                      <Badge tone="neutral">v{item.revision}</Badge>
                      {item.component && (
                        <span className="font-mono text-xs text-dim">{item.component}</span>
                      )}
                    </div>
                  </Td>
                  <Td className="whitespace-nowrap font-mono text-xs text-muted">
                    {formatRunVersions(item.from_version, item.to_version) || '—'}
                  </Td>
                  <Td className="whitespace-nowrap tabular-nums text-fg">{item.hosts}</Td>
                  <Td className="whitespace-nowrap">
                    <Badge tone={item.mode === 'group' ? 'info' : 'neutral'}>
                      {t(`mode.${item.mode}`, { defaultValue: item.mode })}
                    </Badge>
                  </Td>
                  <Td className="whitespace-nowrap text-fg">{item.requested_by || '—'}</Td>
                  <Td className="whitespace-nowrap">
                    <Ago at={item.created_at} timezone={timezone} />
                  </Td>
                  <Td className="whitespace-nowrap">
                    <RunStatusBadge status={item.status} />
                  </Td>
                  <Td className="whitespace-nowrap text-right">
                    {item.waiting > 0 ? (
                      <Badge tone="warn">{t('list.waiting', { count: item.waiting })}</Badge>
                    ) : (
                      <span className="text-dim">—</span>
                    )}
                  </Td>
                </Tr>
              ))}
            </TBody>
          </Table>
        </div>
      )}
    </div>
  );
}
