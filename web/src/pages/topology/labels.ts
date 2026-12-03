import type { Tone } from '../../ui';
import type { Layer, NodeKind, NodeStatus } from './api';
import { layerTierTone, type TierTone } from './map/visual';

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

// Literal class names so Tailwind can see them.
const tierChipClass: Record<TierTone, string> = {
  access: 'bg-topo-tier-access-soft text-topo-tier-access-fg',
  app: 'bg-topo-tier-app-soft text-topo-tier-app-fg',
  mw: 'bg-topo-tier-mw-soft text-topo-tier-mw-fg',
  data: 'bg-topo-tier-data-soft text-topo-tier-data-fg',
  neutral: 'bg-topo-tier-neutral-soft text-topo-tier-neutral-fg',
};

/** The type chip of a node, coloured by its tier tone. */
export const layerChip: Record<Layer, string> = {
  application: tierChipClass[layerTierTone('application')],
  service: tierChipClass[layerTierTone('service')],
  workload: tierChipClass[layerTierTone('workload')],
  middleware: tierChipClass[layerTierTone('middleware')],
  device: tierChipClass[layerTierTone('device')],
  network: tierChipClass[layerTierTone('network')],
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

/**
 * The i18n key naming a node's status. An idle service whose recent samples are missing is not
 * known to be without traffic, so it reads as traffic unknown.
 */
export function statusLabelKey(node: { status: NodeStatus; reason?: { code: string } | null }): 'reason.traffic_unknown' | `status.${NodeStatus}` {
  return node.status === 'idle' && node.reason?.code === 'traffic_unknown' ? 'reason.traffic_unknown' : `status.${node.status}`;
}

/** No longer seen: disconnected, or kept as known offline. Its health is of when it was last seen. */
export const goneState = (state: string | undefined) => state === 'disconnected' || state === 'known_offline';

/** How bad a status is, for picking the worst one of a collapsed group. */
export const severity: Record<NodeStatus, number> = { bad: 3, warn: 2, offline: 1, ok: 0, idle: 0, unknown: 0 };
