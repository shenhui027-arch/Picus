import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ChartLine } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { FactList } from '../../../packages/ui/src/detail.js';
import { api, errorText } from '../../lib/api';
import { useIsAdmin } from '../../lib/session';
import { HomePanel, panelLink } from '../home/parts';
import { errorMessage, type TimeRange } from '../telemetry/common';
import { metricsHref, withSelector } from '../telemetry/links';
import { coverageQuery, deviceSelector, panelsQuery, rangeQuery, seriesName, type Coverage, type MetricObject, type MetricPanel, type Target, type Unshown } from '../telemetry/metricsApi';
import { BlockError, ChartSkeleton } from '../../ui';
import { TimeSeriesChart } from '../telemetry/TimeSeriesChart';
import type { Device } from './api';
import { IconLink, Missing, ObservedTime } from './blocks';
import { UsageReadings } from './HostSections';

const chartHeight = 120;

/** On a host's page the host block keeps to these panels, in this order; the other kinds draw every panel the source supports. */
const hostPanels = ['cpu', 'memory', 'disk_usage', 'network', 'units_failed'];

function Chart({ object, panel, sel, range }: { object: MetricObject; panel: MetricPanel; sel: string; range: TimeRange }) {
  const { t } = useTranslation(['devices', 'telemetry']);
  // The same id means a different measure per kind of object (a host's CPU is a percentage, a container's is cores).
  const title = t(object === 'host' ? `telemetry:metrics.panels.${panel.id}` : `telemetry:metrics.objectPanels.${object}.${panel.id}`, { defaultValue: panel.title });
  const query = withSelector(panel.query, sel);
  const result = useQuery(rangeQuery(query, range));
  const series = useMemo(
    () => (result.data?.items ?? []).map(item => ({ name: seriesName(panel.legend, item.labels), points: item.points })),
    [result.data, panel.legend],
  );
  const hasPoints = series.some(s => s.points.some(([, value]) => value !== null));

  let body;
  if (result.isError) body = <BlockError message={errorMessage(result.error)} onRetry={() => void result.refetch()} />;
  else if (!result.data) body = <div className="px-3.5 pb-3 pt-2"><ChartSkeleton height={chartHeight + 36} /></div>;
  // The source has the metric and the object is found in it: an empty chart means this object had none in the range.
  else if (!hasPoints) body = <Missing className="min-h-[156px]">{t('metrics.none', { metric: title })}</Missing>;
  else body = <div className="page-enter"><TimeSeriesChart title={title} series={series} unit={panel.unit} range={range} height={chartHeight} syncKey={`host-${object}`} /></div>;

  return (
    <section aria-label={title} className="flex min-w-0 flex-col bg-panel">
      <div className="flex items-center gap-2 pl-3.5 pr-2 pt-2.5">
        <h3 className="min-w-0 flex-1 truncate text-[13px] font-semibold leading-5">{title}</h3>
        <IconLink to={metricsHref(query)} label={t('metrics.open')}><ChartLine size={14} aria-hidden /></IconLink>
      </div>
      {body}
    </section>
  );
}

/**
 * One kind of object's charts over the page's range: `sel` picks the object in the metrics, or
 * `unshown` says why it cannot be (the source has no such metrics, or the object is not found there).
 */
export function ObjectMetrics({ object, title, target, range, onRetry }: { object: MetricObject; title: string; target: Target | undefined; range: TimeRange; onRetry: () => void }) {
  const { t } = useTranslation(['devices', 'telemetry']);
  // A host found through one dialect gets that dialect's panels, the ones its selector fits.
  const panels = useQuery(panelsQuery(object, target && 'sel' in target ? target.schema : undefined));
  const items = (panels.data?.items ?? []).filter(panel => object !== 'host' || hostPanels.includes(panel.id))
    .sort((a, b) => (object === 'host' ? hostPanels.indexOf(a.id) - hostPanels.indexOf(b.id) : 0));

  let body;
  if (panels.isError) body = <BlockError message={errorMessage(panels.error)} onRetry={() => void panels.refetch()} />;
  else if (!panels.data || !target) {
    body = (
      <div role="status" aria-label={t('common:loading')} className="grid grid-cols-1 gap-3 p-3.5 @[620px]:grid-cols-2">
        {[0, 1].map(i => <span key={i} aria-hidden className="ui-skeleton h-[190px] rounded-lg" />)}
      </div>
    );
  } else if ('unshown' in target && target.unshown === 'failed') {
    body = <BlockError message={t('metrics.unshown.failed', { object: t(`metrics.object.${object}`) })} onRetry={onRetry} />;
  } else if ('unshown' in target || items.length === 0) {
    const reason = 'unshown' in target ? target.unshown : 'absent';
    body = <Missing>{t(`metrics.unshown.${reason}`, { object: t(`metrics.object.${object}`) })}</Missing>;
  } else {
    // The 1px gaps over a line-coloured ground draw the dividers between the charts.
    body = (
      <div className="grid grid-cols-1 gap-px overflow-hidden rounded-b-[10px] bg-panel-2 @[620px]:grid-cols-2">
        {items.map(panel => <Chart key={panel.id} object={object} panel={panel} sel={target.sel} range={range} />)}
      </div>
    );
  }
  return <HomePanel title={title}>{body}</HomePanel>;
}

