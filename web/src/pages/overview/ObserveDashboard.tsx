import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { ChevronRight } from 'lucide-react';
import { useId, useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate } from 'react-router';
import type { NavCountEntry } from '../../app/navApi';
import { api } from '../../lib/api';
import { formatDuration } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Ago, gridRow, LegendItem, StatusDot, StatusPill, TagCell, Tooltip, type ChartSegment, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { OverviewPanel } from './OverviewPanel';
import { useHomeIncidents, type ActiveIncident, type Change, type HomeIncidents } from '../home/api';
import { CardSummary, panelLink, useAuditActionName } from '../home/parts';
import { incidentDuration, incidentTitle, SeverityBadge } from '../incidents/parts';
import type { Severity } from '../incidents/api';
import { defaultRangeSeconds, formatDuration as formatLatency, formatPercent, useTimeRange } from '../telemetry/common';
import { fetchServices, type ServiceStatus, type ServiceSummary } from '../telemetry/servicesApi';
import { type GraphQuery, type Layer, type NodeStatus, type TopoEdge, type TopoNode } from '../topology/api';
import { goneState, layerOrder, severity as topoSeverity } from '../topology/labels';
import { layerTierTone, tierTokens } from '../topology/map/visual';

const serviceStatusRank: Record<ServiceStatus, number> = {
  down: 0,
  degraded: 1,
  unknown: 2,
  ok: 3,
  idle: 4,
};

const serviceStatusTone: Record<ServiceStatus, Tone> = {
  ok: 'ok',
  degraded: 'warn',
  down: 'bad',
  idle: 'neutral',
  unknown: 'neutral',
};

const sparkColors: Partial<Record<ServiceStatus, string>> = {
  down: 'stroke-bad',
  degraded: 'stroke-warn',
  unknown: 'stroke-line-strong',
  idle: 'stroke-line-strong',
};

const maxServicesShown = 30;
const maxNodesPerLayer = 3;
const emptyGraphQuery: GraphQuery = {};
const observeChangePrefixes = ['topology.', 'datasource.', 'alertrule.'];

function identityKey(name: string, namespace: string, environment: string): string {
  return JSON.stringify([environment, namespace, name]);
}

function miniTrendPath(trend: [number, number][]): string {
  const width = 64;
  const top = 2;
  const base = 18;
  const peak = Math.max(...trend.map(point => point[1]), 0.05);
  const y = (value: number) => (base - (value / peak) * (base - top)).toFixed(1);
  if (trend.length === 1) return `M0 ${y(trend[0][1])}H${width}`;
  return trend
    .map(([, value], index) => `${index === 0 ? 'M' : 'L'}${((index / (trend.length - 1)) * width).toFixed(1)} ${y(value)}`)
    .join('');
}

function MiniSparkline({ service }: { service: ServiceSummary }) {
  if (service.trend.length === 0) return <span className="text-dim">—</span>;
  return (
    <svg aria-hidden width="64" height="20" viewBox="0 0 64 20" fill="none" className="shrink-0">
      <path d="M0 18h64" className="stroke-line" />
      <path
        d={miniTrendPath(service.trend)}
        className={sparkColors[service.status] ?? 'stroke-ok'}
        strokeWidth="1.5"
        strokeLinejoin="round"
      />
    </svg>
  );
}

