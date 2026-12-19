import { useQueryClient } from '@tanstack/react-query';
import { LoaderCircle, Pencil, Play, Trash2 } from 'lucide-react';
import { useMemo, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { formatDateTime, formatNumber, formatRecent } from '../../lib/format';
import { useCanOperate, useTimezone } from '../../lib/session';
import {
  Ago, Badge, Button, ConfirmDialog, EmptyState, IconButton, Panel, PinnedPage, SkeletonRows, Spinner, Swap, Switch, Table, TabsContent, TBody, Td, Th, THead,
  StatusDot, TableScroll, toast, Tooltip, Tr, TrendComboChart, type TrendSeries,
} from '../../ui';
import { cx } from '../../ui/cx';
import {
  isRunActive, useDeleteTask, useRuns, useRunTask, useSaveTask, useTasks,
  type Run, type Task,
} from './api';
import { formatRunDuration, useRuleText, useTaskIntervalLabel } from './parts';
import { RunStatusBadge } from './RunDrawer';
import { TaskDialog } from './TaskDialog';

const stop = (event: { stopPropagation: () => void }) => event.stopPropagation();

function LastRunCell({ run }: { run: Run | null }) {
  const { t } = useTranslation('security');
  const timezone = useTimezone();
  if (!run) return null;
  const active = isRunActive(run);
  const token = active ? `active:${run.device_done}` : run.status;

  return (
    <div className="flex flex-wrap items-center gap-x-2.5 gap-y-0.5">
      <Ago at={run.started_at ?? run.created_at} timezone={timezone} />
      <Swap token={token} className="inline-flex items-center gap-2 text-xs">
        {active ? (
          <span className="inline-flex items-center gap-1.5 text-accent-fg">
            <Spinner size={12} />
            <span className="tabular-nums">
              {t('runs.progress', { done: formatNumber(run.device_done), total: formatNumber(run.device_total) })}
            </span>
          </span>
        ) : run.status === 'failed' ? (
          <Badge tone="bad">{t('runs.status.failed')}</Badge>
        ) : (
          <span className="inline-flex items-center gap-2 tabular-nums">
            <span className={run.new_count > 0 ? 'font-semibold text-warn' : 'text-dim'}>
              {t('tasks.newStat', { count: run.new_count })}
            </span>
            <span aria-hidden className="text-dim">·</span>
            <span className={run.open_count > 0 ? 'text-muted' : 'text-dim'}>
              {t('tasks.openStat', { count: run.open_count })}
            </span>
          </span>
        )}
      </Swap>
    </div>
  );
}

function TaskRow({
  task,
  canOperate,
  running,
  overviewDisabled,
  onRun,
  onEdit,
  onDelete,
  onToggleEnabled,
}: {
  task: Task;
  canOperate: boolean;
  running: boolean;
  overviewDisabled: boolean;
  onRun: () => void;
  onEdit: () => void;
  onDelete: () => void;
  onToggleEnabled: (enabled: boolean) => void;
}) {
  const { t } = useTranslation('security');
  const timezone = useTimezone();
  const intervalLabel = useTaskIntervalLabel();

  const hostScope = task.device_ids.length === 0
    ? t('tasks.scopeAllDevices')
    : t('tasks.scopeDevices', { count: task.device_ids.length });
  const ruleScope = task.rule_ids.length === 0
    ? t('tasks.scopeAllRules')
    : t('tasks.scopeRules', { count: task.rule_ids.length });

  const switchEl = (
    <Switch
      checked={task.enabled}
      disabled={!canOperate}
      aria-label={t('tasks.enable', { name: task.name })}
      onCheckedChange={onToggleEnabled}
    />
  );

  const runLabel = !canOperate
    ? t('readOnly')
    : overviewDisabled
      ? t('disabled')
      : running
        ? t('runs.status.running')
        : t('tasks.runNow', { name: task.name });

  return (
    <Tr>
      <Td className="max-w-[300px]">
        <span className="block truncate font-medium text-fg">{task.name}</span>
        <span className="block truncate text-xs text-dim">{hostScope} · {ruleScope}</span>
      </Td>
      <Td className="whitespace-nowrap text-muted">{intervalLabel(task.interval_minutes)}</Td>
      <Td className="whitespace-nowrap">
        <LastRunCell run={task.last_run} />
      </Td>
      <Td className="whitespace-nowrap">
        {task.enabled && task.interval_minutes > 0 && task.next_run_at ? (
          <Tooltip content={formatDateTime(task.next_run_at, timezone)}>
            <span tabIndex={0} className="rounded-sm tabular-nums text-muted">
              {formatRecent(task.next_run_at, timezone)}
            </span>
          </Tooltip>
        ) : null}
      </Td>
      <Td className="w-[1%]">
        {canOperate ? (
          switchEl
        ) : (
          <Tooltip content={t('readOnly')}>
            <span tabIndex={0} className="inline-flex rounded-full [&>button]:pointer-events-none">{switchEl}</span>
          </Tooltip>
        )}
      </Td>
      <Td className="w-[1%] whitespace-nowrap">
        <span className="flex items-center justify-end gap-0.5">
          <IconButton
            label={runLabel}
            disabled={!canOperate || running || overviewDisabled}
            onClick={onRun}
          >
            {running ? <LoaderCircle size={15} aria-hidden className="animate-spin text-accent-fg" /> : <Play size={15} aria-hidden />}
          </IconButton>
          <IconButton
            label={canOperate ? t('tasks.edit', { name: task.name }) : t('readOnly')}
            disabled={!canOperate}
            onClick={onEdit}
          >
            <Pencil size={15} aria-hidden />
          </IconButton>
          <IconButton
            tone="danger"
            label={canOperate ? t('tasks.delete', { name: task.name }) : t('readOnly')}
            disabled={!canOperate}
            onClick={onDelete}
          >
            <Trash2 size={15} aria-hidden />
          </IconButton>
        </span>
      </Td>
    </Tr>
  );
}

function RunRow({ run, selected, onOpen }: { run: Run; selected: boolean; onOpen: () => void }) {
  const { t } = useTranslation('security');
  const timezone = useTimezone();
  const ruleText = useRuleText();
  const active = isRunActive(run);
  const skipped = run.skipped ?? [];
  const triggerText = run.trigger === 'schedule'
    ? t('runs.triggerSchedule')
    : run.triggered_by || t('runs.triggerManual');

  return (
    <Tr selected={selected} aria-selected={selected} onClick={onOpen} className="motion-fast transition-colors">
      <Td className="w-[1%] whitespace-nowrap">
        <span className="inline-flex items-center gap-2">
          <StatusDot
            size="xs"
            tone={active ? 'info' : run.status === 'failed' ? 'bad' : run.failed_devices > 0 ? 'warn' : run.device_total === 0 ? 'neutral' : 'ok'}
            pulse={active}
          />
          <Ago at={run.started_at ?? run.created_at} timezone={timezone} />
        </span>
      </Td>
      <Td className="max-w-[240px]">
        <span className={cx('block truncate', run.task_name ? 'font-medium text-fg' : 'text-muted')}>
          {run.task_name || t('runs.manualScan')}
        </span>
      </Td>
      <Td className="whitespace-nowrap text-xs text-muted">{triggerText}</Td>
      <Td className="whitespace-nowrap tabular-nums text-muted">
        {active ? (
          <span className="inline-flex items-center gap-1.5 text-accent-fg">
            <Spinner size={12} />
            {run.duration_ms > 0 ? formatRunDuration(run.duration_ms) : t('runs.status.running')}
          </span>
        ) : (
          formatRunDuration(run.duration_ms)
        )}
      </Td>
      <Td className="whitespace-nowrap tabular-nums">
        <span>
          {active
            ? t('runs.progress', { done: formatNumber(run.device_done), total: formatNumber(run.device_total) })
            : formatNumber(run.device_total)}
        </span>
        {run.failed_devices > 0 && (
          <span className="ml-1.5 text-xs text-bad-text">
            ({t('runs.failedDevicesCount', { count: run.failed_devices })})
          </span>
        )}
      </Td>
      <Td className="whitespace-nowrap tabular-nums">
        {run.new_count > 0 ? (
          <span className="font-semibold text-warn">+{formatNumber(run.new_count)}</span>
        ) : (
          <span className="text-dim">0</span>
        )}
      </Td>
      <Td className="whitespace-nowrap tabular-nums">
        {run.open_count > 0 ? (
          <span className="font-medium text-fg">{formatNumber(run.open_count)}</span>
        ) : (
          <span className="text-dim">0</span>
        )}
      </Td>
      <Td className="whitespace-nowrap tabular-nums">
        {skipped.length > 0 ? (
          <Tooltip
            content={
              <div className="flex flex-col gap-0.5">
                {skipped.map(item => (
                  <span key={item.rule_id} className="flex items-center justify-between gap-3">
                    <span className="truncate">{ruleText(item.rule_id).title}</span>
                    <span className="shrink-0 tabular-nums text-muted">
                      {t('runs.skippedDevices', { count: item.devices })}
                    </span>
                  </span>
                ))}
              </div>
            }
          >
            <span
              tabIndex={0}
              onClick={stop}
              className="cursor-help rounded-sm text-muted underline decoration-line-strong decoration-dotted underline-offset-2"
            >
              {formatNumber(skipped.length)}
            </span>
          </Tooltip>
        ) : (
          <span className="text-dim">0</span>
        )}
      </Td>
      <Td className="w-[1%] whitespace-nowrap text-right">
        <Swap token={`${run.status}:${run.failed_devices}`}>
          <RunStatusBadge status={run.status} failedDevices={run.failed_devices} />
        </Swap>
      </Td>
    </Tr>
  );
}

export function TasksTab({
  head,
  overviewDisabled,
  openRunId,
  onOpenRun,
}: {
  head: ReactNode;
  overviewDisabled: boolean;
  openRunId: number | null;
  onOpenRun: (id: number | null) => void;
}) {
  const { t } = useTranslation('security');
  const client = useQueryClient();
  const canOperate = useCanOperate();
  const tasks = useTasks();
  const runs = useRuns(20);
  const saveTask = useSaveTask();
  const deleteTask = useDeleteTask();
  const runTask = useRunTask();

  const [editing, setEditing] = useState<{ task?: Task; key: number; open: boolean } | null>(null);
  const [deleting, setDeleting] = useState<Task | null>(null);

  const taskItems = tasks.data?.items ?? [];
  const runItems = runs.data?.items ?? [];
  const chartRuns = useMemo(() => [...runItems].reverse(), [runItems]);
  const chartDates = useMemo(() => chartRuns.map(r => `#${r.id}`), [chartRuns]);
  const chartSeries = useMemo<TrendSeries[]>(() => [
    { name: t('runs.columns.new'), type: 'bar', yAxisIndex: 0, tone: 'warn', data: chartRuns.map(r => r.new_count), barMaxWidth: 16 },
    { name: t('runs.columns.open'), type: 'bar', yAxisIndex: 0, tone: 'info', data: chartRuns.map(r => r.open_count), barMaxWidth: 16 },
    { name: t('charts.durationSec'), type: 'line', yAxisIndex: 1, tone: 'accent', data: chartRuns.map(r => Number((r.duration_ms / 1000).toFixed(1))), lineWidth: 2, showSymbol: chartRuns.length <= 14 },
  ], [chartRuns, t]);

  const isTaskRunning = (task: Task) =>
    isRunActive(task.last_run) || (runTask.isPending && runTask.variables === task.id);

  const triggerRun = (task: Task) => {
    runTask.mutate(task.id, {
      onSuccess: () => toast({ title: t('tasks.runStarted', { name: task.name }), tone: 'ok' }),
      onError: err => {
        const conflict = err instanceof ApiError && err.status === 409;
        toast({ title: err.message, tone: conflict ? 'warn' : 'bad' });
        if (conflict) void client.invalidateQueries({ queryKey: ['host-security'] });
      },
    });
  };

  const toggleEnabled = (task: Task, enabled: boolean) => {
    saveTask.mutate(
      {
        id: task.id,
        input: {
          name: task.name,
          enabled,
          interval_minutes: task.interval_minutes,
          device_ids: task.device_ids,
          rule_ids: task.rule_ids,
        },
      },
      {
        onError: err => toast({ title: t('tasks.toggleFailed'), description: err.message, tone: 'bad' }),
      },
    );
  };

  const isEmptyTasks = Boolean(tasks.data) && taskItems.length === 0;
  const openCreate = () => setEditing({ key: Date.now(), open: true });
  const createButton = (
    <Button size="sm" variant="primary" disabled={!canOperate} onClick={openCreate}>
      {t('tasks.create')}
    </Button>
  );

  return (
    <PinnedPage header={head} scrollKey="tasks">
      <TabsContent value="tasks" className="flex flex-col gap-4 pt-0">
      <Panel
        title={t('tasks.title')}
        actions={
          isEmptyTasks ? undefined : canOperate ? (
            createButton
          ) : (
            <Tooltip content={t('readOnly')}>
              <span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">
                {createButton}
              </span>
            </Tooltip>
          )
        }
        className="overflow-hidden"
      >
        {tasks.isPending && (
          <div role="status" aria-label={t('common:loading')}><SkeletonRows rows={3} /></div>
        )}
        {tasks.isError && !tasks.data && (
          <EmptyState
            tone="bad"
            title={t('tasks.failed')}
            action={<Button size="sm" onClick={() => void tasks.refetch()}>{t('common:retry')}</Button>}
          >
            {tasks.error.message}
          </EmptyState>
        )}
        {isEmptyTasks && (
          <div className="page-enter">
            <EmptyState
              compact
              title={t('tasks.empty')}
              action={canOperate ? <Button size="sm" variant="primary" onClick={openCreate}>{t('tasks.create')}</Button> : undefined}
            />
          </div>
        )}
        {taskItems.length > 0 && (
          <TableScroll className="relative" aria-label={t('tasks.title')}>
            <Table className="min-w-[820px]">
              <THead>
                <Tr>
                  <Th>{t('tasks.columns.name')}</Th>
                  <Th>{t('tasks.columns.interval')}</Th>
                  <Th>{t('tasks.columns.lastRun')}</Th>
                  <Th>{t('tasks.columns.nextRun')}</Th>
                  <Th>{t('tasks.columns.enabled')}</Th>
                  <Th className="text-right"><span className="sr-only">{t('tasks.columns.actions')}</span></Th>
                </Tr>
              </THead>
              <TBody>
                {taskItems.map(task => (
                  <TaskRow
                    key={task.id}
                    task={task}
                    canOperate={canOperate}
                    running={isTaskRunning(task)}
                    overviewDisabled={overviewDisabled}
                    onRun={() => triggerRun(task)}
                    onEdit={() => setEditing({ task, key: Date.now(), open: true })}
                    onDelete={() => setDeleting(task)}
                    onToggleEnabled={enabled => toggleEnabled(task, enabled)}
                  />
                ))}
              </TBody>
            </Table>
          </TableScroll>
        )}
      </Panel>

      <Panel title={t('runs.title')} className="overflow-hidden">
        {runs.isPending && (
          <div role="status" aria-label={t('common:loading')}><SkeletonRows rows={4} /></div>
        )}
        {runs.isError && !runs.data && (
          <EmptyState
            tone="bad"
            title={t('runs.failed')}
            action={<Button size="sm" onClick={() => void runs.refetch()}>{t('common:retry')}</Button>}
          >
            {runs.error.message}
          </EmptyState>
        )}
        {runs.data && runItems.length === 0 && (
          <div className="page-enter">
            <EmptyState compact title={t('runs.empty')} />
          </div>
        )}
        {runItems.length > 0 && (
          <div className="flex flex-col gap-3">
            {runItems.length >= 2 && (
              <div className="border-b border-panel-2 px-4 py-3">
                <TrendComboChart
                  sourceKey="security-recent-runs"
                  title={t('charts.recentRuns')}
                  ariaLabel={t('charts.recentRuns')}
                  dates={chartDates}
                  series={chartSeries}
                  yAxis={[{ minInterval: 1 }, { name: t('charts.durationSec'), minInterval: 1 }]}
                  height={190}
                  onPointClick={(_date, index) => {
                    const target = chartRuns[index];
                    if (target) onOpenRun(target.id);
                  }}
                />
              </div>
            )}
            <TableScroll aria-label={t('runs.title')} className={cx('relative motion-fast transition-opacity', runs.isPlaceholderData && 'opacity-60')}>
            <Table className="min-w-[780px]">
              <THead>
                <Tr>
                  <Th>{t('runs.columns.time')}</Th>
                  <Th>{t('runs.columns.task')}</Th>
                  <Th>{t('runs.columns.trigger')}</Th>
                  <Th>{t('runs.columns.duration')}</Th>
                  <Th>{t('runs.columns.devices')}</Th>
                  <Th>{t('runs.columns.new')}</Th>
                  <Th>{t('runs.columns.open')}</Th>
                  <Th>{t('runs.columns.skipped')}</Th>
                  <Th className="text-right">{t('runs.columns.status')}</Th>
                </Tr>
              </THead>
              <TBody>
                {runItems.map(run => (
                  <RunRow
                    key={run.id}
                    run={run}
                    selected={run.id === openRunId}
                    onOpen={() => onOpenRun(run.id)}
                  />
                ))}
              </TBody>
            </Table>
          </TableScroll>
          </div>
        )}
      </Panel>

      {editing && (
        <TaskDialog
          key={editing.key}
          open={editing.open}
          task={editing.task}
          onClose={() => setEditing({ ...editing, open: false })}
        />
      )}

      <ConfirmDialog
        open={deleting !== null}
        onOpenChange={open => { if (!open && !deleteTask.isPending) setDeleting(null); }}
        title={deleting ? t('tasks.deleteTitle', { name: deleting.name }) : ''}
        confirm={t('tasks.deleteConfirm')}
        pending={deleteTask.isPending}
        onConfirm={() => {
          if (!deleting) return;
          const target = deleting;
          deleteTask.mutate(target.id, {
            onSuccess: () => {
              toast({ title: t('tasks.deleted', { name: target.name }), tone: 'ok' });
              setDeleting(null);
            },
            onError: err => toast({ title: err.message, tone: err instanceof ApiError && err.status === 409 ? 'warn' : 'bad' }),
          });
        }}
      >
        {t('tasks.deleteText')}
      </ConfirmDialog>
      </TabsContent>
    </PinnedPage>
  );
}
