import { useTranslation } from 'react-i18next';
import { gaugeReading } from '../../../../ui/chart/gauge';
import { usePageLabels } from '../../labels';
import type { ChartBlockData } from '../../types';

/** The thumbnail and synchronous preview share the same scale as the exported SVG. */
export function GaugeBar({ data, compact }: { data: ChartBlockData; compact?: boolean }) {
  const { t } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const { label, pct, barColor, marks } = gaugeReading(data);
  if (!label) return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  const field = data.field;
  const name = compact && field && resolveLabel(field.label_key, field.label, field.label_params);
  return (
    <div className={compact ? 'flex h-full flex-col justify-center gap-1' : 'flex flex-col gap-2 py-2'}>
      <div className="flex flex-wrap items-baseline justify-between gap-x-2 leading-tight tabular-nums">
        <span className={compact ? 'text-sm leading-none font-semibold text-fg' : 'text-xl font-semibold text-fg'}>{label}</span>
        {name && <span className="min-w-0 flex-1 truncate text-[11px] text-dim">{name}</span>}
        {marks.length > 0 && (
          <span className="text-[11px] text-dim">
            {t('chart.threshold', { value: marks.map(m => m.label).join(' / ') })}
          </span>
        )}
      </div>
      {pct !== undefined && (
        <div className={compact ? 'relative h-1.5 shrink-0 bg-line' : 'relative h-3 bg-panel-2'}>
          <div className="h-full" style={{ width: `${pct}%`, background: barColor }} />
          {marks.map(m => m.pct !== undefined && (
            <span key={m.value} aria-hidden className="absolute inset-y-0 w-px"
              style={{ left: `${m.pct}%`, background: m.color }} />
          ))}
        </div>
      )}
    </div>
  );
}
