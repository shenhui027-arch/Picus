import type { UseQueryResult } from '@tanstack/react-query';
import { ChevronRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatDateTime, formatDuration } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Ago, Badge, BlockError, Count, StatusDot, Swap, Tooltip, useArrivals, type PanelHeight, type PanelHeightBreak, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { useIncidentGroups, type Incident } from '../incidents/api';
import { assigneeName, incidentDuration, incidentTitle, SeverityBadge } from '../incidents/parts';
import { formatTime } from '../incidents/time';
import type { ActiveIncident, FindingStatus, HomeAlert, HomeIncidents } from './api';
import { HomePanel, PanelFooter, panelLink, Quiet, SkeletonRows, useDepartures } from './parts';

/** Maximum active incident/alert rows shown in the home card before linking to the full list. */
const maxVisible = 5;

const findingTone: Record<FindingStatus, Tone> = {
  queued: 'info',
  investigating: 'info',
  awaiting_review: 'warn',
  confirmed: 'ok',
  rejected: 'neutral',
  inconclusive: 'warn',
  failed: 'bad',
  skipped: 'neutral',
};
const findingText: Partial<Record<FindingStatus, string>> = {
  queued: 'text-info',
  investigating: 'text-info',
  awaiting_review: 'text-warn',
  confirmed: 'text-ok',
  inconclusive: 'text-warn',
  failed: 'text-bad',
};

/** An investigation that was never started says nothing worth a line. */
const hasFinding = (incident: ActiveIncident) => !!incident.finding && incident.finding.status !== 'skipped';

