import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { Badge, Segmented, Table, TBody, Td, Th, THead, Tr } from '../../ui';
import { useIngresses, useServices, type ServicePort } from './api';
import { DebouncedSearch, ListFrame, Ratio } from './parts';
import { sameSubject, useDrawer, useFilters } from './url';

type NetworkView = 'services' | 'ingresses';

/** "80/TCP", "80:30080/TCP" with a node port, as kubectl writes them. */
export function portText(port: ServicePort): string {
  return `${port.port}${port.node_port ? `:${port.node_port}` : ''}/${port.protocol}`;
}

export function NetworkTab({ cluster, head }: { cluster: number; head: ReactNode }) {
  const { t } = useTranslation('kube');
  const filters = useFilters();
  const drawer = useDrawer();
  const q = filters.get('q');
  const view: NetworkView = filters.get('view') === 'ingresses' ? 'ingresses' : 'services';
  // Each sub-list pages on its own; the services' page is the URL's `page`, the ingresses' is `ipage`.
  const ingressPage = Math.max(1, Number(filters.get('ipage')) || 1);
  const services = useServices(cluster, { namespace: filters.namespace, q, page: filters.page });
  const ingresses = useIngresses(cluster, { namespace: filters.namespace, q, page: ingressPage });

  const header = (
    <>
      {head}
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <Segmented<NetworkView>
          label={t('tabs.network')}
          value={view}
          onChange={next => filters.set({ view: next === 'services' ? '' : next, page: String(filters.page), ipage: String(ingressPage) })}
          options={[
            {
              value: 'services',
              label: services.data ? `${t('network.services')} (${formatNumber(services.data.total)})` : t('network.services'),
            },
            {
              value: 'ingresses',
              label: ingresses.data ? `${t('network.ingresses')} (${formatNumber(ingresses.data.total)})` : t('network.ingresses'),
            },
          ]}
        />
        <div className="w-full sm:ml-auto sm:w-auto">
          <DebouncedSearch value={q} onChange={value => filters.set({ q: value, ipage: '' })} label={t('search.label')} placeholder={t('search.name')} />
        </div>
      </div>
    </>
  );

  if (view === 'ingresses') {
    return (
      <ListFrame
        pinned={{ tab: 'network', header }}
        query={ingresses} page={ingressPage} onPage={page => filters.set({ ipage: String(page), page: String(filters.page) })}
        label={t('network.ingresses')} empty={q ? t('list.noMatch') : t('network.noIngresses')}
        onClearFilters={q ? () => filters.set({ q: '', ipage: '' }) : undefined}
      >
        {items => (
          <Table className="min-w-[900px]">
            <THead>
              <Tr>
                <Th>{t('columns.name')}</Th>
                <Th>{t('columns.namespace')}</Th>
                <Th>{t('columns.class')}</Th>
                <Th>{t('columns.hosts')}</Th>
                <Th className="text-right">{t('columns.rules')}</Th>
                <Th>{t('columns.addresses')}</Th>
              </Tr>
            </THead>
            <TBody>
              {items.map(item => {
                const subject = { type: 'ingress', namespace: item.namespace, name: item.name } as const;
                const selected = sameSubject(drawer.subject, subject);
                const hosts = item.hosts ?? [];
                const addresses = item.addresses ?? [];
                return (
                  <Tr key={`${item.namespace}/${item.name}`} selected={selected} onClick={() => drawer.open(subject)} className="motion-fast transition-colors">
                    <Td className="max-w-[280px]">
                      <button type="button" aria-current={selected || undefined} onClick={event => { event.stopPropagation(); drawer.open(subject); }} className="block max-w-full truncate text-left font-mono text-xs font-medium text-fg">{item.name}</button>
                    </Td>
                    <Td className="whitespace-nowrap text-muted">{item.namespace}</Td>
                    <Td className="whitespace-nowrap text-muted">{item.class || <span className="text-dim">—</span>}</Td>
                    <Td className="max-w-[300px] truncate font-mono text-xs">
                      {hosts.length > 0 ? hosts.slice(0, 2).join(', ') : <span className="text-dim">*</span>}
                      {hosts.length > 2 && <span className="text-dim"> {t('images.more', { count: hosts.length - 2 })}</span>}
                    </Td>
                    <Td className="text-right tabular-nums">{formatNumber((item.rules ?? []).length)}</Td>
                    <Td className="max-w-[220px] truncate font-mono text-xs text-muted">{addresses.length > 0 ? addresses.join(', ') : <span className="text-dim">—</span>}</Td>
                  </Tr>
                );
              })}
            </TBody>
          </Table>
        )}
      </ListFrame>
    );
  }

  return (
    <ListFrame
      pinned={{ tab: 'network', header }}
      query={services} page={filters.page} onPage={page => filters.set({ page: String(page) })}
      label={t('network.services')} empty={q ? t('list.noMatch') : t('network.noServices')}
      onClearFilters={q ? () => filters.set({ q: '', ipage: '' }) : undefined}
    >
      {items => (
        <Table className="min-w-[900px]">
          <THead>
            <Tr>
              <Th>{t('columns.name')}</Th>
              <Th>{t('columns.namespace')}</Th>
              <Th>{t('columns.type')}</Th>
              <Th>{t('columns.clusterIP')}</Th>
              <Th>{t('columns.ports')}</Th>
              <Th className="text-right">{t('columns.backends')}</Th>
            </Tr>
          </THead>
          <TBody>
            {items.map(item => {
              const subject = { type: 'service', namespace: item.namespace, name: item.name } as const;
              const selected = sameSubject(drawer.subject, subject);
              const ports = item.ports ?? [];
              return (
                <Tr key={`${item.namespace}/${item.name}`} selected={selected} onClick={() => drawer.open(subject)} className="motion-fast transition-colors">
                  <Td className="max-w-[280px]">
                    <button type="button" aria-current={selected || undefined} onClick={event => { event.stopPropagation(); drawer.open(subject); }} className="block max-w-full truncate text-left font-mono text-xs font-medium text-fg">{item.name}</button>
                  </Td>
                  <Td className="whitespace-nowrap text-muted">{item.namespace}</Td>
                  <Td><Badge tone={item.type === 'LoadBalancer' ? 'info' : item.type === 'NodePort' ? 'accent' : 'neutral'}>{item.type}</Badge></Td>
                  <Td className="whitespace-nowrap font-mono text-xs">{item.cluster_ip || <span className="text-dim">—</span>}</Td>
                  <Td className="max-w-[260px] truncate font-mono text-xs text-muted">
                    {ports.length > 0 ? ports.slice(0, 3).map(portText).join(', ') : <span className="text-dim">—</span>}
                    {ports.length > 3 && <span className="text-dim"> {t('images.more', { count: ports.length - 3 })}</span>}
                  </Td>
                  <Td className="text-right">
                    {item.pods_ready === null || item.pods_total === null ? <span className="text-dim">—</span> : <Ratio ready={item.pods_ready} total={item.pods_total} />}
                  </Td>
                </Tr>
              );
            })}
          </TBody>
        </Table>
      )}
    </ListFrame>
  );
}
