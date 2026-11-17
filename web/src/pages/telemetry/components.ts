import type { ServiceComponent } from './servicesApi';

/** A component whose liveness check failed: never folded away. */
export const componentAbnormal = (component: ServiceComponent) => component.liveness === 'down' || component.liveness === 'partial';

export interface ComponentGroups {
  /** Failed liveness, pinned on top whatever else they are. */
  abnormal: ServiceComponent[];
  /** Everything else that is more than a part of a machine's own system. */
  rest: ServiceComponent[];
  /** Known only from a machine's journal: listed last, behind one more click. */
  hostSystem: ServiceComponent[];
}

/** The components that match the search, in the three groups the page shows; the server's order is kept within each. */
export function groupComponents(items: ServiceComponent[], { search = '', onlyAbnormal = false } = {}): ComponentGroups {
  const needle = search.trim().toLowerCase();
  const groups: ComponentGroups = { abnormal: [], rest: [], hostSystem: [] };
  for (const item of items) {
    const words = [item.name, item.environment, ...item.places.map(place => place.name), ...item.middleware.map(mw => mw.name)];
    if (needle && !words.some(word => word.toLowerCase().includes(needle))) continue;
    if (componentAbnormal(item)) groups.abnormal.push(item);
    else if (onlyAbnormal) continue;
    else if (item.host_system) groups.hostSystem.push(item);
    else groups.rest.push(item);
  }
  return groups;
}
