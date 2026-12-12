import { useLayoutEffect, useRef, useState } from 'react';
import { ChevronRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link, useSearchParams } from 'react-router';
import { formatDateTime, formatDuration } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Ago, Badge, buttonClass, StatusDot, Swap, Tooltip, useArrivals, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { useIncidentGroups, type Incident } from '../incidents/api';
import { assigneeName, incidentDuration, incidentTitle, SeverityBadge } from '../incidents/parts';
import { formatTime } from '../incidents/time';
import type { ActiveIncident, FindingStatus, HomeAlert } from './api';
import { HomePanel, panelLink, useDepartures } from './parts';
import { byPriority, type Situation } from './situation';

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
    <span className={cx('shrink-0 whitespace-nowrap', findingText[finding.status] ?? 'text-muted')}>
      {t(`investigate:status.${finding.status}`)}
    </span>
  );
  return (
    <Swap token={`${finding.status}:${finding.root_cause}:${finding.no_fault ?? ''}`} className="flex min-w-0 flex-wrap items-center gap-1.5">
      {!needsConfirm && <StatusDot tone={findingTone[finding.status]} size="xs" pulse={finding.status === 'investigating'} />}
      {status}
      {finding.root_cause && <span className="line-clamp-2 text-muted">{finding.root_cause}</span>}
      {!finding.root_cause && finding.no_fault && (
        <span className="truncate text-muted">
          {t('investigate:noFault')} · {finding.no_fault}
        </span>
      )}
    </Swap>
  );
}

function Evidence({ incident, at }: { incident: ActiveIncident; at?: number }) {
  const { t } = useTranslation('home');
  const timezone = useTimezone();
  const labels = incident.labels;
  const scope = [...new Set([incident.service, incident.object, labels?.namespace, labels?.environment || labels?.env].filter(Boolean))];
  const duration = at ? at - Date.parse(incident.started_at) : incidentDuration(incident);
  return (
    <aside aria-label={t('current.evidence')} className="flex min-w-0 flex-col items-start gap-2 px-4 py-3 text-[13px] leading-5 [overflow-wrap:anywhere]">
      <div className="flex w-full flex-wrap items-center justify-between gap-1.5">
        <h3 className="text-sm font-semibold">{t('current.evidence')}</h3>
        <span className="tabular-nums text-muted">#{incident.id}</span>
      </div>
      <div>
        <p className="font-medium">{scope.length ? scope.join(' / ') : t('current.scopeUnknown')}</p>
        <p className="text-xs leading-5 tabular-nums text-muted">
          {t('current.since', { time: formatTime(incident.started_at, timezone), duration: formatDuration(duration) })} {timezone}
        </p>
      </div>
      <p className="text-muted">{incident.firing_count > 0 ? t('incidents.alerts', { count: incident.firing_count }) : t('current.noFiring')}</p>
      {hasFinding(incident) && <div className="min-w-0 max-w-full text-xs"><Finding incident={incident} /></div>}
      <Link
        to={`/incidents/${incident.id}${hasFinding(incident) ? '#investigation' : ''}`}
        state={{ from: `/?incident=${incident.id}` }}
        className={cx(buttonClass({ variant: 'primary' }), 'mt-1 pointer-coarse:min-h-11')}
      >
        {t(hasFinding(incident) ? 'current.investigate' : 'current.open')}
        <ChevronRight size={15} aria-hidden />
      </Link>
    </aside>
  );
}

