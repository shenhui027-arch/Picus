import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Segmented, Switch, Table, TBody, Td, Th, THead, Tr } from '../../ui';
import { useWorkloads, workloadKinds, type Workload, type WorkloadKind } from './api';
import { Age, DebouncedSearch, Images, ListFrame, Ratio, Restarts, WorkloadStatus } from './parts';
import { sameSubject, useDrawer, useFilters } from './url';

/** Ready / desired for the kinds that keep replicas; a Job counts its finished pods instead, a CronJob its active jobs. */
function WorkloadReadiness({ workload }: { workload: Workload }) {
  if (workload.kind === 'Job') return <Ratio ready={workload.succeeded ?? 0} total={Math.max(workload.desired, workload.succeeded ?? 0)} />;
  if (workload.kind === 'CronJob') return <span className="tabular-nums text-muted">{workload.active ?? 0}</span>;
  return <Ratio ready={workload.ready} total={workload.desired} />;
}

export function WorkloadsTab({ cluster, head }: { cluster: number; head: ReactNode }) {
  const { t } = useTranslation('kube');
  const filters = useFilters();
  const drawer = useDrawer();
  const kind = workloadKinds.find(value => value === filters.get('kind')) ?? '';
  const unhealthy = filters.get('status') === 'unhealthy';
  const q = filters.get('q');
  const workloads = useWorkloads(cluster, { namespace: filters.namespace, kind, status: unhealthy ? 'unhealthy' : '', q, page: filters.page });
  const filtered = kind !== '' || unhealthy || q !== '';

  return (
    <ListFrame
      pinned={{
        tab: 'workloads',
        header: (
          <>
            {head}
            <div className="flex flex-wrap items-center gap-x-4 gap-y-2">
              <Segmented<WorkloadKind | ''>
                label={t('filters.kind')}
                value={kind}
                onChange={value => filters.set({ kind: value })}
                options={[{ value: '', label: t('filters.all') }, ...workloadKinds.map(value => ({ value, label: value }))]}
              />
              <label className="inline-flex cursor-pointer items-center gap-2 text-[13px] text-muted">
                <Switch checked={unhealthy} onCheckedChange={checked => filters.set({ status: checked ? 'unhealthy' : '' })} />
                {t('filters.unhealthyOnly')}
              </label>
              <div className="w-full sm:ml-auto sm:w-auto">
                <DebouncedSearch value={q} onChange={value => filters.set({ q: value })} label={t('search.label')} placeholder={t('search.name')} />
              </div>
            </div>
          </>
        ),
      }}
      query={workloads} page={filters.page} onPage={page => filters.set({ page: String(page) })}
      label={t('tabs.workloads')} empty={filtered ? t('list.noMatch') : t('workloads.empty')}
      onClearFilters={filtered ? () => filters.set({ kind: '', status: '', q: '' }) : undefined}
    >
      {items => (
        <Table className="min-w-[980px]">
          <THead>
            <Tr>
              <Th>{t('columns.status')}</Th>
              <Th>{t('columns.name')}</Th>
              <Th>{t('columns.namespace')}</Th>
              <Th>{t('columns.kind')}</Th>
              <Th className="text-right">{t('columns.ready')}</Th>
              <Th className="text-right">{t('columns.restarts')}</Th>
              <Th>{t('columns.images')}</Th>
              <Th>{t('columns.created')}</Th>
            </Tr>
          </THead>
          <TBody>
            {items.map(item => {
              const subject = { type: 'workload', kind: item.kind, namespace: item.namespace, name: item.name } as const;
              const selected = sameSubject(drawer.subject, subject);
              return (
                <Tr key={`${item.kind}/${item.namespace}/${item.name}`} selected={selected} onClick={() => drawer.open(subject)} className="motion-fast transition-colors">
                  <Td><WorkloadStatus status={item.status} /></Td>
                  <Td className="max-w-[320px]">
                    <button type="button" aria-current={selected || undefined} onClick={event => { event.stopPropagation(); drawer.open(subject); }} className="block max-w-full truncate text-left font-mono text-xs font-medium text-fg">{item.name}</button>
                  </Td>
                  <Td className="whitespace-nowrap text-muted">{item.namespace}</Td>
                  <Td className="whitespace-nowrap text-muted">{item.kind}</Td>
                  <Td className="text-right"><WorkloadReadiness workload={item} /></Td>
                  <Td className="text-right"><Restarts value={item.restarts} /></Td>
                  <Td className="max-w-[320px]"><Images images={item.images} /></Td>
                  <Td><Age at={item.created_at} /></Td>
                </Tr>
              );
            })}
          </TBody>
        </Table>
      )}
    </ListFrame>
  );
}
