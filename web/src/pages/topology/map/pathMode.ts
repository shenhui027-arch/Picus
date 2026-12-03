import type { MapComponent, MapLink, MapStatus } from './api';

/** Path mode (§5.4): everything upstream of a component up to the entries, and everything downstream to the leaves. */
export interface PathSelection {
  focus: string;
  upstream: Set<string>; // component keys, focus excluded
  downstream: Set<string>;
  links: Set<string>; // `${from}>${to}` on the selection
}

/** The first of the graph's ordered incident matches that lands on a component of the flow, with that component. */
export function pickIncidentHit(components: readonly MapComponent[], matched: readonly number[]): { node: number; key: string } | null {
  for (const id of matched) {
    const component = components.find(item => item.node_ids.includes(id));
    if (component) return { node: id, key: component.key };
  }
  return null;
}

/** Maps the graph's ordered incident matches to the components displayed in the flow. */
export const pickIncidentFocus = (components: readonly MapComponent[], matched: readonly number[]): string | null =>
  pickIncidentHit(components, matched)?.key ?? null;

const linkKey = (from: string, to: string) => `${from}>${to}`;
const compare = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);

const evidenceRank: Record<MapLink['evidence'], number> = {
  manual: 4,
  trace: 3,
  declared: 2,
  tcp: 1,
};

function sortByTraffic(links: MapLink[]): MapLink[] {
  return [...links].sort((a, b) => {
    const rpsA = a.rps ?? -1;
    const rpsB = b.rps ?? -1;
    if (rpsA !== rpsB) return rpsB - rpsA;
    const evDiff = evidenceRank[b.evidence] - evidenceRank[a.evidence];
    if (evDiff !== 0) return evDiff;
    return compare(a.to, b.to);
  });
}

/** Computes the selection over the map's links; cycles are walked once. Pure. */
export function selectPath(links: MapLink[], focus: string): PathSelection {
  const incoming = new Map<string, MapLink[]>();
  const outgoing = new Map<string, MapLink[]>();

  for (const link of links) {
    if (link.from === link.to) continue;
    const outList = outgoing.get(link.from);
    if (outList) outList.push(link);
    else outgoing.set(link.from, [link]);

    const inList = incoming.get(link.to);
    if (inList) inList.push(link);
    else incoming.set(link.to, [link]);
  }

  const upstream = new Set<string>();
  const downstream = new Set<string>();
  const selectedLinks = new Set<string>();

  const visitedUp = new Set<string>([focus]);
  const upQueue = [focus];
  for (let i = 0; i < upQueue.length; i += 1) {
    const cur = upQueue[i];
    for (const link of incoming.get(cur) ?? []) {
      selectedLinks.add(linkKey(link.from, link.to));
      if (!visitedUp.has(link.from)) {
        visitedUp.add(link.from);
        upstream.add(link.from);
        upQueue.push(link.from);
      }
    }
  }

  const visitedDown = new Set<string>([focus]);
  const downQueue = [focus];
  for (let i = 0; i < downQueue.length; i += 1) {
    const cur = downQueue[i];
    for (const link of outgoing.get(cur) ?? []) {
      selectedLinks.add(linkKey(link.from, link.to));
      if (!visitedDown.has(link.to)) {
        visitedDown.add(link.to);
        downstream.add(link.to);
        downQueue.push(link.to);
      }
    }
  }

  return { focus, upstream, downstream, links: selectedLinks };
}

/** One crumb of the path bar: a step and, where the path forks, the alternatives ordered by traffic. */
export interface PathCrumb {
  key: string;
  rps?: number;
  p95Ms?: number;
  forks: string[];
}

/** The path bar from an entry through focus to one leaf, choosing the busiest branch at each fork unless chosen. */
export function pathCrumbs(links: MapLink[], entry: string, focus: string, chosen?: Map<string, string>): PathCrumb[] {
  const outgoing = new Map<string, MapLink[]>();
  for (const link of links) {
    if (link.from === link.to) continue;
    const outList = outgoing.get(link.from);
    if (outList) outList.push(link);
    else outgoing.set(link.from, [link]);
  }

  const sortedOutgoing = new Map<string, MapLink[]>();
  for (const [key, list] of outgoing) {
    sortedOutgoing.set(key, sortByTraffic(list));
  }

  function* branchesFrom(key: string) {
    const links = sortedOutgoing.get(key) ?? [];
    const pickedTarget = chosen?.get(key);
    const picked = links.find(link => link.to === pickedTarget);
    if (picked) yield picked;
    for (const link of links) {
      if (link !== picked) yield link;
    }
  }

  const steps: { key: string; via?: MapLink }[] = [];
  if (entry && entry !== focus) {
    // Try branches in priority order, backtracking from dead ends and cycles.
    const tried = new Set([entry]);
    const pending = [branchesFrom(entry)];
    steps.push({ key: entry });
    while (pending.length > 0 && steps[steps.length - 1].key !== focus) {
      const { value: next, done } = pending[pending.length - 1].next();
      if (done) {
        pending.pop();
        steps.pop();
        continue;
      }
      if (tried.has(next.to)) continue;
      tried.add(next.to);
      steps.push({ key: next.to, via: next });
      pending.push(branchesFrom(next.to));
    }
  }
  if (steps.length === 0) steps.push({ key: focus });
  const visited = new Set(steps.map(step => step.key));

  // Walk downstream from focus to a leaf along the chosen or busiest branch.
  let cur = focus;
  while (true) {
    const candidates = (sortedOutgoing.get(cur) ?? []).filter(l => !visited.has(l.to));
    if (candidates.length === 0) break;
    const pickedTarget = chosen?.get(cur);
    const next = (pickedTarget && candidates.find(l => l.to === pickedTarget)) || candidates[0];
    steps.push({ key: next.to, via: next });
    visited.add(next.to);
    cur = next.to;
  }

  // Build crumbs, attaching traffic-ordered fork targets at each step that branches.
  const ancestors = new Set<string>();
  return steps.map((step, index) => {
    const nextKey = steps[index + 1]?.key;
    const allOut = sortedOutgoing.get(step.key) ?? [];
    const branchTargets: string[] = [];
    const seenTarget = new Set<string>();
    for (const link of allOut) {
      if (seenTarget.has(link.to)) continue;
      if (ancestors.has(link.to) && link.to !== nextKey) continue;
      seenTarget.add(link.to);
      branchTargets.push(link.to);
    }
    ancestors.add(step.key);
    return {
      key: step.key,
      rps: step.via?.rps,
      p95Ms: step.via?.p95_ms,
      forks: branchTargets.length >= 2 ? branchTargets : [],
    };
  });
}

