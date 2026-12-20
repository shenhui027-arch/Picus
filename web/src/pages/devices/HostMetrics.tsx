import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { ChartLine } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { useAssetJump } from './AssetReturn';
import { TrendLine } from '../../../packages/ui/src/history.js';
import { FactList } from '../../../packages/ui/src/detail.js';
import { ApiError, errorText } from '../../lib/api';
import { useIsAdmin, useTimezone } from '../../lib/session';
import { HomePanel, panelLink } from '../home/parts';
import { errorMessage, formatTime, formatUnit, type TimeRange } from '../telemetry/common';
import { metricsHref, withSelector } from '../telemetry/links';
import { coverageQuery, deviceSelector, panelsQuery, rangeQuery, refreshCapabilities, seriesName, type MetricObject, type MetricPanel, type Target, type Unshown } from '../telemetry/metricsApi';
import { BlockError, ChartSkeleton, Notice } from '../../ui';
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
  else if (!hasPoints) body = <Missing className="min-h-[72px] py-2">{t('metrics.none', { metric: title })}</Missing>;
  else body = <div className="page-enter"><TimeSeriesChart title={title} series={series} unit={panel.unit} range={range} height={chartHeight} syncKey={`host-telemetry-${sel}`} /></div>;

  return (
    <section aria-label={title} className="flex min-w-0 flex-col bg-panel last:odd:col-span-full">
      <div className="flex items-center gap-2 pl-3.5 pr-2 pt-2.5">
        <h3 className="min-w-0 flex-1 truncate text-[13px] font-semibold leading-5">{title}</h3>
        <IconLink to={metricsHref(query, undefined, { from: range.start, to: range.end })} label={t('metrics.open')}><ChartLine size={14} aria-hidden /></IconLink>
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

function HostTrend({ subject, panel, sel, range, mount }: { subject: string; panel: MetricPanel; sel: string; range: TimeRange; mount?: string }) {
  const jump = useAssetJump();
  const { t } = useTranslation(['devices', 'telemetry']);
  const timezone = useTimezone();
  const title = t(`telemetry:metrics.panels.${panel.id}`, { defaultValue: panel.title });
  const metric = withSelector(panel.query, sel);
  const query = useQuery(rangeQuery(metric, range));
  if (query.isError) return <BlockError className="p-0!" message={`${title} · ${errorMessage(query.error)}`} onRetry={() => void query.refetch()} />;
  if (!query.data) return <span aria-label={title} role="status" className="ui-skeleton h-16 rounded-md" />;
  const candidates = (query.data.items ?? []).filter(item => !mount || item.labels.mountpoint === mount);
  const label = mount ? t('detail.diskAt', { mountpoint: mount }) : title;
  if (candidates.length > 1) return (
    <Link className={panelLink} state={jump} to={metricsHref(metric, undefined, { from: range.start, to: range.end })}>
      {t('history.multiple', { metric: label, count: candidates.length })}
    </Link>
  );
  const series = candidates[0];
  return (
    <div className="min-w-0">
      <TrendLine subject={subject} describeTime={at => new Date(at).toISOString()} label={series?.labels.mountpoint ? t('detail.diskAt', { mountpoint: series.labels.mountpoint }) : label}
        points={series?.points ?? []} step={query.data.step * 1000} bounds={[0, 100]}
        range={[range.start * 1000, range.end * 1000]} gapLabel={t('history.gap')} missing={t('history.noSamples')}
        formatTime={at => formatTime(at, timezone, range.end - range.start >= 86400 ? 'date' : 'minute')}
        formatValue={value => formatUnit(value, panel.unit)} />
      {!!query.data.warnings?.length && <span className="text-xs text-warn">{t('history.partial')}</span>}
    </div>
  );
}

export function HostHistory({ device, range, compact = false }: { device: Device; range: TimeRange; compact?: boolean }) {
  const { t } = useTranslation(['devices', 'telemetry']);
  const coverage = useQuery(coverageQuery);
  const target = coverage.data && deviceSelector(coverage.data, device.id, 'host');
  const bound = target && 'sel' in target ? target : undefined;
  const panels = useQuery({ ...panelsQuery('host', bound?.schema), enabled: !!bound && !coverage.data?.error && !coverage.isError });
  if (coverage.isError && coverage.error instanceof ApiError && coverage.error.status === 404) {
    return <p className="text-xs text-muted">{t('metrics.unshown.absent', { object: t('metrics.object.host') })}</p>;
  }
  if (coverage.isError || coverage.data?.error) return <BlockError className="p-0!" message={coverage.data?.error
    ? errorText(coverage.data.error_code, coverage.data.error_params, coverage.data.error) : errorMessage(coverage.error)} onRetry={() => void coverage.refetch()} />;
  if (target && 'unshown' in target) return <p className="text-xs text-muted">{t(`metrics.unshown.${target.unshown}`, { object: t('metrics.object.host') })}</p>;
  if (panels.isError) return compact
    ? <p className="text-xs text-muted">{errorMessage(panels.error)}</p>
    : <BlockError className="p-0!" message={errorMessage(panels.error)} onRetry={() => void panels.refetch()} />;
  if (!bound || !panels.data) return <div role="status" aria-label={t('common:loading')} className={compact ? 'ui-skeleton h-12 rounded-md' : 'ui-skeleton h-16 rounded-md'} />;
  return (
    <div className={compact
      ? 'grid min-w-0 items-start gap-2.5 @[360px]:grid-cols-3 @[360px]:gap-4 @[360px]:[&_.picus-trend-caption]:flex-col @[540px]:[&_.picus-trend-caption]:flex-row'
      : 'grid min-w-0 items-start gap-3 @[540px]:grid-cols-3 @[540px]:gap-6'}
    >
      {hostPanels.slice(0, 3).map(id => {
        const panel = panels.data.items?.find(item => item.id === id && item.unit === 'percent');
        return panel ? <HostTrend subject={device.name} key={id} panel={panel} range={range} sel={bound.sel}
          mount={id === 'disk_usage' ? device.metrics?.disk_mountpoint : undefined} />
          : <span key={id} className="text-xs text-muted">{t('history.unsupported', { metric: t(`telemetry:metrics.panels.${id}`) })}</span>;
      })}
    </div>
  );
}

/** Edge readings and report times are snapshots, independent of the telemetry time picker. */
export function ResourceSnapshot({ device, now, range, picker }: { device: Device; now: string; range: TimeRange; picker: React.ReactNode }) {
  const { t } = useTranslation('devices');
  const timezone = useTimezone();
  const times = (
    <FactList layout="inline" className="text-xs" facts={[
      { label: t('info.lastSeen'), value: device.last_seen_at ? <ObservedTime at={device.last_seen_at} now={now} /> : t('values.never') },
      { label: t('info.lastMetrics'), value: device.metrics?.at ? <ObservedTime at={device.metrics.at} now={now} /> : t('values.noData') },
    ]} />
  );
  return (
    <HomePanel title={t('detail.usage')} action={times}>
      <div className="px-4 py-3"><UsageReadings device={device} /></div>
      <div className="space-y-2 border-t border-line px-4 py-3">
        <div className="flex min-w-0 flex-wrap items-center justify-between gap-2">
          <div className="flex min-w-0 flex-wrap items-baseline gap-x-2">
            <h3 className="text-[13px] font-medium">{t('history.title')}</h3>
            <span className="text-xs tabular-nums text-muted">{formatTime(range.start * 1000, timezone, 'date')} – {formatTime(range.end * 1000, timezone, 'date')} {timezone}</span>
          </div>
          {picker}
        </div>
        <HostHistory device={device} range={range} />
      </div>
    </HomePanel>
  );
}

/** A machine's host, container and process charts, each from what the metrics source holds for it. */
export function DeviceMetrics({ device, range }: { device: Device; range: TimeRange }) {
  const { t } = useTranslation(['devices', 'telemetry']);
  const isAdmin = useIsAdmin();
  const client = useQueryClient();
  const coverage = useQuery(coverageQuery);
  const refreshCaps = useMutation({
    mutationFn: refreshCapabilities,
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
      {coverage.isPending && <HomePanel title={t('metrics.groupTitle')}><ChartSkeleton height={chartHeight} /></HomePanel>}
      {error && <HomePanel title={t('metrics.groupTitle')} action={settings}><BlockError message={error} onRetry={retry} /></HomePanel>}
      {available.map(item => <ObjectMetrics key={item.object} {...item} range={range} onRetry={retry} />)}
      {unavailable.size > 0 && (
        <Notice tone="neutral" action={settings} className="py-2 text-xs">
          <div className="flex flex-col gap-1">
            {Array.from(unavailable, ([reason, names]) => (
              reason === 'failed'
                ? <BlockError key={reason} message={t('metrics.unshown.failed', { object: names.join(t('status.separator')) })} onRetry={retry} className="px-0! py-0.5!" />
                : <p key={reason} className="m-0 text-xs leading-5 text-muted">{t(`metrics.unshown.${reason}`, { object: names.join(t('status.separator')) })}</p>
            ))}
          </div>
        </Notice>
      )}
    </>
  );
}
