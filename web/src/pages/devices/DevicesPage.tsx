import { Search } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Navigate, Route, Routes, useNavigate, useSearchParams } from 'react-router';
import { formatAgo } from '../../lib/format';
import { useMe, useSystemInfo } from '../../lib/session';
import { Button, EmptyState, Input, Page, Table, TBody, Td, Th, THead, Tooltip, Tr } from '../../ui';
import { useDevices, type Device } from './api';
import { DeviceDetail } from './DeviceDetail';
import { formatAt } from './format';
import { HostPage } from './HostPage';
import { MiddlewareDetail } from './MiddlewareDetail';
import { MiddlewareList } from './MiddlewareList';
import { ResourcesHeader } from './ResourcesHeader';
import { currentMetrics, DeviceStatus } from './status';

function matches(device: Device, query: string): boolean {
  const addresses = (device.facts.interfaces ?? []).flatMap(item => item.addrs ?? []);
  const haystack = [device.name, device.primary_ip, ...addresses, device.facts.platform, device.facts.platform_version, device.facts.os].join('\n').toLowerCase();
  return haystack.includes(query.toLowerCase());
}

function Percent({ value }: { value: number | null | undefined }) {
  const { t } = useTranslation('devices');
  if (value === undefined || value === null) return <span className="text-dim">{t('values.noData')}</span>;
  return <span className={value >= 90 ? 'font-semibold text-warn' : ''}>{Math.round(value)}%</span>;
}

/** /devices (hosts), /devices/hosts/:id, /devices/middleware and /devices/middleware/:id. */
export function DevicesPage() {
  return (
    <Routes>
      <Route index element={<HostList />} />
      <Route path="hosts/:id" element={<HostPage />} />
      <Route path="middleware" element={<MiddlewareList />} />
      <Route path="middleware/:id" element={<MiddlewareDetail />} />
      <Route path="*" element={<Navigate to="/devices" replace />} />
    </Routes>
  );
}

