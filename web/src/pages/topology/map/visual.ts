import { useEffect, useState } from 'react';
import type { MapComponent, MapLink, MapStatus } from './api';

export const CARD_HEIGHT = 44;
export const CARD_MIN_W = 136;
export const CARD_MAX_W = 224;
export const CARD_CHROME_W = 68;
export const ENTRY_PILL_W = 38;
export const NEW_PILL_W = 42;
export const USER_W = 72;
export const USER_H = 32;
export const RANK_GAP = 44;
export const NODE_GAP = 10;
export const GROUP_GAP = 16;
export const LANE_HEADER_H = 32;
export const GROUP_PAD = { top: 38, right: 12, bottom: 12, left: 12 };

const ARROW_LEN = 7;
const round = (v: number) => Math.round(v * 10) / 10;
const pt = (p: { x: number; y: number }) => `${round(p.x)},${round(p.y)}`;

let measureCtx: CanvasRenderingContext2D | null | undefined;

/** Estimates single-line text width without DOM measurement so layout stays pure. */
export function estimateTextWidth(text: string, fontSize: number): number {
  let units = 0;
  for (const ch of text) {
    const cp = ch.codePointAt(0) ?? 0;
    if (cp >= 0x2e80) units += 1.0 * fontSize;
    else if ('mwMW'.includes(ch)) units += 0.82 * fontSize;
    else if (cp >= 0x41 && cp <= 0x5a) units += 0.68 * fontSize;
    else if ('ilI1.:-/ ·frtj!|()[]'.includes(ch)) units += 0.38 * fontSize;
    else units += 0.56 * fontSize;
  }
  return Math.ceil(units * 1.04);
}

/** Measures single-line text width via canvas when available, falling back to deterministic estimation. */
export function measureTextWidth(text: string, fontSize: number, fontWeight = 600): number {
  if (!text) return 0;
  if (measureCtx === undefined) {
    if (typeof document !== 'undefined') {
      try {
        measureCtx = document.createElement('canvas').getContext('2d');
      } catch {
        measureCtx = null;
      }
    } else {
      measureCtx = null;
    }
  }
  if (measureCtx) {
    measureCtx.font = `${fontWeight} ${fontSize}px "Segoe UI", -apple-system, BlinkMacSystemFont, "PingFang SC", "Microsoft YaHei", sans-serif`;
    const measured = measureCtx.measureText(text).width;
    if (measured > 0) return Math.ceil(measured);
  }
  return estimateTextWidth(text, fontSize);
}

/** Measures card width in [136, 224] aligned to the 8px grid so names fit on one line without wrapping. */
export function measureCardWidth(name: string, options?: { isEntry?: boolean }): number {
  const textW = measureTextWidth(name, 13, 600);
  const entryExtra = options?.isEntry ? ENTRY_PILL_W : 0;
  // Left pad (10) + 24px badge + gaps (16) + text + entry pill + status dot (8) + right pad (10) + breathing margin (4)
  const raw = CARD_CHROME_W + textW + entryExtra + 4;
  const clamped = Math.max(CARD_MIN_W, Math.min(CARD_MAX_W, raw));
  return Math.ceil(clamped / 8) * 8;
}

/** Truncates long names with middle ellipsis so both prefix and suffix remain readable without wrapping. */
export function middleEllipsis(text: string, maxChars: number): string {
  if (text.length <= maxChars) return text;
  if (maxChars <= 0) return '';
  if (maxChars < 3) return `${text.slice(0, maxChars - 1)}…`;
  const keepLeft = Math.min(maxChars - 2, Math.ceil((maxChars - 1) * 0.58));
  const keepRight = maxChars - 1 - keepLeft;
  return `${text.slice(0, keepLeft)}…${text.slice(text.length - keepRight)}`;
}

