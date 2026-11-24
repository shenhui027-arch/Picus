import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { formatClock, formatDateTime, formatNumber } from '../../../../lib/format';
import { readChartTheme, seriesColor, type ChartTheme } from '../../../../ui/chart/theme';
import { useTimezone } from '../../../incidents/time';
import { formatMetricValue, formatUnitLabel } from '../../format';
import { usePageLabels } from '../../labels';
import type { ChartBlockData } from '../../types';
import { usePageRenderContext } from '../RichText';
import { resolveLineSeriesVisuals } from './buildOption';

const cssVarTheme: ChartTheme = {
  bg: 'var(--color-bg)',
  panel: 'var(--color-panel)',
  panel2: 'var(--color-panel-2)',
  line: 'var(--color-line)',
  lineStrong: 'var(--color-line-strong)',
  text: 'var(--color-fg)',
  muted: 'var(--color-muted)',
  dim: 'var(--color-dim)',
  accent: 'var(--color-accent-fg)',
  ok: 'var(--color-ok)',
  warn: 'var(--color-warn)',
  danger: 'var(--color-bad)',
  bar: 'var(--color-bar)',
  series: [
    'var(--color-series-1)',
    'var(--color-series-2)',
    'var(--color-series-3)',
    'var(--color-series-4)',
    'var(--color-series-5)',
    'var(--color-series-6)',
  ],
  fontSans: 'var(--font-sans)',
  fontMono: 'var(--font-mono)',
};

function formatAxisTime(tsMs: number, timezone: string | undefined, includeDate: boolean): string {
  const iso = new Date(tsMs).toISOString();
  if (!includeDate) return formatClock(iso, timezone, false);
  return formatDateTime(iso, timezone, {
    month: '2-digit',
    day: '2-digit',
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
  });
}

