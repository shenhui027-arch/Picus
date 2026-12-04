import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { formatClock, formatDateTime, formatNumber } from '../../../../lib/format';
import { useTimezone } from '../../../../lib/session';
import { formatMetricValue, formatScaledValue, pickScale } from '../../format';
import { usePageLabels } from '../../labels';
import type { ChartBlockData } from '../../types';
import { usePageRenderContext } from '../RichText';
import {
  inferStepMs,
  insertGapNulls,
  middleEllipsis,
  resolveLineSeriesVisuals,
  resolveQueryWindow,
  type ChartBlockDataExt,
} from './buildOption';
import { classifySeries, reportChartTheme, type ReportChartTheme } from './reportChartTheme';

function makeStaticCssTheme(base: ReportChartTheme): ReportChartTheme {
  return {
    ...base,
    colors: {
      categorical: [
        'var(--chart-cat-1)',
        'var(--chart-cat-2)',
        'var(--chart-cat-3)',
        'var(--chart-cat-4)',
        'var(--chart-cat-5)',
      ],
      sequential: [
        'var(--chart-seq-1)',
        'var(--chart-seq-2)',
        'var(--chart-seq-3)',
        'var(--chart-seq-4)',
        'var(--chart-seq-5)',
      ],
      ok: 'var(--color-ok)',
      warn: 'var(--color-warn)',
      bad: 'var(--color-bad)',
      neutral: 'var(--chart-neutral)',
      text: 'var(--color-fg)',
      muted: 'var(--color-muted)',
      axis: 'var(--color-line-strong)',
      grid: 'var(--chart-grid)',
      background: 'var(--color-panel)',
      tooltipBg: 'var(--color-panel-2)',
      tooltipText: 'var(--color-fg)',
    },
  };
}

function formatAxisTime(tsMs: number, timezone: string | undefined, spanMs: number): string {
  const iso = new Date(tsMs).toISOString();
  if (spanMs <= 5 * 60_000) return formatClock(iso, timezone, false);
  if (spanMs <= 24 * 3_600_000) {
    return formatDateTime(iso, timezone, { hour: '2-digit', minute: '2-digit', hourCycle: 'h23' });
  }
  return formatDateTime(iso, timezone, { month: '2-digit', day: '2-digit' });
}

function niceRange(values: number[], unit?: string): [number, number] {
  if (values.length === 0) return [0, 1];
  const rawMin = Math.min(...values);
  const rawMax = Math.max(...values);
  const lo = unit === 'ratio' || unit === '%' || (rawMin >= 0 && rawMin < rawMax * 0.4) ? 0 : rawMin;
  const hi = rawMax === lo ? (lo === 0 && unit === 'ratio' ? 0.01 : lo + 1) : rawMax;
  return [lo, hi];
}