function ServicesHealthPanel({
  items,
  total,
  loading,
  error,
  onRetry,
  partial,
  pageByIdentity,
}: {
  items: ServiceSummary[];
  total: number;
  loading: boolean;
  error?: boolean;
  onRetry?: () => void;
  partial: boolean;
  pageByIdentity: Map<string, number>;
}) {
  const { t } = useTranslation(['common', 'telemetry']);

  const sorted = [...items]
    .sort((a, b) => {
      const rankDiff = serviceStatusRank[a.status] - serviceStatusRank[b.status];
      if (rankDiff !== 0) return rankDiff;
      const errDiff = (b.error_rate ?? -1) - (a.error_rate ?? -1);
      if (errDiff !== 0) return errDiff;
      return (b.rps ?? -1) - (a.rps ?? -1);
    })
    .slice(0, maxServicesShown);

  const abnormalCount = items.filter(item => item.status === 'down' || item.status === 'degraded').length;
  const okCount = sorted.filter(item => item.status === 'ok').length;
  const shownAbnormal = sorted.filter(item => item.status === 'down' || item.status === 'degraded').length;
  const otherCount = Math.max(0, sorted.length - okCount - shownAbnormal);

  return (
    <OverviewPanel
      loading={loading}
      error={error}
      empty={items.length === 0}
      onRetry={onRetry}
      partial={partial}
      title={t('common:overview.dashboard.servicesTitle')}
      count={total}
      action={
        <span className="flex flex-wrap items-center gap-x-3 gap-y-1">
          {abnormalCount > 0 && (
            <Link to="/services?status=abnormal" className={cx(panelLink, 'inline-flex items-center gap-1 whitespace-nowrap text-bad hover:opacity-80')}>
              <StatusDot tone="bad" size="xs" />
              <span>{t('common:overview.dashboard.abnormalServices')}</span>
            </Link>
          )}
          <Link to="/services" className={cx(panelLink, 'inline-flex items-center gap-0.5 whitespace-nowrap')}>
            <span>{t('common:overview.dashboard.allServices')}</span>
            <ChevronRight size={13} aria-hidden />
          </Link>
        </span>
      }
    >
      <ul className="grid grid-cols-[minmax(0,1fr)_auto] gap-x-3 @[520px]:grid-cols-[minmax(0,1fr)_auto_64px_auto_auto]">
        <li aria-hidden className={cx(gridRow, 'overview-table-head hidden border-b border-line py-2 text-xs font-medium text-muted @[520px]:grid')}>
          <span>{t('common:overview.dashboard.serviceCol')}</span>
          <span className="text-center">{t('common:overview.dashboard.statusCol')}</span>
          <span className="text-center">{t('common:overview.dashboard.trendCol')}</span>
          <span className="text-right">{t('common:overview.dashboard.errorRate')}</span>
          <span className="text-right">{t('common:overview.dashboard.latencyP99')}</span>
        </li>
        {sorted.map((service, index) => {
          const nodeId = pageByIdentity.get(identityKey(service.name, service.namespace, service.environment));
          const to = nodeId ? `/services/${nodeId}` : service.status === 'down' || service.status === 'degraded' ? '/services?status=abnormal' : '/services';
          const meta = [service.namespace, service.environment].filter(Boolean).join(' · ');
          const errClass =
            service.status === 'down'
              ? 'font-semibold text-bad'
              : service.status === 'degraded'
                ? 'font-semibold text-warn'
                : 'text-muted';
          return (
            <li key={identityKey(service.name, service.namespace, service.environment)} className={cx(gridRow, index > 0 && 'border-t border-panel-2')}>
              <Link
                to={to}
                data-quiet-focus
                className={cx(gridRow, 'overview-row')}
              >
                <span className="min-w-0">
                  <span className="block truncate font-mono text-[13px] font-medium text-fg">{service.name}</span>
                  {meta && <span className="block truncate text-xs text-dim">{meta}</span>}
                </span>

                <TagCell>
                  <StatusPill tone={serviceStatusTone[service.status]}>
                    {t(`telemetry:services.status.${service.status}`)}
                  </StatusPill>
                </TagCell>

                <span className="hidden @[520px]:flex @[520px]:justify-center">
                  <MiniSparkline service={service} />
                </span>

                <span className="col-span-2 flex items-center justify-between gap-3 text-xs tabular-nums @[520px]:contents">
                  <span className={cx('whitespace-nowrap tabular-nums @[520px]:text-right @[520px]:text-[13px]', errClass)}>
                    <span className="mr-1 text-dim @[520px]:hidden">{t('common:overview.dashboard.errorRate')}</span>
                    {service.error_rate !== null ? formatPercent(service.error_rate) : '—'}
                  </span>
                  <span className="whitespace-nowrap tabular-nums text-muted @[520px]:text-right">
                    <span className="mr-1 text-dim @[520px]:hidden">{t('common:overview.dashboard.latencyP99')}</span>
                    {service.p99_seconds !== null ? formatLatency(service.p99_seconds * 1000) : '—'}
                  </span>
                </span>
              </Link>
            </li>
          );
        })}
      </ul>
      {total > sorted.length ? (
        <CardSummary>
          <span className="tabular-nums">{t('common:overview.dashboard.listTruncated', { shown: sorted.length, total })}</span>
        </CardSummary>
      ) : sorted.length <= 5 ? (
        <CardSummary>
          <span className="tabular-nums">{t('common:overview.dashboard.servicesSummary', { ok: okCount, abnormal: shownAbnormal, other: otherCount })}</span>
        </CardSummary>
      ) : null}
    </OverviewPanel>
  );
}