/** Middle-ellipsizes a string only when its measured pixel width exceeds `maxWidthPx`. */
export function middleEllipsisToWidth(
  text: string,
  maxWidthPx: number,
  fontSize = 13,
  fontWeight = 600,
): string {
  if (!text || maxWidthPx <= 0) return '';
  if (measureTextWidth(text, fontSize, fontWeight) <= maxWidthPx) return text;
  let lo = 1;
  let hi = text.length - 1;
  let best = 1;
  while (lo <= hi) {
    const mid = (lo + hi) >> 1;
    const candidate = middleEllipsis(text, mid);
    if (measureTextWidth(candidate, fontSize, fontWeight) <= maxWidthPx) {
      best = mid;
      lo = mid + 1;
    } else {
      hi = mid - 1;
    }
  }
  return middleEllipsis(text, best);
}

/** Two-letter badge abbreviation from catalog `abbr`, falling back to family or display name. */
export function componentAbbr(comp: Pick<MapComponent, 'abbr' | 'name' | 'family'>): string {
  const raw = (comp.abbr || comp.family || comp.name || '').replace(/[^a-zA-Z0-9\u4e00-\u9fff]/g, '');
  if (!raw) return '••';
  if (comp.abbr) return comp.abbr.slice(0, 2);
  const first = raw[0].toUpperCase();
  const second = raw[1]?.toLowerCase() ?? '';
  return `${first}${second}`;
}

export type BadgeShape = 'service' | 'gateway' | 'database' | 'middleware' | 'external';

/** Visual badge category from component kind, role, and tier. */
export function badgeShape(comp: Pick<MapComponent, 'kind' | 'tier' | 'role'>): BadgeShape {
  if (comp.kind === 'external') return 'external';
  if (comp.role === 'gateway' || comp.tier === 'access') return 'gateway';
  if (comp.kind === 'service' || comp.kind === 'workload') return 'service';
  return comp.tier === 'data' ? 'database' : 'middleware';
}

export type StatusDotShape = 'circle' | 'triangle' | 'square' | 'ring';

/** Redundant shape encoding for health status indicators (§4.5). */
export function statusDotShape(status: MapStatus): StatusDotShape {
  if (status === 'ok') return 'circle';
  if (status === 'warn') return 'triangle';
  if (status === 'bad') return 'square';
  return 'ring';
}

export type TierTone = 'access' | 'app' | 'mw' | 'data' | 'neutral';

export interface TierTokens {
  fg: string;
  soft: string;
  wash: string;
  line: string;
}

/** Maps a component's tier, kind, and role to its low-chroma tier identification tone (§4.1). */
export function tierTone(comp: Pick<MapComponent, 'kind' | 'tier' | 'role'>): TierTone {
  if (comp.kind === 'external' || comp.tier === 'observability') return 'neutral';
  if (comp.tier === 'access' || comp.role === 'gateway') return 'access';
  if (comp.tier === 'app') return 'app';
  if (comp.tier === 'middleware') return 'mw';
  if (comp.tier === 'data') return 'data';
  return 'neutral';
}

/**
 * Maps a legacy graph layer or node kind (overview, node panel, report snapshots) to a TierTone
 * by delegating to `tierTone` so every surface shares one tier-color mapping (§4.1).
 */
export function layerTierTone(layerOrKind: string | undefined): TierTone {
  switch ((layerOrKind ?? '').toLowerCase()) {
    case 'access':
    case 'gateway':
      return tierTone({ kind: 'middleware', tier: 'access', role: 'gateway' });
    case 'application':
    case 'app':
    case 'service':
    case 'process':
    case 'workload':
      return tierTone({ kind: 'service', tier: 'app', role: '' });
    case 'middleware':
    case 'cluster':
      return tierTone({ kind: 'middleware', tier: 'middleware', role: '' });
    case 'data':
    case 'datastore':
    case 'database':
      return tierTone({ kind: 'middleware', tier: 'data', role: '' });
    default:
      return tierTone({ kind: 'external', tier: 'observability', role: '' });
  }
}