const statusSeverity: Record<MapStatus, number> = {
  unknown: 0,
  ok: 1,
  warn: 2,
  bad: 3,
};

/**
 * Picks the primary entry component among candidates by highest outgoing RPS within `reachableScope`,
 * then widest downstream reach, then non-TCP outgoing evidence, then preferred keys, then key order.
 */
export function pickPrimaryEntry(
  links: MapLink[],
  candidates: string[],
  reachableScope: ReadonlySet<string>,
  preferredKeys?: ReadonlySet<string>,
): string | null {
  const unique = [...new Set(candidates)].filter(Boolean);
  if (unique.length === 0) return null;
  if (unique.length === 1) return unique[0];

  const outgoing = new Map<string, MapLink[]>();
  for (const link of links) {
    if (link.from === link.to) continue;
    const list = outgoing.get(link.from);
    if (list) list.push(link);
    else outgoing.set(link.from, [link]);
  }

  const scored = unique.map(key => {
    const out = outgoing.get(key) ?? [];
    let scopedRps = 0;
    let totalRps = 0;
    let traceOut = 0;
    for (const l of out) {
      const r = l.rps ?? 0;
      totalRps += r;
      if (reachableScope.has(l.to)) scopedRps += r;
      if (l.evidence !== 'tcp') traceOut += 1;
    }
    const outRps = scopedRps > 0 ? scopedRps : totalRps;

    const visited = new Set<string>([key]);
    const queue = [key];
    for (let i = 0; i < queue.length; i += 1) {
      for (const l of outgoing.get(queue[i]) ?? []) {
        if (reachableScope.has(l.to) && !visited.has(l.to)) {
          visited.add(l.to);
          queue.push(l.to);
        }
      }
    }

    return {
      key,
      outRps,
      reachCount: visited.size,
      traceOut,
      preferred: preferredKeys?.has(key) ? 1 : 0,
    };
  });

  scored.sort(
    (a, b) =>
      b.outRps - a.outRps ||
      b.reachCount - a.reachCount ||
      b.traceOut - a.traceOut ||
      b.preferred - a.preferred ||
      compare(a.key, b.key),
  );
  return scored[0].key;
}

/**
 * Picks the default Path Mode focus component when active incidents exist:
 * prioritizes abnormal (`bad` / `warn`) components matching alert labels, then highest-severity
 * abnormal component, then alert-matched component. Never falls back to an unrelated healthy entry.
 */
export function pickDefaultIncidentFocus(
  components: Pick<MapComponent, 'key' | 'name' | 'status'>[],
  firingAlerts: ReadonlyArray<{
    service?: string;
    object?: string;
    labels?: Record<string, string> | null;
  }>,
  hasActiveIncident?: boolean,
): string | null {
  const active = hasActiveIncident ?? firingAlerts.length > 0;
  if (!active || components.length === 0) return null;

  const tokens = new Set<string>();
  for (const alert of firingAlerts) {
    const candidates = [
      alert.service,
      alert.object,
      alert.labels?.service,
      alert.labels?.service_name,
      alert.labels?.component,
      alert.labels?.app,
    ];
    for (const raw of candidates) {
      if (raw && raw.trim()) tokens.add(raw.trim().toLowerCase());
    }
  }

  const abnormal = components
    .filter(c => c.status === 'bad' || c.status === 'warn')
    .sort(
      (a, b) =>
        statusSeverity[b.status] - statusSeverity[a.status] ||
        compare(a.name, b.name) ||
        compare(a.key, b.key),
    );

  const matchedAbnormal = abnormal.find(
    c => tokens.has(c.name.toLowerCase()) || tokens.has(c.key.toLowerCase()),
  );
  if (matchedAbnormal) return matchedAbnormal.key;
  if (abnormal.length > 0) return abnormal[0].key;

  const matchedAny = [...components]
    .sort((a, b) => compare(a.name, b.name) || compare(a.key, b.key))
    .find(c => tokens.has(c.name.toLowerCase()) || tokens.has(c.key.toLowerCase()));
  return matchedAny?.key ?? null;
}
