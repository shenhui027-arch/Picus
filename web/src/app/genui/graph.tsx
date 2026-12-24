import type { LucideIcon } from 'lucide-react';
import { useId, useLayoutEffect, useMemo, useRef, useState, type ComponentPropsWithoutRef, type CSSProperties } from 'react';
import { figureTarget } from '../../genui/figureTarget';
import { useCrossHighlight } from '../../genui/crossHighlight';
import type { useFigureSelection } from '../../genui/useFigureSelection';
import { Tooltip } from '../../ui/Tooltip';
import { estimateTextWidth, tierTokens, type TierTone } from '../../pages/topology/map/visual';
import { layoutLayered, type LayeredResult } from '../../pages/topology/map/layoutLayered';
import { motionMs } from '../../pages/topology/motion';
import './graph.css';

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
  /** Semantic component kind (gateway, service, cache, database, etc.) mapped to tier palette. */
  kind?: string;
  /** Explicit semantic tier tone; takes precedence over `kind` when provided. */
  tier?: TierTone;
  /** The node the picture is about, drawn stronger. */
  focus?: boolean;
}

/** Maps a diagram/topology node kind to its semantic tier palette token family. */
export function nodeTierTone(kind?: string): TierTone {
  switch ((kind ?? '').trim().toLowerCase()) {
    case 'gateway':
    case 'client':
    case 'user':
    case 'network':
    case 'access':
      return 'access';
    case 'service':
    case 'function':
    case 'app':
    case 'application':
    case 'workload':
      return 'app';
    case 'cache':
    case 'queue':
    case 'middleware':
    case 'mw':
      return 'mw';
    case 'database':
    case 'storage':
    case 'data':
      return 'data';
    case 'host':
    case 'external':
    case 'cloud':
    default:
      return 'neutral';
  }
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

// Measure on interaction so short labels never cover a neighbour with a duplicate tooltip.
function GraphLabel({ text, ...props }: ComponentPropsWithoutRef<'div'> & { text: string }) {
  const [clipped, setClipped] = useState(false);
  const measure = (element: HTMLDivElement) => {
    const labels = [element, ...element.querySelectorAll('.truncate')];
    setClipped(labels.some(label => label.scrollWidth > label.clientWidth));
  };
  return (
    <Tooltip disabled={!clipped} content={<span className="[overflow-wrap:anywhere]">{text}</span>}>
      <div tabIndex={0} {...props} onPointerEnter={event => {
        measure(event.currentTarget);
        props.onPointerEnter?.(event);
      }} onFocus={event => {
        measure(event.currentTarget);
        props.onFocus?.(event);
      }} />
    </Tooltip>
  );
}

const nodeW = 156;
const nodeH = 46;
const pad = 8;

// One crisp wave per hop (~110ms) so multi-hop graphs reveal fluidly without dragging.
function drawDelay(level: number, index: number) {
  const delayMs = Math.min(level, 4) * 110 + Math.min(index, 6) * 20;
  return { '--draw-delay': `${delayMs}ms` } as CSSProperties;
}

// A separate full-canvas mask for every edge is expensive on a tall graph.
function routeBounds(points: { x: number; y: number }[]) {
  const xs = points.map(p => p.x);
  const ys = points.map(p => p.y);
  const x = Math.min(...xs) - pad;
  const y = Math.min(...ys) - pad;
  return { x, y, width: Math.max(...xs) + pad - x, height: Math.max(...ys) + pad - y };
}

const statusStroke: Record<GraphStatus, string> = {
  ok: 'var(--color-line-strong)',
  warn: 'var(--color-warn)',
  bad: 'var(--color-bad)',
  unknown: 'var(--color-line-strong)',
};

const statusDot: Record<GraphStatus, string> = {
  ok: 'bg-ok ring-2 ring-ok/25',
  warn: 'bg-warn ring-2 ring-warn/30',
  bad: 'bg-bad ring-2 ring-bad/30',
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

// Place captions beside their own segment. Reserve every path first so a later
// edge cannot pass through an earlier label, regardless of SVG paint order.
function placeCaptions(layout: LayeredResult, links: GraphLink[], bands: { y: number; h: number }[], shift: number) {
  const occupied = [...layout.nodes.values(), ...bands.map(b => ({ ...b, x: -shift, w: layout.width + shift }))];
  for (const { points } of layout.routes.values()) {
    points.slice(1).forEach((b, i) => {
      const a = points[i];
      occupied.push({ x: Math.min(a.x, b.x), y: Math.min(a.y, b.y), w: Math.abs(b.x - a.x), h: Math.abs(b.y - a.y) });
    });
  }
  return links.map(link => {
    const route = layout.routes.get(`${layoutKey(link.from)}>${layoutKey(link.to)}`);
    if (!link.label || !route) return;
    const width = Math.min(116, Math.max(estimateTextWidth(link.label, 11), link.label.length * 7) + 16);
    const h = 20;
    for (const w of [width, Math.min(68, width)]) {
      for (let i = 1; i < route.points.length; i++) {
        const a = route.points[i - 1];
        const b = route.points[i];
        const y = Math.min(a.y, b.y) + Math.min(16, Math.abs(a.y - b.y) - h - 4);
        const x = (a.x + b.x - w) / 2;
        const candidates = a.x === b.x && Math.abs(a.y - b.y) >= h + 8
          ? [{ x: a.x - w - 6, y }, { x: a.x + 6, y }]
          : a.y === b.y && Math.abs(a.x - b.x) >= w / 2
            ? [{ x, y: a.y + 6 }, { x, y: a.y - h - 6 }]
            : [];
        for (const pos of candidates) {
          if (pos.x < -shift || pos.x + w > layout.width || pos.y < 0) continue;
          if (occupied.some(r => pos.x < r.x + r.w + 3 && pos.x + w + 3 > r.x && pos.y < r.y + r.h + 3 && pos.y + h + 3 > r.y)) continue;
          const box = { ...pos, w, h };
          occupied.push(box);
          return box;
        }
      }
    }
  });
}

// The shared layout joins endpoint keys with '>'. Keep that separator out of user-supplied ids.
const layoutKey = (key: string) => key.replaceAll('%', '%25').replaceAll('>', '%3E');

/** Room at the left of a tier band for its name. */
const tierLabel = 76;

/**
 * Nodes and links laid out in ranks. With `tiers` (a drawn architecture), each tier is a row from top to
 * bottom, drawn as a band with its name, and links run between the rows; otherwise ranks follow the
 * links from left to right (or top to bottom).
 */
export function GraphPicture({ nodes, links, direction = 'LR', tiers, hops, nodeSelection, edgeSelection }: {
  nodes: GraphNode[]; links: GraphLink[]; direction?: 'LR' | 'TB'; tiers?: string[];
  hops?: ReadonlyMap<string, number>;
  nodeSelection?: ReturnType<typeof useFigureSelection>;
  edgeSelection?: ReturnType<typeof useFigureSelection>;
}) {
  const marker = useId();
  const [hovered, setHovered] = useState<string>();
  const [focused, setFocused] = useState<string>();
  const { setActiveEntity, matchesEntity } = useCrossHighlight();
  const active = hovered ?? focused;
  const frame = useRef<HTMLDivElement>(null);
  const [available, setAvailable] = useState(0);
  const [drawing, setDrawing] = useState<'ready' | 'playing'>();
  useLayoutEffect(() => {
    const host = frame.current!;
    // Resolve orientation before the first paint, not midway through a stroke.
    setAvailable(host.clientWidth);
    const observer = new ResizeObserver(([entry]) => setAvailable(entry.contentRect.width));
    observer.observe(host);
    // Measure once per mounted picture. Hover, selection, refetch and the
    // transition to a saved reply must not start a second drawing.
    const duration = motionMs('slow');
    let raf = 0;
    let timer: number | undefined;
    if (duration && host.closest('[data-ui-stream]')) {
      // A cold module load can consume a whole frame. Give layout and scroll
      // anchoring one paint to settle before starting the animation clock.
      setDrawing('ready');
      raf = requestAnimationFrame(() => {
        raf = requestAnimationFrame(() => {
          setDrawing('playing');
          timer = window.setTimeout(() => setDrawing(undefined), Math.max(1500, 5 * duration));
        });
      });
    }
    return () => { observer.disconnect(); cancelAnimationFrame(raf); window.clearTimeout(timer); };
  }, []);
  const labelled = links.some(l => l.label);
  const ranks = useMemo(() => tiers ? new Map(nodes.map(n => [n.key, Math.max(0, tiers.indexOf(n.group ?? ''))]))
    : graphRanks(nodes.map(n => n.key), links), [nodes, links, tiers]);
  const levels = hops?.size ? hops : ranks;
  const layout = useMemo(() => {
    // Prefer the requested direction. Turn long paths downwards when this leaves more nodes in view.
    const singleColumn = !tiers && new Set(ranks.values()).size === nodes.length;
    const columnWidth = Math.max(nodeW, Math.min(320, available - pad * 2));
    const draw = (dir: 'LR' | 'TB') => layoutLayered(
      nodes.map(n => ({ key: layoutKey(n.key), w: dir === 'TB' && singleColumn ? columnWidth : nodeW, h: nodeH, rank: ranks.get(n.key) ?? 0 })),
      links.filter(l => l.from !== l.to).map(l => ({ from: layoutKey(l.from), to: layoutKey(l.to), weight: l.weight })),
      {
        direction: dir,
        // Labels need a straight run between ranks to sit on.
        rankGap: dir === 'LR' ? (labelled ? 128 : 34) : labelled ? 86 : tiers ? 52 : 28,
        captionSpace: dir === 'TB' && labelled ? 42 : undefined,
        nodeGap: 14,
        groupGap: 18,
        groupPad: { top: 0, right: 0, bottom: 0, left: 0 },
      },
    );
    // Horizontal routing bundles shared trunks. Captioned inputs need
    // independent ports, including sketches without explicit tiers.
    const fanIn = labelled && new Set(links.map(link => link.to)).size < links.length;
    if (tiers || direction === 'TB' || fanIn) return draw('TB');
    const across = draw('LR');
    if (!available || across.width + pad * 2 <= available) return across;
    const down = draw('TB');
    return down.width < across.width ? down : across;
  }, [nodes, links, direction, tiers, labelled, available, ranks]);

  // A tier's band spans the picture's width around its row of cards.
  const bands = useMemo(() => {
    if (!tiers) return [];
    return tiers.flatMap(name => {
      const boxes = nodes.filter(n => n.group === name).flatMap(n => layout.nodes.get(layoutKey(n.key)) ?? []);
      if (boxes.length === 0) return [];
      const top = Math.min(...boxes.map(b => b.y));
      const bottom = Math.max(...boxes.map(b => b.y + b.h));
      return [{ name, y: top - 12, h: bottom - top + 24 }];
    });
  }, [tiers, nodes, layout]);

  const shift = tiers ? tierLabel : 0;
  const width = layout.width + pad * 2 + shift;
  const focusKey = nodes.find(node => node.focus)?.key;
  const focusBox = focusKey && layout.nodes.get(layoutKey(focusKey));
  const centered = useRef<{ key: string; width: number } | null>(null);
  // Open a narrow viewport on the requested service. Refreshing metrics or
  // hovering a neighbour must never undo a reader's horizontal scroll.
  useLayoutEffect(() => {
    const host = frame.current;
    if (!host || !focusKey || !focusBox || !available) return;
    if (centered.current?.key === focusKey && centered.current.width === available) return;
    centered.current = { key: focusKey, width: available };
    if (width > available) host.scrollLeft = pad + shift + focusBox.x + (focusBox.w - available) / 2;
  }, [focusKey, focusBox, available, width, shift]);
  const captions = useMemo(() => placeCaptions(layout, links, bands, shift), [layout, links, bands, shift]);
  const height = Math.max(layout.height, ...captions.map(c => c ? c.y + c.h : 0)) + pad * 2 + (tiers ? 24 : 0);
  const top = pad + (tiers ? 12 : 0);
  return (
    <div ref={frame} className="overflow-x-auto overscroll-x-contain">
      {/* Keep text at its intended size even inside a narrow reply. */}
      <svg viewBox={`0 0 ${width} ${height}`} width={width} height={height} className="picus-a2ui-graph mx-auto block max-w-none" data-drawing={drawing} role="group">
        <defs>
          <marker id={marker} viewBox="0 0 8 8" refX="7" refY="4" markerUnits="userSpaceOnUse" markerWidth="10" markerHeight="10" orient="auto-start-reverse">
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
            const route = layout.routes.get(`${layoutKey(link.from)}>${layoutKey(link.to)}`);
            if (!route?.path) return null;
            const status = link.status ?? 'ok';
            const adjacent = active === link.from || active === link.to;
            const stroke = adjacent && (status === 'ok' || status === 'unknown') ? 'var(--color-selection-ink)' : linkStroke[status] ?? linkStroke.unknown;
            const caption = captions[index];
            const flowing = Boolean(link.flowing) && !link.dashed;
            const from = levels.get(link.from) ?? 0;
            const to = levels.get(link.to) ?? 0;
            const mask = drawing ? `url(#${marker}-edge-${index})` : undefined;
            return (
              <g key={index} {...(edgeSelection && figureTarget(edgeSelection, index))}
                style={drawing ? drawDelay(Math.min(from, to), index) : undefined}
                aria-label={edgeSelection?.enabled ? [link.from, link.to, link.label].filter(Boolean).join(' → ') : undefined}
                opacity={active && !adjacent && !edgeSelection?.indices.includes(index) ? 0.45 : 1}>
                <path
                  d={route.path}
                  fill="none"
                  stroke={stroke}
                  strokeOpacity={!adjacent && (status === 'ok' || status === 'unknown') ? 0.85 : 1}
                  strokeWidth={adjacent ? 2.2 : status === 'bad' ? 1.8 : 1.5}
                  strokeDasharray={link.dashed ? '5 4' : undefined}
                  markerEnd={`url(#${marker})`}
                  mask={mask}
                />
                {/* Reveal the measured route itself. The mask can open in
                    either direction without reversing traffic or its arrow. */}
                {drawing && (
                  <mask id={`${marker}-edge-${index}`} maskUnits="userSpaceOnUse" {...routeBounds(route.points)} style={{ maskType: 'alpha' }}>
                    <path d={route.path} fill="none" stroke="currentColor" strokeWidth={12} pathLength={1}
                      strokeLinecap="round" strokeDasharray={1} data-incoming={from > to || undefined} />
                  </mask>
                )}
                {edgeSelection?.enabled && !(link.label && !caption) && <path d={route.path} fill="none" stroke="transparent" strokeWidth={12} />}
                {link.label && !caption && (
                  <Tooltip content={link.label}>
                    <path d={route.path} fill="none" stroke="transparent" strokeWidth={10} tabIndex={edgeSelection?.enabled ? -1 : 0}
                      aria-label={`${link.from} → ${link.to} · ${link.label}`} />
                  </Tooltip>
                )}
                {/* Measured traffic: small beads drifting along the solid line toward the callee. */}
                {flowing && (
                  <path d={route.path} mask={mask} fill="none" stroke={stroke} strokeWidth={2.4} strokeLinecap="round" strokeDasharray="0.1 14" className="picus-a2ui-flow" />
                )}
                {link.label && caption && (
                  <foreignObject x={caption.x} y={caption.y} width={caption.w} height={caption.h} className="overflow-visible">
                    <div className="flex h-5 items-center justify-center">
                      <GraphLabel tabIndex={edgeSelection?.enabled ? -1 : 0} text={link.label} className={`max-w-full truncate rounded-full border border-line bg-panel/95 px-2 font-mono text-[11px] leading-4 tabular-nums shadow-xs ${status === 'bad' ? 'border-bad/35 text-bad-text' : status === 'warn' ? 'border-warn/35 text-warn' : 'text-muted'}`}>
                        {link.label}
                      </GraphLabel>
                    </div>
                  </foreignObject>
                )}
              </g>
            );
          })}
          {nodes.map((node, index) => {
            const box = layout.nodes.get(layoutKey(node.key));
            if (!box) return null;
            const status = node.status ?? 'unknown';
            const tier = node.tier ?? nodeTierTone(node.kind);
            const palette = tierTokens(tier);
            const crossMatched = matchesEntity(node.label) || matchesEntity(node.key);
            const borderColor = node.focus || active === node.key || crossMatched
              ? 'var(--color-selection-ink)'
              : status === 'bad' || status === 'warn'
                ? statusStroke[status]
                : `color-mix(in srgb, ${palette.line} 72%, var(--color-line))`;
            return (
              <foreignObject key={node.key} x={box.x} y={box.y} width={box.w} height={box.h} className="overflow-visible"
                style={drawing ? drawDelay(levels.get(node.key) ?? 0, node.focus ? 0 : index) : undefined}>
                <GraphLabel
                  {...(nodeSelection && figureTarget(nodeSelection, index))}
                  data-tier={tier}
                  data-cross-highlighted={crossMatched || undefined}
                  text={node.sub ? `${node.label} · ${node.sub}` : node.label}
                  onPointerEnter={() => { setHovered(node.key); setActiveEntity(node.label); }}
                  onPointerLeave={() => { setHovered(undefined); setActiveEntity(null); }}
                  onFocus={() => { setFocused(node.key); setActiveEntity(node.label); }}
                  onBlur={() => { setFocused(undefined); setActiveEntity(null); }}
                  className={`flex h-full focus-visible:-outline-offset-2 items-center gap-2 rounded-[10px] border px-2.5 transition-[border-color,box-shadow,background-color] duration-[var(--motion-state,150ms)] ${node.focus || crossMatched ? 'ring-2 ring-selection-ink/25' : ''}`}
                  style={{
                    borderColor,
                    background: `linear-gradient(135deg, color-mix(in srgb, ${palette.wash} 70%, var(--color-panel)), var(--color-panel) 78%)`,
                    boxShadow: 'var(--picus-shadow-node)',
                  }}
                >
                  <span
                    className="flex size-7 shrink-0 items-center justify-center rounded-lg"
                    style={{
                      backgroundColor: palette.soft,
                      color: palette.fg,
                      boxShadow: `inset 0 0 0 1px color-mix(in srgb, ${palette.line} 40%, transparent)`,
                    }}
                  >
                    <node.icon size={15} aria-hidden />
                  </span>
                  <span className="flex min-w-0 flex-1 flex-col">
                    <span className="truncate text-xs font-medium leading-4 text-fg">{node.label}</span>
                    {node.sub && <span className="truncate text-[11px] leading-4 text-muted">{node.sub}</span>}
                  </span>
                  {node.status && <span className={`size-2 shrink-0 rounded-full ${statusDot[status]}`} aria-hidden />}
                </GraphLabel>
              </foreignObject>
            );
          })}
        </g>
      </svg>
    </div>
  );
}
