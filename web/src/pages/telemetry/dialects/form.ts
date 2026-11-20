import type { CatalogEntry } from '../../../lib/catalog';
import type { Capability, Dialect, DialectSeries } from './api';

/**
 * The part of a dialect a site may change, as the form holds it. Everything else (object, labels,
 * which capabilities exist) is fixed by the server for an existing dialect.
 */
export interface DialectForm {
  prefix: string;
  /** Series this console added; the ones below it are locked. */
  added: DialectSeries[];
  /** Capability id → query and required metrics. */
  queries: Record<string, string>;
  requires: Record<string, string[]>;
}

const sameSet = (a: string[] = [], b: string[] = []) => a.length === b.length && a.every(x => b.includes(x));

export function initialForm(entry: CatalogEntry<Dialect>): DialectForm {
  const effective = entry.effective!;
  const ui = entry.ui_value as Partial<Dialect> | null;
  return {
    prefix: effective.metric_prefix ?? '',
    added: ui?.series ?? [],
    queries: Object.fromEntries((effective.capabilities ?? []).map(c => [c.id, c.query])),
    requires: Object.fromEntries((effective.capabilities ?? []).map(c => [c.id, c.requires ?? []])),
  };
}

/** What is below the console's layer; a dialect only the console has would have nothing, which an existing dialect never is. */
const below = (entry: CatalogEntry<Dialect>) => entry.below_value ?? entry.effective!;

/** The capability changes in the console's layer, in the order of the dialect: the order the server reports issues by. */
function capabilityPatches(entry: CatalogEntry<Dialect>, form: DialectForm): Partial<Capability>[] {
  return (below(entry).capabilities ?? []).flatMap(c => {
    const patch: Partial<Capability> = { id: c.id };
    const query = form.queries[c.id] ?? c.query;
    if (query !== c.query) patch.query = query;
    const requires = form.requires[c.id] ?? c.requires ?? [];
    if (!sameSet(requires, c.requires)) patch.requires = requires;
    return Object.keys(patch).length > 1 ? [patch] : [];
  });
}

/** The console's layer to save: only what differs from below, keyed by the dialect name. */
export function uiLayer(entry: CatalogEntry<Dialect>, form: DialectForm): Partial<Dialect> {
  const base = below(entry);
  const value: Partial<Dialect> = { dialect: entry.key };
  if (form.prefix !== (base.metric_prefix ?? '')) value.metric_prefix = form.prefix;
  if (form.added.length) value.series = form.added;
  const caps = capabilityPatches(entry, form);
  if (caps.length) value.capabilities = caps as Capability[];
  return value;
}

/** The dialect as it will be in effect after saving, for the "what will change" preview. */
export function afterValue(entry: CatalogEntry<Dialect>, form: DialectForm): Dialect {
  const base = below(entry);
  return {
    ...base,
    metric_prefix: form.prefix || base.metric_prefix,
    series: [...base.series, ...form.added],
    capabilities: (base.capabilities ?? []).map(c => ({ ...c, query: form.queries[c.id] ?? c.query, requires: form.requires[c.id] ?? c.requires })),
  };
}

/** The form path a capability's field has in the console's layer, where the server reports a problem with it. */
export function capabilityPath(entry: CatalogEntry<Dialect>, form: DialectForm, id: string, field: 'query' | 'requires'): string | null {
  const n = capabilityPatches(entry, form).findIndex(c => c.id === id);
  return n < 0 ? null : `capabilities[${n}].${field}`;
}

export const isDirty = (entry: CatalogEntry<Dialect>, form: DialectForm) => JSON.stringify(uiLayer(entry, form)) !== JSON.stringify(uiLayer(entry, initialForm(entry)));

/** A metric name as Prometheus allows it. */
export const metricNamePattern = /^[A-Za-z_:][A-Za-z0-9_:]*$/;

/** A prefix is valid when a metric name may start with it. */
export const validPrefix = (prefix: string) => prefix === '' || metricNamePattern.test(`${prefix}m`);

/**
 * The placeholders a capability query may use. A panel query may pick its object (`$sel`), take the
 * intervals and the roles' labels; a root-cause query gets only its window and the constants, since it
 * runs across every host. The grouping placeholder is there when the capability groups.
 */
export function placeholders(dialect: Dialect, capability: Pick<Capability, 'use' | 'group_by' | 'group_by_if_present' | 'group_by_if_role'>): { token: string; kind: 'filled' | 'role' | 'matchers' | 'var' }[] {
  const rca = capability.use === 'rca';
  const grouped = !!(capability.group_by?.length || capability.group_by_if_present?.length || capability.group_by_if_role?.length);
  const roles = rca ? [] : Object.entries(dialect.labels ?? {});
  return [
    // Written without the dollar: the server's placeholder test reads quoted tokens as ones the console fills in.
    ...[...(rca ? ['window'] : ['sel', '__rate_interval', '__interval']), ...(grouped ? ['by'] : [])].map(name => ({ token: `$${name}`, kind: 'filled' as const })),
    ...roles.map(([role]) => ({ token: `$${role}`, kind: 'role' as const })),
    ...roles.filter(([, r]) => r.matchers && Object.keys(r.matchers).length).map(([role]) => ({ token: `$${role}_matchers`, kind: 'matchers' as const })),
    ...Object.keys(dialect.vars ?? {}).map(name => ({ token: `$${name}`, kind: 'var' as const })),
  ];
}

const tokenPattern = /\$[A-Za-z_][A-Za-z0-9_]*/g;

/** The placeholder-like words in a query that are not placeholders it may use. */
export function unknownTokens(query: string, allowed: string[]): string[] {
  return [...new Set(query.match(tokenPattern) ?? [])].filter(token => !allowed.includes(token));
}

/**
 * The first syntax problem a reader can fix at once: an unclosed quote or bracket, or a closing one
 * with nothing to close. The server parses the query in full on validation; this one answers per keystroke.
 */
export function bracketProblem(query: string): { kind: 'unclosed' | 'unexpected'; char: string; at: number } | null {
  const pairs: Record<string, string> = { ')': '(', ']': '[', '}': '{' };
  const stack: { char: string; at: number }[] = [];
  for (let i = 0; i < query.length; i++) {
    const ch = query[i];
    if (ch === '"' || ch === "'" || ch === '`') {
      const start = i;
      for (i++; i < query.length && query[i] !== ch; i++) if (query[i] === '\\' && ch !== '`') i++;
      if (i >= query.length) return { kind: 'unclosed', char: ch, at: start };
      continue;
    }
    if (ch === '#') {
      while (i < query.length && query[i] !== '\n') i++;
      continue;
    }
    if (ch === '(' || ch === '[' || ch === '{') stack.push({ char: ch, at: i });
    else if (ch in pairs) {
      if (stack[stack.length - 1]?.char !== pairs[ch]) return { kind: 'unexpected', char: ch, at: i };
      stack.pop();
    }
  }
  const open = stack.pop();
  return open ? { kind: 'unclosed', char: open.char, at: open.at } : null;
}
