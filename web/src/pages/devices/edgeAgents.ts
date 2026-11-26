import { ApiError } from '../../lib/api';
import { agentStatus, type Agent, type AgentCapability, type AgentStatus, type Device, type EdgeRuntime } from './api';

export const HOST_LAYER_CAPABILITIES: readonly AgentCapability[] = ['host', 'terminal', 'action', 'skill'];
export const CLUSTER_LAYER_CAPABILITIES: readonly AgentCapability[] = ['containers', 'kube'];

export interface AgentRuntimeSegment {
  key: string;
  runtime: EdgeRuntime;
  status: AgentStatus;
}

export interface CapabilityGroups {
  host: AgentCapability[];
  cluster: AgentCapability[];
  empty: boolean;
}

/** Normalizes any runtime string from the API into one of the three known UI keys. */
export function normalizeRuntime(runtime: string | undefined): EdgeRuntime {
  if (runtime === 'host' || runtime === 'k8s') return runtime;
  return 'unknown';
}

/** Returns per-Edge runtime segments with status dots when a device has 2+ Edges; empty otherwise. */
export function multiAgentSegments(device: Pick<Device, 'agents' | 'edge_runtimes' | 'status'>): AgentRuntimeSegment[] {
  const agents = device.agents ?? [];
  if (agents.length >= 2) {
    return agents.map(agent => ({
      key: String(agent.id),
      runtime: normalizeRuntime(agent.runtime),
      status: agentStatus(agent),
    }));
  }
  const runtimes = device.edge_runtimes ?? [];
  if (runtimes.length >= 2) {
    const fallbackStatus: AgentStatus = device.status === 'online' ? 'online' : 'offline';
    return runtimes.map((runtime, index) => ({
      key: `${runtime}-${index}`,
      runtime: normalizeRuntime(runtime),
      status: fallbackStatus,
    }));
  }
  return [];
}

/** Groups an Edge's capabilities into host layer and cluster layer in canonical display order. */
export function groupAgentCapabilities(capabilities: readonly AgentCapability[] | undefined): CapabilityGroups {
  const owned = new Set(capabilities ?? []);
  const host = HOST_LAYER_CAPABILITIES.filter(cap => owned.has(cap));
  const cluster = CLUSTER_LAYER_CAPABILITIES.filter(cap => owned.has(cap));
  return { host, cluster, empty: host.length === 0 && cluster.length === 0 };
}

/** True when the host Edge is offline while a Kubernetes Edge is online to cover read-only collection. */
export function isHostFallbackActive(agents: readonly Agent[] | undefined): boolean {
  if (!agents || agents.length < 2) return false;
  const hasHostOffline = agents.some(agent => agent.runtime === 'host' && agentStatus(agent) === 'offline');
  const hasHostOnline = agents.some(agent => agent.runtime === 'host' && agentStatus(agent) === 'online');
  const hasK8sOnline = agents.some(agent => agent.runtime === 'k8s' && agentStatus(agent) === 'online');
  return hasHostOffline && !hasHostOnline && hasK8sOnline;
}

/** Single-Edge actions (remove / split) are allowed only when the device has another Edge left. */
export function canManageSingleAgent(agents: readonly Agent[] | undefined): boolean {
  return (agents?.length ?? 0) > 1;
}

/** Translates 409 devices.last_agent to the localized single-Edge explanation; falls back to the error's own message. */
export function agentErrorText(error: unknown, lastAgentText: string): string {
  if (error instanceof ApiError && error.status === 409 && error.code === 'devices.last_agent') {
    return lastAgentText;
  }
  return error instanceof Error ? error.message : String(error);
}

/** Splits a translated template around a sentinel placeholder so JSX elements can sit inside it in any language order. */
export function splitAroundPlaceholder(rendered: string, sentinel: string): [string, string] {
  const index = rendered.indexOf(sentinel);
  if (index < 0) return [rendered, ''];
  return [rendered.slice(0, index), rendered.slice(index + sentinel.length)];
}
