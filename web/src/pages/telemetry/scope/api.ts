import { tryCatalog, type CatalogEntry } from '../../../lib/catalog';

/**
 * The service scope catalog: which metric labels and trace attributes carry a service's namespace and
 * environment, so two services of the same name are told apart. It has a single entry.
 */
export const scopeDir = 'service-scope';
export const scopeKey = '_scope';

export interface ScopeDimension {
  labels?: string[];
  attributes?: string[];
}

export interface ServiceScope {
  namespace?: ScopeDimension;
  environment?: ScopeDimension;
}

export type Dimension = 'namespace' | 'environment';
export type Kind = 'labels' | 'attributes';
export const dimensions: Dimension[] = ['namespace', 'environment'];
export const kinds: Kind[] = ['labels', 'attributes'];

/** The four lists the console adds to, each after what is below it. */
export type ScopeForm = Record<Dimension, Record<Kind, string[]>>;

const list = (v: ServiceScope | null | undefined, d: Dimension, k: Kind) => v?.[d]?.[k] ?? [];

/** What is below the console's layer: these names stay and cannot be removed. */
export const lockedNames = (entry: CatalogEntry<ServiceScope>, d: Dimension, k: Kind) => list(entry.below_value, d, k);

export function initialScopeForm(entry: CatalogEntry<ServiceScope>): ScopeForm {
  const added = (d: Dimension, k: Kind) => list(entry.ui_value as ServiceScope | null, d, k).filter(n => !lockedNames(entry, d, k).includes(n));
  return {
    namespace: { labels: added('namespace', 'labels'), attributes: added('namespace', 'attributes') },
    environment: { labels: added('environment', 'labels'), attributes: added('environment', 'attributes') },
  };
}

/** The console's layer: only the names it added, and only the lists that have any. */
export function scopeLayer(form: ScopeForm): ServiceScope {
  const out: ServiceScope = {};
  for (const d of dimensions) {
    const dim: ScopeDimension = {};
    for (const k of kinds) if (form[d][k].length) dim[k] = form[d][k];
    if (Object.keys(dim).length) out[d] = dim;
  }
  return out;
}

/** The scope in effect after saving: each list below, then what the console adds. */
export function scopeAfter(entry: CatalogEntry<ServiceScope>, form: ScopeForm): ServiceScope {
  const out: ServiceScope = {};
  for (const d of dimensions) {
    out[d] = {};
    for (const k of kinds) out[d]![k] = [...lockedNames(entry, d, k), ...form[d][k]];
  }
  return out;
}

/** A Prometheus label name; a trace attribute may also have dots. */
export const namePattern: Record<Kind, RegExp> = { labels: /^[A-Za-z_][A-Za-z0-9_]*$/, attributes: /^[A-Za-z_][A-Za-z0-9_.]*$/ };

export interface ScopeTryResult {
  source: string;
  service: string;
  window: string;
  found: boolean;
  scopes: { namespace: string; namespace_label: string; environment: string; environment_label: string }[];
  ambiguous: boolean;
  label_names: string[];
  error?: { code: string; message: string };
}

export const tryScope = (value: ServiceScope, service: string) => tryCatalog<ScopeTryResult>(scopeDir, { key: scopeKey, value, input: { service } });

/** Labels every span metric has that say nothing about where a service runs. */
export const spanMetricLabels = new Set(['__name__', 'service', 'span_name', 'span_kind', 'status_code', 'status_message', 'le', 'job', 'instance']);
