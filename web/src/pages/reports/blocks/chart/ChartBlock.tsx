import { BarChart3, Table as TableIcon } from 'lucide-react';
import { useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { IconButton } from '../../../../ui';
import { cx } from '../../../../ui/cx';
import { EChart } from '../../../../ui/chart/EChart';
import { readChartTheme } from '../../../../ui/chart/theme';
import { useTimezone } from '../../../incidents/time';
import { formatMetricValue, formatUnitLabel } from '../../format';
import { usePageLabels } from '../../labels';
import type { ChartBlockData } from '../../types';
import { usePageRenderContext } from '../RichText';
import { compileChartOption, resolveLineSeriesVisuals } from './buildOption';
import { ChartDataTable } from './ChartDataTable';

/** Lazy-loaded full-size ECharts chart renderer with Grafana-style interactive legend and table toggle. */
export default function ChartBlock({
  data,
  compact,
  viewMode,
  onViewModeChange,
  hideToolbar = false,
}: {
  data: ChartBlockData;
  compact?: boolean;
  viewMode?: 'chart' | 'table';
  onViewModeChange?: (mode: 'chart' | 'table') => void;
  hideToolbar?: boolean;
}) {
  const { t } = useTranslation('reports');
  const { resolveSliceLabel } = usePageLabels();
  const { timezone: pageTz } = usePageRenderContext();
  const siteTz = useTimezone();
  const timezone = pageTz || siteTz;
  const [localTable, setLocalTable] = useState(false);
  const [hiddenSeries, setHiddenSeries] = useState<Set<string>>(() => new Set());
  const hostRef = useRef<HTMLDivElement | null>(null);

  const showTable = viewMode ? viewMode === 'table' : localTable;
  const toggleTable = () => {
    if (onViewModeChange) {
      onViewModeChange(showTable ? 'chart' : 'table');
    } else {
      setLocalTable((v) => !v);
    }
  };

  const kind = data.kind ?? 'line';
  const isTimeSeries = kind === 'line' || kind === 'area';

  const { compiled, lineVisuals } = useMemo(() => {
    const theme = readChartTheme(hostRef.current);
    const visuals = isTimeSeries ? resolveLineSeriesVisuals(data, theme) : [];
    const option = compileChartOption(data, theme, {
      timezone,
      compact,
      resolveSliceLabel,
      hiddenSeries,
      externalLegend: isTimeSeries,
    });
    return { compiled: option, lineVisuals: visuals };
  }, [compact, data, hiddenSeries, isTimeSeries, resolveSliceLabel, timezone]);

  if (!compiled) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }

  const kindLabel = data.kind ? t(`chart.kinds.${data.kind}`, { defaultValue: data.kind }) : t('chart.kinds.line');
  const ariaLabel = t('chart.ariaSummary', {
    kind: kindLabel,
    summary: compiled.summaryText,
  });

  const toggleSeries = (name: string) => {
    setHiddenSeries((prev) => {
      const next = new Set(prev);
      if (next.has(name)) next.delete(name);
      else next.add(name);
      return next;
    });
  };

  const showHighlightBar = Boolean(data.highlight?.text) || !hideToolbar;

  return (
    <div ref={hostRef} className="flex flex-col gap-2">
      {showHighlightBar && (
        <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-dim">
          <span className="min-w-0 truncate">{data.highlight?.text || ''}</span>
          {!hideToolbar && (
            <span className="print:hidden" data-export-hide="">
              <IconButton
                label={showTable ? t('chart.showChart') : t('chart.showTable')}
                aria-pressed={showTable}
                onClick={toggleTable}
              >
                {showTable ? <BarChart3 size={13} /> : <TableIcon size={13} />}
              </IconButton>
            </span>
          )}
        </div>
      )}

      {showTable ? (
        <ChartDataTable data={data} timezone={timezone} />
      ) : (
        <>
          <EChart
            option={compiled.option}
            needsSankey={compiled.needsSankey}
            height={compiled.height}
            ariaLabel={ariaLabel}
          />
          {isTimeSeries && lineVisuals.length > 0 && (
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5 border-t border-panel-2/70 pt-2.5 text-xs">
              {lineVisuals.map((vis) => {
                const isHidden = hiddenSeries.has(vis.name);
                const unitTag = data.axis_units ? formatUnitLabel(vis.unit) : '';
                return (
                  <button
                    key={vis.name}
                    type="button"
                    aria-pressed={!isHidden}
                    onClick={() => toggleSeries(vis.name)}
                    className={cx(
                      'motion-fast inline-flex max-w-full cursor-pointer items-center gap-1.5 rounded px-1 py-0.5 text-left transition-opacity hover:bg-panel-2/50',
                      isHidden && 'opacity-40',
                    )}
                  >
                    <span
                      aria-hidden
                      className="inline-block h-0.5 w-3 shrink-0 rounded-full"
                      style={{
                        backgroundColor: vis.dash === 'solid' ? vis.color : 'transparent',
                        borderTop: vis.dash !== 'solid' ? `2px ${vis.dash} ${vis.color}` : undefined,
                      }}
                    />
                    <span className={cx('truncate text-muted', isHidden && 'line-through')}>
                      {vis.name}
                    </span>
                    {vis.lastValue !== null && (
                      <span className="shrink-0 font-mono font-semibold tabular-nums text-fg">
                        {formatMetricValue(vis.lastValue, vis.unit)}
                      </span>
                    )}
                    {unitTag && vis.lastValue === null && (
                      <span className="shrink-0 font-mono text-[10.5px] text-dim">{unitTag}</span>
                    )}
                  </button>
                );
              })}
            </div>
          )}
        </>
      )}
    </div>
  );
}
