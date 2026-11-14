import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { ChartLine } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { HomePanel } from '../home/parts';
import { errorMessage, type TimeRange } from '../telemetry/common';
import { metricsHref, withHost } from '../telemetry/links';
import { panelsQuery, rangeQuery, seriesName, type MetricPanel } from '../telemetry/metricsApi';
import { TimeSeriesChart } from '../telemetry/TimeSeriesChart';
import { BlockError, IconLink, Missing } from './blocks';

/** The panels of the metrics page this block draws, in this order. */
const panelIds = ['cpu', 'memory', 'disk_usage', 'network'] as const;
const chartHeight = 120;

function Chart({ id, panel, host, range }: { id: string; panel: MetricPanel | undefined; host: string; range: TimeRange }) {
  const { t } = useTranslation(['devices', 'telemetry']);
  const title = t(`telemetry:metrics.panels.${id}`, { defaultValue: panel?.title ?? id });
  const query = panel ? withHost(panel.query, host) : '';
  const result = useQuery({ ...rangeQuery(query, range), enabled: !!panel, placeholderData: keepPreviousData });
  const series = useMemo(
    () => (result.data?.items ?? []).map(item => ({ name: seriesName(panel?.legend ?? '', item.labels), points: item.points })),
    [result.data, panel?.legend],
  );
  const hasPoints = series.some(s => s.points.some(([, value]) => value !== null));

  let body;
  if (!panel) body = <Missing className="min-h-[156px]">{t('metrics.noPanel')}</Missing>;
  else if (result.isError && !result.data) body = <BlockError message={errorMessage(result.error)} onRetry={() => void result.refetch()} />;
  else if (!result.data) body = <div className="px-3.5 pb-3 pt-2"><div role="status" aria-label={t('common:loading')} className="ui-skeleton rounded-lg" style={{ height: chartHeight + 36 }} /></div>;
  else if (!hasPoints) body = <Missing className="min-h-[156px]">{t('metrics.none', { host, metric: title })}</Missing>;
  else body = <div className="page-enter"><TimeSeriesChart title={title} series={series} unit={panel.unit} range={range} height={chartHeight} /></div>;

  return (
    <section aria-label={title} className="flex min-w-0 flex-col bg-panel">
      <div className="flex items-center gap-2 pl-3.5 pr-2 pt-2.5">
        <h3 className="min-w-0 flex-1 truncate text-[13px] font-semibold leading-5">{title}</h3>
        {panel && <IconLink to={metricsHref(query)} label={t('metrics.open')}><ChartLine size={14} aria-hidden /></IconLink>}
      </div>
      {body}
    </section>
  );
}

/** CPU, memory, disk and network of one machine over the page's range, from the metrics page's own panels. */
export function HostMetrics({ host, range }: { host: string; range: TimeRange }) {
  const { t } = useTranslation('devices');
  const panels = useQuery(panelsQuery);
  return (
    <HomePanel title={t('metrics.title')} hint={t('metrics.hint')}>
      {panels.isError ? (
        <BlockError message={errorMessage(panels.error)} onRetry={() => void panels.refetch()} />
      ) : !panels.data ? (
        <div role="status" aria-label={t('common:loading')} className="grid grid-cols-1 gap-3 p-3.5 @[620px]:grid-cols-2">
          {panelIds.map(id => <span key={id} aria-hidden className="ui-skeleton h-[190px] rounded-lg" />)}
        </div>
      ) : (
        // The 1px gaps over a line-coloured ground draw the dividers between the charts.
        <div className="grid grid-cols-1 gap-px overflow-hidden rounded-b-[10px] bg-panel-2 @[620px]:grid-cols-2">
          {panelIds.map(id => <Chart key={id} id={id} panel={panels.data.items.find(panel => panel.id === id)} host={host} range={range} />)}
        </div>
      )}
    </HomePanel>
  );
}
