import { Check, Pencil, PlugZap, ShieldCheck, Trash2, TriangleAlert, X } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatRecent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Badge, Button, ConfirmDialog, EmptyState, IconButton, Panel, SkeletonRows, Spinner, StaleStrip, StatusDot, Table, TableScroll, TBody, Td, Th, THead, toast, Tooltip, Tr, useKept } from '../../ui';
import { useClusters, useDeleteCluster, useTestCluster, type Cluster, type TestResult } from './api';
import { ClusterDialog } from './ClusterDialog';
import { InsecureMarks, isPlainHTTP, useReasonText } from './parts';
import { RbacDialog } from './RbacDialog';

/** Settings → Kubernetes clusters: which clusters Picus reads, how it reaches each, and whether it can. */
export function ClustersSection() {
  const { t } = useTranslation('kube');
  const clusters = useClusters();
  const [editing, setEditing] = useState<Cluster | 'new' | null>(null);
  const [rbac, setRbac] = useState(false);
  const [removing, setRemoving] = useState<Cluster | null>(null);
  const remove = useDeleteCluster();
  // The name stays in the dialog while it closes.
  const removingName = useKept(removing?.name);
  const items = clusters.data?.items ?? [];

  return (
    <div className="flex max-w-[1120px] flex-col gap-4">
      {clusters.data && clusters.isError && <StaleStrip onRetry={() => void clusters.refetch()} />}
      <Panel
        title={t('settings.title')}
        className="overflow-hidden"
        actions={(
          <div className="flex flex-wrap items-center gap-2">
            <Button size="sm" onClick={() => setRbac(true)}><ShieldCheck size={14} aria-hidden />{t('rbac.open')}</Button>
            {items.length > 0 && <Button size="sm" variant="primary" onClick={() => setEditing('new')}>{t('settings.add')}</Button>}
          </div>
        )}
      >
        {clusters.isPending && <SkeletonRows rows={3} label={t('loading')} />}
        {clusters.isError && !clusters.data && (
          <EmptyState
            tone="bad"
            icon={<TriangleAlert size={18} strokeWidth={1.8} />}
            title={clusters.error.message}
            action={<Button size="sm" onClick={() => void clusters.refetch()}>{t('retry')}</Button>}
          />
        )}
        {clusters.data && items.length === 0 && (
          <EmptyState title={t('settings.empty')} action={<Button variant="primary" onClick={() => setEditing('new')}>{t('settings.add')}</Button>} />
        )}
        {items.length > 0 && (
          <TableScroll aria-label={t('settings.title')}>
            <Table className="page-enter min-w-[860px]">
              <THead>
                <Tr>
                  <Th>{t('columns.name')}</Th>
                  <Th className="w-px whitespace-nowrap">{t('settings.columns.mode')}</Th>
                  <Th>{t('settings.columns.address')}</Th>
                  <Th className="w-px whitespace-nowrap">{t('columns.version')}</Th>
                  <Th>{t('settings.columns.status')}</Th>
                  <Th className="w-px whitespace-nowrap">{t('settings.columns.checked')}</Th>
                  <Th className="w-px whitespace-nowrap"><span className="sr-only">{t('settings.columns.actions')}</span></Th>
                </Tr>
              </THead>
              <TBody>
                {items.map(cluster => (
                  <ClusterRow
                    key={cluster.id}
                    cluster={cluster}
                    selected={editing !== 'new' && editing?.id === cluster.id}
                    onEdit={() => setEditing(cluster)}
                    onRemove={() => setRemoving(cluster)}
                  />
                ))}
              </TBody>
            </Table>
          </TableScroll>
        )}
      </Panel>

      <ClusterDialog
        open={editing !== null}
        cluster={editing === 'new' ? null : editing}
        onClose={() => setEditing(null)}
      />
      <RbacDialog open={rbac} onOpenChange={setRbac} />
      <ConfirmDialog
        open={removing !== null}
        onOpenChange={open => { if (!open) setRemoving(null); }}
        title={t('settings.remove.title', { name: removingName ?? '' })}
        confirm={t('settings.remove.confirm')}
        pending={remove.isPending}
        onConfirm={() => {
          if (!removing) return;
          remove.mutate(removing.id, {
            onSuccess: () => { toast({ title: t('settings.remove.done', { name: removing.name }), tone: 'ok' }); setRemoving(null); },
            onError: error => toast({ title: t('settings.remove.failed'), description: error.message, tone: 'bad' }),
          });
        }}
      >
        {t('settings.remove.text')}
      </ConfirmDialog>
    </div>
  );
}

