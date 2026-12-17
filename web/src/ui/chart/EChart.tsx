import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Button } from '../Button';
import { ChartSkeleton } from '../ChartSkeleton';
import { loadECharts, type EChartsCoreOption, type EChartsType } from './echartsCore';
import { prefersReducedMotion } from './theme';

export interface EChartProps {
  option: EChartsCoreOption;
  height?: number;
  className?: string;
  ariaLabel?: string;
  timeSelection?: {
    range?: [number, number];
    onSelect: (from: number, to: number) => void;
  };
}

export function EChart({
  option,
  height = 220,
  className,
  ariaLabel,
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
    const host = hostRef.current;
    const band = bandRef.current;
    if (status !== 'ready' || !chart || !host || !band || !timeSelection) return;
    const axis = { xAxisIndex: 0 };
    let drag: { id: number; start: number } | undefined;
    const position = (event: PointerEvent) => {
      const rect = host.getBoundingClientRect();
      return [(event.clientX - rect.left) * host.clientWidth / rect.width,
        (event.clientY - rect.top) * host.clientHeight / rect.height];
    };
    function paint(a: number, b: number) {
      if (!band) return;
      band.hidden = !Number.isFinite(a) || !Number.isFinite(b);
      band.style.left = Math.min(a, b) + 'px';
      band.style.width = Math.max(2, Math.abs(b - a)) + 'px';
    }
    const restore = () => {
      if (drag) return;
      const range = timeSelection.range;
      if (range) paint(chart.convertToPixel(axis, range[0]), chart.convertToPixel(axis, range[1]));
      else band.hidden = true;
    };
    const start = (e: PointerEvent) => {
      if (!e.isPrimary || e.button !== 0 || !chart.containPixel({ gridIndex: 0 }, position(e))) return;
      host.setPointerCapture(e.pointerId);
      drag = { id: e.pointerId, start: position(e)[0] };
    };
    const move = (e: PointerEvent) => {
      if (drag?.id === e.pointerId) paint(drag.start, position(e)[0]);
    };
    const finish = (e: PointerEvent) => {
      if (drag?.id !== e.pointerId) return;
      const x = drag.start;
      drag = undefined;
      restore();
      if (e.type !== 'pointerup') return;
      const a = chart.convertFromPixel(axis, x);
      const b = chart.convertFromPixel(axis, position(e)[0]);
      if (Number.isFinite(a) && Number.isFinite(b)) timeSelection.onSelect(Math.min(a, b), Math.max(a, b));
    };
    restore();
    chart.on('rendered', restore);
    host.addEventListener('pointerdown', start);
    host.addEventListener('pointermove', move);
    host.addEventListener('pointerup', finish);
    host.addEventListener('lostpointercapture', finish);
    return () => {
      if (!chart.isDisposed()) chart.off('rendered', restore);
      host.removeEventListener('pointerdown', start);
      host.removeEventListener('pointermove', move);
      host.removeEventListener('pointerup', finish);
      host.removeEventListener('lostpointercapture', finish);
    };
  }, [status, timeSelection]);

  return (
    <div
      className={className ? `relative w-full ${className}` : 'relative w-full'}
      style={{ height }}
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
      </div>}
    </div>
  );
}
