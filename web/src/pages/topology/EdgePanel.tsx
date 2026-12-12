import { keepPreviousData, useQuery } from '@tanstack/react-query';
import { ArrowRight, GitBranch, X } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Badge, Button, EmptyState, Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from '../../ui';
import { fetchApmBaseline, fetchApmEdges, fetchApmLatency, type ApmEdgeSelector } from '../telemetry/apmApi';
import { formatDuration, formatPercent } from '../telemetry/common';
import { tracesHref } from '../telemetry/links';
import { TimeSeriesChart, type ChartSeries } from '../telemetry/TimeSeriesChart';
import type { TopoEdge, TopoNode } from './api';
import { codeText } from './format';

export interface SelectedEdgeTarget {
  drawnId: string;
  sourceLabel: string;
  targetLabel: string;
  edgeIds: string[];
}

function selectorTitle(sel: ApmEdgeSelector): string {
  const client = sel.client || '—';
  const server = sel.server || sel.virtual_node || '—';
  const extra = [sel.connection_type, sel.client_db_system, sel.client_server_address].filter(Boolean).join(' · ');
  return extra ? `${client} → ${server} (${extra})` : `${client} → ${server}`;
}

export function EdgePanel({
  target,
  edgeById,
  nodeById,
  onClose,
}: {
  target: SelectedEdgeTarget | null;
  edgeById: Map<string, TopoEdge>;
  nodeById: Map<number, TopoNode>;
  onClose: () => void;
}) {
  const { t } = useTranslation(['topology', 'devices']);
  const [selectorIdx, setSelectorIdx] = useState(0);

  const selectors = useMemo(() => {
    if (!target) return [];
    const seen = new Set<string>();
    const out: ApmEdgeSelector[] = [];
    for (const id of target.edgeIds) {
      const edge = edgeById.get(id);
      if (!edge) continue;
      if (edge.apm_selectors && edge.apm_selectors.length > 0) {
        for (const sel of edge.apm_selectors) {
          const sig = JSON.stringify(sel);
          if (!seen.has(sig)) {
            seen.add(sig);
            out.push(sel);
          }
        }
      } else if (edge.relation === 'calls' || edge.relation === 'depends_on') {
        const from = nodeById.get(edge.from);
        const to = nodeById.get(edge.to);
        if (from && to) {
          const sel: ApmEdgeSelector = { client: from.name, server: to.name };
          const sig = JSON.stringify(sel);
          if (!seen.has(sig)) {
            seen.add(sig);
            out.push(sel);
          }
        }
      }
    }
    return out;
  }, [target, edgeById, nodeById]);

  const activeSelector = selectors[Math.min(selectorIdx, Math.max(0, selectors.length - 1))] ?? null;

  const range = useMemo(() => {
    const end = Math.floor(Date.now() / 1000);
    return { start: end - 3600, end };
  }, [target?.drawnId]);

  const summaryQuery = useQuery({
    queryKey: ['topology', 'edge-summary', activeSelector],
    queryFn: () => fetchApmEdges(activeSelector!, range, 'requests', 10),
    enabled: Boolean(activeSelector),
    placeholderData: keepPreviousData,
    staleTime: 25_000,
    retry: false,
  });

  const latencyQuery = useQuery({
    queryKey: ['topology', 'edge-latency', activeSelector, range.start, range.end],
    queryFn: () => fetchApmLatency({ kind: 'edge', selector: activeSelector! }, range, { summary: false }),
    enabled: Boolean(activeSelector),
    placeholderData: keepPreviousData,
    staleTime: 25_000,
    retry: false,
  });

  const baselineQuery = useQuery({
    queryKey: ['topology', 'edge-baseline', activeSelector],
    queryFn: () => fetchApmBaseline({ kind: 'edge', selector: activeSelector! }, range),
    enabled: Boolean(activeSelector),
    placeholderData: keepPreviousData,
    staleTime: 60_000,
    retry: false,
  });

  const firstEdge = summaryQuery.data?.items[0] ?? null;

  const rpsSeries = useMemo<ChartSeries[]>(() => {
    if (!latencyQuery.data?.series.requests.length) return [];
    const { series, step } = latencyQuery.data;
    return [{ name: t('edgePanel.rps'), points: series.requests.map(([ts, total]) => [ts, total === null ? null : total / step]), colorVar: '--color-series-1', fill: true }];
  }, [latencyQuery.data, t]);

  const latencySeries = useMemo<ChartSeries[]>(() => {
    const s = latencyQuery.data?.series;
    if (!s) return [];
    const out: ChartSeries[] = [];
    if (s.p50_ms.length > 0) out.push({ name: 'P50', points: s.p50_ms, colorVar: '--color-series-1' });
    if (s.p95_ms.length > 0) out.push({ name: 'P95', points: s.p95_ms, colorVar: '--color-warn', fill: true });
    if (s.p99_ms.length > 0) out.push({ name: 'P99', points: s.p99_ms, colorVar: '--color-bad', dash: [4, 3] });
    return out;
  }, [latencyQuery.data]);

  const open = target !== null;
  const baseByMetric = new Map((baselineQuery.data?.items ?? []).map(i => [i.metric, i]));

  return (
    <aside
      aria-label={t('edgePanel.label')}
      aria-hidden={!open}
      className={`topo-panel w-full shrink-0 border-t border-panel-2 bg-sidebar lg:absolute lg:inset-y-0 lg:right-0 lg:z-30 lg:w-[360px] lg:overflow-y-auto lg:border-l lg:border-t-0 ${open ? 'topo-panel-open' : 'max-lg:hidden'}`}
    >
      {target && (
        <div className="topo-fade-in flex min-h-full flex-col gap-4 px-5 py-4">
          <div className="flex items-start justify-between gap-2">
            <div className="min-w-0">
              <Badge tone="info">{t('edgePanel.badge')}</Badge>
              <h2 className="mt-1.5 flex flex-wrap items-center gap-1.5 font-mono text-sm font-semibold text-fg">
                <span className="truncate">{target.sourceLabel}</span>
                <ArrowRight size={13} aria-hidden className="shrink-0 text-dim" />
                <span className="truncate">{target.targetLabel}</span>
              </h2>
            </div>
            <button
              type="button"
              aria-label={t('panel.deselect')}
              onClick={onClose}
              className="motion-fast -mr-1 grid size-7 shrink-0 place-items-center rounded-md text-dim transition-colors hover:bg-panel-2 hover:text-fg"
            >
              <X size={15} aria-hidden />
            </button>
          </div>

          {selectors.length > 1 && (
            <Select value={String(selectorIdx)} onValueChange={val => setSelectorIdx(Number(val))}>
              <SelectTrigger className="w-full border-line bg-panel text-xs">
                <SelectValue />
              </SelectTrigger>
              <SelectContent>
                {selectors.map((sel, idx) => (
                  <SelectItem key={idx} value={String(idx)}>{selectorTitle(sel)}</SelectItem>
                ))}
              </SelectContent>
            </Select>
          )}

          {!activeSelector ? (
            <EmptyState
              title={t('edgePanel.noApmMetrics')}
              action={<Button size="sm" onClick={onClose}>{t('panel.deselect')}</Button>}
            >
              <p className="text-xs text-muted">
                {target.edgeIds.map(id => edgeById.get(id)?.relation).filter(Boolean).map(r => codeText('relation', `${r}_out`)).join(', ')}
              </p>
            </EmptyState>
          ) : (
            <>
              <dl className="grid grid-cols-3 gap-2">
                <div className="rounded-lg border border-line bg-panel px-2.5 py-2">
                  <dt className="text-[11px] text-muted">{t('edgePanel.rps')}</dt>
                  <dd className="mt-0.5 font-mono text-sm font-semibold tabular-nums text-fg">
                    {firstEdge?.rps != null ? `${firstEdge.rps.toFixed(firstEdge.rps < 1 ? 2 : 1)}/s` : '—'}
                  </dd>
                  {baseByMetric.get('rps')?.change_ratio != null && (
                    <p className="text-[10px] text-dim tabular-nums">
                      7d {(baseByMetric.get('rps')!.change_ratio! * 100).toFixed(0)}%
                    </p>
                  )}
                </div>
                <div className="rounded-lg border border-line bg-panel px-2.5 py-2">
                  <dt className="text-[11px] text-muted">{t('edgePanel.errorRate')}</dt>
                  <dd className={`mt-0.5 font-mono text-sm font-semibold tabular-nums ${(firstEdge?.error_rate ?? 0) >= 0.05 ? 'text-bad' : (firstEdge?.error_rate ?? 0) >= 0.01 ? 'text-warn' : 'text-fg'}`}>
                    {firstEdge?.error_rate != null ? formatPercent(firstEdge.error_rate) : '—'}
                  </dd>
                </div>
                <div className="rounded-lg border border-line bg-panel px-2.5 py-2">
                  <dt className="text-[11px] text-muted">P95</dt>
                  <dd className="mt-0.5 font-mono text-sm font-semibold tabular-nums text-fg">
                    {firstEdge?.p95_ms != null ? formatDuration(firstEdge.p95_ms) : '—'}
                  </dd>
                </div>
              </dl>

              {rpsSeries.length > 0 && (
                <div className="rounded-lg border border-line bg-panel pt-2">
                  <h3 className="px-3 text-xs font-medium text-muted">{t('edgePanel.rpsChart')}</h3>
                  <TimeSeriesChart title={t('edgePanel.rpsChart')} series={rpsSeries} unit="rps" range={range} height={110} legend={false} syncKey="topo-edge-panel" />
                </div>
              )}

              {latencySeries.length > 0 && (
                <div className="rounded-lg border border-line bg-panel pt-2">
                  <h3 className="px-3 text-xs font-medium text-muted">{t('edgePanel.latencyChart')}</h3>
                  <TimeSeriesChart title={t('edgePanel.latencyChart')} series={latencySeries} unit="ms" range={range} height={120} syncKey="topo-edge-panel" />
                </div>
              )}

              {activeSelector.client && (
                <div className="flex flex-wrap gap-2 border-t border-panel-2 pt-3">
                  <Link
                    to={tracesHref(activeSelector.client, undefined, {
                      from: range.start, to: range.end, serviceScope: true,
                      namespace: activeSelector.client_service_namespace, environment: activeSelector.client_deployment_environment,
                    })}
                    className="motion-fast inline-flex h-[34px] items-center gap-1.5 rounded-lg border border-line-strong bg-panel px-3 text-[13px] font-medium text-fg transition-colors hover:bg-panel-2"
                  >
                    <GitBranch size={14} aria-hidden />
                    {t('edgePanel.viewTraces')}
                  </Link>
                </div>
              )}
            </>
          )}
        </div>
      )}
    </aside>
  );
}
