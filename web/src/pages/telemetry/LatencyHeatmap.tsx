import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { formatDuration, formatTime, useSiteTimezone, type TimeRange } from './common';
import type { ApmHeatmapBucket } from './apmApi';
import { readChartTheme } from '../../ui/chart/theme';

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

/** Resolves any CSS color expression into an RGB triple via an offscreen 1×1 canvas. */
function resolveRgb(color: string): [number, number, number] {
  if (/^#[0-9a-fA-F]{6}$/.test(color.trim())) {
    const h = color.trim();
    return [parseInt(h.slice(1, 3), 16), parseInt(h.slice(3, 5), 16), parseInt(h.slice(5, 7), 16)];
  }
  if (typeof document === 'undefined') return [109, 74, 255];
  const ctx = document.createElement('canvas').getContext('2d');
  if (!ctx) return [109, 74, 255];
  ctx.fillStyle = color;
  ctx.fillRect(0, 0, 1, 1);
  const data = ctx.getImageData(0, 0, 1, 1).data;
  return [data[0], data[1], data[2]];
}

function lerpColor(a: [number, number, number], b: [number, number, number], t: number, alpha = 1): string {
  const k = Math.max(0, Math.min(1, t));
  const r = Math.round(a[0] + (b[0] - a[0]) * k);
  const g = Math.round(a[1] + (b[1] - a[1]) * k);
  const bl = Math.round(a[2] + (b[2] - a[2]) * k);
  return `rgba(${r}, ${g}, ${bl}, ${alpha})`;
}

/**
 * Duration-bucket × time-slot heatmap backed by Canvas. Clicking a cell triggers `onSelectCell`
 * (e.g. jump to Traces for that bucket), and dragging horizontally triggers `onZoom`.
 */
export function LatencyHeatmap({
  buckets,
  window: sampleWindow,
  stepSec,
  height = 180,
  onZoom,
  onSelectCell,
}: {
  buckets: ApmHeatmapBucket[];
  window: [number, number];
  stepSec: number;
  height?: number;
  onZoom?: (next: TimeRange) => void;
  onSelectCell?: (cell: LatencyCell) => void;
}) {
  const { t } = useTranslation('telemetry');
  const timeZone = useSiteTimezone();
  const wrapRef = useRef<HTMLDivElement>(null);
  const canvasRef = useRef<HTMLCanvasElement>(null);
  const [hover, setHover] = useState<HoveredCell | null>(null);
  const [drag, setDrag] = useState<{ startX: number; currentX: number } | null>(null);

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
      const rgbLow = resolveRgb(theme.series[0]);
      const rgbMid = resolveRgb(theme.accent);
      const rgbWarn = resolveRgb(theme.warn);
      const rgbHigh = resolveRgb(theme.danger);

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
          // Log scaling lifts low-volume tail latency cells so occasional slow outliers remain visible.
          const ratio = v === 0 ? 0 : Math.log1p(v) / Math.log1p(grid.maxCount);
          const color =
            ratio < 0.35
              ? lerpColor(rgbLow, rgbMid, ratio / 0.35, 0.35 + ratio * 0.65)
              : ratio < 0.72
                ? lerpColor(rgbMid, rgbWarn, (ratio - 0.35) / 0.37, 0.85)
                : lerpColor(rgbWarn, rgbHigh, (ratio - 0.72) / 0.28, 0.95);
          ctx.fillStyle = v === 0 ? theme.panel2 : color;
          const x = pad.left + c * cellW;
          ctx.fillRect(x + 0.5, y + 0.5, Math.max(1, cellW - 1), Math.max(1, cellH - 1));
        }
      }

      if (hover) {
        const x = pad.left + hover.colIdx * cellW;
        const y = pad.top + plotH - (hover.rowIdx + 1) * cellH;
        ctx.strokeStyle = theme.text;
        ctx.lineWidth = 1.25;
        ctx.strokeRect(x + 0.5, y + 0.5, Math.max(2, cellW - 1), Math.max(2, cellH - 1));
      }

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
  }, [grid, height, timeZone, hover, minWidth, pad.bottom, pad.left, pad.right, pad.top]);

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

  const wrapWidth = wrapRef.current?.clientWidth ?? 360;
  const flipLeft = hover !== null && hover.px > wrapWidth * 0.6;

  return (
    <div className="px-3 pb-3 pt-2">
      <div
        ref={wrapRef}
        className={`relative select-none ${onZoom ? 'cursor-crosshair' : ''}`}
        style={{ height }}
        onMouseDown={e => {
          if (!onZoom || e.button !== 0) return;
          const rect = wrapRef.current?.getBoundingClientRect();
          if (!rect) return;
          setDrag({ startX: e.clientX - rect.left, currentX: e.clientX - rect.left });
        }}
        onMouseMove={e => {
          const rect = wrapRef.current?.getBoundingClientRect();
          if (drag && rect) {
            setDrag({ startX: drag.startX, currentX: e.clientX - rect.left });
          }
          setHover(locateCell(e.clientX, e.clientY));
        }}
        onMouseUp={e => {
          if (!drag) return;
          const wrap = wrapRef.current;
          if (!wrap) return;
          const rect = wrap.getBoundingClientRect();
          const x0 = Math.min(drag.startX, e.clientX - rect.left);
          const x1 = Math.max(drag.startX, e.clientX - rect.left);
          setDrag(null);
          if (x1 - x0 >= 8 && onZoom) {
            const start = grid.columns[columnAt(x0, wrap.clientWidth)].start;
            const end = grid.columns[columnAt(x1, wrap.clientWidth)].end;
            if (end > start) onZoom({ start, end });
            return;
          }
          if (x1 - x0 < 5) selectCell(e.clientX, e.clientY);
        }}
        onClick={e => {
          if (!onZoom && onSelectCell) selectCell(e.clientX, e.clientY);
        }}
        onMouseLeave={() => {
          setHover(null);
          setDrag(null);
        }}
      >
        <canvas ref={canvasRef} role="img" aria-label={t('apm.charts.heatmap')} className="block h-full w-full" />
        {drag && Math.abs(drag.currentX - drag.startX) >= 6 && (
          <div
            aria-hidden
            className="pointer-events-none absolute top-2 bottom-[26px] border border-accent-fg bg-accent/15"
            style={{
              left: Math.max(pad.left, Math.min(drag.startX, drag.currentX)),
              width: Math.abs(drag.currentX - drag.startX),
            }}
          />
        )}
        {hover && !drag && (
          <div
            role="tooltip"
            className="pointer-events-none absolute z-20 w-48 rounded-lg border border-line-strong bg-panel/95 px-2.5 py-1.5 text-[11px] shadow-xl backdrop-blur-sm"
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
