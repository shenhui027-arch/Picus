import { createContext, memo, useCallback, useContext, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type CSSProperties, type KeyboardEvent, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import type { TFunction } from 'i18next';
import {
  Background, BackgroundVariant, Handle, MiniMap, Position, ReactFlow, ReactFlowProvider, SelectionMode, useReactFlow, useStore,
  type Edge, type EdgeProps, type Node, type NodeChange, type NodeProps,
} from '@xyflow/react';
import '@xyflow/react/dist/base.css';
import { ChevronDown, ChevronRight, ChevronUp, CircleHelp, EyeOff, Focus, Globe, Layers, Pin, Search, Server, SlidersHorizontal, X } from 'lucide-react';
import { InfoTip, Tooltip } from '../../ui';
import { useTimezone } from '../incidents/time';
import { NodeMarks, RestartMark } from '../restarts/RestartMark';
import './topology.css';
import type { Impact, Layer, NodeStatus, PresenceState, TopoEdge, TopoNode } from './api';
import type { AnomalySummary } from './anomaly';
import { formatAge, listText, reasonText, siteTime, subtitleOf, typeName } from './format';
import { buildHostView, type BundleMember, type HostBox, type HostSection, type HostSectionKey } from './hosts';
import { useCatalog } from './catalog';
import { iconOf, layerAccent } from './icons';
import { goneState, layerOrder, severity } from './labels';
import {
  columnsFor, directCurvePath, HOST_CARD_HEAD, INFRA_NODE_H, INFRA_NODE_W, layoutFlow, layoutHosts,
  NODE_H, NODE_W, PEER_H, routePath, SHARED, type Band, type HostLink, type HostSectionSpec, type Layout, type Placed, type Rect,
} from './layout';
import { motionMs, usePresence, viewMotion } from './motion';
import { manualLook, quietTraffic, routeMid, routePointAt } from './marks';
import { buildView, partitionFlowGraph, type AppGroupInfo, type DrawnEdge, type ViewMode } from './view';
import {
  edgeHealthLevel,
  edgeWidthByRps,
  formatCompactMs,
  formatCompactRps,
  useTopologyApmOverlay,
  type EdgeApmMetric,
  type NodeApmMetric,
} from './apmOverlay';
import type { SelectedEdgeTarget } from './EdgePanel';

/** Only stable callbacks travel by context; selection and highlight never do, so they re-render no node. */
interface CanvasActions {
  onSelect: (id: number) => void;
  onToggleLayer: (layer: Layer) => void;
  onToggleSection: (sectionId: string) => void;
  /** Look at one machine (null: at all of them). */
  onScopeHost: (id: number | null) => void;
}

const CanvasContext = createContext<CanvasActions>({
  onSelect: () => undefined,
  onToggleLayer: () => undefined,
  onToggleSection: () => undefined,
  onScopeHost: () => undefined,
});

/** `enter` and `exit` are set only while a relayout animates. */
type Motion = {
  enter?: boolean;
  exit?: boolean;
};
/**
 * `now` is the server clock the node's relative times are measured against. Inside its machine's
 * frame a node is drawn by `label` (its name without the machine) and its port goes to the second line.
 */
type TopoNodeData = Motion & { node: TopoNode; now: string; label?: string; port?: string; apm?: NodeApmMetric | null; compact?: boolean };
type GroupData = Motion & { layer: Layer; count: number; abnormal: number; status: NodeStatus; compact?: boolean };
type LabelData = { layer: Layer; collapsed: boolean };
/** A machine's frame, or (no `host`) the region of what runs on no single machine; `bands` are its layers/sections. */
type BoxData = {
  boxKey: string;
  host?: TopoNode;
  status: NodeStatus;
  count: number;
  focused: boolean;
  duplicate?: boolean;
  alone?: boolean;
  empty?: boolean;
  sharedNodes: TopoNode[];
  sections: HostSection[];
  abnormalCount: number;
  foldedHosts: TopoNode[];
  bands: Band[];
  collapsed: string;
};
type PeerData = { host: TopoNode; status: NodeStatus; links: number; duplicate?: boolean };
type AppGroupData = { app: TopoNode; memberCount: number; unhealthyCount: number; status: NodeStatus };
type ColHeadData = { role: 'entry' | 'service' | 'store' };
type FlowNode =
  | Node<TopoNodeData, 'topo'> | Node<GroupData, 'group'> | Node<LabelData, 'layer'>
  | Node<BoxData, 'box'> | Node<PeerData, 'peer'>
  | Node<AppGroupData, 'appGroup'> | Node<ColHeadData, 'colHead'>;

const layerOf = (node: FlowNode): Layer | null => (
  node.type === 'topo' ? node.data.node.layer
    : node.type === 'group' || node.type === 'layer' ? node.data.layer
      : node.type === 'appGroup' ? 'application'
        : null
);

const ringClass: Partial<Record<NodeStatus, string>> = { bad: 'topo-ring-bad', warn: 'topo-ring-warn' };

const sides = [Position.Top, Position.Bottom, Position.Left, Position.Right];

function Handles() {
  return sides.flatMap(side => [
    <Handle key={`${side}-source`} id={`${side}-source`} type="source" position={side} isConnectable={false} className="topo-handle" />,
    <Handle key={`${side}-target`} id={`${side}-target`} type="target" position={side} isConnectable={false} className="topo-handle" />,
  ]);
}

const boxBase = 'topo-node topo-card relative box-border flex h-full w-full cursor-pointer items-center gap-2.5 rounded-[10px] border pl-3 pr-2.5 text-left outline-2 outline-offset-2';
const motionClass = (data: Motion) => (data.exit ? 'topo-node-exit pointer-events-none' : data.enter ? 'topo-node-enter' : '');

/**
 * An opaque card in the canvas color under each node. Faded, offline and expired nodes are
 * translucent; without it, the edges that pass behind them would show through their text.
 */
function Underlay({ data, offset = false }: { data: Motion; offset?: boolean }) {
  return <span aria-hidden className={`topo-underlay absolute inset-0 rounded-[10px] bg-bg ${offset ? 'translate-x-1 translate-y-1' : ''} ${motionClass(data)}`} />;
}

const presenceClass: Partial<Record<PresenceState, string>> = {
  disconnected: 'topo-presence-off border-dashed',
  known_offline: 'topo-presence-kept border-dashed',
  unknown: 'topo-presence-unknown border-dotted',
};

/**
 * How a drawn line looks from the relations it stands for: as the liveliest of them. A relation
 * waiting for traffic after an end came back is dashed; one without traffic for long is faint.
 */
function edgeLook(states: (string | undefined)[]): string {
  if (states.some(state => state === 'online')) return '';
  if (states.some(state => state === 'pending')) return ' topo-pend';
  return quietLook(states);
}

/** A bundle between two machines looks like the liveliest of its relations; pending-only bundles render subdued. */
function bundleLook(states: (string | undefined)[]): string {
  if (states.some(state => state === 'online')) return '';
  if (states.some(state => state === 'pending')) return ' topo-pend';
  return quietLook(states);
}

function quietLook(states: (string | undefined)[]): string {
  if (states.every(state => state === 'disconnected' || state === 'known_offline')) return ' topo-off';
  if (states.every(state => state === 'disconnected' || state === 'known_offline' || state === 'dormant')) return ' topo-dorm';
  return ' topo-unk';
}

/** The presence of a node in words, for its tooltip: since when it is gone and who last saw it. */
function presenceLine(node: TopoNode, now: string, t: TFunction<'topology'>): string {
  const p = node.presence;
  if (!p || p.state === 'online') return p?.new ? t('presence.new') : '';
  const seen = p.last_seen_at ? t('presence.lastSeen', { age: formatAge(p.last_seen_at, now) }) : t('presence.neverSeen');
  const by = listText((p.sources ?? []).map(source => t(`presence.source.${source}`)));
  const why = p.state === 'unknown' && p.reason ? t(`presence.reason.${p.reason}`) : '';
  return [t(`presence.state.${p.state}`), why, seen, by].filter(Boolean).join(' · ');
}

/** The status dot of a card, frame or chip: only for what needs a look. */
function StatusDot({ status, className = '' }: { status: NodeStatus; className?: string }) {
  if (status !== 'bad' && status !== 'warn') return null;
  return <span aria-hidden className={`topo-dot topo-dot-${status} ${className}`} />;
}

/** Single primary metric/reason line for a node card; full details expand on hover/click. */
function primaryNodeMetric(
  node: TopoNode,
  apm: NodeApmMetric | null | undefined,
  port: string | undefined,
  gone: boolean,
  t: TFunction<'topology'>,
): { text: string; tone: 'bad' | 'warn' | 'mono' | 'dim' } {
  if (gone) return { text: typeName(node.kind, node.subtype), tone: 'dim' };
  const isAbnormal = node.status === 'bad' || node.status === 'warn';
  if (isAbnormal) {
    if (apm?.errorRate != null && apm.errorRate >= 0.01) {
      return {
        text: t('node.metricErr', { value: `${(apm.errorRate * 100).toFixed(1)}%` }),
        tone: node.status === 'bad' ? 'bad' : 'warn',
      };
    }
    if (apm?.p99Ms != null && apm.p99Ms >= 500) {
      return { text: `P99 ${formatCompactMs(apm.p99Ms)}`, tone: node.status === 'bad' ? 'bad' : 'warn' };
    }
    if (node.reason) {
      return { text: reasonText(node.reason), tone: node.status === 'bad' ? 'bad' : 'warn' };
    }
    if (apm?.rps != null) {
      return { text: formatCompactRps(apm.rps), tone: 'mono' };
    }
  } else {
    if (apm?.rps != null) return { text: formatCompactRps(apm.rps), tone: 'mono' };
    if (apm?.p99Ms != null) return { text: `P99 ${formatCompactMs(apm.p99Ms)}`, tone: 'mono' };
  }
  const kindLabel = port ? `${typeName(node.kind, node.subtype)} · ${port}` : typeName(node.kind, node.subtype);
  return { text: kindLabel, tone: 'dim' };
}

const TopoNodeView = memo(function TopoNodeView({ data, selected: boxed }: NodeProps<Node<TopoNodeData, 'topo'>>) {
  const { t } = useTranslation('topology');
  const { node, now, apm } = data;
  const { onSelect } = useContext(CanvasContext);
  useCatalog(); // draws again with the component's icon once the catalog has arrived
  // Presence (gone, unknown) comes first; health comes on top of it.
  const state = node.presence.state;
  const rest = node.status === 'offline' ? 'topo-rest-offline' : '';
  const subtitle = subtitleOf(node, data.port);
  const presence = presenceLine(node, now, t);
  const gone = goneState(state);
  const Icon = iconOf(node.kind, node.subtype);
  const hasApm = !gone && apm && (apm.rps !== null || apm.p99Ms !== null || apm.errorRate !== null);
  const apmFullLine = hasApm
    ? [
        apm.rps !== null ? formatCompactRps(apm.rps) : null,
        apm.p99Ms !== null ? `P99 ${formatCompactMs(apm.p99Ms)}` : null,
        apm.errorRate !== null && apm.errorRate >= 0.005 ? `${(apm.errorRate * 100).toFixed(1)}%` : null,
      ]
        .filter(Boolean)
        .join(' · ')
    : '';
  const primary = primaryNodeMetric(node, apm, data.port, gone, t);
  const subClass = primary.tone === 'bad'
    ? 'text-bad font-medium'
    : primary.tone === 'warn'
      ? 'text-warn font-medium'
      : primary.tone === 'mono'
        ? 'font-mono text-[11px] tabular-nums text-muted'
        : 'text-[11px] text-dim';
  if (data.compact) {
    const compactMetric = !gone && (node.status === 'bad' || node.status === 'warn')
      ? (apm?.errorRate != null && apm.errorRate >= 0.01
          ? `${(apm.errorRate * 100).toFixed(1)}%`
          : apm?.p99Ms != null && apm.p99Ms >= 500
            ? formatCompactMs(apm.p99Ms)
            : '')
      : (!gone && apm?.rps != null ? formatCompactRps(apm.rps) : '');
    const compactTone = !gone && node.status === 'bad'
      ? 'text-bad font-medium'
      : !gone && node.status === 'warn'
        ? 'text-warn font-medium'
        : 'text-dim';
    return (
      <>
        <Handles />
        <Underlay data={data} />
        <button
          type="button"
          title={[node.name, subtitle, apmFullLine, presence].filter(Boolean).join('\n')}
          onClick={() => onSelect(node.id)}
          className={`topo-node topo-card topo-comp relative box-border flex h-full w-full cursor-pointer items-center gap-1.5 rounded-[8px] border pl-2.5 pr-2 text-left outline-2 outline-offset-2 ${gone ? 'topo-gone' : layerAccent[node.layer]} ${presenceClass[state] ?? ''} ${gone ? '' : `${ringClass[node.status] ?? ''} ${rest}`} ${boxed ? 'outline-accent-fg' : 'outline-transparent'} ${motionClass(data)}`}
        >
          <span aria-hidden className="topo-bar" />
          <span aria-hidden className="topo-icon topo-comp-icon"><Icon size={13} strokeWidth={1.9} /></span>
          <span className="topo-name min-w-0 flex-1 truncate whitespace-nowrap font-medium text-fg">{data.label ?? node.name}</span>
          {compactMetric && (
            <span className={`shrink-0 font-mono text-[10.5px] tabular-nums ${compactTone}`}>{compactMetric}</span>
          )}
          {!gone && <StatusDot status={node.status} />}
        </button>
        <NodeRestartMark id={node.id} motion={data} rest={`${presenceClass[state]?.split(' ')[0] ?? ''} ${gone ? '' : rest}`} />
      </>
    );
  }
  return (
    <>
      <Handles />
      <Underlay data={data} />
      <button
        type="button"
        title={[node.name, subtitle, apmFullLine, presence].filter(Boolean).join('\n')}
        onClick={() => onSelect(node.id)}
        className={`${boxBase} ${gone ? 'topo-gone' : layerAccent[node.layer]} ${presenceClass[state] ?? ''} ${gone ? '' : `${ringClass[node.status] ?? ''} ${rest}`} ${boxed ? 'outline-accent-fg' : 'outline-transparent'} ${motionClass(data)}`}
      >
        <span aria-hidden className="topo-bar" />
        <span aria-hidden className="topo-icon"><Icon size={15} strokeWidth={1.9} /></span>
        <span className="min-w-0 flex-1">
          <span className="topo-name line-clamp-2 break-words font-medium leading-[1.25] text-fg">{data.label ?? node.name}</span>
          <span className={`topo-sub block truncate text-[11px] leading-4 ${subClass}`}>{primary.text}</span>
        </span>
        {!gone && <StatusDot status={node.status} className="absolute right-2 top-2" />}
        {state !== 'online' ? (
          <span className="absolute -top-2 right-2 inline-flex items-center gap-1 rounded border border-line-strong bg-panel-2 px-1 text-[10px] leading-[14px] text-muted">
            <span aria-hidden className={`size-1.5 rounded-full ${state === 'unknown' || state === 'known_offline' ? 'bg-dim' : 'bg-warn'}`} />
            {t(`presence.badge.${state}`)}
          </span>
        ) : node.presence?.new ? (
          <span className="absolute -top-2 right-2 rounded border border-accent/50 bg-accent-soft px-1 text-[10px] leading-[14px] text-accent-text">{t('presence.badge.new')}</span>
        ) : node.discovered && (
          <span className="absolute -top-2 right-2 rounded border border-line-strong bg-panel-2 px-1 text-[10px] leading-[14px] text-muted">{t('node.unmanagedBadge')}</span>
        )}
      </button>
      <NodeRestartMark id={node.id} motion={data} rest={`${presenceClass[state]?.split(' ')[0] ?? ''} ${gone ? '' : rest}`} />
    </>
  );
});

/** The node's "restarted lately" mark, on its lower right edge, outside the button so it has its own hover. */
function NodeRestartMark({ id, motion, rest }: { id: number; motion: Motion; /** The node's fading classes, so the mark fades with it. */ rest: string }) {
  const mark = useContext(NodeMarks).get(id);
  if (!mark) return null;
  return <RestartMark mark={mark} className={`topo-mark absolute -bottom-2 right-1.5 z-[1] ${rest} ${motionClass(motion)}`} />;
}

/** A collapsed layer: one card standing for its nodes (in the layered view, those of one frame), ringed by the worst status among them. */
const GroupNodeView = memo(function GroupNodeView({ data }: NodeProps<Node<GroupData, 'group'>>) {
  const { t } = useTranslation('topology');
  const { onToggleLayer } = useContext(CanvasContext);
  const layer = t(`layer.${data.layer}`);
  if (data.compact) {
    return (
      <>
        <Handles />
        <Underlay data={data} />
        <button
          type="button"
          title={t('group.expand', { layer })}
          onClick={() => onToggleLayer(data.layer)}
          className={`pointer-events-auto topo-node topo-card topo-comp relative box-border flex h-full w-full cursor-pointer items-center gap-1.5 rounded-[8px] border pl-2.5 pr-2 text-left outline-transparent ${layerAccent[data.layer]} ${ringClass[data.status] ?? ''} ${motionClass(data)}`}
        >
          <span aria-hidden className="topo-bar" />
          <span className="topo-name min-w-0 flex-1 truncate whitespace-nowrap font-medium text-fg">{t('group.summary', { layer, count: data.count })}</span>
          {data.abnormal > 0 && <span className="shrink-0 font-mono text-[10.5px] tabular-nums text-warn">{data.abnormal}</span>}
          <StatusDot status={data.status} />
        </button>
      </>
    );
  }
  return (
    <>
      <Handles />
      <Underlay data={data} offset />
      <Underlay data={data} />
      <span aria-hidden className={`topo-stack topo-card absolute inset-0 translate-x-1 translate-y-1 rounded-[10px] border ${motionClass(data)}`} />
      <button
        type="button"
        title={t('group.expand', { layer })}
        onClick={() => onToggleLayer(data.layer)}
        className={`pointer-events-auto ${boxBase} outline-transparent ${layerAccent[data.layer]} ${ringClass[data.status] ?? ''} ${motionClass(data)}`}
      >
        <span aria-hidden className="topo-bar" />
        <span className="min-w-0 flex-1">
          <span className="topo-name block truncate font-semibold text-fg">{t('group.summary', { layer, count: data.count })}</span>
          {data.abnormal > 0 && <span className="topo-sub block truncate text-[11px] leading-4 text-dim">{t('group.abnormal', { count: data.abnormal })}</span>}
        </span>
        <StatusDot status={data.status} />
      </button>
    </>
  );
});

/** The call flow: a layer's name above its unlinked nodes; clicking it collapses or expands the layer. */
const LayerLabel = memo(function LayerLabel({ data }: NodeProps<Node<LabelData, 'layer'>>) {
  const { t } = useTranslation('topology');
  const { onToggleLayer } = useContext(CanvasContext);
  const layer = t(`layer.${data.layer}`);
  const Icon = data.collapsed ? ChevronRight : ChevronDown;
  return (
    <button
      type="button"
      aria-expanded={!data.collapsed}
      title={t(data.collapsed ? 'group.expand' : 'group.collapse', { layer })}
      onClick={() => onToggleLayer(data.layer)}
      className="motion-fast pointer-events-auto flex w-[110px] items-center gap-1 rounded text-left text-xs leading-[18px] text-dim transition-colors hover:text-fg"
    >
      <Icon size={12} aria-hidden className="shrink-0" />{layer}
    </button>
  );
});

function HostMetricMini({ label, value, dash }: { label: string; value?: number; dash: string }) {
  const hasValue = typeof value === 'number' && Number.isFinite(value);
  const pct = hasValue ? Math.max(0, Math.min(100, Math.round(value))) : 0;
  const barClass = pct >= 90 ? 'bg-bad' : pct >= 75 ? 'bg-warn' : 'bg-dim';
  const valueClass = !hasValue ? 'text-dim' : pct >= 90 ? 'text-bad font-medium' : pct >= 75 ? 'text-warn font-medium' : 'text-muted';
  return (
    <div className="flex min-w-0 flex-1 items-center gap-1.5">
      <span className="shrink-0 text-[10.5px] font-medium tracking-wide text-dim">{label}</span>
      <span className="h-1 min-w-[26px] flex-1 overflow-hidden rounded-full bg-panel-2">
        {hasValue && <span className={`block h-full rounded-full ${barClass}`} style={{ width: `${pct}%` }} />}
      </span>
      <span className={`shrink-0 font-mono text-[10.5px] tabular-nums ${valueClass}`}>
        {hasValue ? `${pct}%` : dash}
      </span>
    </div>
  );
}

/**
 * Host Card Map card: left health accent bar, host name + primary IP + Edge status dot + optional
 * abnormal pill, CPU/MEM/DISK mini-bars, and grouped component sections with `+N` toggles.
 */
const BoxView = memo(function BoxView({ data }: NodeProps<Node<BoxData, 'box'>>) {
  const { t } = useTranslation('topology');
  const { onSelect, onScopeHost, onToggleLayer, onToggleSection } = useContext(CanvasContext);
  const { host } = data;
  const sectionLabelOf = (key: HostSectionKey | Layer) => (
    key === 'service' ? t('host.sectionService')
      : key === 'middleware' ? t('host.sectionMiddleware')
        : key === 'k8s' ? t('host.sectionK8s')
          : key === 'workload' ? t('host.sectionWorkload')
            : t(`layer.${key}`)
  );

  // Fallback SHARED frame (when no active host cards exist or in single-host scope).
  if (!host) {
    return (
      <div className="topo-host-card topo-frame-shared relative h-full w-full">
        {!data.alone && (
          <div className="flex h-[38px] items-center gap-2 px-3.5">
            <Globe aria-hidden className="size-4 shrink-0 text-muted" />
            <span className="truncate text-[13.5px] font-semibold text-fg">{t('host.shared')}</span>
            {data.count > 0 && <span className="shrink-0 font-mono text-xs tabular-nums text-dim">{data.count}</span>}
            <span className="min-w-0 truncate text-xs text-dim">{t('host.sharedHint')}</span>
            <span className="pointer-events-auto ml-auto inline-flex items-center">
              <InfoTip side="bottom">{t('host.sharedHelp')}</InfoTip>
            </span>
          </div>
        )}
        {data.bands.map(band => {
          const name = t(`layer.${band.layer}`);
          const folded = data.collapsed.split(',').includes(band.layer);
          return (
            <div key={band.layer} className={`topo-host-section ${layerAccent[band.layer]}`} style={{ top: band.y, height: band.height }}>
              <button
                type="button"
                aria-expanded={!folded}
                title={t(folded ? 'group.expand' : 'group.collapse', { layer: name })}
                onClick={() => onToggleLayer(band.layer)}
                className="motion-fast pointer-events-auto inline-flex h-6 items-center gap-1.5 rounded px-1 text-xs font-medium text-muted transition-colors hover:bg-panel-2 hover:text-fg"
              >
                <span aria-hidden className="size-1.5 rounded-full bg-[var(--topo-accent)]" />
                <span>{name}</span>
                <span className="font-mono text-[11px] tabular-nums text-dim">{band.count}</span>
              </button>
            </div>
          );
        })}
      </div>
    );
  }

  const gone = goneState(host.presence?.state);
  const label = data.focused ? t('host.all') : t('host.only');
  const primaryIp = host.host?.primary_ip;
  const edgeKnown = host.host !== undefined;
  const edgeOnline = host.host?.online === true;
  const edgeTitle = edgeOnline ? t('host.edgeOnline') : edgeKnown && host.host?.edge_runtime ? t('host.edgeOffline') : t('host.unmanaged');
  const cardTone = data.status === 'bad' ? 'topo-host-card-bad' : data.status === 'warn' ? 'topo-host-card-warn' : '';
  const healthBarClass = data.status === 'bad'
    ? 'bg-bad'
    : data.status === 'warn'
      ? 'bg-warn'
      : host.host?.health === 'unknown'
        ? 'bg-dim'
        : 'bg-ok/75';
  const sectionByKey = new Map(data.sections.map(s => [s.key, s]));

  return (
    <div className={`topo-host-card relative h-full w-full overflow-hidden ${gone ? 'topo-frame-gone' : ''} ${cardTone}`}>
      <Handles />
      <span aria-hidden className={`topo-host-bar ${healthBarClass}`} />

      {/* Header Row 1: Host name, primary IP, Edge dot, abnormal pill (only when > 0), scope button */}
      <div className="flex h-[38px] items-center gap-1.5 pl-4 pr-2.5 pt-1.5">
        <button
          type="button"
          onClick={() => onSelect(host.id)}
          title={[host.name, primaryIp, edgeTitle, subtitleOf(host)].filter(Boolean).join('\n')}
          className="topo-node motion-fast pointer-events-auto flex min-w-0 flex-1 items-center gap-2 rounded-md px-1 py-0.5 text-left transition-colors hover:bg-panel-2/70"
        >
          <span className="min-w-0 truncate text-[13.5px] font-semibold leading-5 text-fg">{host.name}</span>
          {primaryIp && primaryIp !== host.name && (
            <span className="shrink-0 font-mono text-[11.5px] tabular-nums text-muted">{primaryIp}</span>
          )}
          {data.duplicate && !primaryIp && (
            <span className="shrink-0 font-mono text-[11px] text-dim">#{host.id}</span>
          )}
          <span
            title={edgeTitle}
            aria-label={edgeTitle}
            className={`size-2 shrink-0 rounded-full ${edgeOnline ? 'bg-ok' : 'bg-dim/70'}`}
          />
        </button>
        {data.abnormalCount > 0 && (
          <span className={`shrink-0 inline-flex items-center rounded-full px-1.5 py-0.5 text-[11px] font-medium leading-none tabular-nums ${
            data.status === 'bad' ? 'bg-bad-soft text-bad-text' : 'bg-warn-soft text-warn'
          }`}>
            {t('host.abnormal', { count: data.abnormalCount })}
          </span>
        )}
        <Tooltip content={label} side="top">
          <button
            type="button"
            aria-label={label}
            onClick={() => onScopeHost(data.focused ? null : host.id)}
            className="motion-fast pointer-events-auto grid size-7 shrink-0 place-items-center rounded-md text-dim transition-colors hover:bg-panel-2 hover:text-fg"
          >
            {data.focused ? <X aria-hidden className="size-3.5" /> : <Focus aria-hidden className="size-3.5" />}
          </button>
        </Tooltip>
      </div>

      {/* Header Row 2: CPU / MEM / DISK mini bars */}
      <div className="flex h-[28px] items-center gap-3 pl-4 pr-3.5 pb-1">
        <HostMetricMini label={t('summary.cpu')} value={host.host?.metrics?.cpu_percent} dash={t('list.dash')} />
        <HostMetricMini label={t('summary.memory')} value={host.host?.metrics?.memory_percent} dash={t('list.dash')} />
        <HostMetricMini label={t('summary.disk')} value={host.host?.metrics?.disk_percent} dash={t('list.dash')} />
      </div>

      {/* Component sections */}
      {data.bands.map(band => {
        const secKey = (band.section ?? band.layer) as HostSectionKey;
        const secLabel = sectionLabelOf(secKey);
        const folded = data.collapsed.split(',').includes(band.layer);
        const secInfo = sectionByKey.get(secKey);
        const sourceHosts = secInfo?.sourceHosts ?? [];
        return (
          <div key={`${secKey}-${band.y}`} className={`topo-host-section ${layerAccent[band.layer]}`} style={{ top: band.y, height: band.height }}>
            <div className="flex h-[24px] items-center justify-between gap-2">
              <button
                type="button"
                aria-expanded={!folded}
                title={t(folded ? 'group.expand' : 'group.collapse', { layer: secLabel })}
                onClick={() => onToggleLayer(band.layer)}
                className="motion-fast pointer-events-auto inline-flex min-w-0 items-center gap-1.5 rounded px-1 py-0.5 text-[11.5px] font-medium text-muted transition-colors hover:bg-panel-2/70 hover:text-fg"
              >
                <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-[var(--topo-accent)]" />
                <span className="truncate">{secLabel}</span>
                <span className="font-mono text-[11px] tabular-nums text-dim">{band.total ?? band.count}</span>
              </button>
              {sourceHosts.length > 0 && (
                <div className="pointer-events-auto flex min-w-0 items-center gap-1">
                  {sourceHosts.map(sh => (
                    <button
                      key={sh.id}
                      type="button"
                      onClick={() => onSelect(sh.id)}
                      title={sh.name}
                      className="motion-fast max-w-[140px] truncate rounded border border-line bg-panel-2/60 px-1.5 py-px font-mono text-[10.5px] text-muted transition-colors hover:border-line-strong hover:text-fg"
                    >
                      {sh.name}
                    </button>
                  ))}
                </div>
              )}
            </div>
          </div>
        );
      })}

      {/* +N expand / collapse toggles */}
      {data.bands.map(band => {
        if (band.moreY === undefined) return null;
        const secKey = band.section ?? band.layer;
        const sectionId = `${data.boxKey}|${secKey}`;
        return (
          <button
            key={`more-${secKey}`}
            type="button"
            onClick={() => onToggleSection(sectionId)}
            style={{ top: band.moreY }}
            className="topo-host-more motion-fast pointer-events-auto"
          >
            {band.expanded ? t('host.lessSection') : t('host.moreSection', { count: band.hiddenCount ?? 0 })}
          </button>
        );
      })}
    </div>
  );
});

/** Looking at one machine: another machine it talks to, folded into a chip. Clicking it looks at that one. */
const PeerView = memo(function PeerView({ data }: NodeProps<Node<PeerData, 'peer'>>) {
  const { t } = useTranslation('topology');
  const { onScopeHost } = useContext(CanvasContext);
  const gone = goneState(data.host.presence?.state);
  return (
    <>
      <Handles />
      <button
        type="button"
        onClick={() => onScopeHost(data.host.id)}
        className={`topo-node topo-peer motion-fast relative flex h-full w-full cursor-pointer items-center gap-2.5 rounded-[10px] border px-3 text-left transition-colors ${gone ? 'border-dashed opacity-60' : ''}`}
      >
        <Server size={15} strokeWidth={1.8} aria-hidden className="shrink-0 text-muted" />
        <span className="min-w-0 flex-1">
          <span className="topo-name flex items-baseline gap-1 font-medium text-fg">
            <span className="min-w-0 truncate" title={data.host.name}>{data.host.name}</span>
            {data.duplicate && <span className="shrink-0 font-mono text-[11px] font-normal text-dim">#{data.host.id}</span>}
          </span>
          <span className="topo-sub block truncate text-[11px] leading-4 text-dim">{t('host.links', { count: data.links })}</span>
        </span>
        {!gone && <StatusDot status={data.status} />}
      </button>
    </>
  );
});

/** Call flow: an application rendered as a swimlane container around its member services. */
const AppGroupView = memo(function AppGroupView({ data }: NodeProps<Node<AppGroupData, 'appGroup'>>) {
  const { t } = useTranslation('topology');
  const { onSelect } = useContext(CanvasContext);
  const AppIcon = iconOf('application');
  const toneClass = data.status === 'bad' ? 'topo-app-group-bad' : data.status === 'warn' ? 'topo-app-group-warn' : '';
  return (
    <div className={`topo-app-group pointer-events-none h-full w-full ${toneClass}`}>
      <div className="flex h-[38px] items-center gap-2 px-3">
        <button
          type="button"
          onClick={() => onSelect(data.app.id)}
          title={[data.app.name, subtitleOf(data.app)].filter(Boolean).join('\n')}
          className="topo-node motion-fast pointer-events-auto inline-flex min-w-0 items-center gap-1.5 rounded-md px-1.5 py-0.5 text-left transition-colors hover:bg-panel-2"
        >
          <AppIcon size={14} strokeWidth={1.9} aria-hidden className="shrink-0 text-topo-app-line" />
          <span className="topo-head-text font-semibold text-fg">{data.app.name}</span>
          <span className="topo-head-meta whitespace-nowrap tabular-nums text-dim">
            {t('flow.appServices', { count: data.memberCount })}
          </span>
          {data.unhealthyCount > 0 && (
            <span className={`inline-flex items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-medium leading-4 ${data.status === 'bad' ? 'bg-bad-soft text-bad-text' : 'bg-warn-soft text-warn'}`}>
              <StatusDot status={data.status} />
              {t('flow.appUnhealthy', { count: data.unhealthyCount })}
            </span>
          )}
        </button>
      </div>
    </div>
  );
});

/** Call flow: subtle column role header (Entry -> Services -> Stores). */
const ColHeadView = memo(function ColHeadView({ data }: NodeProps<Node<ColHeadData, 'colHead'>>) {
  const { t } = useTranslation('topology');
  const key = data.role === 'entry' ? 'flow.colEntry' : data.role === 'store' ? 'flow.colStore' : 'flow.colService';
  return (
    <div className="topo-col-head pointer-events-none h-full w-full">
      <span>{t(key)}</span>
    </div>
  );
});

const nodeTypes = {
  topo: TopoNodeView,
  group: GroupNodeView,
  layer: LayerLabel,
  box: BoxView,
  peer: PeerView,
  appGroup: AppGroupView,
  colHead: ColHeadView,
};

/** An edge on a path the layout made, ending in an arrowhead; a bundle shows its count, and live traffic a few moving dots. */
/** `pin` is where a relation a person added carries its pin; `hit` widens a plain line for the pointer, for one with a tooltip. */
type RouteData = {
  line: string;
  arrow: string;
  count?: number;
  mid?: Placed;
  live?: 'forward' | 'backward';
  width?: number;
  pin?: Placed;
  hit?: boolean;
  metric?: EdgeApmMetric | null;
  isBundle?: boolean;
  bundleHealth?: 'ok' | 'warn' | 'bad';
  pillQuiet?: boolean;
  selected?: boolean;
};
const RouteEdge = memo(function RouteEdge({ data }: EdgeProps<Edge<RouteData, 'route'>>) {
  if (!data) return null;
  const style = data.width ? ({ '--topo-w': `${data.width}px` } as CSSProperties) : undefined;
  const digits = String(data.count ?? '').length;
  const metric = data.metric;
  const showBundlePill = Boolean(data.isBundle && data.count !== undefined);
  const hasMetric = !showBundlePill && Boolean(metric && (metric.rps !== null || metric.p95Ms !== null));
  const errPill = metric?.errorRate != null && metric.errorRate >= 0.005 ? `${(metric.errorRate * 100).toFixed(1)}%` : '';
  const showFullPill = !data.pillQuiet || data.selected || Boolean(errPill);
  const mainPill = hasMetric
    ? showFullPill
      ? [
          metric!.rps !== null ? formatCompactRps(metric!.rps) : null,
          metric!.p95Ms !== null ? formatCompactMs(metric!.p95Ms) : null,
        ]
          .filter(Boolean)
          .join(' · ')
      : metric!.rps !== null
        ? formatCompactRps(metric!.rps)
        : formatCompactMs(metric!.p95Ms!)
    : '';
  const bundleDot = showBundlePill && (data.bundleHealth === 'bad' || data.bundleHealth === 'warn');
  const bundlePillWidth = showBundlePill ? 16 + digits * 6.8 + (bundleDot ? 10 : 0) : 0;
  const pillWidth = hasMetric
    ? Math.max(40, (mainPill.length + (errPill ? errPill.length + 3 : 0)) * 5.4 + 12)
    : bundlePillWidth;
  const pinShift = pillWidth > 0 ? pillWidth / 2 + 10 : 0;
  const bundleClass = data.bundleHealth === 'bad' ? ' topo-edge-bad' : data.bundleHealth === 'warn' ? ' topo-edge-warn' : '';
  return (
    <>
      <path d={data.line} fill="none" className="react-flow__edge-path" style={style} />
      {(data.count !== undefined || data.hit || hasMetric) && <path d={data.line} fill="none" className="topo-hit" />}
      {data.pin && (
        <g className="topo-pin" transform={`translate(${data.pin.x},${data.pin.y})`}>
          <g className="topo-count-body">
            <g transform={`translate(${pinShift},0)`}>
              <g className="topo-pin-mark">
                <circle r={8} />
                <Pin x={-5} y={-5} width={10} height={10} strokeWidth={2.4} aria-hidden />
              </g>
            </g>
          </g>
        </g>
      )}
      {data.live && <path d={data.line} fill="none" className={`topo-dots ${data.live === 'backward' ? 'topo-dots-back' : ''}`} />}
      {data.arrow && <path d={data.arrow} className="topo-arrow" />}
      {hasMetric && data.mid && (
        <g className={`topo-count topo-edge-pill ${data.pillQuiet && !data.selected ? 'topo-edge-pill-quiet' : ''}`} transform={`translate(${data.mid.x},${data.mid.y})`}>
          <g className="topo-count-body">
            <rect x={-pillWidth / 2} y={-9} width={pillWidth} height={18} rx={9} />
            <text textAnchor="middle" dominantBaseline="central">
              <tspan>{mainPill}</tspan>
              {errPill && <tspan className="topo-pill-err"> · {errPill}</tspan>}
            </text>
          </g>
        </g>
      )}
      {showBundlePill && data.mid && (
        <g className={`topo-count${bundleClass}`} transform={`translate(${data.mid.x},${data.mid.y})`}>
          {/* Kept a readable size on screen whatever the zoom (topology.css). */}
          <g className="topo-count-body">
            <rect x={-bundlePillWidth / 2} y={-9} width={bundlePillWidth} height={18} rx={9} />
            {bundleDot && (
              <circle
                cx={-bundlePillWidth / 2 + 8}
                cy={0}
                r={3}
                fill={data.bundleHealth === 'bad' ? 'var(--color-bad)' : 'var(--color-warn)'}
              />
            )}
            <text x={bundleDot ? 4 : 0} textAnchor="middle" dominantBaseline="central">{data.count}</text>
          </g>
        </g>
      )}
    </>
  );
});

const edgeTypes = { route: RouteEdge };

/** Nodes stack above every edge, the highlighted ones included (those reach z-index 2 among the edges); frames and bands lie below them all. */
const nodeZ = 5;

/**
 * Fitting the view: keeps node names readable (`>= 12px` at 1440px width). When a graph has
 * secondary loose clusters that would force zooming out below `minZoom`, it fits the primary
 * connected graph instead, starting from the top so content stays clear of the search bar.
 */
const minFitZoomFlow = 0.35;
const minFitZoomInfra = 0.55;
const fitPadding = { top: 56, bottom: 64, left: 28, right: 28 };

/** Fits the drawing once React Flow and the node bounds are ready. */
function fitDrawing(
  flow: ReturnType<typeof useReactFlow<FlowNode, Edge>>,
  element: HTMLElement | null,
  options: { duration?: number; minZoom?: number; primaryIds?: string[] } = {},
): boolean {
  if (!element || !flow.viewportInitialized) return false;
  const nodes = flow.getNodes();
  if (nodes.length === 0) return false;
  const contentNodes = nodes.filter(node => node.type !== 'colHead');
  const fitNodes = contentNodes.length > 0 ? contentNodes : nodes;
  const bounds = flow.getNodesBounds(fitNodes);
  const width = element.clientWidth - fitPadding.left - fitPadding.right;
  const height = element.clientHeight - fitPadding.top - fitPadding.bottom;
  if (width <= 0 || height <= 0 || bounds.width <= 0 || bounds.height <= 0
      || ![bounds.x, bounds.y, bounds.width, bounds.height].every(Number.isFinite)) return false;

  const minZoom = options.minZoom ?? minFitZoomInfra;
  const rawZoom = Math.min(1, Math.min(width / bounds.width, height / bounds.height));
  let targetBounds = bounds;
  if (rawZoom < minZoom && options.primaryIds && options.primaryIds.length > 0) {
    const primarySet = new Set(options.primaryIds);
    const primaryNodes = fitNodes.filter(node => primarySet.has(node.id));
    if (primaryNodes.length > 0 && primaryNodes.length < fitNodes.length) {
      const primaryBounds = flow.getNodesBounds(primaryNodes);
      if (primaryBounds.width > 0 && primaryBounds.height > 0
          && [primaryBounds.x, primaryBounds.y, primaryBounds.width, primaryBounds.height].every(Number.isFinite)) {
        targetBounds = primaryBounds;
      }
    }
  }

  const zoom = Math.min(1, Math.max(minZoom, Math.min(width / targetBounds.width, height / targetBounds.height)));
  const x = targetBounds.width * zoom <= width
    ? fitPadding.left + (width - targetBounds.width * zoom) / 2 - targetBounds.x * zoom
    : fitPadding.left - targetBounds.x * zoom;
  const y = targetBounds.height * zoom <= height
    ? fitPadding.top + Math.min(40, (height - targetBounds.height * zoom) / 3) - targetBounds.y * zoom
    : fitPadding.top - targetBounds.y * zoom;
  void flow.setViewport({ x, y, zoom }, { duration: options.duration });
  return true;
}

/**
 * Semantic zoom: below a readable zoom a card keeps its name at a readable size on screen (>= 12px)
 * and drops its second line, and frame headers and band names grow the same way. It writes two
 * values on the canvas element (no node re-renders), in steps, so a zoom gesture restyles the
 * canvas a few times only.
 */
function ZoomScale({ target, mode }: { target: RefObject<HTMLDivElement | null>; mode: ViewMode }) {
  const zoom = useStore(state => Math.round(state.transform[2] * 20) / 20);
  useLayoutEffect(() => {
    const element = target.current;
    if (!element) return;
    if (mode === 'infra') {
      element.style.setProperty('--topo-inv', '1');
      element.style.setProperty('--topo-pill-inv', '1');
      element.classList.remove('topo-far');
      return;
    }
    element.style.setProperty('--topo-inv', Math.min(2.05, Math.max(1, 0.94 / zoom)).toFixed(3));
    element.style.setProperty('--topo-pill-inv', Math.min(1.18, Math.max(1, 0.94 / zoom)).toFixed(3));
    element.classList.toggle('topo-far', zoom < 0.72);
  }, [zoom, target, mode]);
  return null;
}

/** Above this many traffic lines, none carries the moving dots: the canvas stays light on a big graph. */
const maxLiveEdges = 160;

/** Splits the impact edges into the fault path (ends at a broken node) and the rest (affected). */
function highlightOf(impact: Impact, edges: TopoEdge[]) {
  const onPath = new Set(impact.edge_ids ?? []);
  const pairKey = (a: number, b: number) => (a < b ? `${a}-${b}` : `${b}-${a}`);
  const byPair = new Map<string, string[]>();
  for (const edge of edges) {
    if (!onPath.has(edge.id)) continue;
    const key = pairKey(edge.from, edge.to);
    byPair.set(key, [...(byPair.get(key) ?? []), edge.id]);
  }
  const fault = new Set<string>();
  const lit = new Set<number>([impact.node_id]);
  for (const item of impact.items ?? []) {
    for (const id of item.path) lit.add(id);
    if (item.node.status !== 'bad') continue;
    for (let index = 1; index < item.path.length; index += 1) {
      for (const id of byPair.get(pairKey(item.path[index - 1], item.path[index])) ?? []) fault.add(id);
    }
  }
  return { onPath, fault, lit };
}

/**
 * Keeps returning the first value seen for a key until the key changes. The graph is polled every
 * 30 seconds and every poll brings new `last_seen_at` stamps, so the arrays are always new; the
 * layout only cares about which nodes and edges exist, and this keeps it from being recomputed.
 */
function useStableBy<T>(value: T, key: string): T {
  const kept = useRef({ key, value });
  if (kept.current.key !== key) kept.current = { key, value };
  return kept.current.value;
}

/** What the drawing of a node depends on; a refresh that changes none of it leaves the node object (and its view) alone. */
function nodeLook(node: TopoNode, now: string): string {
  const p = node.presence;
  // The last sighting shows only once it stops moving (for an online node it changes with every refresh), as an age that grows.
  const seen = p && p.state !== 'online' && p.last_seen_at ? formatAge(p.last_seen_at, now) : '';
  const presence = p ? [p.state, p.reason ?? '', p.new ? 1 : 0, (p.sources ?? []).join(' '), seen].join(',') : '';
  const hostSig = node.host
    ? [
        node.host.primary_ip ?? '',
        node.host.edge_runtime ?? '',
        node.host.online ? 1 : 0,
        node.host.health,
        node.host.stale ? 1 : 0,
        node.host.metrics?.cpu_percent ?? '',
        node.host.metrics?.memory_percent ?? '',
        node.host.metrics?.disk_percent ?? '',
      ].join(',')
    : '';
  const countsSig = node.counts ? `${node.counts.online},${node.counts.offline},${node.counts.abnormal}` : '';
  return [node.name, node.kind, node.layer, node.subtype, node.namespace ?? '', node.status, node.stale, node.discovered, node.same_machine_as ?? '', hostSig, countsSig, JSON.stringify(node.reason), JSON.stringify(node.hints ?? null), presence].join('\u0001');
}

/**
 * One relayout in flight. Phase 0 is painted first: nodes coming out of a group sit on the group,
 * nodes going into one sit where they were. Phase 1, a frame later, sends both to where they end,
 * and the CSS transform transition carries them there.
 */
interface Relayout {
  phase: 0 | 1;
  starts: Map<string, Placed>;
  enter: Set<string>;
  ghosts: { node: FlowNode; from: Placed; to: Placed }[];
}

/** Above this many appearing or vanishing nodes, they just appear and vanish: no per-node animation on a big graph. */
const maxAnimatedNodes = 80;

/** Whether two layouts put the same things in the same places. */
function samePlaces(a: Layout, b: Layout): boolean {
  if (a.positions.size !== b.positions.size) return false;
  for (const [key, place] of a.positions) {
    const other = b.positions.get(key);
    if (!other || other.x !== place.x || other.y !== place.y) return false;
  }
  return true;
}

/** What is on screen: the layout, its nodes, and the group each node folds into should its layer collapse. */
interface Shown {
  layout: Layout;
  nodes: Map<string, FlowNode>;
  foldKey: Map<string, string>;
}

function planRelayout(previous: Shown, next: Layout, nextFold: Map<string, string>): Relayout {
  const starts = new Map<string, Placed>();
  const enter = new Set<string>();
  for (const key of next.positions.keys()) {
    if (previous.layout.positions.has(key)) continue;
    const fold = nextFold.get(key);
    const group = fold && previous.layout.positions.get(fold);
    if (group) starts.set(key, group);
    else enter.add(key);
  }
  const ghosts: Relayout['ghosts'] = [];
  for (const [key, from] of previous.layout.positions) {
    const node = previous.nodes.get(key);
    if (next.positions.has(key) || !node || (node.type !== 'topo' && node.type !== 'group')) continue;
    const fold = previous.foldKey.get(key);
    ghosts.push({ node, from, to: (fold && next.positions.get(fold)) || from });
  }
  if (starts.size + enter.size + ghosts.length > maxAnimatedNodes) return { phase: 0, starts: new Map(), enter: new Set(), ghosts: [] };
  return { phase: 0, starts, enter, ghosts };
}

/** `[data-id="…"]` for a list of React Flow ids, ready to go inside `:is(...)`. */
const byIds = (ids: Iterable<string>) => [...ids].map(id => `[data-id="${CSS.escape(id)}"]`).join(',');

/** How wide the detail panel is where it floats over the canvas (TopologyPage). */
const panelWidth = 340;

const instanceName = /^(.*)@([^@:]+)(?::(\d+))?$/;

/**
 * Inside its machine's frame a node's name no longer says the machine: `mysql@db-01:3306` reads
 * `mysql` with `3306` on its second line. Only the frame's own name or address goes (`nginx@site-a`
 * keeps its `@site-a`); two that would read the same keep their port: `kafka :9092`, `kafka :9093`.
 * Outside the frames, names stay whole.
 */
function frameLabels(nodes: TopoNode[], boxes: HostBox[], regionOfKey: Map<string, string>) {
  const machine = new Map<string, string[]>(
    boxes.map(item => {
      const names = [item.host.name.toLowerCase()];
      if (item.host.host?.primary_ip) names.push(item.host.host.primary_ip.toLowerCase());
      for (const ip of item.host.host?.ips ?? []) names.push(ip.toLowerCase());
      for (const fh of item.foldedHosts) {
        names.push(fh.name.toLowerCase());
        if (fh.host?.primary_ip) names.push(fh.host.primary_ip.toLowerCase());
      }
      return [item.key, names];
    }),
  );
  const found = new Map<number, { label: string; port?: string; region: string; name: string }>();
  for (const node of nodes) {
    const region = regionOfKey.get(String(node.id)) ?? '';
    const match = instanceName.exec(node.name);
    if (!match || !match[1]) continue;
    const names = region ? machine.get(region) : undefined;
    const hostSuffixMatch = names ? names.includes(match[2].toLowerCase()) : false;
    const isIdOrPortSuffix = Boolean(match[3]) || /^[a-f0-9]{8,}$/i.test(match[2]) || match[2].toLowerCase() === match[1].toLowerCase();
    if (hostSuffixMatch || isIdOrPortSuffix) {
      const subPort = match[3] ? `:${match[3]}` : /^[a-f0-9]{8,}$/i.test(match[2]) ? match[2].slice(0, 8) : undefined;
      found.set(node.id, { label: match[1], port: subPort, region, name: node.name });
    }
  }
  const seen = new Map<string, number>();
  for (const item of found.values()) seen.set(`${item.region}|${item.label}`, (seen.get(`${item.region}|${item.label}`) ?? 0) + 1);
  const result = new Map<number, { label: string; port?: string }>();
  for (const [id, item] of found) {
    const twin = (seen.get(`${item.region}|${item.label}`) ?? 0) > 1;
    result.set(id, twin ? (item.port ? { label: `${item.label} ${item.port}`, port: item.port } : { label: item.name }) : { label: item.label, port: item.port });
  }
  return result;
}

function adaptiveCardWidth(label: string): number {
  return Math.max(NODE_W, Math.min(256, Math.round(78 + label.length * 7.4)));
}

interface CanvasProps {
  mode: ViewMode;
  nodes: TopoNode[];
  edges: TopoEdge[];
  selectedId: number | null;
  /** The impact of the selected node, once loaded. */
  impact: Impact | undefined;
  /** The impact of a newly selected node is still on its way (not failed). */
  impactPending: boolean;
  /** Active incident / anomaly chain to highlight by default when nothing is selected. */
  anomalyHighlight?: AnomalySummary | null;
  /** The server clock of the graph. */
  now: string;
  onSelect: (id: number | null) => void;
  /** Nodes picked with a Shift-drag box. */
  boxSelected: Set<number>;
  onBoxSelect: (ids: number[]) => void;
  collapsed: Set<Layer>;
  onToggleLayer: (layer: Layer) => void;
  /** A request to center on a node (from the search box); `seq` makes a repeat request count. */
  locate: { id: number; seq: number } | null;
  onLocate: (id: number) => void;
  /** Changes when the filters change: the view is fitted again then, and only then. */
  fitKey: string;
  /** Hide what is no longer seen. It keeps its place: the rest of the layout does not move. */
  hideOffline: boolean;
  /** Persistent cross-host aggregate links in Host Card Map (default off). */
  showCrossLinks?: boolean;
  /** The layered view: the one machine looked at, or null for all of them. */
  hostScope: number | null;
  onScopeHost: (id: number | null) => void;
  selectedEdgeId?: string | null;
  onSelectEdge?: (target: SelectedEdgeTarget | null) => void;
}

export function TopologyCanvas(props: CanvasProps) {
  return (
    <ReactFlowProvider>
      <CanvasInner {...props} />
    </ReactFlowProvider>
  );
}

/** What the pointer rests on: a node or a line, and where (for a tooltip). Kept outside React state, so hovering re-renders only the layer that shows it. */
type Hover = { node?: string; edge?: string; x: number; y: number } | null;
function hoverStore() {
  let value: Hover = null;
  const listeners = new Set<() => void>();
  return {
    get: () => value,
    set(next: Hover) {
      if (value === next || (value && next && value.node === next.node && value.edge === next.edge && value.x === next.x && value.y === next.y)) return;
      value = next;
      for (const listener of listeners) listener();
    },
    subscribe(listener: () => void) {
      listeners.add(listener);
      return () => { listeners.delete(listener); };
    },
  };
}
type HoverStore = ReturnType<typeof hoverStore>;

function CanvasInner({ mode, nodes, edges, selectedId, impact, impactPending, anomalyHighlight = null, now, onSelect, boxSelected, onBoxSelect, collapsed, onToggleLayer, locate, onLocate, fitKey: filterKey, hideOffline, showCrossLinks = false, hostScope, onScopeHost, selectedEdgeId = null, onSelectEdge }: CanvasProps) {
  const { t } = useTranslation('topology');
  const { data: componentCatalog } = useCatalog();
  const flow = useReactFlow<FlowNode, Edge>();
  const box = useRef<HTMLDivElement>(null);
  const [cols, setCols] = useState(() => columnsFor(0));
  // The canvas size in 40px steps, so the layered view picks its column count without relaying out on every pixel.
  const [canvasSize, setCanvasSize] = useState({ width: 0, height: 0 });
  // The canvas's proportions, in steps, so that the layered view's frames wrap to fit it without a relayout on every pixel.
  const [aspect, setAspect] = useState(1.5);
  useEffect(() => {
    const element = box.current;
    if (!element) return;
    const measure = () => {
      setCols(columnsFor(element.clientWidth));
      const step = (v: number) => Math.round(v / 40) * 40;
      setCanvasSize(prev => (prev.width === step(element.clientWidth) && prev.height === step(element.clientHeight)
        ? prev : { width: step(element.clientWidth), height: step(element.clientHeight) }));
      if (element.clientHeight > 0) setAspect(Math.max(1, Math.min(3, Math.round((element.clientWidth / element.clientHeight) * 2) / 2)));
    };
    measure();
    const observer = new ResizeObserver(measure);
    observer.observe(element);
    return () => observer.disconnect();
  }, []);

  const [expandedSections, setExpandedSections] = useState<Set<string>>(() => new Set());
  const toggleSection = useCallback((sectionId: string) => {
    setExpandedSections(prev => {
      const next = new Set(prev);
      if (next.has(sectionId)) next.delete(sectionId);
      else next.add(sectionId);
      return next;
    });
  }, []);

  const [hoveredNodeId, setHoveredNodeId] = useState<number | null>(null);
  useEffect(() => { setHoveredNodeId(null); }, [mode]);

  // The layout depends on which nodes and edges exist and where they belong, nothing else.
  const nodeShape = useMemo(() => {
    if (mode === 'infra') {
      return nodes.map(node => {
        const abn = !goneState(node.presence?.state) && (node.status === 'bad' || node.status === 'warn') ? node.status : 'ok';
        return `${node.id}\u0001${node.layer}\u0001${node.kind}\u0001${node.name}\u0001${node.presence?.state ?? ''}\u0001${abn}\u0001${node.same_machine_as ?? ''}\u0001${node.host?.stale ? 1 : 0}`;
      }).join('\u0002');
    }
    return nodes.map(node => `${node.id}\u0001${node.layer}\u0001${node.kind}\u0001${node.name}\u0001${node.subtype}`).join('\u0002');
  }, [nodes, mode]);
  const edgeShape = useMemo(() => {
    if (mode === 'infra') {
      return edges.map(edge => `${edge.id}\u0001${edge.from}\u0001${edge.to}\u0001${edge.relation}\u0001${edge.presence?.state ?? ''}`).join('\u0002');
    }
    return edges.map(edge => `${edge.id}\u0001${edge.from}\u0001${edge.to}\u0001${edge.relation}\u0001${edge.manual ? 1 : 0}`).join('\u0002');
  }, [edges, mode]);
  const shapeNodes = useStableBy(nodes, nodeShape);
  const shapeEdges = useStableBy(edges, edgeShape);

  // Live APM overlay metrics for nodes and edges.
  const apmOverlay = useTopologyApmOverlay(nodes.length > 0);
  const byId = useMemo(() => new Map(nodes.map(node => [node.id, node])), [nodes]);
  const qpsByKey = useMemo(() => {
    const map = new Map<string, number>();
    for (const node of nodes) {
      const m = apmOverlay.resolveNode(node);
      if (m?.rps != null) map.set(String(node.id), m.rps);
    }
    return map;
  }, [nodes, apmOverlay]);

  const infraExpandId = mode === 'infra' ? selectedId : null;

  // Collapsed layers become one group each (one per frame, in the layered view); everything below works on canvas keys.
  const view = useMemo(() => {
    if (mode === 'flow') {
      const partitioned = partitionFlowGraph(shapeNodes, shapeEdges, subtype => componentCatalog?.get(subtype)?.family.icon);
      const built = buildView(partitioned.mainNodes, partitioned.mainEdges, collapsed);
      const preliminaryLabels = frameLabels(partitioned.mainNodes, [], new Map());
      const weightedItems = built.items.map(item => {
        const nid = Number(item.key);
        const clean = Number.isInteger(nid) ? preliminaryLabels.get(nid)?.label ?? item.name : item.name;
        return { ...item, width: adaptiveCardWidth(clean) };
      });
      return {
        ...built,
        layout: layoutFlow(weightedItems, built.drawn, cols, qpsByKey),
        boxes: [] as HostBox[],
        peers: [] as HostBox[],
        members: new Map<string, BundleMember[]>(),
        links: [] as HostLink[],
        regionOfKey: new Map<string, string>(),
        sharedCount: 0,
        expandedEdgeIds: new Set<string>(),
        dockHosts: [] as TopoNode[],
        dockShared: [] as TopoNode[],
        directRelations: [] as ReturnType<typeof buildHostView>['directRelations'],
        hiddenSectionOfNode: new Map<number, string>(),
        sectionKeyOfNode: new Map<number, string>(),
        unobservedIds: partitioned.unobservedNodes.map(node => node.id),
      };
    }
    const built = buildHostView(shapeNodes, shapeEdges, collapsed, hostScope, {
      hideOffline,
      showCrossLinks,
      expandedNodeId: infraExpandId,
      expandedSections,
      qpsByKey,
    });
    const cardSections = new Map<string, HostSectionSpec[]>();
    for (const b of built.boxes) {
      cardSections.set(b.key, b.sections.map(s => ({
        key: s.key,
        layer: s.layer,
        total: s.total,
        hiddenCount: s.hidden.length,
        expanded: s.expanded,
      })));
    }
    const layout = layoutHosts(
      built.items,
      built.links,
      built.boxes.map(item => item.key),
      built.peers.map(item => item.key),
      cols,
      aspect,
      { viewport: canvasSize, cardSections },
    );
    return {
      ...built,
      appGroups: [] as AppGroupInfo[],
      layout,
      sharedCount: built.items.filter(item => item.region === SHARED).length,
      unobservedIds: [] as number[],
    };
  }, [mode, shapeNodes, shapeEdges, collapsed, cols, canvasSize, hostScope, aspect, qpsByKey, infraExpandId, hideOffline, showCrossLinks, expandedSections, componentCatalog]);
  const { keyById, foldKey, drawn, layout, members, regionOfKey } = view;
  const unobservedNodes = useMemo(
    () => view.unobservedIds
      .map(id => byId.get(id))
      .filter((node): node is TopoNode => node !== undefined && (!hideOffline || !goneState(node.presence?.state))),
    [view.unobservedIds, byId, hideOffline],
  );

  // Auto-expand the `+N` section if a searched or selected component is folded inside it.
  useEffect(() => {
    if (mode !== 'infra') return;
    const targets = [selectedId, locate?.id].filter((id): id is number => id != null);
    const toExpand = targets
      .filter(id => view.hiddenSectionOfNode.has(id))
      .map(id => view.sectionKeyOfNode.get(id))
      .filter((secId): secId is string => Boolean(secId) && !expandedSections.has(secId!));
    if (toExpand.length === 0) return;
    setExpandedSections(prev => {
      const next = new Set(prev);
      for (const secId of toExpand) next.add(secId);
      return next;
    });
  }, [mode, selectedId, locate, view.hiddenSectionOfNode, view.sectionKeyOfNode, expandedSections]);

  // A collapsed layer's count and worst status follow every refresh, like a frame's; the health of what is gone is of when it was last seen, so it does not count.
  const groups = useMemo(() => {
    const result = new Map<string, GroupData>();
    for (const node of nodes) {
      const key = keyById.get(node.id);
      if (!key?.startsWith('group-')) continue;
      const group = result.get(key) ?? { layer: node.layer, count: 0, abnormal: 0, status: 'ok' as NodeStatus, compact: mode === 'infra' };
      group.count += 1;
      result.set(key, group);
      if (goneState(node.presence?.state)) continue;
      if (node.status === 'bad' || node.status === 'warn') group.abnormal += 1;
      if (severity[node.status] > severity[group.status]) group.status = node.status;
    }
    return result;
  }, [nodes, keyById, mode]);
  const regionHealth = useMemo(() => {
    const result = new Map<string, NodeStatus>();
    for (const node of nodes) {
      const key = keyById.get(node.id);
      const region = key && (key.startsWith('peer-') || key.startsWith('box-') ? key : regionOfKey.get(key));
      if (!region || goneState(node.presence?.state)) continue;
      const worst = result.get(region) ?? 'ok';
      result.set(region, severity[node.status] > severity[worst] ? node.status : worst);
    }
    return result;
  }, [nodes, keyById, regionOfKey]);

  // React Flow re-renders a node when its object changes, so an unchanged node keeps last time's object.
  const nodeCache = useRef(new Map<string, { look: string; node: FlowNode }>());
  const baseNodes = useMemo<FlowNode[]>(() => {
    const next = new Map<string, { look: string; node: FlowNode }>();
    const result: FlowNode[] = [];
    const keep = (look: string, node: FlowNode) => {
      const old = nodeCache.current.get(node.id);
      const same = old && old.look === look && old.node.position.x === node.position.x && old.node.position.y === node.position.y
        && old.node.selected === node.selected && old.node.width === node.width && old.node.height === node.height;
      const chosen = same ? old.node : node;
      next.set(node.id, { look, node: chosen });
      result.push(chosen);
    };

    // Call-flow column role guides and application swimlanes.
    for (const header of layout.columnHeaders ?? []) {
      keep(header.role, {
        id: `colhead-${header.role}`,
        type: 'colHead',
        position: { x: header.x, y: 0 },
        data: { role: header.role },
        selectable: false,
        focusable: false,
        width: header.width,
        height: 22,
        zIndex: -2,
      });
    }
    const appGroupByKey = new Map(view.appGroups.map(g => [g.key, g]));
    for (const frame of layout.appFrames ?? []) {
      const info = appGroupByKey.get(frame.key);
      if (!info) continue;
      const appNode = byId.get(info.id) ?? info.node;
      let unhealthyCount = 0;
      let worst: NodeStatus = 'ok';
      for (const mk of info.memberKeys) {
        const nid = Number(mk);
        const member = Number.isInteger(nid) ? byId.get(nid) : undefined;
        if (!member || goneState(member.presence?.state)) continue;
        if (member.status === 'bad' || member.status === 'warn') unhealthyCount += 1;
        if (severity[member.status] > severity[worst]) worst = member.status;
      }
      if (!goneState(appNode.presence?.state) && severity[appNode.status] > severity[worst]) worst = appNode.status;
      keep(`${nodeLook(appNode, now)}|${info.memberKeys.length}|${unhealthyCount}|${worst}`, {
        id: frame.key,
        type: 'appGroup',
        position: { x: frame.x, y: frame.y },
        data: { app: appNode, memberCount: info.memberKeys.length, unhealthyCount, status: worst },
        selectable: false,
        focusable: false,
        width: frame.width,
        height: frame.height,
        zIndex: -1,
      });
    }

    const boxes = new Map(view.boxes.map(item => [item.key, item]));
    const hostNameCounts = new Map<string, number>();
    for (const item of view.boxes) {
      const lower = item.host.name.toLowerCase();
      hostNameCounts.set(lower, (hostNameCounts.get(lower) ?? 0) + 1);
    }
    for (const peer of view.peers) {
      const lower = peer.host.name.toLowerCase();
      hostNameCounts.set(lower, (hostNameCounts.get(lower) ?? 0) + 1);
    }
    for (const frame of layout.frames ?? []) {
      const item = boxes.get(frame.key);
      const host = item ? byId.get(item.host.id) ?? item.host : undefined;
      const inside = regionHealth.get(frame.key) ?? 'ok';
      const hostOwn = host?.host?.health;
      const ownStatus: NodeStatus = (hostOwn === 'ok' || hostOwn === 'warn' || hostOwn === 'bad' || hostOwn === 'unknown')
        ? hostOwn
        : (host && !goneState(host.presence?.state) ? host.status : 'ok');
      const status = host && severity[ownStatus] > severity[inside] ? ownStatus : inside;
      const count = item ? item.count : view.sharedCount;
      const focused = hostScope !== null && host?.id === hostScope;
      const duplicate = host ? (hostNameCounts.get(host.name.toLowerCase()) ?? 0) > 1 : false;
      const folded = [...collapsed].join(',');
      const sharedNodes = (item?.sharedNodes ?? []).map(sn => byId.get(sn.id) ?? sn);
      const sharedSig = sharedNodes.map(sn => `${sn.id}:${sn.status}`).join(',');
      const sections = item?.sections ?? [];
      const abnormalCount = item?.abnormalCount ?? 0;
      const foldedHosts = item?.foldedHosts ?? [];
      const empty = Boolean(item?.empty && hostScope === null);
      const bandSig = frame.bands.map(band => `${band.section ?? band.layer}:${band.y}:${band.height}:${band.count}:${band.hiddenCount ?? 0}:${band.expanded ? 1 : 0}:${band.moreY ?? ''}`).join(' ');
      keep(`${host ? nodeLook(host, now) : ''}|${status}|${count}|${abnormalCount}|${focused}|${duplicate}|${folded}|${empty}|${sharedSig}|${foldedHosts.map(h => h.id).join(',')}|${bandSig}`, {
        id: frame.key, type: 'box', position: { x: frame.x, y: frame.y },
        data: { boxKey: frame.key, host, status: host ? status : 'ok', count, focused, duplicate, alone: view.boxes.length === 0, empty, sharedNodes, sections, abnormalCount, foldedHosts, bands: frame.bands, collapsed: folded },
        selectable: false, focusable: false, width: frame.width, height: frame.height, zIndex: -1,
      });
    }
    for (const peer of view.peers) {
      const position = layout.positions.get(peer.key);
      if (!position) continue;
      const host = byId.get(peer.host.id) ?? peer.host;
      const inside = regionHealth.get(peer.key) ?? 'ok';
      const status = !goneState(host.presence?.state) && severity[host.status] > severity[inside] ? host.status : inside;
      const links = drawn.filter(edge => edge.source === peer.key || edge.target === peer.key).reduce((sum, edge) => sum + (members.get(edge.id)?.length ?? 0), 0);
      const duplicate = (hostNameCounts.get(host.name.toLowerCase()) ?? 0) > 1;
      keep(`${nodeLook(host, now)}|${status}|${links}|${duplicate}`, {
        id: peer.key, type: 'peer', position, data: { host, status, links, duplicate },
        selectable: false, focusable: false, width: NODE_W, height: PEER_H, zIndex: nodeZ,
      });
    }
    for (const { layer, x, y } of layout.labels) {
      keep(String(collapsed.has(layer)), {
        id: `layer-${layer}`, type: 'layer', position: { x, y }, data: { layer, collapsed: collapsed.has(layer) },
        selectable: false, focusable: false, width: 110, height: 18,
      });
    }
    const compW = mode === 'infra' ? INFRA_NODE_W : NODE_W;
    const compH = mode === 'infra' ? INFRA_NODE_H : NODE_H;
    for (const [key, group] of groups) {
      const position = layout.positions.get(key);
      if (position) keep(`${group.count}|${group.abnormal}|${group.status}|${group.compact ? 1 : 0}`, { id: key, type: 'group', position, data: group, selectable: false, focusable: false, width: compW, height: compH, zIndex: nodeZ });
    }
    const labels = frameLabels(nodes, view.boxes, regionOfKey);
    for (const node of nodes) {
      const key = String(node.id);
      const position = layout.positions.get(key);
      if (!position) continue;
      const { label, port } = labels.get(node.id) ?? {};
      const apm = apmOverlay.resolveNode(node);
      const cardW = mode === 'flow' ? adaptiveCardWidth(label ?? node.name) : INFRA_NODE_W;
      const apmSig = apm ? `${apm.rps ?? ''},${apm.errorRate ?? ''},${apm.p99Ms ?? ''}` : '';
      keep(`${nodeLook(node, now)}|${label ?? ''}|${port ?? ''}|${cardW}|${compH}|${apmSig}|${mode}`, { id: key, type: 'topo', position, data: { node, now, label, port, apm, compact: mode === 'infra' }, selected: boxSelected.has(node.id), focusable: false, width: cardW, height: compH, zIndex: nodeZ });
    }
    nodeCache.current = next;
    return result;
  }, [layout, groups, nodes, now, collapsed, boxSelected, view, byId, regionHealth, hostScope, drawn, members, regionOfKey, apmOverlay, mode]);

  // Relayout animation. The plan is made before the browser paints the new layout, so the first
  // frame already shows the starting places and the edges are already out of sight.
  const fitted = useRef<string | null>(null);
  const shown = useRef<Shown | null>(null);
  const [relayout, setRelayout] = useState<Relayout | null>(null);
  // Only a new layout starts an animation.
  useLayoutEffect(() => {
    const previous = shown.current;
    shown.current = { layout, nodes: new Map(baseNodes.map(node => [node.id, node])), foldKey };
    // No animation for the first layout, or before the first fit (the canvas is still finding its width).
    if (!previous || samePlaces(previous.layout, layout) || fitted.current === null || motionMs('slow') === 0) return;
    setRelayout(planRelayout(previous, layout, foldKey));
  }, [layout]);
  useEffect(() => {
    if (shown.current) shown.current.nodes = new Map(baseNodes.map(node => [node.id, node]));
  }, [baseNodes]);
  useEffect(() => {
    if (!relayout) return;
    if (relayout.phase === 0) {
      let inner = 0;
      const outer = requestAnimationFrame(() => { inner = requestAnimationFrame(() => setRelayout({ ...relayout, phase: 1 })); });
      return () => { cancelAnimationFrame(outer); cancelAnimationFrame(inner); };
    }
    const timer = window.setTimeout(() => setRelayout(null), motionMs('slow') + 40);
    return () => window.clearTimeout(timer);
  }, [relayout]);

  const flowNodes = useMemo<FlowNode[]>(() => {
    if (!relayout) return baseNodes;
    const result = baseNodes.map(node => {
      const start = relayout.phase === 0 ? relayout.starts.get(node.id) : undefined;
      const enter = relayout.enter.has(node.id);
      if (!start && !enter) return node;
      return { ...node, position: start ?? node.position, data: enter ? { ...node.data, enter: true } : node.data } as FlowNode;
    });
    for (const ghost of relayout.ghosts) {
      result.push({
        ...ghost.node, id: `ghost-${ghost.node.id}`, selected: false, selectable: false,
        position: relayout.phase === 0 ? ghost.from : ghost.to,
        data: { ...ghost.node.data, exit: relayout.phase === 1 },
      } as FlowNode);
    }
    return result;
  }, [baseNodes, relayout]);

  // Edges keep their objects too unless their path or look changes.
  const presenceById = useMemo(() => new Map(edges.map(edge => [edge.id, edge.presence.state])), [edges]);
  const relationById = useMemo(() => new Map(edges.map(edge => [edge.id, edge.relation])), [edges]);
  const edgeById = useMemo(() => new Map(edges.map(edge => [edge.id, edge])), [edges]);
  const edgeCache = useRef(new Map<string, Edge>());
  const flowEdges = useMemo<Edge[]>(() => {
    const next = new Map<string, Edge>();
    const linkById = new Map(view.links.map(link => [link.id, link]));
    const tcpOnly = (edge: DrawnEdge) => mode === 'flow' && edge.ids.every(id => relationById.get(id) === 'talks_to');
    const traffic = (edge: DrawnEdge) => !tcpOnly(edge) && (edge.family === 'flow' || edge.family === 'member' || (edge.family === 'bundle' && edge.kind === 'call'));
    const live = drawn.filter(traffic).length <= maxLiveEdges;

    // Pre-compute fan-out stagger ratios for flow edges from the same source so edge pills do not stack.
    const staggerRatio = new Map<string, number>();
    if (mode === 'flow') {
      const bySource = new Map<string, DrawnEdge[]>();
      for (const edge of drawn) {
        if (!traffic(edge)) continue;
        const list = bySource.get(edge.source) ?? [];
        list.push(edge);
        bySource.set(edge.source, list);
      }
      const ratios = [0.46, 0.62, 0.36, 0.56];
      for (const list of bySource.values()) {
        if (list.length <= 1) continue;
        list.sort((a, b) => (layout.positions.get(a.target)?.y ?? 0) - (layout.positions.get(b.target)?.y ?? 0));
        list.forEach((edge, idx) => staggerRatio.set(edge.id, ratios[idx % ratios.length]));
      }
    }

    const result = drawn.flatMap(edge => {
      // A drawn line stands for one or more relations: gone when every one is, unknown when none is seen and one cannot be looked at.
      const states = edge.ids.map(id => presenceById.get(id));
      let className: string;
      let data: RouteData | undefined;
      const stands = edge.ids.map(id => edgeById.get(id));
      const manual = manualLook(stands);
      const metric = apmOverlay.resolveDrawnEdge(edge, edgeById, byId);
      const health = edgeHealthLevel(metric);
      const healthClass = health === 'bad' ? ' topo-edge-bad' : health === 'warn' ? ' topo-edge-warn' : '';
      const selectedClass = selectedEdgeId === edge.id ? ' topo-edge-selected' : '';
      const expandedClass = view.expandedEdgeIds.has(edge.id) ? ' topo-edge-expanded' : '';
      // A hand-made line is dash-dotted and carries no traffic dots; any line with a hand-made relation in it is pinned.
      const marks = `${manual === 'only' ? ' topo-manual' : ''}${manual ? ' topo-pinned' : ''}`;
      if (edge.family === 'bundle') {
        const relations = edge.ids.map(id => relationById.get(id));
        const family = edge.kind === 'call' ? 'flow' : relations.every(item => item === 'connects') ? 'link' : relations.every(item => item === 'monitors') ? 'watch' : 'deploy';
        const look = family === 'flow' ? bundleLook(states) : edgeLook(states);
        // Derive bundle health from its APM metric or member endpoints so cross-host issues surface without text pills.
        let bundleHealth: 'ok' | 'warn' | 'bad' = health;
        for (const raw of stands) {
          if (!raw) continue;
          const fs = byId.get(raw.from);
          const ts = byId.get(raw.to);
          if ((fs && !goneState(fs.presence?.state) && fs.status === 'bad') || (ts && !goneState(ts.presence?.state) && ts.status === 'bad')) {
            bundleHealth = 'bad';
            break;
          }
          if (bundleHealth === 'ok' && ((fs && !goneState(fs.presence?.state) && fs.status === 'warn') || (ts && !goneState(ts.presence?.state) && ts.status === 'warn'))) {
            bundleHealth = 'warn';
          }
        }
        const bHealthClass = bundleHealth === 'bad' ? ' topo-edge-bad' : bundleHealth === 'warn' ? ' topo-edge-warn' : '';
        className = `topo-edge topo-bundle topo-${family}${look}${marks}${bHealthClass}${selectedClass}`;
        const path = layout.paths?.get(edge.id);
        const count = linkById.get(edge.id)?.count ?? edge.ids.length;
        if (path) {
          const fallbackWidth = family === 'flow' ? Math.min(4.5, 1.6 + Math.log2(count) * 0.8) : undefined;
          data = {
            ...path,
            count,
            isBundle: true,
            bundleHealth,
            metric,
            hit: true,
            selected: selectedEdgeId === edge.id,
            width: metric ? edgeWidthByRps(metric.rps, fallbackWidth ?? 1.8) : fallbackWidth,
            live: live && family === 'flow' && look === '' && manual !== 'only' ? ((edge.forward ?? 0) > 0 ? 'forward' : 'backward') : undefined,
            pin: manual ? path.mid : undefined,
          };
        }
      } else {
        const look = edgeLook(states);
        const isFlow = traffic(edge);
        const weak = tcpOnly(edge) && manual !== 'only' ? ' topo-watch' : '';
        className = `topo-edge topo-${edge.family}${weak}${look}${marks}${healthClass}${selectedClass}${expandedClass} topo-tipped`;
        const route = layout.routes?.get(edge.id);
        const ratio = staggerRatio.get(edge.id);
        const mid = layout.paths?.get(edge.id)?.mid ?? (route ? (ratio !== undefined ? routePointAt(route, ratio) : routeMid(route)) : undefined);
        const path = layout.paths?.get(edge.id) ?? (route ? routePath(route) : undefined);
        if (path) {
          data = {
            ...path,
            mid,
            metric,
            pillQuiet: health === 'ok',
            selected: selectedEdgeId === edge.id,
            width: metric && isFlow ? edgeWidthByRps(metric.rps, 1.6) : undefined,
            live: live && isFlow && look === '' && manual !== 'only' ? 'forward' : undefined,
            pin: manual ? mid : undefined,
            hit: true,
          };
        }
      }
      if (!data) return [];
      const shape: Edge = { id: edge.id, source: edge.source, target: edge.target, type: 'route', className, data };
      const old = edgeCache.current.get(edge.id);
      const was = old?.data as RouteData | undefined;
      const metricSig = metric ? `${metric.rps ?? ''}|${metric.errorRate ?? ''}|${metric.p95Ms ?? ''}` : '';
      const wasSig = was?.metric ? `${was.metric.rps ?? ''}|${was.metric.errorRate ?? ''}|${was.metric.p95Ms ?? ''}` : '';
      const same = old && old.className === shape.className && old.source === shape.source && old.target === shape.target
        && was?.line === data.line && was?.arrow === data.arrow && was?.count === data.count && was?.live === data.live
        && was?.width === data.width && metricSig === wasSig
        && was?.bundleHealth === data.bundleHealth && was?.pillQuiet === data.pillQuiet && was?.selected === data.selected
        && was?.mid?.x === data.mid?.x && was?.mid?.y === data.mid?.y
        && was?.pin?.x === data.pin?.x && was?.pin?.y === data.pin?.y && was?.hit === data.hit;
      const flowEdge = same ? old : shape;
      next.set(edge.id, flowEdge);
      return [flowEdge];
    });
    edgeCache.current = next;
    return result;
  }, [drawn, layout, presenceById, relationById, edgeById, view.links, view.expandedEdgeIds, apmOverlay, byId, selectedEdgeId, mode]);

  const activeDirectNodeId = mode !== 'infra'
    ? null
    : hoveredNodeId !== null
      ? hoveredNodeId
      : selectedId !== null && byId.get(selectedId)?.kind !== 'host'
        ? selectedId
        : null;

  const directOverlay = useMemo(() => {
    if (mode !== 'infra' || activeDirectNodeId === null) {
      return { edges: [] as Edge[], drawn: [] as DrawnEdge[], edgeIds: new Set<string>(), faultEdgeIds: new Set<string>(), warnEdgeIds: new Set<string>(), litNodeKeys: new Set<string>() };
    }
    const rectOfComponent = (id: number): { rect: Rect; key: string } | null => {
      const k = keyById.get(id);
      if (k) {
        const pos = layout.positions.get(k);
        if (pos) return { rect: { x: pos.x, y: pos.y, w: INFRA_NODE_W, h: INFRA_NODE_H }, key: k };
      }
      const moreKey = view.hiddenSectionOfNode.get(id);
      if (moreKey) {
        const anchor = layout.moreAnchors?.get(moreKey);
        if (anchor) {
          const boxK = regionOfKey.get(String(id)) ?? moreKey.split('|')[1];
          return { rect: anchor, key: boxK };
        }
      }
      return null;
    };
    const matching = view.directRelations
      .filter(rel => rel.fromId === activeDirectNodeId || rel.toId === activeDirectNodeId)
      .sort((a, b) => {
        const peerA = byId.get(a.fromId === activeDirectNodeId ? a.toId : a.fromId);
        const peerB = byId.get(b.fromId === activeDirectNodeId ? b.toId : b.fromId);
        const sevDiff = (peerB ? severity[peerB.status] : 0) - (peerA ? severity[peerA.status] : 0);
        if (sevDiff !== 0) return sevDiff;
        const flowDiff = (b.family === 'flow' ? 1 : 0) - (a.family === 'flow' ? 1 : 0);
        if (flowDiff !== 0) return flowDiff;
        return a.id < b.id ? -1 : a.id > b.id ? 1 : 0;
      })
      .slice(0, 24);

    const edgesOut: Edge[] = [];
    const drawnOut: DrawnEdge[] = [];
    const edgeIds = new Set<string>();
    const faultEdgeIds = new Set<string>();
    const warnEdgeIds = new Set<string>();
    const litNodeKeys = new Set<string>();
    const selfKey = keyById.get(activeDirectNodeId);
    if (selfKey) {
      litNodeKeys.add(selfKey);
      const selfReg = regionOfKey.get(selfKey);
      if (selfReg) litNodeKeys.add(selfReg);
    }

    for (const rel of matching) {
      const src = rectOfComponent(rel.fromId);
      const tgt = rectOfComponent(rel.toId);
      if (!src || !tgt) continue;
      if (src.rect.x === tgt.rect.x && src.rect.y === tgt.rect.y && src.rect.w === tgt.rect.w && src.rect.h === tgt.rect.h) continue;
      const drawnEdge: DrawnEdge = {
        id: `direct|${rel.id}`,
        source: src.key,
        target: tgt.key,
        family: rel.family,
        kind: rel.kind,
        ids: rel.edgeIds,
      };
      const states = rel.edgeIds.map(id => presenceById.get(id));
      const stands = rel.edgeIds.map(id => edgeById.get(id));
      const manual = manualLook(stands);
      const metric = apmOverlay.resolveDrawnEdge(drawnEdge, edgeById, byId);
      const health = edgeHealthLevel(metric);
      const fromNode = byId.get(rel.fromId);
      const toNode = byId.get(rel.toId);
      const endpointBad = fromNode?.status === 'bad' || toNode?.status === 'bad';
      const endpointWarn = fromNode?.status === 'warn' || toNode?.status === 'warn';
      const effectiveHealth = health === 'bad' || endpointBad ? 'bad' : (health === 'warn' || endpointWarn ? 'warn' : 'ok');
      const healthClass = effectiveHealth === 'bad' ? ' topo-edge-bad' : effectiveHealth === 'warn' ? ' topo-edge-warn' : '';
      const marks = `${manual === 'only' ? ' topo-manual' : ''}${manual ? ' topo-pinned' : ''}`;
      const isFlow = rel.family === 'flow' || rel.family === 'member';
      const look = edgeLook(states);
      const path = directCurvePath(src.rect, tgt.rect, isFlow);
      const className = `topo-edge topo-direct-curve topo-${rel.family}${look}${marks}${healthClass}${selectedEdgeId === drawnEdge.id ? ' topo-edge-selected' : ''} topo-tipped`;
      const data: RouteData = {
        ...path,
        metric,
        pillQuiet: effectiveHealth === 'ok',
        selected: selectedEdgeId === drawnEdge.id,
        width: metric && isFlow ? edgeWidthByRps(metric.rps, 1.5) : 1.5,
        hit: true,
      };
      edgesOut.push({
        id: drawnEdge.id,
        source: src.key,
        target: tgt.key,
        type: 'route',
        zIndex: 4,
        className,
        data,
      });
      drawnOut.push(drawnEdge);
      edgeIds.add(drawnEdge.id);
      if (effectiveHealth === 'bad') faultEdgeIds.add(drawnEdge.id);
      else if (effectiveHealth === 'warn') warnEdgeIds.add(drawnEdge.id);
      litNodeKeys.add(src.key);
      litNodeKeys.add(tgt.key);
      const srcReg = regionOfKey.get(String(rel.fromId)) ?? regionOfKey.get(src.key);
      const tgtReg = regionOfKey.get(String(rel.toId)) ?? regionOfKey.get(tgt.key);
      if (srcReg) litNodeKeys.add(srcReg);
      if (tgtReg) litNodeKeys.add(tgtReg);
    }
    return { edges: edgesOut, drawn: drawnOut, edgeIds, faultEdgeIds, warnEdgeIds, litNodeKeys };
  }, [mode, activeDirectNodeId, view.directRelations, view.hiddenSectionOfNode, layout, keyById, regionOfKey, byId, presenceById, edgeById, apmOverlay, selectedEdgeId]);

  const renderedEdges = useMemo(
    () => (mode === 'infra' && directOverlay.edges.length > 0 ? [...flowEdges, ...directOverlay.edges] : flowEdges),
    [mode, flowEdges, directOverlay.edges],
  );
  const renderedDrawn = useMemo(
    () => (mode === 'infra' && directOverlay.drawn.length > 0 ? [...drawn, ...directOverlay.drawn] : drawn),
    [mode, drawn, directOverlay.drawn],
  );

  // While the impact of a newly selected node is loading, the previous highlight stays, so the
  // canvas fades once from one highlight to the next instead of lighting up everything in between.
  // An impact that could not be read leaves no highlight: the old one belongs to another node.
  const lastHighlight = useRef<ReturnType<typeof highlightOf> | null>(null);
  const highlight = useMemo(() => {
    if (selectedId === null) return (lastHighlight.current = null);
    if (impact?.node_id === selectedId) lastHighlight.current = highlightOf(impact, edges);
    else if (!impactPending) lastHighlight.current = null;
    return lastHighlight.current;
  }, [selectedId, impact, impactPending, edges]);

  /**
   * Selection impact, infra hover/select direct curves, or active anomaly chain highlight as one
   * small stylesheet so no React nodes re-render.
   */
  const highlightCss = useMemo(() => {
    const scope = '.picus-topo';
    const pathRule = (ids: Set<string>, stroke: string, width: number, z: number) => (ids.size === 0 ? '' :
      `${scope} .react-flow__edge.topo-edge:is(${byIds(ids)}){opacity:1}` +
      `${scope} .react-flow__edge.topo-edge.topo-edge:is(${byIds(ids)}) .react-flow__edge-path{stroke:${stroke};stroke-width:max(${width}px,var(--topo-w,0px));stroke-dasharray:none;opacity:1}` +
      `${scope} .react-flow__edge.topo-edge.topo-edge:is(${byIds(ids)}) .topo-arrow{fill:${stroke};opacity:1}` +
      `${scope} .react-flow__edge.topo-edge.topo-edge:is(${byIds(ids)}) .topo-count rect{stroke:${stroke}}` +
      `${scope} .react-flow__edge.topo-edge.topo-edge:is(${byIds(ids)}) .topo-dots{display:none}` +
      `${scope} .react-flow__edges svg:has(> :is(${byIds(ids)})){z-index:${z}!important}`);

    if (mode === 'infra' && activeDirectNodeId !== null) {
      const selected = selectedId !== null ? keyById.get(selectedId) : undefined;
      let css = selected
        ? `${scope} .react-flow__node[data-id="${CSS.escape(selected)}"] .topo-node{box-shadow:0 0 0 2px var(--topo-ring,var(--color-accent)),0 0 0 4px var(--color-accent)}`
        : '';
      if (directOverlay.edgeIds.size === 0) return css;
      const normalIds = new Set([...directOverlay.edgeIds].filter(id => !directOverlay.faultEdgeIds.has(id) && !directOverlay.warnEdgeIds.has(id)));
      css += `${scope} .react-flow__node{--topo-dim:.35}${scope} .react-flow__edge{opacity:.15}`;
      css += `${scope} .react-flow__node:is(${byIds(directOverlay.litNodeKeys)}){--topo-dim:1}`;
      // The cards fill the hosts, so direct curves lie above them (nodeZ + 1); they take no
      // pointer events, so moving across a curve keeps the hover on the card below.
      const over = nodeZ + 1;
      css += pathRule(normalIds, 'var(--color-accent-fg)', 1.7, over)
        + pathRule(directOverlay.warnEdgeIds, 'var(--color-warn)', 2, over)
        + pathRule(directOverlay.faultEdgeIds, 'var(--color-bad)', 2.5, over)
        + `${scope} .react-flow__edge.topo-direct-curve{pointer-events:none}`
        + `${scope} .react-flow__edge.topo-direct-curve.topo-edge.topo-edge.topo-edge .react-flow__edge-path{stroke-dasharray:7 5;animation:topo-direct-flow .9s linear infinite}`;
      return css;
    }

    if (selectedId !== null) {
      const selected = keyById.get(selectedId);
      let css = selected
        ? `${scope} .react-flow__node[data-id="${CSS.escape(selected)}"] .topo-node{box-shadow:0 0 0 2px var(--topo-ring,var(--color-accent)),0 0 0 4px var(--color-accent)}`
        : '';
      const lit = new Set<string>();
      if (highlight) {
        for (const id of highlight.lit) {
          const key = keyById.get(id);
          if (key) {
            lit.add(key);
            const reg = regionOfKey.get(key);
            if (reg) lit.add(reg);
          }
        }
      }
      if (selected) {
        lit.add(selected);
        const selReg = regionOfKey.get(selected);
        if (selReg) lit.add(selReg);
      }
      const fault = new Set<string>();
      const affected = new Set<string>();
      const revealed = new Set<string>();
      for (const edge of drawn) {
        if (highlight && edge.ids.some(id => highlight.fault.has(id))) {
          fault.add(edge.id);
        } else if (highlight && edge.ids.some(id => highlight.onPath.has(id))) {
          affected.add(edge.id);
        } else if (view.expandedEdgeIds.has(edge.id)) {
          revealed.add(edge.id);
          lit.add(edge.source);
          lit.add(edge.target);
          const srcReg = regionOfKey.get(edge.source);
          const tgtReg = regionOfKey.get(edge.target);
          if (srcReg) lit.add(srcReg);
          if (tgtReg) lit.add(tgtReg);
        }
      }
      if (!highlight && revealed.size === 0) return css;
      css += `${scope} .react-flow__node{--topo-dim:.56}${scope} .react-flow__edge{opacity:.36}`;
      css += `${scope} .react-flow__node:is(${byIds(lit)}){--topo-dim:1}`;
      css += pathRule(revealed, 'var(--color-accent-fg)', 1.8, 1)
        + pathRule(affected, 'var(--color-warn)', 2, 1)
        + pathRule(fault, 'var(--color-bad)', 3, 2);
      return css;
    }

    if (anomalyHighlight && anomalyHighlight.affectedNodeIds.size > 0) {
      const lit = new Set<string>();
      for (const id of anomalyHighlight.affectedNodeIds) {
        const key = keyById.get(id);
        if (key) {
          lit.add(key);
          const reg = regionOfKey.get(key);
          if (reg) lit.add(reg);
        }
      }
      const fault = new Set<string>();
      const affected = new Set<string>();
      for (const edge of drawn) {
        if (edge.ids.some(id => anomalyHighlight.faultEdgeIds.has(id))) fault.add(edge.id);
        else if (edge.ids.some(id => anomalyHighlight.affectedEdgeIds.has(id))) affected.add(edge.id);
      }
      if (lit.size === 0) return '';
      let css = `${scope} .react-flow__node{--topo-dim:.68}${scope} .react-flow__edge{opacity:.45}`;
      css += `${scope} .react-flow__node:is(${byIds(lit)}){--topo-dim:1}`;
      css += pathRule(affected, 'var(--color-warn)', 2.2, 1) + pathRule(fault, 'var(--color-bad)', 3, 2);
      return css;
    }

    return '';
  }, [mode, activeDirectNodeId, directOverlay, selectedId, highlight, anomalyHighlight, keyById, regionOfKey, drawn, view.expandedEdgeIds]);

  // The nodes hidden while what is gone is hidden (only needed in flow mode; infra filters up front).
  const hiddenIds = useMemo(() => new Set(hideOffline && mode === 'flow' ? nodes.filter(node => goneState(node.presence?.state)).map(node => node.id) : []), [hideOffline, mode, nodes]);
  // What is no longer seen, hidden in place: a stylesheet fades it out and lets clicks through, and
  // the layout, made from every node, does not move.
  const hiddenCss = useMemo(() => {
    if (!hideOffline || mode === 'infra') return '';
    // A node folded into a group (or a chip, or a frame of its own) is not hidden: that stands for more.
    const nodeKeys = new Set([...hiddenIds].flatMap(id => (keyById.get(id) === String(id) ? [String(id)] : [])));
    // A line goes with what it joins: gone itself, or ending at a hidden node.
    const edgeKeys = drawn.filter(edge => edge.ids.every(id => goneState(presenceById.get(id))) || nodeKeys.has(edge.source) || nodeKeys.has(edge.target)).map(edge => edge.id);
    const scope = '.picus-topo';
    let css = '';
    // visibility also takes it out of the tab order and the accessibility tree; it fades with opacity.
    const hide = 'opacity:0;visibility:hidden;pointer-events:none;transition:opacity var(--motion-base) var(--ease-smooth),visibility 0s linear var(--motion-base)';
    if (nodeKeys.size) css += `${scope} .react-flow__node:is(${byIds(nodeKeys)}){${hide}}`;
    // As specific as the highlight's edge rules, so a lit edge fades out too.
    if (edgeKeys.length) css += `${scope} .react-flow__edge.topo-edge.topo-edge:is(${byIds(edgeKeys)}){${hide}}`;
    return css;
  }, [hideOffline, mode, hiddenIds, drawn, keyById, presenceById]);

  // The page's callbacks change identity with the URL; the nodes get fixed ones that forward to the latest.
  const latest = useRef({ onSelect, onToggleLayer, onToggleSection: toggleSection, onScopeHost });
  latest.current = { onSelect, onToggleLayer, onToggleSection: toggleSection, onScopeHost };
  const actions = useMemo<CanvasActions>(() => ({
    onSelect: id => latest.current.onSelect(id),
    onToggleLayer: layer => latest.current.onToggleLayer(layer),
    onToggleSection: sectionId => latest.current.onToggleSection(sectionId),
    onScopeHost: id => latest.current.onScopeHost(id),
  }), []);

  // Shift-drag box selection. Only a box adds to the selection: a plain click on a node opens its
  // detail instead, which the page treats as leaving the box selection.
  const boxing = useRef(false);
  const onNodesChange = (changes: NodeChange<FlowNode>[]) => {
    let next: Set<number> | null = null;
    for (const change of changes) {
      if (change.type !== 'select') continue;
      const id = Number(change.id);
      // A hidden node is not picked up by a box drawn over its place.
      if (!Number.isInteger(id) || (change.selected && (!boxing.current || hiddenIds.has(id))) || change.selected === boxSelected.has(id)) continue;
      next ??= new Set(boxSelected);
      if (change.selected) next.add(id);
      else next.delete(id);
    }
    if (next) onBoxSelect([...next]);
  };

  // Fit the view when the filters change, when the canvas width changes the row length (and on the
  // first graph), never on a refresh.
  const fitKey = `${filterKey}|${mode === 'infra' ? `${canvasSize.width}x${canvasSize.height}` : cols}|${aspect}`;
  const hasNodes = nodes.length > 0;
  const fitOptsRef = useRef({ minZoom: minFitZoomInfra, primaryIds: undefined as string[] | undefined });
  fitOptsRef.current = {
    minZoom: mode === 'flow' ? minFitZoomFlow : minFitZoomInfra,
    primaryIds: layout.primaryKeys,
  };
  useEffect(() => {
    if (!hasNodes || fitted.current === fitKey) return;
    const first = fitted.current === null;
    let timer: number | undefined;
    let cancelled = false;
    // React Flow takes the nodes into its own store a moment after this render; fitting before
    // that fits nothing. The key is marked as fitted only once a fit really happened, so an effect
    // that is cleaned up before its fit ran tries again.
    const attempt = (left: number) => {
      // A node located in the meantime (its layer just expanded) took the view; the fit would undo that.
      if (fitted.current === fitKey) return;
      const retry = () => {
        if (left > 0) timer = window.setTimeout(() => attempt(left - 1), 50);
      };
      if (cancelled) return;
      const motion = first ? { duration: 0 } : viewMotion('slow');
      if (fitDrawing(flow, box.current, { ...motion, ...fitOptsRef.current })) {
        fitted.current = fitKey;
        // A selected node (the page may have opened on one) is not left out of sight by the fit.
        requestAnimationFrame(() => revealRef.current());
      }
      else retry();
    };
    timer = window.setTimeout(() => attempt(20), 0);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [fitKey, hasNodes, flow]);

  /** Where a canvas key is drawn: a node's or chip's place, an application swimlane, or a machine's header. */
  const placeOf = (key: string): { x: number; y: number; w: number; h: number } | undefined => {
    const position = layout.positions.get(key);
    const chip = key.startsWith('peer-');
    if (position) {
      return {
        ...position,
        w: mode === 'infra' && !chip ? INFRA_NODE_W : NODE_W,
        h: chip ? PEER_H : mode === 'infra' ? INFRA_NODE_H : NODE_H,
      };
    }
    const appFrame = layout.appFrames?.find(item => item.key === key);
    if (appFrame) return { x: appFrame.x, y: appFrame.y, w: Math.min(appFrame.width, 320), h: 40 };
    const frame = layout.frames?.find(item => item.key === key);
    return frame && { x: frame.x, y: frame.y, w: mode === 'infra' ? frame.width : Math.min(frame.width, 320), h: mode === 'infra' ? HOST_CARD_HEAD : 44 };
  };
  const centerOn = (key: string, zoom: number) => {
    const element = box.current;
    const place = placeOf(key);
    if (!place || !element?.clientWidth || !element.clientHeight || !flow.viewportInitialized) return;
    const x = place.x + place.w / 2;
    const y = place.y + place.h / 2;
    if (zoom > 0 && [x, y, zoom].every(Number.isFinite)) {
      void flow.setCenter(x, y, { zoom, ...viewMotion('slow') });
    }
  };

  // A node picked in the search box goes to the middle of the view, close enough to read.
  const located = useRef(0);
  useEffect(() => {
    const key = locate ? keyById.get(locate.id) : undefined;
    if (!locate || locate.seq === located.current || !key || !placeOf(key)) return;
    located.current = locate.seq;
    if (fitted.current !== null) fitted.current = fitKey;
    centerOn(key, Math.max(flow.getZoom(), 1));
    // Handled once its node is laid out: its layer may have just been expanded.
  }, [locate, layout]);

  // A node selected some other way (the impact list, a new node, a link) is brought into view if it is off screen.
  const reveal = () => {
    if (selectedId === null || !box.current) return;
    const key = keyById.get(selectedId);
    const place = key && placeOf(key);
    if (!key || !place) return;
    const { x, y, zoom } = flow.getViewport();
    const left = place.x * zoom + x;
    const top = place.y * zoom + y;
    const { clientHeight } = box.current;
    // The detail panel floats over the canvas's right edge on a wide screen.
    const clientWidth = box.current.clientWidth - (window.matchMedia('(min-width: 64rem)').matches ? panelWidth : 0);
    if (left >= 0 && top >= 0 && left + place.w * zoom <= clientWidth && top + place.h * zoom <= clientHeight) return;
    centerOn(key, zoom);
  };
  const revealRef = useRef(reveal);
  revealRef.current = reveal;
  // Only a change of selection moves the view; a relayout of the same selection does not.
  useEffect(() => reveal(), [selectedId]);

  // Hover: the pointer's node or bundle and what it touches lit, the rest faded (while nothing is selected).
  const hover = useMemo(hoverStore, []);
  useEffect(() => hover.set(null), [view, hover]);
  const where = (event: { clientX: number; clientY: number }) => {
    const rect = box.current?.getBoundingClientRect();
    return { x: event.clientX - (rect?.left ?? 0), y: event.clientY - (rect?.top ?? 0) };
  };
  const hoverable = (node: FlowNode) => node.type === 'topo' || node.type === 'group' || node.type === 'peer';

  // The legend shows semantic edge categories present on screen.
  const looks = useMemo(() => {
    const found = new Set<string>();
    for (const edge of renderedEdges) {
      const name = edge.className ?? '';
      if (name.includes('topo-manual')) found.add('manual');
      else if (name.includes('topo-edge-bad')) found.add('fault');
      else if (name.includes('topo-edge-warn')) found.add('warn');
      else if (name.includes('topo-bundle')) found.add('bundle');
      else if (/topo-(pend|dorm|off|unk|deploy|watch|link)/.test(name)) found.add('inactive');
      else found.add('flow');
    }
    if (highlight?.fault.size || anomalyHighlight?.faultEdgeIds.size || directOverlay.faultEdgeIds.size) found.add('fault');
    if ((highlight && highlight.onPath.size > highlight.fault.size) || (anomalyHighlight && anomalyHighlight.affectedEdgeIds.size > anomalyHighlight.faultEdgeIds.size) || directOverlay.warnEdgeIds.size) found.add('warn');
    return found;
  }, [renderedEdges, highlight, anomalyHighlight, directOverlay]);
  const laidOutCount = mode === 'flow' ? nodes.length - view.unobservedIds.length : nodes.length;
  const minimap = mode === 'infra' ? view.boxes.length > 6 : laidOutCount > 36;
  return (
    <CanvasContext.Provider value={actions}>
      <div ref={box} className={`picus-topo relative h-full min-h-[420px] w-full overflow-hidden ${mode === 'infra' ? 'topo-mode-infra' : ''} ${relayout ? 'topo-moving' : ''}`}>
        <style>{highlightCss + hiddenCss}</style>
        <ReactFlow<FlowNode, Edge>
          nodes={flowNodes}
          edges={renderedEdges}
          nodeTypes={nodeTypes}
          edgeTypes={edgeTypes}
          colorMode="dark"
          minZoom={0.1}
          maxZoom={2}
          nodesDraggable={false}
          nodesConnectable={false}
          nodesFocusable={false}
          edgesFocusable={false}
          selectionKeyCode="Shift"
          selectionMode={SelectionMode.Partial}
          multiSelectionKeyCode={null}
          onSelectionStart={() => { boxing.current = true; }}
          onSelectionEnd={() => { boxing.current = false; }}
          onNodesChange={onNodesChange}
          onNodeMouseEnter={(event, node) => {
            if (hoverable(node)) hover.set({ node: node.id, ...where(event) });
            if (mode === 'infra' && node.type === 'topo') {
              const nid = Number(node.id);
              if (Number.isInteger(nid)) setHoveredNodeId(nid);
            }
          }}
          onNodeMouseLeave={() => {
            hover.set(null);
            if (mode === 'infra') setHoveredNodeId(null);
          }}
          onEdgeMouseEnter={(event, edge) => hover.set({ edge: edge.id, ...where(event) })}
          onEdgeMouseMove={(event, edge) => hover.set({ edge: edge.id, ...where(event) })}
          onEdgeMouseLeave={() => hover.set(null)}
          onEdgeClick={(_event, edge) => {
            if (!onSelectEdge) return;
            const match = renderedDrawn.find(item => item.id === edge.id);
            if (!match) return;
            const hostName = (key: string) =>
              (key === SHARED ? t('host.shared') : undefined) ??
              view.boxes.find(b => b.key === key)?.host.name ??
              view.peers.find(p => p.key === key)?.host.name ??
              view.appGroups.find(a => a.key === key)?.node.name ??
              byId.get(Number(key))?.name ??
              key;
            onSelectEdge({
              drawnId: match.id,
              sourceLabel: hostName(match.source),
              targetLabel: hostName(match.target),
              edgeIds: match.ids,
            });
          }}
          onMoveStart={() => {
            hover.set(null);
            if (mode === 'infra') setHoveredNodeId(null);
          }}
          onlyRenderVisibleElements
          defaultEdgeOptions={{ interactionWidth: 0, selectable: false }}
          onPaneClick={() => {
            setHoveredNodeId(null);
            onSelect(null);
            onSelectEdge?.(null);
          }}
          proOptions={{ hideAttribution: true }}
          aria-label={t('canvas.label')}
        >
          <Background variant={BackgroundVariant.Dots} gap={22} size={1} />
          {minimap && (
            <MiniMap
              pannable
              zoomable
              className="max-sm:hidden"
              style={{ width: 184, height: 120 }}
              ariaLabel={t('canvas.minimap')}
              nodeClassName={node => {
                const item = node as FlowNode;
                if (item.type === 'layer' || item.type === 'colHead') return 'topo-mm-none';
                if (item.type === 'box' || item.type === 'appGroup') return 'topo-mm-box';
                if (item.type === 'peer') return 'topo-mm-device';
                return item.type === 'topo' && hiddenIds.has(item.data.node.id) ? 'topo-mm-none' : `topo-mm-${layerOf(item) ?? 'device'}`;
              }}
            />
          )}
        </ReactFlow>
        <ZoomScale target={box} mode={mode} />
        <HoverLayer
          store={hover}
          active={selectedId === null}
          suppressDim={mode === 'infra' && activeDirectNodeId !== null}
          drawn={renderedDrawn}
          links={view.links}
          members={members}
          byId={byId}
          edgeById={edgeById}
          now={now}
          hosts={view.boxes.concat(view.peers)}
          apmOverlay={apmOverlay}
          container={box}
        />
        <SearchBox nodes={nodes} onPick={onLocate} />
        <div className="absolute right-4 top-4 z-20">
          <Tooltip content={t('canvas.help')} side="left">
            <button type="button" aria-label={t('canvas.help')} className="motion-fast grid size-8 place-items-center rounded-lg border border-line-strong bg-panel text-dim transition-colors hover:text-fg">
              <CircleHelp size={16} strokeWidth={1.8} aria-hidden />
            </button>
          </Tooltip>
        </div>
        {/* Bottom left: compact dock for unobserved nodes (flow) or stale/empty hosts & shared objects (infra). */}
        {mode === 'flow' && unobservedNodes.length > 0 && (
          <UnobservedDock nodes={unobservedNodes} selectedId={selectedId} onSelect={onSelect} />
        )}
        {mode === 'infra' && hostScope === null && (view.dockHosts.length > 0 || view.dockShared.length > 0) && (
          <InfraDock dockHosts={view.dockHosts} dockShared={view.dockShared} selectedId={selectedId} onSelect={onSelect} />
        )}
        {/* Bottom right, under the minimap: the left edge belongs to the bands' names. */}
        <div className="absolute bottom-4 right-4 z-20 flex items-center gap-2">
          <Legend nodes={nodes} collapsed={collapsed} looks={looks} />
          <ZoomButtons onFit={() => fitDrawing(flow, box.current, { ...viewMotion('slow'), ...fitOptsRef.current })} />
        </div>
      </div>
    </CanvasContext.Provider>
  );
}

interface HoverProps {
  store: HoverStore;
  /** Lighting up neighbours only while nothing is selected: a selection shows its own impact. */
  active: boolean;
  /** In Host Card Map, direct component curves handle dimming directly. */
  suppressDim?: boolean;
  drawn: DrawnEdge[];
  links: HostLink[];
  members: Map<string, BundleMember[]>;
  byId: Map<number, TopoNode>;
  edgeById: Map<string, TopoEdge>;
  /** The server clock of the graph. */
  now: string;
  hosts: HostBox[];
  apmOverlay: ReturnType<typeof useTopologyApmOverlay>;
  container: RefObject<HTMLDivElement | null>;
}

/** One relation in a tooltip; `traffic` is when traffic last passed, for one gone quiet. */
type TipRow = {
  key: string;
  from: string;
  to: string;
  relation: string;
  manual: boolean;
  traffic: string | null;
  status?: NodeStatus;
};

type HoverTip =
  | {
      kind: 'node';
      node: TopoNode;
      subtitle: string;
      apm: NodeApmMetric | null;
      presence: string;
    }
  | {
      kind: 'edge';
      title: string;
      rows: TipRow[];
      single: boolean;
      metric: EdgeApmMetric | null;
      clickable: boolean;
    };

/** What the pointer rests on, lit with what it touches, and full node/edge/bundle details beside the pointer. */
function HoverLayer({ store, active, suppressDim = false, drawn, links, members, byId, edgeById, now, hosts, apmOverlay, container }: HoverProps) {
  const { t } = useTranslation('topology');
  const timezone = useTimezone();
  const hover = useSyncExternalStore(store.subscribe, store.get, store.get);
  // One hop out of every key: its nodes and its lines. A bundle joins the nodes inside its two ends.
  const around = useMemo(() => {
    const map = new Map<string, { nodes: Set<string>; edges: Set<string> }>();
    const at = (key: string) => {
      let entry = map.get(key);
      if (!entry) map.set(key, (entry = { nodes: new Set(), edges: new Set() }));
      return entry;
    };
    const inner = new Map(links.map(link => [link.id, link.inner]));
    for (const edge of drawn) {
      const [a, b] = inner.get(edge.id) ?? [[edge.source], [edge.target]];
      for (const [mine, theirs, end] of [[a, b, edge.target], [b, a, edge.source]] as const) {
        for (const key of mine) {
          const entry = at(key);
          entry.edges.add(edge.id);
          entry.nodes.add(end);
          for (const other of theirs) entry.nodes.add(other);
        }
      }
      for (const end of [edge.source, edge.target]) {
        const entry = at(end);
        entry.edges.add(edge.id);
        for (const key of [...a, ...b]) entry.nodes.add(key);
      }
    }
    return map;
  }, [drawn, links]);
  // Node and line ids may hold `|` (bundles do), so the two are kept apart by a character no id has.
  const point = hover ? `${hover.node ?? ''}\u0001${hover.edge ?? ''}` : '';

  const css = useMemo(() => {
    if (!point || !active || suppressDim) return '';
    const [node, edgeId] = point.split('\u0001');
    const scope = '.picus-topo';
    let nodes = new Set<string>();
    let lines = new Set<string>();
    if (node) {
      const entry = around.get(node);
      nodes = new Set([node, ...(entry?.nodes ?? [])]);
      lines = new Set(entry?.edges ?? []);
    } else if (edgeId) {
      const edge = drawn.find(item => item.id === edgeId);
      const inner = links.find(item => item.id === edgeId)?.inner;
      if (edge) {
        nodes = new Set([edge.source, edge.target, ...(inner?.flat() ?? [])]);
        lines = new Set([edge.id]);
      }
    }
    if (!lines.size) return '';
    return `${scope} .react-flow__node{--topo-dim:.56}${scope} .react-flow__edge.topo-edge{opacity:.36}`
      + `${scope} .react-flow__node:is(${byIds(nodes)}){--topo-dim:1}`
      + `${scope} .react-flow__edge.topo-edge:is(${byIds(lines)}){opacity:1}`;
  }, [point, active, around, drawn, links]);

  const tip = useMemo<HoverTip | null>(() => {
    if (!point) return null;
    const [nodeKey, edgeId] = point.split('\u0001');
    const nameOf = (key: string) =>
      (key === SHARED ? t('host.shared') : undefined) ??
      hosts.find(item => item.key === key)?.host.name ??
      byId.get(Number(key))?.name ??
      key;
    const nodeName = (id: number) => byId.get(id)?.name ?? String(id);
    const marksOf = (ids: string[]) => {
      const stands = ids.map(id => edgeById.get(id)).filter(item => item !== undefined);
      return { manual: stands.some(item => item.manual), traffic: stands.map(quietTraffic).find(at => at !== null) ?? null };
    };

    if (nodeKey && !nodeKey.startsWith('peer-') && !nodeKey.startsWith('group-')) {
      const nid = Number(nodeKey);
      const node = Number.isInteger(nid) ? byId.get(nid) : undefined;
      if (node) {
        return {
          kind: 'node',
          node,
          subtitle: subtitleOf(node),
          apm: goneState(node.presence?.state) ? null : apmOverlay.resolveNode(node),
          presence: presenceLine(node, now, t),
        };
      }
    }

    if (edgeId && !edgeId.startsWith('bundle|')) {
      const edge = drawn.find(item => item.id === edgeId);
      if (!edge) return null;
      const metric = apmOverlay.resolveDrawnEdge(edge, edgeById, byId);
      const rows: TipRow[] = edge.ids.flatMap(id => {
        const item = edgeById.get(id);
        if (!item) return [];
        return [{ key: id, from: nodeName(item.from), to: nodeName(item.to), relation: t(`relation.${item.relation}_out`), ...marksOf([id]) }];
      });
      const hasContent = Boolean(metric) || rows.some(row => row.manual || row.traffic);
      if (!hasContent) return null;
      return {
        kind: 'edge',
        title: `${nameOf(edge.source)} → ${nameOf(edge.target)}`,
        rows,
        single: true,
        metric,
        clickable: edge.family === 'flow' || Boolean(metric),
      };
    }

    const ids = edgeId.startsWith('bundle|')
      ? [edgeId]
      : nodeKey.startsWith('peer-')
        ? drawn.filter(edge => edge.family === 'bundle' && (edge.source === nodeKey || edge.target === nodeKey)).map(edge => edge.id)
        : [];
    if (!ids.length) return null;
    const rows: TipRow[] = ids.flatMap(id => (members.get(id) ?? []).map(member => {
      const fs = byId.get(member.from);
      const ts = byId.get(member.to);
      const worst: NodeStatus = (fs?.status === 'bad' || ts?.status === 'bad')
        ? 'bad'
        : (fs?.status === 'warn' || ts?.status === 'warn')
          ? 'warn'
          : 'ok';
      return {
        key: `${id}|${member.from}|${member.to}|${member.relation}`,
        from: nodeName(member.from),
        to: nodeName(member.to),
        relation: t(`relation.${member.relation}_out`),
        status: worst,
        ...marksOf(member.ids),
      };
    }));
    const edge = drawn.find(item => item.id === ids[0]);
    const title = nodeKey ? nameOf(nodeKey) : edge ? `${nameOf(edge.source)} ⇄ ${nameOf(edge.target)}` : '';
    return { kind: 'edge', title, rows, single: false, metric: null, clickable: false };
  }, [point, drawn, members, byId, edgeById, hosts, apmOverlay, now, t]);
  const width = container.current?.clientWidth ?? 0;
  const maxRows = 10;
  return (
    <>
      <style>{css}</style>
      {tip && hover && (
        <div
          role="tooltip"
          className="topo-tip pointer-events-none absolute z-30 w-max max-w-[440px] rounded-lg border border-line-strong bg-panel px-3 py-2 shadow-lg"
          style={{ left: Math.min(hover.x + 14, Math.max(8, width - 452)), top: hover.y + 14 }}
        >
          {tip.kind === 'node' ? (
            <div className="flex flex-col gap-1">
              <div className="flex items-center justify-between gap-3">
                <span className="font-mono text-[13px] font-semibold text-fg">{tip.node.name}</span>
                {!goneState(tip.node.presence?.state) && (
                  <span className={`inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-medium ${
                    tip.node.status === 'bad'
                      ? 'bg-bad-soft text-bad-text'
                      : tip.node.status === 'warn'
                        ? 'bg-warn-soft text-warn'
                        : 'bg-panel-2 text-muted'
                  }`}>
                    <span aria-hidden className={`topo-dot topo-dot-${tip.node.status === 'bad' ? 'bad' : tip.node.status === 'warn' ? 'warn' : 'ok'}`} />
                    {t(`status.${tip.node.status}`)}
                  </span>
                )}
              </div>
              <p className="text-xs leading-4 text-muted">{tip.subtitle}</p>
              {tip.apm && (tip.apm.rps !== null || tip.apm.p99Ms !== null || tip.apm.errorRate !== null) && (
                <div className="mt-0.5 flex flex-wrap items-center gap-3 font-mono text-xs tabular-nums text-fg">
                  {tip.apm.rps !== null && <span>{formatCompactRps(tip.apm.rps)}</span>}
                  {tip.apm.p99Ms !== null && <span>P99 {formatCompactMs(tip.apm.p99Ms)}</span>}
                  {tip.apm.errorRate !== null && (
                    <span className={tip.apm.errorRate >= 0.05 ? 'text-bad' : tip.apm.errorRate >= 0.01 ? 'text-warn' : 'text-muted'}>
                      {t('node.metricErr', { value: `${(tip.apm.errorRate * 100).toFixed(1)}%` })}
                    </span>
                  )}
                </div>
              )}
              {tip.presence && <p className="text-[11px] text-dim">{tip.presence}</p>}
            </div>
          ) : (
            <>
              <p className="mb-1.5 flex items-baseline justify-between gap-4 text-[13px] font-medium text-fg">
                <span className="truncate">{tip.title}</span>
                {!tip.single && <span className="shrink-0 tabular-nums text-dim">{t('host.links', { count: tip.rows.length })}</span>}
              </p>
              {tip.metric && (
                <div className="mb-1 flex flex-wrap items-center gap-3 font-mono text-xs tabular-nums text-fg">
                  {tip.metric.rps !== null && <span>{formatCompactRps(tip.metric.rps)}</span>}
                  {tip.metric.p95Ms !== null && <span>P95 {formatCompactMs(tip.metric.p95Ms)}</span>}
                  {tip.metric.errorRate !== null && (
                    <span className={tip.metric.errorRate >= 0.05 ? 'text-bad' : tip.metric.errorRate >= 0.01 ? 'text-warn' : 'text-muted'}>
                      {t('node.metricErr', { value: `${(tip.metric.errorRate * 100).toFixed(1)}%` })}
                    </span>
                  )}
                </div>
              )}
              <ul className="flex flex-col gap-0.5">
                {tip.rows.slice(0, maxRows).map(row => (
                  <li key={row.key} className="flex min-w-0 flex-col text-[13px] leading-5">
                    <span className="flex min-w-0 items-center gap-1.5">
                      {!tip.single && (
                        <>
                          {(row.status === 'bad' || row.status === 'warn') && <StatusDot status={row.status} />}
                          <span className="truncate text-muted">{row.from}</span>
                          <span aria-hidden className="shrink-0 text-dim">→</span>
                          <span className="truncate text-muted">{row.to}</span>
                        </>
                      )}
                      <span className={`${tip.single ? '' : 'ml-auto pl-3'} flex shrink-0 items-center gap-1 text-xs text-dim`}>
                        {row.manual && <span className="inline-flex items-center gap-0.5 text-accent-fg"><Pin size={11} strokeWidth={2.2} aria-hidden />{t('manual.badge')}</span>}
                        {row.manual && <span aria-hidden>·</span>}
                        {row.relation}
                      </span>
                    </span>
                    {row.traffic && (
                      <span className="text-xs text-dim">
                        {t('traffic.last')} <span className="tabular-nums text-muted">{formatAge(row.traffic, now)}</span> · <span className="tabular-nums">{siteTime(row.traffic, timezone)}</span>
                      </span>
                    )}
                  </li>
                ))}
              </ul>
              {tip.rows.length > maxRows && <p className="mt-1 text-[11px] text-dim">{t('panel.more', { count: tip.rows.length - maxRows })}</p>}
              {tip.clickable && <p className="mt-1 text-[11px] text-dim">{t('hover.clickEdge')}</p>}
            </>
          )}
        </div>
      )}
    </>
  );
}

const maxMatches = 8;

/** Find a node by name or type and jump to it, as in OrbitPact's topology canvas. */
function SearchBox({ nodes, onPick }: { nodes: TopoNode[]; onPick: (id: number) => void }) {
  const { t } = useTranslation('topology');
  const [query, setQuery] = useState('');
  const [active, setActive] = useState(0);
  const listId = useId();
  const text = query.trim().toLowerCase();
  const matches = useMemo(() => {
    if (!text) return [];
    const found: TopoNode[] = [];
    for (const node of nodes) {
      if (node.name.toLowerCase().includes(text) || node.namespace?.toLowerCase().includes(text) || node.subtype.toLowerCase().includes(text) || typeName(node.kind, node.subtype).toLowerCase().includes(text)) found.push(node);
      if (found.length === maxMatches) break;
    }
    return found;
  }, [nodes, text]);
  // The list shows while the box has the focus, and keeps its last contents while it fades out after a pick.
  const [focused, setFocused] = useState(false);
  const open = focused && text !== '';
  const presence = usePresence(open);
  const shownList = useRef({ query, matches });
  if (text) shownList.current = { query, matches };
  const pick = (node: TopoNode) => {
    onPick(node.id);
    setQuery('');
    setActive(0);
  };
  const onKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'ArrowDown') { event.preventDefault(); setActive(index => Math.min(index + 1, matches.length - 1)); }
    if (event.key === 'ArrowUp') { event.preventDefault(); setActive(index => Math.max(index - 1, 0)); }
    if (event.key === 'Enter' && matches[active]) pick(matches[active]);
    if (event.key === 'Escape') setQuery('');
  };
  const list = shownList.current;
  return (
    <div className="absolute left-4 top-4 z-20 w-[min(260px,calc(100%-4.5rem))]">
      <label className="motion-fast flex h-8 items-center gap-2 rounded-lg border border-line-strong bg-panel px-2.5 transition-colors focus-within:border-accent-fg">
        <Search size={14} strokeWidth={1.8} aria-hidden className="shrink-0 text-muted" />
        <span className="sr-only">{t('canvas.search')}</span>
        <input
          type="search"
          role="combobox"
          data-topo-search=""
          data-quiet-focus=""
          aria-expanded={open && matches.length > 0}
          aria-controls={listId}
          aria-activedescendant={matches[active] ? `${listId}-${matches[active].id}` : undefined}
          value={query}
          onChange={event => { setQuery(event.target.value); setActive(0); }}
          onKeyDown={onKeyDown}
          onFocus={() => setFocused(true)}
          onBlur={() => setFocused(false)}
          placeholder={t('canvas.searchPlaceholder')}
          className="min-w-0 flex-1 border-0 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim focus-visible:outline-none [&::-webkit-search-cancel-button]:hidden"
        />
      </label>
      {presence.mounted && (
        <div data-shown={presence.shown && open} className="topo-pop mt-1 origin-top overflow-hidden rounded-lg border border-line-strong bg-panel shadow-lg">
          {list.matches.length === 0 ? (
            <p role="status" className="px-3 py-2 text-[13px] text-muted">{t('canvas.searchNone', { query: list.query.trim() })}</p>
          ) : (
            <ul id={listId} role="listbox" aria-label={t('canvas.search')}>
              {list.matches.map((node, index) => (
                <li
                  key={node.id}
                  id={`${listId}-${node.id}`}
                  role="option"
                  aria-selected={index === active}
                  onMouseEnter={() => setActive(index)}
                  onMouseDown={event => { event.preventDefault(); pick(node); }}
                  className={`motion-fast flex cursor-pointer items-baseline justify-between gap-2 px-3 py-1.5 transition-colors ${index === active ? 'bg-panel-2' : ''}`}
                >
                  <span className="truncate font-mono text-xs text-fg">{node.name}</span>
                  <span className="shrink-0 text-xs text-dim">{typeName(node.kind, node.subtype)}</span>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}
    </div>
  );
}

const zoomButton = 'motion-fast grid h-[30px] w-8 place-items-center text-base text-fg transition-colors hover:bg-panel-2';

function ZoomButtons({ onFit }: { onFit: () => void }) {
  const { t } = useTranslation('topology');
  const flow = useReactFlow<FlowNode, Edge>();
  return (
    <div className="flex overflow-hidden rounded-lg border border-line-strong bg-panel">
      <Tooltip content={t('canvas.zoomOut')} side="top">
        <button type="button" aria-label={t('canvas.zoomOut')} data-topo-zoom="out" className={`${zoomButton} border-r border-line`} onClick={() => void flow.zoomOut(viewMotion())}>−</button>
      </Tooltip>
      <Tooltip content={t('canvas.zoomIn')} side="top">
        <button type="button" aria-label={t('canvas.zoomIn')} data-topo-zoom="in" className={`${zoomButton} border-r border-line`} onClick={() => void flow.zoomIn(viewMotion())}>+</button>
      </Tooltip>
      <Tooltip content={t('canvas.fit')} side="top">
        <button type="button" aria-label={t('canvas.fit')} data-topo-zoom="fit" className={zoomButton} onClick={onFit}>
          <svg aria-hidden="true" width="14" height="14" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round"><path d="M4 9V4h5M20 9V4h-5M4 15v5h5M20 15v5h-5" /></svg>
        </button>
      </Tooltip>
    </div>
  );
}

interface UnobservedGroup {
  typeKey: string;
  label: string;
  kind: TopoNode['kind'];
  subtype: string;
  layer: Layer;
  nodes: TopoNode[];
  worst: NodeStatus;
  abnormalCount: number;
}

/**
 * Call flow: compact grouped drawer for middleware/instances without observed service calls,
 * keeping them out of the main canvas bounds while remaining searchable and inspectable by type.
 */
function UnobservedDock({ nodes, selectedId, onSelect }: { nodes: TopoNode[]; selectedId: number | null; onSelect: (id: number | null) => void }) {
  const { t } = useTranslation('topology');
  useCatalog();
  const [open, setOpen] = useState(false);
  const [expandedTypes, setExpandedTypes] = useState<Set<string>>(() => new Set());

  const { groups, totalAbnormal, overallWorst } = useMemo(() => {
    const map = new Map<string, UnobservedGroup>();
    let abnormal = 0;
    let worstAll: NodeStatus = 'ok';
    for (const node of nodes) {
      const typeKey = `${node.kind}:${node.subtype}`;
      const gone = goneState(node.presence?.state);
      const liveSt: NodeStatus = gone ? 'ok' : node.status;
      if (!gone && (node.status === 'bad' || node.status === 'warn')) abnormal += 1;
      if (severity[liveSt] > severity[worstAll]) worstAll = liveSt;
      let group = map.get(typeKey);
      if (!group) {
        group = {
          typeKey,
          label: typeName(node.kind, node.subtype),
          kind: node.kind,
          subtype: node.subtype,
          layer: node.layer,
          nodes: [],
          worst: 'ok',
          abnormalCount: 0,
        };
        map.set(typeKey, group);
      }
      group.nodes.push(node);
      if (!gone && (node.status === 'bad' || node.status === 'warn')) group.abnormalCount += 1;
      if (severity[liveSt] > severity[group.worst]) group.worst = liveSt;
    }
    const list = [...map.values()];
    for (const group of list) {
      group.nodes.sort((a, b) => {
        const sa = goneState(a.presence?.state) ? 0 : severity[a.status];
        const sb = goneState(b.presence?.state) ? 0 : severity[b.status];
        return sb - sa || (a.name < b.name ? -1 : a.name > b.name ? 1 : a.id - b.id);
      });
    }
    list.sort((a, b) => severity[b.worst] - severity[a.worst] || b.nodes.length - a.nodes.length || (a.label < b.label ? -1 : a.label > b.label ? 1 : 0));
    return { groups: list, totalAbnormal: abnormal, overallWorst: worstAll };
  }, [nodes]);

  useEffect(() => {
    if (selectedId === null) return;
    const match = nodes.find(node => node.id === selectedId);
    if (!match) return;
    const typeKey = `${match.kind}:${match.subtype}`;
    setOpen(true);
    setExpandedTypes(prev => {
      if (prev.has(typeKey)) return prev;
      const next = new Set(prev);
      next.add(typeKey);
      return next;
    });
  }, [selectedId, nodes]);

  const toggleType = (typeKey: string) => {
    setExpandedTypes(prev => {
      const next = new Set(prev);
      if (next.has(typeKey)) next.delete(typeKey);
      else next.add(typeKey);
      return next;
    });
  };

  const openToType = (typeKey: string) => {
    setOpen(true);
    setExpandedTypes(prev => {
      if (prev.has(typeKey)) return prev;
      const next = new Set(prev);
      next.add(typeKey);
      return next;
    });
  };

  const previewGroups = groups.slice(0, 3);
  const moreTypeCount = Math.max(0, groups.length - previewGroups.length);

  return (
    <div className="absolute bottom-4 left-4 z-20 max-w-[calc(100%-22rem)] max-sm:max-w-[calc(100%-2rem)]">
      {!open ? (
        <div className="flex flex-wrap items-center gap-1.5 rounded-xl border border-line-strong bg-panel/95 px-2.5 py-1.5 shadow-lg backdrop-blur-sm">
          <button
            type="button"
            aria-expanded={false}
            onClick={() => setOpen(true)}
            className="motion-fast inline-flex items-center gap-1.5 rounded-md px-1 py-0.5 text-xs font-medium text-fg transition-colors hover:bg-panel-2"
          >
            <EyeOff size={13} strokeWidth={1.9} aria-hidden className="shrink-0 text-muted" />
            <span>{t('flow.unobservedTitle')}</span>
            <span className="rounded bg-panel-2 px-1.5 py-px font-mono text-[11px] font-semibold tabular-nums text-fg">
              {nodes.length}
            </span>
          </button>
          {totalAbnormal > 0 && (
            <button
              type="button"
              onClick={() => setOpen(true)}
              className={`motion-fast inline-flex items-center gap-1 rounded-md px-1.5 py-0.5 text-[11px] font-medium transition-opacity hover:opacity-85 ${
                overallWorst === 'bad' ? 'bg-bad-soft text-bad-text' : 'bg-warn-soft text-warn'
              }`}
            >
              <StatusDot status={overallWorst} />
              <span>{t('flow.unobservedAbnormal', { count: totalAbnormal })}</span>
            </button>
          )}
          <span aria-hidden className="h-3.5 w-px bg-line max-sm:hidden" />
          <div className="flex flex-wrap items-center gap-1 max-sm:hidden">
            {previewGroups.map(group => (
              <button
                key={group.typeKey}
                type="button"
                onClick={() => openToType(group.typeKey)}
                className="motion-fast inline-flex items-center gap-1 rounded-md border border-line bg-bg/60 px-2 py-0.5 text-[11px] text-muted transition-colors hover:border-line-strong hover:text-fg"
              >
                {group.abnormalCount > 0 && <StatusDot status={group.worst} />}
                <span className="max-w-[110px] truncate">{group.label}</span>
                <span className="font-mono tabular-nums text-dim">{group.nodes.length}</span>
              </button>
            ))}
            {moreTypeCount > 0 && (
              <button
                type="button"
                onClick={() => setOpen(true)}
                className="px-1 text-[11px] tabular-nums text-dim hover:text-fg"
              >
                {t('flow.unobservedMore', { count: moreTypeCount })}
              </button>
            )}
          </div>
          <button
            type="button"
            aria-label={t('flow.unobservedExpand')}
            title={t('flow.unobservedExpand')}
            onClick={() => setOpen(true)}
            className="motion-fast ml-0.5 grid size-6 place-items-center rounded-md text-muted transition-colors hover:bg-panel-2 hover:text-fg"
          >
            <ChevronUp size={14} aria-hidden />
          </button>
        </div>
      ) : (
        <div className="topo-fade-in flex max-h-[min(420px,54vh)] w-[min(368px,calc(100vw-2rem))] flex-col overflow-hidden rounded-xl border border-line-strong bg-panel shadow-2xl">
          <div className="flex items-center justify-between gap-2 border-b border-line px-3 py-2">
            <div className="flex min-w-0 items-center gap-2">
              <EyeOff size={14} strokeWidth={1.9} aria-hidden className="shrink-0 text-muted" />
              <span className="truncate text-xs font-semibold text-fg">{t('flow.unobservedTitle')}</span>
              <span className="rounded bg-panel-2 px-1.5 py-px font-mono text-[11px] font-semibold tabular-nums text-fg">
                {nodes.length}
              </span>
              {totalAbnormal > 0 && (
                <span className={`inline-flex items-center gap-1 rounded px-1.5 py-px text-[11px] font-medium ${
                  overallWorst === 'bad' ? 'bg-bad-soft text-bad-text' : 'bg-warn-soft text-warn'
                }`}>
                  <StatusDot status={overallWorst} />
                  {t('flow.unobservedAbnormal', { count: totalAbnormal })}
                </span>
              )}
            </div>
            <button
              type="button"
              aria-expanded={true}
              aria-label={t('flow.unobservedCollapse')}
              title={t('flow.unobservedCollapse')}
              onClick={() => setOpen(false)}
              className="motion-fast grid size-6 shrink-0 place-items-center rounded-md text-muted transition-colors hover:bg-panel-2 hover:text-fg"
            >
              <ChevronDown size={14} aria-hidden />
            </button>
          </div>
          <p className="m-0 border-b border-panel-2 bg-bg/40 px-3 py-1.5 text-[11px] leading-4 text-dim">
            {t('flow.unobservedHint')}
          </p>
          <div className="min-h-0 flex-1 overflow-y-auto p-1.5">
            <ul className="m-0 flex list-none flex-col gap-0.5 p-0">
              {groups.map(group => {
                const isExpanded = expandedTypes.has(group.typeKey);
                const GroupIcon = iconOf(group.kind, group.subtype);
                return (
                  <li key={group.typeKey}>
                    <button
                      type="button"
                      aria-expanded={isExpanded}
                      onClick={() => toggleType(group.typeKey)}
                      className="motion-fast flex w-full items-center gap-2 rounded-lg px-2 py-1.5 text-left transition-colors hover:bg-panel-2/70"
                    >
                      {isExpanded
                        ? <ChevronDown size={13} aria-hidden className="shrink-0 text-dim" />
                        : <ChevronRight size={13} aria-hidden className="shrink-0 text-dim" />}
                      <GroupIcon size={14} strokeWidth={1.8} aria-hidden className="shrink-0 text-muted" />
                      <span className="min-w-0 flex-1 truncate text-xs font-medium text-fg">{group.label}</span>
                      {group.abnormalCount > 0 && <StatusDot status={group.worst} />}
                      <span className="rounded bg-panel-2 px-1.5 py-px font-mono text-[11px] tabular-nums text-muted">
                        {group.nodes.length}
                      </span>
                    </button>
                    {isExpanded && (
                      <ul className="m-0 mb-1 ml-3.5 flex list-none flex-col gap-0.5 border-l border-line pl-2 pt-0.5">
                        {group.nodes.map(node => {
                          const gone = goneState(node.presence?.state);
                          const selected = node.id === selectedId;
                          return (
                            <li key={node.id}>
                              <button
                                type="button"
                                onClick={() => onSelect(node.id)}
                                className={`motion-fast flex w-full items-center gap-2 rounded-md px-2 py-1 text-left transition-colors ${
                                  selected
                                    ? 'bg-selected text-fg ring-1 ring-accent/50'
                                    : 'text-muted hover:bg-panel-2/60 hover:text-fg'
                                } ${gone ? 'opacity-65' : ''}`}
                              >
                                <span aria-hidden className={`size-1.5 shrink-0 rounded-full bg-[var(--topo-accent)] ${layerAccent[node.layer]}`} />
                                <span className="min-w-0 flex-1 truncate font-mono text-[12px]">{node.name}</span>
                                {!gone && <StatusDot status={node.status} />}
                              </button>
                            </li>
                          );
                        })}
                      </ul>
                    )}
                  </li>
                );
              })}
            </ul>
          </div>
        </div>
      )}
    </div>
  );
}

/**
 * Host Card Map: compact bottom-left dock for stale/empty hosts and multi-host or unassigned
 * components, keeping them out of the host card grid while remaining searchable and selectable.
 */
function InfraDock({
  dockHosts,
  dockShared,
  selectedId,
  onSelect,
}: {
  dockHosts: TopoNode[];
  dockShared: TopoNode[];
  selectedId: number | null;
  onSelect: (id: number | null) => void;
}) {
  const { t } = useTranslation('topology');
  useCatalog();
  const [open, setOpen] = useState(false);

  useEffect(() => {
    if (selectedId === null) return;
    if (dockHosts.some(h => h.id === selectedId) || dockShared.some(n => n.id === selectedId)) {
      setOpen(true);
    }
  }, [selectedId, dockHosts, dockShared]);

  const sharedAbnormal = dockShared.filter(n => !goneState(n.presence?.state) && (n.status === 'bad' || n.status === 'warn'));
  const sharedWorst: NodeStatus = sharedAbnormal.some(n => n.status === 'bad') ? 'bad' : sharedAbnormal.length > 0 ? 'warn' : 'ok';

  return (
    <div className="absolute bottom-4 left-4 z-20 max-w-[calc(100%-22rem)] max-sm:max-w-[calc(100%-2rem)]">
      {!open ? (
        <div className="flex flex-wrap items-center gap-1.5 rounded-xl border border-line-strong bg-panel/95 px-2.5 py-1.5 shadow-lg backdrop-blur-sm">
          <button
            type="button"
            aria-expanded={false}
            onClick={() => setOpen(true)}
            className="motion-fast inline-flex items-center gap-1.5 rounded-md px-1 py-0.5 text-xs font-medium text-fg transition-colors hover:bg-panel-2"
          >
            <Layers size={13} strokeWidth={1.9} aria-hidden className="shrink-0 text-muted" />
            <span>{t('host.dockTitle')}</span>
          </button>
          {dockHosts.length > 0 && (
            <button
              type="button"
              onClick={() => setOpen(true)}
              className="motion-fast inline-flex items-center gap-1 rounded-md border border-line bg-bg/60 px-2 py-0.5 text-[11px] text-muted transition-colors hover:border-line-strong hover:text-fg"
            >
              <Server size={11} aria-hidden className="shrink-0" />
              <span>{t('host.dockEmptyHosts', { count: dockHosts.length })}</span>
            </button>
          )}
          {dockShared.length > 0 && (
            <button
              type="button"
              onClick={() => setOpen(true)}
              className="motion-fast inline-flex items-center gap-1 rounded-md border border-line bg-bg/60 px-2 py-0.5 text-[11px] text-muted transition-colors hover:border-line-strong hover:text-fg"
            >
              <Globe size={11} aria-hidden className="shrink-0" />
              <span>{t('host.dockShared', { count: dockShared.length })}</span>
              {sharedAbnormal.length > 0 && <StatusDot status={sharedWorst} />}
            </button>
          )}
          <button
            type="button"
            aria-label={t('host.dockExpand')}
            title={t('host.dockExpand')}
            onClick={() => setOpen(true)}
            className="motion-fast ml-0.5 grid size-6 place-items-center rounded-md text-muted transition-colors hover:bg-panel-2 hover:text-fg"
          >
            <ChevronUp size={14} aria-hidden />
          </button>
        </div>
      ) : (
        <div className="topo-fade-in flex max-h-[min(420px,54vh)] w-[min(380px,calc(100vw-2rem))] flex-col overflow-hidden rounded-xl border border-line-strong bg-panel shadow-2xl">
          <div className="flex items-center justify-between gap-2 border-b border-line px-3 py-2">
            <div className="flex min-w-0 items-center gap-2">
              <Layers size={14} strokeWidth={1.9} aria-hidden className="shrink-0 text-muted" />
              <span className="truncate text-xs font-semibold text-fg">{t('host.dockTitle')}</span>
              <span className="rounded bg-panel-2 px-1.5 py-px font-mono text-[11px] font-semibold tabular-nums text-fg">
                {dockHosts.length + dockShared.length}
              </span>
            </div>
            <button
              type="button"
              aria-expanded={true}
              aria-label={t('host.dockCollapse')}
              title={t('host.dockCollapse')}
              onClick={() => setOpen(false)}
              className="motion-fast grid size-6 shrink-0 place-items-center rounded-md text-muted transition-colors hover:bg-panel-2 hover:text-fg"
            >
              <ChevronDown size={14} aria-hidden />
            </button>
          </div>
          <p className="m-0 border-b border-panel-2 bg-bg/40 px-3 py-1.5 text-[11px] leading-4 text-dim">
            {t('host.dockHint')}
          </p>
          <div className="min-h-0 flex-1 space-y-2 overflow-y-auto p-2">
            {dockHosts.length > 0 && (
              <div>
                <div className="mb-1 px-1 text-[11px] font-medium text-dim">
                  {t('host.dockEmptyHosts', { count: dockHosts.length })}
                </div>
                <ul className="m-0 flex list-none flex-col gap-0.5 p-0">
                  {dockHosts.map(host => {
                    const selected = host.id === selectedId;
                    const ip = host.host?.primary_ip;
                    return (
                      <li key={host.id}>
                        <button
                          type="button"
                          onClick={() => onSelect(host.id)}
                          className={`motion-fast flex w-full items-center gap-2 rounded-md px-2 py-1 text-left transition-colors ${
                            selected
                              ? 'bg-selected text-fg ring-1 ring-accent/50'
                              : 'text-muted hover:bg-panel-2/60 hover:text-fg'
                          }`}
                        >
                          <Server size={12} aria-hidden className="shrink-0 text-dim" />
                          <span className="min-w-0 flex-1 truncate font-mono text-[12px]">{host.name}</span>
                          {ip && <span className="shrink-0 font-mono text-[11px] tabular-nums text-dim">{ip}</span>}
                          <span className="shrink-0 rounded bg-panel-2 px-1.5 py-px text-[10px] text-dim">
                            {host.host?.stale ? t('host.dockStale') : t('host.dockEmpty')}
                          </span>
                        </button>
                      </li>
                    );
                  })}
                </ul>
              </div>
            )}
            {dockShared.length > 0 && (
              <div>
                <div className="mb-1 px-1 text-[11px] font-medium text-dim">
                  {t('host.dockShared', { count: dockShared.length })}
                </div>
                <ul className="m-0 flex list-none flex-col gap-0.5 p-0">
                  {dockShared.map(node => {
                    const gone = goneState(node.presence?.state);
                    const selected = node.id === selectedId;
                    return (
                      <li key={node.id}>
                        <button
                          type="button"
                          onClick={() => onSelect(node.id)}
                          className={`motion-fast flex w-full items-center gap-2 rounded-md px-2 py-1 text-left transition-colors ${
                            selected
                              ? 'bg-selected text-fg ring-1 ring-accent/50'
                              : 'text-muted hover:bg-panel-2/60 hover:text-fg'
                          } ${gone ? 'opacity-65' : ''}`}
                        >
                          <span aria-hidden className={`size-1.5 shrink-0 rounded-full bg-[var(--topo-accent)] ${layerAccent[node.layer]}`} />
                          <span className="min-w-0 flex-1 truncate font-mono text-[12px]">{node.name}</span>
                          <span className="shrink-0 text-[11px] text-dim">{typeName(node.kind, node.subtype)}</span>
                          {!gone && <StatusDot status={node.status} />}
                        </button>
                      </li>
                    );
                  })}
                </ul>
              </div>
            )}
          </div>
        </div>
      )}
    </div>
  );
}

/** Semantic edge legend categories, unified across both views. */
const legendOrder = ['flow', 'warn', 'fault', 'bundle', 'inactive', 'manual'];

/** A compact legend behind a button: three-tier node health, lines on the canvas, and layer switches. */
function Legend({ nodes, collapsed, looks }: { nodes: TopoNode[]; collapsed: Set<Layer>; looks: Set<string> }) {
  const { t } = useTranslation('topology');
  const { onToggleLayer } = useContext(CanvasContext);
  const [open, setOpen] = useState(false);
  const presence = usePresence(open);
  const present = new Set(nodes.map(node => node.layer));
  const root = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (!open) return;
    const close = (event: PointerEvent) => {
      if (!root.current?.contains(event.target as globalThis.Node)) setOpen(false);
    };
    const escape = (event: globalThis.KeyboardEvent) => { if (event.key === 'Escape') setOpen(false); };
    window.addEventListener('pointerdown', close);
    window.addEventListener('keydown', escape);
    return () => {
      window.removeEventListener('pointerdown', close);
      window.removeEventListener('keydown', escape);
    };
  }, [open]);
  return (
    <div ref={root} className="relative">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(value => !value)}
        className={`motion-fast inline-flex h-8 items-center gap-1.5 rounded-lg border border-line-strong px-2.5 text-xs transition-colors ${open ? 'bg-panel-2 text-fg' : 'bg-panel text-muted hover:text-fg'}`}
      >
        <SlidersHorizontal size={13} strokeWidth={1.9} aria-hidden />{t('legend.title')}
      </button>
      {presence.mounted && (
        <div data-shown={presence.shown && open} className="topo-pop topo-legend absolute bottom-10 right-0 w-[252px] origin-bottom-right rounded-xl border border-line-strong bg-panel p-3 shadow-xl">
          <div className="mb-2 flex items-center justify-between gap-2 text-xs text-muted">
            <span className="inline-flex items-center gap-1.5"><span aria-hidden className="topo-dot topo-dot-ok" />{t('legend.healthOk')}</span>
            <span className="inline-flex items-center gap-1.5"><span aria-hidden className="topo-dot topo-dot-warn" />{t('legend.healthWarn')}</span>
            <span className="inline-flex items-center gap-1.5"><span aria-hidden className="topo-dot topo-dot-bad" />{t('legend.healthBad')}</span>
          </div>
          <div className="mb-2 h-px bg-line" />
          <ul className="flex flex-col gap-1.5">
            {legendOrder.filter(key => looks.has(key)).map(key => (
              <li key={key} className="flex items-center gap-2.5 text-xs leading-[18px] text-muted">
                <svg aria-hidden width="28" height="10" className={`topo-swatch topo-swatch-${key} shrink-0`}><path d="M1 5H27" /></svg>
                {t(`legend.${key}`)}
                {key === 'manual' && <Pin size={11} strokeWidth={2.2} aria-hidden className="-ml-1 text-accent-fg" />}
              </li>
            ))}
          </ul>
          <div className="my-2.5 h-px bg-line" />
          <div className="flex flex-wrap gap-1">
            {layerOrder.filter(layer => present.has(layer)).map(layer => {
              const folded = collapsed.has(layer);
              const name = t(`layer.${layer}`);
              return (
                <button
                  key={layer}
                  type="button"
                  aria-pressed={!folded}
                  title={t(folded ? 'group.expand' : 'group.collapse', { layer: name })}
                  onClick={() => onToggleLayer(layer)}
                  className={`motion-fast inline-flex h-6 items-center gap-1.5 rounded-md border px-1.5 text-xs transition-colors ${layerAccent[layer]} ${folded ? 'border-line text-dim' : 'border-line-strong text-muted hover:text-fg'}`}
                >
                  <span aria-hidden className={`size-1.5 rounded-full bg-[var(--topo-accent)] ${folded ? 'opacity-40' : ''}`} />
                  <span className={folded ? 'line-through decoration-dim' : ''}>{name}</span>
                </button>
              );
            })}
          </div>
        </div>
      )}
    </div>
  );
}
