import { keepPreviousData, useQueries, useQuery } from '@tanstack/react-query';
import { ArrowLeft, BellOff, CheckCircle2, ChevronRight, Search, SlidersHorizontal } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { Trans, useTranslation } from 'react-i18next';
import { Link, useSearchParams } from 'react-router';
import { api } from '../../lib/api';
import { formatDateTime, formatDuration } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Badge, Button, EmptyState, FilterSelect, PageHeader, Pagination, PinnedPage, SkeletonRows, StaleStrip, StatusPill, Table, TBody, Td, Th, THead, Tooltip, Tr, Tabs, TabsContent, TabsList, TabsTrigger, WarningBanner, type Tone } from '../../ui';
import type { IncidentReports, ReportStatus } from '../investigate/api';
import { usePostmortemStatuses } from '../postmortem/api';
import { PostmortemBadge } from '../postmortem/parts';
import { cx } from '../../ui/cx';
import { fetchActiveAlerts, pageSize, useIncidentGroups, useIngestStatus, type ActiveAlert, type Incident, type IncidentGroup, type IncidentStatus } from './api';
import { FlappingBadge, groupDuration, GroupMembers } from './group';
import { useIncidentOrigin } from './origin';
import { assigneeName, IncidentStatusPill, IncidentSuppressionPill, incidentTitle, SeverityBadge } from './parts';
import { formatTime } from './time';
import { AlertRulesSection } from '../alertrules/AlertRulesPage';
import { SilencesView } from '../silences/SilencesView';
import { FusionView } from '../fusion/FusionView';
import { ToolsetsView } from '../toolsets/ToolsetsView';
import { ChannelsSection } from '../notify/ChannelsSection';
import { PoliciesView } from '../alertpolicy/PoliciesView';
import { InhibitsView } from '../alertpolicy/InhibitsView';
import { IntervalsView } from '../alertpolicy/IntervalsView';

const dutyViews = ['incidents', 'alerts', 'rules', 'silences'] as const;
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
const columns = 5;
const invBadgeTone: Partial<Record<ReportStatus, Tone>> = {
  queued: 'info',
  investigating: 'info',
  awaiting_review: 'warn',
  confirmed: 'ok',
  rejected: 'neutral',
  inconclusive: 'warn',
  failed: 'bad',
};

/**
 * The incident list, one row per fault group: a group of one reads like the incident itself, a larger
 * one shows its primary with how many more and unfolds into its members. The filters and the page
 * live in the URL so a reload keeps them.
 */
