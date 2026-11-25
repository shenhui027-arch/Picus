import type { MapLink } from './api';

/** Path mode (§5.4): everything upstream of a component up to the entries, and everything downstream to the leaves. */
export interface PathSelection {
  focus: string;
  upstream: Set<string>; // component keys, focus excluded
  downstream: Set<string>;
  links: Set<string>; // `${from}>${to}` on the selection
}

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
  const incoming = new Map<string, MapLink[]>();
  for (const link of links) {
    if (link.from === link.to) continue;
    const outList = outgoing.get(link.from);
    if (outList) outList.push(link);
    else outgoing.set(link.from, [link]);

    const inList = incoming.get(link.to);
    if (inList) inList.push(link);
    else incoming.set(link.to, [link]);
  }

  const sortedOutgoing = new Map<string, MapLink[]>();
  for (const [key, list] of outgoing) {
    sortedOutgoing.set(key, sortByTraffic(list));
  }

  // Reverse reachability to `focus` so upstream walking from `entry` always reaches `focus`.
  const canReachFocus = new Set<string>([focus]);
  const revQueue = [focus];
  for (let i = 0; i < revQueue.length; i += 1) {
    const cur = revQueue[i];
    for (const link of incoming.get(cur) ?? []) {
      if (!canReachFocus.has(link.from)) {
        canReachFocus.add(link.from);
        revQueue.push(link.from);
      }
    }
  }

  const steps: { key: string; via?: MapLink }[] = [];
  const visited = new Set<string>();

  if (entry && entry !== focus && canReachFocus.has(entry)) {
    let cur = entry;
    steps.push({ key: cur });
    visited.add(cur);
    while (cur !== focus) {
      const candidates = (sortedOutgoing.get(cur) ?? []).filter(l => !visited.has(l.to) && canReachFocus.has(l.to));
      if (candidates.length === 0) break;
      const pickedTarget = chosen?.get(cur);
      const next = (pickedTarget && candidates.find(l => l.to === pickedTarget)) || candidates[0];
      steps.push({ key: next.to, via: next });
      visited.add(next.to);
      cur = next.to;
    }
    if (steps[steps.length - 1]?.key !== focus) {
      steps.push({ key: focus });
      visited.add(focus);
    }
  } else {
    steps.push({ key: focus });
    visited.add(focus);
  }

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
