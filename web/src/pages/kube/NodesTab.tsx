import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { Badge, Table, TBody, Td, Th, THead, Tr } from '../../ui';
import { formatBytes } from '../devices/format';
import { useNodes } from './api';
import { Age, DebouncedSearch, ListFrame, NodeStatus } from './parts';
import { sameSubject, useDrawer, useFilters } from './url';

export function NodesTab({ cluster, head }: { cluster: number; head: ReactNode }) {
  const { t } = useTranslation('kube');
  const filters = useFilters();
  const drawer = useDrawer();
  const q = filters.get('q');
  const nodes = useNodes(cluster, { q, page: filters.page });

  return (
    <ListFrame
      pinned={{
        tab: 'nodes',
        header: (
          <>
            {head}
            <div className="flex flex-wrap items-center gap-2">
              <DebouncedSearch value={q} onChange={value => filters.set({ q: value })} label={t('search.label')} placeholder={t('search.nodes')} />
            </div>
          </>
        ),
      }}
      query={nodes} page={filters.page} onPage={page => filters.set({ page: String(page) })}
      label={t('tabs.nodes')} empty={q ? t('list.noMatch') : t('nodes.empty')}
      onClearFilters={q ? () => filters.set({ q: '' }) : undefined}
    >
      {items => (
        <Table className="min-w-[1040px]">
          <THead>
            <Tr>
              <Th>{t('columns.status')}</Th>
              <Th>{t('columns.name')}</Th>
              <Th>{t('columns.roles')}</Th>
              <Th>{t('columns.version')}</Th>
              <Th>{t('columns.internalIP')}</Th>
              <Th className="text-right">{t('columns.pods')}</Th>
              <Th className="text-right">{t('columns.cpu')}</Th>
              <Th className="text-right">{t('columns.memory')}</Th>
              <Th>{t('columns.pressure')}</Th>
              <Th>{t('columns.created')}</Th>
            </Tr>
          </THead>
          <TBody>
            {items.map(node => {
              const subject = { type: 'node', name: node.name } as const;
              const selected = sameSubject(drawer.subject, subject);
              return (
                <Tr key={node.name} selected={selected} onClick={() => drawer.open(subject)} className="motion-fast transition-colors">
                  <Td><NodeStatus status={node.status} unschedulable={node.unschedulable} /></Td>
                  <Td>
                    <button type="button" aria-current={selected || undefined} onClick={event => { event.stopPropagation(); drawer.open(subject); }} className="text-left font-mono text-xs font-medium text-fg">{node.name}</button>
                  </Td>
                  <Td>
                    {(node.roles ?? []).length > 0
                      ? <span className="flex flex-wrap gap-1">{(node.roles ?? []).map(role => <Badge key={role} tone={role === 'control-plane' || role === 'master' ? 'accent' : 'neutral'}>{role}</Badge>)}</span>
                      : <span className="text-dim">—</span>}
                  </Td>
                  <Td className="whitespace-nowrap font-mono text-xs text-muted">{node.version || '—'}</Td>
                  <Td className="whitespace-nowrap font-mono text-xs">{node.internal_ip || <span className="text-dim">—</span>}</Td>
                  <Td className="whitespace-nowrap text-right">
                    {node.pod_count === null ? <span className="text-dim">—</span> : formatNumber(node.pod_count)}
                    <span className="text-dim">/{formatNumber(node.pod_capacity)}</span>
                  </Td>
                  <Td className="text-right">{node.cpu || <span className="text-dim">—</span>}</Td>
                  <Td className="whitespace-nowrap text-right">{node.memory_bytes > 0 ? formatBytes(node.memory_bytes) : <span className="text-dim">—</span>}</Td>
                  <Td>
                    {(node.pressures ?? []).length > 0
                      ? <span className="flex flex-wrap gap-1">{(node.pressures ?? []).map(item => <Badge key={item} tone="warn">{item}</Badge>)}</span>
                      : <span className="text-dim">—</span>}
                  </Td>
                  <Td><Age at={node.created_at} /></Td>
                </Tr>
              );
            })}
          </TBody>
        </Table>
      )}
    </ListFrame>
  );
}
