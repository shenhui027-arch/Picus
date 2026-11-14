import { useMemo, useState } from 'react';
import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useSearchParams } from 'react-router';
import { usePageSubject } from '../../lib/assistantDock';
import { Button, EmptyState, IconButton, InfoTip, PageHeader } from '../../ui';
import { errorMessage, FilterSelect, GrafanaLink, rangeToIso, Skeleton, TimeRangePicker, useAutoRefresh, useTimeRange, type TimeRange } from './common';
import { fetchHosts, fetchPanels, fetchRange, type MetricPanel, type RangeSeries } from './metricsApi';
import { TimeSeriesChart } from './TimeSeriesChart';

const refreshOptions = [
  { seconds: 0, key: 'off' },
  { seconds: 30, key: 's30' },
  { seconds: 60, key: 'm1' },
  { seconds: 300, key: 'm5' },
];

const chartHeight = 150;

/**
 * The panel query with `$host` filled in. The result lands inside a PromQL double-quoted string, so
 * regex metacharacters are escaped first and then the string-literal escapes (backslash, quote) on top.
 */
function withHost(query: string, host: string): string {
  const pattern = host ? host.replace(/[.*+?^${}()|[\]\\]/g, '\\$&').replace(/\\/g, '\\\\').replace(/"/g, '\\"') : '.*';
  return query.split('$host').join(pattern);
}

/** Series name from the panel's `{{label}}` template; falls back to the label set when that renders empty. */
function seriesName(legend: string, labels: Record<string, string>): string {
  const rendered = legend.replace(/\{\{\s*([\w.]+)\s*\}\}/g, (_, key: string) => labels[key] ?? '').trim();
  if (rendered) return rendered;
  const pairs = Object.entries(labels).map(([key, value]) => `${key}="${value}"`);
  return `{${pairs.join(', ')}}`;
}

/** `onClose` marks the ad-hoc query card (an expression from the URL): its text is used as is, it spans the grid and can be dismissed. */
function MetricPanelCard({ panel, host, range, onClose }: { panel: MetricPanel; host: string; range: TimeRange; onClose?: () => void }) {
  const { t } = useTranslation('telemetry');
  // Panels are identified by id; the server's title is the fallback for a panel this build has no name for.
  const title = t(`metrics.panels.${panel.id}`, { defaultValue: panel.title });
  const query = useMemo(() => (onClose ? panel.query : withHost(panel.query, host)), [panel.query, host, onClose]);
  const result = useQuery({
    queryKey: ['telemetry', 'metrics', 'range', query, range.start, range.end],
    queryFn: () => fetchRange(query, range),
    staleTime: 30_000,
    retry: false,
    // Keep the old curves while a refresh is in flight so the grid does not flash.
    placeholderData: keepPreviousData,
  });
  const series = useMemo(
    () => (result.data?.items ?? []).map((item: RangeSeries) => ({ name: seriesName(panel.legend, item.labels), points: item.points })),
    [result.data, panel.legend],
  );
  const hasPoints = series.some(s => s.points.some(([, value]) => value !== null));

  let body;
  if (result.isError) {
    body = <EmptyState tone="bad" title={result.error.message} />;
  } else if (!result.data) {
    body = <div className="px-4 pb-4 pt-3"><Skeleton height={chartHeight} /></div>;
  } else if (!hasPoints) {
    body = <EmptyState title={t('metrics.noData')} />;
  } else {
    body = <TimeSeriesChart title={title} series={series} unit={panel.unit} range={range} height={chartHeight} />;
  }

  return (
    <section className={`min-w-0 rounded-[10px] border border-line bg-panel ${onClose ? 'ui-reveal col-span-full' : ''}`}>
      <div className="flex items-start gap-2 border-b border-panel-2 pb-1.5 pl-3.5 pr-2 pt-2.5">
        <div className="min-w-0 flex-1">
          <h2 className="text-sm font-semibold leading-5">{title}</h2>
          <p className="truncate font-mono text-[11px] leading-4 text-dim">{query}</p>
        </div>
        <GrafanaLink compact source="prometheus" query={query} range={range} label={t('common.grafana.openPanel')} />
        {onClose && <IconButton label={t('metrics.queryClose')} onClick={onClose}><X size={15} aria-hidden /></IconButton>}
      </div>
      {body}
    </section>
  );
}

export function MetricsPage() {
  const { t } = useTranslation('telemetry');
  const { range, seconds, setSeconds, refresh } = useTimeRange();
  const [refreshSeconds, setRefreshSeconds] = useState(60);
  const [host, setHost] = useState('');
  const [params, setParams] = useSearchParams();
  const adhoc = params.get('query')?.trim() ?? '';
  const adhocPanel = useMemo<MetricPanel>(() => ({ id: 'query', title: t('metrics.queryTitle'), query: adhoc, unit: 'number', legend: '' }), [adhoc, t]);
  const closeAdhoc = () => {
    const next = new URLSearchParams(params);
    next.delete('query');
    setParams(next, { replace: true });
  };
  // What the reader is looking at: the query they opened, else the host they picked (the panels are fixed).
  const watched = adhoc || (host ? `{host_name=${JSON.stringify(host)}}` : '');
  usePageSubject(watched ? { kind: 'metric_query', id: watched, name: adhoc || host, range: rangeToIso(range) } : null);

  useAutoRefresh(refresh, refreshSeconds);

  const panels = useQuery({ queryKey: ['telemetry', 'metrics', 'panels'], queryFn: fetchPanels, staleTime: 30_000, retry: false });
  const hosts = useQuery({
    queryKey: ['telemetry', 'metrics', 'hosts', range.start, range.end],
    queryFn: () => fetchHosts(range),
    staleTime: 30_000,
    retry: false,
    placeholderData: keepPreviousData,
  });
  const hostNames = hosts.data?.items ?? [];
  // A selected host that dropped out of the latest list stays selectable instead of silently switching.
  const hostOptions = [
    { value: '', label: t('metrics.allDevices') },
    ...(host && !hostNames.includes(host) ? [{ value: host, label: host }] : []),
    ...hostNames.map(name => ({ value: name, label: name })),
  ];

  return (
    <div className="flex min-w-0 flex-1 flex-col">
      <div className="flex flex-col gap-2.5 border-b border-panel-2 px-7 pb-3 pt-4">
        <PageHeader title={t('metrics.title')} actions={<Button onClick={refresh}>{t('common.refresh')}</Button>} />
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
          <TimeRangePicker seconds={seconds} onChange={setSeconds} />
          <FilterSelect
            label={t('common.refresh')}
            value={String(refreshSeconds)}
            onChange={value => setRefreshSeconds(Number(value))}
            options={refreshOptions.map(option => ({ value: String(option.seconds), label: t(`metrics.refreshOptions.${option.key}`) }))}
          />
          <FilterSelect label={t('metrics.device')} value={host} onChange={setHost} options={hostOptions} />
          <InfoTip>{t('metrics.hostmetricsHint')}</InfoTip>
        </div>
      </div>

      <div className="flex flex-col gap-3.5 px-7 pb-7 pt-5">
        {adhoc && <div className="grid grid-cols-1"><MetricPanelCard key={adhoc} panel={adhocPanel} host="" range={range} onClose={closeAdhoc} /></div>}
        {panels.isError ? (
          <EmptyState tone="bad" title={errorMessage(panels.error)} action={<Button onClick={() => void panels.refetch()}>{t('common.retry')}</Button>} />
        ) : panels.isPending ? (
          <div className="grid grid-cols-1 gap-3.5 min-[900px]:grid-cols-2">
            <Skeleton height={220} />
            <Skeleton height={220} />
          </div>
        ) : panels.data.items.length === 0 ? (
          <EmptyState title={t('metrics.noPanels')} action={<Button onClick={() => void panels.refetch()}>{t('common.refresh')}</Button>} />
        ) : (
          <div className="grid grid-cols-1 content-start gap-3.5 min-[900px]:grid-cols-2">
            {panels.data.items.map(panel => (
              <MetricPanelCard key={panel.id} panel={panel} host={host} range={range} />
            ))}
          </div>
        )}
      </div>
    </div>
  );
}
