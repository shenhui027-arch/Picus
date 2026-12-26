import { createContext } from 'react';
import { formatWhatIfNumber } from './format';
import { snapWhatIfValue, type WhatIfGrid } from './whatIfGrid';
import { evaluateSafeExpr } from './safeExpr';

export interface WhatIfControl {
  key: string;
  label: string;
  min: number;
  max: number;
  step?: number;
  value: number;
  unit?: string;
}

export interface WhatIfMetric {
  label: string;
  expr: string;
  unit?: string;
  max?: number;
  warnAt?: number;
  badAt?: number;
  invertTone?: boolean;
}

export interface WhatIfSummaryPair {
  kind: 'control' | 'metric';
  label: string;
  baselineDisplay: string;
  currentDisplay: string;
}

export interface WhatIfOverrideSnapshot {
  messageId?: number;
  stepId: number;
  componentId: string;
  title?: string;
  values: Record<string, number>;
  defaults: Record<string, number>;
  changed: boolean;
  summaryPairs: WhatIfSummaryPair[];
}

export interface WhatIfOverridesRegistry {
  report: (snapshot: WhatIfOverrideSnapshot) => void;
}

export const WhatIfOverridesContext = createContext<WhatIfOverridesRegistry | null>(null);

export type WhatIfTone = 'ok' | 'warn' | 'bad' | 'neutral';

export function computeWhatIfTone(
  value: number | null,
  warnAt?: number,
  badAt?: number,
  invertTone = false,
): WhatIfTone {
  if (value === null || !Number.isFinite(value)) return 'neutral';
  if (warnAt === undefined && badAt === undefined) return 'neutral';
  if (invertTone) {
    if (badAt !== undefined && value <= badAt) return 'bad';
    if (warnAt !== undefined && value <= warnAt) return 'warn';
    return 'ok';
  }
  if (badAt !== undefined && value >= badAt) return 'bad';
  if (warnAt !== undefined && value >= warnAt) return 'warn';
  return 'ok';
}

export function buildWhatIfValues(controls: readonly (WhatIfControl & WhatIfGrid)[], stored?: Record<string, number>): Record<string, number> {
  return Object.fromEntries(controls.map(c => {
    const candidate = stored?.[c.key];
    return [c.key, snapWhatIfValue(c, typeof candidate === 'number' && Number.isFinite(candidate) ? candidate : c.value)];
  }));
}

export function buildWhatIfOverrideSnapshot({
  messageId,
  stepId,
  componentId,
  title,
  controls,
  metrics,
  values,
  defaults,
}: {
  messageId?: number;
  stepId: number;
  componentId: string;
  title?: string;
  controls: readonly WhatIfControl[];
  metrics: readonly WhatIfMetric[];
  values: Record<string, number>;
  defaults: Record<string, number>;
}): WhatIfOverrideSnapshot {
  const summaryPairs: WhatIfSummaryPair[] = [];
  let changed = false;

  for (const c of controls) {
    const base = defaults[c.key];
    const current = values[c.key] ?? base;
    if (current !== base) {
      changed = true;
      summaryPairs.push({
        kind: 'control',
        label: c.label,
        baselineDisplay: formatWhatIfNumber(base, c.unit, true),
        currentDisplay: formatWhatIfNumber(current, c.unit, true),
      });
    }
  }

  if (changed) {
    for (const metric of metrics) {
      const baseVal = evaluateSafeExpr(metric.expr, defaults);
      const currVal = evaluateSafeExpr(metric.expr, values);
      const baselineDisplay = formatWhatIfNumber(baseVal, metric.unit);
      const currentDisplay = formatWhatIfNumber(currVal, metric.unit);
      if (baselineDisplay !== currentDisplay) {
        summaryPairs.push({
          kind: 'metric',
          label: metric.label,
          baselineDisplay,
          currentDisplay,
        });
      }
    }
  }

  return {
    messageId,
    stepId,
    componentId,
    title,
    values: { ...values },
    defaults: { ...defaults },
    changed,
    summaryPairs,
  };
}
