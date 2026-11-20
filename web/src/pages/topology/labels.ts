import type { Tone } from '../../ui';
import type { Layer, NodeKind, NodeStatus } from './api';

/** The eight kinds, in the order the new-node form lists them. */
export const kinds: NodeKind[] = ['application', 'service', 'middleware', 'external', 'host', 'container', 'network_device', 'interface'];

export const layerOrder: Layer[] = ['application', 'service', 'workload', 'middleware', 'device', 'network'];

/** The type chips of the filter bar and the kinds each one asks the server for; the words are `chip.<key>`. */
export const typeChips = [
  { key: 'app', kinds: ['application'] },
  { key: 'svc', kinds: ['service', 'process'] },
  { key: 'kube', kinds: ['workload', 'cluster'] },
  { key: 'mw', kinds: ['middleware', 'external'] },
  { key: 'dev', kinds: ['host', 'container'] },
  { key: 'net', kinds: ['network_device', 'interface'] },
] as const satisfies readonly { key: string; kinds: readonly NodeKind[] }[];

export type TypeChip = (typeof typeChips)[number]['key'];

/** The layer each kind is drawn in. */
export const kindLayer: Record<NodeKind, Layer> = {
  application: 'application', service: 'service', workload: 'workload', container: 'device', middleware: 'middleware', external: 'middleware',
  cluster: 'middleware', host: 'device', network_device: 'network', interface: 'network', process: 'service',
};

/** The type chip of a node, coloured by its layer. */
export const layerChip: Record<Layer, string> = {
  application: 'bg-topo-app-bg text-topo-app-fg',
  service: 'bg-topo-svc-bg text-topo-svc-fg',
  workload: 'bg-topo-wl-bg text-topo-wl-fg',
  middleware: 'bg-topo-mw-bg text-topo-mw-fg',
  device: 'bg-topo-dev-bg text-topo-dev-fg',
  network: 'bg-topo-net-bg text-topo-net-fg',
};

export const statusTone: Record<NodeStatus, Tone> = { ok: 'ok', warn: 'warn', bad: 'bad', offline: 'neutral', idle: 'neutral', unknown: 'neutral' };

// Literal class names so Tailwind can see them.
export const impactStatusClass: Record<NodeStatus, string> = {
  bad: 'text-bad',
  warn: 'text-warn',
  ok: 'text-muted',
  offline: 'text-dim',
  idle: 'text-dim',
  unknown: 'text-dim',
};

/** No longer seen: disconnected, or kept as known offline. Its health is of when it was last seen. */
export const goneState = (state: string | undefined) => state === 'disconnected' || state === 'known_offline';

/** How bad a status is, for picking the worst one of a collapsed group. */
export const severity: Record<NodeStatus, number> = { bad: 3, warn: 2, offline: 1, ok: 0, idle: 0, unknown: 0 };
