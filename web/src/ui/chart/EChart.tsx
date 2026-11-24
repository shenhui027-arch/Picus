import { useEffect, useRef, useState } from 'react';
import type { EChartsCoreOption, EChartsType } from './echartsCore';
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
    chart.setOption(
      {
        animation: !reduced,
        animationDuration: reduced ? 0 : 240,
        animationDurationUpdate: reduced ? 0 : 180,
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
        <div
          aria-hidden="true"
          className="ui-skeleton absolute inset-0 rounded-md"
        />
      )}
      <div ref={hostRef} className="h-full w-full" />
    </div>
  );
}
