import { Search, TriangleAlert } from 'lucide-react';
import { useDeferredValue, useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Navigate, Route, Routes, useNavigate, useSearchParams } from 'react-router';
import { formatAgo } from '../../lib/format';
import { useMe, useSystemInfo } from '../../lib/session';
import { Button, EmptyState, Input, Pagination, PinnedPage, Panel, Table, TBody, Td, Th, THead, Tooltip, Tr } from '../../ui';
import { useDevices, type Device } from './api';
import { StaleStrip } from './blocks';
import { DeviceDetail } from './DeviceDetail';
import { multiAgentSegments } from './edgeAgents';
import { MachineConflictBanner, MultiEdgePill } from './EdgeAgentsSection';
import { formatAt } from './format';
import { HostPage } from './HostPage';
import { MiddlewareDetail } from './MiddlewareDetail';
import { MiddlewareList } from './MiddlewareList';
import { ResourcesHeader } from './ResourcesHeader';
import { currentMetrics, DeviceStatus } from './status';

const hostPageSize = 50;
const searchDebounceMs = 250;

function matches(device: Device, query: string): boolean {
  const addresses = (device.facts.interfaces ?? []).flatMap(item => item.addrs ?? []);
  const haystack = [`#${device.id}`, String(device.id), device.name, device.primary_ip, ...addresses, device.facts.platform, device.facts.platform_version, device.facts.os].join('\n').toLowerCase();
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
  const q = params.get('q') ?? '';
  const [draft, setDraft] = useState(q);
  const deferredDraft = useDeferredValue(draft);
  const onlyAbnormal = params.get('health') === 'abnormal';
  const rawPage = Number(params.get('page'));
  const page = Number.isSafeInteger(rawPage) && rawPage >= 1 ? rawPage : 1;
  const isAdmin = me.data?.role === 'admin';
  const timezone = info.data?.site.timezone;
  const selectedId = Number(params.get('id'));
  const listRef = useRef<HTMLElement>(null);
  const detailRef = useRef<HTMLElement>(null);
  const requestedScrollRef = useRef(false);

  useEffect(() => setDraft(q), [q]);
  useEffect(() => {
    if (draft.trim() === q) return;
    const timer = window.setTimeout(() => {
      setParams(previous => {
        const next = new URLSearchParams(previous);
        if (draft.trim()) next.set('q', draft.trim());
        else next.delete('q');
        next.delete('page');
        return next;
      }, { replace: true });
    }, searchDebounceMs);
    return () => window.clearTimeout(timer);
  }, [draft, q, setParams]);

  const items = useMemo(() => devices.data?.items ?? [], [devices.data]);
  const nameCounts = useMemo(() => {
    const counts = new Map<string, number>();
    for (const item of items) counts.set(item.name, (counts.get(item.name) ?? 0) + 1);
    return counts;
  }, [items]);
  const abnormal = items.filter(device => device.health !== 'ok').length;
  const filtered = useMemo(() => {
    const text = deferredDraft.trim();
    return items.filter(device => (!onlyAbnormal || device.health !== 'ok') && (text === '' || matches(device, text)));
  }, [items, deferredDraft, onlyAbnormal]);
  const pages = Math.max(1, Math.ceil(filtered.length / hostPageSize));
  const currentPage = Math.min(page, pages);
  const paged = useMemo(
    () => filtered.slice((currentPage - 1) * hostPageSize, currentPage * hostPageSize),
    [filtered, currentPage],
  );
  const selected = filtered.find(device => device.id === selectedId);

  useEffect(() => {
    if (!requestedScrollRef.current || !selected) return;
    requestedScrollRef.current = false;
    const detailEl = detailRef.current;
    const listEl = listRef.current;
    if (detailEl && listEl && detailEl.offsetTop > listEl.offsetTop + 20) {
      const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
      detailEl.scrollIntoView({ behavior: reduced ? 'auto' : 'smooth', block: 'nearest' });
    }
  }, [selected]);

  const select = (id: number | null) => {
    setParams(previous => {
      const next = new URLSearchParams(previous);
      if (id === null) next.delete('id');
      else next.set('id', String(id));
      return next;
    }, { replace: true });
  };
  const pick = (id: number) => {
    if (id === selected?.id) {
      select(null);
      return;
    }
    requestedScrollRef.current = true;
    select(id);
  };
  // "Abnormal only" lives in the URL (?health=abnormal) so the home page can link straight to it.
  const setOnlyAbnormal = (on: boolean) => {
    setParams(previous => {
      const next = new URLSearchParams(previous);
      if (on) next.set('health', 'abnormal');
      else next.delete('health');
      next.delete('page');
      return next;
    }, { replace: true });
  };
  const goTo = (value: number) => {
    setParams(previous => {
      const next = new URLSearchParams(previous);
      if (value > 1) next.set('page', String(value));
      else next.delete('page');
      return next;
    });
  };
  const enroll = () => navigate('/settings/edge');
  const clearFilters = () => {
    setDraft('');
    setParams(previous => {
      const next = new URLSearchParams(previous);
      next.delete('q');
      next.delete('health');
      next.delete('page');
      return next;
    }, { replace: true });
  };
  const isEmpty = Boolean(devices.data && items.length === 0);
  const showFilters = !isEmpty && !(devices.isError && !devices.data);

  return (
    <PinnedPage scroll="page" scrollKey={currentPage} header={<>
      <ResourcesHeader hideEnroll={isEmpty} />

      {showFilters && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
          <div className="relative flex-[1_1_220px] sm:flex-[0_1_300px]">
            <Search size={16} strokeWidth={1.8} aria-hidden className="pointer-events-none absolute left-2.5 top-2 text-muted" />
            <Input type="search" value={draft} onChange={event => setDraft(event.target.value)} aria-label={t('filters.searchLabel')} placeholder={t('filters.searchPlaceholder')} className="h-[34px] pl-8 [&::-webkit-search-cancel-button]:appearance-none" />
          </div>
          <button
            type="button"
            aria-pressed={onlyAbnormal}
            onClick={() => setOnlyAbnormal(!onlyAbnormal)}
            className={`motion-fast min-h-[34px] rounded-lg border px-3 text-[13px] transition-colors ${onlyAbnormal ? 'border-accent bg-accent-soft font-semibold text-accent-text' : 'border-line-strong bg-panel font-medium text-fg hover:bg-panel-2'}`}
          >
            {t('filters.onlyAbnormal', { count: abnormal })}
          </button>
          {devices.data && <span className="ml-auto text-[13px] text-muted">{t('filters.shown', { shown: filtered.length, total: devices.data.total })}</span>}
        </div>
      )}

      {devices.data && devices.isError && <StaleStrip onRetry={() => void devices.refetch()} />}
    </>}>
      {devices.isPending && (
        <div role="status" aria-label={common('loading')} className="flex flex-col gap-2 rounded-[10px] border border-line bg-panel p-4">
          {[0, 1, 2].map(row => <span key={row} aria-hidden className="ui-skeleton h-9 rounded-md" />)}
        </div>
      )}
      {devices.isError && !devices.data && (
        <Panel>
          <EmptyState tone="bad" title={t('list.loadFailed', { reason: devices.error.message })} action={<Button size="sm" onClick={() => void devices.refetch()}>{t('list.retry')}</Button>} />
        </Panel>
      )}
      {isEmpty && (
        <Panel>
          <EmptyState
            title={isAdmin ? t('list.empty') : t('list.emptyViewer')}
            action={isAdmin ? <Button variant="primary" onClick={enroll}>{t('enroll')}</Button> : undefined}
          />
        </Panel>
      )}
      {devices.data && items.length > 0 && (
        <>
          {items.some(device => device.machine_conflict) && <MachineConflictBanner />}
          <div className="flex flex-wrap items-start gap-4">
            <section ref={listRef} aria-label={t('list.regionLabel')} className="min-w-0 flex-[999_1_520px] overflow-hidden rounded-[10px] border border-line bg-panel">
              {filtered.length === 0 ? (
                <EmptyState title={t('list.noMatch')} action={<Button onClick={clearFilters}>{t('filters.clear')}</Button>} />
              ) : (
                <>
                  <div className="overflow-x-auto">
                    <Table aria-label={t('list.tableLabel')} className="min-w-[560px]">
                      <THead>
                        <tr>
                          <Th>{t('columns.name')}</Th>
                          <Th>{t('columns.status')}</Th>
                          <Th className="text-right">{t('columns.cpu')}</Th>
                          <Th className="text-right">{t('columns.memory')}</Th>
                          <Th className="text-right">{t('columns.disk')}</Th>
                          <Th className="text-right">{t('columns.lastSeen')}</Th>
                        </tr>
                      </THead>
                      <TBody>
                        {paged.map(device => {
                          const metrics = currentMetrics(device);
                          const isSelected = device.id === selected?.id;
                          const duplicateName = (nameCounts.get(device.name) ?? 0) > 1;
                          const multiSegments = multiAgentSegments(device);
                          const runtimeLabel = multiSegments.length >= 2
                            ? null
                            : [
                                t(`edgeRuntime.${device.edge_runtime ?? 'unknown'}`),
                                device.edge_version || null,
                              ].filter(Boolean).join(' ');
                          const platform = [device.facts.platform, device.facts.platform_version].filter(Boolean).join(' ');
                          const sub = [runtimeLabel, device.primary_ip, platform].filter(Boolean).join(' · ');
                          return (
                            <Tr key={device.id} selected={isSelected} onClick={() => pick(device.id)} className="motion-fast transition-colors">
                              <Td>
                                <div className="flex flex-wrap items-center gap-1.5">
                                  <button type="button" aria-current={isSelected ? 'true' : undefined} onClick={event => { event.stopPropagation(); pick(device.id); }} className="text-left font-mono font-medium text-fg">{device.name}</button>
                                  <span
                                    className={
                                      duplicateName
                                        ? 'inline-flex items-center rounded border border-line-strong bg-panel-2 px-1.5 py-px font-mono text-[11px] leading-4 tabular-nums text-fg'
                                        : 'font-mono text-[11px] tabular-nums text-dim'
                                    }
                                  >
                                    #{device.id}
                                  </span>
                                  <MultiEdgePill device={device} />
                                  {device.machine_conflict && (
                                    <Tooltip content={`${t('edgeAgents.machineConflict')} ${t('edgeAgents.machineConflictHint')}`}>
                                      <span tabIndex={0} className="inline-flex shrink-0 rounded-sm text-warn outline-offset-2">
                                        <TriangleAlert size={13} aria-hidden />
                                      </span>
                                    </Tooltip>
                                  )}
                                </div>
                                {sub && <span className="mt-0.5 block text-xs text-muted">{sub}</span>}
                              </Td>
                              <Td><DeviceStatus device={device} /></Td>
                              <Td className="text-right"><Percent value={metrics?.cpu_percent} /></Td>
                              <Td className="text-right"><Percent value={metrics?.memory_percent} /></Td>
                              <Td className="text-right"><Percent value={metrics?.disk_percent} /></Td>
                              <Td className="whitespace-nowrap text-right tabular-nums text-muted">
                                {device.last_seen_at ? (
                                  <Tooltip content={formatAt(device.last_seen_at, timezone)}><span>{formatAgo(device.last_seen_at, devices.data.now)}</span></Tooltip>
                                ) : t('values.never')}
                              </Td>
                            </Tr>
                          );
                        })}
                      </TBody>
                    </Table>
                  </div>
                  {filtered.length > hostPageSize && <Pagination page={currentPage} pageSize={hostPageSize} total={filtered.length} onPage={goTo} />}
                </>
              )}
            </section>
            {selected && (
              <DeviceDetail key={selected.id} ref={detailRef} device={selected} now={devices.data.now} timezone={timezone} isAdmin={isAdmin} onClose={() => select(null)} onRemoved={() => select(null)} />
            )}
          </div>
        </>
      )}
    </PinnedPage>
  );
}