/** Synchronous pure-SVG chart renderer for thumbnail previews and static export/print views. */
export function PreviewChartSvg({
  data,
  compact,
  staticMode = false,
}: {
  data: ChartBlockData;
  compact?: boolean;
  staticMode?: boolean;
}) {
  const { t } = useTranslation('reports');
  const { resolveSliceLabel } = usePageLabels();
  const { timezone: pageTz } = usePageRenderContext();
  const siteTz = useTimezone();
  const timezone = pageTz || siteTz;
  const rt = useMemo(() => {
    const mode = staticMode ? 'print-a4' : 'screen-dark';
    const base = reportChartTheme(mode);
    return staticMode ? makeStaticCssTheme(base) : base;
  }, [staticMode]);

  const kind = data.kind ?? 'line';
  const kindLabel = t(`chart.kinds.${kind}`, { defaultValue: kind });
  const svgAriaProps = staticMode
    ? ({ role: 'img' as const, 'aria-label': kindLabel })
    : ({ 'aria-hidden': true as const });

  if (kind === 'line' || kind === 'area') {
    const ext = data as ChartBlockDataExt;
    const series = ext.series ?? [];
    const visuals = resolveLineSeriesVisuals(data, rt, rt.mode);
    const allPoints = series.flatMap(s => s.points);
    const timestamps = allPoints.map(([ts]) => ts).filter(Number.isFinite);
    const validVals = allPoints.map(([, v]) => v).filter((v): v is number => v !== null && Number.isFinite(v));

    if (series.length === 0 || timestamps.length === 0 || validVals.length === 0) {
      return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
    }

    const pointMinT = Math.min(...timestamps);
    const pointMaxT = Math.max(...timestamps);
    const [minT, maxT] = resolveQueryWindow(ext, pointMinT, pointMaxT);
    const spanT = Math.max(1, maxT - minT);
    const steps = series.map(s => (s.step_ms && s.step_ms > 0 ? s.step_ms : inferStepMs(s.points)));
    const shapes = series.map((s, idx) => classifySeries(s.points, spanT, steps[idx]));

    const hasAxis0 = visuals.some(v => v.axis === 0);
    const hasAxis1 = Boolean(data.axis_units && visuals.some(v => v.axis === 1));
    const panels: (0 | 1)[] = hasAxis0 && hasAxis1 ? [0, 1] : [hasAxis1 && !hasAxis0 ? 1 : 0];
    const isSinglePanel = panels.length === 1;
    const thresholdVal =
      data.threshold && data.threshold.state === 'ok' && typeof data.threshold.value === 'number'
        ? data.threshold.value
        : null;

    if (isSinglePanel) {
      const totalSamples = validVals.length;
      const primaryName = series.length === 1 ? visuals[0]?.name : undefined;
      const primaryUnit = visuals[0]?.unit || data.unit || '';

      if (shapes.every(sh => sh === 'zero')) {
        const text = primaryName
          ? t('chart.allZero', { name: primaryName, count: totalSamples })
          : t('chart.allZeroUnnamed', { count: totalSamples });
        return (
          <div className="flex min-h-[44px] items-center gap-2 text-xs tabular-nums text-muted">
            <span aria-hidden className="size-2 shrink-0 rounded-full" style={{ background: visuals[0]?.color }} />
            <span>{text}</span>
          </div>
        );
      }

      const thresholdCrossed = thresholdVal !== null && validVals.some(v => v > thresholdVal);
      if (!thresholdCrossed && shapes.every(sh => sh === 'flat')) {
        const minV = Math.min(...validVals);
        const maxV = Math.max(...validVals);
        const scale = pickScale(validVals, primaryUnit);
        const range = `${formatScaledValue(minV, scale, false)}~${formatScaledValue(maxV, scale, true)}`;
        const text = primaryName
          ? t('chart.stableRange', { name: primaryName, range })
          : t('chart.stableRangeUnnamed', { range });
        const sparkPts = series[0].points.filter((p): p is [number, number] => typeof p[1] === 'number' && Number.isFinite(p[1]));
        const mid = (minV + maxV) / 2;
        const band = Math.max(Math.abs(mid) * 0.08, maxV - minV, 1e-6);
        const d = sparkPts.length >= 2
          ? sparkPts
              .map(([ts, v], i) => {
                const x = 2 + ((ts - minT) / spanT) * 96;
                const y = 4 + (1 - (v - (mid - band / 2)) / band) * 16;
                return `${i === 0 ? 'M' : 'L'}${x.toFixed(1)} ${y.toFixed(1)}`;
              })
              .join(' ')
          : '';
        return (
          <div className="flex min-h-[44px] flex-wrap items-center gap-3">
            <span className="text-xs font-medium tabular-nums text-fg">{text}</span>
            {d && (
              <svg width="100" height="24" viewBox="0 0 100 24" className="shrink-0" {...svgAriaProps}>
                <path d={d} fill="none" stroke={visuals[0]?.color} strokeWidth="1.75" strokeLinecap="round" />
              </svg>
            )}
          </div>
        );
      }
    }

    const w = 520;
    const h = !isSinglePanel ? (compact ? 220 : 256) : staticMode ? (compact ? 168 : 204) : compact ? 156 : 188;
    const padL = 52;
    const padR = 14;
    const padT = 22;
    const padB = 24;
    const interGap = 24;
    const axisFontSize = 11;
    const innerW = w - padL - padR;
    const totalInnerH = h - padT - padB - (panels.length - 1) * interGap;
    const panelH = panels.length === 2 ? Math.floor(totalInnerH / 2) : totalInnerH;
    const xOf = (ts: number) => padL + ((ts - minT) / spanT) * innerW;

    const hlStart = typeof data.highlight?.start === 'number' ? data.highlight.start : undefined;
    const hlEnd = typeof data.highlight?.end === 'number' ? data.highlight.end : undefined;
    const allSparse = isSinglePanel && shapes.every(sh => sh === 'sparse');
    const filled = kind === 'area';

    return (
      <div className="flex flex-col gap-2">
        {staticMode && data.highlight?.text && (
          <p className="m-0 text-[11px] text-dim">{data.highlight.text}</p>
        )}
        <svg viewBox={`0 0 ${w} ${h}`} className="block h-auto w-full select-none overflow-visible" {...svgAriaProps}>
          {panels.map((axisId, pIdx) => {
            const pTop = padT + pIdx * (panelH + interGap);
            const axisUnit = data.axis_units
              ? data.axis_units[axisId]
              : visuals.find(v => v.axis === axisId)?.unit || data.unit || '';
            const vals = series
              .filter((_, i) => visuals[i].axis === axisId)
              .flatMap(s => s.points.map(([, v]) => v).filter((v): v is number => v !== null && Number.isFinite(v)));
            if (axisId === 0 && thresholdVal !== null) vals.push(thresholdVal);
            const [lo, hi] = niceRange(vals.length > 0 ? vals : validVals, axisUnit);
            const scale = pickScale([lo, hi, ...vals], axisUnit ?? '');
            const yOf = (val: number) => pTop + (1 - (val - lo) / Math.max(1e-9, hi - lo)) * panelH;

            return (
              <g key={axisId}>
                {scale.unit && (
                  <text
                    x={padL}
                    y={pTop - 6}
                    textAnchor="start"
                    fill={rt.colors.muted}
                    fontSize={axisFontSize}
                    fontFamily={rt.fontFamily}
                  >
                    {scale.unit}
                  </text>
                )}

                {[0, 0.5, 1].map((ratio, idx) => {
                  const y = pTop + ratio * panelH;
                  const v = hi - ratio * (hi - lo);
                  return (
                    <g key={idx}>
                      <line
                        className="report-chart-grid"
                        x1={padL}
                        y1={y}
                        x2={w - padR}
                        y2={y}
                        stroke={rt.colors.grid}
                        strokeWidth="1"
                      />
                      <text
                        x={padL - 6}
                        y={y + 4}
                        textAnchor="end"
                        fill={rt.colors.muted}
                        fontSize={axisFontSize}
                        fontFamily={rt.fontFamily}
                      >
                        {formatScaledValue(v, scale, false)}
                      </text>
                    </g>
                  );
                })}

                {hlStart !== undefined && hlEnd !== undefined && (
                  <rect
                    x={Math.max(padL, xOf(hlStart))}
                    y={pTop}
                    width={Math.max(2, Math.min(w - padR, xOf(hlEnd)) - Math.max(padL, xOf(hlStart)))}
                    height={panelH}
                    fill={rt.colors.bad}
                    fillOpacity="0.06"
                  />
                )}
                {hlStart !== undefined && hlEnd === undefined && (
                  <line
                    x1={xOf(hlStart)}
                    y1={pTop}
                    x2={xOf(hlStart)}
                    y2={pTop + panelH}
                    stroke={rt.colors.muted}
                    strokeWidth="1"
                  />
                )}

                {axisId === 0 && thresholdVal !== null && (
                  <line
                    x1={padL}
                    y1={yOf(thresholdVal)}
                    x2={w - padR}
                    y2={yOf(thresholdVal)}
                    stroke={rt.colors.warn}
                    strokeDasharray="4 3"
                    strokeWidth="1"
                  />
                )}

                {series.map((s, idx) => {
                  const vis = visuals[idx];
                  if (vis.axis !== axisId) return null;
                  if (shapes[idx] === 'sparse') {
                    return (
                      <g key={vis.name}>
                        {s.points
                          .filter((pt): pt is [number, number] => typeof pt[1] === 'number' && Number.isFinite(pt[1]))
                          .map(([ts, val], pi) => (
                            <circle key={pi} cx={xOf(ts)} cy={yOf(val)} r="3.5" fill={vis.color} />
                          ))}
                      </g>
                    );
                  }

                  const broken = insertGapNulls(s.points, steps[idx]);
                  const segments: string[] = [];
                  const areas: string[] = [];
                  let cur: [number, number][] = [];
                  const flush = () => {
                    if (cur.length === 0) return;
                    const cmd = cur.map(([x, y], i) => `${i === 0 ? 'M' : 'L'}${x.toFixed(1)} ${y.toFixed(1)}`).join(' ');
                    segments.push(cmd);
                    if (filled && idx === 0 && cur.length > 1) {
                      const base = pTop + panelH;
                      areas.push(
                        `${cmd} L${cur[cur.length - 1][0].toFixed(1)} ${base.toFixed(1)} L${cur[0][0].toFixed(1)} ${base.toFixed(1)} Z`,
                      );
                    }
                    cur = [];
                  };
                  for (const [ts, val] of broken) {
                    if (val === null || !Number.isFinite(val)) flush();
                    else cur.push([xOf(ts), yOf(val)]);
                  }
                  flush();
                  const dashArray = vis.dash === 'dashed' ? '5 3' : vis.dash === 'dotted' ? '2 2' : undefined;
                  return (
                    <g key={vis.name}>
                      {areas.map((a, ai) => (
                        <path key={ai} d={a} fill={vis.color} fillOpacity={rt.line.areaOpacity} />
                      ))}
                      {segments.map((d, si) => (
                        <path
                          key={si}
                          d={d}
                          fill="none"
                          stroke={vis.color}
                          strokeWidth="2"
                          strokeDasharray={dashArray}
                          strokeLinejoin="round"
                          strokeLinecap="round"
                        />
                      ))}
                    </g>
                  );
                })}
              </g>
            );
          })}

          {[0, 0.5, 1].map((ratio, idx) => {
            const ts = minT + ratio * spanT;
            const x = xOf(ts);
            const anchor = idx === 0 ? 'start' : idx === 2 ? 'end' : 'middle';
            return (
              <text
                key={idx}
                x={x}
                y={h - 4}
                textAnchor={anchor}
                fill={rt.colors.muted}
                fontSize={axisFontSize}
                fontFamily={rt.fontFamily}
              >
                {formatAxisTime(ts, timezone, spanT)}
              </text>
            );
          })}
        </svg>

        {allSparse && (
          <p className="m-0 text-xs text-dim">{t('chart.onlySamples', { count: validVals.length })}</p>
        )}

        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 border-t border-panel-2/70 pt-2 text-[11px]">
          {visuals.map(vis => (
            <span key={vis.name} className="inline-flex items-center gap-1.5">
              <span
                aria-hidden
                className="inline-block h-0.5 w-3 shrink-0 rounded-full"
                style={{
                  backgroundColor: vis.dash === 'solid' ? vis.color : 'transparent',
                  borderTop: vis.dash !== 'solid' ? `2px ${vis.dash} ${vis.color}` : undefined,
                }}
              />
              <span className="truncate text-muted">{vis.name}</span>
              {vis.lastValue !== null && (
                <span className="font-semibold tabular-nums text-fg">
                  {formatMetricValue(vis.lastValue, vis.unit)}
                </span>
              )}
            </span>
          ))}
        </div>
      </div>
    );
  }

  if (kind === 'bar' || kind === 'stacked_bar') {
    const rawCats = data.categories ?? [];
    if (rawCats.length === 0) return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
    const cats = staticMode ? rawCats : rawCats.slice(0, 6);
    const unit = data.unit || rawCats[0]?.unit || '';
    const isStacked = kind === 'stacked_bar' || Boolean(data.stack);
    const seriesNames = [...new Set(cats.map(c => c.series).filter((s): s is string => Boolean(s)))];
    const scale = pickScale(cats.map(c => c.value), unit);

    if (staticMode && isStacked && seriesNames.length > 1) {
      const grouped = new Map<string, Map<string, number>>();
      for (const c of cats) {
        const sName = c.series || 'value';
        const row = grouped.get(c.label) ?? new Map<string, number>();
        row.set(sName, (row.get(sName) ?? 0) + Math.max(0, c.value));
        grouped.set(c.label, row);
      }
      const rows = [...grouped.entries()].map(([label, map]) => {
        const total = [...map.values()].reduce((acc, n) => acc + n, 0);
        return { label, map, total };
      });
      const maxTotal = Math.max(1e-6, ...rows.map(r => r.total));

      return (
        <div className="flex flex-col gap-2.5">
          <div className="flex flex-col gap-2">
            {rows.map((row, rIdx) => (
              <div key={`${row.label}-${rIdx}`} className="flex items-center gap-2.5 text-xs">
                <span className="w-32 shrink-0 truncate text-muted" title={row.label}>
                  {middleEllipsis(row.label, 20)}
                </span>
                <div className="flex h-2.5 flex-1 overflow-hidden bg-panel-2">
                  {seriesNames.map((sName, sIdx) => {
                    const val = row.map.get(sName) ?? 0;
                    if (val <= 0) return null;
                    const pct = (val / maxTotal) * 100;
                    return (
                      <div
                        key={sName}
                        className="h-full"
                        style={{ width: `${pct}%`, background: rt.colors.categorical[sIdx % rt.colors.categorical.length] }}
                      />
                    );
                  })}
                </div>
                <span className="w-16 shrink-0 text-right font-semibold tabular-nums text-fg">
                  {formatScaledValue(row.total, scale, true)}
                </span>
              </div>
            ))}
          </div>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-t border-panel-2/70 pt-2 text-[11px]">
            {seriesNames.map((sName, sIdx) => (
              <span key={sName} className="inline-flex items-center gap-1.5">
                <span
                  aria-hidden
                  className="size-2 shrink-0"
                  style={{ background: rt.colors.categorical[sIdx % rt.colors.categorical.length] }}
                />
                <span className="text-muted">{sName}</span>
              </span>
            ))}
          </div>
        </div>
      );
    }

    const maxV = data.scale === 'percent_fixed' ? 100 : Math.max(1e-6, ...cats.map(c => Math.abs(c.value)));
    return (
      <div className="flex flex-col gap-2">
        {cats.map((c, idx) => {
          const pct = Math.max(data.scale === 'percent_fixed' ? 2 : 6, Math.min(100, Math.round((Math.abs(c.value) / maxV) * 100)));
          return (
            <div key={`${c.label}-${idx}`} className="flex items-center gap-2.5 text-xs">
              <span className="w-32 shrink-0 truncate text-muted" title={c.label}>
                {middleEllipsis(c.label, 20)}
              </span>
              <div className="h-2.5 flex-1 overflow-hidden bg-panel-2">
                <div
                  className="h-full"
                  style={{ width: `${pct}%`, background: rt.colors.categorical[0] }}
                />
              </div>
              <span className="w-16 shrink-0 text-right font-semibold tabular-nums text-fg">
                {formatScaledValue(c.value, scale, true)}
              </span>
            </div>
          );
        })}
      </div>
    );
  }

  if (kind === 'pie' || kind === 'donut') {
    const rawSlices = data.slices ?? [];
    const total = rawSlices.reduce((sum, s) => sum + Math.max(0, s.value), 0);
    if (rawSlices.length === 0 || total <= 0) return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;

    const colorOf = (key: string | undefined, idx: number) => {
      switch (key) {
        case 'pass':
        case 'fixed':
          return rt.colors.ok;
        case 'warn':
          return rt.colors.warn;
        case 'fail':
        case 'open':
          return rt.colors.bad;
        case 'nodata':
        case 'ignored':
          return rt.colors.neutral;
        default:
          return rt.colors.categorical[idx % rt.colors.categorical.length];
      }
    };

    if (rawSlices.length === 1) {
      const only = rawSlices[0];
      const circ = 2 * Math.PI * 28;
      return (
        <div className="flex items-center gap-4 py-2">
          <svg viewBox="0 0 80 80" className="size-20 shrink-0 -rotate-90" {...svgAriaProps}>
            <circle cx="40" cy="40" r="28" fill="none" stroke={colorOf(only.key, 0)} strokeWidth="10" strokeDasharray={`${circ} ${circ}`} />
          </svg>
          <div className="text-xs">
            <div className="font-semibold text-fg tabular-nums">{formatMetricValue(only.value, only.unit || data.unit)}</div>
            <div className="text-muted">{resolveSliceLabel(only.key, only.label)}</div>
          </div>
        </div>
      );
    }

    const slices = rawSlices.length <= 4 ? rawSlices : rawSlices.slice(0, 4);
    return (
      <div className="flex flex-col gap-2.5 py-1">
        <div className="flex h-4 w-full overflow-hidden bg-panel-2">
          {slices.map((s, idx) => {
            const pct = (Math.max(0, s.value) / total) * 100;
            if (pct <= 0) return null;
            return (
              <div
                key={idx}
                className="h-full"
                style={{ width: `${pct}%`, background: colorOf(s.key, idx) }}
              />
            );
          })}
        </div>
        <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs">
          {slices.map((s, idx) => {
            const pct = Math.round((Math.max(0, s.value) / total) * 1000) / 10;
            return (
              <span key={idx} className="inline-flex items-center gap-1.5">
                <span className="size-2 shrink-0" style={{ background: colorOf(s.key, idx) }} />
                <span className="text-muted">{resolveSliceLabel(s.key, s.label)}</span>
                <span className="font-semibold tabular-nums text-fg">
                  {formatMetricValue(s.value, s.unit || data.unit)}
                  <span className="ml-1 font-normal text-dim">{pct}%</span>
                </span>
              </span>
            );
          })}
        </div>
      </div>
    );
  }

  /** §3.6: Gauge/progress replaced with a horizontal Bullet Bar. */
  if (kind === 'gauge' || kind === 'progress') {
    const val = typeof data.field?.value === 'number' ? data.field.value : null;
    const unit = data.field?.unit || data.unit;
    const pct = val === null ? 0 : Math.max(0, Math.min(100, unit === 'ratio' ? val * 100 : val));
    const thrVal =
      data.threshold && data.threshold.state === 'ok' && typeof data.threshold.value === 'number'
        ? data.threshold.value
        : null;
    const thrPct = thrVal === null ? null : unit === 'ratio' ? thrVal * 100 : thrVal;
    const badMark = thrPct ?? 90;
    const warnMark = thrPct !== null ? thrPct * 0.85 : 80;
    let barColor = rt.colors.categorical[0];
    if (pct >= badMark) barColor = rt.colors.bad;
    else if (pct >= warnMark) barColor = rt.colors.warn;

    const markers = thrPct !== null ? [thrPct] : [80, 90];
    return (
      <div className="flex flex-col gap-2 py-2">
        <div className="flex items-baseline justify-between gap-2">
          <span className="text-xl font-semibold tabular-nums text-fg">
            {val === null ? '—' : formatMetricValue(val, unit)}
          </span>
          <span className="text-[11px] tabular-nums text-dim">
            {markers.map(m => `${Math.round(m)}%`).join(' / ')}
          </span>
        </div>
        <div className="relative h-3 w-full bg-panel-2">
          <div className="h-full" style={{ width: `${pct}%`, background: barColor }} />
          {markers.map(m => (
            <span
              key={m}
              aria-hidden
              className="absolute top-0 bottom-0 w-px"
              style={{ left: `${Math.min(100, Math.max(0, m))}%`, background: m >= badMark ? rt.colors.bad : rt.colors.warn }}
            />
          ))}
        </div>
      </div>
    );
  }

  if (kind === 'heatmap') {
    const pts = data.points ?? [];
    if (pts.length === 0) return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
    const xs = [...new Set(pts.map(p => String(p.x)))].slice(0, staticMode ? 24 : 12);
    const ys = [...new Set(pts.map(p => String(p.y)))].slice(0, staticMode ? 16 : 8);
    const vals = pts.map(p => p.value).filter((v): v is number => typeof v === 'number' && Number.isFinite(v));
    const minVal = vals.length > 0 ? Math.min(...vals) : 0;
    const maxVal = Math.max(1e-6, ...(vals.length > 0 ? vals : [0]));
    const seq = rt.colors.sequential;
    const colorFor = (v: number) => {
      const ratio = Math.min(1, Math.max(0, (v - minVal) / Math.max(1e-6, maxVal - minVal)));
      const idx = Math.min(seq.length - 1, Math.floor(ratio * seq.length));
      return seq[idx];
    };

    if (staticMode) {
      const spanMs = xs.length > 1 ? Math.abs(Number(xs[xs.length - 1]) - Number(xs[0])) : 3_600_000;
      const formatX = (raw: string) =>
        data.time_x && Number.isFinite(Number(raw)) ? formatAxisTime(Number(raw), timezone, spanMs) : raw;
      const padL = 78;
      const padR = 10;
      const padT = 8;
      const padB = 22;
      const svgW = 460;
      const rowH = 18;
      const svgH = Math.max(116, padT + padB + ys.length * rowH);
      const cw = (svgW - padL - padR) / Math.max(1, xs.length);
      const ch = (svgH - padT - padB) / Math.max(1, ys.length);
      return (
        <div className="flex flex-col gap-2">
          <svg viewBox={`0 0 ${svgW} ${svgH}`} className="block h-auto w-full" {...svgAriaProps}>
            {ys.map((yLabel, yi) => (
              <text
                key={`${yLabel}-${yi}`}
                x={padL - 6}
                y={padT + yi * ch + ch / 2 + 3.5}
                textAnchor="end"
                fill={rt.colors.muted}
                fontSize={11}
                fontFamily={rt.fontFamily}
              >
                {middleEllipsis(yLabel, 12)}
              </text>
            ))}
            {pts.map((p, idx) => {
              const xi = xs.indexOf(String(p.x));
              const yi = ys.indexOf(String(p.y));
              if (xi < 0 || yi < 0 || typeof p.value !== 'number') return null;
              return (
                <rect
                  key={idx}
                  x={padL + xi * cw + 1}
                  y={padT + yi * ch + 1}
                  width={Math.max(2, cw - 2)}
                  height={Math.max(2, ch - 2)}
                  fill={colorFor(p.value)}
                />
              );
            })}
            {xs.length > 0 && (
              <>
                <text x={padL} y={svgH - 4} textAnchor="start" fill={rt.colors.muted} fontSize={11} fontFamily={rt.fontFamily}>
                  {formatX(xs[0])}
                </text>
                {xs.length > 1 && (
                  <text x={svgW - padR} y={svgH - 4} textAnchor="end" fill={rt.colors.muted} fontSize={11} fontFamily={rt.fontFamily}>
                    {formatX(xs[xs.length - 1])}
                  </text>
                )}
              </>
            )}
          </svg>
          <div className="flex items-center justify-end gap-2 text-[11px] tabular-nums text-dim">
            <span>{formatMetricValue(minVal, data.unit)}</span>
            <span className="h-1.5 w-16" style={{ background: `linear-gradient(to right, ${seq[0]}, ${seq[seq.length - 1]})` }} />
            <span>{formatMetricValue(maxVal, data.unit)}</span>
          </div>
        </div>
      );
    }

    const cw = 360 / Math.max(1, xs.length);
    const ch = 120 / Math.max(1, ys.length);
    return (
      <svg viewBox="0 0 360 120" className="block h-auto w-full" {...svgAriaProps}>
        {pts.map((p, idx) => {
          const xi = xs.indexOf(String(p.x));
          const yi = ys.indexOf(String(p.y));
          if (xi < 0 || yi < 0 || typeof p.value !== 'number') return null;
          return (
            <rect
              key={idx}
              x={xi * cw + 1}
              y={yi * ch + 1}
              width={Math.max(2, cw - 2)}
              height={Math.max(2, ch - 2)}
              fill={colorFor(p.value)}
            />
          );
        })}
      </svg>
    );
  }

  if (kind === 'scatter') {
    const pts = staticMode ? (data.points ?? []) : (data.points ?? []).slice(0, 24);
    const numsX = pts.map(p => Number(p.x)).filter(Number.isFinite);
    const numsY = pts.map(p => Number(p.y)).filter(Number.isFinite);
    if (numsX.length === 0 || numsY.length === 0) return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
    const minX = Math.min(...numsX);
    const maxX = Math.max(minX + 1, ...numsX);
    const minY = Math.min(...numsY);
    const maxY = Math.max(minY + 1, ...numsY);
    return (
      <div className="flex flex-col gap-1.5">
        <svg viewBox="0 0 360 128" className="block h-auto w-full" {...svgAriaProps}>
          {staticMode &&
            [16, 60, 104].map(y => (
              <line key={y} className="report-chart-grid" x1={18} y1={y} x2={342} y2={y} stroke={rt.colors.grid} strokeWidth="1" />
            ))}
          {pts.map((p, idx) => (
            <circle
              key={idx}
              cx={18 + ((Number(p.x) - minX) / (maxX - minX)) * 324}
              cy={104 - ((Number(p.y) - minY) / (maxY - minY)) * 88}
              r="4.5"
              fill={rt.colors.categorical[idx % rt.colors.categorical.length]}
              fillOpacity="0.85"
            />
          ))}
        </svg>
        {staticMode && (
          <div className="flex items-center justify-between text-[11px] tabular-nums text-dim">
            <span>{`Y: ${formatMetricValue(minY, data.unit)} – ${formatMetricValue(maxY, data.unit)}`}</span>
            <span>{`${pts.length} ${t('chart.kinds.scatter')}`}</span>
          </div>
        )}
      </div>
    );
  }

  if (kind === 'sankey') {
    const links = staticMode ? (data.links ?? []) : (data.links ?? []).slice(0, 5);
    if (links.length === 0) return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
    const maxLink = Math.max(1e-6, ...links.map(l => Math.abs(l.value)));
    return (
      <div className="flex flex-col gap-1.5 text-xs">
        {links.map((l, idx) => (
          <div key={idx} className="flex flex-col gap-1 rounded bg-bg/50 px-2.5 py-1.5">
            <div className="flex items-center justify-between gap-2">
              <span className="truncate text-muted">{`${l.from} → ${l.to}`}</span>
              <span className="shrink-0 font-semibold tabular-nums text-fg">{formatNumber(l.value)}</span>
            </div>
            {staticMode && (
              <div className="h-1 overflow-hidden bg-panel-2">
                <div
                  className="h-full"
                  style={{
                    width: `${Math.max(4, Math.round((Math.abs(l.value) / maxLink) * 100))}%`,
                    background: rt.colors.categorical[idx % rt.colors.categorical.length],
                  }}
                />
              </div>
            )}
          </div>
        ))}
      </div>
    );
  }

  return null;
}
