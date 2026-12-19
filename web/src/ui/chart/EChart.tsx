import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { bindRangeGesture } from '../rangeGesture';
import { Button } from '../Button';
import { ChartSkeleton, type ChartSkeletonVariant } from './ChartSkeleton';
import { loadECharts, visualMapFlags, type EChartsCoreOption, type EChartsType } from './echartsCore';
import { prefersReducedMotion } from './theme';
import { scatterBox } from './scatterBox';

type ScatterPoint = { x: string | number; y: string | number; series?: string };

function pointerPosition(host: HTMLElement, event: PointerEvent) {
  const rect = host.getBoundingClientRect();
  return [
    ((event.clientX - rect.left) * host.clientWidth) / rect.width,
    ((event.clientY - rect.top) * host.clientHeight) / rect.height,
  ];
}

export interface EChartProps {
  option: EChartsCoreOption;
  height?: number;
  className?: string;
  ariaLabel?: string;
  /** Connects crosshair/tooltip highlight across charts sharing the same group id. */
  syncGroup?: string;
  skeletonVariant?: ChartSkeletonVariant;
  onMark?: (series: number, index: number, type: string | undefined, shift: boolean) => void;
  scatterSelection?: {
    points: ScatterPoint[];
    indices: number[];
    onSelect: (rows: number[], append: boolean) => void;
  };
  timeSelection?: {
    categories?: number[];
    ranges?: [number, number][];
    range?: [number, number];
    onClear: () => void;
    onSelect: (from: number, to: number, append: boolean) => void;
  };
}

function optionModuleKey(option: EChartsCoreOption): string {
  const series = Array.isArray(option.series) ? option.series : option.series ? [option.series] : [];
  const mods = new Set<string>();
  for (const s of series) {
    if (!s) continue;
    if (s.type === 'line' || s.type === 'scatter') mods.add('trend');
    else if (s.type === 'treemap' || s.type === 'sunburst') mods.add('hierarchy');
    else if (s.type === 'radar') mods.add('radar');
    else if (s.type === 'funnel') mods.add('funnel');
    else if (typeof s.type === 'string') mods.add(s.type);
    if (s.markLine || s.markArea || s.markPoint) mods.add('marks');
  }
  if (option.tooltip) mods.add('tooltip');
  if (option.legend) mods.add('legend');
  const { hasPiecewise, hasContinuous } = visualMapFlags(option);
  if (hasPiecewise) mods.add('threshold');
  if (hasContinuous) mods.add('visualMapContinuous');
  return [...mods].sort().join(',');
}

