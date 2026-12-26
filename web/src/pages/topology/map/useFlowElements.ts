import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { formatPercent } from '../../../lib/format';
import { formatCompactRps } from '../format';
import type { MapComponent, MapLink, MapStatus, MapView } from './api';
import type { buildFlowLayout, FlowProjection } from './flowModel';
import { cardHandles, linkMetricsText, type FlowCanvasEdge, type FlowCanvasNode } from './FlowNodes';
import type { EdgeSelection } from './edgeSelection';
import type { PathSelection } from './pathMode';
import { edgeWidthByTraffic, flowEdgeStyle, STATUS_RANK } from './visual';

export function useFlowElements({
  edgeSelection,
  layoutPlan, rawCompByKey, projection, stableStructure, collapsedSystems, newKeys,
  showDeployDots, hosts, pathSelection, focusKey, hoveredNodeKey,
}: {
  edgeSelection?: EdgeSelection;
  layoutPlan: ReturnType<typeof buildFlowLayout>;
  rawCompByKey: ReadonlyMap<string, MapComponent>;
  projection: FlowProjection;
  stableStructure: FlowProjection;
  collapsedSystems: ReadonlySet<string>;
  newKeys: ReadonlySet<string>;
  showDeployDots: boolean;
  hosts: MapView['hosts'];
  pathSelection: PathSelection | null;
  focusKey: string | null;
  hoveredNodeKey: string | undefined;
}) {
  const { t } = useTranslation('topology');

  // Build React Flow nodes using latest live `map` status/metrics without changing positions.
  const baseNodes = useMemo<FlowCanvasNode[]>(() => {
    const out: FlowCanvasNode[] = [];

    for (const [groupKey, meta] of layoutPlan.laneGroupMeta) {
      const box = layoutPlan.result.groups.get(groupKey);
      if (!box) continue;
      let abnormalCount = 0;
      let worstStatus: MapStatus = 'unknown';
      for (const m of meta.members) {
        const live = rawCompByKey.get(m.key) ?? m;
        if (live.status === 'bad' || live.status === 'warn') abnormalCount += 1;
        if (STATUS_RANK[live.status] > STATUS_RANK[worstStatus]) worstStatus = live.status;
      }
      const primaryEntryKey = projection.primaryEntryBySys.get(meta.sys.id) ?? meta.sys.entry_ids[0];
      const entryName = primaryEntryKey ? (rawCompByKey.get(primaryEntryKey)?.name ?? '') : '';
      const rps = projection.entryTrafficBySys.get(meta.sys.id) ?? 0;
      out.push({
        id: groupKey,
        type: 'lane',
        handles: [],
        position: { x: box.x, y: box.y },
        width: box.w,
        height: box.h,
        zIndex: -2,
        selectable: false,
        focusable: false,
        data: {
          system: meta.sys,
          entryName,
          componentCount: meta.members.length,
          abnormalCount,
          worstStatus,
          collapsed: collapsedSystems.has(meta.sys.id),
          rpsText: rps > 0 ? formatCompactRps(rps) : undefined,
        },
      });
    }

    if (layoutPlan.sharedFrame) {
      out.push({
        id: 'shared-frame',
        type: 'sharedFrame',
        handles: [],
        position: { x: layoutPlan.sharedFrame.x, y: layoutPlan.sharedFrame.y },
        width: layoutPlan.sharedFrame.w,
        height: layoutPlan.sharedFrame.h,
        zIndex: -2,
        selectable: false,
        focusable: false,
        data: { count: layoutPlan.sharedCount },
      });
    }

    for (const div of layoutPlan.hubDividers) {
      out.push({
        id: div.id,
        type: 'hubDivider',
        handles: [],
        position: { x: div.x, y: div.y },
        width: 96,
        height: div.h,
        zIndex: -1,
        selectable: false,
        focusable: false,
        data: { label: t('map.publicDeps') },
      });
    }

    for (const u of layoutPlan.userNodes) {
      const box = layoutPlan.result.nodes.get(u.id);
      if (!box) continue;
      out.push({
        id: u.id,
        type: 'user',
        position: { x: box.x, y: box.y },
        width: box.w,
        height: box.h,
        handles: cardHandles(box.w, box.h),
        zIndex: 4,
        selectable: false,
        focusable: false,
        data: {
          entryKey: u.entryKey,
          selected: false,
          onPath: false,
        },
      });
    }

    for (const col of layoutPlan.collapsedNodes) {
      const box = layoutPlan.result.nodes.get(col.id);
      if (!box) continue;
      const meta = layoutPlan.laneGroupMeta.get(col.groupKey);
      const members = meta?.members ?? [];
      let badOrWarn = 0;
      let worst: MapStatus = 'unknown';
      for (const m of members) {
        const live = rawCompByKey.get(m.key) ?? m;
        if (live.status === 'bad' || live.status === 'warn') badOrWarn += 1;
        if (STATUS_RANK[live.status] > STATUS_RANK[worst]) worst = live.status;
      }
      const proxyComp: MapComponent = {
        key: col.id,
        name: col.sys.name,
        kind: 'service',
        family: '',
        abbr: '',
        tier: 'app',
        role: '',
        system_ids: [col.sys.id],
        depth: 0,
        instances: members.length,
        topology: 'single',
        host_ids: [],
        node_ids: members.flatMap(m => rawCompByKey.get(m.key)?.node_ids ?? []),
        status: worst,
      };
      out.push({
        id: col.id,
        type: 'component',
        position: { x: box.x, y: box.y },
        width: box.w,
        height: box.h,
        handles: cardHandles(box.w, box.h),
        zIndex: 5,
        selectable: false,
        focusable: false,
        data: {
          component: proxyComp,
          width: box.w,
          techLine: badOrWarn > 0
            ? `${t('map.laneServices', { count: members.length })} · ${t('map.laneAbnormal', { count: badOrWarn })}`
            : t('map.laneServices', { count: members.length }),
          selected: false,
          onPath: false,
          isNew: false,
          hubInCount: 0,
          hubTone: 'ok',
          showDeployDots: false,
          hosts: [],
        },
      });
    }

    // Aggregate incoming/outgoing traffic metrics per component from live links.
    const compTraffic = new Map<string, Pick<MapLink, 'rps' | 'p95_ms'>>();
    for (const l of projection.visibleLinks) {
      if (l.rps !== undefined) {
        const prev = compTraffic.get(l.to) ?? {};
        compTraffic.set(l.to, { rps: (prev.rps ?? 0) + l.rps, p95_ms: prev.p95_ms ?? l.p95_ms });
        if (rawCompByKey.get(l.from)?.role === 'entry') {
          const prevEntry = compTraffic.get(l.from) ?? {};
          compTraffic.set(l.from, { rps: (prevEntry.rps ?? 0) + l.rps, p95_ms: prevEntry.p95_ms ?? l.p95_ms });
        }
      }
    }

    const hubStatus = new Map(projection.visibleLinks.map(link => [`${link.from}>${link.to}`, link.status]));
    for (const comp of stableStructure.connectedComps) {
      if (layoutPlan.collapsedMemberToNode.has(comp.key)) continue;
      const box = layoutPlan.result.nodes.get(comp.key);
      if (!box) continue;
      const live = rawCompByKey.get(comp.key) ?? comp;
      const hubLinks = layoutPlan.foldedHubLinks.get(comp.key) ?? [];
      let hubTone: 'ok' | 'warn' | 'bad' = 'ok';
      for (const hl of hubLinks) {
        const ls = hubStatus.get(`${hl.from}>${hl.to}`) ?? hl.status;
        if (ls === 'bad') { hubTone = 'bad'; break; }
        if (ls === 'warn') hubTone = 'warn';
      }

      out.push({
        id: comp.key,
        type: 'component',
        position: { x: box.x, y: box.y },
        width: box.w,
        height: box.h,
        handles: cardHandles(box.w, box.h),
        zIndex: 5,
        selectable: false,
        focusable: false,
        data: {
          component: live,
          width: box.w,
          traffic: compTraffic.get(comp.key),
          selected: false,
          onPath: false,
          isNew: newKeys.has(comp.key),
          hubInCount: hubLinks.length,
          hubTone,
          showDeployDots: showDeployDots,
          hosts,
        },
      });
    }

    return out;
  }, [
    layoutPlan,
    rawCompByKey,
    projection.entryTrafficBySys,
    projection.primaryEntryBySys,
    projection.visibleLinks,
    collapsedSystems,
    t,
    stableStructure.connectedComps,
    newKeys,
    showDeployDots,
    hosts,
  ]);

  // Selection changes only the cards on the path. Keep the other identities and computed labels.
  const flowNodes = useMemo<FlowCanvasNode[]>(() => {
    if (!pathSelection) return baseNodes;
    const { focus, upstream, downstream } = pathSelection;
    return baseNodes.map(node => {
      if (node.type === 'user') {
        const selected = node.data.entryKey === focus;
        if (!selected && !upstream.has(node.data.entryKey)) return node;
        return { ...node, data: { ...node.data, selected, onPath: true } };
      }
      if (node.type !== 'component') return node;
      const selected = node.id === focus;
      const onPath = upstream.has(node.id) || downstream.has(node.id);
      return selected || onPath ? { ...node, data: { ...node.data, selected, onPath } } : node;
    });
  }, [baseNodes, pathSelection]);

  // Build React Flow edges (folded hub edges appear only on hover or when in active path mode).
  const { baseEdges, linkByEdgeId, reveals } = useMemo(() => {
    const reveals = new Map<string, FlowCanvasEdge[]>();
    const edges: FlowCanvasEdge[] = [];
    const byId = new Map<string, MapLink>();

    // Synthetic user -> entry edges.
    for (const u of layoutPlan.userNodes) {
      const route = layoutPlan.result.routes.get(`${u.id}>${u.entryKey}`);
      if (!route) continue;
      const onPath = Boolean(pathSelection && (u.entryKey === focusKey || pathSelection.upstream.has(u.entryKey)));
      const entryComp = rawCompByKey.get(u.entryKey);
      const status: MapStatus = entryComp?.status ?? 'unknown';
      const edgeId = `${u.id}>${u.entryKey}`;
      edges.push({
        id: edgeId,
        source: u.id,
        target: u.entryKey,
        type: 'flow',
        zIndex: onPath ? 3 : 1,
        className: `flow-edge ${onPath ? 'flow-edge-active' : ''}`,
        data: {
          points: route.points,
          style: 'sync',
          tone: 'normal',
          strokeWidth: 1.5,
          status,
          onPath,
        },
      });
    }

    // Aggregate links (handling collapsed lanes).
    const aggMap = new Map<string, { from: string; to: string; items: MapLink[]; isHub: boolean }>();
    for (const link of projection.visibleLinks) {
      const fromKey = layoutPlan.collapsedMemberToNode.get(link.from) ?? link.from;
      const toKey = layoutPlan.collapsedMemberToNode.get(link.to) ?? link.to;
      if (fromKey === toKey) continue;
      const isHub = stableStructure.hubKeys.has(link.to) && !layoutPlan.collapsedMemberToNode.has(link.to);
      const id = `${fromKey}>${toKey}`;
      const existing = aggMap.get(id);
      if (existing) existing.items.push(link);
      else aggMap.set(id, { from: fromKey, to: toKey, items: [link], isHub });
    }

    for (const [id, agg] of aggMap) {
      const route = layoutPlan.result.routes.get(id);
      if (!route) continue;
      const livePrimary = agg.items[0];

      const onPath = agg.items.some(item => pathSelection?.links.has(`${item.from}>${item.to}`));
      let totalRps: number | undefined;
      let worstStatus: MapStatus = 'unknown';
      let maxErr: number | undefined;
      for (const live of agg.items) {
        if (live.rps !== undefined) totalRps = (totalRps ?? 0) + live.rps;
        if (live.err_rate !== undefined && (maxErr === undefined || live.err_rate > maxErr)) {
          maxErr = live.err_rate;
        }
        if (STATUS_RANK[live.status] > STATUS_RANK[worstStatus]) worstStatus = live.status;
      }

      const style = flowEdgeStyle(livePrimary);
      const { width: strokeWidth, tone: edgeTone } = edgeWidthByTraffic(totalRps, style === 'tcp');
      const toneCls = edgeTone === 'strong' ? 'flow-edge-strong' : edgeTone === 'weak' ? 'flow-edge-weak' : '';
      const statusCls = worstStatus === 'bad' ? 'flow-edge-bad' : worstStatus === 'warn' ? 'flow-edge-warn' : '';
      const activeCls = onPath ? 'flow-edge-active' : '';
      const errorLabel = (worstStatus === 'bad' || worstStatus === 'warn') && maxErr !== undefined && maxErr >= 0.005
        ? formatPercent(maxErr)
        : undefined;
      const metricLabel = onPath && agg.items.length === 1 ? linkMetricsText({ rps: totalRps, p95_ms: livePrimary.p95_ms }) : '';
      const stubGeom = layoutPlan.result.stubs.get(id);
      const revealFull = !stubGeom || onPath || focusKey === agg.from || focusKey === agg.to;
      const stubData = !revealFull && stubGeom
        ? {
            points: stubGeom.points,
            labelAnchor: stubGeom.labelAnchor,
            targetLabel: rawCompByKey.get(agg.to)?.name ?? agg.to,
          }
        : undefined;

      byId.set(id, { ...livePrimary, rps: totalRps, err_rate: maxErr, status: worstStatus });
      const edge: FlowCanvasEdge = {
        id,
        source: agg.from,
        target: agg.to,
        type: 'flow',
        zIndex: onPath ? 3 : worstStatus === 'bad' || worstStatus === 'warn' ? 2 : style === 'sync' || style === 'manual' ? 1 : 0,
        className: `flow-edge flow-edge-${style} ${toneCls} ${statusCls} ${activeCls}`,
        data: {
          points: route.points,
          style,
          tone: edgeTone,
          strokeWidth,
          status: worstStatus,
          onPath,
          label: metricLabel || undefined,
          errorLabel,
          target: edgeSelection?.(agg.items),
          aggregateCount: agg.items.length > 1 ? agg.items.length : undefined,
        },
      };
      if ((agg.isHub && !onPath) || stubData) {
        for (const key of [agg.from, agg.to]) {
          const list = reveals.get(key);
          if (list) list.push(edge);
          else reveals.set(key, [edge]);
        }
        if (agg.isHub && !onPath) continue;
      }
      edges.push(stubData ? { ...edge, zIndex: 2, data: { ...edge.data!, stub: stubData } } : edge);
    }

    return { baseEdges: edges, linkByEdgeId: byId, reveals };
  }, [edgeSelection, projection.visibleLinks, layoutPlan, pathSelection, focusKey, rawCompByKey, stableStructure.hubKeys]);

  // Only replace short stubs and add folded links touching the hovered card.
  const revealed = hoveredNodeKey !== undefined ? reveals.get(hoveredNodeKey) : undefined;
  const flowEdges = useMemo(() => {
    if (!revealed) return baseEdges;
    const full = new Map(revealed.map(edge => [edge.id, edge]));
    const edges = baseEdges.map(edge => {
      const replacement = full.get(edge.id);
      if (!replacement) return edge;
      full.delete(edge.id);
      return replacement;
    });
    return edges.concat([...full.values()]);
  }, [baseEdges, revealed]);

  return { flowNodes, flowEdges, linkByEdgeId };
}