/** Returns CSS variable references for a tier tone. */
export function tierTokens(tone: TierTone): TierTokens {
  return {
    fg: `var(--color-topo-tier-${tone}-fg)`,
    soft: `var(--color-topo-tier-${tone}-soft)`,
    wash: `var(--color-topo-tier-${tone}-wash)`,
    line: `var(--color-topo-tier-${tone}-line)`,
  };
}

export type FlowEdgeStyle = 'manual' | 'async' | 'tcp' | 'sync';

/** Maps MapLink mode & evidence to the four visual line styles (§4.4). */
export function flowEdgeStyle(link: Pick<MapLink, 'mode' | 'evidence'>): FlowEdgeStyle {
  if (link.evidence === 'manual') return 'manual';
  if (link.mode === 'async') return 'async';
  if (link.evidence === 'tcp') return 'tcp';
  return 'sync';
}

export type FlowEdgeTone = 'weak' | 'normal' | 'strong';

/** Logarithmic three-bucket stroke thickness paired with luminance tone (1.25 / 2 / 3 px). */
export function edgeWidthByTraffic(
  rps: number | undefined,
  isTcp: boolean,
): { width: number; tone: FlowEdgeTone } {
  if (isTcp) return { width: 1.25, tone: 'weak' };
  if (rps !== undefined && Number.isFinite(rps) && rps >= 20) return { width: 3, tone: 'strong' };
  if (rps !== undefined && Number.isFinite(rps) && rps >= 1) return { width: 2, tone: 'normal' };
  return { width: 1.25, tone: 'normal' };
}

export const STATUS_RANK: Record<MapStatus, number> = { unknown: 0, ok: 1, warn: 2, bad: 3 };

/** Returns the topology status dot class matching `.flow-dot-*` CSS rules. */
export function statusDotClass(status: MapStatus): string {
  if (status === 'bad') return 'flow-dot-bad';
  if (status === 'warn') return 'flow-dot-warn';
  if (status === 'ok') return 'flow-dot-ok';
  return 'flow-dot-unknown';
}

/** Observes `<html data-theme>` for canvas libraries that need `'light' | 'dark'`. */
export function useColorMode(): 'dark' | 'light' {
  const read = (): 'dark' | 'light' =>
    typeof document !== 'undefined' && document.documentElement.getAttribute('data-theme') === 'light'
      ? 'light'
      : 'dark';
  const [mode, setMode] = useState<'dark' | 'light'>(read);
  useEffect(() => {
    if (typeof document === 'undefined') return undefined;
    const root = document.documentElement;
    const observer = new MutationObserver(() => setMode(read()));
    observer.observe(root, { attributes: true, attributeFilter: ['data-theme'] });
    setMode(read());
    return () => observer.disconnect();
  }, []);
  return mode;
}

export interface MapHealthSummary {
  tone: MapStatus;
  abnormalCompCount: number;
  abnormalLinkCount: number;
  primaryCompKey: string | null;
  primaryCompName: string | null;
  primaryLink: MapLink | null;
}

/** Summarizes overall topology health across both components and links so red/amber links never read as healthy. */
export function summarizeMapHealth(
  components: Pick<MapComponent, 'key' | 'name' | 'status'>[],
  links: MapLink[],
  coverage: { with_health: number; total: number },
): MapHealthSummary {
  const cmp = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);
  const abnormalComps = components
    .filter(c => c.status === 'bad' || c.status === 'warn')
    .sort((a, b) => STATUS_RANK[b.status] - STATUS_RANK[a.status] || cmp(a.name, b.name));
  const abnormalLinks = links
    .filter(l => l.status === 'bad' || l.status === 'warn')
    .sort((a, b) => STATUS_RANK[b.status] - STATUS_RANK[a.status] || cmp(a.from, b.from) || cmp(a.to, b.to));

  if (abnormalComps.length > 0 || abnormalLinks.length > 0) {
    const hasBad =
      abnormalComps.some(c => c.status === 'bad') ||
      abnormalLinks.some(l => l.status === 'bad');
    return {
      tone: hasBad ? 'bad' : 'warn',
      abnormalCompCount: abnormalComps.length,
      abnormalLinkCount: abnormalLinks.length,
      primaryCompKey: abnormalComps[0]?.key ?? null,
      primaryCompName: abnormalComps[0]?.name ?? null,
      primaryLink: abnormalLinks[0] ?? null,
    };
  }

  return {
    tone: coverage.with_health > 0 ? 'ok' : 'unknown',
    abnormalCompCount: 0,
    abnormalLinkCount: 0,
    primaryCompKey: null,
    primaryCompName: null,
    primaryLink: null,
  };
}

