import { TrendActions } from '../telemetry/TrendScope';
import { useQuery } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { useMemo, useState } from 'react';
import { MetricButton, MetricPlot } from '../telemetry/Traffic';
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
  interval_ms: number;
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
  const latest = points.length ? Date.parse(points[points.length - 1].at) : undefined;
  const hasValues = points.some(p => p.cpu_cores !== null || p.memory_bytes !== null);
  return (
    <section className="@container/resources min-w-0 space-y-2" aria-label={t('resources.title')}>
      <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
        <h3 className="text-[13px] font-semibold">{t('resources.title')}</h3>
        {total > 0 && latest !== undefined && (
          <span className="text-xs tabular-nums text-muted" title={formatDateTime(latest, timezone)}>
            {t('resources.latest', { time: formatDateTime(latest, timezone, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }) })}
          </span>
        )}
      </div>
      {query.isError && <p role="status" className="text-xs text-warn">{t('stale')}</p>}
      {covered > 0 && covered < total && <p className="text-xs text-warn">{t('resources.partial', { covered, total })}</p>}
      {!total || !hasValues ? (
        <p className="text-xs text-muted">{t(!total ? 'resources.unbound' : covered ? 'resources.incomplete' : 'history.noSamples')}</p>
      ) : (
        <ResourcePlot key={nodeId} data={query.data} />
      )}
    </section>
  );
}

type ResourceMetric = 'cpu_cores' | 'memory_bytes';
const formats = { cpu_cores: formatCpuCores, memory_bytes: formatBytes };

function ResourcePlot({ data }: { data: Resources }) {
  const { t } = useTranslation('devices');
  const timezone = useTimezone();
  const [selected, select] = useState<ResourceMetric | null>(null);
  const [cursor, setCursor] = useState<number | null>(null);
  const metric = selected ?? (data.points.some(p => p.cpu_cores != null) ? 'cpu_cores' : 'memory_bytes');
  const labels = { cpu_cores: t('resources.cpu'), memory_bytes: t('resources.memory') };
  const last = data.points[data.points.length - 1];
  const points = useMemo(() => {
    const result: [number, number | null][] = [];
    const step = data.interval_ms;
    for (const point of data.points) {
      const at = Date.parse(point.at);
      // Pad skipped buckets only. Keep the actual timestamp for every real observation.
      if (result.length && step > 0) {
        const previous = result[result.length - 1][0];
        for (let bucket = Math.floor(previous / step) + 1; bucket < Math.floor(at / step); bucket++) {
          result.push([bucket * step, null]);
        }
      }
      result.push([at, point[metric]]);
    }
    return result;
  }, [data, metric]);
  const observed = points.filter((p): p is [number, number] => p[1] != null);
  const current = observed[cursor ?? -1] ?? observed.at(-1);
  const readout = current && `${formatDateTime(current[0], timezone)} · ${formats[metric](current[1])}`;
  return (
    <div className="rounded-lg border border-line bg-bg/40">
      <div className="grid grid-cols-2 gap-1 p-1">
        {(['cpu_cores', 'memory_bytes'] as const).map(key => (
          <MetricButton key={key} active={key === metric} label={labels[key]} onSelect={() => select(key)}
            value={last[key] == null ? '—' : formats[key](last[key])} />
        ))}
      </div>
      <div key={metric} className="page-enter relative h-32">
        {current ? <>
          <MetricPlot metric={metric} name={labels[metric]} points={points} formatValue={formats[metric]} />
          <input type="range" className="peer sr-only" min={0} max={observed.length - 1}
            aria-label={labels[metric]} aria-valuetext={readout} value={cursor ?? observed.length - 1}
            onChange={e => setCursor(e.currentTarget.valueAsNumber)} onBlur={() => setCursor(null)} />
          <span className="absolute inset-x-2 top-0 hidden rounded-md border border-line bg-panel px-2 py-1 text-xs peer-focus-visible:block">{readout}</span>
        </> : <div role="status" className="grid h-full place-items-center text-xs text-muted">{t('history.noSamples')}</div>}
      </div>
      <TrendActions group="resources" />
    </div>
  );
}
