import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { bindRangeGesture } from '../rangeGesture';
import { Button } from '../Button';
import { ChartSkeleton } from '../ChartSkeleton';
import { loadECharts, type EChartsCoreOption, type EChartsType } from './echartsCore';
import { prefersReducedMotion } from './theme';

export interface EChartProps {
  option: EChartsCoreOption;
  height?: number;
  className?: string;
  ariaLabel?: string;
  onMark?: (series: number, index: number, type: string | undefined, shift: boolean) => void;
  timeSelection?: {
    categories?: number[];
    ranges?: [number, number][];
    range?: [number, number];
    onClear: () => void;
    onSelect: (from: number, to: number, append: boolean) => void;
  };
}

export function EChart({
  option,
  height = 220,
  className,
  ariaLabel,
  onMark,
  timeSelection,
}: EChartProps) {
  const { t } = useTranslation();
  const hostRef = useRef<HTMLDivElement | null>(null);
  const instanceRef = useRef<EChartsType | null>(null);
  const bandRef = useRef<HTMLDivElement>(null);
  const [status, setStatus] = useState<'loading' | 'ready' | 'failed'>('loading');
  const [retry, setRetry] = useState(0);

  useEffect(() => {
    const host = hostRef.current;
    if (!host) return;
    const observer = typeof ResizeObserver === 'function'
      ? new ResizeObserver(() => instanceRef.current?.resize())
      : null;
    observer?.observe(host);
    return () => {
      observer?.disconnect();
      instanceRef.current?.dispose();
      instanceRef.current = null;
    };
  }, []);

  useEffect(() => {
    let cancelled = false;
    void loadECharts(option).then(init => {
      if (cancelled || !hostRef.current) return;
      const first = !instanceRef.current;
      instanceRef.current ??= init(hostRef.current, undefined, { renderer: 'svg' });
      const reduced = prefersReducedMotion();
      instanceRef.current.setOption(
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
      setStatus('ready');
    }).catch(() => {
      if (cancelled) return;
      instanceRef.current?.dispose();
      instanceRef.current = null;
      setStatus('failed');
    });
    return () => {
      cancelled = true;
    };
  }, [option, retry]);

  useEffect(() => {
    const chart = instanceRef.current;
    if (status !== 'ready' || !chart || !onMark) return;
    const pick = (event: { componentType?: string; seriesIndex?: number; dataIndex?: number; dataType?: string; event?: { event?: Event } }) => {
      if (event.componentType !== 'series' || event.seriesIndex == null || event.dataIndex == null) return;
      const mouse = event.event?.event;
      onMark(event.seriesIndex, event.dataIndex, event.dataType, mouse instanceof MouseEvent && mouse.shiftKey);
    };
    chart.on('click', pick);
    return () => { if (!chart.isDisposed()) chart.off('click', pick); };
  }, [status, onMark]);

  useEffect(() => {
    const chart = instanceRef.current;
    const host = hostRef.current;
    const band = bandRef.current;
    if (status !== 'ready' || !chart || !host || !band || !timeSelection) return;
    const axis = { xAxisIndex: 0 };
    const categories = timeSelection.categories;
    const fromPixel = (x: number) => {
      const raw = chart.convertFromPixel(axis, x);
      return categories ? categories[Math.max(0, Math.min(categories.length - 1, Math.round(raw)))] : raw;
    };
    const toPixel = (ms: number) => {
      if (!categories) return chart.convertToPixel(axis, ms);
      let index = categories.length - 1;
      while (index > 0 && categories[index] > ms) index--;
      return chart.convertToPixel(axis, Math.max(0, index));
    };
    let dragging = false;
    const position = (event: PointerEvent) => {
      const rect = host.getBoundingClientRect();
      return [(event.clientX - rect.left) * host.clientWidth / rect.width,
        (event.clientY - rect.top) * host.clientHeight / rect.height];
    };
    function paint(a: number, b: number, target = band) {
      if (!target) return;
      target.hidden = !Number.isFinite(a) || !Number.isFinite(b);
      target.style.left = Math.min(a, b) + 'px';
      target.style.width = Math.max(2, Math.abs(b - a)) + 'px';
    }
    const restore = () => {
      if (dragging) return;
      band.hidden = true;
      // Heatmap coordinates are column centres. Include both complete
      // boundary cells and recompute their width after a resize.
      const halfCell = categories?.length
        ? Math.abs(chart.convertToPixel(axis, 1) - chart.convertToPixel(axis, 0)) / 2 : 0;
      timeSelection.ranges?.forEach(([from, to], i) => {
        const target = band.parentElement?.children[i + 1];
        if (target instanceof HTMLDivElement) paint(toPixel(from) - halfCell, toPixel(to) + halfCell, target);
      });
    };
    const detach = bindRangeGesture(host, e => {
      if (!chart.containPixel({ gridIndex: 0 }, position(e))) return;
      const x = position(e)[0];
      dragging = true;
      return {
        move(event) {
          paint(x, position(event)[0]);
          return true;
        },
        finish(event) {
          dragging = false;
          restore();
          if (!event) return;
          const end = position(event)[0];
          const a = fromPixel(x);
          const b = Math.abs(x - end) < 3 ? a : fromPixel(end);
          if (Number.isFinite(a) && Number.isFinite(b)) timeSelection.onSelect(Math.min(a, b), Math.max(a, b), e.shiftKey);
        },
      };
    });
    restore();
    chart.on('rendered', restore);
    return () => {
      if (!chart.isDisposed()) chart.off('rendered', restore);
      detach();
    };
  }, [status, timeSelection]);

  return (
    <div
      className={className ? `relative w-full ${className}` : 'relative w-full'}
      style={{ height }}
      onContextMenu={e => {
        if (!e.altKey || !timeSelection?.range) return;
        e.preventDefault();
        timeSelection.onClear();
      }}
    >
      {status === 'loading' && <ChartSkeleton height={height} className="absolute inset-0" />}
      {status === 'failed' && (
        <div role="status" className="absolute inset-0 flex items-center justify-center gap-2 text-xs text-muted">
          {t('overview.states.error')}
          <Button size="sm" onClick={() => { setStatus('loading'); setRetry(n => n + 1); }}>
            {t('retry')}
          </Button>
        </div>
      )}
      <div ref={hostRef} className={timeSelection ? 'h-full w-full cursor-crosshair touch-pan-y select-none' : 'h-full w-full'} role="img" aria-label={ariaLabel} aria-hidden={status !== 'ready'} />
      {timeSelection && <div className="pointer-events-none absolute inset-0 overflow-hidden" aria-hidden>
        <div ref={bandRef} hidden className="absolute inset-y-0 border-x border-accent-fg/70 bg-accent-fg/15" />
        {timeSelection.ranges?.map(([a, b]) => <div key={a + '-' + b} hidden className="absolute inset-y-0 border-x border-accent-fg/70 bg-accent-fg/15" />)}
      </div>}
    </div>
  );
}
