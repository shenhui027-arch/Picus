import { useAssetFocus, useAssetOrigin, type AssetOrigin } from './assetOrigin';
import { BarChart3, ChevronDown, ChevronUp, TriangleAlert } from 'lucide-react';
import { Suspense, useCallback, useMemo, useRef, useState, useSyncExternalStore } from 'react';
import { useTranslation } from 'react-i18next';
import { Navigate, Route, Routes, useNavigate } from 'react-router';
import { MissingValue } from '../../../packages/ui/src/data.js';
import { lazyRetry } from '../../app/ErrorBoundary';
import { formatAgo, formatNumber, formatPercent } from '../../lib/format';
import { useIsAdmin, useTimezone } from '../../lib/session';
import { Button, EmptyState, HorizontalBarChart, Pagination, PinnedPage, Panel, QuadrantScatterChart, SkeletonRows, StaleStrip, Table, TBody, Td, Th, THead, ToggleChips, Tooltip, Tr, type BubblePoint, type Tone } from '../../ui';
import { ChartWorkspace } from '../../ui/chart/ChartWorkspace';
import { useDevices, type Device } from './api';
import { AssetFilters, useAssetPage } from './AssetFilters';
import { multiAgentSegments } from './edgeAgents';
import { MachineConflictBanner, MultiEdgePill } from './EdgeAgentsSection';
import { formatAt } from './format';
import { MiddlewareList } from './MiddlewareList';
import { buildHostResourceBuckets } from './resourceBuckets';
import { ResourcesHeader } from './ResourcesHeader';
import { currentMetrics, DeviceStatus } from './status';

const DeviceDetail = lazyRetry(async () => ({ default: (await import('./DeviceDetail')).DeviceDetail }));
const HostPage = lazyRetry(async () => ({ default: (await import('./HostPage')).HostPage }));
const MiddlewareDetail = lazyRetry(async () => ({ default: (await import('./MiddlewareDetail')).MiddlewareDetail }));

const hostPageSize = 50;
const minDetailWidth = 340;
const maxDetailWidth = 680;
const defaultDetailWidth = 440;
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

const desktopMedia = '(min-width: 768px)';
function subscribeDesktop(onChange: () => void) {
  if (typeof window === 'undefined' || typeof window.matchMedia !== 'function') return () => {};
  const mql = window.matchMedia(desktopMedia);
  mql.addEventListener('change', onChange);
  return () => mql.removeEventListener('change', onChange);
}
function useIsDesktop(): boolean {
  return useSyncExternalStore(
    subscribeDesktop,
    () => (typeof window !== 'undefined' && typeof window.matchMedia === 'function' ? window.matchMedia(desktopMedia).matches : false),
    () => false,
  );
}

