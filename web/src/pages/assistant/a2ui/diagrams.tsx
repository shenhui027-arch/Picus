import { formatPercent } from '../../../lib/format';
import {
  ArrowUpRight, Box, Cloud, Database, DatabaseZap, Globe, HardDrive, Hexagon, Monitor, MessagesSquare, Network, Server, Split, User, Zap, type LucideIcon,
} from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ChartSkeleton } from '../../../ui/chart/ChartSkeleton';
import { catalogEntry, useCatalog } from '../../topology/catalog';
import { formatCompactMs, formatCompactRps } from '../../topology/format';
import { iconForKey } from '../../topology/icons';
import { useTopologyMap, type MapComponent, type MapLink, type MapView } from '../../topology/map/api';
import { useFigureSelection } from './useFigureSelection';
import { figureTarget } from './figureTarget';
import { GraphPicture, type GraphLink, type GraphNode, type GraphStatus } from './graph';

/** Components a live topology shows at most; past that the reader is sent to the topology page. */
const maxNodes = 24;

export interface TopologyProps {
  componentId?: string;
  focus?: string;
  depth?: number;
  title?: string;
}

/** The components around `focus` (by name or key) within `depth` hops, or the whole map when it is small. */
export function topologySlice(map: MapView, focus: string | undefined, depth = 1): { components: MapComponent[]; links: MapLink[]; total: number; center?: MapComponent } | null {
  const wanted = focus?.trim().toLowerCase();
  let center: MapComponent | undefined;
  let keep: Set<string>;
  if (wanted) {
    const exact = map.components.filter(c => c.key === focus?.trim() || c.name === focus?.trim());
    const matches = exact.length ? exact : map.components.filter(c => c.key.toLowerCase() === wanted || c.name.toLowerCase() === wanted);
    if (matches.length !== 1) return null;
    center = matches[0];
    keep = new Set([center.key]);
    let edge = [center.key];
    for (let hop = 0; hop < Math.min(Math.max(depth, 1), 3); hop += 1) {
      const next: string[] = [];
      for (const link of map.links) {
        for (const [a, b] of [[link.from, link.to], [link.to, link.from]] as const) {
          if (edge.includes(a) && !keep.has(b)) {
            keep.add(b);
            next.push(b);
          }
        }
      }
      edge = next;
    }
  } else {
    keep = new Set(map.components.map(c => c.key));
  }
  // The breadth-first insertion order keeps the focus and closest neighbors when capped.
  const selected = new Set([...keep].slice(0, maxNodes));
  const components = map.components.filter(c => selected.has(c.key));
  return { components, links: map.links.filter(l => selected.has(l.from) && selected.has(l.to)), center, total: keep.size };
}

function linkLabel(link: MapLink): string | undefined {
  const parts: string[] = [];
  if (link.rps != null) parts.push(link.rps > 0 && link.rps < 0.05 ? '<0.1/s' : formatCompactRps(link.rps));
  if (link.err_rate != null && link.err_rate > 0) parts.push(formatPercent(link.err_rate));
  else if (link.p95_ms != null && link.status !== 'ok') parts.push(link.p95_ms > 0 && link.p95_ms < 0.05 ? '<0.1ms' : formatCompactMs(link.p95_ms));
  return parts.join(' · ') || undefined;
}

