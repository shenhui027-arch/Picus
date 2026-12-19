import { useQuery } from '@tanstack/react-query';
import { ChevronRight } from 'lucide-react';
import { useMemo, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import type { NavCountEntry } from '../../app/navApi';
import { api } from '../../lib/api';
import { formatDuration } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Ago, Badge, ChartSkeleton, gridRow, HorizontalBarChart, MetricGauge, Spinner, StatusDot, TagCell, ToggleChips, Tooltip, TrendComboChart, type Tone, type TrendSeries } from '../../ui';
import { cx } from '../../ui/cx';
import { OverviewPanel } from './OverviewPanel';
import { useApprovals, useApprovalStats, type ActionRequest } from '../actions/api';
import { isMcp, riskOf, RiskBadge, useActionName, useRequester } from '../actions/parts';
import type { Change } from '../home/api';
import { CardSummary, panelLink, useAuditActionName } from '../home/parts';
import { active as inspectionActive, useInspectionStats, type Task as InspectionTask } from '../inspections/api';
import { CountBar } from '../inspections/parts';
import { useSkills, type Skill } from '../skills/api';
import { useWorkflowStats, type RunStatus, type Workflow } from '../workflows/api';
import { RunStatusBadge } from '../workflows/parts';

const soonMs = 15 * 60_000;
const maxTimelineItems = 20;
const maxSkillsShown = 8;
const maxCategoryChips = 7;

const automationChangePrefixes = ['workflow.', 'inspection.', 'action.', 'approval.', 'skills.', 'skill.', 'mcp.'];

export const wfDotTone: Record<RunStatus, Tone> = {
  queued: 'neutral',
  running: 'info',
  waiting: 'warn',
  succeeded: 'ok',
  failed: 'bad',
  interrupted: 'warn',
  skipped: 'neutral',
  cancelled: 'neutral',
};

function PendingApprovalsPanel({
  items,
  total,
  loading,
  error,
  onRetry,
}: {
  items: ActionRequest[];
  total: number;
  loading: boolean;
  error?: boolean;
  onRetry?: () => void;
}) {
  const { t } = useTranslation('common');
  const actionName = useActionName();
  const requester = useRequester();

  const now = Date.now();
  const shown = items.slice(0, 20);
  return (
    <OverviewPanel
      loading={loading}
      error={error}
      empty={items.length === 0}
      onRetry={onRetry}
      title={t('overview.dashboard.pendingApprovalsTitle')}
      count={total}
      action={
        <Link to="/approvals" className={cx(panelLink, 'inline-flex items-center gap-0.5 whitespace-nowrap')}>
          <span>{t('overview.dashboard.allApprovals')}</span>
          <ChevronRight size={13} aria-hidden />
        </Link>
      }
    >
      <ul className="grid grid-cols-[auto_minmax(0,1fr)_auto] gap-x-3 @[480px]:grid-cols-[auto_minmax(0,1fr)_auto_auto]">
        {shown.map(item => {
          const target = isMcp(item) ? [item.mcp?.server, item.mcp?.tool].filter(Boolean).join(' / ') : item.device_name;
          const remainingMs = item.expires_at ? Date.parse(item.expires_at) - now : null;
          return (
            <li key={item.id} className={cx(gridRow, 'border-t border-panel-2 first:border-t-0')}>
              <Link
                to={`/approvals?id=${item.id}`}
                data-quiet-focus
                className={cx(gridRow, 'overview-row')}
              >
                <TagCell>
                  <RiskBadge risk={riskOf(item)} />
                </TagCell>
                <span className="flex min-w-0 flex-col gap-0.5">
                  <span className="min-w-0 truncate font-medium text-fg">{actionName(item.action)}</span>
                  {target && <span className="truncate font-mono text-xs text-muted">{target}</span>}
                  <span className="truncate text-xs text-dim @[480px]:hidden">{requester(item)}</span>
                </span>
                <span className="hidden max-w-[110px] truncate text-xs text-muted @[480px]:block">{requester(item)}</span>
                <span className={cx('justify-self-end whitespace-nowrap text-xs tabular-nums text-muted', remainingMs !== null && remainingMs > 0 && remainingMs < soonMs && 'font-medium text-warn')}>
                  {remainingMs !== null && remainingMs > 0 ? t('todo.left', { ns: 'home', duration: formatDuration(remainingMs) }) : ''}
                </span>
              </Link>
            </li>
          );
        })}
      </ul>
      {total > shown.length && (
        <CardSummary>
          <span className="tabular-nums">{t('overview.dashboard.listTruncated', { shown: shown.length, total })}</span>
        </CardSummary>
      )}
    </OverviewPanel>
  );
}

