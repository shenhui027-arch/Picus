import { useTranslation } from 'react-i18next';

/** A chart still loading: the frame it will draw in, with a line breathing where the data will be. */
export function ChartSkeleton({ height, className = '' }: { height: number; className?: string }) {
  const { t } = useTranslation();
  return (
    <div role="status" aria-label={t('loading')} className={`relative overflow-hidden rounded-lg ${className}`} style={{ height }}>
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
    </div>
  );
}
