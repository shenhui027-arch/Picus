import { createContext } from 'react';
import type { MapView } from './api';

export const InstanceNames = createContext<ReadonlyMap<number, string>>(new Map());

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
