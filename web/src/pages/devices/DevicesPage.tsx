import { useAssetFocus, useAssetOrigin, type AssetOrigin } from './assetOrigin';
import { TriangleAlert } from 'lucide-react';
import { Suspense, useCallback, useMemo, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import { Navigate, Route, Routes, useNavigate } from 'react-router';
import { MissingValue } from '../../../packages/ui/src/data.js';
import { lazyRetry } from '../../app/ErrorBoundary';
import { formatAgo, formatPercent } from '../../lib/format';
import { useIsAdmin, useTimezone } from '../../lib/session';
import { Button, EmptyState, Pagination, PinnedPage, Panel, SkeletonRows, StaleStrip, Table, TBody, Td, Th, THead, ToggleChips, Tooltip, Tr } from '../../ui';
import { useDevices, type Device } from './api';
import { AssetFilters, useAssetPage } from './AssetFilters';
import { multiAgentSegments } from './edgeAgents';
import { MachineConflictBanner, MultiEdgePill } from './EdgeAgentsSection';
import { formatAt } from './format';
import { MiddlewareList } from './MiddlewareList';
import { ResourcesHeader } from './ResourcesHeader';
import { currentMetrics, DeviceStatus } from './status';

const DeviceDetail = lazyRetry(async () => ({ default: (await import('./DeviceDetail')).DeviceDetail }));
const HostPage = lazyRetry(async () => ({ default: (await import('./HostPage')).HostPage }));
const MiddlewareDetail = lazyRetry(async () => ({ default: (await import('./MiddlewareDetail')).MiddlewareDetail }));

const hostPageSize = 50;
const metricColumn = 'hidden w-20 text-right @[640px]:table-cell @[880px]:w-28 @[1040px]:w-32';
const timeColumn = 'hidden w-32 text-right @[440px]:table-cell';

function matches(device: Device, query: string): boolean {
  if (/^#\d+$/.test(query)) return `#${device.id}` === query;
  const { facts } = device;
  return String(device.id).includes(query) || device.name.toLowerCase().includes(query) ||
    device.primary_ip.toLowerCase().includes(query) || facts.os.toLowerCase().includes(query) ||
    `${facts.platform} ${facts.platform_version}`.toLowerCase().includes(query) ||
    Boolean(facts.interfaces?.some(item => item.addrs?.some(address => address.toLowerCase().includes(query))));
}

/** A usage reading with a short bar, so a column of hosts can be compared at a glance. */
function Percent({ value }: { value: number | null }) {
  const { t } = useTranslation('devices');
  if (value === null || !Number.isFinite(value)) return <MissingValue label={t('values.noData')} />;
  const pct = Math.max(0, Math.min(100, value));
  const cls = value >= 90 ? 'font-semibold text-bad' : value >= 80 ? 'font-semibold text-warn' : '';
  const fill = value >= 90 ? 'bg-bad' : value >= 80 ? 'bg-warn' : 'bg-ok';
  return (
    <span className="inline-flex items-center justify-end gap-2">
      <span aria-hidden className="hidden h-1 w-6 overflow-hidden @[880px]:block @[1040px]:w-10 rounded-full bg-panel-2">
        <span className={`motion-slow block h-full origin-left rounded-full transition-transform ${fill}`} style={{ transform: `scaleX(${pct / 100})` }} />
      </span>
      <span className={`w-15 whitespace-nowrap text-right tabular-nums ${cls}`}>{formatPercent(value, 'percent')}</span>
    </span>
  );
}

/** /devices (hosts), /devices/hosts/:id, /devices/middleware and /devices/middleware/:id. */
export function DevicesPage() {
  const origin = useAssetOrigin();
  return (
    <Routes>
      <Route index element={<HostList origin={origin} />} />
      <Route path="hosts/:id" element={<HostPage />} />
      <Route path="middleware" element={<MiddlewareList origin={origin} />} />
      <Route path="middleware/:id" element={<MiddlewareDetail />} />
      <Route path="*" element={<Navigate to="/devices" replace />} />
    </Routes>
  );
}

/** The host list with its detail panel; the selected device lives in the URL as ?id=. */
function HostList({ origin }: { origin: AssetOrigin }) {
  const { t } = useTranslation('devices');
  const { t: common } = useTranslation('common');
  const navigate = useNavigate();
  const { params, setParams, query, page, goTo, clearFilters } = useAssetPage();
  const isAdmin = useIsAdmin();
  const timezone = useTimezone();
  const devices = useDevices();
  useAssetFocus(origin, !!devices.data);
  const onlyAbnormal = params.get('health') === 'abnormal';
  const selectedId = Number(params.get('id'));
  const listRef = useRef<HTMLElement>(null);
  const requestedScrollRef = useRef(false);

  const items = devices.data?.items;
  const { nameCounts, hasConflict } = useMemo(() => {
    const nameCounts = new Map<string, number>();
    let hasConflict = false;
    for (const item of items ?? []) {
      nameCounts.set(item.name, (nameCounts.get(item.name) ?? 0) + 1);
      hasConflict ||= item.machine_conflict;
    }
    return { nameCounts, hasConflict };
  }, [items]);
  const { filtered, abnormal } = useMemo(() => {
    const text = query.toLowerCase();
    const found = text ? items?.filter(device => matches(device, text)) ?? [] : items ?? [];
    const abnormal = found.filter(device => device.health !== 'ok');
    return { filtered: onlyAbnormal ? abnormal : found, abnormal: abnormal.length };
  }, [items, query, onlyAbnormal]);
  const pages = Math.max(1, Math.ceil(filtered.length / hostPageSize));
  const currentPage = Math.min(page, pages);
  const paged = useMemo(
    () => filtered.slice((currentPage - 1) * hostPageSize, currentPage * hostPageSize),
    [filtered, currentPage],
  );
  const selected = selectedId ? filtered.find(device => device.id === selectedId) : undefined;

  // The panel may finish loading after the selection changes. Focus it only for a deliberate row activation.
  const showDetail = useCallback((detail: HTMLElement | null) => {
    if (!detail || !requestedScrollRef.current) return;
    requestedScrollRef.current = false;
    detail.focus({ preventScroll: true });
    const list = listRef.current;
    if (list && detail.offsetLeft === list.offsetLeft) {
      const reduced = window.matchMedia('(prefers-reduced-motion: reduce)').matches;
      detail.scrollIntoView({ behavior: reduced ? 'auto' : 'smooth', block: 'start' });
    }
  }, []);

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
  const closeDetail = () => {
    select(null);
    listRef.current?.querySelector<HTMLElement>(`[data-asset-row="${selectedId}"] button`)?.focus();
  };
  const enroll = () => navigate('/settings/edge');
  const isEmpty = Boolean(devices.data && !items?.length);
  const showFilters = !isEmpty && !(devices.isError && !devices.data);

  return (
    <PinnedPage scroll="page" scrollKey={`${currentPage}:${query}:${onlyAbnormal}`} header={<>
      <ResourcesHeader hideEnroll={isEmpty} hosts={devices.data?.total} now={devices.data?.now} />

      {showFilters && (
        <AssetFilters
          label={t('filters.searchLabel')}
          placeholder={t('filters.searchPlaceholder')}
          matches={devices.data && (query || onlyAbnormal) ? filtered.length : undefined}
        >
          {devices.data && <ToggleChips
            aria-label={t('columns.status')}
            options={[{ value: 'abnormal', label: t('filters.onlyAbnormal', { count: abnormal }) }]}
            value={onlyAbnormal ? ['abnormal'] : []}
            onChange={next => setOnlyAbnormal(next.includes('abnormal'))}
          />}
        </AssetFilters>
      )}

      {devices.data && devices.isError && <StaleStrip onRetry={() => void devices.refetch()} />}
    </>}>
      {devices.isPending && (
        <Panel>
          <SkeletonRows rows={4} label={common('loading')} />
        </Panel>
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
      {devices.data && !isEmpty && hasConflict && <MachineConflictBanner />}
      {devices.data && !isEmpty && (
        <div className="md:min-h-0 md:flex-1 md:[container-type:size]">
          <div className="flex flex-wrap items-start gap-4">
            <section ref={listRef} aria-label={t('list.regionLabel')} className="ui-list ui-list-scroll @container min-w-0 flex-[999_1_520px]">
              {filtered.length === 0 ? (
                <EmptyState title={t('list.noMatch')} action={<Button onClick={clearFilters}>{t('filters.clear')}</Button>} />
              ) : (
                <>
                  <Table aria-label={t('list.tableLabel')} className="table-fixed">
                    <THead>
                      <tr>
                        <Th>{t('columns.name')}</Th>
                        <Th className="w-28 @[640px]:w-32">{t('columns.status')}</Th>
                        <Th className={metricColumn}>{t('columns.cpu')}</Th>
                        <Th className={metricColumn}>{t('columns.memory')}</Th>
                        <Th className={metricColumn}>{t('columns.disk')}</Th>
                        <Th className={timeColumn}>{t('columns.lastSeen')}</Th>
                      </tr>
                    </THead>
                    <TBody>
                      {paged.map(device => {
                        const metrics = currentMetrics(device);
                        const isSelected = device.id === selected?.id;
                        const duplicateName = (nameCounts.get(device.name) ?? 0) > 1;
                        const multi = multiAgentSegments(device).length >= 2;
                        const runtimeLabel = multi
                          ? null
                          : [
                              t(`edgeRuntime.${device.edge_runtime ?? 'unknown'}`),
                              device.edge_version || null,
                            ].filter(Boolean).join(' ');
                        const platform = [device.facts.platform, device.facts.platform_version].filter(Boolean).join(' ');
                        const sub = [device.primary_ip, runtimeLabel, platform].filter(Boolean).join(' · ');
                        return (
                          <Tr key={device.id} data-asset-row={device.id} selected={isSelected} onClick={() => pick(device.id)} className="motion-fast transition-colors">
                            <Td>
                              <div className="flex min-w-0 items-center gap-1.5 leading-5">
                                <button type="button" title={device.name} aria-expanded={isSelected} aria-controls={isSelected ? 'host-preview' : undefined} onClick={() => pick(device.id)} className="truncate rounded-sm text-left font-mono font-medium text-fg hover:text-accent-fg">{device.name}</button>
                                <span
                                  className={
                                    duplicateName
                                      ? 'inline-flex items-center rounded border border-line-strong bg-panel-2 px-1.5 py-px font-mono text-[11px] leading-4 tabular-nums text-fg'
                                      : 'font-mono text-[11px] tabular-nums text-dim'
                                  }
                                >
                                  #{device.id}
                                </span>
                                {device.machine_conflict && (
                                  <Tooltip content={`${t('edgeAgents.machineConflict')} ${t('edgeAgents.machineConflictHint')}`}>
                                    <span tabIndex={0} aria-label={t('edgeAgents.machineConflict')} className="inline-flex shrink-0 rounded-sm text-warn outline-offset-2">
                                      <TriangleAlert size={13} aria-hidden />
                                    </span>
                                  </Tooltip>
                                )}
                              </div>
                              {multi && <MultiEdgePill device={device} />}
                              {sub && <span title={sub} className="block truncate text-xs text-muted">{sub}</span>}
                            </Td>
                            <Td>
                              <DeviceStatus device={device} compact />
                              <span className="block truncate text-xs text-muted @[440px]:hidden">
                                {device.last_seen_at ? formatAgo(device.last_seen_at, devices.data.now) : t('values.never')}
                              </span>
                            </Td>
                            {metrics ? (
                              <>
                                <Td className={metricColumn}><Percent value={metrics.cpu_percent} /></Td>
                                <Td className={metricColumn}><Percent value={metrics.memory_percent} /></Td>
                                <Td className={metricColumn}><Percent value={metrics.disk_percent} /></Td>
                              </>
                            ) : (
                              <Td colSpan={3} className="hidden text-center text-xs tabular-nums text-muted @[640px]:table-cell">
                                {device.metrics
                                  ? t('columns.lastMetrics', { ago: formatAgo(device.metrics.at, devices.data.now) })
                                  : t('detail.noMetrics')}
                              </Td>
                            )}
                            <Td className={`${timeColumn} whitespace-nowrap tabular-nums text-muted`}>
                              {device.last_seen_at ? (
                                <Tooltip content={formatAt(device.last_seen_at, timezone)}><time dateTime={device.last_seen_at} tabIndex={0}>{formatAgo(device.last_seen_at, devices.data.now)}</time></Tooltip>
                              ) : t('values.never')}
                            </Td>
                          </Tr>
                        );
                      })}
                    </TBody>
                  </Table>
                  {filtered.length > hostPageSize && <Pagination jump page={currentPage} pageSize={hostPageSize} total={filtered.length} onPage={goTo} />}
                </>
              )}
            </section>
            {selected && (
              <Suspense fallback={<div className="flex-1 basis-[340px]"><SkeletonRows rows={4} /></div>}>
                <DeviceDetail key={selected.id} ref={showDetail} device={selected} now={devices.data.now} timezone={timezone} isAdmin={isAdmin} onClose={closeDetail} onRemoved={() => select(null)} />
              </Suspense>
            )}
          </div>
        </div>
      )}
    </PinnedPage>
  );
}
