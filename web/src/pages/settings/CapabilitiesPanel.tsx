import { RefreshCw } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { errorText } from '../../lib/api';
import { formatRecent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Badge, Button, EmptyState, IconButton, Panel, panelHeightClass, ScrollFade, Spinner, StatusPill, toast, Tooltip, type Tone } from '../../ui';
import { useCapabilities, useRefreshCapabilities, useSources, type Capabilities, type ObjectCaps } from './api';
import { seriesMeaning } from './meaning';

const statusTone: Record<ObjectCaps['status'], Tone> = { available: 'ok', absent: 'neutral', failed: 'bad' };

/** How many unmatched devices the tooltip names before it only counts the rest. */
const namedDevices = 10;

/** Settings → data sources: which hosts, containers, pods and processes the metrics source can show. */
export function CapabilitiesPanel() {
  // telemetry too: the probe's errors are its codes, worded in its namespace.
  const { t } = useTranslation(['datasources', 'telemetry']);
  const timezone = useTimezone();
  // Only a Prometheus or Grafana change makes the server probe again.
  const changedAt = useSources().data?.items
    .filter(source => source.kind === 'prometheus' || source.kind === 'grafana')
    .reduce<string | undefined>((latest, source) => (source.updated_at && (!latest || Date.parse(source.updated_at) > Date.parse(latest)) ? source.updated_at : latest), undefined);
  const caps = useCapabilities(changedAt);
  const refresh = useRefreshCapabilities();
  const data = caps.data;
  // Summary-only objects get a compact row of their own, leaving available metrics the full width.
  const detailed: ObjectCaps[] = [];
  const summaries: ObjectCaps[] = [];
  for (const object of data?.objects ?? []) {
    if (object.series.some(series => series.present)) detailed.push(object);
    else summaries.push(object);
  }

  const actions = (
    <span className="flex min-w-0 items-center gap-2 text-xs text-dim">
      {data && <span className="min-w-0 truncate">{t('caps.probed', { source: data.source || '—', when: formatRecent(data.probed_at, timezone) })}</span>}
      <IconButton
        label={t('caps.refresh')} disabled={refresh.isPending}
        onClick={() => refresh.mutate(undefined, { onError: error => toast({ title: t('caps.refreshFailed'), description: error.message, tone: 'bad' }) })}
      >
        <span key={refresh.isPending ? 'busy' : 'idle'} className="ui-swap grid place-items-center">
          {refresh.isPending ? <Spinner /> : <RefreshCw size={14} aria-hidden />}
        </span>
      </IconButton>
    </span>
  );

  return (
    <Panel title={t('caps.title')} actions={actions}>
      {caps.isPending && (
        <div role="status" aria-label={t('caps.loading')} className="grid gap-3 p-4 sm:grid-cols-2">
          {[0, 1, 2, 3].map(i => <span key={i} aria-hidden className="ui-skeleton h-24 rounded-lg" />)}
        </div>
      )}
      {caps.isError && !data && (
        <EmptyState compact tone="bad" title={t('caps.failed')} action={<Button size="sm" onClick={() => void caps.refetch()}>{t('retry')}</Button>}>{caps.error.message}</EmptyState>
      )}
      {data && (
        <div key={data.probed_at} className="page-enter flex flex-col gap-3 p-4">
          {data.error && <p role="alert" className="text-[13px] text-bad-text">{errorText(data.error_code, data.error_params, data.error)}</p>}
          {data.devices_error_code && <p className="text-[13px] text-warn">{errorText(data.devices_error_code, null, data.devices_error_code)}</p>}
          {detailed.length > 0 && (
            <div className="flex flex-wrap gap-3 [&>*]:flex-[1_1_24rem]">
              {detailed.map(object => <ObjectCard key={object.object} object={object} caps={data} />)}
            </div>
          )}
          {summaries.length > 0 && (
            <div className="flex flex-wrap gap-3 [&>*]:flex-[1_1_16rem]">
              {summaries.map(object => <ObjectCard key={object.object} object={object} caps={data} />)}
            </div>
          )}
        </div>
      )}
    </Panel>
  );
}

