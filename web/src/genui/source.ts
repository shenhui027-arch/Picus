import { createContext, useContext } from 'react';

export const SourceContext = createContext<{
  stepId: number;
  operations?: Record<string, unknown>;
  bindings?: Record<string, unknown>;
  rankings?: Record<string, unknown>;
  originals: ReadonlyMap<string, string>;
} | null>(null);

/** Renderer-safe ids only exist in this tab. References always use the saved component id. */
export function useSource(componentId: string) {
  const ctx = useContext(SourceContext);
  if (!ctx || !Number.isSafeInteger(ctx.stepId) || ctx.stepId <= 0 || !componentId) return;
  return { step_id: ctx.stepId, component_id: ctx.originals.get(componentId) ?? componentId };
}
