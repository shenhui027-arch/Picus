import type { ComponentRole, ServiceComponent } from './servicesApi';

type ServiceNode = { id: number; name: string; environment: string; namespace: string };

/** Component evidence has no namespace and may have no environment. Never guess between scopes. */
export function componentServiceId(component: ServiceComponent, nodes: readonly ServiceNode[]) {
  let id: number | undefined;
  for (const node of nodes) {
    if (node.name !== component.name || (component.environment && node.environment !== component.environment)) continue;
    if (id !== undefined && id !== node.id) return undefined;
    id = node.id;
  }
  return id;
}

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
    if (needle && !item.name.toLowerCase().includes(needle) && !item.environment.toLowerCase().includes(needle)
      && !item.places.some(place => place.name.toLowerCase().includes(needle))
      && !item.middleware.some(mw => mw.name.toLowerCase().includes(needle))
      && !item.monitors?.some(mw => mw.name.toLowerCase().includes(needle))
      && !item.monitors_kind?.some(kind => kind.toLowerCase().includes(needle))) continue;
    if (componentAbnormal(item)) groups.abnormal.push(item);
    else if (onlyAbnormal) continue;
    else groups[item.role].push(item);
  }
  return groups;
}

type ComponentInstance = ServiceComponent['middleware'][number] & {
  host?: string;
  address?: string;
};

export interface NamedInstances {
  name: string;
  instances: ComponentInstance[];
}

export function compareInstanceIdentity(a: ComponentInstance, b: ComponentInstance) {
  return (a.host || a.address || '').localeCompare(b.host || b.address || '')
    || (a.address ?? '').localeCompare(b.address ?? '')
    || a.id - b.id;
}

/** Group by name in first-seen order, keeping every instance and ordering members by identity. */
export function instancesByName(list: readonly ComponentInstance[]): NamedInstances[] {
  const groups = new Map<string, NamedInstances>();
  for (const item of list) {
    const group = groups.get(item.name);
    if (group) group.instances.push(item);
    else groups.set(item.name, { name: item.name, instances: [item] });
  }
  for (const group of groups.values()) group.instances.sort(compareInstanceIdentity);
  return [...groups.values()];
}