interface TimelineEntry {
  key: string;
  at: string;
  kindLabel: string;
  title: string;
  subject?: string;
  tone: Tone;
  to: string | null;
  trailing: ReactNode;
}

function AutomationTimelinePanel({
  entries,
  loading,
  error,
  onRetry,
}: {
  entries: TimelineEntry[];
  loading: boolean;
  error?: boolean;
  onRetry?: () => void;
}) {
  const { t } = useTranslation('common');
  const timezone = useTimezone();

  return (
    <OverviewPanel
      title={t('overview.dashboard.timelineTitle')}
      count={entries.length}
      loading={loading}
      error={error}
      onRetry={onRetry}
      empty={entries.length === 0}
    >
      <ul className="grid grid-cols-[auto_auto_minmax(0,1fr)] gap-x-2.5 py-1.5 @[460px]:grid-cols-[auto_auto_minmax(0,1fr)_auto] @[600px]:grid-cols-[auto_auto_auto_minmax(0,1fr)_auto]">
        {entries.map(entry => {
          const cells = (
            <>
              <Ago at={entry.at} timezone={timezone} className="whitespace-nowrap text-right text-xs tabular-nums text-dim" />
              <span aria-hidden className="relative row-span-2 flex w-1.5 justify-center self-stretch @[460px]:row-auto">
                <span className="absolute -bottom-4 -top-4 w-px bg-line group-first:top-1/2 group-last:bottom-1/2" />
                <StatusDot tone={entry.tone} size="xs" className="relative mt-1.5 self-start @[460px]:mt-0 @[460px]:self-center" />
              </span>
              <span className="hidden @[600px]:contents">
                <TagCell>
                  <span className="rounded bg-panel-2 px-1.5 text-xs font-medium leading-4 text-muted">{entry.kindLabel}</span>
                </TagCell>
              </span>
              <span className="min-w-0">
                <span className="block truncate font-medium text-fg">{entry.title}</span>
                <span className="block truncate text-xs text-muted">
                  <span className="mr-1.5 @[600px]:hidden">{entry.kindLabel}</span>
                  {entry.subject && <span className="font-mono">{entry.subject}</span>}
                </span>
              </span>
              {entry.trailing && (
                <span className="col-start-3 justify-self-start @[460px]:col-auto @[460px]:justify-self-end">{entry.trailing}</span>
              )}
            </>
          );

          return (
            <li key={entry.key} className={cx('group', gridRow)}>
              {entry.to ? (
                <Link
                  to={entry.to}
                  data-quiet-focus
                  className={cx(gridRow, 'overview-row')}
                >
                  {cells}
                </Link>
              ) : (
                <div className={cx(gridRow, 'overview-row')}>{cells}</div>
              )}
            </li>
          );
        })}
      </ul>
      {entries.length <= 5 && (
        <CardSummary>
          <span className="tabular-nums">{t('overview.dashboard.timelineSummary', { count: entries.length })}</span>
        </CardSummary>
      )}
    </OverviewPanel>
  );
}

const shortDay = (ymd: string) => (ymd.length >= 10 ? ymd.slice(5) : ymd);

