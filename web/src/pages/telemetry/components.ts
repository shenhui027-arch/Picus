import type { ComponentRole, ServiceComponent } from './servicesApi';

/** A component whose liveness check failed: never folded away. */
export const componentAbnormal = (component: ServiceComponent) => component.liveness === 'down' || component.liveness === 'partial';

export const componentRoleOrder: readonly ComponentRole[] = ['application', 'middleware', 'observability', 'system'];

export interface ComponentGroups {
  /** Failed liveness, pinned on top regardless of role. */
  abnormal: ServiceComponent[];
  application: ServiceComponent[];
  middleware: ServiceComponent[];
  observability: ServiceComponent[];
  system: ServiceComponent[];
}

/** The components that match the search, grouped with failed liveness pinned on top and the rest by role; server order is kept within each. */
export function groupComponents(items: ServiceComponent[], { search = '', onlyAbnormal = false } = {}): ComponentGroups {
  const needle = search.trim().toLowerCase();
  const groups: ComponentGroups = { abnormal: [], application: [], middleware: [], observability: [], system: [] };
  for (const item of items) {
    const words = [
      item.name,
      item.environment,
      ...item.places.map(place => place.name),
      ...item.middleware.map(mw => mw.name),
      ...(item.monitors ?? []).map(mw => mw.name),
      ...(item.monitors_kind ?? []),
    ];
    if (needle && !words.some(word => word.toLowerCase().includes(needle))) continue;
    if (componentAbnormal(item)) groups.abnormal.push(item);
    else if (onlyAbnormal) continue;
    else groups[item.role].push(item);
  }
  return groups;
}

export interface NamedInstances {
  name: string;
  /** The first instance of that name, which the chip links to. */
  id: number;
  count: number;
}

/** Instances that share a name (one per machine, say) collapsed into one entry, first-seen order kept. */
export function instancesByName(list: readonly { id: number; name: string }[]): NamedInstances[] {
  const out: NamedInstances[] = [];
  for (const item of list) {
    const seen = out.find(entry => entry.name === item.name);
    if (seen) seen.count++;
    else out.push({ name: item.name, id: item.id, count: 1 });
  }
  return out;
}
