import type { DiscoveryRun, PresenceState, Relation, TopoEdge } from './api';

export interface Placed {
  x: number;
  y: number;
}

/** A relation that carries traffic and is not passing any now: the moment traffic last passed is worth telling. */
const quietStates = new Set<PresenceState>(['disconnected', 'pending', 'dormant']);

/** When traffic last passed, for a relation gone quiet (disconnected, waiting, dormant); null for a live one or one that never carried any. */
export function quietTraffic(relation: { presence?: { state: PresenceState } | null; last_traffic_at?: string | null }): string | null {
  const state = relation.presence?.state;
  return state && quietStates.has(state) && relation.last_traffic_at ? relation.last_traffic_at : null;
}

/**
 * How much of a drawn line a person added: `only` when every relation it stands for is hand-made
 * (drawn dash-dotted, with no traffic dots), `mixed` when one is and a source also saw it (pinned,
 * drawn as seen), '' when none is.
 */
export function manualLook(edges: (Pick<TopoEdge, 'manual' | 'sources'> | undefined)[]): 'only' | 'mixed' | '' {
  const known = edges.filter((edge): edge is Pick<TopoEdge, 'manual' | 'sources'> => edge !== undefined);
  if (!known.some(edge => edge.manual)) return '';
  const seen = known.some(edge => (edge.sources ?? []).some(source => source.source !== 'manual') || !edge.manual);
  return seen ? 'mixed' : 'only';
}

/** The relations a person can add, the commonest first; the server takes these (discover.Relations). */
export const manualRelations: Relation[] = ['depends_on', 'calls', 'talks_to', 'connects', 'runs_on', 'belongs_to', 'monitors'];

/** A scope is overdue once its last finished run is older than this many rounds. */
const overdueRounds = 1.5;

/** Whether a scope has missed a round: finished last longer ago than 1.5 intervals. One still running, or never finished, is not. */
export function runOverdue(run: Pick<DiscoveryRun, 'finished_at'>, intervalSeconds: number, now: string): boolean {
  if (!run.finished_at || !(intervalSeconds > 0)) return false;
  const age = Date.parse(now) - Date.parse(run.finished_at);
  return Number.isFinite(age) && age > overdueRounds * intervalSeconds * 1000;
}

/** The point at `ratio` (0..1, default 0.5) along a route through `points`. */
export function routePointAt(points: Placed[], ratio = 0.5): Placed | undefined {
  if (points.length === 0) return undefined;
  const lengths = points.slice(1).map((point, index) => Math.hypot(point.x - points[index].x, point.y - points[index].y));
  const total = lengths.reduce((sum, length) => sum + length, 0);
  if (total === 0) return points[points.length - 1];
  let rest = total * Math.min(0.85, Math.max(0.15, ratio));
  for (let index = 0; index < lengths.length; index += 1) {
    if (rest <= lengths[index] && lengths[index] > 0) {
      const a = points[index];
      const b = points[index + 1];
      const share = rest / lengths[index];
      return { x: Math.round(a.x + (b.x - a.x) * share), y: Math.round(a.y + (b.y - a.y) * share) };
    }
    rest -= lengths[index];
  }
  return points[points.length - 1];
}

/** The point halfway along a route through `points` (a route's curves bend through their segments' midpoints, so this sits on the line). */
export function routeMid(points: Placed[]): Placed | undefined {
  return routePointAt(points, 0.5);
}
