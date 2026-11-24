import type { UseQueryResult } from '@tanstack/react-query';
import { ChevronRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatDateTime, formatDuration } from '../../lib/format';
import { Ago, Count, Swap, Tooltip, useArrivals, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { useIncidentGroups, type Incident } from '../incidents/api';
import { assigneeName, incidentDuration, incidentTitle, SeverityBadge } from '../incidents/parts';
import { formatTime, useTimezone } from '../incidents/time';
import type { ActiveIncident, FindingStatus, HomeAlert, HomeIncidents } from './api';
import { Dot, HomePanel, PanelError, panelLink, Quiet, SkeletonRows, useDepartures } from './parts';

const findingTone: Record<FindingStatus, Tone> = {
  queued: 'info',
  investigating: 'info',
  awaiting_review: 'accent',
  confirmed: 'ok',
  rejected: 'neutral',
  inconclusive: 'neutral',
  failed: 'neutral',
  skipped: 'neutral',
};
const findingText: Partial<Record<FindingStatus, string>> = {
  queued: 'text-info',
  investigating: 'text-info',
  awaiting_review: 'text-accent-text',
  confirmed: 'text-ok',
};

/** An investigation that was never started says nothing worth a line. */
const hasFinding = (incident: ActiveIncident) => !!incident.finding && incident.finding.status !== 'skipped';

/** Where the AI investigation stands, and its root cause in one line when it reached one. */
function Finding({ incident }: { incident: ActiveIncident }) {
  const { t } = useTranslation(['home', 'investigate']);
  const { finding } = incident;
  if (!finding || !hasFinding(incident)) return null;
  const status = (
    <span className={cx('shrink-0 whitespace-nowrap', findingText[finding.status] ?? 'text-dim')}>
      {t(`investigate:status.${finding.status}`)}
    </span>
  );
  return (
    <Swap token={`${finding.status}:${finding.root_cause}:${finding.no_fault ?? ''}`} className="flex min-w-0 items-center gap-1.5">
      <Dot tone={findingTone[finding.status]} className={finding.status === 'investigating' ? 'home-pulse' : undefined} />
      {status}
      {finding.root_cause && <span className="truncate text-muted">{finding.root_cause}</span>}
      {!finding.root_cause && finding.no_fault && (
        <span className="truncate text-muted">
          {t('investigate:noFault')} · {finding.no_fault}
        </span>
      )}
    </Swap>
  );
}

function IncidentRow({ incident, arrived, gone, onGone }: {
  incident: ActiveIncident;
  arrived: boolean;
  gone: boolean;
  onGone: () => void;
}) {
  const { t } = useTranslation('home');
  const { t: ti } = useTranslation('incidents');
  const assignee = assigneeName(incident);
  const title = incidentTitle(incident, ti);
  const owner = <span className={assignee ? '' : 'text-dim'}>{assignee || t('incidents.unassigned')}</span>;

  return (
    <li
      className={cx(
        'group relative border-t border-panel-2 first:border-t-0',
        arrived && !gone && 'ui-reveal',
        gone && 'ui-leave',
      )}
      onAnimationEnd={gone ? event => { if (event.target === event.currentTarget) onGone(); } : undefined}
    >
      <Link
        to={`/incidents/${incident.id}`}
        className={cx(
          'motion-fast grid grid-cols-[30px_minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1 px-4 py-2.5 text-[13px] transition-colors hover:bg-panel-2 focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]',
          '@[640px]:grid-cols-[30px_minmax(0,1.15fr)_minmax(0,1fr)_76px_84px]',
        )}
        data-quiet-focus
      >
        <span className="self-start pt-px @[640px]:self-center">
          <SeverityBadge severity={incident.severity} />
        </span>
        <span className="flex min-w-0 flex-col">
          <Tooltip content={title}>
            <span className="truncate font-medium">{title}</span>
          </Tooltip>
          <span className="flex min-w-0 items-center gap-1.5 text-xs text-muted">
            {incident.service && <span className="min-w-0 shrink truncate font-mono">{incident.service}</span>}
            <span className="shrink-0 whitespace-nowrap text-dim">
              {incident.firing_count > 0
                ? t('incidents.alerts', { count: incident.firing_count })
                : t('current.noFiring')}
            </span>
            <span
              title={assignee || t('incidents.unassigned')}
              className="min-w-0 flex-initial truncate @[640px]:hidden"
            >
              · {owner}
            </span>
          </span>
        </span>
        <span
          className={cx(
            'col-span-2 col-start-2 row-start-2 min-w-0 text-xs @[640px]:col-span-1 @[640px]:col-start-3 @[640px]:row-start-1 @[640px]:text-[13px]',
            hasFinding(incident) ? 'flex' : 'hidden @[640px]:flex',
          )}
        >
          <Finding incident={incident} />
        </span>
        <span className="col-start-3 row-start-1 whitespace-nowrap text-right tabular-nums text-muted @[640px]:col-start-4">
          {formatDuration(incidentDuration(incident))}
        </span>
        <span title={assignee || t('incidents.unassigned')} className="hidden min-w-0 truncate text-right @[640px]:block">
          {owner}
        </span>
      </Link>
    </li>
  );
}

function UnmergedAlertRow({ alert, timezone, arrived, gone, onGone }: {
  alert: HomeAlert;
  timezone: string | undefined;
  arrived: boolean;
  gone: boolean;
  onGone: () => void;
}) {
  const { t } = useTranslation('incidents');
  const title = incidentTitle(alert, t);
  const firing = alert.activity ? alert.activity.status === 'firing' : alert.status === 'firing';
  const statusText = firing ? t('alerts.status.firing') : t('alerts.status.resolving');
  const lastAt = alert.activity?.last_triggered_at ?? alert.started_at;
  const triggerCount = alert.activity?.trigger_count ?? alert.alert_count;

  return (
    <li
      className={cx(
        'group relative grid grid-cols-[30px_minmax(0,1fr)_auto] items-center gap-x-3 gap-y-0.5 border-t border-panel-2 px-4 py-2.5 text-[13px]',
        '@[640px]:grid-cols-[30px_minmax(0,1fr)_auto_minmax(80px,auto)]',
        'motion-fast transition-colors hover:bg-panel-2 has-[[data-row-link]:focus-visible]:bg-panel-2 has-[[data-row-link]:focus-visible]:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]',
        arrived && !gone && 'ui-reveal',
        gone && 'ui-leave',
      )}
      onAnimationEnd={gone ? event => { if (event.target === event.currentTarget) onGone(); } : undefined}
    >
      <span className="col-start-1 row-start-1 self-start pt-px @[640px]:row-span-2 @[640px]:self-center @[640px]:pt-0">
        <SeverityBadge severity={alert.severity} />
      </span>
      <span className="col-start-2 row-start-1 min-w-0">
        <Link
          to={`/incidents/${alert.id}`}
          data-row-link
          data-quiet-focus
          className="block min-w-0 font-medium after:absolute after:inset-0 after:content-['']"
        >
          <Tooltip content={title}>
            <span className="relative z-10 block truncate">{title}</span>
          </Tooltip>
        </Link>
      </span>
      <span className="col-start-2 row-start-2 min-w-0 text-xs text-muted">
        <Swap token={String(triggerCount)} className="block truncate tabular-nums">
          {t('alerts.triggered', { count: triggerCount })}
        </Swap>
      </span>
      <span className="col-start-3 row-start-1 justify-self-end text-xs @[640px]:row-span-2 @[640px]:self-center @[640px]:justify-self-start @[640px]:text-[13px]">
        <Swap token={firing ? 'firing' : 'resolving'} className="inline-flex items-center gap-1.5 whitespace-nowrap">
          <Dot tone={firing ? 'bad' : 'neutral'} />
          <span className={firing ? 'text-fg' : 'text-muted'}>{statusText}</span>
        </Swap>
      </span>
      <Tooltip content={formatDateTime(lastAt, timezone)}>
        <time
          dateTime={lastAt}
          tabIndex={0}
          className="relative z-10 col-start-3 row-start-2 justify-self-end whitespace-nowrap rounded-sm text-right text-xs tabular-nums text-muted outline-offset-2 @[640px]:col-start-4 @[640px]:row-span-2 @[640px]:row-start-1 @[640px]:self-center @[640px]:text-[13px]"
        >
          {t('alerts.lastTriggered', { time: formatTime(lastAt, timezone) })}
        </time>
      </Tooltip>
      {alert.related_fault && (
        <span className="col-span-2 col-start-2 row-start-3 flex min-w-0 items-center gap-1.5 pt-0.5 text-xs text-muted @[640px]:col-span-3 @[640px]:col-start-2">
          <Tooltip content={alert.related_fault.title}>
            <span tabIndex={0} className="relative z-10 truncate rounded-sm outline-offset-2">
              {t('alerts.relatedFault', { title: alert.related_fault.title })}
            </span>
          </Tooltip>
          <span aria-hidden className="shrink-0 text-dim">·</span>
          <Link
            to={`/incidents/${alert.related_fault.report_incident_id}?report=${alert.related_fault.report_id}#investigation`}
            className="motion-fast relative z-10 shrink-0 whitespace-nowrap rounded-sm text-accent-fg outline-offset-2 transition-colors hover:text-accent-text"
          >
            {t('alerts.viewAnalysis')}
          </Link>
        </span>
      )}
    </li>
  );
}

function ResolvedIncidentRow({ incident, timezone }: { incident: Incident; timezone: string | undefined }) {
  const { t: ti } = useTranslation('incidents');
  const title = incidentTitle(incident, ti);
  const resolvedAt = incident.resolved_at ?? incident.closed_at ?? incident.last_seen_at;

  return (
    <li className="group border-t border-panel-2 first:border-t-0">
      <Link
        to={`/incidents/${incident.id}`}
        data-quiet-focus
        className="motion-fast flex items-center gap-2.5 px-4 py-2 text-[13px] transition-colors hover:bg-panel-2/70 focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]"
      >
        <Dot tone="ok" />
        <span className="shrink-0 rounded bg-panel-2 px-1.5 text-[11px] font-medium leading-4 text-muted">
          {incident.severity}
        </span>
        <Tooltip content={title}>
          <span className="min-w-0 flex-1 truncate text-muted transition-colors group-hover:text-fg">
            {title}
          </span>
        </Tooltip>
        {incident.service && (
          <span className="hidden max-w-[140px] shrink-0 truncate font-mono text-xs text-dim @[520px]:inline">
            {incident.service}
          </span>
        )}
        <span className="hidden shrink-0 whitespace-nowrap text-xs tabular-nums text-dim @[420px]:inline">
          {formatDuration(incidentDuration(incident))}
        </span>
        <Ago at={resolvedAt} timezone={timezone} className="shrink-0 whitespace-nowrap text-xs tabular-nums text-dim" />
      </Link>
    </li>
  );
}

/** Merged overview of ongoing incidents and unmerged active alerts under a consistent read snapshot. */
export function CurrentPanel({ query, className }: { query: UseQueryResult<HomeIncidents>; className?: string }) {
  const { t } = useTranslation(['home', 'incidents']);
  const timezone = useTimezone();
  const { data } = query;
  const ok = data?.state === 'ok';
  const incidents = ok ? (data.items ?? []) : undefined;
  const unmerged = ok ? (data.unmerged_alerts ?? []) : undefined;
  const alertTotal = ok ? (data.active_alert_total ?? data.firing_alerts ?? 0) : undefined;
  const moreIncidents = ok ? Math.max(0, data.total - (data.items?.length ?? 0)) : 0;

  const arrivedIncidents = useArrivals(incidents?.map(item => item.id));
  const incidentDep = useDepartures(incidents, item => String(item.id));
  const arrivedAlerts = useArrivals(unmerged?.map(item => item.id));
  const alertDep = useDepartures(unmerged, item => String(item.id));

  const emptyIncidents = !incidents || (incidents.length === 0 && incidentDep.rows.length === 0);
  const emptyUnmerged = !unmerged || (unmerged.length === 0 && alertDep.rows.length === 0);
  const activeCount = (incidents?.length ?? 0) + (unmerged?.length ?? 0);
  const showResolved = ok && activeCount <= 3;
  const resolvedGroups = useIncidentGroups({ status: 'resolved,closed', severity: '', page: 1 }, showResolved);
  const recentResolved = showResolved
    ? (resolvedGroups.data?.items ?? [])
        .map(group => group.members.find(member => member.id === group.primary_id) ?? group.members[0])
        .filter(Boolean)
        .slice(0, activeCount === 0 ? 4 : 3)
    : [];

  return (
    <HomePanel
      title={t('current.title')}
      count={ok ? data.total : undefined}
      warning={
        ok && (data.stale || query.isError)
          ? t('stale')
          : ok && data.findings_state === 'error'
            ? t('incidents.findingsFailed')
            : undefined
      }
      action={
        <span className="flex flex-wrap items-center gap-x-3 gap-y-1">
          {alertTotal !== undefined && alertTotal > 0 && (
            <Link to="/incidents?view=alerts" className={cx(panelLink, 'inline-flex items-center gap-1 whitespace-nowrap text-bad-text hover:text-bad')}>
              <Dot tone="bad" />
              <span>{t('current.firingTotal', { count: alertTotal })}</span>
            </Link>
          )}
          <Link to="/incidents" className={cx(panelLink, 'inline-flex items-center gap-0.5 whitespace-nowrap')}>
            <span>{moreIncidents > 0 ? t('incidents.allMore', { count: moreIncidents }) : t('incidents.all')}</span>
            <ChevronRight size={13} aria-hidden />
          </Link>
        </span>
      }
      className={className}
    >
      {!ok && (data || query.isError) ? (
        <PanelError onRetry={() => void query.refetch()} />
      ) : !incidents ? (
        <SkeletonRows rows={3} />
      ) : (
        <div className="flex flex-col">
          {emptyIncidents && emptyUnmerged ? (
            alertTotal && alertTotal > 0 ? (
              <div className="flex items-center justify-between gap-3 px-4 py-4 text-[13px]">
                <span className="text-muted">{t('current.hiddenFiring', { count: alertTotal })}</span>
                <Link to="/incidents?view=alerts" className={panelLink}>
                  {t('alerts.viewAll')}
                </Link>
              </div>
            ) : (
              <Quiet>{t('current.none')}</Quiet>
            )
          ) : (
            <>
              {!emptyIncidents && (
                <ul>
                  {incidentDep.rows.map(({ item, key, gone }) => (
                    <IncidentRow
                      key={key}
                      incident={item}
                      arrived={arrivedIncidents(item.id)}
                      gone={gone}
                      onGone={() => incidentDep.done(key)}
                    />
                  ))}
                </ul>
              )}

              {!emptyUnmerged && (
                <div className={!emptyIncidents ? 'border-t border-panel-2' : undefined}>
                  <div className="flex items-center justify-between gap-2 bg-bg/35 px-4 py-1.5 text-xs text-dim">
                    <span className="flex items-center gap-1.5 font-medium">
                      {t('current.unmergedTitle')}
                      <Count value={unmerged?.length ?? 0} />
                    </span>
                    <Link to="/incidents?view=alerts" className="text-accent-fg hover:text-accent-text">
                      {t('alerts.viewAll')}
                    </Link>
                  </div>
                  <ul>
                    {alertDep.rows.map(({ item, key, gone }) => (
                      <UnmergedAlertRow
                        key={key}
                        alert={item}
                        timezone={timezone}
                        arrived={arrivedAlerts(item.id)}
                        gone={gone}
                        onGone={() => alertDep.done(key)}
                      />
                    ))}
                  </ul>
                </div>
              )}

              {emptyUnmerged && moreIncidents > 0 && (
                <div className="flex items-center justify-between gap-2 border-t border-panel-2 px-4 py-2 text-xs text-dim">
                  <span>{t('incidents.allMore', { count: moreIncidents })}</span>
                  <Link to="/incidents" className="text-accent-fg hover:text-accent-text">
                    {t('incidents.all')}
                  </Link>
                </div>
              )}
            </>
          )}

          {recentResolved.length > 0 && (
            <div className="border-t border-panel-2">
              <div className="flex items-center justify-between gap-2 bg-bg/35 px-4 py-1.5 text-xs text-dim">
                <span className="font-medium">{t('current.recentResolved')}</span>
                <Link to="/incidents?status=resolved" className="text-accent-fg hover:text-accent-text">
                  {t('current.viewResolved')}
                </Link>
              </div>
              <ul>
                {recentResolved.map(item => (
                  <ResolvedIncidentRow key={item.id} incident={item} timezone={timezone} />
                ))}
              </ul>
            </div>
          )}
        </div>
      )}
    </HomePanel>
  );
}
