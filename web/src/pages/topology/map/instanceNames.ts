import { createContext } from 'react';
import type { PresenceChange } from '../api';
import type { MapView } from './api';

export const InstanceNames = createContext<ReadonlyMap<number, string>>(new Map());

/** Historical labels can be identical on several hosts. Resolve by ID, never by parsing a name. */
export function relationDisplayName(
  change: Pick<PresenceChange, 'from_id' | 'to_id' | 'name'>,
  names: ReadonlyMap<number, string>,
  endpoints?: ReadonlyMap<number, string>,
) {
  const resolve = (id: number | null) => id == null ? undefined : names.get(id) ?? endpoints?.get(id);
  const from = resolve(change.from_id);
  const to = resolve(change.to_id);
  return from && to ? `${from} → ${to}` : change.name;
}

/** A presentation copy only. The editor, queries and trace links keep the original identity. */
export function instanceNames(map: MapView) {
  const nodes = new Map<number, string>();
  const components = map.components.map(c => {
    if (!c.short_name) return c;
    if (c.node_ids.length === 1) nodes.set(c.node_ids[0], c.short_name);
    return { ...c, fullName: c.name, name: c.short_name };
  });
  return { map: { ...map, components }, nodes };
}
