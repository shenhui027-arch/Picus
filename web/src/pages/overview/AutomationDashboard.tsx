import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { ChevronRight } from 'lucide-react';
import { useMemo, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import type { NavCountEntry } from '../../app/navApi';
import { api } from '../../lib/api';
import { formatDuration } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Ago, Badge, BlockError, gridRow, Spinner, StatusDot, TagCell, ToggleChips, Tooltip, type PanelHeight, type PanelHeightBreak, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { type ActionRequest } from '../actions/api';
import { isMcp, riskOf, RiskBadge, useActionName, useRequester } from '../actions/parts';
import type { Change } from '../home/api';
import { CardSummary, HomePanel, panelLink, SkeletonRows, useAuditActionName } from '../home/parts';
import { active as inspectionActive, type Task as InspectionTask } from '../inspections/api';
import { CountBar } from '../inspections/parts';
import { useSkills, type Skill } from '../skills/api';
import type { RunStatus, Workflow } from '../workflows/api';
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
  scrollHeight,
  scrollAt,
  className,
}: {
  items: ActionRequest[];
  total: number;
  loading: boolean;
  error?: boolean;
  onRetry?: () => void;
  scrollHeight?: PanelHeight;
  scrollAt?: PanelHeightBreak;
  className?: string;
}) {
  const { t } = useTranslation('common');
  const actionName = useActionName();
  const requester = useRequester();

  if (loading) {
    return (
      <HomePanel title={t('overview.dashboard.pendingApprovalsTitle')} scrollHeight={scrollHeight} scrollAt={scrollAt} className={className}>
        <SkeletonRows rows={3} />
      </HomePanel>
    );
  }
  if (error && items.length === 0) {
    return (
      <HomePanel title={t('overview.dashboard.pendingApprovalsTitle')} scrollHeight={scrollHeight} scrollAt={scrollAt} className={className}>
        <BlockError message={t('loadFailed')} onRetry={onRetry} />
      </HomePanel>
    );
  }
  if (items.length === 0) return null;

  const now = Date.now();
  const shown = items.slice(0, 20);
  return (
    <HomePanel
      title={t('overview.dashboard.pendingApprovalsTitle')}
      count={total}
      scrollHeight={scrollHeight}
      scrollAt={scrollAt}
      className={className}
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
                className={cx(gridRow, 'motion-fast px-4 py-2.5 text-[13px] transition-colors hover:bg-panel-2/60 focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]')}
              >
                <TagCell>
                  <RiskBadge risk={riskOf(item)} />
                </TagCell>
                <span className="flex min-w-0 items-baseline gap-2">
                  <span className="min-w-0 truncate font-medium text-fg">{actionName(item.action)}</span>
                  {target && <span className="max-w-[150px] shrink-0 truncate font-mono text-xs text-muted">{target}</span>}
                </span>
                <span className="hidden max-w-[120px] truncate text-xs text-muted @[480px]:block">{requester(item)}</span>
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
    </HomePanel>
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
  scrollHeight,
  scrollAt,
  className,
}: {
  entries: TimelineEntry[];
  loading: boolean;
  error?: boolean;
  onRetry?: () => void;
  scrollHeight?: PanelHeight;
  scrollAt?: PanelHeightBreak;
  className?: string;
}) {
  const { t } = useTranslation('common');
  const timezone = useTimezone();

  if (loading && entries.length === 0) {
    return (
      <HomePanel title={t('overview.dashboard.timelineTitle')} scrollHeight={scrollHeight} scrollAt={scrollAt} className={className}>
        <SkeletonRows rows={3} />
      </HomePanel>
    );
  }
  if (error && entries.length === 0) {
    return (
      <HomePanel title={t('overview.dashboard.timelineTitle')} scrollHeight={scrollHeight} scrollAt={scrollAt} className={className}>
        <BlockError message={t('loadFailed')} onRetry={onRetry} />
      </HomePanel>
    );
  }
  if (entries.length === 0) return null;

  return (
    <HomePanel title={t('overview.dashboard.timelineTitle')} count={entries.length} scrollHeight={scrollHeight} scrollAt={scrollAt} className={className}>
      <ul className="grid grid-cols-[auto_auto_minmax(0,1fr)_auto] gap-x-2.5 py-1.5 @[520px]:grid-cols-[auto_auto_auto_minmax(0,1fr)_auto]">
        {entries.map(entry => {
          const cells = (
            <>
              <Ago at={entry.at} timezone={timezone} className="whitespace-nowrap text-right text-xs tabular-nums text-dim" />
              <span aria-hidden className="relative flex w-1.5 justify-center self-stretch">
                <span className="absolute -bottom-2 -top-2 w-px bg-line group-first:top-1/2 group-last:bottom-1/2" />
                <StatusDot tone={entry.tone} size="xs" className="relative self-center" />
              </span>
              <span className="hidden @[520px]:contents">
                <TagCell>
                  <span className="rounded bg-panel-2 px-1.5 text-[11px] font-medium leading-4 text-muted">{entry.kindLabel}</span>
                </TagCell>
              </span>
              <span className="min-w-0 truncate text-[13px] font-medium text-fg">
                {entry.title}
                {entry.subject && <span className="ml-1.5 font-mono text-xs font-normal text-muted">{entry.subject}</span>}
              </span>
              <span className="justify-self-end">{entry.trailing}</span>
            </>
          );

          return (
            <li key={entry.key} className={cx('group', gridRow)}>
              {entry.to ? (
                <Link
                  to={entry.to}
                  data-quiet-focus
                  className={cx(gridRow, 'motion-fast px-4 py-2 transition-colors hover:bg-panel-2/60 focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]')}
                >
                  {cells}
                </Link>
              ) : (
                <div className={cx(gridRow, 'px-4 py-2')}>{cells}</div>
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
    </HomePanel>
  );
}

/** fill: share the one-screen overview's height with the panels above and scroll inside. */
function SkillsShowcasePanel({ fill = false }: { fill?: boolean }) {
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

  if (skills.isPending && !skills.data) {
    return (
      <HomePanel title={t('common:overview.dashboard.skillsTitle')}>
        <SkeletonRows rows={3} />
      </HomePanel>
    );
  }
  if (skills.isError && !skills.data) {
    return (
      <HomePanel title={t('common:overview.dashboard.skillsTitle')}>
        <BlockError message={t('common:loadFailed')} onRetry={() => void skills.refetch()} />
      </HomePanel>
    );
  }
  if (items.length === 0) return null;

  const activeCategory = selectedCategory && categories.some(([cat]) => cat === selectedCategory) ? selectedCategory : '';
  const enabledCount = items.filter(skill => skill.enabled).length;
  const filtered = items
    .filter(skill => (!activeCategory || skill.category === activeCategory) && (activeCategory ? true : skill.enabled))
    .sort((a, b) => b.uses - a.uses || (a.display_title || a.title || a.name).localeCompare(b.display_title || b.title || b.name));
  const shown = (filtered.length > 0 ? filtered : items).slice(0, maxSkillsShown);

  return (
    <HomePanel
      title={t('common:overview.dashboard.skillsTitle')}
      count={items.length}
      scrollHeight={fill ? 'fill' : undefined}
      action={
        <span className="flex items-center gap-3">
          <span className="hidden text-xs tabular-nums text-dim sm:inline">
            {t('common:overview.dashboard.skillsEnabledSummary', { enabled: enabledCount, total: items.length })}
          </span>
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
                      <span className="tabular-nums text-[11px] opacity-75">{count}</span>
                    </span>
                  ),
                })),
              ]}
            />
          </div>
        )}

        <div className="grid grid-cols-1 gap-2.5 p-3.5 sm:grid-cols-2 xl:grid-cols-4">
          {shown.map((skill: Skill) => {
            const title = skill.display_title || skill.title || skill.name;
            const description = skill.display_description || skill.description;
            const toolsCount = skill.skill_tools?.length ?? skill.tools?.length ?? 0;
            return (
              <Link
                key={skill.name}
                to={`/skills/${encodeURIComponent(skill.name)}`}
                data-quiet-focus
                className="group motion-fast flex min-h-[116px] min-w-0 flex-col justify-between gap-2 rounded-lg border border-line bg-bg/45 p-3 transition-colors hover:border-line-strong hover:bg-panel-2/50 focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent"
              >
                <div className="flex flex-col gap-1">
                  <div className="flex items-start justify-between gap-2">
                    <Tooltip content={title}>
                      <span className="min-w-0 flex-1 truncate text-[13px] font-medium text-fg group-hover:text-accent-text">
                        {title}
                      </span>
                    </Tooltip>
                    {skill.category && (
                      <span className="shrink-0 rounded bg-panel-2 px-1.5 text-[11px] leading-4 text-muted">
                        {t(`skills:categories.${skill.category}`, { defaultValue: skill.category })}
                      </span>
                    )}
                  </div>
                  {description && <p className="line-clamp-2 min-h-8 text-xs leading-4 text-muted">{description}</p>}
                </div>

                <div className="flex items-center justify-between gap-2 text-[11px] tabular-nums text-dim">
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
    </HomePanel>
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
  return inspectionActive(run) ? 'info' : run.status === 'failed' || run.counts.fail > 0 ? 'bad' : run.counts.warn > 0 ? 'warn' : 'ok';
}

export function AutomationDashboard({
  countItems,
  changes,
  canConfigure,
}: {
  countItems: Record<string, NavCountEntry>;
  changes: Change[] | null | undefined;
  canConfigure: boolean;
}) {
  // Every namespace the panels below use loads here, in one wait: a panel that suspended on its own words froze the page on a cold load.
  const { t } = useTranslation(['common', 'home', 'inspections', 'skills', 'actions', 'workflows']);
  const actionName = useActionName();
  const auditActionName = useAuditActionName();

  const canCheckApprovals = canConfigure && countItems.approvals?.state === 'ok' && (countItems.approvals.counts?.total ?? 0) > 0;
  const hasWorkflows = countItems.workflows?.state === 'ok' && (countItems.workflows.counts?.total ?? 0) > 0;
  const hasInspections = countItems.inspections?.state === 'ok' && (countItems.inspections.counts?.total ?? 0) > 0;
  const showSkills = countItems.skills?.state === 'ok' && (countItems.skills.counts?.total ?? 0) > 0;

  const approvalsQuery = useQuery({
    queryKey: ['actions', 'approvals', 'todo', 1],
    queryFn: () => api<{ items: ActionRequest[]; total: number; todo_count: number }>('/approvals?scope=todo&page=1&page_size=20'),
    enabled: canCheckApprovals,
    placeholderData: keepPreviousData,
    refetchInterval: 15_000,
  });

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
          <CountBar counts={run.counts} />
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

  const approvalsLoading = canCheckApprovals && approvalsQuery.isPending && !approvalsQuery.data;
  const approvalsError = canCheckApprovals && approvalsQuery.isError && !approvalsQuery.data;
  const approvalItems = approvalsQuery.data?.items ?? [];
  const showApprovals = approvalsLoading || approvalsError || (canCheckApprovals && approvalItems.length > 0);

  const timelineLoading =
    (hasWorkflows && workflowsQuery.isPending && !workflowsQuery.data) ||
    (hasInspections && inspectionsQuery.isPending && !inspectionsQuery.data);
  const timelineError =
    timelineEntries.length === 0 &&
    ((hasWorkflows && workflowsQuery.isError && !workflowsQuery.data) ||
      (hasInspections && inspectionsQuery.isError && !inspectionsQuery.data));
  const showTimeline = timelineLoading || timelineError || timelineEntries.length > 0;

  if (!showApprovals && !showTimeline && !showSkills) return null;

  return (
    <div className="flex flex-col gap-4 xl:h-full xl:min-h-[320px]">
      {(showApprovals || showTimeline) && (
        <div className={cx('grid grid-cols-1 gap-4 xl:min-h-0 xl:flex-1 xl:grid-rows-[minmax(0,1fr)]', showApprovals && showTimeline && 'xl:grid-cols-2')}>
          {showApprovals && (
            <PendingApprovalsPanel
              items={approvalItems}
              total={approvalsQuery.data?.todo_count ?? approvalsQuery.data?.total ?? approvalItems.length}
              loading={approvalsLoading}
              error={approvalsError}
              onRetry={() => void approvalsQuery.refetch()}
              scrollHeight="fill"
              scrollAt={showApprovals && showTimeline ? 'xl' : 'max'}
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
              scrollHeight="fill"
              scrollAt={showApprovals && showTimeline ? 'xl' : 'max'}
            />
          )}
        </div>
      )}
      {showSkills && (
        <div className={cx('flex min-w-0 flex-col', (showApprovals || showTimeline) && 'xl:min-h-0 xl:flex-1')}>
          <SkillsShowcasePanel fill={showApprovals || showTimeline} />
        </div>
      )}
    </div>
  );
}
