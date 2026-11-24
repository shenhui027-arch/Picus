import type { ActiveAlert } from '../incidents/api';
import type { TFunction } from 'i18next';
import type { TopoEdge, TopoNode } from './api';
import { goneState, severity } from './labels';

export interface AnomalySummary {
  /** Directly matched incident nodes or unhealthy service/middleware/host nodes. */
  seedIds: number[];
  /** True when active alerts/incidents are present (auto-highlight defaults to ON). */
  fromIncident: boolean;
  /** Number of active alerts/incidents currently open. */
  activeIncidentCount: number;
  /** Seeds + upstream callers + downstream dependencies + owning application containers. */
  affectedNodeIds: Set<number>;
  /** Raw TopoEdge ids along the affected upstream/downstream paths. */
  affectedEdgeIds: Set<string>;
  /** Raw TopoEdge ids touching a `bad` node (rendered crimson). */
  faultEdgeIds: Set<string>;
  /** Unhealthy non-application live nodes sorted bad-first, then services first, then name. */
  unhealthyNodes: TopoNode[];
  /** Up to 2 impacted application or entry-service names for the one-line header summary. */
  impactedChains: string[];
  /** Primary node to focus/locate when clicking the header summary. */
  primaryNodeId: number | null;
}

const kindPriority: Record<string, number> = {
  service: 4,
  process: 3,
  middleware: 2,
  external: 2,
  host: 1,
};

const chainRelations = new Set(['calls', 'depends_on', 'talks_to', 'runs_on']);

function alertTokens(alert: ActiveAlert): string[] {
  const labels = alert.labels ?? {};
  const raw = [
    alert.service,
    alert.object,
    labels.service,
    labels.service_name,
    labels.host,
    labels.instance,
  ];
  const tokens = new Set<string>();
  for (const item of raw) {
    if (!item) continue;
    const lower = item.trim().toLowerCase();
    if (!lower) continue;
    tokens.add(lower);
    const noPort = lower.replace(/:\d+$/, '');
    tokens.add(noPort);
    const atIdx = noPort.indexOf('@');
    if (atIdx > 0) tokens.add(noPort.slice(0, atIdx));
  }
  return [...tokens];
}

/**
 * Computes active incident / anomaly chains across the visible topology graph so the UI can
 * highlight affected upstream callers and downstream dependencies and render a one-line summary.
 */