const layerChipKey: Record<Layer, string> = {
  application: 'app',
  service: 'svc',
  workload: 'kube',
  middleware: 'mw',
  device: 'dev',
  network: 'net',
};

function nodeStatusColor(status: NodeStatus): string {
  if (status === 'bad') return 'var(--color-bad)';
  if (status === 'warn') return 'var(--color-warn)';
  if (status === 'ok') return 'var(--color-ok)';
  return 'var(--color-line-strong)';
}

// Count CJK and full-width glyphs as 2 ASCII units so SVG node labels fit their pills.
const wideCharRe = /[\u1100-\u115f\u2e80-\u9fff\uac00-\ud7a3\uf900-\ufaff\ufe10-\ufe6f\uff00-\uff60\uffe0-\uffe6]/;

function charUnits(ch: string): number {
  return wideCharRe.test(ch) ? 2 : 1;
}

function truncateLabel(text: string, maxUnits: number): string {
  let total = 0;
  for (const ch of text) total += charUnits(ch);
  if (total <= maxUnits) return text;
  const limit = Math.max(1, maxUnits - 1);
  let used = 0;
  let out = '';
  for (const ch of text) {
    const w = charUnits(ch);
    if (used + w > limit) break;
    out += ch;
    used += w;
  }
  return `${out}…`;
}

interface TopologyLayout {
  svgWidth: number;
  svgHeight: number;
  rowHeight: number;
  totalNodes: number;
  totalEdges: number;
  layerRows: {
    layer: Layer;
    total: number;
    abnormal: number;
    overflow: number;
    y: number;
    items: { x: number; y: number; w: number; h: number; node: TopoNode }[];
    overflowPos: { x: number; y: number; w: number; h: number } | null;
  }[];
  drawnEdges: { id: string; d: string; tone: 'bad' | 'warn' | 'normal' }[];
}

