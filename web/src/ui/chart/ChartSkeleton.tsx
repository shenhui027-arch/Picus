import { useTranslation } from 'react-i18next';

export type ChartSkeletonVariant = 'line' | 'bar' | 'heatmap' | 'donut' | 'radar' | 'funnel' | 'treemap';

/** Equal-height chart loading skeleton with variant silhouettes to prevent CLS. */
export function ChartSkeleton({
  height,
  className = '',
  variant = 'line',
}: {
  height: number;
  className?: string;
  variant?: ChartSkeletonVariant;
}) {
  const { t } = useTranslation();
  return (
    <div
      role="status"
      aria-label={t('loading')}
      className={`relative overflow-hidden rounded-[var(--radius-panel)] ${className}`}
      style={{ height }}
    >
      {variant === 'line' && (
        <svg aria-hidden className="absolute inset-0 h-full w-full" preserveAspectRatio="none" viewBox="0 0 100 40">
          {[8, 18, 28].map(y => (
            <line key={y} x1="0" x2="100" y1={y} y2={y} className="stroke-panel-2" strokeWidth="1" vectorEffect="non-scaling-stroke" />
          ))}
          <line x1="0" x2="100" y1="38" y2="38" className="stroke-line" strokeWidth="1" vectorEffect="non-scaling-stroke" />
          <path
            d="M0 27 C 10 24, 16 30, 26 25 S 42 16, 52 21 S 70 27, 80 18 S 94 15, 100 19"
            fill="none"
            className="chart-skeleton-line stroke-line-strong"
            strokeWidth="1.5"
            vectorEffect="non-scaling-stroke"
          />
        </svg>
      )}
      {variant === 'bar' && (
        <div aria-hidden className="flex h-full flex-col justify-between px-2 py-2">
          {[82, 66, 91, 52, 70].map((pct, i) => (
            <div key={i} className="flex items-center gap-3">
              <span className="h-2.5 w-16 shrink-0 rounded-sm bg-panel-2" />
              <span className="h-3.5 rounded-sm bg-panel-2 animate-pulse motion-reduce:animate-none" style={{ width: `${pct}%` }} />
            </div>
          ))}
        </div>
      )}
      {variant === 'heatmap' && (
        <div aria-hidden className="grid h-full grid-cols-12 grid-rows-4 gap-1 p-2">
          {Array.from({ length: 48 }, (_, i) => (
            <span
              key={i}
              className="rounded-[2px] bg-panel-2 animate-pulse motion-reduce:animate-none"
              style={{ opacity: 0.35 + ((i * 17) % 5) * 0.13 }}
            />
          ))}
        </div>
      )}
      {variant === 'donut' && (
        <div aria-hidden className="grid h-full place-items-center">
          <svg viewBox="0 0 80 80" className="h-4/5 max-h-40 w-auto">
            <circle cx="40" cy="40" r="28" fill="none" className="stroke-panel-2" strokeWidth="10" />
            <circle
              cx="40"
              cy="40"
              r="28"
              fill="none"
              className="chart-skeleton-line stroke-line-strong"
              strokeWidth="10"
              strokeDasharray="62 120"
            />
          </svg>
        </div>
      )}
      {variant === 'radar' && (
        <div aria-hidden className="grid h-full place-items-center">
          <svg viewBox="0 0 100 100" className="h-4/5 max-h-44 w-auto">
            {[40, 28, 16].map(r => (
              <polygon
                key={r}
                points={`50,${50 - r} ${50 + r * 0.95},${50 - r * 0.31} ${50 + r * 0.59},${50 + r * 0.81} ${50 - r * 0.59},${50 + r * 0.81} ${50 - r * 0.95},${50 - r * 0.31}`}
                fill="none"
                className="stroke-panel-2"
                strokeWidth="1.2"
              />
            ))}
            <polygon
              points="50,24 76,42 66,72 34,68 28,44"
              className="fill-panel-2/60 stroke-line-strong chart-skeleton-line"
              strokeWidth="1.2"
            />
          </svg>
        </div>
      )}
      {variant === 'funnel' && (
        <div aria-hidden className="flex h-full flex-col items-center justify-center gap-2 px-4 py-3">
          {[96, 76, 56, 38].map((pct, i) => (
            <span
              key={i}
              className="h-7 max-h-[20%] rounded-sm bg-panel-2 animate-pulse motion-reduce:animate-none"
              style={{ width: `${pct}%`, opacity: 0.9 - i * 0.14 }}
            />
          ))}
        </div>
      )}
      {variant === 'treemap' && (
        <div aria-hidden className="grid h-full grid-cols-12 grid-rows-6 gap-1 p-1.5">
          <span className="col-span-6 row-span-6 rounded-sm bg-panel-2 animate-pulse motion-reduce:animate-none" />
          <span className="col-span-6 row-span-3 rounded-sm bg-panel-2/85 animate-pulse motion-reduce:animate-none" />
          <span className="col-span-3 row-span-3 rounded-sm bg-panel-2/70 animate-pulse motion-reduce:animate-none" />
          <span className="col-span-3 row-span-3 rounded-sm bg-panel-2/55 animate-pulse motion-reduce:animate-none" />
        </div>
      )}
    </div>
  );
}
