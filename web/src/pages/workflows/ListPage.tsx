import { Trash2 } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router';
import { useMe } from '../../lib/session';
import { Ago, Badge, Button, ConfirmDialog, EmptyState, IconButton, Page, PageHeader, Panel, Swap, Switch, Table, TBody, Td, Th, THead, toast, Tooltip, Tr, useLeaving } from '../../ui';
import { useCanOperate } from '../actions/parts';
import { useTimezone } from '../incidents/time';
import { SkeletonRows } from '../mcp/parts';
import { useDeleteWorkflow, useSetEnabled, useWorkflows, type Workflow } from './api';
import { RunStatusBadge, triggerIcons, useTriggerSummary } from './parts';

function Row({ workflow, isAdmin, onOpen, onDelete, rowProps }: { workflow: Workflow; isAdmin: boolean; onOpen: () => void; onDelete: () => void; rowProps: { className?: string; onAnimationEnd?: () => void } }) {
  const { t } = useTranslation('workflows');
  const timezone = useTimezone();
  const summary = useTriggerSummary();
  const toggle = useSetEnabled();
  const Icon = triggerIcons[workflow.trigger.type];
  const last = workflow.last_run;
  const stop = (event: { stopPropagation: () => void }) => event.stopPropagation();
  const manual = workflow.trigger.type === 'manual';
  const enable = (
    <Switch
      checked={workflow.enabled} disabled={!isAdmin} aria-label={t('list.enable', { name: workflow.name })} onClick={stop}
      onCheckedChange={enabled => toggle.mutate({ id: workflow.id, enabled }, {
        onSuccess: () => toast({ title: t(enabled ? 'list.enabledToast' : 'list.disabledToast', { name: workflow.name }), tone: 'ok' }),
        onError: error => toast({ title: t('list.toggleFailed'), description: error.message, tone: 'bad' }),
      })}
    />
  );
  return (
    <Tr
      {...rowProps} onClick={onOpen} tabIndex={0}
      onKeyDown={event => { if (event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) { event.preventDefault(); onOpen(); } }}
      data-quiet-focus className={`motion-fast transition-colors focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)] ${rowProps.className ?? ""}`}
    >
      <Td className="max-w-[360px]">
        <span className="flex items-center gap-2">
          <span className="truncate font-medium text-fg">{workflow.name}</span>
          {workflow.builtin && <Badge tone="accent">{t('list.builtin')}</Badge>}
        </span>
        <span className="block truncate text-xs text-dim">{workflow.description || t('list.steps', { count: workflow.step_count })}</span>
      </Td>
      <Td className="max-w-[280px]">
        <span className="flex min-w-0 items-center gap-1.5 text-muted">
          <Icon size={14} aria-hidden className="shrink-0 text-dim" />
          <span className="truncate">{summary(workflow.trigger)}</span>
        </span>
      </Td>
      <Td className="w-[1%]">
        {manual ? <span className="text-dim">—</span> : isAdmin ? enable : (
          <Tooltip content={t('list.adminOnly')}><span tabIndex={0} className="inline-flex rounded-full">{enable}</span></Tooltip>
        )}
      </Td>
      <Td className="w-[1%] whitespace-nowrap"><Badge>v{workflow.version}</Badge></Td>
      <Td className="w-[1%] whitespace-nowrap">
        {last ? (
          <span className="inline-flex items-center gap-2">
            <Swap token={last.status}><RunStatusBadge status={last.status} /></Swap>
            <Ago at={last.created_at} timezone={timezone} />
          </span>
        ) : <span className="text-dim">—</span>}
      </Td>
      <Td className="w-[1%] whitespace-nowrap">
        <span className="flex justify-end" onClick={stop} onKeyDown={stop}>
          {isAdmin && (
            workflow.builtin
              ? <IconButton label={t('list.builtinDelete')} disabled><Trash2 size={15} aria-hidden /></IconButton>
              : <IconButton label={t('list.delete', { name: workflow.name })} tone="danger" onClick={onDelete}><Trash2 size={15} aria-hidden /></IconButton>
          )}
        </span>
      </Td>
    </Tr>
  );
}

/** Workflows: fixed procedures started by hand, by an incident or on a schedule. A row opens its editor. */
export function ListPage() {
  const { t } = useTranslation('workflows');
  const navigate = useNavigate();
  const canOperate = useCanOperate();
  const isAdmin = useMe().data?.role === 'admin';
  const list = useWorkflows();
  const remove = useDeleteWorkflow();
  const leaving = useLeaving();
  const [deleting, setDeleting] = useState<Workflow | null>(null);
  const items = (list.data?.items ?? []).filter(item => !leaving.isHidden(item.id));

  const create = () => navigate('/workflows/new');
  const createButton = <Button variant="primary" disabled={!canOperate} onClick={create}>{t('create')}</Button>;
  const confirmDelete = () => {
    const target = deleting;
    if (!target) return;
    setDeleting(null);
    leaving.leave(target.id, () => remove.mutate(target.id, {
      onSuccess: () => toast({ title: t('list.deleted', { name: target.name }), tone: 'ok' }),
      onError: error => { leaving.restore(target.id); toast({ title: t('list.deleteFailed'), description: error.message, tone: 'bad' }); },
    }));
  };

  return (
    <Page>
      <PageHeader
        title={t('title')}
        actions={canOperate ? createButton : <Tooltip content={t('readOnly')}><span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">{createButton}</span></Tooltip>}
      />
      <Panel className="overflow-hidden">
        {list.isPending && <SkeletonRows rows={4} />}
        {list.isError && !list.data && (
          <EmptyState tone="bad" title={t('list.failed')} action={<Button size="sm" onClick={() => void list.refetch()}>{t('retry')}</Button>}>{list.error.message}</EmptyState>
        )}
        {list.data && items.length === 0 && (
          <div className="page-enter"><EmptyState title={t('list.empty')} action={canOperate ? <Button size="sm" onClick={create}>{t('create')}</Button> : undefined} /></div>
        )}
        {items.length > 0 && (
          <div className="overflow-x-auto">
            <Table className="min-w-[860px]">
              <THead>
                <Tr>
                  <Th>{t('list.name')}</Th><Th>{t('list.trigger')}</Th><Th>{t('list.enabled')}</Th><Th>{t('list.version')}</Th><Th>{t('list.lastRun')}</Th>
                  <Th><span className="sr-only">{t('list.actions')}</span></Th>
                </Tr>
              </THead>
              <TBody>
                {items.map(workflow => (
                  <Row
                    key={workflow.id} workflow={workflow} isAdmin={isAdmin} rowProps={leaving.rowProps(workflow.id)}
                    onOpen={() => navigate(`/workflows/${workflow.id}`)} onDelete={() => setDeleting(workflow)}
                  />
                ))}
              </TBody>
            </Table>
          </div>
        )}
      </Panel>
      <ConfirmDialog
        open={!!deleting} onOpenChange={open => { if (!open) setDeleting(null); }}
        title={t('list.deleteTitle', { name: deleting?.name ?? '' })} confirm={t('list.deleteConfirm')} onConfirm={confirmDelete}
      >
        {t('list.deleteText')}
      </ConfirmDialog>
    </Page>
  );
}