function ObjectCard({ object, caps }: { object: ObjectCaps; caps: Capabilities }) {
  // telemetry too: a reason is one of its error codes, worded in its namespace.
  const { t } = useTranslation(['datasources', 'telemetry']);
  const { t: tTelemetry } = useTranslation('telemetry');
  const present = object.series.filter(series => series.present);
  const missing = object.series.filter(series => !series.present);
  const bound = caps.hosts.filter(host => host.state === 'bound');
  const notBound = caps.hosts.filter(host => host.state !== 'bound');
  const names = notBound.slice(0, namedDevices).map(host => t(`caps.state.${host.state}`, { name: host.device })).join(t('caps.separator'));
  const more = notBound.length - namedDevices;
  // Bound by address rather than by name: the one to check when a host shows another machine's figures.
  const byIp = bound.filter(host => host.matched_by === 'ip');
  const byName = bound.filter(host => host.matched_by === 'hostname').length;
  const matched = byIp.length > 0 || byName > 0 ? (
    <span className="mt-1 block text-dim">
      {t('caps.matchedBy', { hostname: byName, ip: byIp.length })}
      {byIp.length > 0 && <span className="block">{t('caps.matchedByIp', { names: byIp.slice(0, namedDevices).map(host => host.device).join(t('caps.separator')) })}{byIp.length > namedDevices ? t('caps.more', { count: byIp.length - namedDevices }) : ''}</span>}
    </span>
  ) : null;
  const emptyClean = present.length === 0 && !(object.reason_code && !caps.error);
  return (
    <section className={`flex min-w-0 flex-col overflow-hidden rounded-lg border border-panel-2 bg-bg/40 ${present.length ? panelHeightClass('xs', 'max') : ''}`}>
      <header className={`flex shrink-0 items-center gap-2 px-3 ${emptyClean ? 'min-h-[42px] py-2' : 'border-b border-panel-2/60 py-2.5'}`}>
        <span className="font-semibold">{t(`caps.object.${object.object}`)}</span>
        <StatusPill tone={statusTone[object.status]}>{t(`caps.status.${object.status}`)}</StatusPill>
        {object.schema && <span className="truncate font-mono text-xs text-dim">{object.schema}</span>}
        {emptyClean && missing.length > 0 && (
          <Tooltip content={<ul className="flex flex-col gap-0.5">{missing.map(series => <li key={series.name}><span className="font-mono">{series.name}</span> {seriesMeaning(series, tTelemetry)}</li>)}</ul>}>
            <span tabIndex={0} className="ml-auto shrink-0 whitespace-nowrap text-xs text-dim">{t('caps.checked', { count: missing.length })}</span>
          </Tooltip>
        )}
        {object.object === 'host' && object.status === 'available' && caps.hosts.length > 0 && (
          <Tooltip content={<>{notBound.length ? `${names}${more > 0 ? t('caps.more', { count: more }) : ''}` : t('caps.allBound')}{matched}</>}>
            <span tabIndex={0} className="ml-auto inline-flex">
              <Badge tone={notBound.length ? 'warn' : 'ok'}>{t('caps.bound', { bound: bound.length, total: caps.hosts.length })}</Badge>
            </span>
          </Tooltip>
        )}
      </header>
      {(present.length > 0 || (object.reason_code && !caps.error)) && (
        <ScrollFade surface="bg" contentClassName="gap-2 px-3 py-2.5">
          {/* A probe that failed as a whole says so once, above the cards. */}
          {object.reason_code && !caps.error && <p className="text-xs text-bad-text">{errorText(object.reason_code, object.reason_params, t('caps.status.failed'))}</p>}
          {present.length > 0 && (
            <ul className="flex flex-wrap gap-1">
              {present.map(series => {
                const meaning = seriesMeaning(series, tTelemetry);
                return (
                  <Tooltip key={series.name} content={meaning} disabled={!meaning}>
                    <li tabIndex={0} className="min-w-0 max-w-full truncate rounded bg-panel-2 px-1.5 font-mono text-[11px] leading-5 text-code-fg">
                      {series.name}
                    </li>
                  </Tooltip>
                );
              })}
            </ul>
          )}
        </ScrollFade>
      )}
      {!emptyClean && missing.length > 0 && (
        <div className="shrink-0 border-t border-panel-2/60 px-3 py-1.5">
          <Tooltip content={<ul className="flex flex-col gap-0.5">{missing.map(series => <li key={series.name}><span className="font-mono">{series.name}</span> {seriesMeaning(series, tTelemetry)}</li>)}</ul>}>
            <span tabIndex={0} className="w-fit text-xs text-dim">{t(present.length ? 'caps.missing' : 'caps.checked', { count: missing.length })}</span>
          </Tooltip>
        </div>
      )}
    </section>
  );
}
