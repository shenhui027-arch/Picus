import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { formatClock, formatDateTime, formatNumber } from '../../../../lib/format';
import { readChartTheme, seriesColor } from '../../../../ui/chart/theme';
import { formatMetricValue, formatUnitLabel } from '../../format';
import { usePageLabels } from '../../labels';
import type { ChartBlockData } from '../../types';
import { usePageRenderContext } from '../RichText';
import { resolveLineSeriesVisuals } from './buildOption';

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

/** Synchronous pure-SVG chart renderer for thumbnail previews (no ECharts async loading). */
export function PreviewChartSvg({
  data,
  compact,
}: {
  data: ChartBlockData;
  compact?: boolean;
}) {
  const { t } = useTranslation('reports');
  const { resolveSliceLabel } = usePageLabels();
  const { timezone: pageTz } = usePageRenderContext();
  const theme = useMemo(() => readChartTheme(null), []);
  const kind = data.kind ?? 'line';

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
    const h = compact ? 148 : 176;
    const padL = 52;
    const padR = hasAxis1 ? 52 : 14;
    const padT = axisUnits ? 18 : 10;
    const padB = 22;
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

    return (
      <div className="flex flex-col gap-2">
        <svg viewBox={`0 0 ${w} ${h}`} className="block h-auto w-full select-none overflow-visible" aria-hidden>
          {[0, 0.33, 0.67, 1].map((ratio, idx) => {
            const y = padT + ratio * innerH;
            const v0 = max0 - ratio * (max0 - min0);
            const v1 = max1 - ratio * (max1 - min1);
            return (
              <g key={idx}>
                <line x1={padL} y1={y} x2={w - padR} y2={y} stroke={theme.panel2} strokeDasharray="3 3" strokeWidth="1" />
                <text x={padL - 6} y={y + 3} textAnchor="end" fill={leftColor} fontSize="10" fontFamily={theme.fontMono}>
                  {formatMetricValue(v0, leftUnit)}
                </text>
                {hasAxis1 && (
                  <text x={w - padR + 6} y={y + 3} textAnchor="start" fill={rightColor} fontSize="10" fontFamily={theme.fontMono}>
                    {formatMetricValue(v1, rightUnit)}
                  </text>
                )}
              </g>
            );
          })}

          {axisUnits && (
            <>
              <text x={padL - 6} y={padT - 6} textAnchor="end" fill={leftColor} fontSize="10" fontFamily={theme.fontMono}>
                {formatUnitLabel(leftUnit)}
              </text>
              {hasAxis1 && (
                <text x={w - padR + 6} y={padT - 6} textAnchor="start" fill={rightColor} fontSize="10" fontFamily={theme.fontMono}>
                  {formatUnitLabel(rightUnit)}
                </text>
              )}
            </>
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
              <text key={idx} x={x} y={h - 4} textAnchor={anchor} fill={theme.dim} fontSize="10" fontFamily={theme.fontMono}>
                {formatAxisTime(ts, pageTz, includeDate)}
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
    const cats = (data.categories ?? []).slice(0, 6);
    if (cats.length === 0) return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
    const maxV = Math.max(1e-6, ...cats.map(c => Math.abs(c.value)));
    const unit = data.unit || cats[0]?.unit;
    return (
      <div className="flex flex-col gap-2">
        {cats.map((c, idx) => {
          const pct = Math.max(6, Math.round((Math.abs(c.value) / maxV) * 100));
          return (
            <div key={`${c.label}-${idx}`} className="flex items-center gap-2.5 text-xs">
              <span className="w-28 shrink-0 truncate font-mono text-muted">{c.label}</span>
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
    const slices = (data.slices ?? []).slice(0, 5);
    const total = slices.reduce((sum, s) => sum + Math.max(0, s.value), 0);
    if (total <= 0) return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
    const r = 28;
    const circ = 2 * Math.PI * r;
    let offset = 0;
    const colorOf = (key: string | undefined, idx: number) =>
      key === 'pass' ? theme.ok : key === 'warn' ? theme.warn : key === 'fail' ? theme.danger : key === 'nodata' ? theme.lineStrong : seriesColor(theme, idx);

    return (
      <div className="flex items-center gap-5 py-2">
        <svg viewBox="0 0 80 80" className="size-24 shrink-0 -rotate-90" aria-hidden>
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
          {slices.map((s, idx) => (
            <div key={idx} className="flex items-center justify-between gap-2">
              <span className="flex min-w-0 items-center gap-1.5">
                <span className="size-2 shrink-0 rounded-full" style={{ background: colorOf(s.key, idx) }} />
                <span className="truncate text-muted">{resolveSliceLabel(s.key, s.label)}</span>
              </span>
              <span className="shrink-0 font-mono font-semibold tabular-nums text-fg">
                {formatMetricValue(s.value, s.unit || data.unit)}
              </span>
            </div>
          ))}
        </div>
      </div>
    );
  }

  if (kind === 'gauge' || kind === 'progress') {
    const val = typeof data.field?.value === 'number' ? data.field.value : null;
    const unit = data.field?.unit || data.unit;
    const pct = val === null ? 0 : Math.max(0, Math.min(100, unit === 'ratio' ? val * 100 : val));
    return (
      <div className="flex items-center justify-center py-2">
        <svg viewBox="0 0 160 88" className="h-28 w-44" aria-hidden>
          <path d="M 24 72 A 56 56 0 0 1 136 72" fill="none" stroke={theme.panel2} strokeWidth="10" strokeLinecap="round" />
          <path
            d="M 24 72 A 56 56 0 0 1 136 72"
            fill="none"
            stroke={theme.ok}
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
    const xs = [...new Set(pts.map(p => String(p.x)))].slice(0, 12);
    const ys = [...new Set(pts.map(p => String(p.y)))].slice(0, 8);
    const maxVal = Math.max(1e-6, ...pts.map(p => (typeof p.value === 'number' ? p.value : 0)));
    const cw = 360 / Math.max(1, xs.length);
    const ch = 120 / Math.max(1, ys.length);
    return (
      <svg viewBox="0 0 360 120" className="block h-auto w-full" aria-hidden>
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
    const pts = (data.points ?? []).slice(0, 24);
    const numsX = pts.map(p => Number(p.x)).filter(Number.isFinite);
    const numsY = pts.map(p => Number(p.y)).filter(Number.isFinite);
    if (numsX.length === 0 || numsY.length === 0) return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
    const minX = Math.min(...numsX);
    const maxX = Math.max(minX + 1, ...numsX);
    const minY = Math.min(...numsY);
    const maxY = Math.max(minY + 1, ...numsY);
    return (
      <svg viewBox="0 0 360 120" className="block h-auto w-full" aria-hidden>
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
    );
  }

  if (kind === 'sankey') {
    const links = (data.links ?? []).slice(0, 5);
    if (links.length === 0) return <p className="m-0 text-xs text-dim">{t('blocks.missingData')}</p>;
    return (
      <div className="flex flex-col gap-1.5 text-xs font-mono">
        {links.map((l, idx) => (
          <div key={idx} className="flex items-center justify-between gap-2 rounded bg-bg/50 px-2.5 py-1">
            <span className="truncate text-muted">{`${l.from} → ${l.to}`}</span>
            <span className="shrink-0 font-semibold text-fg">{formatNumber(l.value)}</span>
          </div>
        ))}
      </div>
    );
  }

  return null;
}