function buildTopologyLayout(rawNodes: TopoNode[], rawEdges: TopoEdge[]): TopologyLayout | null {
  const visibleNodes = rawNodes.filter(node => !goneState(node.presence?.state));
  if (visibleNodes.length === 0) return null;

  const visibleIds = new Set(visibleNodes.map(node => node.id));
  const visibleEdges = rawEdges.filter(
    edge => !goneState(edge.presence?.state) && visibleIds.has(edge.from) && visibleIds.has(edge.to),
  );

  const degree = new Map<number, number>();
  for (const edge of visibleEdges) {
    degree.set(edge.from, (degree.get(edge.from) ?? 0) + 1);
    degree.set(edge.to, (degree.get(edge.to) ?? 0) + 1);
  }

  const byLayer = new Map<Layer, TopoNode[]>();
  for (const node of visibleNodes) {
    const list = byLayer.get(node.layer);
    if (list) list.push(node);
    else byLayer.set(node.layer, [node]);
  }

  const layers = layerOrder
    .filter(layer => (byLayer.get(layer)?.length ?? 0) > 0)
    .map(layer => {
      const all = [...(byLayer.get(layer) ?? [])].sort((a, b) => {
        const sev = topoSeverity[b.status] - topoSeverity[a.status];
        if (sev !== 0) return sev;
        const deg = (degree.get(b.id) ?? 0) - (degree.get(a.id) ?? 0);
        if (deg !== 0) return deg;
        return a.name.localeCompare(b.name);
      });
      const shown = all.slice(0, maxNodesPerLayer);
      const abnormal = all.filter(n => n.status === 'bad' || n.status === 'warn').length;
      return { layer, total: all.length, abnormal, overflow: Math.max(0, all.length - shown.length), nodes: shown };
    });

  const svgWidth = 520;
  const labelCol = 88;
  const rowHeight = 52;
  const topPad = 10;
  const rightPad = 12;
  const usableW = svgWidth - labelCol - rightPad;

  const nodePositions = new Map<number, { x: number; y: number; w: number; h: number; node: TopoNode }>();
  const layerRows = layers.map((entry, rowIdx) => {
    const y = topPad + rowIdx * rowHeight;
    const slots = entry.nodes.length + (entry.overflow > 0 ? 1 : 0);
    const gap = 8;
    const pillW = Math.min(124, Math.max(82, (usableW - gap * Math.max(0, slots - 1)) / Math.max(1, slots)));
    const pillH = 26;
    const items = entry.nodes.map((node, colIdx) => {
      const x = labelCol + colIdx * (pillW + gap);
      const pos = { x, y: y + (rowHeight - pillH) / 2, w: pillW, h: pillH, node };
      nodePositions.set(node.id, pos);
      return pos;
    });
    const overflowPos =
      entry.overflow > 0
        ? { x: labelCol + entry.nodes.length * (pillW + gap), y: y + (rowHeight - pillH) / 2, w: Math.min(44, pillW), h: pillH }
        : null;
    return { layer: entry.layer, total: entry.total, abnormal: entry.abnormal, overflow: entry.overflow, y, items, overflowPos };
  });

  const drawnEdges = visibleEdges
    .map(edge => {
      const from = nodePositions.get(edge.from);
      const to = nodePositions.get(edge.to);
      if (!from || !to) return null;
      const x1 = from.x + from.w / 2;
      const y1 = from.y + from.h / 2;
      const x2 = to.x + to.w / 2;
      const y2 = to.y + to.h / 2;
      const sameRow = Math.abs(y1 - y2) < 4;
      const d = sameRow
        ? `M${x1} ${y1} Q${(x1 + x2) / 2} ${y1 - 16} ${x2} ${y2}`
        : `M${x1} ${y1} C${x1} ${(y1 + y2) / 2}, ${x2} ${(y1 + y2) / 2}, ${x2} ${y2}`;
      const tone: 'bad' | 'warn' | 'normal' =
        from.node.status === 'bad' || to.node.status === 'bad'
          ? 'bad'
          : from.node.status === 'warn' || to.node.status === 'warn'
            ? 'warn'
            : 'normal';
      return { id: edge.id, d, tone };
    })
    .filter((item): item is NonNullable<typeof item> => item !== null)
    .slice(0, 48);

  const svgHeight = topPad * 2 + layers.length * rowHeight;
  return { svgWidth, svgHeight, rowHeight, layerRows, drawnEdges, totalNodes: visibleNodes.length, totalEdges: visibleEdges.length };
}

