import { createContext, useCallback, useContext, useMemo, useState, type ReactNode } from 'react';

export interface CrossHighlightState {
  activeEntity: string | null;
  setActiveEntity: (name: string | null) => void;
  matchesEntity: (candidate: string | undefined) => boolean;
}

export function normalizeEntityName(value: string | null | undefined): string | null {
  if (typeof value !== 'string') return null;
  const trimmed = value.trim();
  return trimmed.length > 0 ? trimmed.toLowerCase() : null;
}

const defaultCrossHighlight: CrossHighlightState = {
  activeEntity: null,
  setActiveEntity: () => {},
  matchesEntity: () => false,
};

const CrossHighlightContext = createContext<CrossHighlightState>(defaultCrossHighlight);

/**
 * Lightweight sibling-component hover/focus highlight bus.
 * Coordinates entity emphasis across cards, tables, diagrams, and charts within a surface.
 */
export function CrossHighlightProvider({ children }: { children: ReactNode }) {
  const [activeEntity, setRawActiveEntity] = useState<string | null>(null);

  const setActiveEntity = useCallback((name: string | null) => {
    const trimmed = typeof name === 'string' ? name.trim() : '';
    const next = trimmed.length > 0 ? trimmed : null;
    setRawActiveEntity(prev => (prev === next ? prev : next));
  }, []);

  const normalizedActive = useMemo(() => normalizeEntityName(activeEntity), [activeEntity]);

  const matchesEntity = useCallback(
    (candidate: string | undefined) => {
      if (!normalizedActive) return false;
      const target = normalizeEntityName(candidate);
      return target !== null && target === normalizedActive;
    },
    [normalizedActive],
  );

  const value = useMemo<CrossHighlightState>(
    () => ({ activeEntity, setActiveEntity, matchesEntity }),
    [activeEntity, setActiveEntity, matchesEntity],
  );

  return <CrossHighlightContext.Provider value={value}>{children}</CrossHighlightContext.Provider>;
}

export function useCrossHighlight(): CrossHighlightState {
  return useContext(CrossHighlightContext);
}
