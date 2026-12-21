import { useMemo, type KeyboardEvent, type MouseEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { formatPercent } from '../../../lib/format';
import { useChartPick } from '../../../ui/chart/useChartPick';
import { formatCompactMs, formatCompactRps } from '../format';
import type { MapLink, MapView } from './api';

type Pair = Pick<MapLink, 'from' | 'to'>;
const pair = ({ from, to }: Pair) => JSON.stringify([from, to]);

/** A drawn route can combine many calls. Never attribute a bundle's metrics to its first member. */
export function indexCalls(links: MapLink[]) {
  const exact = new Map<string, MapLink | null>();
  for (const link of links) {
    const key = pair(link);
    exact.set(key, exact.has(key) ? null : link);
  }
  return (via: Pair[]) => {
    if (via.length !== 1) return;
    const link = exact.get(pair(via[0]));
    if (!link?.edge_ids?.length || link.edge_ids.some(id => !id.trim())) return;
    const ids = [...new Set(link.edge_ids)].sort();
    return { link, ids, key: JSON.stringify([link.from, link.to, ids]) };
  };
}

/** Screen-only hit targets shared by the architecture diagram and the flow canvas. */
export function useEdgeSelection(map: MapView, editing = false) {
  const { t } = useTranslation('topology');
  const pick = useChartPick('topology:call');
  const resolve = useMemo(() => indexCalls(map.links), [map.links]);
  const names = useMemo(() => new Map(map.components.map(c => [c.key, c.fullName || c.name])), [map.components]);
  return useMemo(() => {
    if (!pick.enabled || editing) return;
    const selected = new Set(pick.items.map(item => item.key));
    return (via: Pair[]) => {
      const match = resolve(via);
      if (!match) return;
      const { link, ids, key } = match;
      const label = (names.get(link.from) || link.from) + ' → ' + (names.get(link.to) || link.to);
      const activate = (event: MouseEvent | KeyboardEvent) => {
        event.preventDefault();
        event.stopPropagation();
        const item = {
          key, label, pointKeys: ids,
          detail: [t(`map.edgeEvidence.${link.evidence}`), link.protocol, link.port,
            link.rps != null && formatCompactRps(link.rps),
            link.p95_ms != null && 'P95 ' + formatCompactMs(link.p95_ms),
            link.err_rate != null && t('node.metricErr', { value: formatPercent(link.err_rate) }),
          ].filter(Boolean).join(' · '),
          filters: { from: link.from, to: link.to, evidence: link.evidence, status: link.status,
            mode: link.mode, ...(link.protocol && { protocol: link.protocol }),
            ...(link.port != null && { port: String(link.port) }),
            ...(link.no_recent_calls && { no_recent_calls: 'true' }) },
          samples: [
            { series: 'rps', value: link.rps ?? null, unit: 'req/s' },
            { series: 'p95_ms', value: link.p95_ms ?? null, unit: 'ms' },
            { series: 'err_rate', value: link.err_rate ?? null, unit: 'ratio' },
          ],
        };
        pick.select(item, event.shiftKey || selected.has(key));
      };
      return {
        tabIndex: 0, role: 'button', 'aria-label': label, 'aria-pressed': selected.has(key),
        className: 'cursor-pointer focus-visible:outline-accent-fg',
        onClick: activate,
        onKeyDown(event: KeyboardEvent) {
          if (event.repeat) return;
          if (event.key === 'Enter' || event.key === ' ') activate(event);
          if (event.key === 'Escape' && selected.has(key)) { event.stopPropagation(); pick.clear(); }
        },
        onContextMenu(event: MouseEvent) {
          if (!event.altKey || !selected.has(key)) return;
          activate(event);
        },
      };
    };
  }, [pick, resolve, names, editing, t]);
}

export type EdgeSelection = ReturnType<typeof useEdgeSelection>;
