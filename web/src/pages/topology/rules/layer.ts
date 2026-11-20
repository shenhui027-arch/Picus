import type { ComponentFamily, ComponentRole, MatchLists, PortUse, ProfileSubtype, ProfileTable, SnmpVendorProfile } from './api';

/**
 * The console's layer of an entry, worked out from the form: only what it adds to or changes over
 * the layers below. Pure functions, kept apart from the API client so they test on their own.
 */

/** The match lists a form edits, in the order it shows them. */
export const matchKeys = ['process', 'main_class', 'image'] as const;
/** Lists the console shows but does not add to: only server files write them. */
export const readOnlyMatchKeys = ['weak_process', 'process_with_suffix'] as const;
export type MatchKey = (typeof matchKeys)[number] | (typeof readOnlyMatchKeys)[number];
export const genericProfile = 'generic';

const asList = (v: unknown): string[] => (Array.isArray(v) ? v.filter((x): x is string => typeof x === 'string') : []);
const lower = (s: string) => s.toLowerCase();

/** What `next` adds to `below`, compared the way the server dedupes (case-insensitive by default). */
export function added(next: string[] | undefined, below: string[] | undefined, key: (s: string) => string = lower): string[] {
  const have = new Set(asList(below).map(key));
  return asList(next).filter(v => !have.has(key(v)));
}

function addedPorts(next: PortUse[] | undefined, below: PortUse[] | undefined): PortUse[] {
  const have = new Set((below ?? []).map(p => p.port));
  return (next ?? []).filter(p => !have.has(p.port)).map(p => (p.use ? p : { port: p.port, use: '' }));
}

function matchLayer(next: MatchLists | undefined, below: MatchLists | undefined): MatchLists | undefined {
  const out: MatchLists = {};
  for (const key of [...matchKeys, ...readOnlyMatchKeys]) {
    const extra = added(next?.[key], below?.[key]);
    if (extra.length) out[key] = extra;
  }
  return Object.keys(out).length ? out : undefined;
}

const roleKey = (r: ComponentRole) => r.role.toLowerCase();

/**
 * The console's layer for a component family: only what the form adds to or changes over the layers
 * below, so a server file keeps governing everything else. Fields the form does not edit (aliases,
 * samples, metrics…) keep whatever the console layer already had.
 */
export function componentLayer(form: ComponentFamily, below: ComponentFamily | null, current: Partial<ComponentFamily> | null): ComponentFamily {
  if (!below) return prune({ ...current, ...form });
  const out: ComponentFamily = { ...(current ?? {}), family: form.family };
  for (const key of ['display', 'icon', 'traits', 'match', 'ports', 'roles', 'kind', 'protocol_family'] as const) delete out[key];
  if (form.display && form.display !== below.display) out.display = form.display;
  if (form.icon && form.icon !== below.icon) out.icon = form.icon;
  const traits = added(form.traits, below.traits, s => s);
  if (traits.length) out.traits = traits;
  const match = matchLayer(form.match, below.match);
  if (match) out.match = match;
  const ports = addedPorts(form.ports, below.ports);
  if (ports.length) out.ports = ports;
  const roles: ComponentRole[] = [];
  for (const role of form.roles ?? []) {
    const old = (below.roles ?? []).find(r => roleKey(r) === roleKey(role));
    if (!old) { roles.push(prune(role)); continue; }
    const patch: ComponentRole = { role: old.role };
    if (role.display && role.display !== (old.display ?? '')) patch.display = role.display;
    const m = matchLayer(role.match, old.match);
    if (m) patch.match = m;
    const p = addedPorts(role.ports, old.ports);
    if (p.length) patch.ports = p;
    if (Object.keys(patch).length > 1) roles.push(patch);
  }
  if (roles.length) out.roles = roles;
  return prune(out);
}

