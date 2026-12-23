import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { bindRangeGesture } from '../rangeGesture';
import { Button } from '../Button';
import { ChartSkeleton, type ChartSkeletonVariant } from './ChartSkeleton';
import { chartReveal, loadECharts, visualMapFlags, type EChartsCoreOption, type EChartsType } from './echartsCore';
import { prefersReducedMotion, readMotionDurations } from './theme';
import { scatterBox } from './scatterBox';

type ScatterPoint = { x: string | number; y: string | number; series?: string };

const INIT_BUDGET_PER_FRAME = 2;
const RESIZE_DEBOUNCE_MS = 100;
const LAZY_ROOT_MARGIN = '240px';
const LAZY_ROOT_MARGIN_PX = 240;

function findScrollRoot(el: HTMLElement): Element | null {
  if (typeof getComputedStyle !== 'function') return null;
  let current = el.parentElement;
  while (current) {
    const { overflowY } = getComputedStyle(current);
    if (overflowY === 'auto' || overflowY === 'scroll') return current;
    current = current.parentElement;
  }
  return null;
}

type RenderTask = { run: () => void; fail: () => void };
const renderQueue: RenderTask[] = [];
let renderFrameHandle = 0;

function scheduleFrame(cb: () => void): number {
  if (typeof requestAnimationFrame === 'function') return requestAnimationFrame(cb);
  return window.setTimeout(cb, 16);
}

function flushRenderQueue() {
  renderFrameHandle = 0;
  let count = 0;
  while (count < INIT_BUDGET_PER_FRAME && renderQueue.length > 0) {
    const task = renderQueue.shift()!;
    try {
      task.run();
    } catch {
      // The frame runs after the import promise has settled. Fail only this host.
      task.fail();
    }
    count += 1;
  }
  if (renderQueue.length > 0) {
    renderFrameHandle = scheduleFrame(flushRenderQueue);
  }
}

function enqueueChartRender(run: () => void, fail: () => void): () => void {
  const task = { run, fail };
  renderQueue.push(task);
  if (!renderFrameHandle) renderFrameHandle = scheduleFrame(flushRenderQueue);
  return () => {
    const idx = renderQueue.indexOf(task);
    if (idx !== -1) renderQueue.splice(idx, 1);
  };
}