export function EChart({
  option,
  height = 220,
  className,
  ariaLabel,
  syncGroup,
  skeletonVariant,
  onMark,
  scatterSelection,
  timeSelection,
}: EChartProps) {
  const { t } = useTranslation();
  const hostRef = useRef<HTMLDivElement | null>(null);
  const instanceRef = useRef<EChartsType | null>(null);
  const loadedModsRef = useRef<Set<string>>(new Set());
  const lastSizeRef = useRef<[number, number]>([0, 0]);
  const bandRef = useRef<HTMLDivElement>(null);
  const boxRef = useRef<HTMLDivElement>(null);
  const marksRef = useRef<HTMLDivElement>(null);
  const scatterLegend = useRef<Record<string, boolean>>({});
  const brushing = !!scatterSelection;
  const [status, setStatus] = useState<'loading' | 'ready' | 'failed'>('loading');
  const [chartGen, setChartGen] = useState(0);
  const [retry, setRetry] = useState(0);

  useEffect(() => {
    const host = hostRef.current;
    if (!host) return;
    let raf = 0;
    const observer = typeof ResizeObserver === 'function'
      ? new ResizeObserver(entries => {
          const rect = entries[0]?.contentRect ?? host.getBoundingClientRect();
          const width = Math.round(rect.width);
          const nextHeight = Math.round(rect.height);
          if (width <= 0 || nextHeight <= 0) return;
          if (lastSizeRef.current[0] === width && lastSizeRef.current[1] === nextHeight) return;
          if (raf) cancelAnimationFrame(raf);
          raf = requestAnimationFrame(() => {
            raf = 0;
            const chart = instanceRef.current;
            if (!chart || chart.isDisposed()) return;
            const liveRect = host.getBoundingClientRect();
            const w = Math.round(liveRect.width);
            const h = Math.round(liveRect.height);
            if (w <= 0 || h <= 0) return;
            if (lastSizeRef.current[0] === w && lastSizeRef.current[1] === h) return;
            lastSizeRef.current = [w, h];
            chart.resize();
          });
        })
      : null;
    observer?.observe(host);
    return () => {
      if (raf) cancelAnimationFrame(raf);
      observer?.disconnect();
      instanceRef.current?.dispose();
      instanceRef.current = null;
      loadedModsRef.current = new Set();
      lastSizeRef.current = [0, 0];
    };
  }, []);

  useEffect(() => {
    let cancelled = false;
    const requiredMods = optionModuleKey(option).split(',').filter(Boolean);
    void loadECharts(option).then(init => {
      if (cancelled || !hostRef.current) return;
      const missingMod = requiredMods.some(mod => !loadedModsRef.current.has(mod));
      let recreated = false;
      if (instanceRef.current && missingMod) {
        instanceRef.current.dispose();
        instanceRef.current = null;
        recreated = true;
      }
      const first = !instanceRef.current;
      if (first) {
        const rect = hostRef.current.getBoundingClientRect();
        lastSizeRef.current = [Math.round(rect.width), Math.round(rect.height)];
        instanceRef.current = init(hostRef.current, undefined, { renderer: 'svg' });
        loadedModsRef.current = new Set(requiredMods);
      }
      const reduced = prefersReducedMotion();
      const motion = getComputedStyle(hostRef.current);
      const duration = (name: string) => parseFloat(motion.getPropertyValue(name)) || 0;
      instanceRef.current!.setOption(
        {
          animationDuration: reduced || !first ? 0 : duration('--picus-slow'),
          animationEasing: 'cubicOut',
          animationDurationUpdate: reduced ? 0 : duration('--picus-base'),
          animationEasingUpdate: 'cubicOut',
          ...option,
          animation: !reduced && option.animation !== false,
          ...(brushing && option.legend ? { legend: { ...option.legend, selected: scatterLegend.current } } : {}),
        },
        { notMerge: true },
      );
      if (recreated) setChartGen(gen => gen + 1);
      setStatus('ready');
    }).catch(() => {
      if (cancelled) return;
      instanceRef.current?.dispose();
      instanceRef.current = null;
      loadedModsRef.current = new Set();
      lastSizeRef.current = [0, 0];
      setStatus('failed');
    });
    return () => {
      cancelled = true;
    };
  }, [option, retry, brushing]);

  useEffect(() => {
    const chart = instanceRef.current;
    if (status !== 'ready' || !chart || !syncGroup) return;
    let cancelled = false;
    let detach: (() => void) | undefined;
    void import('./echartsSync').then(({ connectChartGroup, disconnectChartGroup }) => {
      if (cancelled || chart.isDisposed()) return;
      connectChartGroup(syncGroup, chart);
      detach = () => disconnectChartGroup(syncGroup, chart);
    });
    return () => {
      cancelled = true;
      detach?.();
    };
  }, [status, chartGen, syncGroup]);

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
  }, [status, chartGen, onMark]);

  useEffect(() => {
    const chart = instanceRef.current;
    const host = hostRef.current;
    const box = boxRef.current;
    const marks = marksRef.current;
    if (status !== 'ready' || !chart || !host || !box || !marks || !scatterSelection) return;
    const { points, indices, onSelect } = scatterSelection;
    const grid = { gridIndex: 0 };
    // Project the original rows through the rendered axes. Series grouping
    // can reorder points, and a hidden series must never enter a new box.
    const project = (point: ScatterPoint) => {
      if (scatterLegend.current[point.series || 'points'] === false) return;
      const xy = chart.convertToPixel(grid, [point.x, point.y]);
      return xy?.every(Number.isFinite) ? xy : undefined;
    };
    const restore = () => {
      indices.forEach((row, i) => {
        const mark = marks.children[i];
        if (!(mark instanceof HTMLElement)) return;
        const xy = points[row] && project(points[row]);
        mark.hidden = !xy;
        if (xy) mark.style.transform = `translate(${xy[0]}px,${xy[1]}px)`;
      });
    };
    const legendChanged = (event: unknown) => {
      scatterLegend.current = (event as { selected: Record<string, boolean> }).selected;
      restore();
    };
    const detach = bindRangeGesture(host, down => {
      const start = pointerPosition(host, down);
      // Allow starting in the plot margins so a point on an axis can
      // be enclosed. A short movement still belongs to the native click.
      let dragging = false;
      return {
        move(event) {
          const bounds = scatterBox(start, pointerPosition(host, event));
          if (!dragging && Math.hypot(bounds.width, bounds.height) < 4) return false;
          dragging = true;
          box.hidden = false;
          box.style.left = bounds.left + 'px';
          box.style.top = bounds.top + 'px';
          box.style.width = bounds.width + 'px';
          box.style.height = bounds.height + 'px';
          return true;
        },
        finish(event) {
          box.hidden = true;
          if (!dragging || !event) return;
          const bounds = scatterBox(start, pointerPosition(host, event));
          const rows = points.flatMap((point, index) => bounds.contains(project(point)) ? [index] : []);
          if (rows.length) onSelect(rows, down.shiftKey);
        },
      };
    });
    restore();
    chart.on('rendered', restore);
    chart.on('legendselectchanged', legendChanged);
    return () => {
      detach();
      box.hidden = true;
      if (!chart.isDisposed()) {
        chart.off('rendered', restore);
        chart.off('legendselectchanged', legendChanged);
      }
    };
  }, [status, chartGen, scatterSelection]);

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
    const position = (event: PointerEvent) => pointerPosition(host, event);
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
  }, [status, chartGen, timeSelection]);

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
      {status === 'loading' && <ChartSkeleton height={height} variant={skeletonVariant} className="absolute inset-0" />}
      {status === 'failed' && (
        <div role="status" className="absolute inset-0 flex items-center justify-center gap-2 text-xs text-muted">
          {t('overview.states.error')}
          <Button size="sm" onClick={() => { setStatus('loading'); setRetry(n => n + 1); }}>
            {t('retry')}
          </Button>
        </div>
      )}
      <div
        ref={hostRef}
        className={timeSelection || brushing ? 'h-full w-full cursor-crosshair touch-pan-y select-none' : 'h-full w-full'}
        role="img"
        aria-label={ariaLabel}
        aria-hidden={status !== 'ready'}
      />
      {scatterSelection && <div data-export-hide="" className="pointer-events-none absolute inset-0 overflow-hidden print:hidden" aria-hidden>
        <div ref={boxRef} hidden className="absolute border border-accent-fg bg-accent-fg/15" />
        <div ref={marksRef}>
          {scatterSelection.indices.map(row => <span key={row} className="absolute -top-2 -left-2 size-4 rounded-full border-2 border-accent-fg" />)}
        </div>
      </div>}
      {timeSelection && <div data-export-hide="" className="pointer-events-none absolute inset-0 overflow-hidden print:hidden" aria-hidden>
        <div ref={bandRef} hidden className="absolute inset-y-0 border-x border-accent-fg/70 bg-accent-fg/15" />
        {timeSelection.ranges?.map(([a, b]) => <div key={a + '-' + b} hidden className="absolute inset-y-0 border-x border-accent-fg/70 bg-accent-fg/15" />)}
      </div>}
    </div>
  );
}
