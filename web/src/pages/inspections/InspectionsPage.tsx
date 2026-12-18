import { ClipboardCheck, Pencil } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useSearchParams } from 'react-router';
import { formatDateTime, formatRecent } from '../../lib/format';
import { useCanOperate, useTimezone } from '../../lib/session';
import { Ago, Badge, Button, EmptyState, IconButton, PageHeader, PinnedPage, SkeletonRows, Spinner, Switch, Swap, Table, TBody, Td, Th, THead, toast, Tooltip, Tr, useKept } from '../../ui';
import { active, useRunTask, useTasks, useToggleTask, type Task } from './api';
import { RunButton, RunCounts, useIntervalLabel } from './parts';
import { ReportDrawer } from './ReportDrawer';
import { TaskDialog } from './TaskDialog';
import './inspections.css';

function LastResult({ task }: { task: Task }) {
  const { t } = useTranslation('inspections');
  const run = task.last_run;
  if (!run) return <span className="text-xs text-muted">{t('report.never')}</span>;
  const token = active(run) ? 'active' : run.status;
  return (
    <Swap token={token} className="flex min-w-0">
      {active(run) ? (
        <Badge tone="accent"><span className="inline-flex items-center gap-1"><Spinner size={11} />{t('runStatus.running')}</span></Badge>
      ) : run.status === 'failed' ? <Badge tone="bad">{t('runStatus.failed')}</Badge> : <RunCounts counts={run.counts} />}
    </Swap>
  );
}

function Row({ task, selected, canOperate, running, onOpen, onRun, onEdit }: {
  task: Task; selected: boolean; canOperate: boolean; running: boolean; onOpen: () => void; onRun: () => void; onEdit: () => void;
}) {
  const { t } = useTranslation('inspections');
  const timezone = useTimezone();
  const interval = useIntervalLabel();
  const toggle = useToggleTask();
  const last = task.last_run;
  const stop = (event: { stopPropagation: () => void }) => event.stopPropagation();
  const enable = (
    <Switch
      checked={task.enabled} disabled={!canOperate || toggle.isPending} aria-label={t('list.enable', { name: task.name })}
      onClick={stop}
      onCheckedChange={enabled => toggle.mutate({ task, enabled }, { onError: error => toast({ title: t('list.toggleFailed'), description: error.message, tone: 'bad' }) })}
    />
  );
  return (
    <Tr selected={selected} onClick={onOpen}>
      <Td className="inspection-name max-w-[320px]">
        <span className="block truncate font-medium text-fg" title={task.name}>{task.name}</span>
        <span className="block text-xs text-muted">
          <span className="inspection-mobile-label">{interval(task.interval_minutes)} · </span>
          {t('scope.checks', { count: task.checks.length })} · {task.device_ids.length === 0 ? t('scope.allDevices') : t('scope.devices', { count: task.device_ids.length })}
        </span>
      </Td>
      <Td className="inspection-outcome"><LastResult task={task} /></Td>
      <Td className="inspection-last text-muted">
        <span className="inspection-mobile-label">{t('list.lastRun')} </span>
        {last ? <Ago at={last.started_at ?? last.created_at} timezone={timezone} /> : <span className="text-dim">—</span>}
      </Td>
      <Td className="inspection-cycle whitespace-nowrap text-muted">{interval(task.interval_minutes)}</Td>
      <Td className="inspection-next">
        <span className="inspection-mobile-label">{t('list.nextRun')} </span>
        {task.enabled && task.next_run_at ? (
          <Tooltip content={formatDateTime(task.next_run_at, timezone)}><span tabIndex={0} data-row-tooltip="" className="rounded-sm tabular-nums text-muted">{formatRecent(task.next_run_at, timezone)}</span></Tooltip>
        ) : <span className="text-dim">—</span>}
      </Td>
      <Td className="inspection-toggle w-[1%]">{canOperate ? enable : <Tooltip content={t('readOnly')}><span tabIndex={0} className="inline-flex rounded-full">{enable}</span></Tooltip>}</Td>
      <Td className="inspection-actions w-[1%] whitespace-nowrap">
        <span className="flex items-center justify-end gap-0.5" onClick={stop} onKeyDown={stop}>
          <RunButton name={task.name} running={running} canOperate={canOperate} onRun={onRun} />
          {canOperate && <IconButton label={t('list.edit', { name: task.name })} onClick={onEdit}><Pencil size={15} aria-hidden /></IconButton>}
        </span>
      </Td>
    </Tr>
  );
}

