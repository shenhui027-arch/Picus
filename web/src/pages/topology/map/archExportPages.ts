import { layoutArch, type ArchLayout } from './archLayout';
import type { ArchBlock, ArchModel } from './archModel';

function countRepresentedComponents(model: ArchModel): number {
  let count = 0;
  for (const block of model.blocks) {
    if (block.kind === 'system') {
      count += block.instances ?? block.members?.length ?? block.chips?.length ?? 0;
    } else if (block.kind === 'unit') {
      count += 1;
    }
  }
  for (const band of model.bands) {
    if (band.row === 'observability') count += band.items.filter(item => !item.summary).length;
  }
  return count;
}

/** Above 60 components: one page per system plus a system-level overview (§5.5). */
export function archExportPages(arch: ArchLayout): { title: string; arch: ArchLayout }[] {
  const model = arch.sourceModel ?? arch.model;
  const systemBlocks = model.blocks.filter(b => b.kind === 'system');
  const totalComponents = countRepresentedComponents(model);

  if (totalComponents <= 60 || systemBlocks.length <= 1) {
    return [{ title: '总览', arch }];
  }

  // Page 1: System-level overview (all systems folded without member chips).
  const expandedMembers = new Set<string>();
  const memberToSys = new Map<string, string>();
  for (const s of systemBlocks) {
    for (const mk of s.members ?? []) {
      expandedMembers.add(mk);
      memberToSys.set(mk, s.key);
    }
  }

  const overviewBlocks: ArchBlock[] = model.blocks
    .filter(b => !expandedMembers.has(b.key))
    .map(b =>
      b.kind === 'system'
        ? {
            ...b,
            members: undefined,
            chips: undefined,
            more: b.instances ?? b.members?.length ?? b.chips?.length,
          }
        : b,
    );

  const ovLinksMap = new Map<string, ArchModel['links'][number]>();
  for (const l of model.links) {
    const f = memberToSys.get(l.from) ?? l.from;
    const t = memberToSys.get(l.to) ?? l.to;
    if (f === t) continue;
    const id = `${f}>${t}`;
    const prev = ovLinksMap.get(id);
    if (!prev) {
      ovLinksMap.set(id, { ...l, from: f, to: t, via: [...l.via] });
    } else {
      ovLinksMap.set(id, {
        ...prev,
        mode: prev.mode === 'async' || l.mode === 'async' ? 'async' : 'sync',
        via: [...prev.via, ...l.via],
      });
    }
  }

  const overviewLayout = layoutArch({ ...model, blocks: overviewBlocks, links: [...ovLinksMap.values()] });

  const pages: { title: string; arch: ArchLayout }[] = [
    { title: '系统总览', arch: overviewLayout },
  ];

  // Per-system pages: isolate each system and its reachable blocks & links.
  const blockByKey = new Map(model.blocks.map(b => [b.key, b]));
  for (const sys of systemBlocks) {
    const sysId = sys.key.startsWith('system:') ? sys.key.slice('system:'.length) : sys.key;
    const seedSet = new Set<string>([sys.key, ...(sys.members ?? []), `users:${sysId}`]);
    const keep = new Set<string>(seedSet);

    // 1-hop upstream/downstream and transitive middleware -> data.
    let changed = true;
    while (changed) {
      changed = false;
      for (const l of model.links) {
        if (keep.has(l.from) && !keep.has(l.to)) {
          const tb = blockByKey.get(l.to);
          if (tb && tb.kind !== 'system' && tb.row !== 'app') {
            keep.add(l.to);
            changed = true;
          }
        }
        if (keep.has(l.to) && !keep.has(l.from)) {
          const fb = blockByKey.get(l.from);
          if (fb && (fb.row === 'access' || fb.row === 'users')) {
            keep.add(l.from);
            changed = true;
          }
        }
      }
    }

    const pageBlocks = model.blocks.filter(b => keep.has(b.key));
    const pageLinks = model.links.filter(l => keep.has(l.from) && keep.has(l.to));
    const observability = model.bands.find(band => band.row === 'observability');
    const pageHosts = new Set([
      ...pageBlocks.flatMap(b => b.hostIds),
      ...(observability?.items.flatMap(item => item.hostIds ?? []) ?? []),
    ]);
    const pageBands = model.bands
      .map(band =>
        band.row === 'infra'
          ? { ...band, items: band.items.filter(it => it.hostIds?.some(id => pageHosts.has(id))) }
          : band,
      )
      .filter(band => band.items.length > 0);

    pages.push({
      title: sys.label,
      arch: layoutArch({ ...model, blocks: pageBlocks, links: pageLinks, bands: pageBands }),
    });
  }

  return pages;
}
