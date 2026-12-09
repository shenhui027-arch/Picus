import {
  Box, Cloud, Database, DatabaseZap, Globe, HardDrive, Hexagon, Monitor, MessagesSquare, Network, Server, Split, User, Zap, type LucideIcon,
} from 'lucide-react';
import { useEffect, useMemo, useRef, useState, type RefObject } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ChartSkeleton } from '../../../ui/ChartSkeleton';
import { catalogEntry, useCatalog } from '../../topology/catalog';
import { formatCompactMs, formatCompactRps } from '../../topology/format';
import { iconForKey } from '../../topology/icons';
import { useTopologyMap, type MapComponent, type MapLink, type MapView } from '../../topology/map/api';
import { GraphPicture, type GraphLink, type GraphNode, type GraphStatus } from './graph';

/** Whether the element is narrower than `px`: a phone draws the calls top to bottom instead of left to right. */
function useNarrow(ref: RefObject<HTMLElement | null>, px = 520): boolean {
  const [narrow, setNarrow] = useState(false);
  useEffect(() => {
    const element = ref.current;
    if (!element) return;
    const observer = new ResizeObserver(([entry]) => setNarrow(entry.contentRect.width < px));
    observer.observe(element);
    return () => observer.disconnect();
  }, [ref, px]);
  return narrow;
}

/** Components a live topology shows at most; past that the reader is sent to the topology page. */
const maxNodes = 24;

export interface TopologyProps {
  focus?: string;
  depth?: number;
  title?: string;
}

/** The components around `focus` (by name or key) within `depth` hops, or the whole map when it is small. */
export function topologySlice(map: MapView, focus: string | undefined, depth = 1): { components: MapComponent[]; links: MapLink[]; center?: MapComponent } | null {
  const wanted = focus?.trim().toLowerCase();
  let center: MapComponent | undefined;
  let keep: Set<string>;
  if (wanted) {
    center =
      map.components.find(c => c.name.toLowerCase() === wanted || c.key.toLowerCase() === wanted) ??
      map.components.find(c => c.name.toLowerCase().includes(wanted));
    if (!center) return null;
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
  const components = map.components.filter(c => keep.has(c.key)).slice(0, maxNodes);
  const shown = new Set(components.map(c => c.key));
  return { components, links: map.links.filter(l => shown.has(l.from) && shown.has(l.to)), center };
}

function linkLabel(link: MapLink): string | undefined {
  const parts: string[] = [];
  if (link.rps) parts.push(formatCompactRps(link.rps));
  if (link.err_rate && link.err_rate >= 0.001) parts.push(`${(link.err_rate * 100).toFixed(link.err_rate >= 0.1 ? 0 : 1)}%`);
  else if (link.p95_ms && link.status !== 'ok') parts.push(formatCompactMs(link.p95_ms));
  return parts.join(' · ') || undefined;
}

/** The live topology around a service: what calls it, what it calls, and how healthy each link is. Drawn from the topology the console measured, so it never shows a link that is not there. */
export function TopologyView({ focus, depth, title }: TopologyProps) {
  const { t } = useTranslation('assistant');
  const frame = useRef<HTMLElement>(null);
  const narrow = useNarrow(frame);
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
  else body = <GraphPicture nodes={picture.nodes} links={picture.links} direction={narrow ? 'TB' : 'LR'} />;

  const node = slice?.center?.node_ids[0];
  return (
    <figure ref={frame} className="m-0 flex min-w-0 flex-col gap-2 rounded-xl border border-panel-2 bg-bg/45 px-3 py-2.5">
      <figcaption className="flex items-center justify-between gap-2">
        <span className="flex min-w-0 items-center gap-1.5 text-xs font-medium text-muted">
          <Network size={13} aria-hidden className="shrink-0 text-accent-fg" />
          <span className="truncate">{title ?? (focus ? t('a2ui.topologyAround', { name: slice?.center?.name ?? focus }) : t('a2ui.topology'))}</span>
          <span className="shrink-0 rounded-full bg-ok-soft px-1.5 text-[10px] font-medium leading-4 text-ok">{t('a2ui.live')}</span>
        </span>
        <Link to={node ? `/topology?node=${node}` : '/topology'} className="shrink-0 text-xs text-accent-fg hover:underline">
          {t('a2ui.openTopology')}
        </Link>
      </figcaption>
      {body}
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
  title?: string;
  direction?: 'LR' | 'TB';
  nodes: { id: string; label: string; kind?: string; sub?: string; group?: string; status?: GraphStatus }[];
  edges: { from: string; to: string; label?: string; dashed?: boolean; status?: GraphStatus }[];
}

/** A drawn architecture or flow: a proposal, an explanation, a path the model reasoned about. Marked as a sketch, unlike the live topology. */
export function DiagramView({ title, direction, nodes, edges }: DiagramProps) {
  const { t } = useTranslation('assistant');
  const frame = useRef<HTMLElement>(null);
  const narrow = useNarrow(frame);
  const picture = useMemo(() => {
    const known = new Set(nodes.map(n => n.id));
    // Groups are tiers, top to bottom in the order the model first named them; a node without one joins the first.
    const named = [...new Set(nodes.flatMap(n => (n.group ? [n.group] : [])))];
    return {
      tiers: named.length > 0 ? named : undefined,
      nodes: nodes.map(n => ({ key: n.id, label: n.label, sub: n.sub, icon: diagramKinds[n.kind ?? ''] ?? Hexagon, status: n.status, group: n.group ?? named[0] })),
      links: edges.filter(e => known.has(e.from) && known.has(e.to)).map(e => ({ from: e.from, to: e.to, label: e.label, dashed: e.dashed, status: e.status })),
    };
  }, [nodes, edges]);
  return (
    <figure ref={frame} className="m-0 flex min-w-0 flex-col gap-2 rounded-xl border border-panel-2 bg-bg/45 px-3 py-2.5">
      <figcaption className="flex items-center gap-1.5 text-xs font-medium text-muted">
        <span className="truncate">{title}</span>
        <span className="shrink-0 rounded-full border border-panel-2 px-1.5 text-[10px] font-medium leading-4 text-dim">{t('a2ui.sketch')}</span>
      </figcaption>
      <GraphPicture nodes={picture.nodes} links={picture.links} direction={narrow ? 'TB' : direction} tiers={picture.tiers} />
    </figure>
  );
}
