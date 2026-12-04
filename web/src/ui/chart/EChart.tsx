import { useEffect, useRef, useState } from 'react';
import type { EChartsCoreOption, EChartsType } from './echartsCore';
import { ChartSkeleton } from '../ChartSkeleton';
import { prefersReducedMotion } from './theme';

export interface EChartProps {
  option: EChartsCoreOption;
  /** Loads the Sankey series chunk on demand only when rendering a sankey chart. */
  needsSankey?: boolean;
  height?: number;
  className?: string;
  ariaLabel?: string;
}

export function EChart({
  option,
  needsSankey = false,
  height = 220,
  className,
  ariaLabel,
}: EChartProps) {
  const hostRef = useRef<HTMLDivElement | null>(null);
  const instanceRef = useRef<EChartsType | null>(null);
  const [ready, setReady] = useState(false);
  // The chart draws itself in on its first data; later options (a poll, a filter) update in place.
  const drawn = useRef(false);

  useEffect(() => {
    const el = hostRef.current;
    if (!el) return;
    let disposed = false;
    let ro: ResizeObserver | null = null;

    import('./echartsCore')
      .then(({ loadECharts }) => loadECharts(needsSankey))
      .then((initFn) => {
      if (disposed || !hostRef.current) return;
      const chart = initFn(hostRef.current, undefined, { renderer: 'svg' });
      instanceRef.current = chart;
      setReady(true);

      if (typeof ResizeObserver === 'function') {
        ro = new ResizeObserver(() => {
          chart.resize();
        });
        ro.observe(hostRef.current);
      }
    });

    return () => {
      disposed = true;
      ro?.disconnect();
      instanceRef.current?.dispose();
      instanceRef.current = null;
      setReady(false);
    };
  }, [needsSankey]);

  useEffect(() => {
    const chart = instanceRef.current;
    if (!chart || !ready) return;
    const reduced = prefersReducedMotion();
    const first = !drawn.current;
    drawn.current = true;
    chart.setOption(
      {
        animation: !reduced,
        animationDuration: reduced || !first ? 0 : 640,
        animationEasing: 'cubicOut',
        animationDurationUpdate: reduced ? 0 : 300,
        animationEasingUpdate: 'cubicOut',
        ...option,
      },
      { notMerge: true },
    );
  }, [option, ready]);

  return (
    <div
      className={className ? `relative w-full ${className}` : 'relative w-full'}
      style={{ height }}
      role="img"
      aria-label={ariaLabel}
    >
      {!ready && (
        <ChartSkeleton height={height} className="absolute inset-0" />
      )}
      <div ref={hostRef} className="h-full w-full" />
    </div>
  );
}
