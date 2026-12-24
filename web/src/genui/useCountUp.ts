import { useEffect, useRef, useState } from 'react';
import { prefersReducedMotion } from '../ui/chart/theme';

/**
 * Lightweight count-up hook for streamed numeric figures. Uses requestAnimationFrame
 * with a smooth ease-out cubic curve, respects prefers-reduced-motion, avoids
 * re-animating unchanged targets, and stays SSR-safe.
 */
export function useCountUp(
  target: number | undefined,
  enabled: boolean,
  durationMs = 280,
): number | undefined {
  const canAnimate =
    enabled &&
    target !== undefined &&
    Number.isFinite(target) &&
    durationMs > 0 &&
    typeof window !== 'undefined' &&
    !prefersReducedMotion();

  const [display, setDisplay] = useState<number | undefined>(target);
  const currentRef = useRef<number | undefined>(target);
  const lastTargetRef = useRef<number | undefined>(canAnimate ? undefined : target);

  useEffect(() => {
    if (!canAnimate || target === undefined) {
      currentRef.current = target;
      lastTargetRef.current = target;
      setDisplay(target);
      return;
    }

    if (lastTargetRef.current === target) return;

    const from = lastTargetRef.current === undefined ? 0 : (currentRef.current ?? 0);
    lastTargetRef.current = target;

    if (from === target) {
      currentRef.current = target;
      setDisplay(target);
      return;
    }

    const start = performance.now();
    let frame = 0;

    const tick = (now: number) => {
      const progress = Math.min(1, Math.max(0, (now - start) / durationMs));
      const eased = 1 - (1 - progress) ** 3;
      const next = progress >= 1 ? target : from + (target - from) * eased;
      currentRef.current = next;
      setDisplay(next);
      if (progress < 1) {
        frame = requestAnimationFrame(tick);
      }
    };

    frame = requestAnimationFrame(tick);
    return () => cancelAnimationFrame(frame);
  }, [target, canAnimate, durationMs]);

  return canAnimate ? display : target;
}

export interface CountableReadingSpec {
  value: number;
  plusSign: boolean;
  decimals: number;
  grouped: boolean;
}

const countablePattern = /^([+-]?)(\d[\d,]*)(?:\.(\d+))?$/;

/** Extracts numeric target and formatting precision from a plain formatted reading string. */
export function parseCountableReading(reading: string): CountableReadingSpec | null {
  const trimmed = reading.trim();
  const match = countablePattern.exec(trimmed);
  if (!match) return null;
  const [, sign, intPart, fracPart] = match;
  const raw = Number(`${sign}${intPart.replaceAll(',', '')}${fracPart ? `.${fracPart}` : ''}`);
  if (!Number.isFinite(raw)) return null;
  return {
    value: raw,
    plusSign: sign === '+',
    decimals: fracPart?.length ?? 0,
    grouped: intPart.includes(','),
  };
}

/** Formats an intermediate count-up value matching the original reading's precision and grouping. */
export function formatCountedReading(value: number, spec: CountableReadingSpec): string {
  const fixed = value.toFixed(spec.decimals);
  const [intPart, fracPart] = fixed.split('.');
  const formattedInt = spec.grouped
    ? intPart.replace(/\B(?=(\d{3})+(?!\d))/g, ',')
    : intPart;
  const prefix = spec.plusSign && value >= 0 && !formattedInt.startsWith('-') ? '+' : '';
  return fracPart !== undefined ? `${prefix}${formattedInt}.${fracPart}` : `${prefix}${formattedInt}`;
}