/** Where the AI investigation stands, and its root cause in one line when it reached one. */
function Finding({ incident }: { incident: ActiveIncident }) {
  const { t } = useTranslation(['home', 'investigate']);
  const { finding } = incident;
  if (!finding || !hasFinding(incident)) return null;
  const needsConfirm = finding.status === 'awaiting_review';
  const status = needsConfirm ? (
    <Badge tone="warn">{t(`investigate:status.${finding.status}`)}</Badge>
  ) : (
    <span className={cx('shrink-0 whitespace-nowrap', findingText[finding.status] ?? 'text-dim')}>
      {t(`investigate:status.${finding.status}`)}
    </span>
  );
  return (
    <Swap token={`${finding.status}:${finding.root_cause}:${finding.no_fault ?? ''}`} className="flex min-w-0 items-center gap-1.5">
      {!needsConfirm && <StatusDot tone={findingTone[finding.status]} size="xs" pulse={finding.status === 'investigating'} />}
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
  const owner = <span className={assignee ? 'text-muted' : 'text-dim'}>{assignee || t('incidents.unassigned')}</span>;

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
        className="motion-fast grid grid-cols-[30px_minmax(0,1fr)] items-start gap-x-2.5 gap-y-1 px-4 py-2.5 text-[13px] transition-colors hover:bg-panel-2 focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]"
        data-quiet-focus
      >
        <span className="pt-px">
          <SeverityBadge severity={incident.severity} />
        </span>
        <span className="flex min-w-0 flex-col gap-0.5">
          <Tooltip content={title}>
            <span className="truncate font-medium text-fg">{title}</span>
          </Tooltip>
          <span className="flex min-w-0 items-center justify-between gap-x-2 text-xs">
            <span className="flex min-w-0 flex-1 items-center gap-1.5">
              {incident.service && (
                <>
                  <span className="min-w-0 truncate font-mono text-muted">{incident.service}</span>
                  <span aria-hidden className="shrink-0 text-dim">·</span>
                </>
              )}
              <span className="shrink-0 whitespace-nowrap text-dim">
                {incident.firing_count > 0
                  ? t('incidents.alerts', { count: incident.firing_count })
                  : t('current.noFiring')}
              </span>
            </span>
            <span className="flex shrink-0 items-center gap-1.5 text-dim">
              <Tooltip content={assignee || t('incidents.unassigned')}>
                <span className="max-w-[96px] truncate">
                  {owner}
                </span>
              </Tooltip>
              <span aria-hidden className="shrink-0">·</span>
              <span className="shrink-0 whitespace-nowrap tabular-nums">
                {formatDuration(incidentDuration(incident))}
              </span>
            </span>
          </span>
          {hasFinding(incident) && (
            <span className="mt-0.5 flex min-w-0 text-xs">
              <Finding incident={incident} />
            </span>
          )}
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
        'group relative grid grid-cols-[30px_minmax(0,1fr)] items-start gap-x-2.5 gap-y-0.5 border-t border-panel-2 first:border-t-0 px-4 py-2.5 text-[13px]',
        'motion-fast transition-colors hover:bg-panel-2 has-[[data-row-link]:focus-visible]:bg-panel-2 has-[[data-row-link]:focus-visible]:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]',
        arrived && !gone && 'ui-reveal',
        gone && 'ui-leave',
      )}
      onAnimationEnd={gone ? event => { if (event.target === event.currentTarget) onGone(); } : undefined}
    >
      <span className="pt-px">
        <SeverityBadge severity={alert.severity} />
      </span>
      <span className="flex min-w-0 flex-col gap-0.5">
        <Link
          to={`/incidents/${alert.id}`}
          data-row-link
          data-quiet-focus
          className="block min-w-0 font-medium text-fg after:absolute after:inset-0 after:content-['']"
        >
          <Tooltip content={title}>
            <span className="relative z-10 block truncate">{title}</span>
          </Tooltip>
        </Link>
        <span className="flex min-w-0 flex-wrap items-center justify-between gap-x-2 gap-y-0.5 text-xs">
          <span className="flex min-w-0 items-center gap-1.5">
            <Swap token={firing ? 'firing' : 'resolving'} className="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap">
              <StatusDot tone={firing ? 'bad' : 'neutral'} size="xs" />
              <span className={firing ? 'text-fg' : 'text-muted'}>{statusText}</span>
            </Swap>
            <span aria-hidden className="shrink-0 text-dim">·</span>
            <Swap token={String(triggerCount)} className="min-w-0 truncate tabular-nums text-muted">
              {t('alerts.triggered', { count: triggerCount })}
            </Swap>
          </span>
          <Tooltip content={formatDateTime(lastAt, timezone)}>
            <time
              dateTime={lastAt}
              tabIndex={0}
              className="relative z-10 shrink-0 whitespace-nowrap rounded-sm text-right tabular-nums text-dim outline-offset-2"
            >
              {t('alerts.lastTriggered', { time: formatTime(lastAt, timezone) })}
            </time>
          </Tooltip>
        </span>
        {alert.related_fault && (
          <span className="flex min-w-0 items-center gap-1.5 pt-0.5 text-xs text-muted">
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
      </span>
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
        <StatusDot tone="ok" size="xs" />
        <span className="w-7 shrink-0 rounded bg-panel-2 text-center text-[11px] font-medium leading-4 text-muted">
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
        <span className="hidden min-w-[4.5rem] shrink-0 whitespace-nowrap text-right text-xs tabular-nums text-dim @[420px]:inline">
          {formatDuration(incidentDuration(incident))}
        </span>
        <Ago at={resolvedAt} timezone={timezone} className="min-w-[4.5rem] shrink-0 whitespace-nowrap text-right text-xs tabular-nums text-dim" />
      </Link>
    </li>
  );
}