function pointerPosition(host: HTMLElement, event: PointerEvent): [number, number] {
  const rect = host.getBoundingClientRect();
  if (rect.width <= 0 || rect.height <= 0) return [0, 0];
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
  /** Renderer backend for the interactive browser instance; defaults to canvas for faster dense charts. */
  renderer?: 'canvas' | 'svg';
  /** Connects crosshair/tooltip highlight across charts sharing the same group id. */
  syncGroup?: string;
  skeletonVariant?: ChartSkeletonVariant;
  onMark?: (series: number, index: number, type: string | undefined, shift: boolean, data?: unknown) => void;
  scatterSelection?: {
    points: ScatterPoint[];
    indices: number[];
    onClear?: () => void;
    onSelect: (rows: number[], append: boolean) => void;
  };
  timeSelection?: {
    categories?: number[];
    /** Native mark clicks handle point selection and drilldown for this chart. */
    dragOnly?: boolean;
    ranges?: [number, number][];
    /** Display-only windows from another chart. They never become a gesture anchor. */
    linkedRanges?: [number, number][];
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
  renderer = 'canvas',
  syncGroup,
  skeletonVariant,
  onMark,
  scatterSelection,
  timeSelection,
}: EChartProps) {
  const { t } = useTranslation();
  const hostRef = useRef<HTMLDivElement | null>(null);
  const instanceRef = useRef<EChartsType | null>(null);
  const rendererRef = useRef<'canvas' | 'svg'>(renderer);
  const loadedModsRef = useRef<Set<string>>(new Set());
  const lastSizeRef = useRef<[number, number]>([0, 0]);
  const bandRef = useRef<HTMLDivElement>(null);
  const boxRef = useRef<HTMLDivElement>(null);
  const marksRef = useRef<HTMLDivElement>(null);
  const scatterLegend = useRef<Record<string, boolean>>({});
  const onMarkRef = useRef(onMark);
  onMarkRef.current = onMark;
  const timeSelectionRef = useRef(timeSelection);
  timeSelectionRef.current = timeSelection;
  const restoreTimeRef = useRef<(() => void) | null>(null);
  const brushing = !!scatterSelection;
  const hasOnMark = Boolean(onMark);
  const hasTimeSelection = Boolean(timeSelection);
  const [inView, setInView] = useState(() => typeof IntersectionObserver !== 'function');
  const [status, setStatus] = useState<'loading' | 'ready' | 'failed'>('loading');
  const [chartGen, setChartGen] = useState(0);
  const [retry, setRetry] = useState(0);

  useEffect(() => {
    if (inView) return;
    const host = hostRef.current;
    if (!host || typeof IntersectionObserver !== 'function') {
      setInView(true);
      return;
    }
    const scrollRoot = findScrollRoot(host);
    const rootBounds = scrollRoot ? scrollRoot.getBoundingClientRect() : null;
    const rootTop = rootBounds ? rootBounds.top : 0;
    const rootBottom = rootBounds ? rootBounds.bottom : window.innerHeight;
    const hostBounds = host.getBoundingClientRect();
    if (hostBounds.bottom >= rootTop - LAZY_ROOT_MARGIN_PX && hostBounds.top <= rootBottom + LAZY_ROOT_MARGIN_PX) {
      setInView(true);
      return;
    }
    const observer = new IntersectionObserver(
      entries => {
        if (entries.some(entry => entry.isIntersecting)) {
          setInView(true);
          observer.disconnect();
        }
      },
      { root: scrollRoot, rootMargin: LAZY_ROOT_MARGIN },
    );
    observer.observe(host);
    return () => observer.disconnect();
  }, [inView]);

  useEffect(() => {
    const host = hostRef.current;
    if (!host) return;
    let timer: ReturnType<typeof setTimeout> | undefined;
    let pendingSize: [number, number] | null = null;
    const observer = typeof ResizeObserver === 'function'
      ? new ResizeObserver(entries => {
          const rect = entries[0]?.contentRect;
          if (!rect) return;
          const width = Math.round(rect.width);
          const nextHeight = Math.round(rect.height);
          if (timer !== undefined) clearTimeout(timer);
          if (width <= 0 || nextHeight <= 0) return;
          if (lastSizeRef.current[0] === width && lastSizeRef.current[1] === nextHeight) return;
          pendingSize = [width, nextHeight];
          timer = setTimeout(() => {
            timer = undefined;
            const size = pendingSize;
            pendingSize = null;
            const chart = instanceRef.current;
            if (!size || !chart || chart.isDisposed()) return;
            if (lastSizeRef.current[0] === size[0] && lastSizeRef.current[1] === size[1]) return;
            lastSizeRef.current = size;
            chart.resize({ width: size[0], height: size[1] });
          }, RESIZE_DEBOUNCE_MS);
        })
      : null;
    observer?.observe(host);
    return () => {
      if (timer !== undefined) clearTimeout(timer);
      observer?.disconnect();
      instanceRef.current?.dispose();
      instanceRef.current = null;
      loadedModsRef.current = new Set();
      lastSizeRef.current = [0, 0];
    };
  }, []);

  useEffect(() => {
    if (!inView) return;
    let cancelled = false;
    let cancelQueued: (() => void) | undefined;
    const fail = () => {
      if (cancelled) return;
      instanceRef.current?.dispose();
      instanceRef.current = null;
      loadedModsRef.current = new Set();
      lastSizeRef.current = [0, 0];
      setStatus('failed');
    };
    const requiredMods = optionModuleKey(option).split(',').filter(Boolean);
    void loadECharts(option).then(init => {
      if (cancelled || !hostRef.current) return;
      cancelQueued = enqueueChartRender(() => {
        if (cancelled || !hostRef.current) return;
        const missingMod = requiredMods.some(mod => !loadedModsRef.current.has(mod));
        const rendererChanged = rendererRef.current !== renderer;
        let recreated = false;
        if (instanceRef.current && (missingMod || rendererChanged)) {
          instanceRef.current.dispose();
          instanceRef.current = null;
          recreated = true;
        }
        const first = !instanceRef.current;
        if (first) {
          lastSizeRef.current = [Math.round(hostRef.current.clientWidth), Math.round(hostRef.current.clientHeight)];
          instanceRef.current = init(hostRef.current, undefined, { renderer });
          rendererRef.current = renderer;
        }
        for (const mod of requiredMods) loadedModsRef.current.add(mod);
        const reduced = prefersReducedMotion();
        const durations = readMotionDurations(hostRef.current);
        instanceRef.current!.setOption(
          {
            animationDuration: reduced || !first ? 0 : durations.slow,
            animationEasing: 'cubicOut',
            animationDurationUpdate: reduced ? 0 : durations.base,
            animationEasingUpdate: 'cubicOut',
            ...option,
            animation: !reduced && option.animation !== false,
            ...(brushing && option.legend ? { legend: { ...option.legend, selected: scatterLegend.current } } : {}),
          },
          { notMerge: true },
        );
        if (recreated) setChartGen(gen => gen + 1);
        setStatus('ready');
      }, fail);
    }).catch(fail);
    return () => {
      cancelled = true;
      cancelQueued?.();
    };
  }, [option, retry, brushing, renderer, inView]);

  useEffect(() => {
    const chart = instanceRef.current;
    if (status !== 'ready' || !chart || !syncGroup) return;
    let cancelled = false;
    let detach: (() => void) | undefined;
    void import('./echartsSync').then(({ connectChartGroup, disconnectChartGroup }) => {
      if (cancelled || chart.isDisposed()) return;
      connectChartGroup(syncGroup, chart);
      detach = () => disconnectChartGroup(syncGroup, chart);
    }).catch(() => {});
    return () => {
      cancelled = true;
      detach?.();
    };
  }, [status, chartGen, syncGroup]);

  useEffect(() => {
    const chart = instanceRef.current;
    if (status !== 'ready' || !chart || !hasOnMark) return;
    const pick = (event: {
      componentType?: string;
      seriesIndex?: number;
      dataIndex?: number;
      dataType?: string;
      data?: unknown;
      event?: { event?: Event };
    }) => {
      const cb = onMarkRef.current;
      if (!cb || event.componentType !== 'series' || event.seriesIndex == null || event.dataIndex == null) return;
      const mouse = event.event?.event;
      cb(event.seriesIndex, event.dataIndex, event.dataType, mouse instanceof MouseEvent && mouse.shiftKey, event.data);
    };
    chart.on('click', pick);
    return () => { if (!chart.isDisposed()) chart.off('click', pick); };
  }, [status, chartGen, hasOnMark]);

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
    if (status !== 'ready' || !chart || !host || !band || !hasTimeSelection) return;
    const axis = { xAxisIndex: 0 };
    const fromPixel = (x: number) => {
      const categories = timeSelectionRef.current?.categories;
      const raw = chart.convertFromPixel(axis, x);
      if (!categories) return raw;
      if (categories.length === 0) return NaN;
      if (categories.length === 1) return categories[0];
      return categories[Math.max(0, Math.min(categories.length - 1, Math.round(raw)))];
    };
    const toPixel = (ms: number) => {
      const categories = timeSelectionRef.current?.categories;
      if (!categories) return chart.convertToPixel(axis, ms);
      if (categories.length === 0) return NaN;
      let index = categories.length - 1;
      while (index > 0 && categories[index] > ms) index--;
      return chart.convertToPixel(axis, Math.max(0, index));
    };
    let dragging = false;
    const position = (event: PointerEvent) => pointerPosition(host, event);
    function paint(a: number, b: number, target = band) {
      if (!target) return;
      const valid = Number.isFinite(a) && Number.isFinite(b);
      target.hidden = !valid;
      if (!valid) return;
      target.style.left = Math.min(a, b) + 'px';
      target.style.width = Math.max(2, Math.abs(b - a)) + 'px';
    }
    const restore = () => {
      if (dragging) return;
      band.hidden = true;
      const sel = timeSelectionRef.current;
      const categories = sel?.categories;
      // Heatmap coordinates are column centres. Include both complete
      // boundary cells and recompute their width after a resize.
      const rawHalf = categories && categories.length > 1
        ? Math.abs(chart.convertToPixel(axis, 1) - chart.convertToPixel(axis, 0)) / 2
        : 0;
      const halfCell = Number.isFinite(rawHalf) ? rawHalf : 0;
      [...(sel?.ranges ?? []), ...(sel?.linkedRanges ?? [])].forEach(([from, to], i) => {
        const target = band.parentElement?.children[i + 1];
        if (target instanceof HTMLDivElement) paint(toPixel(from) - halfCell, toPixel(to) + halfCell, target);
      });
    };
    restoreTimeRef.current = restore;
    const detach = bindRangeGesture(host, e => {
      if (!chart.containPixel({ gridIndex: 0 }, position(e))) return;
      const x = position(e)[0];
      dragging = true;
      return {
        move(event) {
          const end = position(event)[0];
          if (timeSelectionRef.current?.dragOnly && Math.abs(x - end) < 3) return false;
          paint(x, end);
          return true;
        },
        finish(event) {
          dragging = false;
          restore();
          if (!event) return;
          const sel = timeSelectionRef.current;
          if (!sel) return;
          const end = position(event)[0];
          if (sel.dragOnly && Math.abs(x - end) < 3) return;
          const a = fromPixel(x);
          const b = Math.abs(x - end) < 3 ? a : fromPixel(end);
          if (Number.isFinite(a) && Number.isFinite(b)) sel.onSelect(Math.min(a, b), Math.max(a, b), e.shiftKey);
        },
      };
    });
    restore();
    chart.on('rendered', restore);
    return () => {
      restoreTimeRef.current = null;
      band.hidden = true;
      if (!chart.isDisposed()) chart.off('rendered', restore);
      detach();
    };
  }, [status, chartGen, hasTimeSelection]);

  useEffect(() => {
    restoreTimeRef.current?.();
  }, [timeSelection?.ranges, timeSelection?.linkedRanges]);

  return (
    <div
      className={className ? `relative w-full ${className}` : 'relative w-full'}
      style={{ height }}
      onContextMenu={e => {
        if (!e.altKey) return;
        const sel = timeSelectionRef.current;
        const clear = sel?.range || sel?.ranges?.length ? sel.onClear
          : scatterSelection?.indices.length ? scatterSelection.onClear : undefined;
        if (!clear) return;
        e.preventDefault();
        e.stopPropagation();
        clear();
      }}
    >
      {status === 'loading' && <div className="absolute inset-0"><ChartSkeleton height={height} variant={skeletonVariant} /></div>}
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
        data-chart-status={status}
          data-chart-reveal={status === 'ready' ? chartReveal(option) : undefined}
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
        {timeSelection.linkedRanges?.map(([a, b]) => <div key={'linked-' + a + '-' + b} data-linked hidden className="absolute inset-y-0 border-x border-dashed border-accent-fg/70 bg-accent-fg/10" />)}
      </div>}
    </div>
  );
}
