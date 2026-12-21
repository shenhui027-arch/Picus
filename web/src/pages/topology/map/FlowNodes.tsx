import { createContext, memo, useContext } from 'react';
import { useTranslation } from 'react-i18next';
import type { TFunction } from 'i18next';
import { Handle, Position, type Edge, type Node, type NodeProps } from '@xyflow/react';
import { ChevronDown, ChevronRight } from 'lucide-react';
import { Tooltip } from '../../../ui';
import { codeText, formatCompactMs, formatCompactRps, reasonText } from '../format';
import type { MapComponent, MapLink, MapStatus, MapSystem } from './api';
import { UserBadge } from './ComponentBadge';
import { ComponentCard } from './ComponentCard';
import { FlowEdge, type FlowEdgeData } from './FlowEdge';
import { tierTokens, tierTone } from './visual';

export interface FlowActions {
  onClickComponent: (key: string) => void;
  onClickUser: (entryKey: string) => void;
  onToggleCollapse: (systemId: string) => void;
}

export const FlowActionsContext = createContext<FlowActions>({
  onClickComponent: () => undefined,
  onClickUser: () => undefined,
  onToggleCollapse: () => undefined,
});

type ComponentNodeData = {
  component: MapComponent;
  width: number;
  techLine?: string;
  traffic?: Pick<MapLink, 'rps' | 'p95_ms'>;
  selected: boolean;
  onPath: boolean;
  isNew: boolean;
  hubInCount: number;
  hubTone: 'ok' | 'warn' | 'bad';
  showDeployDots: boolean;
  hosts: { id: number; name: string }[];
};

type UserNodeData = {
  entryKey: string;
  selected: boolean;
  onPath: boolean;
};

type LaneNodeData = {
  system: MapSystem;
  entryName: string;
  componentCount: number;
  abnormalCount: number;
  worstStatus: MapStatus;
  collapsed: boolean;
  rpsText?: string;
};

type SharedFrameNodeData = {
  count: number;
};

type HubDividerNodeData = {
  label: string;
};

export type FlowCanvasNode =
  | Node<ComponentNodeData, 'component'>
  | Node<UserNodeData, 'user'>
  | Node<LaneNodeData, 'lane'>
  | Node<SharedFrameNodeData, 'sharedFrame'>
  | Node<HubDividerNodeData, 'hubDivider'>;

export type FlowCanvasEdge = Edge<FlowEdgeData, 'flow'>;

export const miniMapStyle = { width: 176, height: 112 };
export function miniMapColor(node: FlowCanvasNode) {
  if (node.type !== 'component') return 'transparent';
  if (node.data.component.status === 'bad') return 'var(--color-bad)';
  if (node.data.component.status === 'warn') return 'var(--color-warn)';
  return tierTokens(tierTone(node.data.component)).line;
}

// The layout already fixes both dimensions. Supply the same anchors used in the DOM so
// React Flow can cull offscreen cards before its first measurement, including after selection.
const anchors = [
  { id: 'out', type: 'source', position: Position.Right },
  { id: 'in', type: 'target', position: Position.Left },
] as const;

export function cardHandles(width: number, height: number) {
  return anchors.map(handle => ({ ...handle, x: handle.position === Position.Right ? width : 0, y: height / 2 }));
}

function HiddenHandles() {
  return anchors.map(handle => <Handle key={handle.id} {...handle} isConnectable={false} className="topo-handle" />);
}

const FlowComponentNode = memo(function FlowComponentNode({ data }: NodeProps<Node<ComponentNodeData, 'component'>>) {
  const { t } = useTranslation('topology');
  const { onClickComponent } = useContext(FlowActionsContext);
  // Only format the secondary line for cards inside React Flow's viewport.
  const { component, traffic } = data;
  const reason = component.reason;
  return (
    <div className="flow-node-shell h-full w-full">
      <HiddenHandles />
      <ComponentCard
        component={data.component}
        width={data.width}
        techLine={data.techLine ?? componentTechLine(component, t)}
        metricText={traffic && linkMetricsText(traffic)}
        reasonLabel={reason ? reasonText(reason) : undefined}
        selected={data.selected}
        onPath={data.onPath}
        isNew={data.isNew}
        hubInCount={data.hubInCount}
        hubTone={data.hubTone}
        showDeployDots={data.showDeployDots}
        hosts={data.hosts}
        onClick={() => onClickComponent(data.component.key)}
      />
    </div>
  );
});

const FlowUserNode = memo(function FlowUserNode({ data }: NodeProps<Node<UserNodeData, 'user'>>) {
  const { t } = useTranslation('topology');
  const { onClickUser } = useContext(FlowActionsContext);
  return (
    <div className="flow-node-shell h-full w-full">
      <HiddenHandles />
      <button
        type="button"
        onClick={() => onClickUser(data.entryKey)}
        aria-pressed={data.selected}
        className={`flow-capsule ${data.selected || data.onPath ? 'flow-capsule-focus' : ''}`}
      >
        <UserBadge />
        <span>{t('map.userNode')}</span>
      </button>
    </div>
  );
});

