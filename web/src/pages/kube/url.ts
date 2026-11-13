import { useMemo } from 'react';
import { useLocation, useNavigate, useSearchParams } from 'react-router';

/** What the drawer shows; it lives in the URL (?pod=ns/name, ?workload=Kind/ns/name, ...) so it can be shared and closed with Back. */
export type Subject =
  | { type: 'node'; name: string }
  | { type: 'workload'; kind: string; namespace: string; name: string }
  | { type: 'pod'; namespace: string; name: string }
  | { type: 'service'; namespace: string; name: string }
  | { type: 'ingress'; namespace: string; name: string };

const drawerParams = ['node', 'workload', 'pod', 'service', 'ingress'] as const;

/** Splits "a/b" (or "a/b/c") at the first slashes; Kubernetes names never contain one, so the rest is the name. */
function parts(value: string, count: number): string[] | null {
  const pieces = value.split('/');
  if (pieces.length < count || pieces.some(piece => piece === '')) return null;
  return [...pieces.slice(0, count - 1), pieces.slice(count - 1).join('/')];
}

export function readSubject(params: URLSearchParams): Subject | null {
  for (const type of drawerParams) {
    const value = params.get(type);
    if (!value) continue;
    if (type === 'node') return { type, name: value };
    if (type === 'workload') {
      const p = parts(value, 3);
      if (p) return { type, kind: p[0], namespace: p[1], name: p[2] };
      continue;
    }
    const p = parts(value, 2);
    if (p) return { type, namespace: p[0], name: p[1] };
  }
  return null;
}

export function subjectValue(subject: Subject): string {
  switch (subject.type) {
    case 'node': return subject.name;
    case 'workload': return `${subject.kind}/${subject.namespace}/${subject.name}`;
    default: return `${subject.namespace}/${subject.name}`;
  }
}

export const sameSubject = (a: Subject | null, b: Subject | null) => !!a && !!b && a.type === b.type && subjectValue(a) === subjectValue(b);

/** The workload kinds an event or an owner may name that have a drawer of their own. */
const workloadKinds = new Set(['Deployment', 'StatefulSet', 'DaemonSet', 'Job', 'CronJob']);

/** The drawer subject for an object an event or a pod's owner names, when there is one. */
export function subjectOf(kind: string, namespace: string, name: string): Subject | null {
  if (kind === 'Pod') return { type: 'pod', namespace, name };
  if (kind === 'Node') return { type: 'node', name };
  if (kind === 'Service') return { type: 'service', namespace, name };
  if (kind === 'Ingress') return { type: 'ingress', namespace, name };
  if (workloadKinds.has(kind)) return { type: 'workload', kind, namespace, name };
  return null;
}

/**
 * The drawer in the URL. Opening pushes a history entry (Back closes it, or returns to the drawer it
 * was opened from); closing steps back over every entry the drawer pushed, so the history stays as it
 * was before. A drawer that came in with a shared link closes in place.
 */
export function useDrawer() {
  const [params, setParams] = useSearchParams();
  const navigate = useNavigate();
  const location = useLocation();
  const depth = (location.state as { kubeDrawer?: number } | null)?.kubeDrawer ?? 0;
  // The same object while the URL stays the same, so it can be kept and compared.
  const subject = useMemo(() => readSubject(params), [params]);

  const open = (next: Subject) => {
    if (sameSubject(subject, next)) return;
    const search = new URLSearchParams(params);
    for (const key of drawerParams) search.delete(key);
    search.set(next.type, subjectValue(next));
    setParams(search, { state: { kubeDrawer: subject ? depth + 1 : 1 } });
  };
  const close = () => {
    if (depth > 0) {
      navigate(-depth);
      return;
    }
    const search = new URLSearchParams(params);
    for (const key of drawerParams) search.delete(key);
    setParams(search, { replace: true });
  };
  return { subject, open, close, canGoBack: depth > 1, back: () => navigate(-1) };
}

/** The list filters of the current tab, in the URL; a change goes back to the first page and replaces the history entry. */
export function useFilters() {
  const [params, setParams] = useSearchParams();
  // A filter change keeps the drawer's place in the history (see useDrawer).
  const state: unknown = useLocation().state;
  const get = (key: string) => params.get(key) ?? '';
  const set = (changes: Record<string, string>) => {
    setParams(previous => {
      const next = new URLSearchParams(previous);
      for (const [key, value] of Object.entries(changes)) {
        if (value === '') next.delete(key);
        else next.set(key, value);
      }
      if (!('page' in changes)) next.delete('page');
      return next;
    }, { replace: true, state });
  };
  const page = Math.max(1, Number(params.get('page')) || 1);
  return { get, set, page, namespace: get('namespace') };
}