function ActiveRows({ items, total, at }: { items: ActiveIncident[]; total: number; at?: number }) {
  const { t } = useTranslation('home');
  const { t: ti } = useTranslation('incidents');
  const [params, setParams] = useSearchParams();
  const ordered = [...items].sort(byPriority);
  // Keep the reading order through polls. Resolved rows disappear, new rows wait for a click.
  const [order, setOrder] = useState(() => ordered.map(item => item.id));
  const retained = order.flatMap(id => items.filter(item => item.id === id));
  const rows = retained.length ? retained : ordered;
  if (!retained.length && ordered.length) setOrder(ordered.map(item => item.id));
  const added = items.length - rows.length;
  const selected = rows.find(item => String(item.id) === params.get('incident')) ?? rows[0];
  const list = useRef<HTMLUListElement>(null);
  const choose = (id: number) => setParams({ incident: String(id) }, { replace: true });
  useLayoutEffect(() => {
    if (params.has('incident')) list.current?.querySelector<HTMLElement>('[aria-current]')?.scrollIntoView({ block: 'nearest' });
  }, [params]);
  return (
    <div className="border-t border-line">
      {(added > 0 || total > items.length) && (
        <div className="flex flex-wrap items-center gap-3 px-4 py-2 text-xs text-muted">
          {added > 0 && <button type="button" className={panelLink} onClick={() => setOrder(ordered.map(item => item.id))}>{t('current.new', { count: added })}</button>}
          {total > items.length && <Link className={cx(panelLink, 'ml-auto')} to="/incidents">{t('current.preview', { shown: rows.length, total })}</Link>}
        </div>
      )}
      <div className="grid min-w-0 @[840px]:grid-cols-[minmax(0,7fr)_minmax(0,4fr)]">
        <ul ref={list} className="min-w-0 divide-y divide-line @[840px]:max-h-80 @[840px]:overflow-y-auto">
          {rows.map((incident, index) => {
            const current = selected.id === incident.id;
            const title = incidentTitle(incident, ti);
            const assignee = assigneeName(incident);
            return (
              <li key={incident.id}>
                <Link
                  to={`/incidents/${incident.id}`} state={{ from: `/?incident=${incident.id}` }}
                  aria-current={current ? 'true' : undefined}
                  className={cx('motion-fast grid grid-cols-[auto_minmax(0,1fr)_auto] items-center gap-x-3 gap-y-0.5 px-4 py-2.5 text-sm transition-colors focus-visible:-outline-offset-2',
                    current ? 'bg-selected' : 'hover:bg-panel-2')}
                  onClick={event => {
                    if (event.detail === 0 || event.button || event.ctrlKey || event.metaKey || event.altKey || event.shiftKey) return;
                    event.preventDefault();
                    choose(incident.id);
                  }}
                  onKeyDown={event => {
                    if (!['ArrowDown', 'ArrowUp', ' '].includes(event.key)) return;
                    event.preventDefault();
                    const next = index + (event.key === ' ' ? 0 : event.key === 'ArrowDown' ? 1 : -1);
                    if (!rows[next]) return;
                    choose(rows[next].id);
                    list.current?.querySelectorAll<HTMLAnchorElement>('li > a')[next]?.focus();
                  }}
                >
                  <SeverityBadge severity={incident.severity} />
                  <span className={cx('min-w-0 font-medium [overflow-wrap:anywhere]', !current && 'truncate')}>{title}</span>
                  <span className={cx('max-w-28 truncate text-xs', assignee ? 'text-muted' : 'text-warn')}>{assignee || t('incidents.unassigned')}</span>
                  <span className="col-start-2 truncate text-xs text-muted">{incident.service || incident.object || t('current.scopeUnknown')}</span>
                  <span className="text-right text-xs tabular-nums text-muted">{formatDuration(at ? at - Date.parse(incident.started_at) : incidentDuration(incident))}</span>
                </Link>
                {current && <div className="@[840px]:hidden"><Evidence incident={incident} at={at} /></div>}
              </li>
            );
          })}
        </ul>
        <div className="hidden min-w-0 border-l border-line @[840px]:block"><Evidence incident={selected} at={at} /></div>
      </div>
    </div>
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
          to={`/incidents/${alert.id}`} state={{ from: '/' }}
          data-row-link
          data-quiet-focus
          className="block min-w-0 font-medium text-fg after:absolute after:inset-0 after:content-['']"
        >
          <Tooltip content={title}>
            <span className="relative z-10 block truncate">{title}</span>
          </Tooltip>
        </Link>
        <span className="flex min-w-0 flex-wrap items-center justify-between gap-x-2 gap-y-0.5 text-xs">
          <span className="flex min-w-0 flex-wrap items-center gap-1.5">
            <Swap token={firing ? 'firing' : 'resolving'} className="inline-flex shrink-0 items-center gap-1.5 whitespace-nowrap">
              <StatusDot tone={firing ? 'bad' : 'neutral'} size="xs" />
              <span className={firing ? 'text-fg' : 'text-muted'}>{statusText}</span>
            </Swap>
            <span aria-hidden className="shrink-0 text-muted">·</span>
            <Swap token={String(triggerCount)} className="min-w-0 truncate tabular-nums text-muted">
              {t('alerts.triggered', { count: triggerCount })}
            </Swap>
          </span>
          <Tooltip content={formatDateTime(lastAt, timezone)}>
            <time
              dateTime={lastAt}
              tabIndex={0}
              className="relative z-10 shrink-0 whitespace-nowrap rounded-sm text-right tabular-nums text-muted outline-offset-2"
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
            <span aria-hidden className="shrink-0 text-muted">·</span>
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
        to={`/incidents/${incident.id}`} state={{ from: '/' }}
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
          <span className="hidden max-w-[140px] shrink-0 truncate font-mono text-xs text-muted @[520px]:inline">
            {incident.service}
          </span>
        )}
        <span className="hidden min-w-[4.5rem] shrink-0 whitespace-nowrap text-right text-xs tabular-nums text-muted @[420px]:inline">
          {formatDuration(incidentDuration(incident))}
        </span>
        <Ago at={resolvedAt} timezone={timezone} className="min-w-[4.5rem] shrink-0 whitespace-nowrap text-right text-xs tabular-nums text-muted" />
      </Link>
    </li>
  );
}

