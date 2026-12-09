import type { LucideIcon } from 'lucide-react';
import { useId, useMemo } from 'react';
import { layoutLayered } from '../../topology/map/layoutLayered';

/**
 * A node-and-arrow picture for an interface: the live topology and the drawn diagram both use it.
 * Placement is the topology page's layered layout (ranks along the calls, crossings kept down, busy
 * links kept short); drawing is plain SVG for the links and small cards for the nodes, so a picture
 * in a reply stays light and reads like the topology page.
 */

export type GraphStatus = 'ok' | 'warn' | 'bad' | 'unknown';

export interface GraphNode {
  key: string;
  label: string;
  sub?: string;
  icon: LucideIcon;
  status?: GraphStatus;
  group?: string;
  /** The node the picture is about, drawn stronger. */
  focus?: boolean;
}

export interface GraphLink {
  from: string;
  to: string;
  label?: string;
  status?: GraphStatus;
  dashed?: boolean;
  /** Traffic, to keep busy links short. */
  weight?: number;
  /** Measured traffic is moving along it: the dashes drift toward the callee. */
  flowing?: boolean;
}

const nodeW = 156;
const nodeH = 46;
const pad = 8;

const statusStroke: Record<GraphStatus, string> = {
  ok: 'var(--color-line-strong)',
  warn: 'var(--color-warn)',
  bad: 'var(--color-bad)',
  unknown: 'var(--color-line-strong)',
};

const statusDot: Record<GraphStatus, string> = {
  ok: 'bg-ok',
  warn: 'bg-warn',
  bad: 'bg-bad',
  unknown: 'bg-line-strong',
};

const linkStroke: Record<GraphStatus, string> = {
  ok: 'var(--color-dim)',
  warn: 'var(--color-warn)',
  bad: 'var(--color-bad)',
  unknown: 'var(--color-dim)',
};

/** Ranks along the links: each node one past the longest chain leading to it; links that close a cycle are ignored. */
export function graphRanks(keys: readonly string[], links: readonly Pick<GraphLink, 'from' | 'to'>[]): Map<string, number> {
  const out = new Map<string, string[]>();
  for (const key of keys) out.set(key, []);
  for (const link of links) if (out.has(link.from) && out.has(link.to) && link.from !== link.to) out.get(link.from)!.push(link.to);
  // Drop back edges (a depth-first search from every node in order), leaving an acyclic graph.
  const state = new Map<string, 1 | 2>();
  const forward = new Map<string, string[]>(keys.map(k => [k, []]));
  const visit = (key: string) => {
    state.set(key, 1);
    for (const next of out.get(key) ?? []) {
      if (state.get(next) === 1) continue;
      forward.get(key)!.push(next);
      if (!state.has(next)) visit(next);
    }
    state.set(key, 2);
  };
  for (const key of keys) if (!state.has(key)) visit(key);
  const rank = new Map<string, number>(keys.map(k => [k, 0]));
  // Longest path over the acyclic graph, by relaxing in topological order.
  const indegree = new Map<string, number>(keys.map(k => [k, 0]));
  for (const nexts of forward.values()) for (const n of nexts) indegree.set(n, (indegree.get(n) ?? 0) + 1);
  const queue = keys.filter(k => indegree.get(k) === 0);
  while (queue.length > 0) {
    const key = queue.shift()!;
    for (const next of forward.get(key) ?? []) {
      rank.set(next, Math.max(rank.get(next)!, rank.get(key)! + 1));
      indegree.set(next, indegree.get(next)! - 1);
      if (indegree.get(next) === 0) queue.push(next);
    }
  }
  return rank;
}

/** Where a link's label sits: the middle of its longest straight run, clear of the bends by the cards. */
export function labelPoint(points: readonly { x: number; y: number }[]): { x: number; y: number } | undefined {
  let best: { x: number; y: number } | undefined;
  let longest = -1;
  for (let i = 1; i < points.length; i += 1) {
    const a = points[i - 1];
    const b = points[i];
    const length = Math.hypot(b.x - a.x, b.y - a.y);
    if (length > longest) {
      longest = length;
      best = { x: (a.x + b.x) / 2, y: (a.y + b.y) / 2 };
    }
  }
  return best ?? points[0];
}

/** Room at the left of a tier band for its name. */
const tierLabel = 76;

/**
 * Nodes and links laid out in ranks. With `tiers` (a drawn architecture), each tier is a row from top to
 * bottom, drawn as a band with its name, and links run between the rows; otherwise ranks follow the
 * links from left to right (or top to bottom).
 */
