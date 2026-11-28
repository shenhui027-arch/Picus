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