function MiniTopologyPanel({
  layout,
  loading,
  error,
  onRetry,
}: {
  layout: TopologyLayout | null;
  loading: boolean;
  error?: boolean;
  onRetry?: () => void;
}) {
  const { t } = useTranslation(['common', 'topology']);
  const navigate = useNavigate();
  const clipPrefix = useId().replace(/:/g, '');

  return (
    <OverviewPanel
      loading={loading}
      error={error}
      empty={!layout}
      onRetry={onRetry}
      title={t('common:overview.dashboard.topologyTitle')}
      action={
        <span className="flex flex-wrap items-center gap-x-3 gap-y-1">
          {layout && (
            <span className="hidden text-xs tabular-nums text-dim @[380px]:inline">
              {t('common:overview.dashboard.topologyCounts', { nodes: layout.totalNodes, edges: layout.totalEdges })}
            </span>
          )}
          <Link to="/topology" className={cx(panelLink, 'inline-flex items-center gap-0.5 whitespace-nowrap')}>
            <span>{t('common:overview.dashboard.openTopology')}</span>
            <ChevronRight size={13} aria-hidden />
          </Link>
        </span>
      }
    >
      {layout && (
        <div className="flex flex-1 flex-col justify-between px-3 pb-2.5 pt-2">
          <div className="overview-topology my-auto">
            <svg
              role="group"
              aria-label={t('common:overview.dashboard.topologyTitle')}
              viewBox={`0 0 ${layout.svgWidth} ${layout.svgHeight}`}
              className="mx-auto block h-auto max-h-[280px] w-full max-w-[620px] select-none"
            >
              <defs>
                {layout.layerRows.flatMap(row =>
                  row.items.map(({ x, y, w, h, node }) => (
                    <clipPath key={node.id} id={`${clipPrefix}-${node.id}`}>
                      <rect x={x + 16} y={y} width={Math.max(0, w - 21)} height={h} />
                    </clipPath>
                  )),
                )}
              </defs>
              {layout.layerRows.map((row, idx) => {
                const colors = tierTokens(layerTierTone(row.layer));
                return (
                  <g key={row.layer}>
                    {idx > 0 && (
                      <line
                        x1={0}
                        y1={row.y}
                        x2={layout.svgWidth}
                        y2={row.y}
                        stroke="var(--color-panel-2)"
                        strokeWidth="1"
                      />
                    )}
                    <rect x={4} y={row.y + 14} width={3} height={layout.rowHeight - 28} rx={1.5} fill={colors.line} />
                    <text
                      x={13}
                      y={row.y + layout.rowHeight / 2 + 4}
                      fill={colors.fg}
                      fontSize="12"
                      fontWeight="500"
                    >
                      {t(`topology:chip.${layerChipKey[row.layer]}`)}
                    </text>
                  </g>
                );
              })}

              {layout.drawnEdges.map(edge => (
                <path
                  key={edge.id}
                  d={edge.d}
                  fill="none"
                  stroke={
                    edge.tone === 'bad'
                      ? 'var(--color-bad)'
                      : edge.tone === 'warn'
                        ? 'var(--color-warn)'
                        : 'var(--color-topo-flow)'
                  }
                  strokeOpacity={edge.tone === 'normal' ? 0.45 : 0.75}
                  strokeWidth={edge.tone === 'normal' ? 1.15 : 1.5}
                />
              ))}

              {layout.layerRows.flatMap(row => [
                ...row.items.map(({ x, y, w, h, node }) => {
                  const bad = node.status === 'bad';
                  const warn = node.status === 'warn';
                  const fill = bad ? 'var(--color-bad-soft)' : warn ? 'var(--color-warn-soft)' : 'var(--color-topo-card)';
                  const stroke = bad ? 'var(--color-bad)' : warn ? 'var(--color-warn)' : 'var(--color-topo-card-line)';
                  const maxUnits = Math.max(4, Math.floor((w - 23) / 7.2));
                  return (
                    <g
                      key={node.id}
                      role="link"
                      tabIndex={0}
                      aria-label={node.name}
                      onClick={() => navigate(`/topology?node=${node.id}`)}
                      onKeyDown={event => {
                        if (event.key === 'Enter' || event.key === ' ') {
                          event.preventDefault();
                          navigate(`/topology?node=${node.id}`);
                        }
                      }}
                      className="cursor-pointer outline-none focus-visible:[&_rect]:stroke-accent-fg"
                    >
                      <title>{node.name}</title>
                      <rect x={x} y={y} width={w} height={h} rx={7} fill={fill} stroke={stroke} strokeWidth={1.1} />
                      <circle cx={x + 10} cy={y + h / 2} r={3} fill={nodeStatusColor(node.status)} />
                      <text
                        x={x + 17}
                        y={y + h / 2 + 3.5}
                        fill="var(--color-fg)"
                        fontSize="12"
                        fontFamily="var(--font-mono)"
                        clipPath={`url(#${clipPrefix}-${node.id})`}
                      >
                        {truncateLabel(node.name, maxUnits)}
                      </text>
                    </g>
                  );
                }),
                row.overflowPos && (
                  <g
                    key={`${row.layer}-more`}
                    role="link"
                    tabIndex={0}
                    aria-label={t('common:overview.dashboard.openTopology')}
                    onClick={() => navigate('/topology')}
                    onKeyDown={event => {
                      if (event.key === 'Enter' || event.key === ' ') {
                        event.preventDefault();
                        navigate('/topology');
                      }
                    }}
                    className="cursor-pointer outline-none focus-visible:[&_rect]:stroke-accent-fg"
                  >
                    <rect
                      x={row.overflowPos.x}
                      y={row.overflowPos.y}
                      width={row.overflowPos.w}
                      height={row.overflowPos.h}
                      rx={7}
                      fill="var(--color-panel-2)"
                      stroke="var(--color-line)"
                      strokeWidth={1}
                    />
                    <text
                      x={row.overflowPos.x + row.overflowPos.w / 2}
                      y={row.overflowPos.y + row.overflowPos.h / 2 + 3.5}
                      textAnchor="middle"
                      fill="var(--color-muted)"
                      fontSize="12"
                      fontWeight="600"
                    >
                      {t('common:overview.dashboard.topologyMore', { count: row.overflow })}
                    </text>
                  </g>
                ),
              ])}
            </svg>
          </div>

          <div className="mt-2 flex flex-wrap items-center gap-x-3 gap-y-1 border-t border-panel-2 px-1 pt-2 text-xs text-dim">
            {layout.layerRows.map(row => {
              const colors = tierTokens(layerTierTone(row.layer));
              return (
                <span key={row.layer} className="inline-flex items-center gap-1.5">
                  <span
                    aria-hidden
                    className="size-2 shrink-0 rounded-[2.5px] border-[1.5px]"
                    style={{ borderColor: colors.fg, backgroundColor: colors.soft }}
                  />
                  <span className="text-muted">{t(`topology:chip.${layerChipKey[row.layer]}`)}</span>
                  <span className="tabular-nums">{row.total}</span>
                  {row.abnormal > 0 && <span className="font-semibold tabular-nums text-bad">({row.abnormal})</span>}
                </span>
              );
            })}
          </div>
        </div>
      )}
    </OverviewPanel>
  );
}