export function GraphPicture({ nodes, links, direction = 'LR', tiers }: { nodes: GraphNode[]; links: GraphLink[]; direction?: 'LR' | 'TB'; tiers?: string[] }) {
  const marker = useId();
  const dir = tiers ? 'TB' : direction;
  const labelled = links.some(l => l.label);
  const layout = useMemo(() => {
    const ranks = tiers ? new Map(nodes.map(n => [n.key, Math.max(0, tiers.indexOf(n.group ?? ''))])) : graphRanks(nodes.map(n => n.key), links);
    return layoutLayered(
      nodes.map(n => ({ key: n.key, w: nodeW, h: nodeH, rank: ranks.get(n.key) ?? 0 })),
      links.filter(l => l.from !== l.to).map(l => ({ from: l.from, to: l.to, weight: l.weight })),
      {
        direction: dir,
        // Labels need a straight run between ranks to sit on.
        rankGap: dir === 'LR' ? (labelled ? 104 : 64) : tiers ? 52 : labelled ? 56 : 40,
        nodeGap: 14,
        groupGap: 18,
        groupPad: { top: 0, right: 0, bottom: 0, left: 0 },
      },
    );
  }, [nodes, links, dir, tiers, labelled]);

  // A tier's band spans the picture's width around its row of cards.
  const bands = useMemo(() => {
    if (!tiers) return [];
    return tiers.flatMap(name => {
      const boxes = nodes.filter(n => n.group === name).flatMap(n => layout.nodes.get(n.key) ?? []);
      if (boxes.length === 0) return [];
      const top = Math.min(...boxes.map(b => b.y));
      const bottom = Math.max(...boxes.map(b => b.y + b.h));
      return [{ name, y: top - 12, h: bottom - top + 24 }];
    });
  }, [tiers, nodes, layout]);

  const shift = tiers ? tierLabel : 0;
  const width = layout.width + pad * 2 + shift;
  const height = layout.height + pad * 2 + (tiers ? 24 : 0);
  const top = pad + (tiers ? 12 : 0);
  return (
    <div className="overflow-x-auto">
      {/* Shrinks with the reply down to about two thirds, then scrolls sideways. */}
      <div className="relative mx-auto" style={{ width: '100%', maxWidth: width, minWidth: Math.min(width, width * 0.66) }}>
        <svg viewBox={`0 0 ${width} ${height}`} className="block h-auto w-full" role="img">
          <defs>
            <marker id={marker} viewBox="0 0 8 8" refX="7" refY="4" markerWidth="7" markerHeight="7" orient="auto-start-reverse">
              <path d="M0,0.5 L7,4 L0,7.5 Z" fill="context-stroke" />
            </marker>
          </defs>
          {bands.map(band => (
            <g key={band.name}>
              <rect x={0.5} y={top + band.y} width={width - 1} height={band.h} rx={10} fill="color-mix(in oklab, var(--color-panel-2) 40%, transparent)" stroke="var(--color-line)" />
              <text x={12} y={top + band.y + band.h / 2} dominantBaseline="middle" fontSize={11} fontWeight={500} fill="var(--color-muted)">
                {band.name}
              </text>
            </g>
          ))}
          <g transform={`translate(${pad + shift} ${top})`}>
            {links.map((link, index) => {
              const route = layout.routes.get(`${link.from}>${link.to}`);
              if (!route) return null;
              const status = link.status ?? 'ok';
              const mid = labelPoint(route.points);
              const flowing = Boolean(link.flowing) && !link.dashed;
              return (
                <g key={index}>
                  <path
                    d={route.path}
                    fill="none"
                    stroke={linkStroke[status]}
                    strokeOpacity={status === 'ok' || status === 'unknown' ? 0.6 : 1}
                    strokeWidth={status === 'bad' ? 1.8 : 1.3}
                    strokeDasharray={link.dashed ? '5 4' : undefined}
                    markerEnd={`url(#${marker})`}
                  />
                  {/* Measured traffic: small beads drifting along the solid line toward the callee. */}
                  {flowing && (
                    <path d={route.path} fill="none" stroke={linkStroke[status]} strokeWidth={2.4} strokeLinecap="round" strokeDasharray="0.1 14" className="picus-a2ui-flow" />
                  )}
                  {link.label && mid && (
                    <foreignObject x={mid.x - 60} y={mid.y - 10} width={120} height={20} className="overflow-visible">
                      <div className="flex h-5 items-center justify-center">
                        <span className={`whitespace-nowrap rounded-full border border-panel-2 bg-panel px-1.5 font-mono text-[10px] leading-4 tabular-nums ${status === 'bad' ? 'text-bad-text' : status === 'warn' ? 'text-warn' : 'text-muted'}`}>
                          {link.label}
                        </span>
                      </div>
                    </foreignObject>
                  )}
                </g>
              );
            })}
            {nodes.map(node => {
              const box = layout.nodes.get(node.key);
              if (!box) return null;
              const status = node.status ?? 'unknown';
              return (
                <foreignObject key={node.key} x={box.x} y={box.y} width={box.w} height={box.h}>
                  <div
                    className={`flex h-full items-center gap-2 rounded-[10px] border bg-panel px-2.5 ${node.focus ? 'shadow-[0_0_0_3px_var(--color-accent-soft)]' : ''}`}
                    style={{ borderColor: node.focus ? 'var(--color-accent)' : statusStroke[status] }}
                    title={node.sub ? `${node.label} · ${node.sub}` : node.label}
                  >
                    <span className="flex size-7 shrink-0 items-center justify-center rounded-lg bg-panel-2 text-accent-fg">
                      <node.icon size={15} aria-hidden />
                    </span>
                    <span className="flex min-w-0 flex-1 flex-col">
                      <span className="truncate text-xs font-medium leading-4 text-fg">{node.label}</span>
                      {node.sub && <span className="truncate text-[10px] leading-3.5 text-dim">{node.sub}</span>}
                    </span>
                    {node.status && <span className={`size-1.5 shrink-0 rounded-full ${statusDot[status]}`} aria-hidden />}
                  </div>
                </foreignObject>
              );
            })}
          </g>
        </svg>
      </div>
    </div>
  );
}