/** The last test in one sentence, with its dot. */
function ClusterStatus({ status, params }: { status: string; params?: Record<string, unknown> }) {
  const { t } = useTranslation('kube');
  const reasonText = useReasonText();
  if (status === '') return <span className="inline-flex items-center gap-2 text-muted"><StatusDot tone="neutral" />{t('cluster.unchecked')}</span>;
  if (status === 'ok') return <span className="inline-flex items-center gap-2"><StatusDot tone="ok" />{t('cluster.ok')}</span>;
  const text = reasonText({ code: status, params });
  const detail = typeof params?.detail === 'string' ? params.detail : '';
  const line = <span className="flex min-w-0 items-start gap-2 text-bad-text"><StatusDot tone="bad" className="mt-1.5" /><span className="break-words">{text}</span></span>;
  return detail
    ? <Tooltip content={<span className="break-all font-mono">{detail}</span>}><span tabIndex={0} className="flex min-w-0 rounded-sm outline-offset-2">{line}</span></Tooltip>
    : line;
}

function ClusterRow({ cluster, selected, onEdit, onRemove }: { cluster: Cluster; selected: boolean; onEdit: () => void; onRemove: () => void }) {
  const { t } = useTranslation('kube');
  const timezone = useTimezone();
  const test = useTestCluster();
  const reasonText = useReasonText();
  // The icon shows the outcome for a moment after a test, then goes back to the plug.
  const [outcome, setOutcome] = useState<'ok' | 'bad' | null>(null);
  useEffect(() => {
    if (!outcome) return;
    const timer = setTimeout(() => setOutcome(null), 1600);
    return () => clearTimeout(timer);
  }, [outcome]);

  const run = () => test.mutate(cluster.id, {
    onSuccess: (result: TestResult) => {
      setOutcome(result.ok ? 'ok' : 'bad');
      toast(result.ok
        ? { title: t('test.okNamed', { name: cluster.name }), description: t('test.okDetail', { version: result.version ?? '—', ms: result.latency_ms }), tone: 'ok' }
        : { title: t('test.failedNamed', { name: cluster.name }), description: reasonText(result.reason), tone: 'bad' });
    },
    onError: error => { setOutcome('bad'); toast({ title: t('test.failedNamed', { name: cluster.name }), description: error.message, tone: 'bad' }); },
  });

  const edge = cluster.mode === 'edge';
  return (
    <Tr selected={selected} className="motion-fast transition-colors">
      <Td className="min-w-[160px] break-words font-semibold">{cluster.name}</Td>
      <Td className="w-px whitespace-nowrap"><Badge tone={edge ? 'info' : 'neutral'}>{t(`mode.${cluster.mode}`)}</Badge></Td>
      <Td className="min-w-[180px]">
        {edge ? (
          <span className="flex min-w-0 flex-col">
            {cluster.device_name
              ? <span className="truncate">{cluster.device_name}</span>
              : <span className="text-bad-text">{t('settings.deviceGone')}</span>}
            {cluster.api_url && (
              <Tooltip content={<span className="break-all font-mono">{cluster.api_url}</span>}>
                <span tabIndex={0} className="truncate font-mono text-xs text-dim outline-offset-2">{cluster.api_url}</span>
              </Tooltip>
            )}
            <InsecureMarks tls={!cluster.tls_verify} plain={isPlainHTTP(cluster.api_url)} />
          </span>
        ) : (
          <span className="flex min-w-0 flex-col items-start gap-0.5">
            {cluster.api_url
              ? (
                <Tooltip content={<span className="break-all font-mono">{cluster.api_url}</span>}>
                  <span tabIndex={0} className="block max-w-full truncate font-mono text-xs text-code-fg outline-offset-2">{cluster.api_url}</span>
                </Tooltip>
              )
              : <span className="text-dim">—</span>}
            <InsecureMarks tls={!cluster.tls_verify} plain={isPlainHTTP(cluster.api_url)} />
          </span>
        )}
      </Td>
      <Td className="w-px whitespace-nowrap font-mono text-xs text-muted">{cluster.version || <span className="font-sans text-dim">—</span>}</Td>
      <Td className="min-w-[140px]">
        <span key={cluster.status} className="ui-swap flex min-w-0"><ClusterStatus status={cluster.status} params={cluster.status_params} /></span>
      </Td>
      <Td className="w-px whitespace-nowrap text-muted">{cluster.checked_at ? formatRecent(cluster.checked_at, timezone) : <span className="text-dim">—</span>}</Td>
      <Td className="w-px whitespace-nowrap">
        <div className="flex items-center justify-end gap-0.5">
          <IconButton label={t('test.run')} disabled={test.isPending} onClick={run}>
            <span key={test.isPending ? 'busy' : outcome ?? 'idle'} className="ui-swap grid place-items-center">
              {test.isPending ? <Spinner /> : outcome === 'ok' ? <Check size={15} aria-hidden className="text-ok" /> : outcome === 'bad' ? <X size={15} aria-hidden className="text-bad" /> : <PlugZap size={15} aria-hidden />}
            </span>
          </IconButton>
          <IconButton label={t('settings.edit')} onClick={onEdit}><Pencil size={14} aria-hidden /></IconButton>
          <IconButton label={t('settings.remove.action')} tone="danger" onClick={onRemove}><Trash2 size={14} aria-hidden /></IconButton>
        </div>
      </Td>
    </Tr>
  );
}