/** Inspections: read-only checks run on a schedule across devices, each run a report. The open task lives in the URL. */
export function InspectionsPage() {
  const { t } = useTranslation('inspections');
  const canOperate = useCanOperate();
  const tasks = useTasks();
  const runTask = useRunTask();
  const [params, setParams] = useSearchParams();
  const openID = Number(params.get('task')) || null;
  const [editing, setEditing] = useState<{ task?: Task; key: number; open: boolean } | null>(null);

  const items = tasks.data?.items ?? [];
  const open = items.find(task => task.id === openID) ?? null;
  const kept = useKept(open);
  const setOpen = (id: number | null) => {
    const next = new URLSearchParams(params);
    if (id === null) next.delete('task');
    else next.set('task', String(id));
    setParams(next, { replace: true });
  };

  useEffect(() => {
    if (!tasks.data || openID === null || tasks.data.items.some(task => task.id === openID)) return;
    if (editing?.task?.id !== openID) toast({ title: t('errors.not_found'), tone: 'bad' });
    const next = new URLSearchParams(params);
    next.delete('task');
    setParams(next, { replace: true });
  }, [tasks.data, openID, editing?.task?.id, params, setParams, t]);

  const isRunning = (task: Task) => active(task.last_run) || (runTask.isPending && runTask.variables === task.id);
  const run = (task: Task) => runTask.mutate(task.id, {
    onSuccess: () => toast({ title: t('started', { name: task.name }), tone: 'ok' }),
    onError: error => toast({ title: error.message, tone: 'bad' }),
  });
  const create = () => setEditing({ key: Date.now(), open: true });
  const createButton = <Button variant="primary" disabled={!canOperate} onClick={create}>{t('create')}</Button>;
  const emptyList = Boolean(tasks.data) && items.length === 0;

  return (
    <PinnedPage scroll="card" header={
      <PageHeader
        title={t('title')}
        actions={!emptyList ? (canOperate ? createButton : <Tooltip content={t('readOnly')}><span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">{createButton}</span></Tooltip>) : undefined}
      />
    }>
      <div className="inspection-list">
        {tasks.isPending && <SkeletonRows rows={4} label={t('loading')} />}
        {tasks.isError && !tasks.data && (
          <EmptyState tone="bad" title={t('list.failed')} action={<Button size="sm" onClick={() => void tasks.refetch()}>{t('retry')}</Button>}>{tasks.error.message}</EmptyState>
        )}
        {tasks.data && items.length === 0 && (
          <div className="page-enter">
            <EmptyState
              icon={<ClipboardCheck size={18} strokeWidth={1.8} />}
              title={t('list.empty')}
              action={canOperate ? createButton : <Tooltip content={t('readOnly')}><span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">{createButton}</span></Tooltip>}
            >
              {t('list.emptyHint')}
            </EmptyState>
          </div>
        )}
        {items.length > 0 && (
            <Table className="inspection-tasks">
              <THead>
                <Tr>
                  <Th>{t('list.task')}</Th><Th>{t('list.result')}</Th><Th>{t('list.lastRun')}</Th><Th>{t('list.interval')}</Th><Th>{t('list.nextRun')}</Th>
                  <Th>{t('list.enabled')}</Th><Th className="text-right">{t('list.actions')}</Th>
                </Tr>
              </THead>
              <TBody>
                {items.map(task => (
                  <Row
                    key={task.id} task={task} selected={task.id === openID} canOperate={canOperate} running={isRunning(task)}
                    onOpen={() => setOpen(task.id)} onRun={() => run(task)} onEdit={() => setEditing({ task, key: Date.now(), open: true })}
                  />
                ))}
              </TBody>
            </Table>
        )}
      </div>

      <ReportDrawer
        open={!!open} task={open ?? kept} canOperate={canOperate} onClose={() => setOpen(null)}
        onRun={run} runPending={!!(open ?? kept) && runTask.isPending && runTask.variables === (open ?? kept)?.id}
      />
      {editing && (
        <TaskDialog
          key={editing.key} open={editing.open} task={editing.task}
          onClose={() => setEditing({ ...editing, open: false })}
          onDeleted={() => { if (editing.task?.id === openID) setOpen(null); }}
        />
      )}
    </PinnedPage>
  );
}
