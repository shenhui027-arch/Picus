import { useQuery } from '@tanstack/react-query';
import { useSyncExternalStore } from 'react';
import { api } from '../../../lib/api';
import type { MatchKey } from './layer';

export { added, componentLayer, familyFromProcess, genericProfile, looksLikeMainClass, matchKeys, profileLayer, prune, readOnlyMatchKeys, type MatchKey } from './layer';

/**
 * The two topology catalogs the console edits: how listening processes are recognized as
 * components (`components`), and the SNMP vendor profiles that classify network devices
 * (`snmp-profiles`). Shapes follow the server's YAML; the forms map to and from them.
 */

export const componentsDir = 'components';
export const profilesDir = 'snmp-profiles';

export interface MatchLists {
  process?: string[];
  weak_process?: string[];
  main_class?: string[];
  image?: string[];
  process_with_suffix?: string[];
}

export interface PortUse {
  port: number;
  use: string;
}

export interface ComponentRole {
  role: string;
  display?: string;
  match?: MatchLists;
  ports?: PortUse[];
  required_port?: number;
}

export interface ComponentFamily {
  family: string;
  display?: string;
  kind?: string;
  icon?: string;
  protocol_family?: string;
  traits?: string[];
  aliases?: string[];
  match?: MatchLists;
  ports?: PortUse[];
  roles?: ComponentRole[];
  [other: string]: unknown;
}

export const componentKinds = ['middleware', 'collector', 'tool', 'infra_daemon'] as const;
export const iconKeys = ['database', 'cache', 'document-db', 'queue', 'coordination', 'proxy', 'search', 'storage', 'workflow', 'monitoring', 'sentinel', 'generic'] as const;
export const traitKeys = ['proxy', 'service_entry'] as const;

/** The uses the built-in catalog gives its ports; a form offers these, plus whatever a value already has. */
export const portUses = ['client', 'http', 'https', 'rpc', 'sql', 'query', 'management', 'admin', 'api', 'rest', 'heartbeat', 'raft', 'interserver', 'broker', 'data', 'scheduler', 'shuffle', 'brpc', 'edit_log', 'mysql', 'postgresql'] as const;

// ---- try ------------------------------------------------------------------------------------------

export interface ComponentHit {
  family: string;
  role?: string;
  field: MatchKey | 'port' | 'alias' | 'label';
  value: string;
}

export interface ComponentTryInput {
  process?: string;
  main_class?: string;
  image?: string;
  ports?: number[];
  labels?: Record<string, string>;
}

export interface ComponentTryResult {
  role: 'middleware' | 'collector' | 'tool' | 'unidentified' | '';
  family: string;
  subtype: string;
  role_name: string;
  identity: 'label' | 'process' | 'image' | 'exporter' | '';
  score: number;
  hits: ComponentHit[] | null;
  others: ComponentHit[] | null;
  ambiguous: ('family' | 'role' | 'label_role')[] | null;
  ports: { port: number; use: string; declared: boolean }[] | null;
}

// ---- SNMP vendor profiles ------------------------------------------------------------------------

export interface ProfileSubtype {
  subtype?: string;
  fallback?: boolean;
  sys_descr: string[];
}

export interface ProfileTable {
  disabled?: boolean;
  columns?: Record<string, string>;
  enums?: Record<string, Record<string, string>>;
}

export interface SnmpVendorProfile {
  name: string;
  extends?: string;
  match?: { sys_object_id?: string[]; sys_descr?: string[] };
  device?: { kind?: string; subtypes?: ProfileSubtype[]; default_subtype?: string };
  tables?: Record<string, ProfileTable>;
  [other: string]: unknown;
}

/** One profile as the platform uses it now (`GET /topology/snmp-profiles`): inheritance resolved. */
export interface SnmpVendorProfileSummary {
  name: string;
  extends: string;
  host: boolean;
  kind: string;
  default_subtype: string;
  subtypes: ProfileSubtype[] | null;
  match: { sys_object_id: string[] | null; sys_descr: string[] | null };
  tables: string[] | null;
  disabled_tables: string[] | null;
}

export const deviceSubtypes = ['firewall', 'ap', 'switch', 'l3-switch', 'router'] as const;

export function useVendorProfiles() {
  return useQuery({
    queryKey: ['topology', 'vendor-profiles'],
    queryFn: () => api<{ items: SnmpVendorProfileSummary[] | null }>('/topology/vendor-profiles').then(r => r.items ?? []),
  });
}

export interface ProfileTryInput {
  sys_object_id?: string;
  sys_descr?: string;
}

export interface ProfileTryResult {
  profile: string;
  fallback: boolean;
  host: boolean;
  kind: string;
  subtype: string;
  subtype_by: 'keyword' | 'default' | 'fallback' | '';
  subtype_keyword: string;
  oid_prefix: string;
  descr_keyword: string;
  candidates: { profile: string; oid_prefix: string; descr_keyword: string }[] | null;
}

/** OID prefixes as the server takes them: dotted numbers, a leading dot allowed. */
export const oidPattern = /^\.?\d+(\.\d+)*$/;

// ---- opening the editors from elsewhere -----------------------------------------------------------

/** What opens the component editor: a family to edit, or a new one, with what to try first. */
export interface ComponentsRequest {
  family?: string;
  /** A new family, prefilled from a listener nobody recognized. */
  create?: Partial<ComponentFamily>;
  /** Signals to try at once (the node's process, image and ports). */
  probe?: ComponentTryInput;
  seq: number;
}

export interface ProfilesRequest {
  profile?: string;
  probe?: ProfileTryInput;
  seq: number;
}

function store<T>() {
  let value: T | null = null;
  const listeners = new Set<() => void>();
  return {
    set(next: T | null) { value = next; listeners.forEach(l => l()); },
    subscribe(listener: () => void) { listeners.add(listener); return () => { listeners.delete(listener); }; },
    get: () => value,
  };
}

const components = store<ComponentsRequest>();
const profiles = store<ProfilesRequest>();
let seq = 0;

export function openComponents(request: Omit<ComponentsRequest, 'seq'> = {}) {
  components.set({ ...request, seq: ++seq });
}
export const closeComponents = () => components.set(null);
export function useComponentsRequest() {
  return useSyncExternalStore(components.subscribe, components.get);
}

export function openProfiles(request: Omit<ProfilesRequest, 'seq'> = {}) {
  profiles.set({ ...request, seq: ++seq });
}
export const closeProfiles = () => profiles.set(null);
export function useProfilesRequest() {
  return useSyncExternalStore(profiles.subscribe, profiles.get);
}

