import { useEffect, useRef, type CSSProperties } from 'react';
import { useTranslation } from 'react-i18next';
import { formatDateTime } from '../../lib/format';
import type { ChartCapture, ChartItem } from '../../../packages/ui/src/chartSelection';
import { useChartPick } from './useChartPick';
import { bindRangeGesture } from '../rangeGesture';

export interface RangePickSource {
  source: string;
  capture?: () => ChartCapture;
  filters?: Readonly<Record<string, string>>;
}

interface RangePickProps extends RangePickSource {
  /** The plot host must allow native vertical panning and pinch zoom. */
  horizontalTouch?: boolean;
  title: string;
  timeZone?: string;
  unit?: string;
  start: number;
  end: number;
  style: CSSProperties;
  summarize: (from: number, to: number) => string;
  samples?: (from: number, to: number) => ChartItem['samples'];
  zoom?: (from: number, to: number) => void;
  step?: number;
}

/** Positioned over the plot only. Its parent keeps native clicks and hover until a drag starts. */
export function RangePick(props: RangePickProps) {
  const pick = useChartPick(props.source, props.capture);
  const { t } = useTranslation('ui');
  const layer = useRef<HTMLSpanElement>(null);
  const draft = useRef<HTMLSpanElement>(null);
  const latest = useRef({ props, pick });
  latest.current = { props, pick };
  useEffect(() => {
    const surface = layer.current;
    const band = draft.current;
    const host = surface?.parentElement;
    if (!surface || !host || !band) return;
    let dragged = false;
    const clear = (event: MouseEvent) => {
      if (!event.altKey || !latest.current.pick.enabled) return;
      if (event.target instanceof Element && event.target.closest('[data-chart-point-picked]')) return;
      event.preventDefault();
      event.stopPropagation();
      latest.current.pick.clear();
    };
    const blockClick = (event: MouseEvent) => {
      if (!dragged || !event.detail) return;
      event.preventDefault();
      event.stopPropagation();
      dragged = false;
    };
    const preventLinkDrag = (event: DragEvent) => event.preventDefault();
    const detach = bindRangeGesture(host, down => {
      dragged = false;
      const rect = surface.getBoundingClientRect();
      if (!rect.width || down.clientX < rect.left || down.clientX > rect.right || down.clientY < rect.top || down.clientY > rect.bottom) return;
      const { props: view, pick: selection } = latest.current;
      const { start, end, step, zoom, timeZone } = view;
      if (!(end > start) || (!selection.enabled && !zoom)) return;
      const x = (e: PointerEvent) => Math.max(0, Math.min(rect.width, e.clientX - rect.left));
      const anchor = x(down);
      return {
        move(event) {
          const cursor = x(event);
          if (!dragged && Math.abs(anchor - cursor) < 4) return false;
          dragged = true;
          band.hidden = false;
          band.style.left = Math.min(cursor, anchor) + 'px';
          band.style.width = Math.abs(cursor - anchor) + 'px';
          return true;
        },
        finish(event) {
          band.hidden = true;
          if (!event || !dragged) return;
          const cursor = x(event);
          if (Math.abs(anchor - cursor) < 4) return;
          const a = Math.min(cursor, anchor) / rect.width * (end - start);
          const b = Math.max(cursor, anchor) / rect.width * (end - start);
          const from = start + (step ? Math.floor(a / step) * step : Math.floor(a));
          const to = Math.min(end, start + (step ? Math.ceil(b / step) * step : Math.ceil(b)));
          if (!selection.enabled) return zoom?.(from, to);
          const summary = view.summarize(from, to);
          if (!summary) return;
          const zone = timeZone || Intl.DateTimeFormat().resolvedOptions().timeZone;
          const clock = (ms: number) => formatDateTime(ms, zone, { timeStyle: 'medium' });
          const label = `${view.title} · ${clock(from)} – ${clock(to)}`;
          const detail = [`${view.title} · ${location.pathname}`, `${formatDateTime(from, zone)} – ${formatDateTime(to, zone)} ${zone}`, summary].join('\n');
          selection.select({ key: `${from}:${to}`, label, detail, range: [from, to], axis: 'time', timezone: zone, unit: view.unit,
            filters: view.filters, samples: view.samples?.(from, to) }, down.shiftKey,
            zoom ? { label: t('chart.zoomIn'), run: () => zoom(from, to) } : undefined);
        },
      };
    }, props.horizontalTouch);
    host.addEventListener('contextmenu', clear);
    host.addEventListener('dragstart', preventLinkDrag);
    host.addEventListener('click', blockClick, true);
    return () => {
      detach();
      host.removeEventListener('contextmenu', clear);
      host.removeEventListener('dragstart', preventLinkDrag);
      host.removeEventListener('click', blockClick, true);
    };
  }, [t, props.horizontalTouch]);

  const { start, end } = props;
  const pct = (ms: number) => (ms - start) * 100 / (end - start);
  const stripe = 'absolute inset-y-0 border-x border-accent-fg/70 bg-accent-fg/15';
  return (
    <span aria-hidden data-export-hide="" className="pointer-events-none absolute overflow-hidden print:hidden" style={props.style} ref={layer}>
      {pick.items.map(item => {
        if (!item.range) return null;
        const [from, to] = item.range;
        if (!(end > start && to > start && from < end)) return null;
        return <span key={item.key} className={stripe} style={{ left: `${pct(from)}%`, width: `${pct(to) - pct(from)}%` }} />;
      })}
      <span hidden ref={draft} className={stripe} />
    </span>
  );
}