/**
 * Identifies public dependencies / hubs (§4.4): components with in-degree >= 4 and out-degree === 0
 * whose incoming edges collapse to a `◀ N` badge by default.
 */
export function detectHubs(components: Pick<MapComponent, 'key'>[], links: Pick<MapLink, 'from' | 'to'>[]): Set<string> {
  const inCount = new Map<string, number>();
  const outCount = new Map<string, number>();
  for (const link of links) {
    if (link.from === link.to) continue;
    outCount.set(link.from, (outCount.get(link.from) ?? 0) + 1);
    inCount.set(link.to, (inCount.get(link.to) ?? 0) + 1);
  }
  const hubs = new Set<string>();
  for (const comp of components) {
    if ((inCount.get(comp.key) ?? 0) >= 4 && (outCount.get(comp.key) ?? 0) === 0) {
      hubs.add(comp.key);
    }
  }
  return hubs;
}

/** Middleware-to-middleware internal links stay out of FlowView (§5.4). */
export function isMiddlewareInternalLink(
  link: Pick<MapLink, 'from' | 'to' | 'evidence'>,
  compByKey: Map<string, Pick<MapComponent, 'kind' | 'role' | 'tier'>>,
): boolean {
  if (link.evidence === 'manual') return false;
  const from = compByKey.get(link.from);
  const to = compByKey.get(link.to);
  if (!from || !to) return false;
  return (
    from.kind === 'middleware' &&
    to.kind === 'middleware' &&
    from.role !== 'gateway' &&
    from.tier !== 'access'
  );
}

