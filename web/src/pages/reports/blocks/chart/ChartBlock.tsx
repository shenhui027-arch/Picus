import { BarChart3, Table as TableIcon } from 'lucide-react';
import { useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { IconButton } from '../../../../ui';
import { EChart } from '../../../../ui/chart/EChart';
import { readChartTheme } from '../../../../ui/chart/theme';
import { useTimezone } from '../../../incidents/time';
import { usePageLabels } from '../../labels';
import type { ChartBlockData } from '../../types';
import { usePageRenderContext } from '../RichText';
import { compileChartOption } from './buildOption';
import { ChartDataTable } from './ChartDataTable';

/** Lazy-loaded full-size ECharts chart renderer with site-timezone formatting and accessible table toggle. */
export default function ChartBlock({
  data,
  compact,
}: {
  data: ChartBlockData;
  compact?: boolean;
}) {
  const { t } = useTranslation('reports');
  const { resolveSliceLabel } = usePageLabels();
  const { timezone: pageTz } = usePageRenderContext();
  const siteTz = useTimezone();
  const timezone = pageTz || siteTz;
  const [showTable, setShowTable] = useState(false);
  const hostRef = useRef<HTMLDivElement | null>(null);

  const compiled = useMemo(() => {
    const theme = readChartTheme(hostRef.current);
    return compileChartOption(data, theme, {
      timezone,
      compact,
      resolveSliceLabel,
    });
  }, [compact, data, resolveSliceLabel, timezone]);

  if (!compiled) {
    return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
  }

  const kindLabel = data.kind ? t(`chart.kinds.${data.kind}`, { defaultValue: data.kind }) : t('chart.kinds.line');
  const ariaLabel = t('chart.ariaSummary', {
    kind: kindLabel,
    summary: compiled.summaryText,
  });

  return (
    <div ref={hostRef} className="flex flex-col gap-2">
      <div className="flex flex-wrap items-center justify-between gap-2 text-[11px] text-dim">
        <span className="min-w-0 truncate">
          {data.highlight?.text || (data.unit ? `${kindLabel} · ${data.unit}` : kindLabel)}
        </span>
        <IconButton
          label={showTable ? t('chart.showChart') : t('chart.showTable')}
          aria-pressed={showTable}
          onClick={() => setShowTable((v) => !v)}
        >
          {showTable ? <BarChart3 size={13} /> : <TableIcon size={13} />}
        </IconButton>
      </div>

      {showTable ? (
        <ChartDataTable data={data} timezone={timezone} />
      ) : (
        <EChart
          option={compiled.option}
          needsSankey={compiled.needsSankey}
          height={compiled.height}
          ariaLabel={ariaLabel}
        />
      )}
    </div>
  );
}
