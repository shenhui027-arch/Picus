import { Suspense } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useSearchParams } from 'react-router';
import { observationWindow } from '../telemetry/links';
import { useAssetJump } from './AssetReturn';
import { useTimezone } from '../../lib/session';
import { BlockError, Button, panelHeightClass, ScrollFade, Tooltip, useArrivals } from '../../ui';
import { cx } from '../../ui/cx';
import { HomePanel, Quiet, SkeletonRows } from '../home/parts';
import { IncidentStatusPill, incidentTitle, SeverityBadge } from '../incidents/parts';
import { formatTime } from '../incidents/time';
import { useCursorPages } from '../telemetry/common';
import { useRelatedIncidents, type RelatedIncident } from './api';
import { Missing } from './blocks';

const open = (incident: RelatedIncident) => incident.status === 'firing' || incident.status === 'acknowledged';

function Row({ incident, arrived, jump, time }: { incident: RelatedIncident; arrived: boolean; jump: ReturnType<typeof useAssetJump>; time: string }) {
  const { t } = useTranslation('devices');
  const { t: ti } = useTranslation('incidents');
  const timezone = useTimezone();
  const title = incidentTitle(incident, ti);
  const via = incident.match !== 'direct' && incident.via && t(`incidents.via.${incident.match}`, { name: incident.via.name });
  // An open incident is dated by its start, a finished one by when it ended.
  const at = open(incident) ? incident.started_at : (incident.closed_at ?? incident.resolved_at ?? incident.last_seen_at);
  return (
    <li className={cx('border-t border-panel-2 first:border-t-0', arrived && 'ui-reveal')}>
      <Link
        to={`/incidents/${incident.id}${time}`}
        state={jump}
        data-quiet-focus
        className="motion-fast grid grid-cols-[30px_minmax(0,1fr)] items-start gap-x-3 px-4 py-2.5 text-[13px] transition-colors hover:bg-panel-2 focus-visible:bg-panel-2 @[360px]:grid-cols-[30px_minmax(0,1fr)_auto]"
      >
        <span className="pt-px"><SeverityBadge severity={incident.severity} /></span>
        <span className="flex min-w-0 flex-col gap-0.5">
          <Tooltip content={title}><span className="line-clamp-2 font-medium leading-5 [overflow-wrap:anywhere]">{title}</span></Tooltip>
          <span className="flex min-w-0 items-center gap-1.5 text-xs text-muted">
            <IncidentStatusPill status={incident.status} />
            <span className="shrink-0 tabular-nums text-dim">#{incident.id}</span>
            {via && <Tooltip content={via}><span className="truncate">{via}</span></Tooltip>}
          </span>
        </span>
        <time dateTime={at} className="col-start-2 whitespace-nowrap pt-px text-xs tabular-nums text-muted @[360px]:col-start-3">{formatTime(at, timezone)}</time>
      </Link>
    </li>
  );
}

function Group({ label, items, arrived }: { label: string; items: RelatedIncident[]; arrived: (id: number) => boolean }) {
  const jump = useAssetJump();
  const [params] = useSearchParams();
  const { interval, seconds } = observationWindow(params);
  const time = interval ? `?from=${interval.from}&to=${interval.to}` : seconds ? `?range=${seconds}` : '';
  if (items.length === 0) return null;
  return (
    <div className="flex flex-col">
      <h3 className="flex items-center gap-1.5 border-b border-panel-2 bg-panel-2/40 px-4 py-1.5 text-xs font-medium text-muted">
        {label}<span className="tabular-nums">{items.length}</span>
      </h3>
      <ul>{items.map(item => <Row key={item.id} incident={item} jump={jump} time={time} arrived={arrived(item.id)} />)}</ul>
    </div>
  );
}

/**
 * The incidents tied to one asset, open ones first. `path` is the asset's API path ("hosts/3",
 * "middleware/12", "services/7"); `scope` picks the words for how incidents are tied to it.
 */
export function RelatedIncidents({ path, scope, className }: { path: string; scope: 'host' | 'middleware' | 'service'; className?: string }) {
  const { t } = useTranslation('devices');
  const { t: ui } = useTranslation('ui');
  const pages = useCursorPages(path);
  const query = useRelatedIncidents(path, pages.cursor);
  const { data } = query;
  const items = data?.items ?? [];
  const active = items.filter(item => !item.ambiguous && open(item));
  const recent = items.filter(item => !item.ambiguous && !open(item));
  const uncertain = items.filter(item => item.ambiguous);
  const isNew = useArrivals(data ? items.map(item => item.id) : undefined);
  const days = data?.window_days;
  const hint = [t(`incidents.hint.${scope}`), days ? t('incidents.hint.recent', { count: days }) : ''].filter(Boolean).join(' ');
  const next = data?.next_cursor;
  const paged = pages.page > 0 || !!next;
  const arrived = (id: number) => !paged && isNew(id);
  const notice = [
    data && query.isError && t('stale'),
    data?.state === 'not_in_topology' && t('incidents.notInTopology'),
    data?.truncated && t(`incidents.${data.truncated_reason ?? 'truncated'}`, { scanned: data.scanned, shown: items.length, defaultValue: t('incidents.truncated') }),
  ].filter(Boolean).join(' ');
  const controls = paged && (
    <nav aria-label={ui('pagination.label')} className="flex items-center gap-1.5">
      <Button size="sm" onClick={pages.prev} disabled={!pages.page}>{ui('pagination.previous')}</Button>
      <span aria-live="polite" className="text-xs tabular-nums text-muted">{t('incidents.page', { page: pages.page + 1 })}</span>
      <Button size="sm" onClick={() => next && pages.next(next)} disabled={!next}>{ui('pagination.next')}</Button>
    </nav>
  );
  return (
    <HomePanel title={t(scope === 'host' ? 'host.related' : 'incidents.title')} hint={hint} action={controls} className={className}>
      {notice && (
        data?.truncated_reason === 'page_limit' && !query.isError && data.state === 'ok'
          ? <p className="border-b border-panel-2 px-4 py-2 text-xs leading-5 text-muted">{notice}</p>
          : <Missing>{notice}</Missing>
      )}
      {query.isPending && <SkeletonRows rows={3} lead />}
      {query.isError && !data && <BlockError message={query.error.message} onRetry={() => void query.refetch()} />}
      {data && items.length === 0 && !notice && (
        paged ? <Missing>{t('incidents.noMore')}</Missing> : <Quiet>{t('incidents.none', { count: days ?? 7 })}</Quiet>
      )}
      {items.length > 0 && (
        // Rows load incident translations after the response. Keep the surrounding page and its open drawers mounted.
        <Suspense fallback={<SkeletonRows rows={3} lead />}>
          <ScrollFade key={pages.cursor} className={cx(
            panelHeightClass(scope === 'middleware' ? 'lg' : 'sm', 'max'),
            scope === 'service' && '@[1040px]/service:basis-56 @[1040px]/service:max-h-none',
          )}>
            <Group label={t('incidents.active')} items={active} arrived={arrived} />
            <Group label={t('incidents.ambiguous')} items={uncertain} arrived={arrived} />
            <Group label={days ? t('host.recentDays', { days }) : t('incidents.recent')} items={recent} arrived={arrived} />
          </ScrollFade>
        </Suspense>
      )}
    </HomePanel>
  );
}
