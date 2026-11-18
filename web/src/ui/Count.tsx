import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../lib/format';
import { cx } from './cx';

const reducedMotion = () => window.matchMedia('(prefers-reduced-motion: reduce)').matches;

/** A little longer than `--motion-slow`: the eye has to follow the digits, not just notice a change. */
function duration(): number {
  return (parseFloat(getComputedStyle(document.documentElement).getPropertyValue('--motion-slow')) || 320) * 1.25;
}

/**
 * A number that eases to its new value when a refresh changes it. The first value is shown as is
 * (a figure that counts up from zero on every page load reads as decoration), and with reduced
 * motion every change lands at once. A change mid-flight carries on from the figure on screen.
 */
export function Count({ value, className }: { value: number; className?: string }) {
  useTranslation();
  const [shown, setShown] = useState(value);
  const current = useRef(value);

  useEffect(() => {
    const from = current.current;
    if (from === value) return;
    if (reducedMotion()) {
      current.current = value;
      setShown(value);
      return;
    }
    const start = performance.now();
    const span = duration();
    let frame = 0;
    const step = (now: number) => {
      const progress = Math.min(1, (now - start) / span);
      const eased = 1 - (1 - progress) ** 3;
      current.current = from + (value - from) * eased;
      setShown(current.current);
      if (progress < 1) frame = requestAnimationFrame(step);
    };
    frame = requestAnimationFrame(step);
    return () => cancelAnimationFrame(frame);
  }, [value]);

  return <span className={cx('tabular-nums', className)}>{formatNumber(Math.round(shown))}</span>;
}
