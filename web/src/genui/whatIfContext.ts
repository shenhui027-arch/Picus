import { createContext } from 'react';
import { reportUnit } from './format';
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

export function defaultControlStep(min: number, max: number, step?: number): number {
  if (typeof step === 'number' && Number.isFinite(step) && step > 0) return step;
  const span = max - min;
  if (span >= 10 && Number.isInteger(min) && Number.isInteger(max)) return 1;
  const auto = Number((span / 100).toPrecision(2));
  return auto > 0 ? auto : 0.01;
}

export function formatWhatIfNumber(value: number | null, unit?: string): string {
  if (value === null || !Number.isFinite(value)) return '—';
  const normalized = Object.is(value, -0) ? 0 : value;
  const abs = Math.abs(normalized);
  const formatted = Number.isInteger(normalized)
    ? String(normalized)
    : abs >= 100
      ? normalized.toFixed(1).replace(/\.0$/, '')
      : normalized.toFixed(2).replace(/\.?0+$/, '');
  const suffix = reportUnit(unit, false) ?? '';
  if (!suffix) return formatted;
  return suffix === '%' ? `${formatted}%` : `${formatted} ${suffix}`;
}

export function buildWhatIfDefaults(controls: readonly WhatIfControl[]): Record<string, number> {
  const map: Record<string, number> = {};
  for (const c of controls) {
    map[c.key] = Math.max(c.min, Math.min(c.max, c.value));
  }
  return map;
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
    const base = defaults[c.key] ?? Math.max(c.min, Math.min(c.max, c.value));
    const current = values[c.key] ?? base;
    if (Math.abs(current - base) > 1e-9) {
      changed = true;
      summaryPairs.push({
        kind: 'control',
        label: c.label,
        baselineDisplay: formatWhatIfNumber(base, c.unit),
        currentDisplay: formatWhatIfNumber(current, c.unit),
      });
    }
  }

  if (changed) {
    for (const metric of metrics) {
      const baseVal = evaluateSafeExpr(metric.expr, defaults);
      const currVal = evaluateSafeExpr(metric.expr, values);
      const differs =
        (baseVal === null) !== (currVal === null)
        || (baseVal !== null && currVal !== null && Math.abs(baseVal - currVal) > 1e-9);
      if (differs) {
        summaryPairs.push({
          kind: 'metric',
          label: metric.label,
          baselineDisplay: formatWhatIfNumber(baseVal, metric.unit),
          currentDisplay: formatWhatIfNumber(currVal, metric.unit),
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
