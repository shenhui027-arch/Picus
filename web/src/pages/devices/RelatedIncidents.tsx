import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Tooltip, useArrivals } from '../../ui';
import { cx } from '../../ui/cx';
import { HomePanel, Quiet, SkeletonRows } from '../home/parts';
import { IncidentStatusPill, incidentTitle, SeverityBadge } from '../incidents/parts';
import { formatTime, useTimezone } from '../incidents/time';
import { useRelatedIncidents, type RelatedIncident } from './api';
import { BlockError, Missing } from './blocks';

const open = (incident: RelatedIncident) => incident.status === 'firing' || incident.status === 'acknowledged';

function Row({ incident, arrived }: { incident: RelatedIncident; arrived: boolean }) {
  const { t } = useTranslation('devices');
  const { t: ti } = useTranslation('incidents');
  const timezone = useTimezone();
  const title = incidentTitle(incident, ti);
  // An open incident is dated by its start, a finished one by when it ended.
  const at = open(incident) ? incident.started_at : (incident.resolved_at ?? incident.closed_at ?? incident.last_seen_at);
  return (
    <li className={cx('border-t border-panel-2 first:border-t-0', arrived && 'ui-reveal')}>
      <Link
        to={`/incidents/${incident.id}`}
        data-quiet-focus
        className="motion-fast grid grid-cols-[30px_minmax(0,1fr)_auto] items-start gap-x-3 px-4 py-2.5 text-[13px] transition-colors hover:bg-panel-2 focus-visible:bg-panel-2"
      >
        <span className="pt-px"><SeverityBadge severity={incident.severity} /></span>
        <span className="flex min-w-0 flex-col gap-0.5">
          <Tooltip content={title}><span className="truncate font-medium leading-5">{title}</span></Tooltip>
          <span className="flex min-w-0 items-center gap-1.5 text-xs text-muted">
            <IncidentStatusPill status={incident.status} />
            {incident.match !== 'direct' && incident.via && (
              <span className="truncate">{t(`incidents.via.${incident.match}`, { name: incident.via.name })}</span>
            )}
          </span>
        </span>
        <time dateTime={at} className="whitespace-nowrap pt-px text-xs tabular-nums text-dim">{formatTime(at, timezone)}</time>
      </Link>
    </li>
  );
}

function Group({ label, items, arrived }: { label: string; items: RelatedIncident[]; arrived: (id: number) => boolean }) {
  if (items.length === 0) return null;
  return (
    <div className="flex flex-col">
      <h3 className="flex items-center gap-1.5 border-b border-panel-2 bg-panel-2/40 px-4 py-1.5 text-xs font-medium text-dim">
        {label}<span className="tabular-nums">{items.length}</span>
      </h3>
      <ul>{items.map(item => <Row key={item.id} incident={item} arrived={arrived(item.id)} />)}</ul>
    </div>
  );
}

/**
 * The incidents tied to one asset, open ones first. `path` is the asset's API path ("hosts/3",
 * "middleware/12"); `scope` picks the words for how incidents are tied to it ("host" or "middleware").
 */
export function RelatedIncidents({ path, scope, className }: { path: string; scope: 'host' | 'middleware'; className?: string }) {
  const { t } = useTranslation('devices');
  const query = useRelatedIncidents(path);
  const { data } = query;
  const items = data?.items ?? [];
  const active = items.filter(open);
  const recent = items.filter(item => !open(item));
  const arrived = useArrivals(data ? items.map(item => item.id) : undefined);
  const days = data?.window_days;
  const hint = [t(`incidents.hint.${scope}`), days ? t('incidents.hint.recent', { count: days }) : ''].filter(Boolean).join(' ');
  const warning = data?.truncated ? t('incidents.truncated') : data?.state === 'not_in_topology' ? t(`incidents.notInTopology.${scope}`) : data && query.isError ? t('stale') : undefined;
  return (
    <HomePanel title={t('incidents.title')} hint={hint} count={data ? active.length : undefined} warning={warning} className={className}>
      {data ? (
        items.length === 0 ? (
          data.state === 'not_in_topology' ? <Missing>{t(`incidents.noneUntracked.${scope}`)}</Missing> : <Quiet>{t('incidents.none', { count: days ?? 7 })}</Quiet>
        ) : (
          <div className="flex flex-col">
            <Group label={t('incidents.active')} items={active} arrived={arrived} />
            <Group label={t('incidents.recent')} items={recent} arrived={arrived} />
          </div>
        )
      ) : query.isError ? (
        <BlockError message={query.error.message} onRetry={() => void query.refetch()} />
      ) : (
        <SkeletonRows rows={3} lead />
      )}
    </HomePanel>
  );
}