function AutomationActivityPanel({
  hasWorkflows,
  hasInspections,
  hasApprovals,
}: {
  hasWorkflows: boolean;
  hasInspections: boolean;
  hasApprovals: boolean;
}) {
  const { t } = useTranslation(['common', 'workflows', 'inspections', 'actions']);
  const wfStats = useWorkflowStats(14, hasWorkflows);
  const inspStats = useInspectionStats(14, hasInspections);
  const apprStats = useApprovalStats(14, hasApprovals);

  const dates = useMemo(() => {
    const raw = wfStats.data?.daily ?? inspStats.data?.daily ?? apprStats.data?.daily ?? [];
    return raw.map(p => shortDay(p.date));
  }, [apprStats.data, inspStats.data, wfStats.data]);

  const series = useMemo<TrendSeries[]>(() => {
    if (dates.length === 0) return [];
    const out: TrendSeries[] = [];
    if (wfStats.data?.daily?.length) {
      out.push({
        name: t('common:overview.dashboard.kindWorkflow'),
        type: 'bar',
        stack: 'activity',
        tone: 'info',
        barMaxWidth: 16,
        data: wfStats.data.daily.map(p => p.succeeded + p.failed + p.interrupted + p.cancelled + p.skipped + p.active),
      });
    }
    if (inspStats.data?.daily?.length) {
      out.push({
        name: t('common:overview.dashboard.kindInspection'),
        type: 'bar',
        stack: 'activity',
        tone: 'ok',
        barMaxWidth: 16,
        data: inspStats.data.daily.map(p => p.runs),
      });
    }
    if (apprStats.data?.daily?.length) {
      out.push({
        name: t('common:overview.dashboard.kindAction'),
        type: 'bar',
        stack: 'activity',
        tone: 'accent',
        barMaxWidth: 16,
        data: apprStats.data.daily.map(
          p => p.pending + p.approved + p.running + p.succeeded + p.failed + p.unknown + p.rejected + p.expired + p.cancelled,
        ),
      });
    }
    return out;
  }, [apprStats.data, dates.length, inspStats.data, t, wfStats.data]);

  const gauges = useMemo(() => {
    const wfDaily = wfStats.data?.daily ?? [];
    const wfOk = wfDaily.reduce((s, p) => s + p.succeeded, 0);
    const wfEnded = wfDaily.reduce((s, p) => s + p.succeeded + p.failed + p.interrupted, 0);
    const wfRate = wfEnded > 0 ? Number(((wfOk / wfEnded) * 100).toFixed(1)) : null;

    const inspDaily = inspStats.data?.daily ?? [];
    const inspPass = inspDaily.reduce((s, p) => s + p.pass, 0);
    const inspJudged = inspDaily.reduce((s, p) => s + p.pass + p.warn + p.fail, 0);
    const inspRate = inspJudged > 0 ? Number(((inspPass / inspJudged) * 100).toFixed(1)) : null;

    const apprFunnel = apprStats.data?.funnel;
    const apprDaily = apprStats.data?.daily ?? [];
    const apprTotal = apprFunnel
      ? apprFunnel.requested
      : apprDaily.reduce(
          (s, p) => s + p.pending + p.approved + p.running + p.succeeded + p.failed + p.unknown + p.rejected + p.expired + p.cancelled,
          0,
        );
    const apprExpired = apprFunnel ? apprFunnel.expired : apprDaily.reduce((s, p) => s + p.expired, 0);
    const apprRate = apprTotal > 0 ? Number((((apprTotal - apprExpired) / apprTotal) * 100).toFixed(1)) : null;

    return [
      hasWorkflows ? { key: 'wf', label: t('workflows:charts.successRate'), value: wfRate } : null,
      hasInspections ? { key: 'insp', label: t('inspections:charts.globalPassRate'), value: inspRate } : null,
      hasApprovals ? { key: 'appr', label: t('actions:charts.slaTimely'), value: apprRate } : null,
    ].filter((g): g is { key: string; label: string; value: number | null } => g !== null);
  }, [apprStats.data, hasApprovals, hasInspections, hasWorkflows, inspStats.data, t, wfStats.data]);

  const activityPending = (hasWorkflows && wfStats.isPending && !wfStats.data)
    || (hasInspections && inspStats.isPending && !inspStats.data)
    || (hasApprovals && apprStats.isPending && !apprStats.data);

  if (!activityPending && (dates.length === 0 || series.length === 0)) return null;

  return (
    <OverviewPanel
      title={t('workflows:charts.trend14d')}
      className="col-span-full"
      scrollHeight={false}
    >
      {activityPending && dates.length === 0 ? (
        <div className="flex flex-col gap-3 px-4 py-3">
          <div className="flex flex-wrap items-center justify-around gap-4 border-b border-panel-2 pb-3">
            {[hasWorkflows, hasInspections, hasApprovals].filter(Boolean).map((_, idx) => (
              <span key={idx} className="ui-skeleton size-[96px] rounded-full" />
            ))}
          </div>
          <ChartSkeleton variant="bar" height={185} />
        </div>
      ) : (
        <div className="flex flex-col gap-3 px-4 py-3">
        {gauges.length > 0 && (
          <div className="flex flex-wrap items-center justify-around gap-4 border-b border-panel-2 pb-3">
            {gauges.map(g => (
              <MetricGauge
                key={g.key}
                value={g.value}
                min={0}
                max={100}
                target={95}
                unit="%"
                size={96}
                strokeWidth={8}
                label={g.label}
                bands={[
                  { from: 0, to: 75, tone: 'bad' },
                  { from: 75, to: 95, tone: 'warn' },
                  { from: 95, to: 100, tone: 'ok' },
                ]}
              />
            ))}
          </div>
        )}
          <TrendComboChart
            sourceKey="automation-activity-14d"
            dates={dates}
            series={series}
            yAxis={[{ minInterval: 1 }]}
            height={185}
            ariaLabel={t('workflows:charts.trend14d')}
          />
        </div>
      )}
    </OverviewPanel>
  );
}