/** Builds a rounded orthogonal (or cubic Bezier fallback) SVG path trimmed cleanly for the arrowhead, plus arrowhead path and midpoint. */
export function buildFlowEdgeGeometry(points: { x: number; y: number }[]): {
  line: string;
  arrow: string;
  mid: { x: number; y: number };
  /** Length of the straight run the midpoint sits on: how wide a label there may be before it covers a card. */
  midSpan: number;
} {
  if (points.length < 2) {
    const p = points[0] ?? { x: 0, y: 0 };
    return { line: '', arrow: '', mid: p, midSpan: 0 };
  }
  const deduped: { x: number; y: number }[] = [];
  for (const p of points) {
    const rounded = { x: round(p.x), y: round(p.y) };
    const prev = deduped[deduped.length - 1];
    if (!prev || Math.abs(prev.x - rounded.x) > 0.2 || Math.abs(prev.y - rounded.y) > 0.2) {
      deduped.push(rounded);
    }
  }
  const clean: { x: number; y: number }[] = [];
  for (const p of deduped) {
    while (clean.length >= 2) {
      const a = clean[clean.length - 2];
      const b = clean[clean.length - 1];
      const sameX = Math.abs(a.x - b.x) < 0.2 && Math.abs(b.x - p.x) < 0.2;
      const sameY = Math.abs(a.y - b.y) < 0.2 && Math.abs(b.y - p.y) < 0.2;
      if (sameX || sameY) clean.pop();
      else break;
    }
    clean.push(p);
  }
  if (clean.length < 2) {
    const p = clean[0] ?? points[0];
    return { line: '', arrow: '', mid: p, midSpan: 0 };
  }

  const end = clean[clean.length - 1];
  const before = clean[clean.length - 2];
  const dx = end.x - before.x;
  const dy = end.y - before.y;
  const len = Math.hypot(dx, dy);
  const dir = len > 0.5 ? { x: dx / len, y: dy / len } : { x: 1, y: 0 };
  const trimLen = Math.min(ARROW_LEN, Math.max(0, len - 0.5));
  const base = { x: round(end.x - dir.x * trimLen), y: round(end.y - dir.y * trimLen) };
  const arrowBase = { x: end.x - dir.x * ARROW_LEN, y: end.y - dir.y * ARROW_LEN };
  const side = { x: -dir.y * (ARROW_LEN / 2), y: dir.x * (ARROW_LEN / 2) };
  const arrow = `M${pt(end)}L${pt({ x: arrowBase.x + side.x, y: arrowBase.y + side.y })}L${pt({ x: arrowBase.x - side.x, y: arrowBase.y - side.y })}Z`;

  const trimmed = [...clean.slice(0, -1), base];
  let isOrthogonal = true;
  for (let i = 1; i < trimmed.length; i += 1) {
    const a = trimmed[i - 1];
    const b = trimmed[i];
    if (Math.abs(a.x - b.x) >= 0.5 && Math.abs(a.y - b.y) >= 0.5) {
      isOrthogonal = false;
      break;
    }
  }

  let line = `M${pt(trimmed[0])}`;
  if (isOrthogonal) {
    for (let i = 1; i < trimmed.length - 1; i += 1) {
      const p = trimmed[i - 1];
      const c = trimmed[i];
      const n = trimmed[i + 1];
      const len1 = Math.hypot(c.x - p.x, c.y - p.y);
      const len2 = Math.hypot(n.x - c.x, n.y - c.y);
      const r = Math.min(7, len1 / 2, len2 / 2);
      if (r < 0.5) {
        line += `L${pt(c)}`;
        continue;
      }
      const into = { x: Math.sign(c.x - p.x), y: Math.sign(c.y - p.y) };
      const out = { x: Math.sign(n.x - c.x), y: Math.sign(n.y - c.y) };
      line += `L${pt({ x: c.x - into.x * r, y: c.y - into.y * r })}Q${pt(c)} ${pt({ x: c.x + out.x * r, y: c.y + out.y * r })}`;
    }
    line += `L${pt(trimmed[trimmed.length - 1])}`;
  } else {
    for (let i = 1; i < trimmed.length; i += 1) {
      const a = trimmed[i - 1];
      const b = trimmed[i];
      if (Math.abs(a.y - b.y) < 0.5) {
        line += `L${pt(b)}`;
      } else {
        const midX = round((a.x + b.x) / 2);
        line += `C${midX},${round(a.y)} ${midX},${round(b.y)} ${pt(b)}`;
      }
    }
  }

  let bestMid = { x: round((trimmed[0].x + trimmed[1].x) / 2), y: round((trimmed[0].y + trimmed[1].y) / 2) };
  let bestHorizontalSpan = -1;
  let bestOverallSpan = -1;
  for (let i = 1; i < trimmed.length; i += 1) {
    const a = trimmed[i - 1];
    const b = trimmed[i];
    const span = Math.hypot(b.x - a.x, b.y - a.y);
    const segMid = { x: round((a.x + b.x) / 2), y: round((a.y + b.y) / 2) };
    if (Math.abs(a.y - b.y) < 0.5 && span > bestHorizontalSpan) {
      bestHorizontalSpan = span;
      bestMid = segMid;
    } else if (bestHorizontalSpan < 0 && span > bestOverallSpan) {
      bestOverallSpan = span;
      bestMid = segMid;
    }
  }
  return { line, arrow, mid: bestMid, midSpan: Math.max(bestHorizontalSpan, bestHorizontalSpan < 0 ? bestOverallSpan : 0) };
}
