import { useQuery } from '@tanstack/react-query';
import { api } from '../../lib/api';

/** A default port of a component and what it serves (`query`, `http`, …); a hint, the node shows the port it really listens on. */
interface CatalogPort {
  port: number;
  use: string;
}

interface CatalogRole {
  role: string;
  display: string;
  subtype: string;
  ports: CatalogPort[] | null;
}

/** A key metric of a component: `$sel` takes the instance's own label matchers (see metric_labels in a node's links). */
export interface CatalogMetric {
  id: string;
  title: string;
  /** `count` is a whole number of things (connections, requests waiting) and reads without decimals. */
  unit: 'percent' | 'bytes' | 'bytes_per_second' | 'seconds' | 'number' | 'count';
  legend: string;
  /** The roles it applies to; empty for the whole family. */
  roles: string[] | null;
  query: string;
}

/** One component family of the server's catalog (`GET /topology/catalog`), built in or added on site. */
interface CatalogFamily {
  family: string;
  display: string;
  kind: 'middleware' | 'collector' | 'tool';
  /** A semantic icon key (database, cache, queue, …); icons.ts draws it. */
  icon: string;
  subtype: string;
  aliases: string[] | null;
  ports: CatalogPort[] | null;
  roles: CatalogRole[] | null;
  metrics: CatalogMetric[] | null;
  /** Skill names (server/skills/<name>) for troubleshooting it. */
  skills: string[] | null;
}

/** What one subtype reads as: its family's words and icon, and its role when it is one. */
interface CatalogEntry {
  family: CatalogFamily;
  role?: CatalogRole;
}

let index = new Map<string, CatalogEntry>();

function buildIndex(families: CatalogFamily[]): Map<string, CatalogEntry> {
  const next = new Map<string, CatalogEntry>();
  for (const family of families) {
    next.set(family.subtype, { family });
    for (const role of family.roles ?? []) next.set(role.subtype, { family, role });
  }
  return next;
}

/**
 * The catalog entry of a subtype, from the last catalog read; undefined until it has loaded, or
 * when the server does not know the subtype (a device class, a trace's generic `database`).
 */
export function catalogEntry(subtype: string): CatalogEntry | undefined {
  return index.get(subtype);
}

/**
 * The catalog, read once per session (it only changes when the server restarts with a new
 * configuration). Components that word or draw subtypes call it so they render again once it arrives;
 * while it loads or when it cannot be read, they fall back to generic words and icons.
 */
export function useCatalog() {
  return useQuery({
    queryKey: ['topology-catalog'],
    queryFn: async () => {
      const body = await api<{ families: CatalogFamily[] | null }>('/topology/catalog');
      index = buildIndex(body.families ?? []);
      return index;
    },
    staleTime: Infinity,
    gcTime: Infinity,
    retry: 1,
  });
}
