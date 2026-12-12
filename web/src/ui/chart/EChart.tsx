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
}

export function EChart({
  option,
  height = 220,
  className,
  ariaLabel,
}: EChartProps) {
  const { t } = useTranslation();
  const hostRef = useRef<HTMLDivElement | null>(null);
  const instanceRef = useRef<EChartsType | null>(null);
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
      <div ref={hostRef} className="h-full w-full" role="img" aria-label={ariaLabel} aria-hidden={status !== 'ready'} />
    </div>
  );
}
