import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatDateTime, formatNumber } from '../../../../lib/format';
import { formatShare } from '../../../../ui/MiniCharts';
import { Pagination, Table, TBody, Td, Th, THead, Tr } from '../../../../ui';
import { cleanSeriesLabel, formatMetricValue, formatScaledValue, pickScale } from '../../format';
import { usePageLabels } from '../../labels';
import type { ChartBlockData } from '../../types';

function formatAxisPoint(val: string | number, timezone: string | undefined): string {
  if (typeof val === 'number' && val > 1e11) {
    return formatDateTime(new Date(val).toISOString(), timezone, {
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hourCycle: 'h23',
    });
  }
  return String(val);
}

function formatSeriesTime(ts: number, timezone: string | undefined): string {
  return formatDateTime(new Date(ts).toISOString(), timezone, {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    second: '2-digit',
    hourCycle: 'h23',
  });
}

function headerWithUnit(base: string, unit: string): string {
  return unit ? `${base} (${unit})` : base;
}

const samplePageSize = 50;

/** Every sample of every series, 50 rows a page; `initialPage` opens on another page. */
export function SeriesDataTable({ data, timezone, initialPage = 1 }: { data: ChartBlockData; timezone?: string; initialPage?: number }) {
  const { t } = useTranslation('reports');
  const [page, setPage] = useState(initialPage);
  const hasMixedAxes = Boolean(data.axis_units);
  const { rows, sharedScale } = useMemo(() => {
    const series = data.series ?? [];
    const values = (points: [number, number | null][]) =>
      points.map(([, v]) => v).filter((v): v is number => v !== null && Number.isFinite(v));
    const sharedScale = hasMixedAxes ? null : pickScale(
      series.flatMap(s => values(s.points)), data.unit || series[0]?.unit || '',
    );
    const rows = series.flatMap((s, idx) => {
      const unit = s.unit || data.unit || '';
      const name = cleanSeriesLabel(s.label, s.labels, unit, idx);
      const scale = sharedScale ?? pickScale(values(s.points), unit);
      return s.points.map(([ts, value]) => ({ name, ts, value: value !== null && Number.isFinite(value) ? value : null, scale }));
    });
    return { rows, sharedScale };
  }, [data.series, data.unit, hasMixedAxes]);
  const current = Math.min(page, Math.max(1, Math.ceil(rows.length / samplePageSize)));
  const offset = (current - 1) * samplePageSize;

  return (
    <div>
      <div key={current} className="max-h-64 overflow-auto">
        <Table className="text-xs">
          <THead>
            <Tr>
              <Th>{t('chart.table.series')}</Th>
              <Th>{data.time_x === false ? '#' : t('chart.table.time')}</Th>
              <Th className="text-right">{headerWithUnit(t('chart.table.value'), sharedScale?.unit ?? '')}</Th>
            </Tr>
          </THead>
          <TBody>
            {rows.slice(offset, offset + samplePageSize).map(({ name, ts, value, scale }, idx) => (
              <Tr key={offset + idx}>
                <Td>{name}</Td>
                <Td className="tabular-nums text-muted">{data.time_x === false ? ts + 1 : formatSeriesTime(ts, timezone)}</Td>
                <Td className={value === null ? 'text-right text-dim' : 'text-right tabular-nums'}>
                  {value === null ? t('blocks.missingShort') : formatScaledValue(value, scale, hasMixedAxes)}
                </Td>
              </Tr>
            ))}
          </TBody>
        </Table>
      </div>
      {rows.length > samplePageSize && (
        <Pagination page={current} pageSize={samplePageSize} total={rows.length} onPage={setPage} jump />
      )}
    </div>
  );
}