const severities: Severity[] = ['P1', 'P2', 'P3', 'P4'];
// P1 and P2 share red, told apart by strength, as the severity badges do.
const severityInk: Record<Severity, string> = {
  P1: 'var(--color-bad)',
  P2: 'color-mix(in srgb, var(--color-bad) 55%, var(--color-panel))',
  P3: 'var(--color-warn)',
  P4: 'var(--color-line-strong)',
};

function ObserveActivityPanel({
  activeIncidents,
  total,
  bySeverity,
  loading,
  observeChanges,
  error,
  onRetry,
}: {
  activeIncidents: ActiveIncident[];
  total: number;
  bySeverity: HomeIncidents['by_severity'];
  loading: boolean;
  observeChanges: Change[];
  error?: boolean;
  onRetry?: () => void;
}) {
  const { t } = useTranslation(['common', 'home']);
  const { t: ti } = useTranslation('incidents');
  const timezone = useTimezone();
  const auditActionName = useAuditActionName();

  const severitySegments: ChartSegment[] = severities.map(severity => ({
    value: bySeverity[severity] ?? 0,
    color: severityInk[severity],
    label: severity,
  }));

  return (
    <OverviewPanel
      loading={loading}
      error={error}
      empty={activeIncidents.length === 0 && observeChanges.length === 0}
      onRetry={onRetry}
      title={t('common:overview.dashboard.activeIncidents')}
      count={total}
      action={
        <Link to="/incidents" className={cx(panelLink, 'inline-flex items-center gap-0.5 whitespace-nowrap')}>
          <span>{t('home:incidents.all')}</span>
          <ChevronRight size={13} aria-hidden />
        </Link>
      }
    >
      <div className="flex flex-col">
        {activeIncidents.length > 0 ? (
          <div>
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1 border-b border-panel-2 px-4 py-2.5">
              {severitySegments.filter(segment => segment.value > 0).map(segment => <LegendItem key={segment.label} segment={segment} />)}
              {total > activeIncidents.length && (
                <span className="ml-auto text-xs tabular-nums text-muted">
                  {t('common:overview.dashboard.listTruncated', { shown: activeIncidents.length, total })}
                </span>
              )}
            </div>
            <ul className="grid min-w-0 flex-1 grid-cols-[auto_minmax(0,1fr)_auto] content-start gap-x-2.5 @[480px]:grid-cols-[auto_minmax(0,1fr)_auto_auto]">
              {activeIncidents.map(incident => {
                const title = incidentTitle(incident, ti);
                return (
                  <li key={incident.id} className={cx(gridRow, 'border-t border-panel-2 first:border-t-0')}>
                    <Link
                      to={`/incidents/${incident.id}`}
                      data-quiet-focus
                      className={cx(gridRow, 'overview-row')}
                    >
                      <TagCell>
                        <SeverityBadge severity={incident.severity} />
                      </TagCell>
                      <span className="min-w-0">
                        <Tooltip content={title}>
                          <span className="block truncate font-medium text-fg">{title}</span>
                        </Tooltip>
                        <span className="block truncate font-mono text-xs text-muted @[480px]:hidden">{incident.service}</span>
                      </span>
                      <span className="hidden max-w-[140px] truncate font-mono text-xs text-muted @[480px]:inline">{incident.service}</span>
                      <span className="whitespace-nowrap text-right text-xs tabular-nums text-dim">
                        {formatDuration(incidentDuration(incident))}
                      </span>
                    </Link>
                  </li>
                );
              })}
            </ul>
          </div>
        ) : (
          <p role="status" className="overview-empty">
            {error ? t('common:overview.defaultErrorHint') : loading ? t('common:loading') : t('common:overview.defaultEmptyHint')}
          </p>
        )}

        {observeChanges.length > 0 && (
          <div className="border-t border-panel-2">
            <h3 className="bg-bg/35 px-4 py-2 text-[13px] font-medium text-muted">
              {t('common:overview.dashboard.recentObserveChanges')}
            </h3>
            <ul className="py-1">
              {observeChanges.map(change => {
                const label = auditActionName(change.action) ?? change.action;
                return (
                  <li key={`${change.kind}:${change.id}:${change.action}:${change.at}`} className="flex items-center gap-2.5 px-4 py-1.5 text-xs">
                    <StatusDot tone="neutral" size="xs" />
                    <span className="min-w-0 flex-1 truncate text-muted">
                      {label}
                      {change.subject && <span className="ml-1.5 font-mono text-fg">{change.subject}</span>}
                    </span>
                    <Ago at={change.at} timezone={timezone} className="shrink-0 whitespace-nowrap tabular-nums text-dim" />
                  </li>
                );
              })}
            </ul>
          </div>
        )}
      </div>
    </OverviewPanel>
  );
}