/** A machine's host, container and process charts, each from what the metrics source holds for it. */
export function DeviceMetrics({ device, now, range }: { device: Device; now: string; range: TimeRange }) {
  const { t } = useTranslation(['devices', 'telemetry']);
  const isAdmin = useIsAdmin();
  const client = useQueryClient();
  const coverage = useQuery(coverageQuery);
  const refreshCaps = useMutation({
    mutationFn: () => api<Coverage>('/telemetry/capabilities/refresh', { method: 'POST' }),
    onSuccess: async caps => {
      await client.cancelQueries({ queryKey: coverageQuery.queryKey });
      client.setQueryData(coverageQuery.queryKey, caps);
      void client.invalidateQueries({ queryKey: ['telemetry', 'metrics', 'panels'] });
    },
  });
  const retry = () => {
    if (isAdmin) refreshCaps.mutate();
    else void coverage.refetch();
  };

  const times = (
    <FactList layout="inline" className="text-xs" facts={[
      { label: t('info.lastSeen'), value: device.last_seen_at ? <ObservedTime at={device.last_seen_at} now={now} /> : t('values.never') },
      { label: t('info.lastMetrics'), value: device.metrics?.at ? <ObservedTime at={device.metrics.at} now={now} /> : t('values.noData') },
    ]} />
  );
  const settings = isAdmin && <Link to="/settings/datasources" className={panelLink}>{t('metrics.datasources')}</Link>;
  // A single coverage notice per reason, without requesting panels that have no selector.
  const available: { object: MetricObject; title: string; target: Target }[] = [];
  const unavailable = new Map<Unshown, string[]>();
  if (coverage.data && !coverage.data.error && !coverage.isError) {
    for (const [object, title] of [['host', 'title'], ['container', 'containers'], ['process', 'processes']] as const) {
      const target = deviceSelector(coverage.data, device.id, object);
      if ('sel' in target) available.push({ object, title: t(`metrics.${title}`), target });
      else {
        const names = unavailable.get(target.unshown) ?? [];
        names.push(t(`metrics.object.${object}`));
        unavailable.set(target.unshown, names);
      }
    }
  }
  const error = coverage.isError
    ? errorMessage(coverage.error)
    : coverage.data?.error && errorText(coverage.data.error_code, coverage.data.error_params, coverage.data.error);

  return (
    <>
      <HomePanel title={t('detail.usage')} action={times}>
        <div className="px-4 py-3"><UsageReadings device={device} /></div>
        {unavailable.size > 0 && (
          <div className="flex flex-wrap items-center justify-between gap-x-3 gap-y-1 border-t border-panel-2 px-4 py-2.5">
            <div className="min-w-0 flex-[1_1_210px]">
              {Array.from(unavailable, ([reason, names]) => (
                reason === 'failed'
                  ? <BlockError key={reason} message={t('metrics.unshown.failed', { object: names.join(t('status.separator')) })} onRetry={retry} className="px-0! py-1!" />
                  : <Missing key={reason} className="px-0! py-0.5!">{t(`metrics.unshown.${reason}`, { object: names.join(t('status.separator')) })}</Missing>
              ))}
            </div>
            {settings}
          </div>
        )}
      </HomePanel>
      {coverage.isPending && <HomePanel title={t('metrics.groupTitle')}><ChartSkeleton height={chartHeight} /></HomePanel>}
      {error && <HomePanel title={t('metrics.groupTitle')} action={settings}><BlockError message={error} onRetry={retry} /></HomePanel>}
      {available.map(item => <ObjectMetrics key={item.object} {...item} range={range} onRetry={retry} />)}
    </>
  );
}
