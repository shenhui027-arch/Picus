import { createContext } from 'react';
import type { MapView } from './api';

export const InstanceNames = createContext<ReadonlyMap<number, string>>(new Map());

// Prefer the machine's numeric suffix. If two hosts end alike, keep the
// complete number when possible, then use their persistent inventory IDs.
function numberedHosts(hosts: MapView['hosts']) {
  const used = new Set<string>();
  const codes = new Map<number, string>();
  const ordered = [...hosts].sort((a, b) => a.id - b.id);
  for (const host of ordered) {
    const digits = host.name.match(/(\d+)(?:\..*)?$/)?.[1];
    if (!digits || /^[\d.]+$/.test(host.name)) continue;
    const suffix = digits.slice(-2).padStart(2, '0');
    const code = used.has(suffix) ? digits : suffix;
    if (used.has(code)) continue;
    used.add(code);
    codes.set(host.id, code);
  }
  for (const host of ordered) {
    if (codes.has(host.id)) continue;
    let code = String(host.id).padStart(2, '0');
    while (used.has(code)) code = '0' + code;
    used.add(code);
    codes.set(host.id, code);
  }
  return hosts.map(host => ({ ...host, code: codes.get(host.id)! }));
}

/** Display only. Resolve against the whole snapshot before filtering by system. */
export function instanceNames(map: MapView) {
  const hosts = numberedHosts(map.hosts);
  const byId = new Map(hosts.map(host => [host.id, host]));
  const counts = new Map<string, number>();
  for (const c of map.components) counts.set(c.name, (counts.get(c.name) ?? 0) + 1);
  const nodes = new Map<number, string>();
  const labels = map.components.map(c => {
    const host = c.host_ids.length === 1 && byId.get(c.host_ids[0]);
    if (!host) return;
    const suffix = '@' + host.name;
    const [base, endpoint, ...qualifiers] = c.name.split(' · ');
    const qualified = endpoint === host.name || endpoint?.startsWith(host.name + ':');
    const stem = c.name.endsWith(suffix) ? c.name.slice(0, -suffix.length)
      : qualified && c.kind === 'middleware' ? c.family || base
      : counts.get(c.name)! > 1 ? c.name : '';
    if (!stem) return;
    let name = stem + '-' + host.code;
    if (qualifiers.length) name += ' · ' + qualifiers.join(' · ');
    return { name, port: qualified ? endpoint.slice(host.name.length) : '' };
  });
  const duplicates = new Map<string, number>();
  for (const label of labels) {
    if (label) duplicates.set(label.name, (duplicates.get(label.name) ?? 0) + 1);
  }
  const components = map.components.map((c, i) => {
    const label = labels[i];
    if (!label) return c;
    let { name } = label;
    if (counts.has(name) || duplicates.get(name)! > 1) {
      name += label.port;
      if (counts.has(name) || labels.some((other, j) => j !== i && other && other.name + other.port === name)) {
        name += ' #' + (c.node_ids[0] ?? c.key);
      }
    }
    if (c.node_ids.length === 1) nodes.set(c.node_ids[0], name);
    return { ...c, fullName: c.name, name };
  });
  return { map: { ...map, hosts, components }, nodes };
}