export function RecentResolved() {
  const { t } = useTranslation('home');
  const timezone = useTimezone();
  const resolved = useIncidentGroups({ status: 'resolved,closed', severity: '', page: 1 });
  const recent = (resolved.data?.items ?? [])
    .map(group => group.members.find(member => member.id === group.primary_id) ?? group.members[0])
    .filter(Boolean).slice(0, 4);
  if (!recent.length) return null;
  return (
    <HomePanel title={t('current.recentResolved')} warning={resolved.isError ? t('stale') : undefined}
      action={<Link to="/incidents?status=resolved" className={panelLink}>{t('current.viewResolved')}</Link>}>
      <ul>{recent.map(item => <ResolvedIncidentRow key={item.id} incident={item} timezone={timezone} />)}</ul>
    </HomePanel>
  );
}

export function CurrentPanel({ status }: { status: Situation }) {
  const { t } = useTranslation('home');
  const timezone = useTimezone();
  const { active, alerts, stale } = status;
  const items = active?.items ?? [];
  const unmerged = active?.unmerged_alerts ?? [];
  const arrived = useArrivals(unmerged.map(item => item.id));
  const { rows, done } = useDepartures(unmerged, item => String(item.id));
  if (!active) return null;
  return (
    <>
      {items.length > 0 && <ActiveRows items={items} total={active.total} at={stale ? active.lastSuccessAt : undefined} />}
      {(rows.length > 0 || (!!alerts && !items.length)) && (
        <div className="border-t border-line">
          <div className="flex flex-wrap items-center justify-between gap-2 px-4 py-2 text-[13px]">
            <span className="font-medium">{rows.length ? t('current.unmergedTitle') : t('current.hiddenFiring', { count: alerts })}</span>
            <Link to="/incidents?view=alerts" className={panelLink}>{t('alerts.viewAll')}</Link>
          </div>
          <ul className="max-h-64 overflow-y-auto">
            {rows.map(({ item, key, gone }) => (
              <UnmergedAlertRow key={key} alert={item} timezone={timezone} arrived={arrived(item.id)} gone={gone} onGone={() => done(key)} />
            ))}
          </ul>
        </div>
      )}
    </>
  );
}
