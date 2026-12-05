import { TriangleAlert } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, BlockError, Button, InfoTip, StatusPill, Table, TBody, Td, Th, THead, Tooltip, Tr, type Tone } from '../../ui';
import { HomePanel } from '../home/parts';
import { byObject, restartDays, useRestarts } from '../restarts/api';
import { markOf, RestartMark } from '../restarts/RestartMark';
import { useHostContainers, type ContainerPort, type HostContainers } from './api';
import { Missing, Rows } from './blocks';
import { formatAt } from './format';

const stateTone: Record<string, Tone> = { running: 'ok', restarting: 'warn', dead: 'bad' };
const knownStates = ['running', 'created', 'exited', 'paused', 'restarting', 'dead', 'unknown'];
const maxPorts = 3;
/** Rows shown before the list is opened in full: a host can hold hundreds of containers. */
const previewRows = 12;

/** "8080→80/tcp", or "80/tcp" for a port the container exposes without publishing it. */
function portText(port: ContainerPort): string {
  const inside = `${port.container_port}/${port.protocol}`;
  return port.host_port ? `${port.host_port}→${inside}` : inside;
}

function Ports({ ports }: { ports: ContainerPort[] | null }) {
  const { t } = useTranslation('devices');
  if (!ports || ports.length === 0) return <span className="text-dim">{t('containers.dash')}</span>;
  // A port published on IPv4 and IPv6 is listed twice by the runtime; it reads as one.
  const all = [...new Set(ports.map(portText))];
  const shown = all.slice(0, maxPorts).join(', ');
  return (
    <Tooltip content={all.join(', ')}>
      <span tabIndex={0} className="whitespace-nowrap rounded-sm font-mono text-xs outline-offset-2">
        {shown}
        {all.length > maxPorts && <span className="ml-1 text-muted">{t('containers.more', { count: all.length - maxPorts })}</span>}
      </span>
    </Tooltip>
  );
}

/** The one sentence for how collection stands when it did not succeed (off, failed, never reported), or that nothing is running. */
function StateLine({ data, panel = false }: { data: HostContainers; panel?: boolean }) {
  const { t } = useTranslation('devices');
  const line = 'text-[13px] leading-5';
  switch (data.state) {
    case 'not_enabled':
      return panel ? <Missing>{t('containers.notEnabled')}</Missing> : <p className={`${line} text-muted`}>{t('containers.notEnabled')}</p>;
    case 'failed': {
      const reason = t(`containers.reason.${data.reason}`, { defaultValue: data.reason || t('containers.reason.unknown') });
      const msg = data.detail ? `${t('containers.failed', { reason })}: ${data.detail}` : t('containers.failed', { reason });
      return panel ? (
        <BlockError message={msg} />
      ) : (
        <BlockError message={msg} className="px-0 py-1" />
      );
    }
    case 'unknown':
      return panel ? <Missing>{t('containers.unknown')}</Missing> : <p className={`${line} text-dim`}>{t('containers.unknown')}</p>;
    default:
      return panel ? <Missing>{t('containers.none')}</Missing> : <p className={`${line} text-muted`}>{t('containers.none')}</p>;
  }
}

