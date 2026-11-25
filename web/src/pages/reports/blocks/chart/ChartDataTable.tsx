import { useTranslation } from 'react-i18next';
import { formatDateTime, formatNumber } from '../../../../lib/format';
import { Table, TBody, Td, Th, THead, Tr } from '../../../../ui';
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
    const total = slices.reduce((sum, s) => sum + Math.max(0, s.value), 0);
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
            const pct = total > 0 ? Math.round((Math.max(0, s.value) / total) * 1000) / 10 : 0;
            return (
              <Tr key={`${s.key ?? s.label ?? idx}`}>
                <Td>{resolveSliceLabel(s.key, s.label)}</Td>
                <Td className="text-right tabular-nums">
                  {s.unit && s.unit !== unit
                    ? formatMetricValue(s.value, s.unit)
                    : formatScaledValue(s.value, scale, false)}
                </Td>
                <Td className="text-right tabular-nums text-muted">{pct}%</Td>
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
                <Td className="text-right tabular-nums">{formatNumber(link.value)}</Td>
              </Tr>
            ))}
          </TBody>
        </Table>
      </div>
    );
  }

  if ((data.points?.length ?? 0) > 0) {
    const pts = data.points!;
    const hasVal = pts.some(p => typeof p.value === 'number');
    const valScale = hasVal
      ? pickScale(
          pts.map(p => p.value).filter((v): v is number => typeof v === 'number' && Number.isFinite(v)),
          unit ?? '',
        )
      : null;
    const numericY = pts.every(p => typeof p.y === 'number' && Number.isFinite(p.y));
    const yScale = numericY && !hasVal ? pickScale(pts.map(p => Number(p.y)), unit ?? '') : null;

    return (
      <div className="max-h-64 overflow-y-auto">
        <Table className="text-xs">
          <THead>
            <Tr>
              <Th>X</Th>
              <Th>{headerWithUnit('Y', yScale?.unit ?? '')}</Th>
              {hasVal && <Th className="text-right">{headerWithUnit(t('chart.table.value'), valScale?.unit ?? '')}</Th>}
            </Tr>
          </THead>
          <TBody>
            {pts.slice(0, 80).map((p, idx) => (
              <Tr key={`${String(p.x)}-${String(p.y)}-${idx}`}>
                <Td className="tabular-nums">{formatAxisPoint(p.x, timezone)}</Td>
                <Td className="tabular-nums">
                  {typeof p.y === 'number'
                    ? (yScale ? formatScaledValue(p.y, yScale, false) : formatMetricValue(p.y, unit))
                    : String(p.y)}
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
    );
  }

  if ((data.series?.length ?? 0) > 0) {
    const series = data.series!;
    const hasMixedAxes = Boolean(data.axis_units);
    const sharedUnit = unit || series[0]?.unit || '';
    const sharedScale = !hasMixedAxes
      ? pickScale(
          series.flatMap(s => s.points.map(([, v]) => v).filter((v): v is number => v !== null && Number.isFinite(v))),
          sharedUnit,
        )
      : null;

    return (
      <div className="max-h-64 overflow-y-auto">
        <Table className="text-xs">
          <THead>
            <Tr>
              <Th>{t('chart.table.series')}</Th>
              <Th>{t('chart.table.time')}</Th>
              <Th className="text-right">{headerWithUnit(t('chart.table.value'), sharedScale?.unit ?? '')}</Th>
            </Tr>
          </THead>
          <TBody>
            {series.slice(0, 6).flatMap((s, sIdx) => {
              const sUnit = s.unit || unit || '';
              const sName = cleanSeriesLabel(s.label, s.labels, sUnit, sIdx);
              const pts = s.points.filter(([, v]) => v !== null);
              const sScale = sharedScale ?? pickScale(pts.map(([, v]) => v as number), sUnit);
              const step = pts.length > 24 ? Math.ceil(pts.length / 24) : 1;
              return pts
                .filter((_, idx) => idx % step === 0 || idx === pts.length - 1)
                .map(([ts, val], pIdx) => (
                  <Tr key={`${sName}-${sIdx}-${pIdx}`}>
                    <Td>{sName}</Td>
                    <Td className="tabular-nums text-muted">{formatSeriesTime(ts, timezone)}</Td>
                    <Td className="text-right tabular-nums">
                      {formatScaledValue(val as number, sScale, hasMixedAxes)}
                    </Td>
                  </Tr>
                ));
            })}
          </TBody>
        </Table>
      </div>
    );
  }

  return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
}
