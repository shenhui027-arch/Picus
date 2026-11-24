import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { useMemo } from 'react';
import { fetchApmEdges, type ApmEdgeSelector, type ApmRedRow } from '../telemetry/apmApi';
import { fetchServices, type ServiceSummary } from '../telemetry/servicesApi';
import type { TopoEdge, TopoNode } from './api';
import type { DrawnEdge } from './view';

export interface EdgeApmMetric {
  rps: number | null;
  errorRate: number | null;
  p95Ms: number | null;
  selector: ApmEdgeSelector;
}

export interface NodeApmMetric {
  rps: number | null;
  errorRate: number | null;
  p99Ms: number | null;
}

function finiteMetric(value: number | null | undefined): number | null {
  return typeof value === 'number' && Number.isFinite(value) && value >= 0 ? value : null;
}

function matchesSelector(row: ApmRedRow, sel: Record<string, string>): boolean {
  for (const [k, v] of Object.entries(sel)) {
    if ((row.labels[k] ?? '') !== v) return false;
  }
  return true;
}

/**
 * Fetches live service & edge APM metrics once every 30s and maps them onto topology nodes and
 * drawn edges/bundles without N+1 queries.
 */
export function useTopologyApmOverlay(enabled = true) {
  const edgesQuery = useQuery({
    queryKey: ['topology', 'apm-edges'],
    queryFn: () => {
      const end = Math.floor(Date.now() / 1000);
      return fetchApmEdges({}, { start: end - 1800, end }, 'requests', 100);
    },
    enabled,
    placeholderData: keepPreviousData,
    refetchInterval: 30_000,
    staleTime: 25_000,
    retry: false,
  });

  const servicesQuery = useQuery({
    queryKey: ['topology', 'apm-services'],
    queryFn: () => {
      const end = Math.floor(Date.now() / 1000);
      return fetchServices({ start: end - 1800, end });
    },
    enabled,
    placeholderData: keepPreviousData,
    refetchInterval: 30_000,
    staleTime: 25_000,
    retry: false,
  });

  return useMemo(() => {
    const edgeRows = edgesQuery.data?.items ?? [];
    const bySimplePair = new Map<string, ApmRedRow[]>();
    for (const row of edgeRows) {
      const client = row.labels.client ?? '';
      const server = row.labels.server || row.labels.virtual_node || '';
      const simple = `${client}\u0001${server}`;
      const candidates = bySimplePair.get(simple);
      if (candidates) candidates.push(row);
      else bySimplePair.set(simple, [row]);
    }

    const serviceByName = new Map<string, ServiceSummary>();
    const serviceByKey = new Map<string, ServiceSummary>();
    for (const svc of servicesQuery.data?.items ?? []) {
      serviceByKey.set(`${svc.namespace}|${svc.environment}|${svc.name}`, svc);
      if (!serviceByName.has(svc.name)) serviceByName.set(svc.name, svc);
    }

    const resolveNode = (node: TopoNode): NodeApmMetric | null => {
      const matched =
        serviceByKey.get(`${node.namespace ?? ''}||${node.name}`) ??
        serviceByName.get(node.name);
      if (!matched) return null;
      return {
        rps: finiteMetric(matched.rps),
        errorRate: finiteMetric(matched.error_rate),
        p99Ms: matched.p99_seconds == null ? null : finiteMetric(matched.p99_seconds * 1000),
      };
    };

    const resolveDrawnEdge = (
      drawn: DrawnEdge,
      edgeById: Map<string, TopoEdge>,
      nodeById: Map<number, TopoNode>,
    ): EdgeApmMetric | null => {
      let totalRps: number | null = null;
      let weightedErr = 0;
      let errWeight = 0;
      let maxP95: number | null = null;
      const matchedRows = new Map<ApmRedRow, ApmEdgeSelector>();

      const addMatch = (row: ApmRedRow, selector: ApmEdgeSelector) => {
        if (matchedRows.has(row)) return;
        matchedRows.set(row, selector);
        const rps = finiteMetric(row.rps);
        const errorRate = finiteMetric(row.error_rate);
        const p95Ms = finiteMetric(row.p95_ms);
        if (rps !== null) totalRps = (totalRps ?? 0) + rps;
        if (errorRate !== null) {
          const weight = rps || 1;
          weightedErr += errorRate * weight;
          errWeight += weight;
        }
        if (p95Ms !== null) {
          maxP95 = maxP95 === null ? p95Ms : Math.max(maxP95, p95Ms);
        }
      };

      for (const eid of drawn.ids) {
        const raw = edgeById.get(eid);
        if (!raw) continue;
        const selectors = raw.apm_selectors ?? [];
        for (const sel of selectors) {
          const match = edgeRows.find(row => matchesSelector(row, sel));
          if (match) addMatch(match, sel);
        }
        if (selectors.length === 0 && (raw.relation === 'calls' || raw.relation === 'depends_on')) {
          const fromNode = nodeById.get(raw.from);
          const toNode = nodeById.get(raw.to);
          if (fromNode && toNode) {
            const matches = bySimplePair.get(`${fromNode.name}\u0001${toNode.name}`)?.filter(row =>
              (!fromNode.namespace || row.labels.client_service_namespace === fromNode.namespace) &&
              (!toNode.namespace || row.labels.server_service_namespace === toNode.namespace),
            );
            if (matches?.length === 1) addMatch(matches[0], matches[0].labels);
          }
        }
      }

      const selector = matchedRows.values().next().value;
      if (!selector) return null;
      return {
        rps: totalRps,
        errorRate: errWeight > 0 ? weightedErr / errWeight : null,
        p95Ms: maxP95,
        selector,
      };
    };

    return { resolveNode, resolveDrawnEdge };
  }, [edgesQuery.data, servicesQuery.data]);
}

export function edgeHealthLevel(metric?: EdgeApmMetric | null): 'ok' | 'warn' | 'bad' {
  const err = metric?.errorRate ?? 0;
  if (err >= 0.05) return 'bad';
  if (err >= 0.01) return 'warn';
  return 'ok';
}

export function edgeWidthByRps(rps: number | null | undefined, fallback = 1.6): number {
  const rate = finiteMetric(rps);
  return rate ? Math.min(4.6, Math.max(1.5, 1.5 + Math.log10(rate + 1) * 0.95)) : fallback;
}

export function formatCompactRps(rps: number): string {
  if (rps >= 1000) return `${(rps / 1000).toFixed(1)}k/s`;
  if (rps >= 10) return `${Math.round(rps)}/s`;
  return `${rps.toFixed(1)}/s`;
}

export function formatCompactMs(ms: number): string {
  if (ms >= 1000) return `${(ms / 1000).toFixed(1)}s`;
  if (ms >= 10) return `${Math.round(ms)}ms`;
  return `${ms.toFixed(1)}ms`;
}
