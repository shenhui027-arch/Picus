import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { formatDuration, formatTime, type TimeRange } from './common';
import type { ApmHeatmapBucket } from './apmApi';
import { usePaletteKey } from '../../ui/useColorMode';
import { RangePick } from '../../ui/chart/RangePick';
import { readChartTheme, type ChartTheme } from '../../ui/chart/theme';

interface LatencyCell extends TimeRange {
  minMs: number;
  maxMs: number | null;
  count: number | null;
}

interface HoveredCell extends LatencyCell {
  colIdx: number;
  rowIdx: number;
  px: number;
  py: number;
}

export function buildLatencyGrid(buckets: ApmHeatmapBucket[], window: [number, number], stepSec: number) {
  const [first, last] = window;
  // The backend aligns range samples to the window end. Each sample covers (end - step, end].
  const length = Math.max(1, Math.floor((last - first) / 1000 / stepSec));
  const columns = Array.from({ length }, (_, index) => {
    const end = last / 1000 - (length - 1 - index) * stepSec;
    return { start: end - stepSec, end };
  });
  const sorted = [...buckets].sort((a, b) => (a.upper_ms ?? Infinity) - (b.upper_ms ?? Infinity));
  let maxCount = 0;
  const rows = sorted.map((bucket, index) => {
    const values = new Map(bucket.points);
    const counts = columns.map(({ end }) => {
      const value = values.get(Math.round(end * 1000));
      if (value == null || !Number.isFinite(value) || value < 0) return null;
      maxCount = Math.max(maxCount, value);
      return value;
    });
    return { minMs: sorted[index - 1]?.upper_ms ?? 0, maxMs: bucket.upper_ms, counts };
  });
  return { columns, rows, maxCount };
}

export function latencyCell(grid: ReturnType<typeof buildLatencyGrid>, colIdx: number, rowIdx: number): LatencyCell {
  const { minMs, maxMs, counts } = grid.rows[rowIdx];
  return { ...grid.columns[colIdx], minMs, maxMs, count: counts[colIdx] };
}

export function latencyCellPaint(theme: Pick<ChartTheme, 'panel2' | 'accent'>, count: number, maxCount: number) {
  if (count === 0) return { color: theme.panel2, opacity: 1 };
  // Log scaling lifts low-volume tail latency cells so occasional slow outliers remain visible.
  return { color: theme.accent, opacity: 0.3 + 0.7 * (Math.log1p(count) / Math.log1p(maxCount)) };
}

/**
 * Duration-bucket × time-slot heatmap backed by Canvas. Clicking a cell triggers `onSelectCell`
 * (e.g. jump to Traces for that bucket). A horizontal selection offers zoom separately.
 */