/** Drops empty lists, empty strings and empty objects, so the YAML carries only what was set. */
export function prune<T>(value: T): T {
  if (Array.isArray(value)) return value.map(prune) as T;
  if (value && typeof value === 'object') {
    const out: Record<string, unknown> = {};
    for (const [k, v] of Object.entries(value as Record<string, unknown>)) {
      const p = prune(v);
      if (p === undefined || p === null || p === '' || (Array.isArray(p) && p.length === 0) || (typeof p === 'object' && !Array.isArray(p) && Object.keys(p as object).length === 0)) continue;
      out[k] = p;
    }
    return out as T;
  }
  return value;
}

/**
 * The console's layer for a vendor profile, by the same rule: match lists and subtype keywords as
 * additions, kind / default subtype / parent when changed, tables column by column and enum value
 * by enum value, and a table switched off.
 */
export function profileLayer(form: SnmpVendorProfile, below: SnmpVendorProfile | null, current: Partial<SnmpVendorProfile> | null): SnmpVendorProfile {
  if (!below) return prune({ ...current, ...form });
  const same = (s: string) => s;
  const out: SnmpVendorProfile = { ...(current ?? {}), name: form.name };
  for (const key of ['extends', 'match', 'device', 'tables'] as const) delete out[key];
  if (form.extends && form.extends !== (below.extends || genericProfile)) out.extends = form.extends;
  const oid = added(form.match?.sys_object_id, below.match?.sys_object_id, same);
  const descr = added(form.match?.sys_descr, below.match?.sys_descr, same);
  if (oid.length || descr.length) out.match = prune({ sys_object_id: oid, sys_descr: descr });
  const device: NonNullable<SnmpVendorProfile['device']> = {};
  if (form.device?.kind && form.device.kind !== (below.device?.kind ?? '')) device.kind = form.device.kind;
  if (form.device?.default_subtype && form.device.default_subtype !== (below.device?.default_subtype ?? '')) device.default_subtype = form.device.default_subtype;
  const subtypes: ProfileSubtype[] = [];
  for (const rule of form.device?.subtypes ?? []) {
    const old = (below.device?.subtypes ?? []).find(s => (s.subtype ?? '') === (rule.subtype ?? '') && !!s.fallback === !!rule.fallback);
    const words = old ? added(rule.sys_descr, old.sys_descr, same) : rule.sys_descr;
    if (words.length) subtypes.push(prune({ subtype: rule.subtype, fallback: rule.fallback, sys_descr: words }));
  }
  if (subtypes.length) device.subtypes = subtypes;
  if (Object.keys(device).length) out.device = device;
  const tables: Record<string, ProfileTable> = {};
  for (const [name, table] of Object.entries(form.tables ?? {})) {
    const old = below.tables?.[name] ?? {};
    const patch: ProfileTable = {};
    if (table.disabled && !old.disabled) patch.disabled = true;
    const columns = Object.fromEntries(Object.entries(table.columns ?? {}).filter(([c, oid]) => oid && oid !== old.columns?.[c]));
    if (Object.keys(columns).length) patch.columns = columns;
    const enums: Record<string, Record<string, string>> = {};
    for (const [e, values] of Object.entries(table.enums ?? {})) {
      const changed = Object.fromEntries(Object.entries(values).filter(([v, n]) => n && n !== old.enums?.[e]?.[v]));
      if (Object.keys(changed).length) enums[e] = changed;
    }
    if (Object.keys(enums).length) patch.enums = enums;
    if (Object.keys(patch).length) tables[name] = patch;
  }
  if (Object.keys(tables).length) out.tables = tables;
  return prune(out);
}

/** A family name from a process name: lower case letters, digits and hyphens. */
export function familyFromProcess(process: string): string {
  const base = process.split(/[\\/]/).pop() ?? process;
  const name = base.replace(/\.(jar|exe)$/i, '').split('.').pop() ?? base;
  return name.toLowerCase().replace(/[^a-z0-9]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 40) || 'component';
}

/** A JVM main class (`org.acme.Server`) or a jar: discovery reports these in place of the process name. */
export function looksLikeMainClass(process: string): boolean {
  return /\.jar$/i.test(process) || /^[a-z_$][\w$]*(\.[\w$]+)+$/i.test(process);
}