export function ObserveDashboard({
  countItems,
  changes,
}: {
  countItems: Record<string, NavCountEntry>;
  changes: Change[] | null | undefined;
}) {
  // Every namespace the panels below use loads here, in one wait: a panel suspending on its own words can freeze a cold load.
  useTranslation(['common', 'telemetry', 'topology', 'home', 'incidents']);
  const hasServices = countItems.services?.state === 'ok' && (countItems.services.counts?.total ?? 0) > 0;
  const hasTopology = countItems.topology?.state === 'ok' && (countItems.topology.counts?.total ?? 0) > 0;

  const { range } = useTimeRange(defaultRangeSeconds);
  const servicesQuery = useQuery({
    queryKey: ['telemetry', 'services', 'overview', range.start, range.end],
    queryFn: () => fetchServices(range),
    enabled: hasServices,
    staleTime: 30_000,
    retry: false,
    placeholderData: keepPreviousData,
  });
  const entriesQuery = useQuery({
    queryKey: ['assets', 'services'],
    queryFn: () => api<{ items: { id: number; name: string; namespace: string; environment: string }[] | null; total: number }>('/assets/services'),
    enabled: hasServices,
    staleTime: 30_000,
    retry: 1,
  });
  const graphQuery = useQuery({
    queryKey: ['topology', 'graph', emptyGraphQuery],
    queryFn: () => api<{ nodes: TopoNode[] | null; edges: TopoEdge[] | null }>('/topology/graph'),
    enabled: hasTopology,
    refetchInterval: 30_000,
    placeholderData: keepPreviousData,
    retry: 1,
  });
  const incidentsQuery = useHomeIncidents();

  const pageByIdentity = useMemo(
    () => new Map((entriesQuery.data?.items ?? []).map(entry => [identityKey(entry.name, entry.namespace, entry.environment), entry.id])),
    [entriesQuery.data],
  );
  const topoLayout = useMemo(
    () => buildTopologyLayout(graphQuery.data?.nodes ?? [], graphQuery.data?.edges ?? []),
    [graphQuery.data],
  );

  const serviceItems = servicesQuery.data?.items ?? [];
  const incidents = incidentsQuery.data;
  const activeIncidents = incidents?.state === 'ok' ? (incidents.items ?? []).slice(0, 4) : [];
  const observeChanges = (changes ?? [])
    .filter(change => observeChangePrefixes.some(prefix => change.action.startsWith(prefix)))
    .slice(0, 4);
  const activityError = incidentsQuery.isError || incidents?.state === 'error' || incidents?.stale;

  return (
    <div className="overview-grid overview-observe">
      {hasServices && (
        <ServicesHealthPanel
          items={serviceItems}
          total={servicesQuery.data?.total ?? serviceItems.length}
          loading={servicesQuery.isPending}
          error={servicesQuery.isError}
          partial={entriesQuery.isError || Boolean(servicesQuery.data?.warnings.length)}
          onRetry={() => void servicesQuery.refetch()}
          pageByIdentity={pageByIdentity}
        />
      )}
      <ObserveActivityPanel
        activeIncidents={activeIncidents}
        observeChanges={observeChanges}
        total={incidents?.state === 'ok' ? incidents.total : 0}
        bySeverity={incidents?.by_severity ?? {}}
        loading={incidentsQuery.isPending}
        error={activityError}
        onRetry={() => void incidentsQuery.refetch()}
      />
      {hasTopology && (
        <MiniTopologyPanel
          layout={topoLayout}
          loading={graphQuery.isPending}
          error={graphQuery.isError}
          onRetry={() => void graphQuery.refetch()}
        />
      )}
    </div>
  );
}
