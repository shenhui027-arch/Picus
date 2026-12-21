import type { MapComponent, MapLink, MapStatus, MapTier, MapView } from './api';
import { formatArchProtocol } from './archTheme';
import { componentAbbr, STATUS_RANK } from './visual';

/**
 * The architecture view model (docs/设计/拓扑三视图重设计.md §5.5): a static, exportable picture of
 * what a system is made of. Application components fold into one box per system (member chips,
 * no internal calls); links leave the box border and are aggregated by target. Middleware and data
 * are logical units (the map's components). Observability and infrastructure are bottom bands
 * without links. Pure: the same map and options give the same model.
 */

/** Tier rows, top to bottom. 'users' holds the synthetic start; the last two are bands without links. */
export type ArchRow = 'users' | 'access' | 'app' | 'middleware' | 'data' | 'observability' | 'infra';

export interface ArchOptions {
  /** One system only (its id), or 'all'. */
  system: string | 'all';
  /** Systems whose members are drawn as cards instead of chips; default: systems with ≤ 8 members. */
  expanded?: Set<string>;
  showStatus: boolean;
  showProtocols: boolean;
}

/** One member chip inside a folded system box or overflow summary. */
export interface ArchChipItem {
  key: string;
  label: string;
  status: MapStatus;
}

/** One block on the canvas: a unit card, a folded system box, or the users start. */
export interface ArchBlock {
  key: string; // component key, `system:${id}`, or `users:${systemId}`
  row: ArchRow;
  kind: 'unit' | 'system' | 'users';
  label: string;
  abbr?: string; // two-letter badge for units
  instances?: number;
  topology?: string; // single / primary_replica / cluster / split
  status: MapStatus;
  /** Folded system: member chips in display order (entries and abnormal first), and the overflow count. */
  chips?: ArchChipItem[];
  /** Folded system or overflow block: hidden members omitted from visible chips/cards, in priority order. */
  hiddenChips?: ArchChipItem[];
  more?: number;
  /** Expanded system: member keys drawn as their own unit cards inside the box. */
  members?: string[];
  hostIds: number[];
}

/** One drawn line: aggregated from component links whose ends fold into these blocks. */
export interface ArchLink {
  from: string; // block key
  to: string;
  mode: 'sync' | 'async';
  evidence: 'manual' | 'trace' | 'declared' | 'tcp';
  protocol: string;
  status: MapStatus;
  /** Component-level links behind this line, for the hover list (`checkout → Kafka`). */
  via: { from: string; to: string }[];
}

export interface ArchModel {
  blocks: ArchBlock[];
  links: ArchLink[];
  /** Original component names for tooltips, keyed by stable component identity. */
  fullNames?: ReadonlyMap<string, string>;
  hosts?: MapView['hosts'];
  orphanCount: number;
  /** Bottom bands: observability units and hosts (with how many components each carries). */
  bands: { row: 'observability' | 'infra'; items: ArchBandItem[] }[];
}

export interface ArchBandItem {
  key: string;
  label: string;
  count?: number;
  hostIds?: number[];
  summary?: 'units' | 'orphans';
}

export const LINKED_ROWS: readonly ArchRow[] = ['users', 'access', 'app', 'middleware', 'data'];
export const EVIDENCE_RANK: Record<ArchLink['evidence'], number> = { tcp: 1, declared: 2, trace: 3, manual: 4 };

export const compare = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);

export function worstStatus(statuses: Iterable<MapStatus>): MapStatus {
  let best: MapStatus = 'unknown';
  for (const s of statuses) {
    if (STATUS_RANK[s] > STATUS_RANK[best]) best = s;
  }
  return best;
}

/** Maps a component tier to its row. */
export function rowOf(tier: MapTier, kind: MapComponent['kind']): ArchRow {
  if (tier === 'observability') return 'observability';
  if (kind === 'external') return tier === 'data' ? 'data' : 'users';
  if (tier === 'access' || tier === 'app' || tier === 'middleware' || tier === 'data') {
    return tier;
  }
  return 'middleware';
}

