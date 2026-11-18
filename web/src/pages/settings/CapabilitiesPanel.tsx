import { RefreshCw } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { formatRecent } from '../../lib/format';
import { useSystemInfo } from '../../lib/session';
import { Badge, Button, EmptyState, IconButton, Panel, Spinner, StatusPill, Tooltip, type Tone } from '../../ui';
import { useCapabilities, useRefreshCapabilities, useSources, type Capabilities, type ObjectCaps } from './api';

const statusTone: Record<ObjectCaps['status'], Tone> = { available: 'ok', absent: 'neutral', failed: 'bad' };

/** Settings → data sources: which hosts, containers, pods and processes the metrics source can show. */
export function CapabilitiesPanel() {
  const { t } = useTranslation('datasources');
  const system = useSystemInfo();
  const changedAt = useSources().data?.items.reduce<string | undefined>((latest, source) => (source.updated_at && (!latest || Date.parse(source.updated_at) > Date.parse(latest)) ? source.updated_at : latest), undefined);
  const caps = useCapabilities(changedAt);
  const refresh = useRefreshCapabilities();
  const data = caps.data;

  const actions = (
    <span className="flex items-center gap-2 text-xs text-dim">
      {data && <span>{t('caps.probed', { source: data.source || '—', when: formatRecent(data.probed_at, system.data?.site.timezone) })}</span>}
      <IconButton label={t('caps.refresh')} disabled={refresh.isPending} onClick={() => refresh.mutate()}>
        <span key={refresh.isPending ? 'busy' : 'idle'} className="ui-swap grid place-items-center">
          {refresh.isPending ? <Spinner /> : <RefreshCw size={14} aria-hidden />}
        </span>
      </IconButton>
    </span>
  );

  return (
    <Panel title={t('caps.title')} actions={actions}>
      {caps.isPending && <div className="grid gap-3 p-4 sm:grid-cols-2">{[0, 1, 2, 3].map(i => <span key={i} aria-hidden className="ui-skeleton h-24 rounded-lg" />)}</div>}
      {caps.isError && (
        <EmptyState tone="bad" title={t('caps.failed')} action={<Button size="sm" onClick={() => void caps.refetch()}>{t('retry')}</Button>}>{caps.error.message}</EmptyState>
      )}
      {data && (
        <div key={data.probed_at} className="page-enter flex flex-col gap-3 p-4">
          {data.error && <p role="alert" className="text-[13px] text-bad-text">{data.error}</p>}
          <div className="grid gap-3 sm:grid-cols-2">
            {data.objects.map(object => <ObjectCard key={object.object} object={object} caps={data} />)}
          </div>
        </div>
      )}
    </Panel>
  );
}

function ObjectCard({ object, caps }: { object: ObjectCaps; caps: Capabilities }) {
  const { t } = useTranslation('datasources');
  const present = object.series.filter(series => series.present);
  const missing = object.series.filter(series => !series.present);
  const bound = caps.hosts.filter(host => host.label);
  const unbound = caps.hosts.filter(host => !host.label);
  return (
    <section className="flex min-w-0 flex-col gap-2 rounded-lg border border-panel-2 bg-bg/40 p-3">
      <header className="flex items-center gap-2">
        <span className="font-semibold">{t(`caps.object.${object.object}`)}</span>
        <StatusPill tone={statusTone[object.status]}>{t(`caps.status.${object.status}`)}</StatusPill>
        {object.schema && <span className="truncate font-mono text-xs text-dim">{object.schema}</span>}
        {object.object === 'host' && object.status === 'available' && caps.hosts.length > 0 && (
          <Tooltip content={unbound.length ? t('caps.unbound', { names: unbound.map(host => host.device).join('、') }) : t('caps.allBound')}>
            <span tabIndex={0} className="ml-auto inline-flex">
              <Badge tone={unbound.length ? 'warn' : 'ok'}>{t('caps.bound', { bound: bound.length, total: caps.hosts.length })}</Badge>
            </span>
          </Tooltip>
        )}
      </header>
      {object.reason && <p className="text-xs text-bad-text">{object.reason}</p>}
      {present.length > 0 && (
        <ul className="flex flex-wrap gap-1">
          {present.map(series => (
            <li key={series.name} className="min-w-0 max-w-full">
              <Tooltip content={series.meaning}>
                <span tabIndex={0} className="block truncate rounded bg-panel-2 px-1.5 font-mono text-[11px] leading-5 text-code-fg">{series.name}</span>
              </Tooltip>
            </li>
          ))}
        </ul>
      )}
      {missing.length > 0 && (
        <Tooltip content={missing.map(series => `${series.name}：${series.meaning}`).join('\n')}>
          <span tabIndex={0} className="w-fit text-xs text-dim">{t(present.length ? 'caps.missing' : 'caps.checked', { count: missing.length })}</span>
        </Tooltip>
      )}
    </section>
  );
}