function SkillsShowcasePanel() {
  const { t } = useTranslation(['common', 'skills']);
  const skills = useSkills();
  const [selectedCategory, setSelectedCategory] = useState<string>('');

  const items = skills.data?.items ?? [];
  const categories = useMemo(() => {
    const counts = new Map<string, number>();
    for (const skill of items) {
      if (!skill.category) continue;
      counts.set(skill.category, (counts.get(skill.category) ?? 0) + 1);
    }
    return [...counts.entries()]
      .sort((a, b) => b[1] - a[1] || a[0].localeCompare(b[0]))
      .slice(0, maxCategoryChips);
  }, [items]);

  const activeCategory = selectedCategory && categories.some(([cat]) => cat === selectedCategory) ? selectedCategory : '';
  const enabledCount = items.filter(skill => skill.enabled).length;
  const filtered = items
    .filter(skill => (!activeCategory || skill.category === activeCategory) && (activeCategory ? true : skill.enabled))
    .sort((a, b) => b.uses - a.uses || (a.display_title || a.title || a.name).localeCompare(b.display_title || b.title || b.name));
  const shown = (filtered.length > 0 ? filtered : items).slice(0, maxSkillsShown);
  const categoryItems = useMemo(
    () =>
      categories.map(([cat, count]) => {
        const uses = items.filter(s => s.category === cat).reduce((sum, s) => sum + (s.uses ?? 0), 0);
        return {
          key: cat,
          label: t(`skills:categories.${cat}`, { defaultValue: cat }),
          value: uses > 0 ? uses : count,
          detail: uses > 0
            ? `${count} · ${t('common:overview.dashboard.usedCount', { count: uses })}`
            : String(count),
        };
      }),
    [categories, items, t],
  );

  return (
    <OverviewPanel
      scrollHeight={false}
      loading={skills.isPending}
      error={skills.isError}
      empty={items.length === 0}
      onRetry={() => void skills.refetch()}
      title={t('common:overview.dashboard.skillsTitle')}
      count={items.length}
      action={
        <span className="flex flex-wrap items-center gap-x-3 gap-y-1">
          {items.length > 0 && (
            <span className="text-xs tabular-nums text-dim">
              {t('common:overview.dashboard.skillsEnabledSummary', { enabled: enabledCount, total: items.length })}
            </span>
          )}
          <Link to="/skills" className={cx(panelLink, 'inline-flex items-center gap-0.5 whitespace-nowrap')}>
            <span>{t('common:overview.dashboard.allSkills')}</span>
            <ChevronRight size={13} aria-hidden />
          </Link>
        </span>
      }
    >
      <div className="flex flex-col">
        {categories.length >= 2 && (
          <div className="border-b border-panel-2 px-4 py-2.5">
            <ToggleChips
              single
              aria-label={t('common:overview.dashboard.skillsTitle')}
              value={[activeCategory]}
              onChange={vals => setSelectedCategory(vals[0] ?? '')}
              options={[
                { value: '', label: t('common:overview.dashboard.skillsAllCategories') },
                ...categories.map(([category, count]) => ({
                  value: category,
                  label: (
                    <span className="inline-flex items-center gap-1.5">
                      <span>{t(`skills:categories.${category}`, { defaultValue: category })}</span>
                      <span className="tabular-nums text-xs opacity-75">{count}</span>
                    </span>
                  ),
                })),
              ]}
            />
            {categoryItems.length > 0 && (
              <div className="mt-2.5">
                <HorizontalBarChart
                  sourceKey="automation-skills-categories"
                  items={categoryItems}
                  height={Math.max(126, Math.min(184, categoryItems.length * 24 + 16))}
                  ariaLabel={t('common:overview.dashboard.skillsTitle')}
                  onItemClick={cat => setSelectedCategory(prev => (prev === cat ? '' : cat))}
                />
              </div>
            )}
          </div>
        )}

        <div className="overview-skills-list">
          {shown.map((skill: Skill) => {
            const title = skill.display_title || skill.title || skill.name;
            const description = skill.display_description || skill.description;
            const toolsCount = skill.skill_tools?.length ?? skill.tools?.length ?? 0;
            return (
              <Link
                key={skill.name}
                to={`/skills/${encodeURIComponent(skill.name)}`}
                data-quiet-focus
                className="group overview-row flex min-w-0 flex-col gap-1"
              >
                <div className="flex min-w-0 flex-col gap-1">
                  <div className="flex items-start justify-between gap-2">
                    <Tooltip content={title}>
                      <span className="min-w-0 flex-1 truncate text-[13px] font-medium text-fg group-hover:text-accent-text">
                        {title}
                      </span>
                    </Tooltip>
                    {!skill.enabled && <Badge tone="neutral">{t('skills:state.disabled')}</Badge>}
                    {skill.category && (
                      <span className="max-w-[42%] truncate text-xs text-muted">
                        {t(`skills:categories.${skill.category}`, { defaultValue: skill.category })}
                      </span>
                    )}
                  </div>
                  {description && <p className="line-clamp-2 text-[13px] leading-5 text-muted">{description}</p>}
                </div>

                <div className="mt-auto flex items-center justify-between gap-2 text-xs tabular-nums text-dim">
                  <span className="truncate font-mono">{skill.name}</span>
                  <span className="flex shrink-0 items-center gap-2">
                    {toolsCount > 0 && <span>{t('common:overview.dashboard.toolsCount', { count: toolsCount })}</span>}
                    {skill.uses > 0 && <span>{t('common:overview.dashboard.usedCount', { count: skill.uses })}</span>}
                  </span>
                </div>
              </Link>
            );
          })}
        </div>
      </div>
    </OverviewPanel>
  );
}

