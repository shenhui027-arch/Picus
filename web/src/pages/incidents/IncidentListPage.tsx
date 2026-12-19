import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { ArrowLeft, ArrowUpRight, BellOff, ChevronRight, History, RotateCcw, Search, SlidersHorizontal, TriangleAlert } from 'lucide-react';
import { useEffect, useMemo, useState, type Dispatch, type MouseEvent, type RefObject, type SetStateAction } from 'react';
import { Trans, useTranslation } from 'react-i18next';
import { Link, useSearchParams } from 'react-router';
import { MissingValue, TimeLabel } from '../../../packages/ui/src/data.js';
import { formatDateTime, formatDuration } from '../../lib/format';
import { useMe, useTimezone } from '../../lib/session';
import { Badge, Button, EmptyState, FilterSelect, PageHeader, Pagination, PinnedPage, SkeletonRows, StaleStrip, StatusPill, Table, TBody, Td, Th, THead, Tooltip, Tr, Tabs, TabsContent, TabsList, TabsTrigger } from '../../ui';
import { investigationLabel, reportTone } from '../investigate/reportTone';
import { actionPageSize, postmortemPath, useActionItems, usePostmortemStatuses } from '../postmortem/api';
import { ActionFilters, ActionItemsTable, actionStatuses } from './ActionItemsTable';
import { PostmortemBadge } from '../postmortem/PostmortemBadge';
import { cx } from '../../ui/cx';
import { fetchActiveAlerts, pageSize, useIncidentGroups, useIngestStatus, useInvestigationStatuses, type ActiveAlert, type IncidentGroup } from './api';
import { ActiveMember, FlappingBadge, groupDuration, GroupMembers, memberProgress } from './group';
import { impactEntries } from './Impact';
import { useIncidentOrigin } from './origin';
import { assigneeName, IncidentStatusPill, IncidentSuppressionPill, incidentTitle, SeverityBadge } from './parts';
import { formatTime } from './time';
import { IncidentTrendsStrip, AlertStormStrip } from './IncidentSummaryCharts';
import { lazyRetry } from '../../app/ErrorBoundary';
import './incidents.css';

const AlertRulesSection = lazyRetry(async () => ({ default: (await import('../alertrules/AlertRulesPage')).AlertRulesSection }));
const SilencesView = lazyRetry(async () => ({ default: (await import('../silences/SilencesView')).SilencesView }));
const FusionView = lazyRetry(async () => ({ default: (await import('../fusion/FusionView')).FusionView }));
const ToolsetsView = lazyRetry(async () => ({ default: (await import('../toolsets/ToolsetsView')).ToolsetsView }));
const ChannelsSection = lazyRetry(async () => ({ default: (await import('../notify/ChannelsSection')).ChannelsSection }));
const PoliciesView = lazyRetry(async () => ({ default: (await import('../alertpolicy/PoliciesView')).PoliciesView }));
const InhibitsView = lazyRetry(async () => ({ default: (await import('../alertpolicy/InhibitsView')).InhibitsView }));
const IntervalsView = lazyRetry(async () => ({ default: (await import('../alertpolicy/IntervalsView')).IntervalsView }));

const dutyViews = ['incidents', 'alerts', 'actions', 'rules', 'silences'] as const;
const configViews = ['policies', 'channels', 'inhibits', 'intervals', 'fusion', 'investigation'] as const;
const views = [...dutyViews, ...configViews] as const;
/** Views that set rules/silences/routing rather than list incidents/alerts: no list filters, no pagination. */
const settingViews: readonly string[] = ['rules', 'silences', ...configViews];
const statusOptions = ['active', 'firing', 'acknowledged', 'resolved', 'closed', 'all'] as const;
const severities = ['P1', 'P2', 'P3', 'P4'];
const apiStatus: Record<string, string> = { active: 'firing,acknowledged', all: '' };
const defaultStatus = 'active';
/** Columns that only fit a wide container; on a narrow one the title cell carries status and duration. */
const wide = 'hidden @[760px]:table-cell';
const columns = 6;

function primaryMember(group: IncidentGroup) {
  return group.members.find(member => member.id === group.primary_id) ?? group.members[0];
}

/**
 * The incident list, one row per fault group: a group of one reads like the incident itself, a larger
 * one shows its primary with how many more and unfolds into its members. The filters and the page
 * live in the URL so a reload keeps them.
 */
