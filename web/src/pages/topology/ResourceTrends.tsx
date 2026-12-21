import { useQuery } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { useMemo, useState } from 'react';
import { MetricPlot } from '../telemetry/Traffic';
import { api } from '../../lib/api';
import { formatDateTime, formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { BlockError, Panel } from '../../ui';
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
  if (!total || !hasValues) {
    return (
      <div role="status" className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs text-muted">
        <span className="font-medium text-fg/80">{t('resources.title')}</span>
        <span aria-hidden className="text-dim">·</span>
        <span>{t(!total ? 'resources.unbound' : covered ? 'resources.incomplete' : 'history.noSamples')}</span>
        {query.isError && <span className="text-warn">{t('stale')}</span>}
      </div>
    );
  }
  return (
    <section className="@container/resources min-w-0 space-y-2" aria-label={t('resources.title')}>
      <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-1">
        <h3 className="text-[13px] font-semibold">{t('resources.title')}</h3>
        {latest !== undefined && (
          <span className="text-xs tabular-nums text-muted" title={formatDateTime(latest, timezone)}>
            {t('resources.latest', { time: formatDateTime(latest, timezone, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' }) })}
          </span>
        )}
      </div>
      {query.isError && <p role="status" className="text-xs text-warn">{t('stale')}</p>}
      {covered > 0 && covered < total && <p className="text-xs text-warn">{t('resources.partial', { covered, total })}</p>}
      <div className="grid min-w-0 grid-cols-1 gap-3 @[700px]/resources:grid-cols-2 @[700px]/resources:gap-4">
        <ResourcePlot key={nodeId + ':cpu'} nodeId={nodeId} data={query.data} metric="cpu_cores" />
        <ResourcePlot key={nodeId + ':memory'} nodeId={nodeId} data={query.data} metric="memory_bytes" />
      </div>
    </section>
  );
}

type ResourceMetric = 'cpu_cores' | 'memory_bytes';
const formats = { cpu_cores: formatCpuCores, memory_bytes: formatBytes };

function ResourcePlot({ nodeId, data, metric }: { nodeId: number; data: Resources; metric: ResourceMetric }) {
  const { t } = useTranslation('devices');
  const timezone = useTimezone();
  const [cursor, setCursor] = useState<number | null>(null);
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
  const unitScale = useMemo(() => {
    if (metric !== 'memory_bytes') return 1;
    const max = observed.reduce((acc, [, v]) => (Number.isFinite(v) && v > acc ? v : acc), 0);
    if (max >= 1024 ** 3) return 1024 ** 3;
    if (max >= 1024 ** 2) return 1024 ** 2;
    if (max >= 1024) return 1024;
    return 1;
  }, [metric, observed]);
  const plotPoints = useMemo<[number, number | null][]>(
    () => (unitScale === 1 ? points : points.map(([at, v]) => [at, v == null ? null : v / unitScale])),
    [points, unitScale],
  );
  const formatPlotValue = useMemo(
    () => (metric === 'memory_bytes' ? (v: number) => formatBytes(v * unitScale) : formats[metric]),
    [metric, unitScale],
  );
  const current = observed[cursor ?? -1] ?? observed.at(-1);
  const readout = current && `${formatDateTime(current[0], timezone)} · ${formats[metric](current[1])}`;
  return (
    <Panel className="min-w-0" title={labels[metric]} actions={
      <span className="text-sm font-semibold tabular-nums text-fg">{last[metric] == null ? '—' : formats[metric](last[metric])}</span>
    }>
      <div className="page-enter relative h-[clamp(104px,14vh,128px)] @[700px]/resources:h-44">
        {current ? <>
          <MetricPlot metric={metric} unit={metric === 'memory_bytes' ? 'bytes' : 'cores'} sampleScale={unitScale} name={labels[metric]} points={plotPoints} formatValue={formatPlotValue} syncGroup={`resources-${nodeId}`} />
          <input type="range" className="peer sr-only" min={0} max={observed.length - 1}
            aria-label={labels[metric]} aria-valuetext={readout} value={cursor ?? observed.length - 1}
            onChange={e => setCursor(e.currentTarget.valueAsNumber)} onBlur={() => setCursor(null)} />
          <span className="absolute inset-x-2 top-0 hidden rounded-md border border-line bg-panel px-2 py-1 text-xs peer-focus-visible:block">{readout}</span>
        </> : <div role="status" className="grid h-full place-items-center text-xs text-muted">{t('history.noSamples')}</div>}
      </div>
    </Panel>
  );
}