export function IncidentListPage() {
  const { t } = useTranslation('incidents');
  const { t: tInv } = useTranslation('investigate');
  const timezone = useTimezone();
  const [params, setParams] = useSearchParams();
  const origin = useIncidentOrigin();
  const view = views.find(value => value === params.get('view')) ?? 'incidents';
  const isAlerts = view === 'alerts';
  const inConfig = (configViews as readonly string[]).includes(view);
  const [lastConfigView, setLastConfigView] = useState<string>('policies');
  useEffect(() => {
    if (inConfig) setLastConfigView(view);
  }, [inConfig, view]);
  const status = statusOptions.find(value => value === params.get('status')) ?? defaultStatus;
  const severity = severities.find(value => value === params.get('severity')) ?? '';
  const page = Math.max(1, Number(params.get('page')) || 1);
  const groups = useIncidentGroups({ status: apiStatus[status] ?? status, severity, page }, view === 'incidents');
  // Nothing in progress under the default view: the most recent incidents fill the page instead of an empty box.
  const calm = view === 'incidents' && status === defaultStatus && severity === '' && page === 1 && groups.data?.total === 0;
  const recent = useIncidentGroups({ status: apiStatus.all, severity: '', page: 1 }, calm);
  const listed = calm ? recent.data : groups.data;
  const primaryIds = useMemo(
    () => (view === 'incidents' ? (listed?.items.map(group => group.primary_id || group.members[0]?.id).filter(Boolean) ?? []) : []),
    [view, listed],
  );
  const postmortems = usePostmortemStatuses(primaryIds);
  const invQueries = useQueries({
    queries: view === 'incidents'
      ? primaryIds.map(id => ({
          queryKey: ['investigate', 'incident', String(id)],
          queryFn: () => api<IncidentReports>(`/investigations/incident/${id}`),
          staleTime: 30_000,
          retry: false,
        }))
      : [],
  });
  const invStatusById = new Map<number, ReportStatus>();
  primaryIds.forEach((id, idx) => {
    const data = invQueries[idx]?.data;
    const st = data?.report?.status ?? data?.group?.covered_by?.status;
    if (st && st !== 'skipped') invStatusById.set(id, st);
  });
  const alerts = useQuery({
    queryKey: ['incidents', 'alerts', { severity, page }],
    queryFn: () => fetchActiveAlerts({ page, severity }),
    enabled: isAlerts,
    refetchInterval: 15_000,
    placeholderData: keepPreviousData,
    retry: false,
  });
  const [open, setOpen] = useState<Set<number>>(new Set());

  const ingest = useIngestStatus();
  const notConfigured = ingest.data?.configured === false;

  // A page past the end (stale link, or rows were cleaned up) has nothing to show: move to the last page.
  const activeList = isAlerts ? alerts : groups;
  const total = activeList.data?.total ?? 0;
  const stale = activeList.isPlaceholderData;
  useEffect(() => {
    const last = Math.max(1, Math.ceil(total / pageSize));
    if (activeList.data && !stale && page > last) {
      const next = new URLSearchParams(params);
      if (last === 1) next.delete('page');
      else next.set('page', String(last));
      setParams(next, { replace: true });
    }
  }, [activeList.data, stale, total, page, params, setParams]);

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
  const statusCell = (incident: Incident, value: IncidentStatus) => {
    const id = incident.id;
    const invStatus = invStatusById.get(id);
    return (
      <span className="inline-flex flex-wrap items-center gap-1.5">
        <IncidentStatusPill status={value} incident={incident} />
        {invStatus && (
          <Tooltip content={t('list.investigationStatusTip', { status: tInv(`status.${invStatus}`) })}>
            <span tabIndex={0} className="ui-swap inline-flex rounded outline-offset-2">
              <Badge tone={invBadgeTone[invStatus] ?? 'neutral'}>{tInv(`status.${invStatus}`)}</Badge>
            </span>
          </Tooltip>
        )}
        {postmortems.data?.has(id) && <span className="ui-swap inline-flex"><PostmortemBadge named status={postmortems.data.get(id)!} /></span>}
      </span>
    );
  };
  const alertStatusCell = (alert: ActiveAlert) => {
    const firing = alert.activity.status === 'firing';
    return (
      <span className="inline-flex flex-wrap items-center gap-1.5">
        <StatusPill tone={firing ? 'bad' : 'neutral'}>{t(firing ? 'alerts.status.firing' : 'alerts.status.resolving')}</StatusPill>
        {alert.suppressed && <IncidentSuppressionPill incident={alert} />}
      </span>
    );
  };

  const rows = (group: IncidentGroup) => {
    const primary = group.members.find(member => member.id === group.primary_id) ?? group.members[0];
    if (!primary) return [];
    const many = group.member_count > 1;
    const expanded = many && open.has(group.id);
    const duration = formatDuration(groupDuration(group));
    const out = [
      <Tr key={group.id} className={cx('motion-fast relative transition-colors hover:bg-panel-2', expanded && 'bg-panel-2/60')}>
        <Td className="w-0 align-top @[760px]:w-auto @[760px]:align-middle"><SeverityBadge severity={group.severity} /></Td>
        <Td className="pr-4 @[760px]:pr-0">
          <span className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
            <Link to={`/incidents/${primary.id}`} state={origin} className="font-medium text-fg after:absolute after:inset-0">{incidentTitle(primary, t)}</Link>
            {many && (
              <button
                type="button"
                aria-expanded={expanded}
                onClick={() => toggle(group.id)}
                className={cx(
                  'motion-fast relative z-10 inline-flex shrink-0 items-center gap-0.5 rounded-md border px-1.5 text-xs leading-5 transition-colors',
                  expanded ? 'border-line-strong bg-panel-2 text-fg' : 'border-line text-muted hover:border-line-strong hover:text-fg',
                )}
              >
                <ChevronRight size={12} aria-hidden className={cx('motion-base transition-transform', expanded && 'rotate-90')} />
                {t('group.related', { count: group.member_count - 1 })}
              </button>
            )}
            <FlappingBadge member={primary} />
          </span>
          <span className="block text-xs text-muted">
            {[`#${primary.id}`, primary.object || primary.service, t('list.alerts', { count: primary.alert_count })].filter(Boolean).join(' · ')}
          </span>
          {/* Narrow: the status, duration and assignee columns fold into a line under the title. */}
          <span className="mt-1.5 flex flex-wrap items-center gap-x-2.5 gap-y-1 @[760px]:hidden">
            {statusCell(primary, group.status)}
            <span className="text-xs tabular-nums text-muted">{t('list.startedAt', { time: formatTime(group.started_at, timezone) })} · {duration}</span>
            <span className={cx('text-xs', assigneeName(primary) ? 'text-fg' : 'text-muted')}>{assigneeName(primary) || t('unassigned')}</span>
          </span>
        </Td>
        <Td className={wide}>{statusCell(primary, group.status)}</Td>
        <Td className={cx(wide, 'text-right tabular-nums')}>
          <span className="block tabular-nums">{duration}</span>
          <Tooltip content={formatDateTime(group.started_at, timezone)}>
            <span className="block text-xs tabular-nums text-muted">{t('list.startedAt', { time: formatTime(group.started_at, timezone) })}</span>
          </Tooltip>
        </Td>
        <Td className={cx(wide, 'pl-8', !assigneeName(primary) && 'text-muted')}>{assigneeName(primary) || t('unassigned')}</Td>
      </Tr>,
    ];
    if (expanded) {
      out.push(
        <tr key={`${group.id}-members`} className="border-t border-panel-2">
          <td colSpan={columns} className="p-0 pb-2 pl-3 @[760px]:pl-7">
            <GroupMembers group={group} className="border-l-2 border-line" />
          </td>
        </tr>,
      );
    }
    return out;
  };

  const alertRow = (alert: ActiveAlert) => {
    const fault = alert.related_fault;
    const faultLink = fault ? `/incidents/${fault.report_incident_id}?report=${fault.report_id}#investigation` : '';
    const lastTime = formatTime(alert.activity.last_triggered_at, timezone);
    const fullLastTime = formatDateTime(alert.activity.last_triggered_at, timezone);
    return (
      <Tr key={alert.activity.id} className="motion-fast relative transition-colors hover:bg-panel-2">
        <Td className="w-0 align-top @[760px]:w-auto @[760px]:align-middle"><SeverityBadge severity={alert.severity} /></Td>
        <Td className="pr-4 @[760px]:pr-0">
          <span className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
            <Link to={`/incidents/${alert.id}`} state={origin} className="font-medium text-fg after:absolute after:inset-0">{incidentTitle(alert, t)}</Link>
          </span>
          <span className="block text-xs text-muted">
            {[`#${alert.id}`, alert.object || alert.service].filter(Boolean).join(' · ')}
          </span>
          <span className="mt-1.5 flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs @[760px]:hidden">
            {alertStatusCell(alert)}
            <span className="tabular-nums text-muted">{t('alerts.triggered', { count: alert.activity.trigger_count })}</span>
            <Tooltip content={fullLastTime}>
              <time dateTime={alert.activity.last_triggered_at} tabIndex={0} className="relative z-10 rounded-sm tabular-nums text-muted outline-offset-2">
                {t('alerts.lastTriggered', { time: lastTime })}
              </time>
            </Tooltip>
            {fault && (
              <span className="inline-flex min-w-0 max-w-full items-center gap-1.5 text-muted">
                <Tooltip content={fault.title}>
                  <span tabIndex={0} className="relative z-10 truncate rounded-sm outline-offset-2">{t('alerts.relatedFault', { title: fault.title })}</span>
                </Tooltip>
                <span aria-hidden className="shrink-0 text-dim">·</span>
                <Link to={faultLink} state={origin} className="relative z-10 shrink-0 text-accent-fg hover:underline">{t('alerts.viewAnalysis')}</Link>
              </span>
            )}
          </span>
        </Td>
        <Td className={cx(wide, 'whitespace-nowrap text-muted')}>{t('alerts.triggered', { count: alert.activity.trigger_count })}</Td>
        <Td className={cx(wide, 'whitespace-nowrap')}>
          <Tooltip content={fullLastTime}>
            <time dateTime={alert.activity.last_triggered_at} tabIndex={0} className="relative z-10 rounded-sm tabular-nums text-muted outline-offset-2">
              {lastTime}
            </time>
          </Tooltip>
        </Td>
        <Td className={wide}>{alertStatusCell(alert)}</Td>
        <Td className={wide}>
          {fault ? (
            <span className="flex flex-wrap items-center gap-x-1.5 gap-y-0.5">
              <Tooltip content={fault.title}>
                <span tabIndex={0} className="relative z-10 max-w-[260px] truncate rounded-sm text-muted outline-offset-2">{fault.title}</span>
              </Tooltip>
              <span aria-hidden className="text-dim">·</span>
              <Link to={faultLink} state={origin} className="relative z-10 shrink-0 text-accent-fg hover:underline">{t('alerts.viewAnalysis')}</Link>
            </span>
          ) : <span className="text-dim">—</span>}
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

  const groupsFooter = groups.data && groups.data.total > pageSize && (
    <Pagination page={page} pageSize={pageSize} total={groups.data.total} onPage={value => update({ page: String(value) })} />
  );
  const alertsFooter = alerts.data && alerts.data.total > pageSize && (
    <Pagination page={page} pageSize={pageSize} total={alerts.data.total} onPage={value => update({ page: String(value) })} />
  );

  return (
    <Tabs className="flex min-h-0 flex-col md:h-full" value={view} onValueChange={value => update({ view: value, page: '' })}>
      <PinnedPage
        scroll={inConfig ? 'page' : 'card'}
        fill={(isAlerts && (alerts.data?.total ?? 0) > pageSize) || (view === 'incidents' && (groups.data?.total ?? 0) > pageSize)}
        scrollKey={`${view}:${page}`}
        footer={isAlerts ? alertsFooter : view === 'incidents' ? groupsFooter : undefined}
        header={(
          <>
            <PageHeader
              title={inConfig ? t('configMode.title') : t('title')}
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
              <WarningBanner title={t('ingest.title')}>
                <Trans t={t} i18nKey="ingest.body" components={{ code: <code className="font-mono text-xs" /> }} />
              </WarningBanner>
            )}
            <TabsList aria-label={inConfig ? t('configMode.title') : t('title')}>
              {(inConfig ? configViews : dutyViews).map(key => (
                <TabsTrigger key={key} value={key}>{t(`views.${key}`)}</TabsTrigger>
              ))}
            </TabsList>
            {settingViews.includes(view) ? null : isAlerts ? (
              <div className="flex flex-wrap gap-2">{severityFilter}</div>
            ) : (
              <div className="flex flex-wrap items-center gap-2">
                <FilterSelect
                  label={t('filters.status')}
                  value={status}
                  onChange={value => update({ status: value, page: '' })}
                  options={statusOptions.map(value => ({ value, label: t(`status.${value}`) }))}
                />
                {severityFilter}
                {groups.data && (
                  <span className="ml-auto text-xs tabular-nums text-dim">
                    {t('list.groupCount', { count: groups.data.total })}
                    {allGroupsLoaded && loadedMemberCount > groups.data.total && (
                      <> · {t('list.memberTotal', { count: loadedMemberCount })}</>
                    )}
                  </span>
                )}
              </div>
            )}
          </>
        )}
      >
        <TabsContent value="incidents" className="@container page-enter pt-0">
          <>
            {groups.isPending && <SkeletonRows rows={3} label={t('list.loading')} />}
            {groups.isError && !groups.data && (
              <EmptyState tone="bad" title={t('list.failed')} action={<Button size="sm" onClick={() => void groups.refetch()}>{t('list.retry')}</Button>}>{groups.error.message}</EmptyState>
            )}
            {groups.isError && groups.data && (
              <StaleStrip message={t('list.stale')} onRetry={() => void groups.refetch()} retryLabel={t('list.retry')} className="rounded-none border-x-0 border-t-0" />
            )}
            {calm && (
              <>
                <p className="m-0 flex items-center gap-2 border-b border-panel-2 px-4 py-3 text-[13px] text-muted">
                  <CheckCircle2 size={15} aria-hidden className="text-ok" />
                  {t('list.calm')}
                  {(recent.data?.total ?? 0) > 0 && (
                    <Button size="sm" variant="ghost" className="ml-auto" onClick={() => update({ status: 'all', page: '' })}>{t('list.showAll')}</Button>
                  )}
                </p>
                {recent.data?.total === 0 && <EmptyState icon={<CheckCircle2 size={20} />} title={t('list.empty')} />}
                {recent.data && recent.data.total > 0 && (
                  <Table className="@[760px]:min-w-[640px]" aria-label={t('list.recent')}>
                    <THead>
                      <Tr>
                        <Th className="w-0 @[760px]:w-auto">{t('list.columns.severity')}</Th><Th className="pr-4 @[760px]:pr-0">{t('list.recent')}</Th>
                        <Th className={wide}>{t('list.columns.status')}</Th><Th className={cx(wide, 'text-right')}>{t('list.columns.duration')}</Th><Th className={cx(wide, 'pl-8')}>{t('list.columns.assignee')}</Th>
                      </Tr>
                    </THead>
                    <TBody>{recent.data.items.flatMap(rows)}</TBody>
                  </Table>
                )}
              </>
            )}
            {!calm && groups.data?.total === 0 && (
              filtered
                ? <EmptyState icon={<Search size={20} />} title={t('list.emptyFiltered')} action={<Button size="sm" onClick={() => update({ status: 'all', severity: '', page: '' })}>{t('list.showAll')}</Button>} />
                : <EmptyState icon={<CheckCircle2 size={20} />} title={t('list.empty')} />
            )}
            {groups.data && groups.data.total > 0 && (
              <Table className="@[760px]:min-w-[640px]">
                <THead>
                  <Tr>
                    <Th className="w-0 @[760px]:w-auto">{t('list.columns.severity')}</Th><Th className="pr-4 @[760px]:pr-0">{t('list.columns.incident')}</Th>
                    <Th className={wide}>{t('list.columns.status')}</Th><Th className={cx(wide, 'text-right')}>{t('list.columns.duration')}</Th><Th className={cx(wide, 'pl-8')}>{t('list.columns.assignee')}</Th>
                  </Tr>
                </THead>
                <TBody>{groups.data.items.flatMap(rows)}</TBody>
              </Table>
            )}
          </>
        </TabsContent>
        <TabsContent value="alerts" className="@container page-enter pt-0">
          <>
            {alerts.isPending && <SkeletonRows rows={3} label={t('alerts.loading')} />}
            {alerts.isError && !alerts.data && (
              <EmptyState tone="bad" title={t('alerts.failed')} action={<Button size="sm" onClick={() => void alerts.refetch()}>{t('list.retry')}</Button>}>{alerts.error.message}</EmptyState>
            )}
            {alerts.isError && alerts.data && (
              <StaleStrip message={t('list.stale')} onRetry={() => void alerts.refetch()} retryLabel={t('list.retry')} className="rounded-none border-x-0 border-t-0" />
            )}
            {alerts.data?.total === 0 && (
              severity !== ''
                ? <EmptyState icon={<Search size={20} />} title={t('alerts.emptyFiltered')} action={<Button size="sm" onClick={() => update({ severity: '', page: '' })}>{t('alerts.showAll')}</Button>} />
                : <EmptyState icon={<BellOff size={20} />} title={t('alerts.empty')}>{t('alerts.emptyHint')}</EmptyState>
            )}
            {alerts.data && alerts.data.total > 0 && (
              <Table className="@[760px]:min-w-[720px]">
                <THead>
                  <Tr>
                    <Th className="w-0 @[760px]:w-auto">{t('list.columns.severity')}</Th>
                    <Th className="pr-4 @[760px]:pr-0">{t('alerts.columns.title')}</Th>
                    <Th className={wide}>{t('alerts.columns.triggers')}</Th>
                    <Th className={wide}>{t('alerts.columns.lastTriggered')}</Th>
                    <Th className={wide}>{t('list.columns.status')}</Th>
                    <Th className={wide}>{t('alerts.columns.relatedFault')}</Th>
                  </Tr>
                </THead>
                <TBody>{alerts.data.items.map(alertRow)}</TBody>
              </Table>
            )}
          </>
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