/** Accessible tabular view of any ChartBlockData payload for screen readers and exact value inspection. */
export function ChartDataTable({
  data,
  timezone,
}: {
  data: ChartBlockData;
  timezone?: string;
}) {
  const { t } = useTranslation('reports');
  const { resolveSliceLabel } = usePageLabels();
  const unit = data.unit;
  const [pointPage, setPointPage] = useState(1);

  if (data.field) {
    const val =
      data.field.state === 'ok' && typeof data.field.value === 'number'
        ? formatMetricValue(data.field.value, data.field.unit || unit)
        : t('blocks.missingData');
    return (
      <Table className="text-xs">
        <THead>
          <Tr>
            <Th>{t('chart.table.metric')}</Th>
            <Th className="text-right">{t('chart.table.value')}</Th>
          </Tr>
        </THead>
        <TBody>
          <Tr>
            <Td>{t('chart.table.current')}</Td>
            <Td className="text-right tabular-nums">{val}</Td>
          </Tr>
          {data.threshold && data.threshold.state === 'ok' && typeof data.threshold.value === 'number' && (
            <Tr>
              <Td>{t('chart.threshold', { value: '' }).trim()}</Td>
              <Td className="text-right tabular-nums">
                {formatMetricValue(data.threshold.value, data.threshold.unit || unit)}
              </Td>
            </Tr>
          )}
        </TBody>
      </Table>
    );
  }

  if ((data.slices?.length ?? 0) > 0) {
    const slices = data.slices!;
    const total = slices.some(s => s.value < 0) ? NaN : slices.reduce((sum, s) => sum + s.value, 0);
    const scale = pickScale(slices.map(s => s.value), unit ?? '');
    return (
      <Table className="text-xs">
        <THead>
          <Tr>
            <Th>{t('chart.table.category')}</Th>
            <Th className="text-right">{headerWithUnit(t('chart.table.value'), scale.unit)}</Th>
            <Th className="text-right">{t('chart.table.share')}</Th>
          </Tr>
        </THead>
        <TBody>
          {slices.map((s, idx) => {
            return (
              <Tr key={`${s.key ?? s.label ?? idx}`}>
                <Td>{resolveSliceLabel(s.key, s.label)}</Td>
                <Td className="text-right tabular-nums">
                  {s.unit && s.unit !== unit
                    ? formatMetricValue(s.value, s.unit)
                    : formatScaledValue(s.value, scale, false)}
                </Td>
                <Td className="text-right tabular-nums text-muted">{formatShare(s.value, total)}</Td>
              </Tr>
            );
          })}
        </TBody>
      </Table>
    );
  }

  if ((data.categories?.length ?? 0) > 0) {
    const cats = data.categories!;
    const hasSeries = cats.some(c => Boolean(c.series));
    const uniformUnit = cats.every(c => !c.unit || c.unit === (unit || cats[0]?.unit));
    const baseUnit = unit || cats[0]?.unit || '';
    const scale = uniformUnit ? pickScale(cats.map(c => c.value), baseUnit) : null;
    return (
      <div className="max-h-64 overflow-y-auto">
        <Table className="text-xs">
          <THead>
            <Tr>
              <Th>{t('chart.table.category')}</Th>
              {hasSeries && <Th>{t('chart.table.series')}</Th>}
              <Th className="text-right">{headerWithUnit(t('chart.table.value'), scale?.unit ?? '')}</Th>
            </Tr>
          </THead>
          <TBody>
            {cats.map((c, idx) => (
              <Tr key={`${c.key ?? c.label}-${c.series ?? ''}-${idx}`}>
                <Td>{c.label}</Td>
                {hasSeries && <Td className="text-muted">{c.series ?? '—'}</Td>}
                <Td className="text-right tabular-nums">
                  {scale ? formatScaledValue(c.value, scale, false) : formatMetricValue(c.value, c.unit || unit)}
                </Td>
              </Tr>
            ))}
          </TBody>
        </Table>
      </div>
    );
  }

  if ((data.links?.length ?? 0) > 0) {
    return (
      <div className="max-h-64 overflow-y-auto">
        <Table className="text-xs">
          <THead>
            <Tr>
              <Th>{t('chart.table.from')}</Th>
              <Th>{t('chart.table.to')}</Th>
              <Th className="text-right">{t('chart.table.value')}</Th>
            </Tr>
          </THead>
          <TBody>
            {data.links!.map((link, idx) => (
              <Tr key={`${link.from}-${link.to}-${idx}`}>
                <Td>{link.from}</Td>
                <Td>{link.to}</Td>
                <Td className="text-right tabular-nums">{unit ? formatMetricValue(link.value, unit) : formatNumber(link.value)}</Td>
              </Tr>
            ))}
          </TBody>
        </Table>
      </div>
    );
  }

  if ((data.points?.length ?? 0) > 0) {
    const pts = data.points!;
    const current = Math.min(pointPage, Math.ceil(pts.length / samplePageSize));
    const offset = (current - 1) * samplePageSize;
    const hasSeries = pts.some(p => p.series);
    const hasLabel = pts.some(p => p.label);
    const hasVal = pts.some(p => typeof p.value === 'number');
    const valScale = hasVal
      ? pickScale(
          pts.map(p => p.value).filter((v): v is number => typeof v === 'number' && Number.isFinite(v)),
          data.kind === 'heatmap' ? unit ?? '' : '',
        )
      : null;
    const numericY = pts.every(p => typeof p.y === 'number' && Number.isFinite(p.y));
    const yScale = numericY && data.kind === 'scatter' ? pickScale(pts.map(p => Number(p.y)), unit ?? '') : null;

    return (
      <div>
        <div key={current} className="max-h-64 overflow-y-auto">
          <Table className="text-xs">
            <THead>
              <Tr>
                {hasSeries && <Th>{t('chart.table.series')}</Th>}
                {hasLabel && <Th>{t('chart.table.category')}</Th>}
                <Th>X</Th>
                <Th>{headerWithUnit('Y', yScale?.unit ?? '')}</Th>
                {hasVal && <Th className="text-right">{headerWithUnit(t('chart.table.value'), valScale?.unit ?? '')}</Th>}
              </Tr>
            </THead>
            <TBody>
              {pts.slice(offset, offset + samplePageSize).map((p, idx) => (
                <Tr key={`${String(p.x)}-${String(p.y)}-${idx}`}>
                  {hasSeries && <Td>{p.series || '—'}</Td>}
                  {hasLabel && <Td>{p.label || '—'}</Td>}
                  <Td className="tabular-nums">{formatAxisPoint(p.x, timezone)}</Td>
                  <Td className="tabular-nums">
                    {typeof p.y === 'number' && yScale ? formatScaledValue(p.y, yScale, false) : String(p.y)}
                  </Td>
                  {hasVal && (
                    <Td className="text-right tabular-nums">
                      {typeof p.value === 'number' && valScale ? formatScaledValue(p.value, valScale, false) : '—'}
                    </Td>
                  )}
                </Tr>
              ))}
            </TBody>
          </Table>
        </div>
        {pts.length > samplePageSize && (
          <Pagination page={current} pageSize={samplePageSize} total={pts.length} onPage={setPointPage} jump />
        )}
      </div>
    );
  }

  if (data.series?.length) return <SeriesDataTable data={data} timezone={timezone} />;

  return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
}