function niceRange(values: number[]): [number, number] {
  if (values.length === 0) return [0, 1];
  const rawMin = Math.min(...values);
  const rawMax = Math.max(...values);
  const lo = rawMin > 0 && rawMin < rawMax * 0.25 ? 0 : rawMin;
  const hi = rawMax === lo ? lo + 1 : rawMax;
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
  const theme = useMemo(() => (staticMode ? cssVarTheme : readChartTheme(null)), [staticMode]);
  const kind = data.kind ?? 'line';
  const kindLabel = t(`chart.kinds.${kind}`, { defaultValue: kind });
  const svgAriaProps = staticMode
    ? ({ role: 'img' as const, 'aria-label': kindLabel })
    : ({ 'aria-hidden': true as const });

  if (kind === 'line' || kind === 'area') {
    const series = data.series ?? [];
    const visuals = resolveLineSeriesVisuals(data, theme);
    const allPoints = series.flatMap(s => s.points);
    const timestamps = allPoints.map(([ts]) => ts);
    const validVals = allPoints.map(([, v]) => v).filter((v): v is number => v !== null && Number.isFinite(v));
    if (series.length === 0 || timestamps.length === 0 || validVals.length === 0) {
      return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
    }

    const minT = Math.min(...timestamps);
    const maxT = Math.max(...timestamps);
    const spanT = Math.max(1, maxT - minT);
    const includeDate = maxT - minT > 20 * 3_600_000;
    const axisUnits = data.axis_units;
    const hasAxis1 = Boolean(axisUnits && visuals.some(v => v.axis === 1));

    const vals0 = series
      .filter((_, i) => visuals[i].axis === 0)
      .flatMap(s => s.points.map(([, v]) => v).filter((v): v is number => v !== null && Number.isFinite(v)));
    const vals1 = hasAxis1
      ? series
          .filter((_, i) => visuals[i].axis === 1)
          .flatMap(s => s.points.map(([, v]) => v).filter((v): v is number => v !== null && Number.isFinite(v)))
      : [];

    const thresholdVal =
      data.threshold && data.threshold.state === 'ok' && typeof data.threshold.value === 'number'
        ? data.threshold.value
        : null;
    if (thresholdVal !== null) vals0.push(thresholdVal);

    const [min0, max0] = niceRange(vals0.length > 0 ? vals0 : validVals);
    const [min1, max1] = niceRange(vals1.length > 0 ? vals1 : [0, 1]);

    const w = 520;
    const h = staticMode ? (compact ? 156 : 196) : compact ? 148 : 176;
    const padL = 52;
    const padR = hasAxis1 ? 52 : 14;
    const padT = axisUnits ? (staticMode ? 26 : 18) : 10;
    const padB = 22;
    const axisFontSize = staticMode ? 8 : 10;
    const innerW = w - padL - padR;
    const innerH = h - padT - padB;

    const xOf = (ts: number) => padL + ((ts - minT) / spanT) * innerW;
    const yOf = (val: number, axis: 0 | 1) => {
      const [lo, hi] = axis === 1 ? [min1, max1] : [min0, max0];
      const span = Math.max(1e-9, hi - lo);
      return padT + (1 - (val - lo) / span) * innerH;
    };

    const filled = kind === 'area' || series.length === 1;
    const leftUnit = axisUnits ? axisUnits[0] : data.unit || visuals[0]?.unit;
    const rightUnit = axisUnits ? axisUnits[1] : undefined;
    const leftColor = axisUnits ? theme.danger : theme.dim;
    const rightColor = theme.accent;
    const hlStart = typeof data.highlight?.start === 'number' ? data.highlight.start : undefined;
    const hlEnd = typeof data.highlight?.end === 'number' ? data.highlight.end : undefined;

    return (
      <div className="flex flex-col gap-2">
        {staticMode && data.highlight?.text && (
          <p className="m-0 text-[11px] text-dim">{data.highlight.text}</p>
        )}
        <svg viewBox={`0 0 ${w} ${h}`} className="block h-auto w-full select-none overflow-visible" {...svgAriaProps}>
          {[0, 0.33, 0.67, 1].map((ratio, idx) => {
            const y = padT + ratio * innerH;
            const v0 = max0 - ratio * (max0 - min0);
            const v1 = max1 - ratio * (max1 - min1);
            return (
              <g key={idx}>
                <line className="report-chart-grid" x1={padL} y1={y} x2={w - padR} y2={y} stroke={staticMode ? theme.line : theme.panel2} strokeDasharray={staticMode ? undefined : '3 3'} strokeWidth="1" />
                <text x={padL - 6} y={y + 3} textAnchor="end" fill={leftColor} fontSize={axisFontSize} fontFamily={theme.fontMono}>
                  {formatMetricValue(v0, leftUnit)}
                </text>
                {hasAxis1 && (
                  <text x={w - padR + 6} y={y + 3} textAnchor="start" fill={rightColor} fontSize={axisFontSize} fontFamily={theme.fontMono}>
                    {formatMetricValue(v1, rightUnit)}
                  </text>
                )}
              </g>
            );
          })}

          {axisUnits && (
            <>
              <text x={staticMode ? padL : padL - 6} y={staticMode ? 12 : padT - 6} textAnchor={staticMode ? 'start' : 'end'} fill={leftColor} fontSize={axisFontSize} fontFamily={theme.fontMono}>
                {formatUnitLabel(leftUnit)}
              </text>
              {hasAxis1 && (
                <text x={w - padR + (staticMode ? 0 : 6)} y={staticMode ? 12 : padT - 6} textAnchor={staticMode ? 'end' : 'start'} fill={rightColor} fontSize={axisFontSize} fontFamily={theme.fontMono}>
                  {formatUnitLabel(rightUnit)}
                </text>
              )}
            </>
          )}

          {hlStart !== undefined && hlEnd !== undefined && (
            <rect
              x={Math.max(padL, xOf(hlStart))}
              y={padT}
              width={Math.max(2, Math.min(w - padR, xOf(hlEnd)) - Math.max(padL, xOf(hlStart)))}
              height={innerH}
              fill={theme.accent}
              fillOpacity="0.12"
            />
          )}
          {hlStart !== undefined && hlEnd === undefined && (
            <line
              x1={xOf(hlStart)}
              y1={padT}
              x2={xOf(hlStart)}
              y2={padT + innerH}
              stroke={theme.warn}
              strokeDasharray="3 3"
              strokeWidth="1.2"
            />
          )}

          {thresholdVal !== null && (
            <line
              x1={padL}
              y1={yOf(thresholdVal, 0)}
              x2={w - padR}
              y2={yOf(thresholdVal, 0)}
              stroke={theme.warn}
              strokeDasharray="4 3"
              strokeWidth="1.2"
            />
          )}

          {series.map((s, idx) => {
            const vis = visuals[idx];
            const segments: string[] = [];
            const areas: string[] = [];
            let cur: [number, number][] = [];
            const flush = () => {
              if (cur.length === 0) return;
              const cmd = cur.map(([x, y], i) => `${i === 0 ? 'M' : 'L'}${x.toFixed(1)} ${y.toFixed(1)}`).join(' ');
              segments.push(cmd);
              if (filled && idx === 0 && cur.length > 1) {
                const base = padT + innerH;
                areas.push(`${cmd} L${cur[cur.length - 1][0].toFixed(1)} ${base.toFixed(1)} L${cur[0][0].toFixed(1)} ${base.toFixed(1)} Z`);
              }
              cur = [];
            };
            for (const [ts, val] of s.points) {
              if (val === null || !Number.isFinite(val)) flush();
              else cur.push([xOf(ts), yOf(val, vis.axis)]);
            }
            flush();
            const dashArray = vis.dash === 'dashed' ? '5 3' : vis.dash === 'dotted' ? '2 2' : undefined;
            return (
              <g key={vis.name}>
                {areas.map((a, ai) => (
                  <path key={ai} d={a} fill={vis.color} fillOpacity={kind === 'area' ? 0.16 : 0.08} />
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

          {[0, 0.5, 1].map((ratio, idx) => {
            const ts = minT + ratio * spanT;
            const x = xOf(ts);
            const anchor = idx === 0 ? 'start' : idx === 2 ? 'end' : 'middle';
            return (
              <text key={idx} x={x} y={h - 4} textAnchor={anchor} fill={theme.dim} fontSize={axisFontSize} fontFamily={theme.fontMono}>
                {formatAxisTime(ts, timezone, includeDate)}
              </text>
            );
          })}
        </svg>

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
                <span className="font-mono font-semibold tabular-nums text-fg">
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
    const unit = data.unit || rawCats[0]?.unit;
    const isStacked = kind === 'stacked_bar' || Boolean(data.stack);
    const seriesNames = [...new Set(cats.map(c => c.series).filter((s): s is string => Boolean(s)))];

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
                <span className="w-28 shrink-0 truncate font-mono text-muted" title={row.label}>{row.label}</span>
                <div className="flex h-2.5 flex-1 overflow-hidden rounded-full bg-panel-2">
                  {seriesNames.map((sName, sIdx) => {
                    const val = row.map.get(sName) ?? 0;
                    if (val <= 0) return null;
                    const pct = (val / maxTotal) * 100;
                    return (
                      <div
                        key={sName}
                        className="h-full first:rounded-l-full last:rounded-r-full"
                        style={{ width: `${pct}%`, background: seriesColor(theme, sIdx) }}
                      />
                    );
                  })}
                </div>
                <span className="w-16 shrink-0 text-right font-mono font-semibold tabular-nums text-fg">
                  {formatMetricValue(row.total, unit)}
                </span>
              </div>
            ))}
          </div>
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-t border-panel-2/70 pt-2 text-[11px]">
            {seriesNames.map((sName, sIdx) => (
              <span key={sName} className="inline-flex items-center gap-1.5">
                <span aria-hidden className="size-2 shrink-0 rounded-sm" style={{ background: seriesColor(theme, sIdx) }} />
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
              <span className="w-28 shrink-0 truncate font-mono text-muted" title={c.label}>{c.label}</span>
              <div className="h-2 flex-1 overflow-hidden rounded-full bg-panel-2">
                <div
                  className="h-full rounded-full"
                  style={{ width: `${pct}%`, background: data.palette === 'rank' ? theme.accent : seriesColor(theme, idx) }}
                />
              </div>
              <span className="w-16 shrink-0 text-right font-mono font-semibold tabular-nums text-fg">
                {formatMetricValue(c.value, c.unit || unit)}
              </span>
            </div>
          );
        })}
      </div>
    );
  }

  if (kind === 'pie' || kind === 'donut') {
    const rawSlices = data.slices ?? [];
    const slices = staticMode ? rawSlices : rawSlices.slice(0, 5);
    const total = slices.reduce((sum, s) => sum + Math.max(0, s.value), 0);
    if (total <= 0) return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
    const r = 28;
    const circ = 2 * Math.PI * r;
    let offset = 0;
    const colorOf = (key: string | undefined, idx: number) =>
      key === 'pass' ? theme.ok : key === 'warn' ? theme.warn : key === 'fail' ? theme.danger : key === 'nodata' ? theme.lineStrong : seriesColor(theme, idx);

    return (
      <div className="flex items-center gap-5 py-2">
        <svg viewBox="0 0 80 80" className="size-24 shrink-0 -rotate-90" {...svgAriaProps}>
          {slices.map((s, idx) => {
            const len = (Math.max(0, s.value) / total) * circ;
            const el = (
              <circle
                key={idx}
                cx="40"
                cy="40"
                r={kind === 'donut' ? r : 18}
                fill="none"
                stroke={colorOf(s.key, idx)}
                strokeWidth={kind === 'donut' ? 11 : 36}
                strokeDasharray={`${len} ${circ}`}
                strokeDashoffset={-offset}
              />
            );
            offset += len;
            return el;
          })}
        </svg>
        <div className="flex min-w-0 flex-1 flex-col gap-1.5 text-xs">
          {slices.map((s, idx) => {
            const pct = Math.round((Math.max(0, s.value) / total) * 1000) / 10;
            return (
              <div key={idx} className="flex items-center justify-between gap-2">
                <span className="flex min-w-0 items-center gap-1.5">
                  <span className="size-2 shrink-0 rounded-full" style={{ background: colorOf(s.key, idx) }} />
                  <span className="truncate text-muted">{resolveSliceLabel(s.key, s.label)}</span>
                </span>
                <span className="shrink-0 font-mono font-semibold tabular-nums text-fg">
                  {formatMetricValue(s.value, s.unit || data.unit)}
                  {staticMode && <span className="ml-1.5 font-normal text-dim">{pct}%</span>}
                </span>
              </div>
            );
          })}
        </div>
      </div>
    );
  }

  if (kind === 'gauge' || kind === 'progress') {
    const val = typeof data.field?.value === 'number' ? data.field.value : null;
    const unit = data.field?.unit || data.unit;
    const pct = val === null ? 0 : Math.max(0, Math.min(100, unit === 'ratio' ? val * 100 : val));
    const thrVal =
      data.threshold && data.threshold.state === 'ok' && typeof data.threshold.value === 'number'
        ? data.threshold.value
        : null;
    const thrPct = thrVal === null ? null : unit === 'ratio' ? thrVal * 100 : thrVal;
    let gaugeColor = data.palette === 'capacity' ? theme.ok : theme.accent;
    if (thrPct !== null) {
      if (pct >= thrPct) gaugeColor = theme.danger;
      else if (pct >= thrPct * 0.8) gaugeColor = theme.warn;
      else gaugeColor = theme.ok;
    }
    return (
      <div className="flex items-center justify-center py-2">
        <svg viewBox="0 0 160 88" className="h-28 w-44" {...svgAriaProps}>
          <path d="M 24 72 A 56 56 0 0 1 136 72" fill="none" stroke={theme.panel2} strokeWidth="10" strokeLinecap="round" />
          <path
            d="M 24 72 A 56 56 0 0 1 136 72"
            fill="none"
            stroke={gaugeColor}
            strokeWidth="10"
            strokeLinecap="round"
            strokeDasharray={`${(pct / 100) * 175.9} 175.9`}
          />
          <text x="80" y="68" textAnchor="middle" fill={theme.text} fontSize="18" fontFamily={theme.fontMono} fontWeight="600">
            {val === null ? '—' : formatMetricValue(val, unit)}
          </text>
        </svg>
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

    if (staticMode) {
      const formatX = (raw: string) =>
        data.time_x && Number.isFinite(Number(raw))
          ? formatAxisTime(Number(raw), timezone, Number(xs.at(-1)) - Number(xs[0]) > 20 * 3_600_000)
          : raw;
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
                fill={theme.muted}
                fontSize={staticMode ? 8 : 9.5}
                fontFamily={theme.fontMono}
              >
                {yLabel.length > 11 ? `${yLabel.slice(0, 10)}…` : yLabel}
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
                  rx="2"
                  fill={theme.accent}
                  fillOpacity={0.14 + Math.min(1, Math.max(0, p.value / maxVal)) * 0.82}
                />
              );
            })}
            {xs.length > 0 && (
              <>
                <text x={padL} y={svgH - 4} textAnchor="start" fill={theme.dim} fontSize={staticMode ? 8 : 9.5} fontFamily={theme.fontMono}>
                  {formatX(xs[0])}
                </text>
                {xs.length > 1 && (
                  <text x={svgW - padR} y={svgH - 4} textAnchor="end" fill={theme.dim} fontSize={staticMode ? 8 : 9.5} fontFamily={theme.fontMono}>
                    {formatX(xs[xs.length - 1])}
                  </text>
                )}
              </>
            )}
          </svg>
          <div className="flex items-center justify-end gap-2 font-mono text-[10.5px] tabular-nums text-dim">
            <span>{formatMetricValue(minVal, data.unit)}</span>
            <span className="h-1.5 w-16 rounded-full" style={{ background: `linear-gradient(to right, ${theme.panel2}, ${theme.accent})` }} />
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
          if (xi < 0 || yi < 0) return null;
          const v = typeof p.value === 'number' ? p.value : 0;
          return (
            <rect
              key={idx}
              x={xi * cw + 1}
              y={yi * ch + 1}
              width={Math.max(2, cw - 2)}
              height={Math.max(2, ch - 2)}
              rx="2"
              fill={theme.accent}
              fillOpacity={0.14 + Math.min(1, Math.max(0, v / maxVal)) * 0.82}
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
          {staticMode && (
            <>
              {[16, 60, 104].map(y => (
                <line key={y} className="report-chart-grid" x1={18} y1={y} x2={342} y2={y} stroke={theme.line} strokeWidth="1" />
              ))}
            </>
          )}
          {pts.map((p, idx) => (
            <circle
              key={idx}
              cx={18 + ((Number(p.x) - minX) / (maxX - minX)) * 324}
              cy={104 - ((Number(p.y) - minY) / (maxY - minY)) * 88}
              r="4.5"
              fill={seriesColor(theme, idx)}
              fillOpacity="0.85"
            />
          ))}
        </svg>
        {staticMode && (
          <div className="flex items-center justify-between font-mono text-[10.5px] tabular-nums text-dim">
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
      <div className="flex flex-col gap-1.5 text-xs font-mono">
        {links.map((l, idx) => (
          <div key={idx} className="flex flex-col gap-1 rounded bg-bg/50 px-2.5 py-1.5">
            <div className="flex items-center justify-between gap-2">
              <span className="truncate text-muted">{`${l.from} → ${l.to}`}</span>
              <span className="shrink-0 font-semibold text-fg">{formatNumber(l.value)}</span>
            </div>
            {staticMode && (
              <div className="h-1 overflow-hidden rounded-full bg-panel-2">
                <div
                  className="h-full rounded-full"
                  style={{
                    width: `${Math.max(4, Math.round((Math.abs(l.value) / maxLink) * 100))}%`,
                    background: seriesColor(theme, idx),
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