/** Builds the model: fold, aggregate, order chips; scale rules of §5.5 (50 / 200 / 500 components). */
export function buildArchModel(map: MapView, options: ArchOptions): ArchModel {
  const orphanKeys = new Set(map.orphans.map(o => o.key));
  const compByKey = new Map(map.components.map(c => [c.key, c]));
  const systemById = new Map(map.systems.map(s => [s.id, s]));

  // Scope components and systems when filtered to a single system.
  let scopedComps: MapComponent[];
  let scopedSystems = [...map.systems];

  if (options.system === 'all') {
    scopedComps = [...map.components];
  } else {
    const targetSys = systemById.get(options.system);
    scopedSystems = targetSys ? [targetSys] : [];
    const inScope = new Set<string>();
    for (const c of map.components) {
      if (c.system_ids.includes(options.system)) inScope.add(c.key);
    }
    // Expand downstream into non-app components (gateways/middleware/data/external) transitively.
    const queue = [...inScope];
    for (let i = 0; i < queue.length; i += 1) {
      const cur = queue[i];
      if (orphanKeys.has(cur)) continue;
      for (const l of map.links) {
        if (l.from !== cur) continue;
        const target = compByKey.get(l.to);
        if (!target || orphanKeys.has(target.key) || inScope.has(target.key)) continue;
        if (rowOf(target.tier, target.kind) !== 'app') {
          inScope.add(target.key);
          queue.push(target.key);
        }
      }
    }
    // Include upstream access/external entry components that call into the scoped system.
    for (const l of map.links) {
      if (!inScope.has(l.to)) continue;
      const src = compByKey.get(l.from);
      if (!src) continue;
      const r = rowOf(src.tier, src.kind);
      if (r === 'access' || r === 'users') {
        inScope.add(src.key);
      }
    }
    const scopedHosts = new Set<number>();
    for (const k of inScope) {
      if (!orphanKeys.has(k)) {
        for (const hid of compByKey.get(k)?.host_ids ?? []) scopedHosts.add(hid);
      }
    }
    for (const c of map.components) {
      if (c.tier === 'observability') {
        if (c.system_ids.includes(options.system) || c.host_ids.some(h => scopedHosts.has(h))) {
          inScope.add(c.key);
        }
      }
    }
    scopedComps = map.components.filter(c => inScope.has(c.key));
  }

  const scopedOrphans = scopedComps.filter(c => orphanKeys.has(c.key));
  scopedComps = scopedComps.filter(c => !orphanKeys.has(c.key));

  // Compute component degrees over scoped links.
  const scopedKeySet = new Set(scopedComps.map(c => c.key));
  const scopedLinks = map.links.filter(l => l.from !== l.to && scopedKeySet.has(l.from) && scopedKeySet.has(l.to));
  const inDegree = new Map<string, number>();
  const outDegree = new Map<string, number>();
  const incomingLinks = new Map<string, MapLink[]>();
  const outgoingLinks = new Map<string, MapLink[]>();

  for (const l of scopedLinks) {
    outDegree.set(l.from, (outDegree.get(l.from) ?? 0) + 1);
    inDegree.set(l.to, (inDegree.get(l.to) ?? 0) + 1);
    const inList = incomingLinks.get(l.to);
    if (inList) inList.push(l);
    else incomingLinks.set(l.to, [l]);
    const outList = outgoingLinks.get(l.from);
    if (outList) outList.push(l);
    else outgoingLinks.set(l.from, [l]);
  }

  // Resolve effective row: internal access-tier proxies sitting downstream of app components belong in middleware.
  const effectiveRow = new Map<string, ArchRow>();
  for (const c of scopedComps) {
    effectiveRow.set(c.key, rowOf(c.tier, c.kind));
  }
  for (const c of scopedComps) {
    if (effectiveRow.get(c.key) !== 'access') continue;
    const fromApp = (incomingLinks.get(c.key) ?? []).some(l => effectiveRow.get(l.from) === 'app');
    const toApp = (outgoingLinks.get(c.key) ?? []).some(l => effectiveRow.get(l.to) === 'app');
    if (fromApp && !toApp) {
      effectiveRow.set(c.key, 'middleware');
    }
  }

  // Partition linked components vs observability band.
  const obsComps = scopedComps
    .filter(c => effectiveRow.get(c.key) === 'observability')
    .sort((a, b) => compare(a.name, b.name) || compare(a.key, b.key));
  const linkedComps = scopedComps.filter(c => effectiveRow.get(c.key) !== 'observability');

  // Scale mode (§5.5 规模化): 50 (normal), 200 (medium > 100), 500 (large > 350).
  const activeCount = linkedComps.length;
  const scaleTier: 'normal' | 'medium' | 'large' =
    options.system === 'all' && activeCount > 350
      ? 'large'
      : options.system === 'all' && activeCount > 100
        ? 'medium'
        : 'normal';

  const scopedSysMap = new Map(scopedSystems.map(s => [s.id, s]));
  const appMembersBySys = new Map<string, MapComponent[]>();
  for (const sys of scopedSystems) appMembersBySys.set(sys.id, []);
  const standaloneAppComps: MapComponent[] = [];
  const otherRowComps: MapComponent[] = [];

  for (const c of linkedComps) {
    const row = effectiveRow.get(c.key)!;
    if (row === 'app') {
      const ownerId = c.system_ids.find(sid => scopedSysMap.has(sid));
      if (ownerId) appMembersBySys.get(ownerId)!.push(c);
      else standaloneAppComps.push(c);
    } else {
      otherRowComps.push(c);
    }
  }

  const blocks: ArchBlock[] = [];
  const compToBlock = new Map<string, string>();
  const memberToExpandedSys = new Map<string, string>();

  // Build app system boxes (folded or expanded) and member units.
  const orderedSystems = [...scopedSystems].sort((a, b) => {
    const ca = appMembersBySys.get(a.id)?.length ?? 0;
    const cb = appMembersBySys.get(b.id)?.length ?? 0;
    return cb - ca || compare(a.name, b.name) || compare(a.id, b.id);
  });

  const entryKeySetsBySys = new Map<string, Set<string>>();
  for (const sys of orderedSystems) {
    entryKeySetsBySys.set(sys.id, new Set(sys.entry_ids));
  }

  for (const sys of orderedSystems) {
    const members = appMembersBySys.get(sys.id) ?? [];
    if (members.length === 0) continue;

    const entrySet = entryKeySetsBySys.get(sys.id)!;
    const orderedMembers = [...members].sort((a, b) => {
      const ea = a.role === 'entry' || entrySet.has(a.key) ? 1 : 0;
      const eb = b.role === 'entry' || entrySet.has(b.key) ? 1 : 0;
      if (ea !== eb) return eb - ea;
      const sa = a.status === 'bad' || a.status === 'warn' ? STATUS_RANK[a.status] : 0;
      const sb = b.status === 'bad' || b.status === 'warn' ? STATUS_RANK[b.status] : 0;
      if (sa !== sb) return sb - sa;
      const da = (inDegree.get(a.key) ?? 0) + (outDegree.get(a.key) ?? 0);
      const db = (inDegree.get(b.key) ?? 0) + (outDegree.get(b.key) ?? 0);
      if (da !== db) return db - da;
      return compare(a.name, b.name) || compare(a.key, b.key);
    });

    const isExpanded = options.expanded
      ? options.expanded.has(sys.id)
      : scaleTier === 'normal' && orderedMembers.length <= 8;

    const sysHostIds = [...new Set(orderedMembers.flatMap(m => m.host_ids))].sort((a, b) => a - b);
    const sysStatus = worstStatus(orderedMembers.map(m => m.status));
    const sysBlockKey = `system:${sys.id}`;

    if (isExpanded) {
      const visibleMembers = orderedMembers.length > 8 ? orderedMembers.slice(0, 7) : orderedMembers;
      const memberKeys = visibleMembers.map(m => m.key);
      blocks.push({
        key: sysBlockKey,
        row: 'app',
        kind: 'system',
        label: sys.name,
        instances: orderedMembers.length,
        status: sysStatus,
        members: memberKeys,
        hostIds: sysHostIds,
      });
      for (const m of visibleMembers) {
        compToBlock.set(m.key, m.key);
        memberToExpandedSys.set(m.key, sysBlockKey);
        blocks.push({
          key: m.key,
          row: 'app',
          kind: 'unit',
          label: m.name,
          abbr: m.abbr ? m.abbr.slice(0, 2) : undefined,
          instances: m.instances,
          topology: m.topology,
          status: m.status,
          hostIds: [...m.host_ids].sort((a, b) => a - b),
        });
      }
      const hiddenMembers = orderedMembers.slice(visibleMembers.length);
      if (hiddenMembers.length) {
        const key = `overflow:${sysBlockKey}`;
        memberKeys.push(key);
        for (const m of hiddenMembers) compToBlock.set(m.key, key);
        memberToExpandedSys.set(key, sysBlockKey);
        blocks.push({
          key,
          row: 'app',
          kind: 'unit',
          label: `+${hiddenMembers.length}`,
          status: worstStatus(hiddenMembers.map(m => m.status)),
          hiddenChips: hiddenMembers.map(m => ({ key: m.key, label: m.name, status: m.status })),
          more: hiddenMembers.length,
          hostIds: [...new Set(hiddenMembers.flatMap(m => m.host_ids))],
        });
      }
    } else {
      let chipsSource: MapComponent[];
      if (scaleTier === 'large') {
        chipsSource = [];
      } else if (scaleTier === 'medium') {
        const important = orderedMembers.filter(
          m => m.role === 'entry' || entrySet.has(m.key) || m.status === 'bad' || m.status === 'warn',
        );
        const cap = 6;
        const base = important.length > 0 ? important.slice(0, cap) : orderedMembers.slice(0, 1);
        chipsSource = orderedMembers.length - base.length === 1 ? orderedMembers : base;
      } else {
        const cap = 12;
        chipsSource = orderedMembers.length <= cap + 1 ? orderedMembers : orderedMembers.slice(0, cap);
      }

      const hiddenSource = orderedMembers.slice(chipsSource.length);
      const moreCount = hiddenSource.length;
      blocks.push({
        key: sysBlockKey,
        row: 'app',
        kind: 'system',
        label: sys.name,
        instances: orderedMembers.length,
        status: sysStatus,
        chips: chipsSource.map(m => ({ key: m.key, label: m.name, status: m.status })),
        hiddenChips: hiddenSource.length > 0 ? hiddenSource.map(m => ({ key: m.key, label: m.name, status: m.status })) : undefined,
        more: moreCount > 0 ? moreCount : undefined,
        hostIds: sysHostIds,
      });
      for (const m of orderedMembers) {
        compToBlock.set(m.key, sysBlockKey);
      }
    }
  }

  for (const c of standaloneAppComps) {
    compToBlock.set(c.key, c.key);
    blocks.push({
      key: c.key,
      row: 'app',
      kind: 'unit',
      label: c.name,
      abbr: c.abbr ? c.abbr.slice(0, 2) : undefined,
      instances: c.instances,
      topology: c.topology,
      status: c.status,
      hostIds: [...c.host_ids].sort((a, b) => a - b),
    });
  }

  // Non-app rows: apply 200/500 unit cap on middleware/data if needed.
  const byOtherRow = new Map<ArchRow, MapComponent[]>();
  for (const c of otherRowComps) {
    const r = effectiveRow.get(c.key)!;
    const list = byOtherRow.get(r);
    if (list) list.push(c);
    else byOtherRow.set(r, [c]);
  }

  const unitCap = scaleTier === 'normal' ? Infinity : 10;
  for (const [row, list] of byOtherRow) {
    const sorted = [...list].sort((a, b) => {
      const da = (inDegree.get(a.key) ?? 0) + (outDegree.get(a.key) ?? 0);
      const db = (inDegree.get(b.key) ?? 0) + (outDegree.get(b.key) ?? 0);
      if (db !== da) return db - da;
      const sd = STATUS_RANK[b.status] - STATUS_RANK[a.status];
      if (sd !== 0) return sd;
      return compare(a.name, b.name) || compare(a.key, b.key);
    });

    const keepCount = sorted.length <= unitCap + 1 ? sorted.length : unitCap;
    const kept = sorted.slice(0, keepCount);
    const overflow = sorted.slice(keepCount);

    for (const c of kept) {
      compToBlock.set(c.key, c.key);
      blocks.push({
        key: c.key,
        row,
        kind: 'unit',
        label: c.name,
        abbr: componentAbbr(c),
        instances: c.instances,
        topology: c.topology,
        status: c.status,
        hostIds: [...c.host_ids].sort((a, b) => a - b),
      });
    }

    if (overflow.length > 0) {
      const ovKey = `overflow:${row}`;
      for (const c of overflow) compToBlock.set(c.key, ovKey);
      blocks.push({
        key: ovKey,
        row,
        kind: 'unit',
        label: `+${overflow.length}`,
        instances: overflow.reduce((s, c) => s + c.instances, 0),
        hiddenChips: overflow.map(c => ({ key: c.key, label: c.name, status: c.status })),
        more: overflow.length,
        status: worstStatus(overflow.map(c => c.status)),
        hostIds: [...new Set(overflow.flatMap(c => c.host_ids))].sort((a, b) => a - b),
      });
    }
  }

  // Aggregate links from component-level links.
  interface LinkAccum {
    from: string;
    to: string;
    mode: 'sync' | 'async';
    evidence: ArchLink['evidence'];
    bestProtoRank: number;
    protocol: string;
    status: MapStatus;
    viaMap: Map<string, { from: string; to: string }>;
  }
  const linkAccum = new Map<string, LinkAccum>();

  for (const l of scopedLinks) {
    const fromBlock = compToBlock.get(l.from);
    const toBlock = compToBlock.get(l.to);
    if (!fromBlock || !toBlock || fromBlock === toBlock) continue;

    // Suppress internal app-to-app links within the same system even when expanded.
    const fromSys = memberToExpandedSys.get(fromBlock);
    const toSys = memberToExpandedSys.get(toBlock);
    if (fromSys && toSys && fromSys === toSys) continue;

    const id = `${fromBlock}>${toBlock}`;
    const proto = formatArchProtocol(l.protocol, l.port);
    const evRank = EVIDENCE_RANK[l.evidence];
    const existing = linkAccum.get(id);
    if (!existing) {
      linkAccum.set(id, {
        from: fromBlock,
        to: toBlock,
        mode: l.mode,
        evidence: l.evidence,
        bestProtoRank: proto ? evRank : 0,
        protocol: proto,
        status: l.status,
        viaMap: new Map([[`${l.from}>${l.to}`, { from: l.from, to: l.to }]]),
      });
    } else {
      if (l.mode === 'async') existing.mode = 'async';
      if (evRank > EVIDENCE_RANK[existing.evidence]) existing.evidence = l.evidence;
      if (proto && evRank >= existing.bestProtoRank) {
        existing.bestProtoRank = evRank;
        existing.protocol = proto;
      }
      if (STATUS_RANK[l.status] > STATUS_RANK[existing.status]) existing.status = l.status;
      existing.viaMap.set(`${l.from}>${l.to}`, { from: l.from, to: l.to });
    }
  }

  // Add synthetic users start block(s) for each system.
  const blockByKey = new Map(blocks.map(b => [b.key, b]));
  for (const sys of orderedSystems) {
    const members = appMembersBySys.get(sys.id) ?? [];
    if (members.length === 0) continue;

    const memberSet = new Set(members.map(m => m.key));
    const targetBlocks = new Set<string>();

    // Prefer access-row blocks (e.g. ingress/reverse proxy) feeding into this system.
    for (const l of scopedLinks) {
      if (!memberSet.has(l.to)) continue;
      if (effectiveRow.get(l.from) === 'access') {
        const accessBlock = compToBlock.get(l.from);
        if (accessBlock && blockByKey.has(accessBlock)) targetBlocks.add(accessBlock);
      }
    }
    for (const eid of sys.entry_ids) {
      if (effectiveRow.get(eid) === 'access') {
        const accessBlock = compToBlock.get(eid);
        if (accessBlock && blockByKey.has(accessBlock)) targetBlocks.add(accessBlock);
      }
    }
    // Otherwise point directly to the entry app block(s).
    if (targetBlocks.size === 0) {
      for (const eid of sys.entry_ids) {
        const bKey = compToBlock.get(eid);
        if (bKey && blockByKey.has(bKey)) targetBlocks.add(bKey);
      }
    }
    if (targetBlocks.size === 0) {
      const fallbackKey = compToBlock.get(members[0].key);
      if (fallbackKey && blockByKey.has(fallbackKey)) targetBlocks.add(fallbackKey);
    }
    if (targetBlocks.size === 0) continue;

    const userKey = `users:${sys.id}`;
    const userBlock: ArchBlock = {
      key: userKey,
      row: 'users',
      kind: 'users',
      label: '',
      status: 'ok',
      hostIds: [],
    };
    blocks.push(userBlock);
    blockByKey.set(userKey, userBlock);

    for (const target of [...targetBlocks].sort(compare)) {
      const id = `${userKey}>${target}`;
      if (!linkAccum.has(id)) {
        linkAccum.set(id, {
          from: userKey,
          to: target,
          mode: 'sync',
          evidence: 'trace',
          bestProtoRank: EVIDENCE_RANK.trace,
          protocol: 'HTTP',
          status: 'ok',
          viaMap: new Map([[`${userKey}>${target}`, { from: userKey, to: target }]]),
        });
      }
    }
  }

  const links: ArchLink[] = [...linkAccum.values()]
    .map(acc => ({
      from: acc.from,
      to: acc.to,
      mode: acc.mode,
      evidence: acc.evidence,
      protocol: acc.protocol,
      status: acc.status,
      via: [...acc.viaMap.values()].sort((a, b) => compare(a.from, b.from) || compare(a.to, b.to)),
    }))
    .sort((a, b) => compare(a.from, b.from) || compare(a.to, b.to));

  blocks.sort((a, b) => {
    const ra = LINKED_ROWS.indexOf(a.row);
    const rb = LINKED_ROWS.indexOf(b.row);
    if (ra !== rb) return ra - rb;
    return compare(a.key, b.key);
  });

  // Bottom bands: observability and infrastructure.
  const bands: ArchModel['bands'] = [];
  if (obsComps.length > 0) {
    bands.push({
      row: 'observability',
      items: obsComps.map(c => ({
        key: c.key,
        label: c.name,
        count: c.instances > 1 ? c.instances : undefined,
        hostIds: c.host_ids,
      })),
    });
  } else {
    const count = scopedOrphans.filter(c => c.tier === 'observability').length;
    if (count > 0) {
      bands.push({
        row: 'observability',
        items: [{ key: 'observability:orphans', label: '', count, summary: 'orphans' }],
      });
    }
  }

  const hostNameById = new Map(map.hosts.map(h => [h.id, h.name]));
  const hostsByName = new Map<string, { ids: Set<number>; components: Set<string> }>();
  for (const c of scopedComps) {
    for (const id of c.host_ids) {
      const name = hostNameById.get(id);
      if (name === undefined) continue;
      let host = hostsByName.get(name);
      if (!host) {
        host = { ids: new Set(), components: new Set() };
        hostsByName.set(name, host);
      }
      host.ids.add(id);
      host.components.add(c.key);
    }
  }
  const hostItems = [...hostsByName].sort(([a], [b]) => compare(a, b)).map(([label, host]) => {
    const hostIds = [...host.ids].sort((a, b) => a - b);
    return { key: `host:${hostIds[0]}`, label, count: host.components.size, hostIds };
  });
  if (hostItems.length) bands.push({ row: 'infra', items: hostItems });

  const fullNames = new Map<string, string>();
  for (const c of scopedComps) if (c.fullName) fullNames.set(c.key, c.fullName);
  return { blocks, links, bands, fullNames, hosts: map.hosts, orphanCount: scopedOrphans.length };
}