const FlowLaneNode = memo(function FlowLaneNode({ data }: NodeProps<Node<LaneNodeData, 'lane'>>) {
  const { t } = useTranslation('topology');
  const { onToggleCollapse } = useContext(FlowActionsContext);
  const { system, entryName, componentCount, abnormalCount, worstStatus, collapsed, rpsText } = data;
  const toneCls = worstStatus === 'bad' ? 'flow-lane-bad' : worstStatus === 'warn' ? 'flow-lane-warn' : '';

  return (
    <div
      className={`flow-lane ${toneCls}`}
      onDoubleClick={() => onToggleCollapse(system.id)}
    >
      <div className="flex h-8 items-center gap-2 px-3">
        <Tooltip content={t(collapsed ? 'map.expandSystem' : 'map.collapseSystem')}>
          <button
            type="button"
            onClick={() => onToggleCollapse(system.id)}
            aria-expanded={!collapsed}
            className="motion-fast pointer-events-auto inline-flex min-w-0 items-center gap-1.5 rounded px-1 py-0.5 text-left transition-colors hover:bg-panel-2"
          >
            {collapsed
              ? <ChevronRight size={13} aria-hidden className="shrink-0 text-dim" />
              : <ChevronDown size={13} aria-hidden className="shrink-0 text-dim" />}
            <span className="truncate text-[12px] font-semibold text-fg">{system.name}</span>
          </button>
        </Tooltip>
        {entryName && !collapsed && (
          <span className="flow-lane-entry truncate text-[11px] text-topo-sub">
            {t('map.laneEntry', { name: entryName })}
          </span>
        )}
        <span className="shrink-0 text-[11px] text-topo-sub tabular-nums">
          {t('map.laneServices', { count: componentCount })}
        </span>
        {rpsText && (
          <span className="shrink-0 font-mono text-[11px] text-muted tabular-nums">{rpsText}</span>
        )}
        {abnormalCount > 0 && (
          <span className={`ml-auto inline-flex shrink-0 items-center gap-1 rounded px-1.5 py-0.5 text-[11px] font-medium tabular-nums ${
            worstStatus === 'bad' ? 'bg-bad-soft text-bad-text' : 'bg-warn-soft text-warn'
          }`}>
            <span aria-hidden className={`size-1.5 rounded-full ${worstStatus === 'bad' ? 'bg-bad' : 'bg-warn'}`} />
            {t('map.laneAbnormal', { count: abnormalCount })}
          </span>
        )}
      </div>
    </div>
  );
});

const FlowSharedFrameNode = memo(function FlowSharedFrameNode({ data }: NodeProps<Node<SharedFrameNodeData, 'sharedFrame'>>) {
  const { t } = useTranslation('topology');
  return (
    <div className="flow-shared-frame pointer-events-none">
      <div className="flex h-8 items-center gap-2 px-3">
        <span className="text-[12px] font-semibold text-dim">{t('map.sharedColumn')}</span>
        <span className="font-mono text-[11px] text-dim tabular-nums">{data.count}</span>
      </div>
    </div>
  );
});

const FlowHubDividerNode = memo(function FlowHubDividerNode({ data }: NodeProps<Node<HubDividerNodeData, 'hubDivider'>>) {
  return (
    <div className="flow-hub-divider pointer-events-none">
      <span className="block text-[11px] font-medium text-dim">{data.label}</span>
    </div>
  );
});

export const nodeTypes = {
  component: FlowComponentNode,
  user: FlowUserNode,
  lane: FlowLaneNode,
  sharedFrame: FlowSharedFrameNode,
  hubDivider: FlowHubDividerNode,
};

export const edgeTypes = {
  flow: FlowEdge,
};

export function linkMetricsText(link: Pick<MapLink, 'rps' | 'p95_ms'>): string {
  return [
    link.rps !== undefined ? formatCompactRps(link.rps) : null,
    link.p95_ms !== undefined ? `P95 ${formatCompactMs(link.p95_ms)}` : null,
  ]
    .filter(Boolean)
    .join(' · ');
}

export function componentTechLine(
  comp: MapComponent,
  t: TFunction<'topology'>,
): string {
  const familyLabel = comp.family
    ? codeText('subtype', comp.family)
    : t(`kind.${comp.kind}`);
  const parts = [familyLabel];
  if (comp.instances > 1) parts.push(`×${comp.instances}`);
  if (comp.topology && comp.topology !== 'single') {
    parts.push(t(`map.topology.${comp.topology}`, { defaultValue: comp.topology }));
  }
  return parts.join(' · ');
}
