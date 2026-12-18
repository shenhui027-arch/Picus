import type { MapComponent, MapLink, MapStatus, MapTier, MapView } from './api';
import {
  ARCH_BAND_ITEM_GAP,
  ARCH_BAND_PAD_X,
  ARCH_BAND_PAD_Y,
  ARCH_CHIP_GAP,
  ARCH_CHIP_H,
  ARCH_CORRIDOR_PAD,
  ARCH_LABEL_COL_W,
  ARCH_NODE_GAP,
  ARCH_OUTER_PAD,
  ARCH_RANK_GAP_MIN,
  ARCH_ROW_CONTENT_W,
  ARCH_SYS_HEAD_H,
  ARCH_SYS_PAD_BOTTOM,
  ARCH_SYS_PAD_X,
  ARCH_TRACK_STEP,
  formatArchProtocol,
  layoutBandItems,
  layoutFoldedChips,
  measureBandItemWidth,
} from './archTheme';
import { layoutLayered, type LayeredLink, type LayeredNode, type LayeredResult } from './layoutLayered';
import { CARD_HEIGHT, CARD_MAX_W, componentAbbr, estimateTextWidth, measureCardWidth, STATUS_RANK, USER_H, USER_W } from './visual';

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

const LINKED_ROWS: readonly ArchRow[] = ['users', 'access', 'app', 'middleware', 'data'];
const EVIDENCE_RANK: Record<ArchLink['evidence'], number> = { tcp: 1, declared: 2, trace: 3, manual: 4 };

const compare = (a: string, b: string) => (a < b ? -1 : a > b ? 1 : 0);
const round = (v: number) => Math.round(v * 10) / 10;
const pt = (p: Point) => `${round(p.x)},${round(p.y)}`;