/** The live topology around a service: what calls it, what it calls, and how healthy each link is. Drawn from the topology the console measured, so it never shows a link that is not there. */
export function TopologyView({ componentId = '', focus, depth, title }: TopologyProps) {
  const { t } = useTranslation('assistant');
  const label = title ?? (focus ? t('a2ui.topologyAround', { name: focus }) : t('a2ui.topology'));
  const choice = useFigureSelection(componentId, label + ' · ' + t('a2ui.figure.liveReference'));
  useCatalog();
  const map = useTopologyMap(null);
  const slice = useMemo(() => (map.data ? topologySlice(map.data, focus, depth) : undefined), [map.data, focus, depth]);
  const picture = useMemo(() => {
    if (!slice) return null;
    const nodes: GraphNode[] = slice.components.map(c => {
      const family = catalogEntry(c.family)?.family;
      return {
        key: c.key,
        label: c.name,
        sub: [family?.display, c.instances > 1 ? `×${c.instances}` : ''].filter(Boolean).join(' '),
        icon: c.kind === 'service' ? Box : c.kind === 'external' ? Globe : iconForKey(family?.icon),
        status: c.status as GraphStatus,
        focus: c.key === slice.center?.key,
      };
    });
    const links: GraphLink[] = slice.links.map(l => ({ from: l.from, to: l.to, label: linkLabel(l), status: l.status as GraphStatus, dashed: l.mode === 'async', weight: l.rps, flowing: (l.rps ?? 0) > 0 }));
    return { nodes, links };
  }, [slice]);

  let body;
  if (map.isPending) body = <ChartSkeleton height={180} />;
  else if (map.isError) body = <p className="m-0 py-6 text-center text-xs text-bad-text">{t('a2ui.topologyFailed', { error: map.error.message })}</p>;
  else if (slice === null) body = <p className="m-0 py-6 text-center text-xs text-dim">{t('a2ui.topologyMissing', { name: focus })}</p>;
  else if (!picture || picture.nodes.length === 0) body = <p className="m-0 py-6 text-center text-xs text-dim">{t('a2ui.chartEmpty')}</p>;
  else body = <GraphPicture nodes={picture.nodes} links={picture.links} />;

  const node = slice?.center?.node_ids[0];
  return (
    <figure {...figureTarget(choice, undefined, true)} className="m-0 flex min-w-0 flex-col gap-2 rounded-xl border border-panel-2 bg-bg/45 px-3 py-2.5">
      <figcaption className="flex items-center justify-between gap-2">
        <span className="flex min-w-0 items-center gap-1.5 text-[13px] font-medium text-fg">
          <Network size={13} aria-hidden className="shrink-0 text-accent-fg" />
          <span className="min-w-0">{title ?? (focus ? t('a2ui.topologyAround', { name: slice?.center?.name ?? focus }) : t('a2ui.topology'))}</span>
          {map.isSuccess && picture && picture.nodes.length > 0 && <span className="shrink-0 rounded-full bg-ok-soft px-1.5 text-[10px] font-medium leading-4 text-ok">{t('a2ui.live')}</span>}
        </span>
        <Link to={node ? `/topology?node=${node}` : '/topology'} className="inline-flex shrink-0 items-center gap-1 rounded-sm py-1 text-xs text-accent-fg hover:underline focus-visible:underline">
          {t('a2ui.openTopology')}<ArrowUpRight size={13} aria-hidden />
        </Link>
      </figcaption>
      {body}
      {choice.enabled && <span className="text-xs text-dim">{t('a2ui.figure.liveReference')}</span>}
      {map.isSuccess && slice && slice.total > slice.components.length && (
        <span className="text-xs text-dim">{t('steps.truncated')} · {slice.components.length} / {slice.total}</span>
      )}
    </figure>
  );
}

/** Icons of the parts a diagram may draw. */
export const diagramKinds: Record<string, LucideIcon> = {
  service: Box,
  gateway: Split,
  database: Database,
  cache: DatabaseZap,
  queue: MessagesSquare,
  storage: HardDrive,
  host: Server,
  user: User,
  client: Monitor,
  external: Globe,
  cloud: Cloud,
  function: Zap,
  network: Network,
};

export interface DiagramProps {
  componentId?: string;
  title?: string;
  direction?: 'LR' | 'TB';
  nodes: { id: string; label: string; kind?: string; sub?: string; group?: string; status?: GraphStatus }[];
  edges: { from: string; to: string; label?: string; dashed?: boolean; status?: GraphStatus }[];
}

/** A drawn architecture or flow: a proposal, an explanation, a path the model reasoned about. Marked as a sketch, unlike the live topology. */
export function DiagramView({ componentId = '', title, direction, nodes, edges }: DiagramProps) {
  const { t } = useTranslation('assistant');
  const label = title || t('a2ui.sketch');
  const nodeSelection = useFigureSelection(componentId, label, 'nodes', undefined, i => nodes[i]?.label);
  const edgeSelection = useFigureSelection(componentId, label, 'edges', undefined, i => {
    const edge = edges[i];
    const name = (id: string) => nodes.find(node => node.id === id)?.label ?? id;
    return edge && name(edge.from) + ' → ' + name(edge.to);
  });
  const picture = useMemo(() => {
    // Groups are tiers, top to bottom in the order the model first named them; a node without one joins the first.
    const named = [...new Set(nodes.flatMap(n => (n.group ? [n.group] : [])))];
    return {
      tiers: named.length > 0 ? named : undefined,
      nodes: nodes.map(n => ({ key: n.id, label: n.label, sub: n.sub, icon: diagramKinds[n.kind ?? ''] ?? Hexagon, status: n.status, group: n.group ?? named[0] })),
      links: edges.map(e => ({ from: e.from, to: e.to, label: e.label, dashed: e.dashed, status: e.status })),
    };
  }, [nodes, edges]);
  return (
    <figure {...figureTarget(nodeSelection, undefined, true)} className="m-0 flex min-w-0 flex-col gap-2 rounded-xl border border-panel-2 bg-bg/45 px-3 py-2.5">
      <figcaption className="flex items-center gap-1.5 text-[13px] font-medium text-fg">
        <span className="min-w-0">{title}</span>
        <span className="shrink-0 rounded-full border border-panel-2 px-1.5 text-[10px] font-medium leading-4 text-dim">{t('a2ui.sketch')}</span>
      </figcaption>
      <GraphPicture nodes={picture.nodes} links={picture.links} direction={direction} tiers={picture.tiers}
        nodeSelection={nodeSelection} edgeSelection={edgeSelection} />
    </figure>
  );
}
