import { useQuery } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { TrendLine } from '../../../packages/ui/src/history.js';
import { api } from '../../lib/api';
import { formatDateTime, formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { BlockError } from '../../ui';
import { formatBytes } from '../devices/format';

export interface ResourceSample {
  at: string;
  cpu_cores: number | null;
  memory_bytes: number | null;
}

interface Resources {
  total: number;
  covered: number;
  points: ResourceSample[];
}

export function formatCpuCores(value: number) {
  return formatNumber(value, { maximumSignificantDigits: 3 });
}

/** A node's own recent samples, independent of the trace time picker. */
export function ResourceTrends({ nodeId }: { nodeId: number }) {
  const { t } = useTranslation('devices');
  const timezone = useTimezone();
  const query = useQuery({
    queryKey: ['topology', 'node', nodeId, 'resources'],
    queryFn: () => api<Resources>(`/topology/nodes/${nodeId}/resources`),
    refetchInterval: 30_000,
    staleTime: 15_000,
    retry: false,
  });
  if (query.isPending) return <div role="status" aria-label={t('resources.title')} className="ui-skeleton h-20 rounded-md" />;
  if (!query.data) return <BlockError message={query.error.message} onRetry={() => void query.refetch()} />;

  const { total, covered, points } = query.data;
  const times = points.map(point => Date.parse(point.at));
  const latest = times.at(-1);
  const hasValues = points.some(p => p.cpu_cores !== null || p.memory_bytes !== null);
  // Discovery defaults to one minute. Allow scheduling jitter but break across a missed interval.
  const gaps = times.slice(1).map((at, i) => at - times[i]).sort((a, b) => a - b);
  const cadence = gaps.length > 1 ? gaps[Math.floor((gaps.length - 1) / 2)] : 60_000;
  const pad = times.length === 1 ? cadence / 2 : 0;
  const chart = {
    range: [(times[0] ?? 0) - pad, (latest ?? 0) + pad] as const,
    step: cadence * 1.5,
    missing: t('history.noSamples'),
    gapLabel: t('history.gap'),
    formatTime: (at: number) => formatDateTime(at, timezone, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }),
  };
  return (
    <section className="@container/resources min-w-0 space-y-2" aria-label={t('resources.title')}>
      <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
        <h3 className="text-[13px] font-semibold">{t('resources.title')}</h3>
        {total > 0 && latest !== undefined && (
          <span className="text-xs tabular-nums text-muted" title={formatDateTime(latest, timezone)}>
            {t('resources.latest', { time: chart.formatTime(latest) })}
          </span>
        )}
      </div>
      {query.isError && <p role="status" className="text-xs text-warn">{t('stale')}</p>}
      {covered > 0 && covered < total && <p className="text-xs text-warn">{t('resources.partial', { covered, total })}</p>}
      {!total || !hasValues ? (
        <p className="text-xs text-muted">{t(!total ? 'resources.unbound' : covered ? 'resources.incomplete' : 'history.noSamples')}</p>
      ) : (
        <div key={nodeId} className="grid gap-3 @min-[410px]/resources:grid-cols-2">
          <TrendLine {...chart} label={t('resources.cpu')} formatValue={formatCpuCores}
            points={points.map((p, i) => [times[i], p.cpu_cores])} />
          <TrendLine {...chart} label={t('resources.memory')} formatValue={formatBytes}
            points={points.map((p, i) => [times[i], p.memory_bytes])} />
        </div>
      )}
    </section>
  );
}