export function computeAnomalySummary(
  nodes: TopoNode[],
  edges: TopoEdge[],
  activeAlerts: ActiveAlert[] = [],
  explicitIncidentMatchedIds: number[] | null = null,
  activeAlertTotal?: number,
): AnomalySummary {
  const liveNodes = nodes.filter(node => !goneState(node.presence?.state));
  const byId = new Map(liveNodes.map(node => [node.id, node]));

  const unhealthyNodes = liveNodes
    .filter(node => node.kind !== 'application' && (node.status === 'bad' || node.status === 'warn'))
    .sort((a, b) => {
      const sevDiff = severity[b.status] - severity[a.status];
      if (sevDiff !== 0) return sevDiff;
      const kindDiff = (kindPriority[b.kind] ?? 0) - (kindPriority[a.kind] ?? 0);
      if (kindDiff !== 0) return kindDiff;
      return a.name < b.name ? -1 : a.name > b.name ? 1 : a.id - b.id;
    });

  const openAlerts = activeAlerts.filter(a => a.status === 'firing' || a.status === 'acknowledged');
  const explicit = (explicitIncidentMatchedIds ?? []).filter(id => byId.has(id));

  const matchedFromAlerts: number[] = [];
  if (openAlerts.length > 0) {
    const byNameLower = new Map<string, number[]>();
    for (const node of liveNodes) {
      const lower = node.name.toLowerCase();
      const list = byNameLower.get(lower);
      if (list) list.push(node.id);
      else byNameLower.set(lower, [node.id]);
    }
    const seen = new Set<number>();
    for (const alert of openAlerts) {
      for (const token of alertTokens(alert)) {
        for (const id of byNameLower.get(token) ?? []) {
          if (!seen.has(id)) {
            seen.add(id);
            matchedFromAlerts.push(id);
          }
        }
      }
    }
  }

  let seedIds: number[] = [];
  let fromIncident = false;
  if (explicit.length > 0) {
    seedIds = explicit;
    fromIncident = true;
  } else if (matchedFromAlerts.length > 0) {
    seedIds = matchedFromAlerts;
    fromIncident = true;
  } else if (openAlerts.length > 0 && unhealthyNodes.length > 0) {
    seedIds = unhealthyNodes.map(node => node.id);
    fromIncident = true;
  } else if (unhealthyNodes.length > 0) {
    seedIds = unhealthyNodes.map(node => node.id);
    fromIncident = false;
  }

  const activeIncidentCount = activeAlertTotal ?? openAlerts.length;

  const affectedNodeIds = new Set<number>();
  const affectedEdgeIds = new Set<string>();
  const faultEdgeIds = new Set<string>();

  if (seedIds.length === 0) {
    return {
      seedIds,
      fromIncident,
      activeIncidentCount,
      affectedNodeIds,
      affectedEdgeIds,
      faultEdgeIds,
      unhealthyNodes,
      impactedChains: [],
      primaryNodeId: null,
    };
  }

  const outEdges = new Map<number, TopoEdge[]>();
  const inEdges = new Map<number, TopoEdge[]>();
  const appOwners = new Map<number, number[]>();

  for (const edge of edges) {
    if (!byId.has(edge.from) || !byId.has(edge.to)) continue;
    if (edge.relation === 'belongs_to' && byId.get(edge.to)?.kind === 'application') {
      const list = appOwners.get(edge.from);
      if (list) list.push(edge.to);
      else appOwners.set(edge.from, [edge.to]);
      continue;
    }
    if (!chainRelations.has(edge.relation)) continue;
    const out = outEdges.get(edge.from);
    if (out) out.push(edge);
    else outEdges.set(edge.from, [edge]);
    const inc = inEdges.get(edge.to);
    if (inc) inc.push(edge);
    else inEdges.set(edge.to, [edge]);
  }

  // Traverse upstream (who is impacted) and downstream (root dependencies) from each seed.
  const walk = (startIds: number[], direction: 'up' | 'down') => {
    const visited = new Set<number>(startIds);
    const queue = [...startIds];
    for (let i = 0; i < queue.length; i += 1) {
      const cur = queue[i];
      const list = direction === 'up' ? (inEdges.get(cur) ?? []) : (outEdges.get(cur) ?? []);
      for (const edge of list) {
        const next = direction === 'up' ? edge.from : edge.to;
        affectedEdgeIds.add(edge.id);
        const fromBad = byId.get(edge.from)?.status === 'bad';
        const toBad = byId.get(edge.to)?.status === 'bad';
        if (fromBad || toBad) faultEdgeIds.add(edge.id);
        if (!visited.has(next)) {
          visited.add(next);
          queue.push(next);
        }
      }
    }
    return visited;
  };

  for (const id of walk(seedIds, 'up')) affectedNodeIds.add(id);
  for (const id of walk(seedIds, 'down')) affectedNodeIds.add(id);

  // Include owning applications so their swimlanes stay lit when a member service is impacted.
  const memberIds = [...affectedNodeIds];
  for (const id of memberIds) {
    for (const appId of appOwners.get(id) ?? []) affectedNodeIds.add(appId);
  }

  // Derive up to 2 impacted application names, falling back to entry services of the affected chain.
  const appScores = new Map<string, number>();
  for (const id of affectedNodeIds) {
    const node = byId.get(id);
    if (!node || node.kind === 'application') continue;
    const weight = node.status === 'bad' ? 3 : node.status === 'warn' ? 2 : 1;
    for (const appId of appOwners.get(id) ?? []) {
      const appName = byId.get(appId)?.name;
      if (appName) appScores.set(appName, (appScores.get(appName) ?? 0) + weight);
    }
  }
  let impactedChains = [...appScores.entries()]
    .sort((a, b) => b[1] - a[1] || (a[0] < b[0] ? -1 : a[0] > b[0] ? 1 : 0))
    .slice(0, 2)
    .map(([name]) => name);

  if (impactedChains.length === 0) {
    const entries = [...affectedNodeIds]
      .map(id => byId.get(id)!)
      .filter(node => node && node.kind === 'service' && (inEdges.get(node.id) ?? []).every(e => !affectedNodeIds.has(e.from)))
      .sort((a, b) => severity[b.status] - severity[a.status] || (a.name < b.name ? -1 : 1));
    impactedChains = (entries.length > 0 ? entries : unhealthyNodes).slice(0, 2).map(n => n.name);
  }

  const badSeed = seedIds.find(id => byId.get(id)?.status === 'bad');
  const primaryNodeId = badSeed ?? unhealthyNodes[0]?.id ?? seedIds[0] ?? null;

  return {
    seedIds,
    fromIncident,
    activeIncidentCount,
    affectedNodeIds,
    affectedEdgeIds,
    faultEdgeIds,
    unhealthyNodes,
    impactedChains,
    primaryNodeId,
  };
}

export function anomalySummaryText(anomaly: AnomalySummary, t: TFunction<'topology'>): string {
  const serviceCount = anomaly.unhealthyNodes.filter(node => node.kind === 'service').length;
  const abnormalCount = anomaly.unhealthyNodes.length;
  return [
    anomaly.activeIncidentCount > 0 && t('summaryBar.incidents', { count: anomaly.activeIncidentCount }),
    serviceCount > 0 ? t('summaryBar.unhealthyServices', { count: serviceCount })
      : abnormalCount > 0 && t('summaryBar.unhealthy', { count: abnormalCount }),
    anomaly.impactedChains.length > 0 && t('summaryBar.impacting', { chains: anomaly.impactedChains.join(t('list.separator')) }),
  ].filter(Boolean).join(' · ');
}