function worstStatus(statuses: Iterable<MapStatus>): MapStatus {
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

/** The laid-out picture shared by the screen and every export (one geometry, §5.5 导出). */
export interface ArchLayout {
  model: ArchModel;
  sourceModel?: ArchModel; // preserves folded-away systems for per-system export
  layout: LayeredResult; // direction 'TB'; rank = row index; groups = system boxes and tier bands
  width: number;
  height: number;
}

interface Point {
  x: number;
  y: number;
}

function snap8(v: number): number {
  return Math.ceil(v / 8) * 8;
}

function unitBlockSize(block: ArchBlock): { w: number; h: number } {
  if (block.more && block.more > 0) {
    const w = snap8(Math.max(152, Math.min(200, estimateTextWidth(block.label, 13) + 72)));
    return { w, h: CARD_HEIGHT };
  }
  const baseW = measureCardWidth(block.label);
  const subParts: string[] = [];
  if (block.instances && block.instances > 1) subParts.push(`×${block.instances}`);
  if (block.topology && block.topology !== 'single') subParts.push(block.topology);
  const subW = subParts.length > 0 ? 64 + estimateTextWidth(subParts.join(' · '), 11) + 16 : 0;
  const w = snap8(Math.max(168, Math.min(CARD_MAX_W, Math.max(baseW, subW))));
  return { w, h: CARD_HEIGHT };
}

function foldedSystemSize(block: ArchBlock): { w: number; h: number } {
  const chips = block.chips ?? [];
  const items: { label: string; hasDot: boolean }[] = chips.map(c => ({
    label: c.label,
    hasDot: c.status === 'bad' || c.status === 'warn',
  }));
  if (block.more && block.more > 0) {
    items.push({ label: `+${block.more}`, hasDot: false });
  }
  const headerText = `${block.label} · ${block.instances ?? chips.length}`;
  const headerMinW = Math.min(564, estimateTextWidth(headerText, 12) + 44);

  if (items.length === 0) {
    return { w: snap8(Math.max(184, headerMinW)), h: 48 };
  }

  const chipWidths = items.map(it => Math.max(46, estimateTextWidth(it.label, 11) + 16 + (it.hasDot ? 10 : 0)));
  const maxChipW = Math.max(...chipWidths);
  const targetCols = items.length <= 4 ? items.length : items.length <= 10 ? Math.ceil(items.length / 2) : 5;
  let naturalInnerW = 0;
  for (let i = 0; i < Math.min(targetCols, chipWidths.length); i += 1) {
    naturalInnerW += chipWidths[i] + (i > 0 ? ARCH_CHIP_GAP : 0);
  }
  const innerW = Math.min(540, Math.max(maxChipW, naturalInnerW));
  const w = snap8(Math.max(184, headerMinW, innerW + ARCH_SYS_PAD_X * 2));
  const placed = layoutFoldedChips(block, { x: 0, y: 0, w, h: 0 });
  const rows = new Set(placed.map(chip => chip.y)).size;
  const h = ARCH_SYS_HEAD_H + 4 + rows * ARCH_CHIP_H + Math.max(0, rows - 1) * ARCH_CHIP_GAP + ARCH_SYS_PAD_BOTTOM;
  return { w, h };
}

function expandedSystemLayoutSpec(
  block: ArchBlock,
  memberSizes: Map<string, { w: number; h: number }>,
  orderedMembers: string[],
): { w: number; h: number; rows: string[][]; rowHeights: number[]; rowWidths: number[] } {
  const count = orderedMembers.length;
  const cols = count <= 2 ? count : Math.ceil(count / 2);
  const rows: string[][] = [];
  for (let i = 0; i < count; i += cols) {
    rows.push(orderedMembers.slice(i, i + cols));
  }
  const rowWidths = rows.map(r =>
    r.reduce((s, k, idx) => s + (memberSizes.get(k)?.w ?? 168) + (idx > 0 ? ARCH_NODE_GAP : 0), 0),
  );
  const rowHeights = rows.map(r => Math.max(...r.map(k => memberSizes.get(k)?.h ?? CARD_HEIGHT)));
  const widest = orderedMembers.map(key => memberSizes.get(key)!.w).sort((a, b) => b - a);
  const innerW = widest.slice(0, cols).reduce((sum, w) => sum + w, 0) + (cols - 1) * ARCH_NODE_GAP;
  const innerH = rowHeights.reduce((s, h, idx) => s + h + (idx > 0 ? 14 : 0), 0);
  const headerMinW = Math.min(564, estimateTextWidth(`${block.label} · ${block.instances ?? count}`, 12) + 40);
  const w = snap8(Math.max(184, headerMinW, innerW + ARCH_SYS_PAD_X * 2));
  const h = ARCH_SYS_HEAD_H + 8 + innerH + ARCH_SYS_PAD_BOTTOM;
  return { w, h, rows, rowHeights, rowWidths };
}

type BlockSize = { w: number; h: number };

/** Pack each tier before routing so both cards and obstacle intervals use the same physical rows. */
function fitArchRows(
  source: ArchModel,
  topBlocks: ArchBlock[],
  sizes: Map<string, BlockSize>,
): { model: ArchModel; lines: { row: ArchRow; keys: string[] }[] } {
  const degrees = new Map<string, number>();
  const parentOf = new Map<string, string>();
  for (const b of topBlocks) {
    for (const key of b.members ?? []) parentOf.set(key, b.key);
  }
  for (const link of source.links) {
    if (link.from.startsWith('users:')) continue;
    for (const endpoint of [link.from, link.to]) {
      const key = parentOf.get(endpoint) ?? endpoint;
      degrees.set(key, (degrees.get(key) ?? 0) + link.via.length);
    }
  }

  const folded = new Map<string, string>();
  const summaries: ArchBlock[] = [];
  const lines: { row: ArchRow; keys: string[] }[] = [];
  for (const row of LINKED_ROWS) {
    const ordered = topBlocks.filter(b => b.row === row).sort((a, b) =>
      Number(b.kind === 'system') - Number(a.kind === 'system') ||
      Number(Boolean(a.more && a.kind === 'unit')) - Number(Boolean(b.more && b.kind === 'unit')) ||
      (degrees.get(b.key) ?? 0) - (degrees.get(a.key) ?? 0) ||
      STATUS_RANK[b.status] - STATUS_RANK[a.status] || compare(a.key, b.key),
    );
    if (!ordered.length) continue;
    const rows: ArchBlock[][] = [[], []];
    const widths = [0, 0];
    let line = 0;
    let offset = 0;
    for (; offset < ordered.length; offset += 1) {
      const b = ordered[offset];
      const width = sizes.get(b.key)!.w;
      if (widths[line] + width > ARCH_ROW_CONTENT_W) {
        line += 1;
        if (line === rows.length) break;
      }
      rows[line].push(b);
      widths[line] += width + ARCH_NODE_GAP;
    }

    const hidden = ordered.slice(offset);
    if (hidden.length) {
      const summaryKey = `overflow:${row}`;
      const summarySize = unitBlockSize({ ...hidden[0], label: '', more: 1 });
      const last = rows[1];
      while (widths[1] + summarySize.w > ARCH_ROW_CONTENT_W && last.length) {
        const removed = last.pop()!;
        hidden.unshift(removed);
        widths[1] -= sizes.get(removed.key)!.w + ARCH_NODE_GAP;
      }
      const summary: ArchBlock = {
        key: summaryKey,
        row,
        kind: 'unit',
        label: '',
        status: worstStatus(hidden.map(b => b.status)),
        hiddenChips: hidden.map(b => ({ key: b.key, label: b.label, status: b.status })),
        more: hidden.reduce((n, b) => n + (b.kind === 'system' ? (b.instances ?? 1) : (b.more ?? 1)), 0),
        hostIds: [...new Set(hidden.flatMap(b => b.hostIds))],
      };
      for (const b of hidden) {
        folded.set(b.key, summaryKey);
        for (const key of b.members ?? []) folded.set(key, summaryKey);
      }
      sizes.set(summaryKey, summarySize);
      summaries.push(summary);
      last.push(summary);
    }
    for (const blocks of rows) {
      if (blocks.length) lines.push({ row, keys: blocks.map(b => b.key) });
    }
  }
  if (!folded.size) return { model: source, lines };

  const links = new Map<string, ArchLink>();
  for (const link of source.links) {
    const from = folded.get(link.from) ?? link.from;
    const to = folded.get(link.to) ?? link.to;
    if (from === to) continue;
    const key = `${from}>${to}`;
    const previous = links.get(key);
    const preferred = previous && EVIDENCE_RANK[previous.evidence] >= EVIDENCE_RANK[link.evidence] ? previous : link;
    links.set(key, {
      ...preferred,
      from,
      to,
      mode: previous?.mode === 'async' ? 'async' : link.mode,
      status: previous ? worstStatus([previous.status, link.status]) : link.status,
      via: previous ? [...previous.via, ...link.via] : link.via,
    });
  }
  return {
    model: { ...source, blocks: [...source.blocks.filter(b => !folded.has(b.key)), ...summaries], links: [...links.values()] },
    lines,
  };
}

/** Least-squares placement (PAV) keeping at least `gap` between consecutive items. */
function placeRow(desired: number[], sizes: number[], gap: number): number[] {
  if (desired.length === 0) return [];
  const blocks: { start: number; count: number; offsetSum: number; desiredSum: number; totalSpan: number }[] = [];
  let cursor = 0;
  const prefix: number[] = [];
  for (let i = 0; i < sizes.length; i += 1) {
    prefix.push(cursor);
    cursor += sizes[i] + gap;
  }
  desired.forEach((want, index) => {
    blocks.push({
      start: index,
      count: 1,
      offsetSum: prefix[index],
      desiredSum: want,
      totalSpan: sizes[index] + gap,
    });
    while (blocks.length > 1) {
      const last = blocks[blocks.length - 1];
      const prev = blocks[blocks.length - 2];
      const prevFirst = (prev.desiredSum - prev.offsetSum + prev.count * prefix[prev.start]) / prev.count;
      const lastFirst = (last.desiredSum - last.offsetSum + last.count * prefix[last.start]) / last.count;
      if (prevFirst + (prev.totalSpan - gap) + gap <= lastFirst) break;
      prev.count += last.count;
      prev.offsetSum += last.offsetSum;
      prev.desiredSum += last.desiredSum;
      prev.totalSpan += last.totalSpan;
      blocks.pop();
    }
  });
  const result = new Array<number>(desired.length);
  for (const b of blocks) {
    const base = (b.desiredSum - b.offsetSum) / b.count;
    for (let i = 0; i < b.count; i += 1) {
      const idx = b.start + i;
      result[idx] = base + prefix[idx];
    }
  }
  return result;
}

/** Packs horizontal corridor intervals into non-overlapping tracks (longest span outermost). */
function packTracks(spans: { id: string; min: number; max: number }[], gap = 12): Map<string, number> {
  const trackOf = new Map<string, number>();
  const tracks: { min: number; max: number }[][] = [];
  const sorted = [...spans].sort(
    (a, b) => (b.max - b.min) - (a.max - a.min) || a.min - b.min || compare(a.id, b.id),
  );
  for (const span of sorted) {
    const lo = Math.min(span.min, span.max);
    const hi = Math.max(span.min, span.max);
    let assigned = -1;
    for (let t = 0; t < tracks.length; t += 1) {
      if (!tracks[t].some(iv => lo < iv.max + gap && iv.min < hi + gap)) {
        assigned = t;
        break;
      }
    }
    if (assigned < 0) {
      assigned = tracks.length;
      tracks.push([{ min: lo, max: hi }]);
    } else {
      tracks[assigned].push({ min: lo, max: hi });
    }
    trackOf.set(span.id, assigned);
  }
  return trackOf;
}

function simplifyOrthogonal(raw: Point[]): Point[] {
  const dedup: Point[] = [];
  for (const p of raw) {
    const r = { x: round(p.x), y: round(p.y) };
    const prev = dedup[dedup.length - 1];
    if (!prev || Math.abs(prev.x - r.x) > 0.2 || Math.abs(prev.y - r.y) > 0.2) {
      dedup.push(r);
    }
  }
  const clean: Point[] = [];
  for (const p of dedup) {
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
  return clean;
}

const JUMP_R = 4;
const CORNER_R = 8;

function buildOrthogonalPathWithJumps(
  points: Point[],
  otherVertSegments: { x: number; y1: number; y2: number }[],
): string {
  if (points.length < 2) return '';
  let d = `M${pt(points[0])}`;
  for (let i = 1; i < points.length; i += 1) {
    const prev = points[i - 1];
    const curr = points[i];
    const next = i < points.length - 1 ? points[i + 1] : null;

    const lenPrev = Math.hypot(curr.x - prev.x, curr.y - prev.y);
    const rIn = next ? Math.min(CORNER_R, lenPrev / 2, Math.hypot(next.x - curr.x, next.y - curr.y) / 2) : 0;

    // Start and end of the straight part along segment (prev -> curr)
    const dir = { x: Math.sign(curr.x - prev.x), y: Math.sign(curr.y - prev.y) };
    const prevCornerOffset = i > 1
      ? Math.min(CORNER_R, lenPrev / 2, Math.hypot(prev.x - points[i - 2].x, prev.y - points[i - 2].y) / 2)
      : 0;

    const segStartX = prev.x + dir.x * (prevCornerOffset >= 0.5 ? prevCornerOffset : 0);
    const segEndX = curr.x - dir.x * (rIn >= 0.5 ? rIn : 0);
    const segEndY = curr.y - dir.y * (rIn >= 0.5 ? rIn : 0);

    // Insert semicircular jump arcs on horizontal segments crossing unrelated vertical segments (§4.4).
    if (Math.abs(curr.y - prev.y) < 0.5 && Math.abs(segEndX - segStartX) > JUMP_R * 4) {
      const y = curr.y;
      const loX = Math.min(segStartX, segEndX) + JUMP_R + 2;
      const hiX = Math.max(segStartX, segEndX) - JUMP_R - 2;
      const crossings = otherVertSegments
        .filter(v => v.x > loX && v.x < hiX && y > Math.min(v.y1, v.y2) + 4 && y < Math.max(v.y1, v.y2) - 4)
        .map(v => v.x)
        .sort((a, b) => (dir.x >= 0 ? a - b : b - a));

      let cursorX = segStartX;
      for (const cx of crossings) {
        if (Math.abs(cx - cursorX) < JUMP_R * 2 + 2) continue;
        const arcEntry = cx - dir.x * JUMP_R;
        const arcExit = cx + dir.x * JUMP_R;
        const sweep = dir.x >= 0 ? 1 : 0;
        d += `L${round(arcEntry)},${round(y)}A${JUMP_R},${JUMP_R} 0 0 ${sweep} ${round(arcExit)},${round(y)}`;
        cursorX = arcExit;
      }
    }

    if (next && rIn >= 0.5) {
      const outDir = { x: Math.sign(next.x - curr.x), y: Math.sign(next.y - curr.y) };
      d += `L${round(segEndX)},${round(segEndY)}Q${pt(curr)} ${round(curr.x + outDir.x * rIn)},${round(curr.y + outDir.y * rIn)}`;
    } else {
      d += `L${pt(curr)}`;
    }
  }
  return d;
}

/** Lays the model out with layoutLayered (TB, rows fixed, crossing-minimised order within rows). */
export function layoutArch(source: ArchModel): ArchLayout {
  const placedNodes = new Map<string, { x: number; y: number; w: number; h: number }>();
  const placedGroups = new Map<string, { x: number; y: number; w: number; h: number }>();
  const routes = new Map<string, { path: string; points: Point[] }>();
  const order = new Map<number, string[]>();

  const expandedParentOf = new Map<string, string>();
  for (const b of source.blocks) {
    if (b.kind === 'system' && b.members && b.members.length > 0) {
      for (const mKey of b.members) expandedParentOf.set(mKey, b.key);
    }
  }

  // Compute natural sizes for unit cards and folded system boxes.
  const memberSizes = new Map<string, { w: number; h: number }>();
  for (const b of source.blocks) {
    if (b.kind === 'unit') memberSizes.set(b.key, unitBlockSize(b));
    else if (b.kind === 'users') memberSizes.set(b.key, { w: USER_W, h: USER_H });
  }

  const topBlocks = source.blocks.filter(b => !expandedParentOf.has(b.key));
  const topSizes = new Map<string, { w: number; h: number }>();
  const expandedSpecs = new Map<string, ReturnType<typeof expandedSystemLayoutSpec>>();

  for (const b of topBlocks) {
    if (b.kind === 'system') {
      if (b.members && b.members.length > 0) {
        const spec = expandedSystemLayoutSpec(b, memberSizes, b.members);
        expandedSpecs.set(b.key, spec);
        topSizes.set(b.key, { w: spec.w, h: spec.h });
      } else {
        topSizes.set(b.key, foldedSystemSize(b));
      }
    } else {
      topSizes.set(b.key, memberSizes.get(b.key)!);
    }
  }

  const { model, lines } = fitArchRows(source, topBlocks, topSizes);
  const blockByKey = new Map(model.blocks.map(b => [b.key, b]));
  for (const key of expandedSpecs.keys()) {
    if (!blockByKey.has(key)) expandedSpecs.delete(key);
  }
  const activeRows = LINKED_ROWS.filter(row => lines.some(line => line.row === row));
  const rowRank = new Map(activeRows.map((r, i) => [r, i]));

  // Step 1: Crossing minimization using shared layoutLayered (direction TB, fixed ranks).
  const layeredNodes: LayeredNode[] = lines.flatMap(({ row, keys }) =>
    keys.map(key => ({ key, ...topSizes.get(key)!, rank: rowRank.get(row)! })),
  );

  const layeredLinkMap = new Map<string, LayeredLink>();
  for (const link of model.links) {
    const tf = expandedParentOf.get(link.from) ?? link.from;
    const tt = expandedParentOf.get(link.to) ?? link.to;
    if (tf === tt || !topSizes.has(tf) || !topSizes.has(tt)) continue;
    const id = `${tf}>${tt}`;
    const w = Math.max(1, link.via.length);
    const prev = layeredLinkMap.get(id);
    if (prev) prev.weight = (prev.weight ?? 1) + w;
    else layeredLinkMap.set(id, { from: tf, to: tt, weight: w });
  }
  const layeredLinks = [...layeredLinkMap.values()];

  const layered = layoutLayered(layeredNodes, layeredLinks, {
    direction: 'TB',
    rankGap: ARCH_RANK_GAP_MIN,
    nodeGap: ARCH_NODE_GAP,
    groupGap: 24,
    groupPad: { top: ARCH_SYS_HEAD_H, right: ARCH_SYS_PAD_X, bottom: ARCH_SYS_PAD_BOTTOM, left: ARCH_SYS_PAD_X },
  });

  for (const [r, keys] of layered.order) {
    order.set(r, [...keys]);
  }

  // Step 2: Retain the crossing-minimised order within each physical row and align across rows.
  const topAdj = new Map<string, { peer: string; weight: number }[]>();
  for (const l of layeredLinks) {
    const w = l.weight ?? 1;
    topAdj.set(l.from, [...(topAdj.get(l.from) ?? []), { peer: l.to, weight: w }]);
    topAdj.set(l.to, [...(topAdj.get(l.to) ?? []), { peer: l.from, weight: w }]);
  }

  const rowOrders = lines.map(({ row, keys }) => {
    const inLine = new Set(keys);
    return (order.get(rowRank.get(row)!) ?? []).filter(key => inLine.has(key));
  });
  const lineOf = new Map(rowOrders.flatMap((keys, line) => keys.map(key => [key, line] as const)));
  const topX = new Map<string, number>();

  // Initialize every row centered around 0.
  for (const keys of rowOrders) {
    const totalW =
      keys.reduce((s, k, idx) => s + topSizes.get(k)!.w + (idx > 0 ? ARCH_NODE_GAP : 0), 0);
    let cx = -totalW / 2;
    for (const k of keys) {
      topX.set(k, cx);
      cx += topSizes.get(k)!.w + ARCH_NODE_GAP;
    }
  }

  const alignRow = (rIdx: number, preferRankFilter: (peerRank: number) => boolean) => {
    const keys = rowOrders[rIdx];
    if (keys.length === 0) return;
    const widths = keys.map(k => topSizes.get(k)!.w);
    const desired = keys.map(k => {
      const peers = (topAdj.get(k) ?? []).filter(p => {
        const pr = lineOf.get(p.peer) ?? -1;
        return preferRankFilter(pr);
      });
      const allPeers = peers.length > 0 ? peers : (topAdj.get(k) ?? []);
      if (allPeers.length === 0) return topX.get(k) ?? 0;
      let sumW = 0;
      let sumCx = 0;
      for (const p of allPeers) {
        const px = topX.get(p.peer);
        const pw = topSizes.get(p.peer)?.w;
        if (px === undefined || pw === undefined) continue;
        sumCx += (px + pw / 2) * p.weight;
        sumW += p.weight;
      }
      if (sumW === 0) return topX.get(k) ?? 0;
      return sumCx / sumW - topSizes.get(k)!.w / 2;
    });
    const placed = placeRow(desired, widths, ARCH_NODE_GAP);
    const limit = ARCH_ROW_CONTENT_W / 2;
    const shift = Math.max(0, -limit - placed[0]) - Math.max(0, placed.at(-1)! + widths.at(-1)! - limit);
    keys.forEach((k, i) => topX.set(k, round(placed[i] + shift)));
  };

  for (let pass = 0; pass < 4; pass += 1) {
    for (let r = 1; r < rowOrders.length; r += 1) alignRow(r, pr => pr < r);
    for (let r = rowOrders.length - 2; r >= 0; r -= 1) alignRow(r, pr => pr > r);
  }

  // Compute horizontal bounds of linked blocks and bottom bands.
  let rawMinX = Infinity;
  let rawMaxX = -Infinity;
  for (const [k, x] of topX) {
    const w = topSizes.get(k)!.w;
    rawMinX = Math.min(rawMinX, x);
    rawMaxX = Math.max(rawMaxX, x + w);
  }
  const blocksSpanW = Number.isFinite(rawMinX) ? Math.max(0, rawMaxX - rawMinX) : 0;

  // Minimum content width needed by bottom bands so narrow single-item bands still look balanced.
  let minBandItemW = 0;
  for (const band of model.bands) {
    if (band.items.every(item => item.summary === 'orphans')) continue;
    const isInfra = band.row === 'infra';
    const oneRowW = band.items.reduce(
      (s, it, idx) => s + measureBandItemWidth(it, isInfra) + (idx > 0 ? ARCH_BAND_ITEM_GAP : 0),
      0,
    );
    const maxSingle = band.items.reduce((m, it) => Math.max(m, measureBandItemWidth(it, isInfra)), 0);
    // Keep modest 1-row fit up to 520px when blocks themselves are compact.
    minBandItemW = Math.max(minBandItemW, Math.min(520, Math.max(maxSingle, oneRowW)));
  }

  const contentW = Math.max(320, Math.ceil(Math.max(blocksSpanW, minBandItemW)));
  const contentLeft = ARCH_OUTER_PAD + ARCH_LABEL_COL_W + ARCH_BAND_PAD_X;
  const centerShift = Number.isFinite(rawMinX)
    ? contentLeft + Math.round((contentW - blocksSpanW) / 2) - rawMinX
    : contentLeft;

  const finalTopX = new Map<string, number>();
  for (const [k, x] of topX) {
    finalTopX.set(k, round(x + centerShift));
  }

  // Order expanded system members by barycenter X of their external neighbors before placing inside system box.
  for (const [sysKey] of expandedSpecs) {
    const sysBlock = blockByKey.get(sysKey)!;
    const members = sysBlock.members ?? [];
    const sortedMembers = [...members].sort((a, b) => {
      const bx = (mKey: string) => {
        let sum = 0;
        let cnt = 0;
        for (const l of model.links) {
          const peer = l.from === mKey ? l.to : l.to === mKey ? l.from : null;
          if (!peer) continue;
          const peerTop = expandedParentOf.get(peer) ?? peer;
          const px = finalTopX.get(peerTop);
          const pw = topSizes.get(peerTop)?.w;
          if (px !== undefined && pw !== undefined) {
            sum += px + pw / 2;
            cnt += 1;
          }
        }
        return cnt > 0 ? sum / cnt : Number.MAX_SAFE_INTEGER;
      };
      const diff = bx(a) - bx(b);
      return diff !== 0 ? diff : compare(a, b);
    });
    const spec = expandedSystemLayoutSpec(sysBlock, memberSizes, sortedMembers);
    expandedSpecs.set(sysKey, spec);
  }

  // Step 3: Classify links and allocate corridor tracks & card-free skip channels BEFORE placing Y.
  const endpointTopKey = (k: string) => expandedParentOf.get(k) ?? k;
  const rowIndexOfBlock = (k: string) => lineOf.get(endpointTopKey(k)) ?? 0;
  const topBoxApprox = (k: string) => {
    const tk = endpointTopKey(k);
    return { x: finalTopX.get(tk) ?? contentLeft, w: topSizes.get(tk)?.w ?? 168 };
  };

  // Precompute member X inside expanded system boxes so ports & channels use exact member X!
  const approxX = new Map<string, { x: number; w: number }>();
  for (const [k, x] of finalTopX) {
    approxX.set(k, { x, w: topSizes.get(k)!.w });
  }
  for (const [sysKey, spec] of expandedSpecs) {
    const sx = finalTopX.get(sysKey)!;
    const sw = topSizes.get(sysKey)!.w;
    spec.rows.forEach((rowKeys, rIdx) => {
      const rw = spec.rowWidths[rIdx];
      let mx = sx + Math.round((sw - rw) / 2);
      for (const mk of rowKeys) {
        const mw = memberSizes.get(mk)!.w;
        approxX.set(mk, { x: mx, w: mw });
        mx += mw + ARCH_NODE_GAP;
      }
    });
  }

  const SKIP_CLEARANCE_LEFT = 14;
  const SKIP_CLEARANCE_RIGHT = 16; // covers multi-instance stacked borders (+5px) and breathing room
  const SKIP_CHANNEL_STEP = 10;

  // Compute merged obstacle intervals per active row (top-level boxes).
  const rowObstacles = new Map<number, { min: number; max: number }[]>();
  for (let r = 0; r < lines.length; r += 1) {
    const ivs = (rowOrders[r] ?? [])
      .map(k => {
        const x = finalTopX.get(k)!;
        const w = topSizes.get(k)!.w;
        return { min: x - SKIP_CLEARANCE_LEFT, max: x + w + SKIP_CLEARANCE_RIGHT };
      })
      .sort((a, b) => a.min - b.min);
    const merged: { min: number; max: number }[] = [];
    for (const iv of ivs) {
      const last = merged[merged.length - 1];
      if (last && iv.min <= last.max) last.max = Math.max(last.max, iv.max);
      else merged.push({ ...iv });
    }
    rowObstacles.set(r, merged);
  }

  interface UsedSkipChannel {
    x: number;
    minR: number;
    maxR: number;
  }

  const pickSkipChannelX = (
    minR: number,
    maxR: number,
    wantX: number,
    usedChannels: UsedSkipChannel[],
  ): number => {
    const combined: { min: number; max: number }[] = [];
    for (let r = minR + 1; r < maxR; r += 1) {
      combined.push(...(rowObstacles.get(r) ?? []));
    }
    combined.sort((a, b) => a.min - b.min);
    const merged: { min: number; max: number }[] = [];
    for (const iv of combined) {
      const last = merged[merged.length - 1];
      if (last && iv.min <= last.max) last.max = Math.max(last.max, iv.max);
      else merged.push({ ...iv });
    }

    const leftEdge = contentLeft - 10;
    const boundedFree: { min: number; max: number }[] = [];
    let cur = leftEdge;
    for (const obs of merged) {
      if (obs.min >= cur + 6) boundedFree.push({ min: cur, max: obs.min });
      cur = Math.max(cur, obs.max);
    }
    const rightStart = Math.max(cur, contentLeft);

    const isFree = (cand: number) =>
      !usedChannels.some(
        u => u.minR < maxR && minR < u.maxR && Math.abs(u.x - cand) < SKIP_CHANNEL_STEP,
      );

    let best: number | null = null;
    let bestDist = Infinity;

    for (const iv of boundedFree) {
      const anchor = round(Math.max(iv.min, Math.min(iv.max, wantX)));
      const maxSteps = Math.ceil(Math.max(anchor - iv.min, iv.max - anchor) / SKIP_CHANNEL_STEP);
      let found: number | null = null;
      for (let step = 0; step <= maxSteps; step += 1) {
        const cands =
          step === 0
            ? [anchor]
            : [round(anchor + step * SKIP_CHANNEL_STEP), round(anchor - step * SKIP_CHANNEL_STEP)];
        for (const cand of cands) {
          if (cand >= iv.min && cand <= iv.max && isFree(cand)) {
            found = cand;
            break;
          }
        }
        if (found !== null) break;
      }
      if (found === null) {
        for (const edgeCand of [round(iv.min), round(iv.max), round((iv.min + iv.max) / 2)]) {
          if (edgeCand >= iv.min && edgeCand <= iv.max && isFree(edgeCand)) {
            found = edgeCand;
            break;
          }
        }
      }
      if (found !== null) {
        const dist = Math.abs(found - wantX);
        if (dist < bestDist) {
          bestDist = dist;
          best = found;
        }
      }
    }

    const rightAnchor = round(Math.max(rightStart, wantX));
    for (let step = 0; ; step += 1) {
      const cands =
        step === 0
          ? [rightAnchor]
          : [round(rightAnchor + step * SKIP_CHANNEL_STEP), round(rightAnchor - step * SKIP_CHANNEL_STEP)];
      for (const cand of cands) {
        if (cand >= rightStart && isFree(cand)) {
          const dist = Math.abs(cand - wantX);
          if (dist < bestDist) return cand;
          return best ?? cand;
        }
      }
    }
  };

  interface LinkRoutePlan {
    link: ArchLink;
    rFrom: number;
    rTo: number;
    kind: 'adj' | 'skip' | 'same';
    exitCorridor: number;
    enterCorridor: number;
    exitBundle: string;
    enterBundle: string;
    channelX?: number;
  }

  const corridorSpans = new Map<number, Map<string, { min: number; max: number }>>();
  const addCorridorSpan = (cIdx: number, bKey: string, x1: number, x2: number) => {
    let map = corridorSpans.get(cIdx);
    if (!map) {
      map = new Map();
      corridorSpans.set(cIdx, map);
    }
    const lo = Math.min(x1, x2);
    const hi = Math.max(x1, x2);
    const prev = map.get(bKey);
    if (prev) {
      prev.min = Math.min(prev.min, lo);
      prev.max = Math.max(prev.max, hi);
    } else {
      map.set(bKey, { min: lo, max: hi });
    }
  };

  const outCountBySourceDir = new Map<string, number>();
  const skipGroups = new Map<string, { fx: number; txSum: number; count: number }>();
  for (const l of model.links) {
    const rf = rowIndexOfBlock(l.from);
    const rt = rowIndexOfBlock(l.to);
    const dir = rt > rf ? 'down' : rt < rf ? 'up' : 'same';
    const key = `${l.from}|${dir}`;
    outCountBySourceDir.set(key, (outCountBySourceDir.get(key) ?? 0) + 1);
    if (Math.abs(rt - rf) > 1) {
      const fBox = approxX.get(l.from) ?? topBoxApprox(l.from);
      const tBox = approxX.get(l.to) ?? topBoxApprox(l.to);
      const fx = round(fBox.x + fBox.w / 2);
      const tx = round(tBox.x + tBox.w / 2);
      const sgKey = `${l.from}|${rf}|${rt}`;
      const prev = skipGroups.get(sgKey);
      if (prev) {
        prev.txSum += tx;
        prev.count += 1;
      } else {
        skipGroups.set(sgKey, { fx, txSum: tx, count: 1 });
      }
    }
  }

  const routePlans: LinkRoutePlan[] = [];
  const usedSkipChannels: UsedSkipChannel[] = [];
  const sharedSkipChannel = new Map<string, number>();

  for (const l of model.links) {
    const rFrom = rowIndexOfBlock(l.from);
    const rTo = rowIndexOfBlock(l.to);
    const fBox = approxX.get(l.from) ?? topBoxApprox(l.from);
    const tBox = approxX.get(l.to) ?? topBoxApprox(l.to);
    const fx = round(fBox.x + fBox.w / 2);
    const tx = round(tBox.x + tBox.w / 2);

    if (rFrom === rTo) {
      const exitCorridor = rFrom;
      const bKey = `same:${l.from}>${l.to}`;
      addCorridorSpan(exitCorridor, bKey, fx, tx);
      routePlans.push({
        link: l,
        rFrom,
        rTo,
        kind: 'same',
        exitCorridor,
        enterCorridor: exitCorridor,
        exitBundle: bKey,
        enterBundle: bKey,
      });
    } else if (Math.abs(rTo - rFrom) === 1) {
      const corridor = Math.min(rFrom, rTo);
      const dir = rTo > rFrom ? 'down' : 'up';
      const srcShared = (outCountBySourceDir.get(`${l.from}|${dir}`) ?? 0) > 1;
      const bKey = srcShared ? `src:${l.from}:${dir}` : `edge:${l.from}>${l.to}`;
      if (Math.abs(fx - tx) > 1 || srcShared) {
        addCorridorSpan(corridor, bKey, fx, tx);
      }
      routePlans.push({
        link: l,
        rFrom,
        rTo,
        kind: 'adj',
        exitCorridor: corridor,
        enterCorridor: corridor,
        exitBundle: bKey,
        enterBundle: bKey,
      });
    } else {
      const down = rTo > rFrom;
      const exitCorridor = down ? rFrom : rFrom - 1;
      const enterCorridor = down ? rTo - 1 : rTo;
      const minR = Math.min(rFrom, rTo);
      const maxR = Math.max(rFrom, rTo);
      const sgKey = `${l.from}|${rFrom}|${rTo}`;
      const sg = skipGroups.get(sgKey);
      const isSharedSkip = Boolean(sg && sg.count > 1);
      let channelX = isSharedSkip ? sharedSkipChannel.get(sgKey) : undefined;
      if (channelX === undefined) {
        const wantX = isSharedSkip && sg ? round((sg.fx + sg.txSum / sg.count) / 2) : round((fx + tx) / 2);
        channelX = pickSkipChannelX(minR, maxR, wantX, usedSkipChannels);
        usedSkipChannels.push({ x: channelX, minR, maxR });
        if (isSharedSkip) sharedSkipChannel.set(sgKey, channelX);
      }
      const exitBundle = isSharedSkip ? `skipSrc:${sgKey}` : `skipExit:${l.from}>${l.to}`;
      const enterBundle = isSharedSkip ? `skipEnterSrc:${sgKey}` : `skipEnter:${l.from}>${l.to}`;
      addCorridorSpan(exitCorridor, exitBundle, fx, channelX);
      addCorridorSpan(enterCorridor, enterBundle, channelX, tx);
      routePlans.push({
        link: l,
        rFrom,
        rTo,
        kind: 'skip',
        exitCorridor,
        enterCorridor,
        exitBundle,
        enterBundle,
        channelX,
      });
    }
  }

  const trackOfByCorridor = new Map<number, Map<string, number>>();
  const trackCountByCorridor = new Map<number, number>();
  for (const [cIdx, spanMap] of corridorSpans) {
    const spans = [...spanMap.entries()].map(([id, s]) => ({ id, min: s.min, max: s.max }));
    const packed = packTracks(spans, 12);
    let maxT = -1;
    for (const tr of packed.values()) if (tr > maxT) maxT = tr;
    trackOfByCorridor.set(cIdx, packed);
    trackCountByCorridor.set(cIdx, maxT + 1);
  }

  // Compute total band width (covers all top-level blocks + any right skip channels).
  const maxBlockRight = Math.max(
    contentLeft + contentW,
    ...usedSkipChannels.map(ch => ch.x + 16),
  );
  const finalContentW = Math.max(contentW, Math.ceil(maxBlockRight - contentLeft));
  const bandX = ARCH_OUTER_PAD;
  const bandW = ARCH_LABEL_COL_W + ARCH_BAND_PAD_X * 2 + finalContentW;

  // Step 4: Assign final Y coordinates for tier bands, top-level blocks, expanded members, and bottom bands.
  let curY = ARCH_OUTER_PAD;
  const corridorRange = new Map<number, { top: number; bottom: number }>();

  for (let r = 0; r < lines.length; r += 1) {
    const rowName = lines[r].row;
    const keys = rowOrders[r] ?? [];
    const maxH = keys.length > 0 ? Math.max(...keys.map(k => topSizes.get(k)!.h)) : CARD_HEIGHT;
    const bandTop = curY;
    const firstInTier = lines[r - 1]?.row !== rowName;
    const lastInTier = lines[r + 1]?.row !== rowName;
    const topPad = firstInTier ? ARCH_BAND_PAD_Y : 0;
    const contentTop = bandTop + topPad;
    const bandH = topPad + maxH + (lastInTier ? ARCH_BAND_PAD_Y : 0);

    const tierTop = placedGroups.get(`band:${rowName}`)?.y ?? bandTop;
    placedGroups.set(`band:${rowName}`, { x: bandX, y: tierTop, w: bandW, h: bandTop + bandH - tierTop });

    for (const k of keys) {
      const sz = topSizes.get(k)!;
      const bx = finalTopX.get(k)!;
      const by = contentTop + Math.round((maxH - sz.h) / 2);
      const blk = blockByKey.get(k)!;

      if (blk.kind === 'system' && blk.members && blk.members.length > 0) {
        placedGroups.set(k, { x: bx, y: by, w: sz.w, h: sz.h });
        const spec = expandedSpecs.get(k)!;
        let my = by + ARCH_SYS_HEAD_H + 8;
        spec.rows.forEach((rowKeys, rIdx) => {
          const rw = spec.rowWidths[rIdx];
          const rh = spec.rowHeights[rIdx];
          let mx = bx + Math.round((sz.w - rw) / 2);
          for (const mk of rowKeys) {
            const msz = memberSizes.get(mk)!;
            placedNodes.set(mk, { x: mx, y: my + Math.round((rh - msz.h) / 2), w: msz.w, h: msz.h });
            mx += msz.w + ARCH_NODE_GAP;
          }
          my += rh + 14;
        });
      } else {
        placedNodes.set(k, { x: bx, y: by, w: sz.w, h: sz.h });
      }
    }

    const tracks = trackCountByCorridor.get(r) ?? 0;
    const corridorH =
      tracks > 0
        ? Math.max(ARCH_RANK_GAP_MIN, ARCH_CORRIDOR_PAD + (tracks - 1) * ARCH_TRACK_STEP + ARCH_CORRIDOR_PAD)
        : ARCH_RANK_GAP_MIN;
    const gapTop = bandTop + bandH;
    const gapBottom = gapTop + corridorH;
    corridorRange.set(r, { top: gapTop, bottom: gapBottom });
    curY = r + 1 < lines.length ? gapBottom : gapTop + (tracks > 0 ? corridorH : 0);
  }

  // Place bottom bands (observability and infrastructure).
  if (model.bands.length > 0) {
    curY += activeRows.length > 0 ? 16 : 0;
    for (let bIdx = 0; bIdx < model.bands.length; bIdx += 1) {
      const band = model.bands[bIdx];
      const items = layoutBandItems(band, { x: bandX, y: curY, w: bandW, h: 0 });
      const last = items.at(-1);
      const bandH = last ? last.y - curY + last.h + 10 : 0;
      placedGroups.set(`band:${band.row}`, { x: bandX, y: curY, w: bandW, h: bandH });
      curY += bandH + (bIdx + 1 < model.bands.length ? 8 : 0);
    }
  }

  // Step 5: Compute orthogonal polylines with shared-source trunks and jump arcs.
  const laneYInCorridor = (corridorIdx: number, bundleKey: string): number => {
    const range = corridorRange.get(corridorIdx);
    const total = trackCountByCorridor.get(corridorIdx) ?? 1;
    const tr = trackOfByCorridor.get(corridorIdx)?.get(bundleKey) ?? 0;
    if (!range) return curY + 16 + tr * ARCH_TRACK_STEP;
    const usableTop = range.top + 10;
    const usableBot = range.bottom - 10;
    if (total <= 1) return round((usableTop + usableBot) / 2);
    return round(usableTop + (tr / (total - 1)) * (usableBot - usableTop));
  };

  // Detect if an expanded system member must route around sibling rows inside the same expanded system box.
  const siblingDetour = (
    memberKey: string,
    x: number,
    obstacleSide: 'above' | 'below',
  ): { gapY: number; sideX: number } | null => {
    const sysKey = expandedParentOf.get(memberKey);
    if (!sysKey) return null;
    const spec = expandedSpecs.get(sysKey);
    const sysBox = placedGroups.get(sysKey);
    const mBox = placedNodes.get(memberKey);
    if (!spec || !sysBox || !mBox || spec.rows.length <= 1) return null;
    const rowIdx = spec.rows.findIndex(r => r.includes(memberKey));
    if (rowIdx < 0) return null;
    const startRow = obstacleSide === 'below' ? rowIdx + 1 : 0;
    const endRow = obstacleSide === 'below' ? spec.rows.length : rowIdx;
    if (startRow >= endRow) return null;

    const blockingBoxes: { x: number; y: number; w: number; h: number }[] = [];
    for (let r = startRow; r < endRow; r += 1) {
      for (const mk of spec.rows[r]) {
        const b = placedNodes.get(mk);
        if (b) blockingBoxes.push(b);
      }
    }
    const hits = blockingBoxes.some(b => x >= b.x - 4 && x <= b.x + b.w + 4);
    if (!hits) return null;
    const gapY = obstacleSide === 'below' ? round(mBox.y + mBox.h + 7) : round(mBox.y - 7);
    const sideX =
      x <= sysBox.x + sysBox.w / 2
        ? round(sysBox.x + 6)
        : round(sysBox.x + sysBox.w - 6);
    return { gapY, sideX };
  };

  // Compute final port X coordinates (spreading multi-line endpoints) BEFORE building orthogonal segments.
  const startPortX = new Map<string, number>();
  const endPortX = new Map<string, number>();
  const portBuckets = new Map<
    string,
    { id: string; end: 'start' | 'end'; towardX: number; box: { x: number; w: number } }[]
  >();

  for (const plan of routePlans) {
    const id = `${plan.link.from}>${plan.link.to}`;
    const fromBox = placedNodes.get(plan.link.from);
    const toBox = placedNodes.get(plan.link.to);
    if (!fromBox || !toBox) continue;

    const down = plan.rTo >= plan.rFrom;
    const sx = round(fromBox.x + fromBox.w / 2);
    const ex = round(toBox.x + toBox.w / 2);
    startPortX.set(id, sx);
    endPortX.set(id, ex);

    if (plan.kind === 'same') {
      const sameOrder = rowOrders[plan.rFrom] ?? [];
      const fi = sameOrder.indexOf(endpointTopKey(plan.link.from));
      const ti = sameOrder.indexOf(endpointTopKey(plan.link.to));
      const noBetween = fi >= 0 && ti >= 0 && Math.abs(fi - ti) === 1 && Math.abs(fromBox.y - toBox.y) < 4;
      if (noBetween) continue;
    }

    const sy = plan.kind === 'same' ? round(fromBox.y + fromBox.h) : down ? round(fromBox.y + fromBox.h) : round(fromBox.y);
    const ey = plan.kind === 'same' ? round(toBox.y + toBox.h) : down ? round(toBox.y) : round(toBox.y + toBox.h);
    const isSharedTrunk = plan.exitBundle.startsWith('src:') || plan.exitBundle.startsWith('skipSrc:');

    if (!isSharedTrunk) {
      const sBucket = `${plan.link.from}|${sy}|s`;
      const towardX = plan.kind === 'skip' ? (plan.channelX ?? ex) : ex;
      portBuckets.set(sBucket, [
        ...(portBuckets.get(sBucket) ?? []),
        { id, end: 'start', towardX, box: fromBox },
      ]);
    }
    const eBucket = `${plan.link.to}|${ey}|e`;
    const towardX = plan.kind === 'skip' ? (plan.channelX ?? sx) : sx;
    portBuckets.set(eBucket, [
      ...(portBuckets.get(eBucket) ?? []),
      { id, end: 'end', towardX, box: toBox },
    ]);
  }

  for (const list of portBuckets.values()) {
    if (list.length < 2) continue;
    list.sort((a, b) => a.towardX - b.towardX || compare(a.id, b.id));
    const box = list[0].box;
    const gap = Math.min(10, Math.max(3, (box.w - 24) / (list.length - 1)));
    const center = box.x + box.w / 2;
    list.forEach((item, idx) => {
      const nx = round(center + (idx - (list.length - 1) / 2) * gap);
      if (item.end === 'start') startPortX.set(item.id, nx);
      else endPortX.set(item.id, nx);
    });
  }

  const rawPointsById = new Map<string, Point[]>();

  for (const plan of routePlans) {
    const id = `${plan.link.from}>${plan.link.to}`;
    const fromBox = placedNodes.get(plan.link.from);
    const toBox = placedNodes.get(plan.link.to);
    if (!fromBox || !toBox) continue;

    const down = plan.rTo >= plan.rFrom;
    const sx = startPortX.get(id) ?? round(fromBox.x + fromBox.w / 2);
    const ex = endPortX.get(id) ?? round(toBox.x + toBox.w / 2);
    const sy = plan.kind === 'same' ? round(fromBox.y + fromBox.h) : down ? round(fromBox.y + fromBox.h) : round(fromBox.y);
    const ey = plan.kind === 'same' ? round(toBox.y + toBox.h) : down ? round(toBox.y) : round(toBox.y + toBox.h);

    const exitSide: 'above' | 'below' = plan.kind === 'same' ? 'below' : down ? 'below' : 'above';
    const enterSide: 'above' | 'below' = plan.kind === 'same' ? 'below' : down ? 'above' : 'below';
    const exitDetour = siblingDetour(plan.link.from, sx, exitSide);
    const enterDetour = siblingDetour(plan.link.to, ex, enterSide);

    let pts: Point[];
    if (plan.kind === 'same') {
      const sameOrder = rowOrders[plan.rFrom] ?? [];
      const fi = sameOrder.indexOf(endpointTopKey(plan.link.from));
      const ti = sameOrder.indexOf(endpointTopKey(plan.link.to));
      const noBetween = fi >= 0 && ti >= 0 && Math.abs(fi - ti) === 1 && Math.abs(fromBox.y - toBox.y) < 4;
      if (noBetween) {
        const leftToRight = fromBox.x < toBox.x;
        pts = [
          { x: round(leftToRight ? fromBox.x + fromBox.w : fromBox.x), y: round(fromBox.y + fromBox.h / 2) },
          { x: round(leftToRight ? toBox.x : toBox.x + toBox.w), y: round(toBox.y + toBox.h / 2) },
        ];
      } else {
        const laneY = laneYInCorridor(plan.exitCorridor, plan.exitBundle);
        const startPts: Point[] = exitDetour
          ? [{ x: sx, y: sy }, { x: sx, y: exitDetour.gapY }, { x: exitDetour.sideX, y: exitDetour.gapY }, { x: exitDetour.sideX, y: laneY }]
          : [{ x: sx, y: sy }, { x: sx, y: laneY }];
        const endPts: Point[] = enterDetour
          ? [{ x: enterDetour.sideX, y: laneY }, { x: enterDetour.sideX, y: enterDetour.gapY }, { x: ex, y: enterDetour.gapY }, { x: ex, y: ey }]
          : [{ x: ex, y: laneY }, { x: ex, y: ey }];
        pts = [...startPts, ...endPts];
      }
    } else if (plan.kind === 'adj') {
      if (Math.abs(sx - ex) < 1 && !exitDetour && !enterDetour && !plan.exitBundle.startsWith('src:')) {
        pts = [{ x: sx, y: sy }, { x: ex, y: ey }];
      } else {
        const laneY = laneYInCorridor(plan.exitCorridor, plan.exitBundle);
        const startPts: Point[] = exitDetour
          ? [{ x: sx, y: sy }, { x: sx, y: exitDetour.gapY }, { x: exitDetour.sideX, y: exitDetour.gapY }, { x: exitDetour.sideX, y: laneY }]
          : [{ x: sx, y: sy }, { x: sx, y: laneY }];
        const endPts: Point[] = enterDetour
          ? [{ x: enterDetour.sideX, y: laneY }, { x: enterDetour.sideX, y: enterDetour.gapY }, { x: ex, y: enterDetour.gapY }, { x: ex, y: ey }]
          : [{ x: ex, y: laneY }, { x: ex, y: ey }];
        pts = [...startPts, ...endPts];
      }
    } else {
      const exitY = laneYInCorridor(plan.exitCorridor, plan.exitBundle);
      const enterY = laneYInCorridor(plan.enterCorridor, plan.enterBundle);
      const cx = plan.channelX ?? round((sx + ex) / 2);
      const startPts: Point[] = exitDetour
        ? [{ x: sx, y: sy }, { x: sx, y: exitDetour.gapY }, { x: exitDetour.sideX, y: exitDetour.gapY }, { x: exitDetour.sideX, y: exitY }]
        : [{ x: sx, y: sy }, { x: sx, y: exitY }];
      const endPts: Point[] = enterDetour
        ? [{ x: enterDetour.sideX, y: enterY }, { x: enterDetour.sideX, y: enterDetour.gapY }, { x: ex, y: enterDetour.gapY }, { x: ex, y: ey }]
        : [{ x: ex, y: enterY }, { x: ex, y: ey }];
      pts = [...startPts, { x: cx, y: exitY }, { x: cx, y: enterY }, ...endPts];
    }

    rawPointsById.set(id, pts);
  }

  // Simplify points and collect vertical segments for jump arcs.
  const simplifiedById = new Map<string, Point[]>();
  const vertSegsById = new Map<string, { x: number; y1: number; y2: number }[]>();
  for (const [id, rawPts] of rawPointsById) {
    const clean = simplifyOrthogonal(rawPts);
    simplifiedById.set(id, clean);
    const vSegs: { x: number; y1: number; y2: number }[] = [];
    for (let i = 1; i < clean.length; i += 1) {
      if (Math.abs(clean[i].x - clean[i - 1].x) < 0.5) {
        vSegs.push({ x: clean[i].x, y1: clean[i - 1].y, y2: clean[i].y });
      }
    }
    vertSegsById.set(id, vSegs);
  }

  for (const [id, clean] of simplifiedById) {
    const otherVerts: { x: number; y1: number; y2: number }[] = [];
    for (const [oid, vSegs] of vertSegsById) {
      if (oid !== id) otherVerts.push(...vSegs);
    }
    routes.set(id, { path: buildOrthogonalPathWithJumps(clean, otherVerts), points: clean });
  }

  let width = 0;
  let height = 0;
  for (const b of placedGroups.values()) {
    width = Math.max(width, b.x + b.w + ARCH_OUTER_PAD);
    height = Math.max(height, b.y + b.h + ARCH_OUTER_PAD);
  }
  for (const b of placedNodes.values()) {
    width = Math.max(width, b.x + b.w + ARCH_OUTER_PAD);
    height = Math.max(height, b.y + b.h + ARCH_OUTER_PAD);
  }
  for (const r of routes.values()) {
    for (const p of r.points) {
      width = Math.max(width, p.x + ARCH_OUTER_PAD);
      height = Math.max(height, p.y + ARCH_OUTER_PAD);
    }
  }

  return {
    model,
    sourceModel: model === source ? undefined : source,
    layout: { width, height, nodes: placedNodes, groups: placedGroups, routes, stubs: new Map(), order },
    width,
    height,
  };
}
