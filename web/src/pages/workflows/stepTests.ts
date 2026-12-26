import { useCallback, useMemo, useState } from 'react';
import type { Definition, TestStepResponse } from './api';
import type { CachedStepTest } from './fields';
import { diffDefinitions, edgeId, outgoing } from './model';

/** A dry run consumes its ancestors' outputs. Edits and re-tests only retire the affected branch. */
export function retainedStepTests<T>(cache: Record<string, T>, before: Definition, after: Definition, rerun?: string): Record<string, T> {
  if (!Object.keys(cache).length) return cache;
  const dirty = new Set<string>();
  if (rerun) dirty.add(rerun);
  if (before !== after) {
    const diff = diffDefinitions(before, after);
    if (diff.trigger) return {};
    for (const id of diff.changed) dirty.add(id);
    for (const step of diff.removed) dirty.add(step.id);
    if (diff.edges) {
      const old = new Set(before.edges.map(edgeId));
      const next = new Set(after.edges.map(edgeId));
      for (const edge of before.edges) if (!next.has(edgeId(edge))) dirty.add(edge.to);
      for (const edge of after.edges) if (!old.has(edgeId(edge))) dirty.add(edge.to);
    }
  }
  if (!dirty.size) return cache;
  const children = outgoing(after.edges);
  // Set iteration visits newly added descendants once, including in an incomplete cyclic draft.
  for (const id of dirty) for (const child of children.get(id) ?? []) dirty.add(child);
  if (!Object.keys(cache).some(id => dirty.has(id))) return cache;
  return Object.fromEntries(Object.entries(cache).filter(([id]) => !dirty.has(id)));
}

type Tests = Record<string, CachedStepTest>;
const empty: Tests = {};

export function useStepTests(definition: Definition) {
  const [tested, setTested] = useState<{ draft: Definition; results: Tests } | null>(null);
  const testCache = useMemo(() => tested
    ? retainedStepTests(tested.results, tested.draft, definition)
    : empty, [tested, definition]);

  // Retire invalidated entries permanently, including when undo reuses the same ID.
  if (tested && testCache !== tested.results) {
    setTested(Object.keys(testCache).length ? { draft: definition, results: testCache } : null);
  }

  const handleCacheTestResult = useCallback((stepId: string, response: TestStepResponse) => {
    const result = {
      status: response.status,
      output: response.output,
      error: response.reason_code || undefined,
      schema_paths: response.schema_paths ?? [],
      duration_ms: response.duration_ms,
    };
    setTested(current => ({
      draft: definition,
      results: {
        ...retainedStepTests(current?.results ?? {}, current?.draft ?? definition, definition, stepId),
        [stepId]: result,
      },
    }));
  }, [definition]);

  return { testCache, handleCacheTestResult };
}