/** The host list with its detail panel; the selected device lives in the URL as ?id=. */
function HostList() {
  const { t } = useTranslation('devices');
  const { t: common } = useTranslation('common');
  const navigate = useNavigate();
  const [params, setParams] = useSearchParams();
  const me = useMe();
  const info = useSystemInfo();
  const devices = useDevices();
  const [query, setQuery] = useState('');
  const onlyAbnormal = params.get('health') === 'abnormal';
  const isAdmin = me.data?.role === 'admin';
  const timezone = info.data?.site.timezone;
  const selectedId = Number(params.get('id'));

  const items = useMemo(() => devices.data?.items ?? [], [devices.data]);
  const abnormal = items.filter(device => device.health !== 'ok').length;
  const filtered = useMemo(() => {
    const text = query.trim();
    return items.filter(device => (!onlyAbnormal || device.health !== 'ok') && (text === '' || matches(device, text)));
  }, [items, query, onlyAbnormal]);
  const selected = items.find(device => device.id === selectedId);

  const select = (id: number | null) => {
    setParams(previous => {
      const next = new URLSearchParams(previous);
      if (id === null) next.delete('id');
      else next.set('id', String(id));
      return next;
    }, { replace: true });
  };
  // "Abnormal only" lives in the URL (?health=abnormal) so the home page can link straight to it.
  const setOnlyAbnormal = (on: boolean) => {
    setParams(previous => {
      const next = new URLSearchParams(previous);
      if (on) next.set('health', 'abnormal');
      else next.delete('health');
      return next;
    }, { replace: true });
  };
  const enroll = () => navigate('/settings/edge');
  const clearFilters = () => { setQuery(''); setOnlyAbnormal(false); };

  return (
    <Page>
      <ResourcesHeader />

      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <div className="relative flex-[0_1_300px]">
          <Search size={16} strokeWidth={1.8} aria-hidden className="pointer-events-none absolute left-2.5 top-2 text-muted" />
          <Input type="text" value={query} onChange={event => setQuery(event.target.value)} aria-label={t('filters.searchLabel')} placeholder={t('filters.searchPlaceholder')} className="h-[34px] pl-8" />
        </div>
        <button
          type="button"
          aria-pressed={onlyAbnormal}
          onClick={() => setOnlyAbnormal(!onlyAbnormal)}
          className={`motion-fast min-h-[34px] rounded-lg border px-3 text-[13px] transition-colors ${onlyAbnormal ? 'border-accent-fg bg-accent-soft font-semibold text-accent-fg' : 'border-line-strong bg-panel font-medium text-fg hover:bg-panel-2'}`}
        >
          {t('filters.onlyAbnormal', { count: abnormal })}
        </button>
        {devices.data && <span className="ml-auto text-[13px] text-muted">{t('filters.shown', { shown: filtered.length, total: devices.data.total })}</span>}
      </div>

      {devices.isPending && (
        <div role="status" aria-label={common('loading')} className="flex flex-col gap-2 rounded-lg border border-line bg-panel p-4">
          {[0, 1, 2].map(row => <span key={row} aria-hidden className="ui-skeleton h-9 rounded-md" />)}
        </div>
      )}
      {devices.isError && !devices.data && (
        <EmptyState tone="bad" title={t('list.loadFailed', { reason: devices.error.message })} action={<Button onClick={() => void devices.refetch()}>{t('list.retry')}</Button>} />
      )}
      {devices.data && items.length === 0 && (
        <EmptyState
          title={isAdmin ? t('list.empty') : t('list.emptyViewer')}
          action={isAdmin ? <Button onClick={enroll}>{t('enroll')}</Button> : undefined}
        />
      )}
      {devices.data && items.length > 0 && (
        <div className="flex flex-wrap items-start gap-4">
          <section aria-label={t('list.regionLabel')} className="min-w-0 flex-[999_1_520px] overflow-x-auto rounded-lg border border-line bg-panel">
            {filtered.length === 0 ? (
              <EmptyState title={t('list.noMatch')} action={<Button onClick={clearFilters}>{t('filters.clear')}</Button>} />
            ) : (
              <Table aria-label={t('list.tableLabel')} className="min-w-[560px]">
                <THead>
                  <tr>
                    <Th>{t('columns.name')}</Th>
                    <Th>{t('columns.status')}</Th>
                    <Th className="text-right">{t('columns.cpu')}</Th>
                    <Th className="text-right">{t('columns.memory')}</Th>
                    <Th className="text-right">{t('columns.disk')}</Th>
                    <Th>{t('columns.lastSeen')}</Th>
                  </tr>
                </THead>
                <TBody>
                  {filtered.map(device => {
                    const metrics = currentMetrics(device);
                    const isSelected = device.id === selected?.id;
                    const platform = [device.facts.platform, device.facts.platform_version].filter(Boolean).join(' ');
                    const sub = [device.primary_ip, platform].filter(Boolean).join(' · ');
                    return (
                      <Tr key={device.id} selected={isSelected} onClick={() => select(device.id)} className="motion-fast transition-colors">
                        <Td>
                          <button type="button" aria-current={isSelected ? 'true' : undefined} onClick={event => { event.stopPropagation(); select(device.id); }} className="block text-left font-mono font-medium text-fg">{device.name}</button>
                          {sub && <span className="text-xs text-muted">{sub}</span>}
                        </Td>
                        <Td><DeviceStatus device={device} /></Td>
                        <Td className="text-right"><Percent value={metrics?.cpu_percent} /></Td>
                        <Td className="text-right"><Percent value={metrics?.memory_percent} /></Td>
                        <Td className="text-right"><Percent value={metrics?.disk_percent} /></Td>
                        <Td className="text-muted">
                          {device.last_seen_at ? (
                            <Tooltip content={formatAt(device.last_seen_at, timezone)}><span>{formatAgo(device.last_seen_at, devices.data.now)}</span></Tooltip>
                          ) : t('values.never')}
                        </Td>
                      </Tr>
                    );
                  })}
                </TBody>
              </Table>
            )}
          </section>
          {selected && (
            <DeviceDetail device={selected} now={devices.data.now} timezone={timezone} isAdmin={isAdmin} onRemoved={() => select(null)} />
          )}
        </div>
      )}
    </Page>
  );
}