/** Workflows and inspection tasks with their latest runs; the cards and the timeline share one fetch. */
export function useAutomationLists(workflows: boolean, inspections: boolean) {
  const workflowsQuery = useQuery({
    queryKey: ['workflows', 'list'],
    queryFn: () => api<{ items: Workflow[]; total: number }>('/workflows'),
    enabled: workflows,
    refetchInterval: 15_000,
  });
  const inspectionsQuery = useQuery({
    queryKey: ['inspections', 'tasks'],
    queryFn: () => api<{ items: InspectionTask[]; total: number }>('/inspections/tasks'),
    enabled: inspections,
    refetchInterval: 15_000,
  });
  return { workflowsQuery, inspectionsQuery };
}

/** How an inspection's latest run came out, as a tone. */
export function inspectionRunTone(run: NonNullable<InspectionTask['last_run']>): Tone {
  if (inspectionActive(run)) return 'info';
  if (run.status === 'failed' || run.counts.fail > 0) return 'bad';
  if (run.counts.warn > 0) return 'warn';
  return run.counts.nodata || !run.counts.pass ? 'neutral' : 'ok';
}

export function AutomationDashboard({
  countItems,
  countsPending = false,
  changes,
  canConfigure,
}: {
  countItems: Record<string, NavCountEntry>;
  countsPending?: boolean;
  changes: Change[] | null | undefined;
  canConfigure: boolean;
}) {
  // Every namespace the panels below use loads here, in one wait: a panel that suspended on its own words froze the page on a cold load.
  const { t } = useTranslation(['common', 'home', 'inspections', 'skills', 'actions', 'workflows']);
  const actionName = useActionName();
  const auditActionName = useAuditActionName();

  const canCheckApprovals = canConfigure && (countsPending || (countItems.approvals?.state === 'ok' && (countItems.approvals.counts?.total ?? 0) > 0));
  const hasApprovals = countsPending || countItems.approvals?.state === 'ok';
  const hasWorkflows = countsPending || (countItems.workflows?.state === 'ok' && (countItems.workflows.counts?.total ?? 0) > 0);
  const hasInspections = countsPending || (countItems.inspections?.state === 'ok' && (countItems.inspections.counts?.total ?? 0) > 0);
  const showSkills = countsPending || (countItems.skills?.state === 'ok' && (countItems.skills.counts?.total ?? 0) > 0);

  const approvalsQuery = useApprovals('todo', 1, 'all', canCheckApprovals);

  const { workflowsQuery, inspectionsQuery } = useAutomationLists(hasWorkflows, hasInspections);

  const automationChanges = useMemo(
    () =>
      (changes ?? [])
        .filter(change => automationChangePrefixes.some(prefix => change.action.startsWith(prefix)))
        .slice(0, maxTimelineItems),
    [changes],
  );

  const timelineEntries = useMemo(() => {
    const list: TimelineEntry[] = [];
    const seenWorkflowRuns = new Set<number>();

    for (const wf of workflowsQuery.data?.items ?? []) {
      const run = wf.last_run;
      if (!run) continue;
      seenWorkflowRuns.add(run.id);
      list.push({
        key: `wf:${wf.id}:${run.id}`,
        at: run.created_at,
        kindLabel: t('common:overview.dashboard.kindWorkflow'),
        title: wf.name,
        tone: wfDotTone[run.status],
        to: `/workflows/${wf.id}/runs/${run.id}`,
        trailing: <RunStatusBadge status={run.status} />,
      });
    }

    for (const task of inspectionsQuery.data?.items ?? []) {
      const run = task.last_run;
      if (!run) continue;
      const running = inspectionActive(run);
      const tone = running ? 'accent' : inspectionRunTone(run);
      list.push({
        key: `insp:${task.id}:${run.id}`,
        at: run.started_at ?? run.created_at,
        kindLabel: t('common:overview.dashboard.kindInspection'),
        title: task.name,
        tone,
        to: `/inspections?task=${task.id}`,
        trailing: running ? (
          <Badge tone="accent">
            <span className="inline-flex items-center gap-1">
              <Spinner size={11} />
              {t('inspections:runStatus.running')}
            </span>
          </Badge>
        ) : run.status === 'failed' ? (
          <Badge tone="bad">{t('inspections:runStatus.failed')}</Badge>
        ) : (
          <CountBar counts={run.counts} interactive={false} />
        ),
      });
    }

    for (const change of automationChanges) {
      if (change.kind === 'workflow' && seenWorkflowRuns.has(change.id)) continue;
      let title = auditActionName(change.action) ?? change.action;
      if (change.kind === 'action') {
        title = actionName(change.action);
      } else if (change.kind === 'workflow') {
        const wfKey = ['manual', 'incident', 'schedule'].includes(change.action) ? change.action : 'other';
        title = t(`home:changes.workflow.${wfKey}`);
      }
      const to =
        change.kind === 'workflow' && change.parent_id > 0
          ? `/workflows/${change.parent_id}/runs/${change.id}`
          : change.kind === 'action'
            ? `/approvals?scope=all&id=${change.id}`
            : change.action.startsWith('inspection.task.') && change.id > 0
              ? `/inspections?task=${change.id}`
              : change.action.startsWith('skills.')
                ? '/skills'
                : change.action.startsWith('mcp.')
                  ? '/mcp'
                  : null;
      list.push({
        key: `chg:${change.kind}:${change.id}:${change.action}:${change.at}`,
        at: change.at,
        kindLabel: t('common:overview.dashboard.kindAction'),
        title,
        subject: change.subject || undefined,
        tone: change.status === 'failed' ? 'bad' : change.status === 'running' ? 'info' : 'neutral',
        to,
        trailing: null,
      });
    }

    return list
      .sort((a, b) => Date.parse(b.at) - Date.parse(a.at))
      .slice(0, maxTimelineItems);
  }, [workflowsQuery.data?.items, inspectionsQuery.data?.items, automationChanges, t, actionName, auditActionName]);

  const approvalItems = approvalsQuery.data?.items ?? [];
  const timelineLoading = (hasWorkflows && workflowsQuery.isPending) || (hasInspections && inspectionsQuery.isPending);
  const timelineError = (hasWorkflows && workflowsQuery.isError) || (hasInspections && inspectionsQuery.isError);
  const showTimeline = hasWorkflows || hasInspections || timelineEntries.length > 0;
  if (!canCheckApprovals && !showTimeline && !showSkills) return null;

  return (
    <div className="overview-grid overview-automation">
      {(hasWorkflows || hasInspections || hasApprovals) && (
        <AutomationActivityPanel
          hasWorkflows={hasWorkflows}
          hasInspections={hasInspections}
          hasApprovals={hasApprovals}
        />
      )}
      {canCheckApprovals && (
        <PendingApprovalsPanel
          items={approvalItems}
          total={approvalsQuery.data?.todo_count ?? approvalsQuery.data?.total ?? approvalItems.length}
          loading={approvalsQuery.isPending}
          error={approvalsQuery.isError}
          onRetry={() => void approvalsQuery.refetch()}
        />
      )}
      {showTimeline && (
        <AutomationTimelinePanel
          entries={timelineEntries}
          loading={timelineLoading}
          error={timelineError}
          onRetry={() => {
            if (hasWorkflows) void workflowsQuery.refetch();
            if (hasInspections) void inspectionsQuery.refetch();
          }}
        />
      )}
      {showSkills && <SkillsShowcasePanel />}
    </div>
  );
}
