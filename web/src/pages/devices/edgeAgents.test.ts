import { describe, expect, it } from 'vitest';
import { ApiError } from '../../lib/api';
import type { Agent } from './api';
import {
  agentErrorText,
  canManageSingleAgent,
  groupAgentCapabilities,
  isHostFallbackActive,
  multiAgentSegments,
  normalizeRuntime,
  splitAroundPlaceholder,
} from './edgeAgents';

const makeAgent = (overrides: Partial<Agent> & Pick<Agent, 'id'>): Agent => ({
  runtime: 'host',
  status: 'online',
  hostname: 'node-01',
  edge_version: '0.1.2',
  capabilities: [],
  enrolled_at: '2026-11-26T00:00:00Z',
  last_seen_at: '2026-11-26T00:05:00Z',
  ...overrides,
});

describe('normalizeRuntime', () => {
  it('keeps host and k8s and folds anything else to unknown', () => {
    expect(normalizeRuntime('host')).toBe('host');
    expect(normalizeRuntime('k8s')).toBe('k8s');
    expect(normalizeRuntime('other')).toBe('unknown');
    expect(normalizeRuntime(undefined)).toBe('unknown');
  });
});

describe('multiAgentSegments', () => {
  it('returns empty for single-agent devices', () => {
    expect(
      multiAgentSegments({
        status: 'online',
        edge_runtimes: ['host'],
        agents: [makeAgent({ id: 1, runtime: 'host', status: 'online' })],
      }),
    ).toEqual([]);
  });

  it('returns per-agent segments with status when 2+ agents exist', () => {
    expect(
      multiAgentSegments({
        status: 'online',
        edge_runtimes: ['host', 'k8s'],
        agents: [
          makeAgent({ id: 10, runtime: 'host', status: 'offline' }),
          makeAgent({ id: 11, runtime: 'k8s', status: 'online' }),
          makeAgent({ id: 12, runtime: 'host', status: 'pending_approval' }),
        ],
      }),
    ).toEqual([
      { key: '10', runtime: 'host', status: 'offline' },
      { key: '11', runtime: 'k8s', status: 'online' },
      { key: '12', runtime: 'host', status: 'pending_approval' },
    ]);
  });

  it('falls back to edge_runtimes when agents array is empty', () => {
    expect(
      multiAgentSegments({
        status: 'offline',
        edge_runtimes: ['host', 'k8s'],
        agents: [],
      }),
    ).toEqual([
      { key: 'host-0', runtime: 'host', status: 'offline' },
      { key: 'k8s-1', runtime: 'k8s', status: 'offline' },
    ]);
  });
});

describe('groupAgentCapabilities', () => {
  it('groups capabilities into host and cluster layers in canonical order', () => {
    expect(groupAgentCapabilities(['kube', 'skill', 'host', 'containers', 'action'])).toEqual({
      host: ['host', 'action', 'skill'],
      cluster: ['containers', 'kube'],
      empty: false,
    });
  });

  it('reports empty when no capabilities are assigned', () => {
    expect(groupAgentCapabilities([])).toEqual({ host: [], cluster: [], empty: true });
    expect(groupAgentCapabilities(undefined)).toEqual({ host: [], cluster: [], empty: true });
  });
});

describe('isHostFallbackActive', () => {
  it('is true when host Edge is offline and k8s Edge is online', () => {
    expect(
      isHostFallbackActive([
        makeAgent({ id: 1, runtime: 'host', status: 'offline' }),
        makeAgent({ id: 2, runtime: 'k8s', status: 'online' }),
      ]),
    ).toBe(true);
  });

  it('is false when host is online, k8s is offline, or only one agent exists', () => {
    expect(
      isHostFallbackActive([
        makeAgent({ id: 1, runtime: 'host', status: 'online' }),
        makeAgent({ id: 2, runtime: 'k8s', status: 'online' }),
      ]),
    ).toBe(false);
    expect(
      isHostFallbackActive([
        makeAgent({ id: 1, runtime: 'host', status: 'offline' }),
        makeAgent({ id: 2, runtime: 'k8s', status: 'offline' }),
      ]),
    ).toBe(false);
    expect(
      isHostFallbackActive([
        makeAgent({ id: 1, runtime: 'host', status: 'offline' }),
        makeAgent({ id: 2, runtime: 'host', status: 'online' }),
        makeAgent({ id: 3, runtime: 'k8s', status: 'online' }),
      ]),
    ).toBe(false);
    expect(isHostFallbackActive([makeAgent({ id: 1, runtime: 'k8s', status: 'online' })])).toBe(false);
  });
});

describe('canManageSingleAgent and agentErrorText', () => {
  it('allows single-agent actions only when 2+ agents exist', () => {
    expect(canManageSingleAgent(undefined)).toBe(false);
    expect(canManageSingleAgent([])).toBe(false);
    expect(canManageSingleAgent([makeAgent({ id: 1 })])).toBe(false);
    expect(canManageSingleAgent([makeAgent({ id: 1 }), makeAgent({ id: 2 })])).toBe(true);
  });

  it('maps 409 devices.last_agent to lastAgentText and preserves other errors', () => {
    const lastAgent = 'Cannot remove the only Edge';
    expect(agentErrorText(new ApiError(409, 'raw', 'devices.last_agent'), lastAgent)).toBe(lastAgent);
    expect(agentErrorText(new ApiError(404, 'missing'), lastAgent)).toBe('missing');
    expect(agentErrorText(new Error('boom'), lastAgent)).toBe('boom');
  });

  it('splits localized templates around sentinel placeholder', () => {
    expect(splitAroundPlaceholder('一台设备 · \u0000', '\u0000')).toEqual(['一台设备 · ', '']);
    expect(splitAroundPlaceholder('One device · \u0000!', '\u0000')).toEqual(['One device · ', '!']);
    expect(splitAroundPlaceholder('plain', '\u0000')).toEqual(['plain', '']);
  });
});
