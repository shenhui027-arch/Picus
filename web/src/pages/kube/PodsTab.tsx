import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Segmented, Table, TBody, Td, Th, THead, Tr } from '../../ui';
import { usePods, type Pod } from './api';
import { Age, DebouncedSearch, FilterChip, ListFrame, PodStatus, Ratio, Restarts } from './parts';
import { sameSubject, subjectOf, useDrawer, useFilters, type Subject } from './url';

const healthFilters = ['', 'unhealthy', 'ok', 'done'] as const;
type HealthFilter = (typeof healthFilters)[number];

/** The workload a pod belongs to, as a link to its drawer when it has one. */
export function Owner({ pod, onOpen }: { pod: Pod; onOpen: (subject: Subject) => void }) {
  if (!pod.owner) return <span className="text-dim">—</span>;
  const subject = subjectOf(pod.owner.kind, pod.namespace, pod.owner.name);
  const text = <><span className="text-dim">{pod.owner.kind}/</span>{pod.owner.name}</>;
  if (!subject) return <span className="block max-w-full truncate font-mono text-xs">{text}</span>;
  return (
    <button type="button" onClick={event => { event.stopPropagation(); onOpen(subject); }} className="motion-fast block max-w-full truncate text-left font-mono text-xs transition-colors hover:text-accent-fg">
      {text}
    </button>
  );
}

export function PodsTab({ cluster, head }: { cluster: number; head: ReactNode }) {
  const { t } = useTranslation('kube');
  const filters = useFilters();
  const drawer = useDrawer();
  const health = healthFilters.find(value => value === filters.get('health')) ?? '';
  // Not `node`: that one opens the node's drawer (see url.ts).
  const node = filters.get('on_node');
  const q = filters.get('q');
  const pods = usePods(cluster, { namespace: filters.namespace, health, node, q, page: filters.page });
  const filtered = health !== '' || node !== '' || q !== '';

  return (
    <ListFrame
      pinned={{
        tab: 'pods',
        header: (
          <>
            {head}
            <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
              <Segmented<HealthFilter>
                label={t('filters.health')}
                value={health}
                onChange={value => filters.set({ health: value })}
                options={healthFilters.map(value => ({ value, label: t(`filters.healthOptions.${value || 'all'}`) }))}
              />
              {node && (
                <FilterChip
                  label={<><span className="text-accent-fg/80">{t('filters.node')}</span><span className="font-mono text-xs">{node}</span></>}
                  clearLabel={t('filters.clearNode')}
                  onClear={() => filters.set({ on_node: '' })}
                />
              )}
              <div className="w-full sm:ml-auto sm:w-auto">
                <DebouncedSearch value={q} onChange={value => filters.set({ q: value })} label={t('search.label')} placeholder={t('search.name')} />
              </div>
            </div>
          </>
        ),
      }}
      query={pods} page={filters.page} onPage={page => filters.set({ page: String(page) })}
      label={t('tabs.pods')} empty={filtered ? t('list.noMatch') : t('pods.empty')}
      onClearFilters={filtered ? () => filters.set({ health: '', on_node: '', q: '' }) : undefined}
    >
      {items => (
        <Table className="min-w-[1080px]">
          <THead>
            <Tr>
              <Th>{t('columns.status')}</Th>
              <Th>{t('columns.name')}</Th>
              <Th>{t('columns.namespace')}</Th>
              <Th className="text-right">{t('columns.ready')}</Th>
              <Th className="text-right">{t('columns.restarts')}</Th>
              <Th>{t('columns.owner')}</Th>
              <Th>{t('columns.node')}</Th>
              <Th>{t('columns.ip')}</Th>
              <Th>{t('columns.age')}</Th>
            </Tr>
          </THead>
          <TBody>
            {items.map(pod => {
              const subject = { type: 'pod', namespace: pod.namespace, name: pod.name } as const;
              const selected = sameSubject(drawer.subject, subject);
              return (
                <Tr key={`${pod.namespace}/${pod.name}`} selected={selected} onClick={() => drawer.open(subject)} className="motion-fast transition-colors">
                  <Td><PodStatus pod={pod} /></Td>
                  <Td className="max-w-[300px]">
                    <button type="button" aria-current={selected || undefined} onClick={event => { event.stopPropagation(); drawer.open(subject); }} className="block max-w-full truncate text-left font-mono text-xs font-medium text-fg">{pod.name}</button>
                  </Td>
                  <Td className="whitespace-nowrap text-muted">{pod.namespace}</Td>
                  <Td className="text-right"><Ratio ready={pod.ready} total={pod.total} /></Td>
                  <Td className="text-right"><Restarts value={pod.restarts} /></Td>
                  <Td className="max-w-[240px]"><Owner pod={pod} onOpen={drawer.open} /></Td>
                  <Td className="max-w-[180px]">
                    {pod.node
                      ? <button type="button" onClick={event => { event.stopPropagation(); drawer.open({ type: 'node', name: pod.node }); }} className="motion-fast block max-w-full truncate text-left font-mono text-xs text-muted transition-colors hover:text-accent-fg">{pod.node}</button>
                      : <span className="text-dim">—</span>}
                  </Td>
                  <Td className="whitespace-nowrap font-mono text-xs text-muted">{pod.pod_ip || <span className="text-dim">—</span>}</Td>
                  <Td><Age at={pod.created_at} /></Td>
                </Tr>
              );
            })}
          </TBody>
        </Table>
      )}
    </ListFrame>
  );
}