export function LatencyHeatmap({
  subject,
  buckets,
  window: sampleWindow,
  stepSec,
  height = 180,
  onZoom,
  onSelectCell,
}: {
  subject?: string;
  buckets: ApmHeatmapBucket[];
  window: [number, number];
  stepSec: number;
  height?: number;
  onZoom?: (next: TimeRange) => void;
  onSelectCell?: (cell: LatencyCell) => void;
}) {
  const { t } = useTranslation('telemetry');
  const timeZone = useTimezone();
  const palette = usePaletteKey();
  const wrapRef = useRef<HTMLDivElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const [hover, setHover] = useState<HoveredCell | null>(null);
  const [canvasWidth, setCanvasWidth] = useState(360);

  const grid = useMemo(() => buildLatencyGrid(buckets, sampleWindow, stepSec), [buckets, sampleWindow, stepSec]);

  const pad = { top: 8, right: 12, bottom: 26, left: 64 };
  const minWidth = 180;
  const columnAt = (x: number, width: number) => {
    const plotW = Math.max(minWidth, width) - pad.left - pad.right;
    return Math.max(0, Math.min(grid.columns.length - 1, Math.ceil(((x - pad.left) / plotW) * grid.columns.length) - 1));
  };

  useEffect(() => {
    const canvas = canvasRef.current;
    const wrap = wrapRef.current;
    if (!canvas || !wrap) return;

    const draw = () => {
      const width = Math.max(wrap.clientWidth, minWidth);
      setCanvasWidth(prev => (prev === width ? prev : width));
      const dpr = window.devicePixelRatio || 1;
      canvas.width = Math.floor(width * dpr);
      canvas.height = Math.floor(height * dpr);
      canvas.style.width = `${width}px`;
      canvas.style.height = `${height}px`;

      const ctx = canvas.getContext('2d');
      if (!ctx) return;
      ctx.setTransform(dpr, 0, 0, dpr, 0, 0);
      ctx.clearRect(0, 0, width, height);

      const theme = readChartTheme(wrap);

      const plotW = width - pad.left - pad.right;
      const plotH = Math.max(40, height - pad.top - pad.bottom);

      ctx.strokeStyle = theme.panel2;
      ctx.lineWidth = 1;

      const cols = grid.columns.length;
      const rowCount = grid.rows.length;
      if (cols === 0 || rowCount === 0) return;

      const cellW = plotW / cols;
      const cellH = plotH / rowCount;

      for (let r = 0; r < rowCount; r += 1) {
        const y = pad.top + plotH - (r + 1) * cellH;
        const row = grid.rows[r];
        for (let c = 0; c < cols; c += 1) {
          const v = row.counts[c];
          if (v === null) continue;
          const { color, opacity } = latencyCellPaint(theme, v, grid.maxCount);
          ctx.fillStyle = color;
          ctx.globalAlpha = opacity;
          const x = pad.left + c * cellW;
          ctx.fillRect(x + 0.5, y + 0.5, Math.max(1, cellW - 1), Math.max(1, cellH - 1));
        }
      }
      ctx.globalAlpha = 1;

      // Axes & sparse labels
      ctx.fillStyle = theme.dim;
      ctx.font = `11px ${theme.fontSans}`;
      ctx.textBaseline = 'middle';
      ctx.textAlign = 'right';
      const yStep = Math.max(1, Math.ceil(rowCount / 5));
      for (let r = 0; r < rowCount; r += yStep) {
        const row = grid.rows[r];
        const y = pad.top + plotH - (r + 0.5) * cellH;
        const label = row.maxMs === null ? `>${formatDuration(row.minMs)}` : formatDuration(row.maxMs);
        ctx.fillText(label, pad.left - 8, y);
      }

      ctx.textBaseline = 'top';
      ctx.textAlign = 'center';
      const xStep = Math.max(1, Math.ceil(cols / 6));
      for (let c = 0; c < cols; c += xStep) {
        const ts = grid.columns[c].end * 1000;
        const x = pad.left + (c + 0.5) * cellW;
        ctx.fillText(formatTime(ts, timeZone, 'minute'), x, pad.top + plotH + 6);
      }
    };

    draw();
    const observer = new ResizeObserver(draw);
    observer.observe(wrap);
    return () => observer.disconnect();
  }, [palette, grid, height, timeZone, minWidth, pad.bottom, pad.left, pad.right, pad.top]);

  const locateCell = (clientX: number, clientY: number): HoveredCell | null => {
    const wrap = wrapRef.current;
    if (!wrap || grid.rows.length === 0) return null;
    const rect = wrap.getBoundingClientRect();
    const px = clientX - rect.left;
    const py = clientY - rect.top;
    const plotW = Math.max(minWidth, wrap.clientWidth) - pad.left - pad.right;
    const plotH = Math.max(40, height - pad.top - pad.bottom);
    if (px < pad.left || px > pad.left + plotW || py < pad.top || py > pad.top + plotH) return null;
    const colIdx = columnAt(px, wrap.clientWidth);
    const fromTop = Math.floor(((py - pad.top) / plotH) * grid.rows.length);
    const rowIdx = Math.min(grid.rows.length - 1, Math.max(0, grid.rows.length - 1 - fromTop));
    return { ...latencyCell(grid, colIdx, rowIdx), colIdx, rowIdx, px, py };
  };

  const selectCell = (clientX: number, clientY: number) => {
    const cell = locateCell(clientX, clientY);
    if (cell?.count != null && cell.count > 0) onSelectCell?.(cell);
  };

  const wrapWidth = canvasWidth;
  const flipLeft = hover !== null && hover.px > wrapWidth * 0.6;
  const hoverRect = hover && grid.columns.length > 0 && grid.rows.length > 0
    ? (() => {
        const plotW = Math.max(minWidth, canvasWidth) - pad.left - pad.right;
        const plotH = Math.max(40, height - pad.top - pad.bottom);
        const cellW = plotW / grid.columns.length;
        const cellH = plotH / grid.rows.length;
        return {
          left: pad.left + hover.colIdx * cellW + 0.5,
          top: pad.top + plotH - (hover.rowIdx + 1) * cellH + 0.5,
          width: Math.max(2, cellW - 1),
          height: Math.max(2, cellH - 1),
        };
      })()
    : null;

  return (
    <div className="px-3 pb-3 pt-2">
      <div
        ref={wrapRef}
        className="relative cursor-crosshair select-none"
        style={{ height }}
        onMouseMove={e => setHover(locateCell(e.clientX, e.clientY))}
        onClick={e => selectCell(e.clientX, e.clientY)}
        onMouseLeave={() => setHover(null)}
      >
        <canvas ref={canvasRef} role="img" aria-label={t('apm.charts.heatmap')} className="chart-wipe block h-full w-full" />
        {hoverRect && (
          <div
            aria-hidden
            className="pointer-events-none absolute border border-fg"
            style={hoverRect}
          />
        )}
        <RangePick source={`latency:${subject ?? ''}`} title={[subject, t('apm.charts.heatmap')].filter(Boolean).join(' · ')}
          style={pad} timeZone={timeZone} start={grid.columns[0].start * 1000} end={grid.columns.at(-1)!.end * 1000}
          step={stepSec * 1000} zoom={onZoom && ((from, to) => onZoom({ start: from / 1000, end: to / 1000 }))}
          unit="count"
          samples={(from, to) => grid.rows.flatMap(row => {
            const series = row.maxMs == null ? '>' + row.minMs + ' ms' : row.minMs + '–' + row.maxMs + ' ms';
            return row.counts.flatMap((value, i) => {
              const at = Math.round(grid.columns[i].end * 1000);
              return at > Math.round(from) && at <= Math.round(to) ? [{ at, value, series }] : [];
            });
          })}
          summarize={(from, to) => {
            const first = Math.round((from / 1000 - grid.columns[0].start) / stepSec);
            const last = Math.round((to / 1000 - grid.columns[0].start) / stepSec);
            return grid.rows.flatMap(row => {
              const values = row.counts.slice(first, last).filter(v => v != null);
              if (!values.length) return [];
              const bucket = row.maxMs == null ? `>${formatDuration(row.minMs)}` : `${formatDuration(row.minMs)} – ${formatDuration(row.maxMs)}`;
              const count = formatNumber(values.reduce((sum, value) => sum + value, 0), { maximumSignificantDigits: 4 });
              return [`${bucket} · ${t('apm.heatmap.count')} ${count} (${values.length}/${last - first})`];
            }).join('\n');
          }}
        />
        {hover && (
          <div
            role="tooltip"
            className="pointer-events-none absolute z-20 w-48 rounded-lg border border-line-strong bg-panel/95 px-2.5 py-1.5 text-[11px] shadow-float backdrop-blur-sm"
            style={{
              top: Math.max(4, Math.min(hover.py - 12, Math.max(8, height - 76))),
              ...(flipLeft ? { right: Math.max(8, wrapWidth - hover.px + 12) } : { left: Math.min(hover.px + 12, Math.max(8, wrapWidth - 200)) }),
            }}
          >
            <p className="font-mono text-[10px] text-dim tabular-nums">
              {formatTime(hover.start * 1000, timeZone, 'date')} – {formatTime(hover.end * 1000, timeZone)}
            </p>
            <p className="mt-0.5 flex items-center justify-between gap-2 text-muted">
              <span>{t('apm.heatmap.bucket')}</span>
              <span className="font-mono font-medium text-fg tabular-nums">
                {hover.maxMs === null ? `>${formatDuration(hover.minMs)}` : `${formatDuration(hover.minMs)} – ${formatDuration(hover.maxMs)}`}
              </span>
            </p>
            <p className="flex items-center justify-between gap-2 text-muted">
              <span>{t('apm.heatmap.count')}</span>
              <span className="font-mono font-medium text-fg tabular-nums">
                {hover.count === null ? t('apm.heatmap.noData') : formatNumber(hover.count, { maximumSignificantDigits: 4 })}
              </span>
            </p>
          </div>
        )}
      </div>
    </div>
  );
}