function meanMetric(values: (number | null | undefined)[]): number | null {
  const valid = values.filter((v): v is number => v !== null && v !== undefined && Number.isFinite(v));
  if (valid.length === 0) return null;
  return valid.reduce((sum, v) => sum + v, 0) / valid.length;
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
  const isDesktop = useIsDesktop();
  const onlyAbnormal = params.get('health') === 'abnormal';
  const selectedId = Number(params.get('id'));
  const [dismissed, setDismissed] = useState(false);
  const [chartsOpen, setChartsOpen] = useState(false);
  const [detailWidth, setDetailWidth] = useState(defaultDetailWidth);
  const splitRef = useRef<HTMLDivElement>(null);
  const listRef = useRef<HTMLElement>(null);
  const requestedScrollRef = useRef(false);

  const items = devices.data?.items;
  const { nameCounts, hasConflict, clusterSummary } = useMemo(() => {
    const nameCounts = new Map<string, number>();
    let hasConflict = false;
    let onlineCount = 0;
    let abnormalCount = 0;
    let edgeOnline = 0;
    const cpus: (number | null)[] = [];
    const mems: (number | null)[] = [];
    const disks: (number | null)[] = [];
    for (const item of items ?? []) {
      nameCounts.set(item.name, (nameCounts.get(item.name) ?? 0) + 1);
      hasConflict ||= item.machine_conflict;
      if (item.status === 'online') onlineCount += 1;
      if (item.health !== 'ok') abnormalCount += 1;
      if (item.agents?.some(a => a.status === 'online') || item.status === 'online') edgeOnline += 1;
      const m = currentMetrics(item);
      if (m) {
        cpus.push(m.cpu_percent);
        mems.push(m.memory_percent);
        disks.push(m.disk_percent);
      }
    }
    return {
      nameCounts,
      hasConflict,
      clusterSummary: {
        total: items?.length ?? 0,
        online: onlineCount,
        abnormal: abnormalCount,
        edgeOnline,
        avgCpu: meanMetric(cpus),
        avgMem: meanMetric(mems),
        avgDisk: meanMetric(disks),
      },
    };
  }, [items]);
  const resourceDist = useMemo(() => buildHostResourceBuckets(items ?? []), [items]);
  const resourceStackedSeries = useMemo(() => [
    { name: t('overview.buckets.lt50'), tone: 'ok' as const },
    { name: t('overview.buckets.mid'), tone: 'info' as const },
    { name: t('overview.buckets.warn'), tone: 'warn' as const },
    { name: t('overview.buckets.high'), tone: 'bad' as const },
  ], [t]);
  const resourceBarItems = useMemo(() => [
    {
      key: 'cpu',
      label: t('columns.cpu'),
      values: [resourceDist.cpu.lt50, resourceDist.cpu.mid, resourceDist.cpu.warn, resourceDist.cpu.high],
    },
    {
      key: 'memory',
      label: t('columns.memory'),
      values: [resourceDist.memory.lt50, resourceDist.memory.mid, resourceDist.memory.warn, resourceDist.memory.high],
    },
    {
      key: 'disk',
      label: t('columns.disk'),
      values: [resourceDist.disk.lt50, resourceDist.disk.mid, resourceDist.disk.warn, resourceDist.disk.high],
    },
  ], [resourceDist, t]);
  const { quadrantPoints, missingQuadrantCount } = useMemo(() => {
    const pts: BubblePoint[] = [];
    let missing = 0;
    for (const device of items ?? []) {
      const m = currentMetrics(device);
      const cpu = m?.cpu_percent;
      const mem = m?.memory_percent;
      if (cpu === null || cpu === undefined || !Number.isFinite(cpu) || mem === null || mem === undefined || !Number.isFinite(mem)) {
        missing += 1;
        continue;
      }
      const disk = m?.disk_percent;
      const hasDisk = disk !== null && disk !== undefined && Number.isFinite(disk);
      const maxReading = Math.max(cpu, mem, hasDisk ? disk : 0);
      const tone: Tone = maxReading >= 90 ? 'bad' : maxReading >= 75 ? 'warn' : 'ok';
      pts.push({
        key: String(device.id),
        label: device.name,
        x: cpu,
        y: mem,
        size: hasDisk ? Math.max(6, disk) : 6,
        tone,
        detail: `${t('columns.disk')}: ${hasDisk ? formatPercent(disk, 'percent') : '—'}`,
      });
    }
    return { quadrantPoints: pts, missingQuadrantCount: missing };
  }, [items, t]);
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
  const autoSelected = isDesktop && !selectedId && !dismissed && filtered.length > 0
    ? (filtered.find(device => device.health !== 'ok') ?? filtered[0])
    : undefined;
  const selected = selectedId ? filtered.find(device => device.id === selectedId) : autoSelected;
  const sideSplit = isDesktop && Boolean(selected);

  const startResize = (event: React.PointerEvent<HTMLDivElement>) => {
    const container = splitRef.current;
    if (!container) return;
    event.preventDefault();
    const handle = event.currentTarget;
    handle.setPointerCapture(event.pointerId);
    const onMove = (moveEvent: PointerEvent) => {
      const rect = container.getBoundingClientRect();
      const maxAllowed = Math.min(maxDetailWidth, Math.max(minDetailWidth, rect.width - 360));
      const next = Math.round(Math.max(minDetailWidth, Math.min(maxAllowed, rect.right - moveEvent.clientX)));
      setDetailWidth(next);
    };
    const onUp = () => {
      handle.removeEventListener('pointermove', onMove);
      handle.removeEventListener('pointerup', onUp);
      handle.removeEventListener('pointercancel', onUp);
      handle.removeEventListener('lostpointercapture', onUp);
    };
    handle.addEventListener('pointermove', onMove);
    handle.addEventListener('pointerup', onUp);
    handle.addEventListener('pointercancel', onUp);
    handle.addEventListener('lostpointercapture', onUp);
  };

  const nudgeResize = (event: React.KeyboardEvent<HTMLDivElement>) => {
    if (event.key === 'ArrowLeft') {
      event.preventDefault();
      setDetailWidth(prev => Math.min(maxDetailWidth, prev + 24));
    } else if (event.key === 'ArrowRight') {
      event.preventDefault();
      setDetailWidth(prev => Math.max(minDetailWidth, prev - 24));
    }
  };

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
      setDismissed(true);
      select(null);
      return;
    }
    setDismissed(false);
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
    const targetId = selected?.id ?? selectedId;
    setDismissed(true);
    select(null);
    listRef.current?.querySelector<HTMLElement>(`[data-asset-row="${targetId}"] button`)?.focus();
  };
  const enroll = () => navigate('/settings/edge');
  const isEmpty = Boolean(devices.data && !items?.length);
  const showFilters = !isEmpty && !(devices.isError && !devices.data);

  return (
    <PinnedPage scroll="none" scrollKey={`${currentPage}:${query}:${onlyAbnormal}`} header={<>
      <ResourcesHeader hideEnroll={isEmpty} hosts={devices.data?.total} now={devices.data?.now} onRefresh={() => void devices.refetch()} refreshing={devices.isFetching} />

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
          >
            {!isAdmin ? t('edge.adminOnly') : undefined}
          </EmptyState>
        </Panel>
      )}
      {devices.data && !isEmpty && hasConflict && <div className="shrink-0"><MachineConflictBanner /></div>}
      {devices.data && !isEmpty && (
        <div className="flex min-h-0 flex-1 flex-col gap-3 md:overflow-hidden">
          <section aria-label={t('overview.label')} className="shrink-0 rounded-[var(--radius-panel)] border border-line bg-panel px-3.5 py-2 text-xs text-muted">
            <div className="flex flex-wrap items-center gap-x-5 gap-y-1.5">
              <span className="inline-flex items-center gap-1.5 font-medium text-fg tabular-nums">
                <span aria-hidden className={`size-1.5 rounded-full ${clusterSummary.abnormal > 0 ? 'bg-warn' : 'bg-ok'}`} />
                {t('overview.hostsOnline', { online: formatNumber(clusterSummary.online), total: formatNumber(clusterSummary.total) })}
              </span>
              {clusterSummary.abnormal > 0 && (
                <button
                  type="button"
                  onClick={() => setOnlyAbnormal(!onlyAbnormal)}
                  className="inline-flex items-center gap-1 font-medium text-warn hover:underline tabular-nums"
                >
                  {t('overview.abnormal', { count: clusterSummary.abnormal })}
                </button>
              )}
              <span className="tabular-nums">{t('overview.avgCpu')} <b className="font-medium text-fg">{formatPercent(clusterSummary.avgCpu, 'percent')}</b></span>
              <span className="tabular-nums">{t('overview.avgMemory')} <b className="font-medium text-fg">{formatPercent(clusterSummary.avgMem, 'percent')}</b></span>
              <span className="tabular-nums">{t('overview.avgDisk')} <b className="font-medium text-fg">{formatPercent(clusterSummary.avgDisk, 'percent')}</b></span>
              <span className="ml-auto flex items-center gap-3 tabular-nums">
                <span>{t('overview.edgeOnline', { online: formatNumber(clusterSummary.edgeOnline), total: formatNumber(clusterSummary.total) })}</span>
                {(resourceDist.hasAny || quadrantPoints.length > 0) && (
                  <Button size="sm" variant="ghost" aria-expanded={chartsOpen} onClick={() => setChartsOpen(v => !v)}>
                    <BarChart3 size={14} aria-hidden />
                    <span>{t('overview.chartsToggle')}</span>
                    {chartsOpen ? <ChevronUp size={14} aria-hidden /> : <ChevronDown size={14} aria-hidden />}
                  </Button>
                )}
              </span>
            </div>
            {chartsOpen && (resourceDist.hasAny || quadrantPoints.length > 0) && (
              <div className={`mt-2.5 grid max-h-[42vh] gap-4 overflow-y-auto border-t border-panel-2 pt-3 ${resourceDist.hasAny && quadrantPoints.length > 0 ? 'lg:grid-cols-[minmax(0,1fr)_minmax(0,1.25fr)]' : 'grid-cols-1'}`}>
                {resourceDist.hasAny && (
                  <HorizontalBarChart
                    sourceKey="devices-resource-buckets"
                    title={t('overview.resourceDist')}
                    ariaLabel={t('overview.resourceDist')}
                    items={resourceBarItems}
                    stackedSeries={resourceStackedSeries}
                    height={176}
                    onItemClick={() => setOnlyAbnormal(!onlyAbnormal)}
                  />
                )}
                {quadrantPoints.length > 0 && (
                  <div className="min-w-0">
                    <ChartWorkspace scope="devices-hosts">
                      <QuadrantScatterChart
                        sourceKey="devices-host-quadrant"
                        title={t('overview.quadrantTitle')}
                        ariaLabel={t('overview.quadrantTitle')}
                        hint={t('overview.quadrantHint')}
                        points={quadrantPoints}
                        xName={`${t('columns.cpu')} %`}
                        yName={`${t('columns.memory')} %`}
                        xThreshold={75}
                        yThreshold={75}
                        xThresholdLabel={t('overview.quadrantThreshold75')}
                        yThresholdLabel={t('overview.quadrantThreshold75')}
                        xFormat={v => formatPercent(v, 'percent')}
                        yFormat={v => formatPercent(v, 'percent')}
                        quadrantLabels={{
                          topLeft: t('overview.quadrantTopLeft'),
                          topRight: t('overview.quadrantTopRight'),
                          bottomLeft: t('overview.quadrantBottomLeft'),
                          bottomRight: t('overview.quadrantBottomRight'),
                        }}
                        height={196}
                        onPointClick={key => pick(Number(key))}
                      />
                    </ChartWorkspace>
                    {missingQuadrantCount > 0 && (
                      <p className="mt-1 text-[11px] tabular-nums text-dim">
                        {t('overview.missingMetrics', { count: missingQuadrantCount })}
                      </p>
                    )}
                  </div>
                )}
              </div>
            )}
          </section>
          <div
            ref={splitRef}
            className={sideSplit
              ? 'flex min-h-0 flex-1 flex-col gap-3 md:flex-row md:gap-0 md:overflow-hidden'
              : 'flex min-h-0 flex-1 flex-col gap-3 md:overflow-hidden'}
          >
            <section
              ref={listRef}
              aria-label={t('list.regionLabel')}
              className={`ui-list ui-list-scroll @container flex min-h-0 min-w-0 flex-col overflow-x-auto md:max-h-full md:overflow-auto ${sideSplit ? 'flex-1 self-start' : 'flex-initial'}`}
            >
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
                                    <span tabIndex={0} data-row-tooltip="" aria-label={t('edgeAgents.machineConflict')} className="inline-flex shrink-0 rounded-sm text-warn outline-offset-2">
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
            {sideSplit && (
              <div
                role="separator"
                aria-orientation="vertical"
                aria-label={t('overview.resizePane')}
                aria-valuemin={minDetailWidth}
                aria-valuemax={maxDetailWidth}
                aria-valuenow={detailWidth}
                tabIndex={0}
                onPointerDown={startResize}
                onKeyDown={nudgeResize}
                className="group hidden w-4 shrink-0 cursor-col-resize select-none items-center justify-center rounded-sm outline-offset-2 focus-visible:outline-2 focus-visible:outline-accent-fg md:flex"
              >
                <span aria-hidden className="motion-fast flex h-full w-px items-center justify-center bg-transparent transition-colors group-hover:bg-line group-focus-visible:bg-line">
                  <span className="motion-fast h-10 w-1 rounded-full bg-line-strong transition-colors group-hover:bg-muted group-focus-visible:bg-accent-fg" />
                </span>
              </div>
            )}
            {selected && (
              <div
                className={sideSplit ? 'flex min-h-0 min-w-0 shrink-0 flex-col md:h-full' : 'w-full'}
                style={sideSplit ? { width: detailWidth } : undefined}
              >
                <Suspense fallback={<div className="h-full w-full"><SkeletonRows rows={4} /></div>}>
                  <DeviceDetail key={selected.id} ref={showDetail} device={selected} now={devices.data.now} timezone={timezone} isAdmin={isAdmin} layout={sideSplit ? 'side' : 'wide'} onClose={closeDetail} onRemoved={() => { setDismissed(false); select(null); }} />
                </Suspense>
              </div>
            )}
          </div>
        </div>
      )}
    </PinnedPage>
  );
}