/** Merged overview of ongoing incidents and unmerged active alerts under a consistent read snapshot. */
export function CurrentPanel({ query, scrollHeight, scrollAt, className }: {
  query: UseQueryResult<HomeIncidents>;
  scrollHeight?: PanelHeight;
  scrollAt?: PanelHeightBreak;
  className?: string;
}) {
  const { t } = useTranslation(['home', 'incidents']);
  const timezone = useTimezone();
  const { data } = query;
  const ok = data?.state === 'ok';
  const visibleCap = scrollHeight ? 15 : maxVisible;
  const allIncidents = ok ? (data.items ?? []) : undefined;
  const allUnmerged = ok ? (data.unmerged_alerts ?? []) : undefined;
  const incidents = allIncidents?.slice(0, visibleCap);
  const remainingSlots = Math.max(0, visibleCap - (incidents?.length ?? 0));
  const unmerged = allUnmerged?.slice(0, remainingSlots);
  const alertTotal = ok ? (data.active_alert_total ?? data.firing_alerts ?? 0) : undefined;
  const totalIncidents = ok ? Math.max(data.total, allIncidents?.length ?? 0) : 0;
  const hiddenIncidents = ok ? Math.max(0, totalIncidents - (incidents?.length ?? 0)) : 0;
  const hiddenUnmerged = ok ? Math.max(0, (allUnmerged?.length ?? 0) - (unmerged?.length ?? 0)) : 0;
  const hiddenTotal = hiddenIncidents + hiddenUnmerged;

  const arrivedIncidents = useArrivals(incidents?.map(item => item.id));
  const incidentDep = useDepartures(incidents, item => String(item.id));
  const arrivedAlerts = useArrivals(unmerged?.map(item => item.id));
  const alertDep = useDepartures(unmerged, item => String(item.id));

  const emptyIncidents = !incidents || (incidents.length === 0 && incidentDep.rows.length === 0);
  const emptyUnmerged = !unmerged || (unmerged.length === 0 && alertDep.rows.length === 0);
  const activeCount = (allIncidents?.length ?? 0) + (allUnmerged?.length ?? 0);
  const showResolved = ok && activeCount <= 3;
  const resolvedCap = activeCount === 0 ? 4 : Math.min(3, Math.max(0, maxVisible - activeCount));
  const resolvedGroups = useIncidentGroups({ status: 'resolved,closed', severity: '', page: 1 }, showResolved);
  const recentResolved = showResolved
    ? (resolvedGroups.data?.items ?? [])
        .map(group => group.members.find(member => member.id === group.primary_id) ?? group.members[0])
        .filter(Boolean)
        .slice(0, resolvedCap)
    : [];

  const overflowFooter = hiddenTotal > 0 ? (
    <PanelFooter>
      <span className="tabular-nums text-dim">{t('moreCount', { count: hiddenTotal })}</span>
      <Link
        to={hiddenIncidents === 0 && hiddenUnmerged > 0 ? '/incidents?view=alerts' : '/incidents'}
        className={cx(panelLink, 'inline-flex items-center gap-0.5 text-xs whitespace-nowrap')}
      >
        <span>{t('viewAll')}</span>
        <ChevronRight size={13} aria-hidden />
      </Link>
    </PanelFooter>
  ) : undefined;

  return (
    <HomePanel
      title={t('current.title')}
      count={ok ? data.total : undefined}
      scrollHeight={scrollHeight}
      scrollAt={scrollAt}
      footer={scrollHeight ? overflowFooter : undefined}
      warning={
        ok && (data.stale || query.isError)
          ? t('stale')
          : ok && data.findings_state === 'error'
            ? t('incidents.findingsFailed')
            : undefined
      }
      action={
        <span className="flex flex-wrap items-center gap-x-2.5 gap-y-1">
          {alertTotal !== undefined && alertTotal > 0 && (
            <Link to="/incidents?view=alerts" className={cx(panelLink, 'inline-flex items-center gap-1 whitespace-nowrap text-xs text-bad hover:opacity-80')}>
              <StatusDot tone="bad" size="xs" />
              <span>{t('current.firingTotal', { count: alertTotal })}</span>
            </Link>
          )}
          <Link to="/incidents" className={cx(panelLink, 'inline-flex items-center gap-0.5 whitespace-nowrap text-xs')}>
            <span>{t('incidents.all')}</span>
            <ChevronRight size={13} aria-hidden />
          </Link>
        </span>
      }
      className={className}
    >
      {!ok && (data || query.isError) ? (
        <BlockError message={t('loadFailed')} retryLabel={t('retry')} onRetry={() => void query.refetch()} />
      ) : !incidents ? (
        <SkeletonRows rows={3} lead />
      ) : (
        <div className="flex flex-1 flex-col">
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
                      <Count value={allUnmerged?.length ?? 0} />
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
            </>
          )}

          {recentResolved.length > 0 && (
            <div className="mt-auto border-t border-panel-2">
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

          {!scrollHeight && overflowFooter}
        </div>
      )}
    </HomePanel>
  );
}
