import type { LucideIcon } from 'lucide-react';

/** What the workspace's command palette lists and how typing narrows it. */

export type PaletteGroup = 'snippet' | 'tab' | 'command';

export const paletteGroups: PaletteGroup[] = ['snippet', 'tab', 'command'];

export interface PaletteItem {
  id: string;
  group: PaletteGroup;
  title: string;
  /** Its own icon; without one the group's stands in. */
  icon?: LucideIcon;
  /** A snippet's command, shown under its name. */
  detail?: string;
  /** Extra words the item answers to. */
  keywords?: string;
  /** The key of its Alt+Shift shortcut, as printed. */
  shortcut?: string;
  /** Why it cannot be chosen now. */
  blocked?: string;
  /** The command matches a high-risk pattern. */
  danger?: boolean;
  run: () => void;
}

/**
 * The items every word of the query is found in (name, command or keywords, case ignored), in
 * their groups' order. Within a group, a name that starts with the query comes before a name that
 * holds it, and that before a match elsewhere; ties keep the given order.
 */
export function filterPalette<T extends Pick<PaletteItem, 'group' | 'title' | 'detail' | 'keywords'>>(items: T[], query: string): T[] {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  const ranked: { item: T; rank: number; index: number }[] = [];
  items.forEach((item, index) => {
    const title = item.title.toLowerCase();
    const all = `${title}\n${(item.detail ?? '').toLowerCase()}\n${(item.keywords ?? '').toLowerCase()}`;
    if (!words.every(word => all.includes(word))) return;
    const first = words[0];
    const rank = !first ? 0 : title.startsWith(first) ? 0 : title.includes(first) ? 1 : 2;
    ranked.push({ item, rank, index });
  });
  const groupOf = (item: T) => paletteGroups.indexOf(item.group);
  return ranked
    .sort((a, b) => groupOf(a.item) - groupOf(b.item) || a.rank - b.rank || a.index - b.index)
    .map(entry => entry.item);
}

/** The next item that can be chosen from `from` in direction `step`, wrapping; -1 when none can. */
export function stepChoice(items: Pick<PaletteItem, 'blocked'>[], from: number, step: 1 | -1): number {
  for (let moved = 1; moved <= items.length; moved++) {
    const index = (from + step * moved + items.length * moved) % items.length;
    if (!items[index].blocked) return index;
  }
  return -1;
}