/** The containers on one host, as its Edge last listed them. */
export function ContainersPanel({ deviceId, timezone, variant = 'section' }: { deviceId: number; timezone: string | undefined; variant?: 'section' | 'panel' }) {
  const { t } = useTranslation(['devices', 'topology']);
  const query = useHostContainers(deviceId);
  const data = query.data;
  const [expanded, setExpanded] = useState(false);
  // The host's restart records, shared with its restarts panel: each container carries its own count.
  const restarts = byObject(useRestarts({ deviceIds: [deviceId] }).data?.items);
  const all = data?.items ?? [];
  const items = expanded ? all : all.slice(0, previewRows);
  const refreshStale = data && query.isError ? t('stale') : undefined;

  const table = data && items.length > 0 && (
    <Table aria-label={t('containers.title')} className="min-w-[540px]">
      <THead>
        <tr>
          <Th>{t('containers.columns.name')}</Th>
          <Th>{t('containers.columns.image')}</Th>
          <Th>{t('containers.columns.state')}</Th>
          <Th>{t('containers.columns.started')}</Th>
          <Th>{t('containers.columns.ports')}</Th>
        </tr>
      </THead>
      <TBody>
        {items.map((item, index) => (
          <Tr key={item.id} className={index >= previewRows ? 'ui-reveal' : undefined}>
            <Td className="max-w-[180px]">
              <span className="flex min-w-0 items-center gap-1.5">
                <Tooltip content={item.container_id}>
                  <span tabIndex={0} className="truncate rounded-sm font-mono text-xs font-medium text-fg outline-offset-2">{item.name}</span>
                </Tooltip>
                <RestartMark mark={markOf(restarts.get(`container/${deviceId}/${item.container_id}`))} days={restartDays} />
              </span>
              {item.pod && (() => {
                const podLabel = item.namespace ? `${item.namespace}/${item.pod}` : item.pod;
                return (
                  <Tooltip content={podLabel}>
                    <span tabIndex={0} className="block truncate rounded-sm text-xs text-muted outline-offset-2">{podLabel}</span>
                  </Tooltip>
                );
              })()}
            </Td>
            <Td className="max-w-[200px]">
              {item.image ? (
                <Tooltip content={item.image}>
                  <span tabIndex={0} className="block truncate rounded-sm font-mono text-xs text-muted outline-offset-2">{item.image}</span>
                </Tooltip>
              ) : (
                <span className="block truncate font-mono text-xs text-muted">{t('containers.dash')}</span>
              )}
            </Td>
            <Td>
              <StatusPill tone={data.state === 'collected' ? (stateTone[item.state] ?? 'neutral') : 'neutral'}>
                {t(`containers.state.${knownStates.includes(item.state) ? item.state : 'unknown'}`)}
              </StatusPill>
            </Td>
            <Td className="whitespace-nowrap text-xs text-muted">
              {item.started_at ? formatAt(item.started_at, timezone) : <span className="text-dim">{t('containers.dash')}</span>}
            </Td>
            <Td><Ports ports={item.ports} /></Td>
          </Tr>
        ))}
      </TBody>
    </Table>
  );

  const expandToggle = all.length > previewRows && (
    <Button size="sm" className="w-fit" aria-expanded={expanded} onClick={() => setExpanded(!expanded)}>
      {expanded ? t('containers.showLess') : t('containers.showAll', { count: all.length })}
    </Button>
  );

  if (variant === 'panel') {
    const action = data && (data.dropped > 0 || data.stale) ? (
      <span className="inline-flex items-center gap-2">
        {data.dropped > 0 && <InfoTip>{t('containers.dropped', { count: data.dropped })}</InfoTip>}
        {data.stale && (data.observed_at ? (
          <Tooltip content={t('containers.observedAt', { time: formatAt(data.observed_at, timezone) })}>
            <span tabIndex={0} className="inline-flex rounded outline-offset-2"><Badge>{t('containers.stale')}</Badge></span>
          </Tooltip>
        ) : (
          <Badge>{t('containers.stale')}</Badge>
        ))}
      </span>
    ) : undefined;
    return (
      <HomePanel title={t('containers.title')} count={data?.state === 'collected' ? data.total : undefined} warning={refreshStale} action={action}>
        {query.isPending && <Rows count={3} height="h-7" />}
        {query.isError && !data && <BlockError message={t('containers.loadFailed', { reason: query.error.message })} onRetry={() => void query.refetch()} />}
        {data && all.length === 0 && <StateLine data={data} panel />}
        {data && data.state !== 'collected' && all.length > 0 && (
          <div className="flex flex-col gap-1 border-b border-panel-2 px-4 py-3">
            <StateLine data={data} />
            <p className="text-[13px] leading-5 text-muted">
              {data.observed_at ? t('containers.lastResult', { time: formatAt(data.observed_at, timezone) }) : t('containers.lastResultUndated')}
            </p>
          </div>
        )}
        {table && <div className="ui-reveal overflow-x-auto">{table}</div>}
        {expandToggle && <div className="border-t border-panel-2 px-4 py-2.5">{expandToggle}</div>}
      </HomePanel>
    );
  }

  return (
    <div className="flex flex-col gap-1.5 border-t border-panel-2 pt-3 first:border-t-0 first:pt-0">
      <h3 className="flex min-h-6 items-center gap-1.5 text-[13px] font-semibold leading-5 text-muted">
        <span>{t('containers.title')}</span>
        {data?.state === 'collected' && <span className="font-normal tabular-nums text-dim">{data.total}</span>}
        {data && data.dropped > 0 && <InfoTip>{t('containers.dropped', { count: data.dropped })}</InfoTip>}
        {refreshStale && (
          <Tooltip content={refreshStale}>
            <span tabIndex={0} aria-label={refreshStale} className="ui-reveal grid size-5 place-items-center rounded text-warn">
              <TriangleAlert size={13} aria-hidden />
            </span>
          </Tooltip>
        )}
        {data?.stale && (data.observed_at ? (
          <Tooltip content={t('containers.observedAt', { time: formatAt(data.observed_at, timezone) })}>
            <span tabIndex={0} className="ml-auto inline-flex rounded outline-offset-2"><Badge>{t('containers.stale')}</Badge></span>
          </Tooltip>
        ) : (
          <span className="ml-auto"><Badge>{t('containers.stale')}</Badge></span>
        ))}
      </h3>

      {query.isPending && (
        <div role="status" aria-label={t('containers.loading')} className="flex flex-col gap-1.5">
          {[0, 1, 2].map(row => <span key={row} aria-hidden className="ui-skeleton h-7 rounded-md" />)}
        </div>
      )}
      {query.isError && !data && (
        <BlockError message={t('containers.loadFailed', { reason: query.error.message })} onRetry={() => void query.refetch()} retryLabel={t('list.retry')} className="px-0 py-1" />
      )}
      {data && (data.state !== 'collected' || all.length === 0) && <StateLine data={data} />}
      {data && data.state !== 'collected' && all.length > 0 && (
        <p className="text-[13px] leading-5 text-muted">
          {data.observed_at ? t('containers.lastResult', { time: formatAt(data.observed_at, timezone) }) : t('containers.lastResultUndated')}
        </p>
      )}
      {table && <div className="ui-reveal -mx-4 overflow-x-auto">{table}</div>}
      {expandToggle}
    </div>
  );
}