export function IncidentListPage({ returnRow, open, setOpen }: {
  returnRow: RefObject<string | null>;
  open: Set<number>;
  setOpen: Dispatch<SetStateAction<Set<number>>>;
}) {
  const { t } = useTranslation('incidents');
  const { t: tInv } = useTranslation('investigate');
  const { t: tReview } = useTranslation('postmortem');
  const timezone = useTimezone();
  const [params, setParams] = useSearchParams();
  const origin = useIncidentOrigin();
  const view = views.find(value => value === params.get('view')) ?? 'incidents';
  const isAlerts = view === 'alerts';
  const isActions = view === 'actions';
  const inConfig = (configViews as readonly string[]).includes(view);
  const [lastConfigView, setLastConfigView] = useState<string>('policies');
  useEffect(() => {
    if (inConfig) setLastConfigView(view);
  }, [inConfig, view]);
  const status = statusOptions.find(value => value === params.get('status')) ?? defaultStatus;
  const severity = severities.find(value => value === params.get('severity')) ?? '';
  const requestedPage = Number(params.get('page'));
  const page = Number.isSafeInteger(requestedPage) && requestedPage > 0 ? requestedPage : 1;
  const { data: me } = useMe();
  const username = me && me.id > 0 ? (me.username ?? '').trim() : '';
  const actionStatus = ['mine', ...Object.keys(actionStatuses)]
    .find(value => value === params.get('action_status')) ?? '';
  const mine = actionStatus === 'mine';
  const owner = mine ? '' : (params.get('owner') ?? '').trim();
  const exactOwner = !!owner && params.get('owner_exact') === 'true';
  const ownerKind = exactOwner ? params.get('owner_kind') || undefined : undefined;
  const ownerUserId = ownerKind === 'user' ? params.get('owner_user_id') || undefined : undefined;
  const service = (params.get('service') ?? '').trim();
  const dateField = params.get('date_field') || undefined;
  const dateFrom = params.get('date_from') || undefined;
  const dateTo = params.get('date_to') || undefined;
  const actions = useActionItems({
    status: actionStatus, owner, page, service: service || undefined, exactOwner: exactOwner || undefined,
    ownerKind, ownerUserId, userId: mine ? me?.id : undefined, dateField, dateFrom, dateTo,
  }, isActions && (!mine || !!username));
  const resetActions = () => update({
    owner: '', owner_exact: '', owner_kind: '', owner_user_id: '', service: '', action_status: '', page: '',
    date_field: '', date_from: '', date_to: '',
  });
  const groups = useIncidentGroups({ status: apiStatus[status] ?? status, severity, page }, view === 'incidents');
  // Nothing in progress under the default view: the most recent incidents fill the page instead of an empty box.
  const calm = !groups.isPlaceholderData && view === 'incidents' && status === defaultStatus && severity === '' && page === 1 && groups.data?.total === 0;
  const recent = useIncidentGroups({ status: apiStatus.all, severity: '', page: 1 }, calm);
  const listed = calm ? recent.data : groups.data;
  const primaryIds = useMemo(
    () => (view === 'incidents' ? (listed?.items.map(group => primaryMember(group)?.id).filter(Boolean) ?? []) : []),
    [view, listed],
  );
  const postmortems = usePostmortemStatuses(primaryIds);
  // The row also links the first active member. A pending review belongs to
  // that member, even if the group's primary incident has a different report.
  const investigationIds = useMemo(() => [
    ...primaryIds,
    ...(view === 'incidents' ? listed?.items.flatMap(g => {
      const member = g.member_count > 1 && memberProgress(g.members, g.member_count).firstActive;
      return member && member.id !== g.primary_id ? [member.id] : [];
    }) ?? [] : []),
  ], [listed, primaryIds, view]);
  const investigations = useInvestigationStatuses(investigationIds);
  const alerts = useQuery({
    queryKey: ['incidents', 'alerts', { severity, page }],
    queryFn: () => fetchActiveAlerts({ page, severity }),
    enabled: isAlerts,
    refetchInterval: 15_000,
    placeholderData: keepPreviousData,
    retry: false,
  });
  const result = isActions ? undefined : isAlerts ? alerts.data : listed;
  useEffect(() => {
    if (!returnRow.current || !result) return;
    const link = document.getElementById(returnRow.current);
    returnRow.current = null;
    if (document.activeElement === document.body) link?.focus();
  }, [result, returnRow]);

  const ingest = useIngestStatus();
  const notConfigured = ingest.data?.configured === false;

  // A page past the end (stale link, or rows were cleaned up) has nothing to show: move to the last page.
  const activeList = isActions ? actions : isAlerts ? alerts : groups;
  const size = isActions ? actionPageSize : pageSize;
  const total = activeList.data?.total ?? 0;
  const stale = activeList.isPlaceholderData;
  useEffect(() => {
    const last = Math.max(1, Math.ceil(total / size));
    if (activeList.data && !stale && page > last) {
      const next = new URLSearchParams(params);
      if (last === 1) next.delete('page');
      else next.set('page', String(last));
      setParams(next, { replace: true });
    }
  }, [activeList.data, stale, total, size, page, params, setParams]);

  function update(changes: Record<string, string>) {
    const next = new URLSearchParams(params);
    for (const [key, value] of Object.entries(changes)) {
      if (value === '' || value === '1' || (key === 'status' && value === defaultStatus) || (key === 'view' && value === 'incidents')) next.delete(key);
      else next.set(key, value);
    }
    if ('view' in changes && changes.view !== 'rules') next.delete('rule');
    setParams(next);
  }
  const toggle = (id: number) => setOpen(prev => {
    const next = new Set(prev);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    return next;
  });
  const loadedMemberCount = groups.data?.items.reduce((sum, group) => sum + (group.member_count || group.members.length), 0) ?? 0;
  const allGroupsLoaded = Boolean(groups.data && groups.data.total > 0 && groups.data.total <= groups.data.items.length);
  const filtered = status !== 'all' || severity !== '';
  const investigationCell = ({ id, status: incidentStatus }: IncidentGroup['members'][number]) => {
    const latest = investigations.data?.statuses[id];
    const status = latest === 'skipped' ? undefined : latest;
    const postmortem = postmortems.data?.get(id);
    const over = incidentStatus === 'resolved' || incidentStatus === 'closed';
    const canReview = postmortem || over;
    const reason = investigations.data?.reasons?.[id];
    const progress = status && tInv(investigationLabel(status, reason));
    const tip = status === 'inconclusive' && reason === 'no_model'
      ? tInv('outcome.noModel') : t('list.investigationStatusTip', { status: progress });
    if (!status && !canReview && !investigations.isError) return null;
    return (
      <span className="incident-progress">
        {investigations.isError ? (
          <span className="text-xs text-warn">{t('list.unknownInvestigation')}</span>
        ) : status && (
          <Tooltip content={tip}>
            <Link to={`/incidents/${id}#investigation`} state={origin}
              aria-label={t('list.openInvestigation', { id, status: progress })}
              className="incident-investigation ui-swap relative z-10 inline-flex rounded outline-offset-2">
              <Badge tone={reportTone[status]}>{progress}<ArrowUpRight size={12} aria-hidden className="shrink-0" /></Badge>
            </Link>
          </Tooltip>
        )}
        {canReview && (
          <Link to={postmortemPath(id, postmortem?.postmortem_id)} state={origin}
            aria-label={t('list.openPostmortem', { id })}
            className="incident-investigation ui-swap relative z-10 inline-flex rounded text-xs text-accent-fg outline-offset-2 hover:underline">
            {postmortem ? <PostmortemBadge named status={postmortem.status} previous={!over || postmortem.previous} /> : t('list.postmortem')}
          </Link>
        )}
      </span>
    );
  };
  const alertStatusCell = (alert: ActiveAlert) => {
    const { status, resolve_after } = alert.activity;
    const observing = status === 'resolving';
    return (
      <span className="incident-progress">
        <StatusPill tone={status === 'firing' ? 'bad' : 'neutral'}>{t(`alerts.status.${status}`)}</StatusPill>
        {observing && alert.firing_count > 0 && <span className="text-xs text-bad-text">{t('group.firingAlerts', { count: alert.firing_count })}</span>}
        {observing && resolve_after && (
          <time dateTime={resolve_after} className="text-xs tabular-nums text-muted">{t('alerts.observeUntil', { time: formatTime(resolve_after, timezone) })}</time>
        )}
        {alert.suppressed && <IncidentSuppressionPill incident={alert} />}
      </span>
    );
  };

  const rememberRow = (id: string) => (event: MouseEvent<HTMLTableRowElement>) => {
    if (event.ctrlKey || event.metaKey || event.shiftKey || event.altKey) return;
    const link = event.target instanceof Element && event.target.closest('a[href]');
    if (link) returnRow.current = link.id || id;
  };

  const rows = (group: IncidentGroup) => {
    const primary = primaryMember(group);
    if (!primary) return [];
    const entries = impactEntries(group.impact);
    const entry = entries[0]?.path.at(-1);
    const many = group.member_count > 1;
    const progress = many ? memberProgress(group.members, group.member_count) : undefined;
    const active = progress?.firstActive;
    const scope = many && [
      t('group.members', { count: group.member_count }),
      progress?.counts && t('group.activeCount', { count: progress.counts.active }),
    ].filter(Boolean).join(' · ');
    const expanded = many && open.has(group.id);
    const duration = formatDuration(groupDuration(group));
    const started = t('list.startedAt', { time: formatTime(group.started_at, timezone) });
    const target = [primary.object, primary.service !== primary.object && primary.service].filter(Boolean).join(' · ');
    const stillFiring = primary.firing_count > 0 && (primary.status === 'resolved' || primary.status === 'closed');
    const assignee = assigneeName(primary);
    const owner = <span className={assignee ? 'text-fg' : group.status === 'firing' ? 'text-warn' : 'text-muted'}>{assignee || t('unassigned')}</span>;
    const investigation = investigationCell(primary);
    const state = (
      <span className="incident-progress">
        <IncidentStatusPill status={group.status} incident={many ? undefined : primary} firing={(active ?? primary).firing_count > 0} />
      </span>
    );
    const rememberGroup = rememberRow(`incident-group-${group.id}`);
    const out = [
      <Tr key={group.id} onClickCapture={rememberGroup} className={cx('incident-group motion-fast relative transition-colors hover:bg-panel-2', expanded && 'bg-panel-2/60')}>
        <Td align="center" className={cx(wide, 'incident-severity')}><SeverityBadge severity={group.severity} /></Td>
        <Td className="incident-subject">
          <span className="incident-heading flex flex-wrap items-start gap-x-2 gap-y-0.5">
            <span className="incident-severity @[760px]:hidden"><SeverityBadge severity={group.severity} /></span>
            <Link
              id={`incident-group-${group.id}`}
              to={`/incidents/${primary.id}`}
              state={origin}
              className="incident-title after:absolute after:inset-0"
            >
              {incidentTitle(primary, t)}
            </Link>
            <FlappingBadge member={primary} />
          </span>
          <span className="incident-meta">
            <span className="tabular-nums">{many ? t('group.primarySummary', { id: primary.id }) : `#${primary.id}`}</span>
            {many && primary.status !== group.status && <span>{t(`status.${primary.status}`)}</span>}
            {target ? <span className="incident-target">{target}</span> : <MissingValue label={t('list.noTarget')} />}
            <span>{t('list.triggers', { count: primary.alert_count })}</span>
            {stillFiring && <span className="font-medium text-bad-text">{t('detail.stillFiring', { count: primary.firing_count })}</span>}
            {many && (
              <button
                type="button"
                aria-expanded={expanded}
                aria-label={`${t(expanded ? 'group.collapse' : 'group.expand')} · ${t('group.title', { id: group.id })} · ${scope}`}
                onClick={() => toggle(group.id)}
                className={cx(
                  'incident-toggle motion-fast relative z-10 inline-flex items-center gap-0.5 rounded-md border px-1.5 text-xs leading-5 transition-colors',
                  expanded ? 'border-line-strong bg-panel-2 text-fg' : 'border-line text-muted hover:border-line-strong hover:text-fg',
                )}
              >
                <ChevronRight size={12} aria-hidden className={cx('motion-base transition-transform', expanded && 'rotate-90')} />
                {t('group.title', { id: group.id })} · {scope}
              </button>
            )}
            {entry && (
              <span className="max-w-full truncate text-fg" title={entry}>
                {entries.length > 1 || group.impact?.truncated
                  ? t(group.impact?.truncated ? 'group.impactAtLeast' : 'group.impactCount', { count: entries.length }) + ' · ' + entry
                  : t('group.impactEntry', { entry })}
              </span>
            )}
            <time dateTime={group.started_at} className="ml-auto @[760px]:hidden">{started}</time>
          </span>
          {active && active.id !== primary.id && (
            <span className="mt-1 flex items-center gap-2 text-xs">
              <span className="min-w-0 [&>a]:truncate"><ActiveMember member={active} /></span>
              {investigations.data?.statuses[active.id] === 'awaiting_review' && (
                <Link to={`/incidents/${active.id}#investigation`} state={origin} className="relative z-10 inline-flex shrink-0" aria-label={t('list.openInvestigation', { id: active.id, status: tInv('status.awaiting_review') })}>
                  <Badge tone="accent">{tInv('status.awaiting_review')}<ArrowUpRight size={12} aria-hidden /></Badge>
                </Link>
              )}
            </span>
          )}
          <span className="incident-compact">
            {state}
            {investigation}
            {owner}
            <span className="ml-auto">{t('detail.durationChip', { duration })}</span>
          </span>
          <ChevronRight size={16} aria-hidden className="incident-open" />
        </Td>
        <Td className={wide} align="center">{state}</Td>
        <Td className={wide} align="center">{investigation ?? <MissingValue label={t('list.noInvestigation')} />}</Td>
        <Td className={cx(wide, 'text-right')}>
          <Tooltip content={formatDateTime(group.started_at, timezone)}>
            <TimeLabel tabIndex={0} dateTime={group.started_at} className="relative z-10 inline-block rounded-sm" secondary={started}>{duration}</TimeLabel>
          </Tooltip>
        </Td>
        <Td className={cx(wide, 'incident-owner text-right')}>{owner}</Td>
      </Tr>,
    ];
    if (expanded) {
      out.push(
        <tr key={`${group.id}-members`} onClickCapture={rememberGroup} className="border-t border-panel-2">
          <td colSpan={columns} className="p-0 pb-2 pl-3 @[760px]:pl-7">
            <GroupMembers group={group} className="bg-panel-2/40" />
          </td>
        </tr>,
      );
    }
    return out;
  };

  const alertRow = (alert: ActiveAlert) => {
    const fault = alert.related_fault;
    const cycle = alert.activity;
    const analysis = fault ? (
      <span className="flex min-w-0 max-w-full flex-wrap items-center gap-x-2 gap-y-0.5 text-xs">
        <Tooltip content={fault.title}>
          <span tabIndex={0} className="relative z-10 min-w-0 truncate rounded-sm text-muted outline-offset-2">
            {t('alerts.relatedFault', { group: fault.group_id, title: fault.title })}
          </span>
        </Tooltip>
        <Link to={`/incidents/${fault.report_incident_id}?report=${fault.report_id}#investigation`} state={origin} className="relative z-10 text-accent-fg hover:underline">
          {t(fault.report_incident_id === alert.id ? 'alerts.ownReport' : 'alerts.viewAnalysis', { report: fault.report_id, incident: fault.report_incident_id })}
        </Link>
      </span>
    ) : alert.group_id > 0 ? (
      <Link to={`/incidents/${alert.id}`} state={origin} className="relative z-10 text-xs text-accent-fg hover:underline">
        {t('group.title', { id: alert.group_id })}
      </Link>
    ) : null;
    const lastTime = formatTime(cycle.last_triggered_at, timezone);
    const fullLastTime = formatDateTime(cycle.last_triggered_at, timezone);
    return (
      <Tr key={cycle.id} onClickCapture={rememberRow(`incident-alert-${cycle.id}`)} className="motion-fast relative transition-colors hover:bg-panel-2">
        <Td align="center" className={cx(wide, 'incident-severity')}><SeverityBadge severity={alert.severity} /></Td>
        <Td className="incident-subject">
          <span className="incident-heading flex flex-wrap items-start gap-x-2 gap-y-0.5">
            <span className="incident-severity @[760px]:hidden"><SeverityBadge severity={alert.severity} /></span>
            <Link id={`incident-alert-${cycle.id}`} to={`/incidents/${alert.id}`} state={origin} className="incident-title after:absolute after:inset-0">{incidentTitle(alert, t)}</Link>
          </span>
          <span className="incident-meta">
            <span className="text-fg">
              {alert.object || alert.service
                ? [alert.object, alert.service !== alert.object && alert.service].filter(Boolean).join(' · ')
                : <MissingValue label={t('list.noTarget')} />}
            </span>
            <span>{t('alerts.incident', { id: alert.id, status: t(`status.${alert.status}`) })}</span>
            {alert.alert_count > cycle.trigger_count && <span>{t('list.triggers', { count: alert.alert_count })}</span>}
            {(cycle.trigger_count > 1 || alert.alert_count > cycle.trigger_count) && (
              <time dateTime={cycle.opened_at} className="tabular-nums">
                {t('alerts.cycleStart', { time: formatTime(cycle.opened_at, timezone) })}
              </time>
            )}
          </span>
          <span className="incident-compact">
            {alertStatusCell(alert)}
            <span className="tabular-nums text-muted">{t('alerts.triggered', { count: cycle.trigger_count })}</span>
            <Tooltip content={fullLastTime}>
              <time dateTime={cycle.last_triggered_at} tabIndex={0} className="relative z-10 rounded-sm tabular-nums text-muted outline-offset-2">
                {t('alerts.lastTriggered', { time: lastTime })}
              </time>
            </Tooltip>
            {analysis}
          </span>
        </Td>
        <Td className={wide} align="center">{alertStatusCell(alert)}</Td>
        <Td className={cx(wide, 'text-right tabular-nums')}>
          <span className={cx(cycle.trigger_count > 1 && 'font-semibold text-fg')}>{cycle.trigger_count}</span>
        </Td>
        <Td className={cx(wide, 'text-right tabular-nums')}>
          <Tooltip content={fullLastTime}>
            <time dateTime={cycle.last_triggered_at} tabIndex={0} className="relative z-10 rounded-sm tabular-nums text-muted outline-offset-2">
              {lastTime}
            </time>
          </Tooltip>
        </Td>
        <Td className={wide}>
          {analysis ?? null}
        </Td>
      </Tr>
    );
  };

  const severityFilter = (
    <FilterSelect
      label={t('filters.severity')}
      value={severity}
      onChange={value => update({ severity: value, page: '' })}
      options={[
        { value: '', label: t('filters.all') },
        ...severities.map(value => ({ value, label: value })),
      ]}
    />
  );

  const paged = !settingViews.includes(view) && total > size;
  const pageScroll = inConfig || view === 'incidents' || view === 'alerts';
  const pagination = paged ? <Pagination page={page} pageSize={size} total={total} onPage={value => update({ page: String(value) })} /> : undefined;

  return (
    <Tabs className="incident-list flex min-h-0 flex-col md:h-full" value={view} onValueChange={value => update({ view: value, page: '' })}>
      <PinnedPage
        scroll={pageScroll ? 'page' : 'card'}
        fill={!pageScroll && paged}
        scrollKey={isActions ? JSON.stringify([view, page, actionStatus, owner, exactOwner, ownerKind, ownerUserId, service, dateField, dateFrom, dateTo]) : `${view}:${page}`}
        footer={!pageScroll ? pagination : undefined}
        header={(
          <>
            <PageHeader
              title={(
                <span className="flex flex-wrap items-baseline gap-x-3 gap-y-1">
                  {inConfig ? t('configMode.title') : t('title')}
                  {view === 'incidents' && groups.data && !stale && (
                    <span className="incident-count">
                      {t('list.groupCount', { count: groups.data.total })}
                      {allGroupsLoaded && loadedMemberCount > groups.data.total && (
                        <> · {t('list.memberTotal', { count: loadedMemberCount })}</>
                      )}
                    </span>
                  )}
                  {isAlerts && alerts.data && !stale && <span className="incident-count">{t('list.alerts', { count: alerts.data.total })}</span>}
                  {isActions && actions.data && !stale && <span className="incident-count">{tReview('followUps.count', { count: total })}</span>}
                </span>
              )}
              actions={
                inConfig ? (
                  <Button size="sm" variant="secondary" onClick={() => update({ view: 'incidents', page: '' })}>
                    <ArrowLeft size={14} aria-hidden />
                    {t('configMode.back')}
                  </Button>
                ) : (
                  <Button size="sm" variant="secondary" onClick={() => update({ view: lastConfigView, page: '' })}>
                    <SlidersHorizontal size={14} aria-hidden />
                    {t('configMode.open')}
                  </Button>
                )
              }
            />
            {notConfigured && (
              <details className="incident-ingest group">
                <summary>
                  <TriangleAlert size={15} aria-hidden />
                  <span role="alert">{t('ingest.title')}</span>
                  <ChevronRight size={15} aria-hidden className="ml-auto motion-fast transition-transform group-open:rotate-90" />
                </summary>
                <p><Trans t={t} i18nKey="ingest.body" components={{ code: <code className="font-mono text-xs" /> }} /></p>
              </details>
            )}
            <div className="incident-viewbar">
              <TabsList aria-label={inConfig ? t('configMode.title') : t('title')}>
                {(inConfig ? configViews : dutyViews).map(key => (
                  <TabsTrigger key={key} value={key}>{t(`views.${key}`)}</TabsTrigger>
                ))}
              </TabsList>
              {isActions ? <ActionFilters key={JSON.stringify([owner, service, exactOwner, actionStatus])} status={actionStatus}
                owner={owner} exactOwner={exactOwner} ownerKind={ownerKind} ownerUserId={ownerUserId}
                service={service} username={username} reset={resetActions} /> : !settingViews.includes(view) && (
                <div className="incident-filters">
                  {!isAlerts && (
                    <FilterSelect
                      label={t('filters.status')}
                      value={status}
                      onChange={value => update({ status: value, page: '' })}
                      options={statusOptions.map(value => ({ value, label: t(`status.${value}`) }))}
                    />
                  )}
                  {severityFilter}
                  {(severity || (!isAlerts && status !== defaultStatus)) && (
                    <Button size="sm" variant="ghost" onClick={() => update({ severity: '', page: '', ...(!isAlerts && { status: defaultStatus }) })}>
                      <RotateCcw size={13} aria-hidden />{t('list.reset')}
                    </Button>
                  )}
                </div>
              )}
            </div>
          </>
        )}
      >
        <TabsContent value="incidents" className="@container page-enter !pt-0">
          <div className="flex flex-col gap-3">
            <IncidentTrendsStrip
              groups={listed?.items}
              total={listed?.total ?? 0}
              activeSeverity={severity}
              onSeveritySelect={value => update({ severity: value, page: '' })}
            />
            <section className="ui-list overflow-x-auto">
              {(groups.isPending || (groups.isPlaceholderData && !groups.data?.total)) && <SkeletonRows rows={3} label={t('list.loading')} />}
              {groups.isError && !groups.data && (
                <EmptyState tone="bad" title={t('list.failed')} action={<Button size="sm" onClick={() => void groups.refetch()}>{t('list.retry')}</Button>}>{groups.error.message}</EmptyState>
              )}
              {groups.isError && groups.data && (
                <StaleStrip message={t('list.stale')} onRetry={() => void groups.refetch()} retryLabel={t('list.retry')} className="rounded-none border-x-0 border-t-0" />
              )}
              {calm && (
                <>
                  <div className="m-0 flex flex-wrap items-center gap-x-2 gap-y-1 border-b border-line bg-panel-2/40 px-4 py-2.5 text-[13px] text-muted">
                    <History size={15} aria-hidden className="shrink-0" />
                    <span className="font-medium text-fg">{t('list.calm')}</span>
                    {(recent.data?.total ?? 0) > 0 && (
                      <>
                        <span className="text-xs text-dim">· {t('list.calmHint')}</span>
                        <Button size="sm" variant="ghost" className="ml-auto" onClick={() => update({ status: 'all', page: '' })}>{t('list.showAll')}</Button>
                      </>
                    )}
                  </div>
                  {recent.data?.total === 0 && <EmptyState icon={<History size={20} />} title={t('list.empty')} />}
                  {recent.isPending && <SkeletonRows rows={3} label={t('list.loading')} />}
                  {recent.isError && !recent.data && (
                    <EmptyState tone="bad" title={t('list.failed')} action={<Button size="sm" onClick={() => void recent.refetch()}>{t('list.retry')}</Button>}>{recent.error.message}</EmptyState>
                  )}
                  {recent.isError && recent.data && (
                    <StaleStrip message={t('list.stale')} onRetry={() => void recent.refetch()} retryLabel={t('list.retry')} />
                  )}
                </>
              )}
              {!calm && !groups.isPlaceholderData && groups.data?.total === 0 && (
                filtered
                  ? <EmptyState icon={<Search size={20} />} title={t('list.emptyFiltered')} action={<Button size="sm" onClick={() => update({ status: 'all', severity: '', page: '' })}>{t('list.showAll')}</Button>} />
                  : <EmptyState icon={<History size={20} />} title={t('list.empty')} />
              )}
              {listed && listed.total > 0 && (
                <Table className="incident-table incident-groups" busy={calm ? recent.isPlaceholderData : groups.isPlaceholderData} aria-label={t(calm ? 'list.recent' : 'views.incidents')}>
                  <THead>
                    <Tr>
                      <Th align="center" className={cx(wide, 'incident-level-col')}>{t('list.columns.severity')}</Th>
                      <Th>{t(calm ? 'list.recent' : 'list.columns.incident')}</Th>
                      <Th align="center" className={cx(wide, 'incident-state-col')}>{t('list.columns.groupStatus')}</Th>
                      <Th align="center" className={cx(wide, 'incident-review-col')}>{t('list.columns.investigation')}</Th>
                      <Th className={cx(wide, 'incident-time-col text-right')}>{t('list.columns.duration')}</Th>
                      <Th className={cx(wide, 'incident-owner-col text-right')}>{t('list.columns.assignee')}</Th>
                    </Tr>
                  </THead>
                  <TBody>{listed.items.flatMap(rows)}</TBody>
                </Table>
              )}
            </section>
            {paged && view === 'incidents' && (
              <div className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-panel [&>nav]:border-t-0">{pagination}</div>
            )}
          </div>
        </TabsContent>
        <TabsContent value="alerts" className="@container page-enter !pt-0">
          <div className="flex flex-col gap-3">
            <AlertStormStrip />
            <section className="ui-list overflow-x-auto">
              {(alerts.isPending || (alerts.isPlaceholderData && !alerts.data?.total)) && <SkeletonRows rows={3} label={t('alerts.loading')} />}
              {alerts.isError && !alerts.data && (
                <EmptyState tone="bad" title={t('alerts.failed')} action={<Button size="sm" onClick={() => void alerts.refetch()}>{t('list.retry')}</Button>}>{alerts.error.message}</EmptyState>
              )}
              {alerts.isError && alerts.data && (
                <StaleStrip message={t('list.stale')} onRetry={() => void alerts.refetch()} retryLabel={t('list.retry')} className="rounded-none border-x-0 border-t-0" />
              )}
              {!alerts.isPlaceholderData && alerts.data?.total === 0 && (
                severity !== ''
                  ? <EmptyState icon={<Search size={20} />} title={t('alerts.emptyFiltered')} action={<Button size="sm" onClick={() => update({ severity: '', page: '' })}>{t('alerts.showAll')}</Button>} />
                  : <EmptyState icon={<BellOff size={20} />} title={t('alerts.empty')} action={<Button size="sm" onClick={() => update({ view: 'incidents', status: 'all', page: '' })}>{t('list.showAll')}</Button>}>{t('alerts.emptyHint')}</EmptyState>
              )}
              {alerts.data && alerts.data.total > 0 && (
                <Table className="incident-table incident-active-alerts" busy={alerts.isPlaceholderData} aria-label={t('views.alerts')}>
                  <THead>
                    <Tr>
                      <Th align="center" className={cx(wide, 'incident-level-col')}>{t('list.columns.severity')}</Th>
                      <Th>{t('alerts.columns.title')}</Th>
                      <Th align="center" className={cx(wide, 'incident-alert-status-col')}>{t('list.columns.status')}</Th>
                      <Th className={cx(wide, 'incident-trigger-col text-right')}>{t('alerts.columns.triggers')}</Th>
                      <Th className={cx(wide, 'incident-time-col text-right')}>{t('alerts.columns.lastTriggered')}</Th>
                      <Th className={cx(wide, 'incident-fault-col')}>{t('alerts.columns.relatedFault')}</Th>
                    </Tr>
                  </THead>
                  <TBody>{alerts.data.items.map(alertRow)}</TBody>
                </Table>
              )}
            </section>
            {paged && view === 'alerts' && (
              <div className="overflow-hidden rounded-[var(--radius-panel)] border border-line bg-panel [&>nav]:border-t-0">{pagination}</div>
            )}
          </div>
        </TabsContent>
        <TabsContent value="actions" className="@container page-enter !pt-0">
          {isActions && (mine && !username
            ? <EmptyState title={tReview('followUps.noIdentity')} action={
              <Button size="sm" onClick={resetActions}>{t('list.reset')}</Button>
            } />
            : <ActionItemsTable query={actions} status={actionStatus} filtered={!!(actionStatus || owner || service || dateFrom || dateTo)}
              returnRow={returnRow} reset={resetActions} />)}
        </TabsContent>
        <TabsContent value="rules" className="page-enter !pt-0">
          {view === 'rules' && <AlertRulesSection embedded />}
        </TabsContent>
        <TabsContent value="silences" className="page-enter !pt-0">
          {view === 'silences' && <SilencesView />}
        </TabsContent>
        <TabsContent value="policies" className="page-enter !pt-0">
          {view === 'policies' && <PoliciesView />}
        </TabsContent>
        <TabsContent value="channels" className="page-enter !pt-0">
          {view === 'channels' && <ChannelsSection />}
        </TabsContent>
        <TabsContent value="inhibits" className="page-enter !pt-0">
          {view === 'inhibits' && <InhibitsView />}
        </TabsContent>
        <TabsContent value="intervals" className="page-enter !pt-0">
          {view === 'intervals' && <IntervalsView />}
        </TabsContent>
        <TabsContent value="fusion" className="page-enter !pt-0">
          {view === 'fusion' && <FusionView />}
        </TabsContent>
        <TabsContent value="investigation" className="page-enter !pt-0">
          {view === 'investigation' && <ToolsetsView />}
        </TabsContent>
      </PinnedPage>
    </Tabs>
  );
}
