import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { dayKey, formatClock } from '../lib/format';
import { isObject, type Json } from './format';
import { clock, domain, nameOf, numeric, reading, unitOf, type Rows } from './OperationFigureData';

function sampleTime(value: unknown) {
  return typeof value === 'string' ? Date.parse(value) : NaN;
}

/** Rows are independent measurements. Neither their units nor their extrema are shared. */
export function samplePlot(r: Json) {
  const gaps = Array.isArray(r.data_gaps) ? r.data_gaps.filter(isObject) : [];
  const missing = gaps.map(g => sampleTime(g.start)).filter(numeric);
  const raw = Array.isArray(r.samples) ? r.samples : [];
  const samples = raw.map(p => Array.isArray(p) ? { at: sampleTime(p[0]), n: p[1] as unknown } : { at: NaN, n: null });
  const x = domain([...samples.map(p => p.at), ...missing, ...gaps.map(g => sampleTime(g.end))]);
  const y = domain([...samples.filter(p => numeric(p.at)).map(p => p.n), r.min, r.max]);
  let previous: number | undefined;
  const points = samples.flatMap(({ at, n }) => {
    if (!numeric(at) || !numeric(n)) {
      if (numeric(at)) missing.push(at);
      previous = undefined;
      return [];
    }
    const last = previous;
    const start = last == null || at <= last || missing.some(gap => last < gap && gap <= at);
    previous = at;
    return [{ at, n, start, x: x.position(at), y: 100 - y.position(n) }];
  });
  const path = points.map(p => (p.start ? 'M' : 'L') + p.x + ',' + p.y + 'h0').join('');
  return { x, y, points, path, missing: [...new Set(missing)] };
}

function SeriesRow({ op, index, row, timezone }: Omit<Rows, 'order'> & { index: number }) {
  const { t } = useTranslation('assistant');
  const [cursor, setCursor] = useState<number>();
  const r = op.items[index], unit = unitOf(op, r), forecast = op.kind === 'forecast';
  const { x, y, points, path, missing } = samplePlot(r);
  const current = cursor == null ? undefined : points[cursor];
  const latest = [r.last, r.value, points.at(-1)?.n].find(numeric);
  const dates = dayKey(x.min, timezone) !== dayKey(x.max, timezone) || dayKey(x.max, timezone) !== dayKey(op.captured_at, timezone);
  const target = row(index);
  const interval = forecast && numeric(r.lower) && numeric(r.upper) && r.lower <= r.upper
    ? { low: r.lower, high: r.upper } : undefined;
  return <div className="picus-op-row" tabIndex={path ? 0 : undefined} {...target}
    onKeyDownCapture={event => {
      if (!points.length || !['ArrowLeft', 'ArrowRight', 'Home', 'End'].includes(event.key)) return;
      event.preventDefault();
      event.stopPropagation();
      if (event.key === 'Home') setCursor(0);
      else if (event.key === 'End') setCursor(points.length - 1);
      else if (event.key === 'ArrowLeft') setCursor(Math.max(0, (cursor ?? points.length) - 1));
      else setCursor(Math.min(points.length - 1, (cursor ?? -1) + 1));
    }} onBlur={() => setCursor(undefined)}>
    <div className="flex flex-wrap items-baseline justify-between gap-x-2">
      <strong>{nameOf(r, index)}</strong>
      <div className="text-muted">{t(forecast ? 'a2ui.ops.forecast' : 'a2ui.ops.latest')} <strong className="text-fg">{reading(latest, unit)}</strong></div>
    </div>
    {path && <>
      <span className="sr-only">{t('a2ui.ops.sampleKeys')}</span>
      <div className="picus-op-series">
        <div className="picus-op-axis text-muted">
          <span>{reading(y.max, unit)}</span>{y.min !== y.max && <span>{reading(y.min, unit)}</span>}
        </div>
        <div className="min-w-0">
          <div className="picus-op-plot" onPointerLeave={() => setCursor(undefined)} onPointerMove={event => {
            const bounds = event.currentTarget.getBoundingClientRect();
            const pct = (event.clientX - bounds.left) / bounds.width * 100;
            const nearest = points.reduce((best, p, i) => Math.abs(p.x - pct) < Math.abs(points[best].x - pct) ? i : best, 0);
            setCursor(nearest);
          }}>
            <svg viewBox="0 0 100 100" preserveAspectRatio="none" aria-hidden>
              <path d={path} fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round"
                strokeDasharray={forecast ? '5 5' : undefined} vectorEffect="non-scaling-stroke" />
            </svg>
            {missing.map(at => <span className="picus-op-gap" key={at} style={{ left: x.left(at) }}
              title={t('a2ui.ops.missing') + ' · ' + clock(at, timezone)} />)}
            {points.map((p, i) => <span key={i} aria-hidden className="picus-op-point"
              data-active={cursor === i || undefined} style={{ left: p.x + '%', top: p.y + '%' }}
              data-sample-at={p.at} title={op.ref + ' · ' + clock(p.at, timezone) + ' · ' + reading(p.n, unit)} />)}
          </div>
          <div className="mt-1 flex justify-between gap-2 text-muted">
            <time>{formatClock(x.min, timezone, dates)}</time>
            {x.max !== x.min && <time className="text-right">{formatClock(x.max, timezone, dates)}</time>}
          </div>
        </div>
      </div>
    </>}
    <div className="flex flex-wrap justify-between gap-x-2 text-muted">
      <span aria-live="polite">
        {current ? <>{clock(current.at, timezone)} · <strong className="text-accent-text">{reading(current.n, unit)}</strong></>
          : path ? <>{t('a2ui.ops.samples')} {points.length}{numeric(r.points) && r.points !== points.length && ' / ' + r.points}</>
            : clock(r.time, timezone)}
      </span>
      {(missing.length > 0 || numeric(r.null_points) && r.null_points > 0) && <span className="text-warn">
        {t('a2ui.ops.missing')} {numeric(r.null_points) && r.null_points > 0 && r.null_points}
      </span>}
      {interval && <span>{t('a2ui.ops.interval')} {reading(interval.low, unit)} – {reading(interval.high, unit)}</span>}
    </div>
    {interval && !path && <div className="picus-op-whisker" aria-hidden>
      <i style={{ left: 0, width: '100%' }} />
      {numeric(latest) && latest >= interval.low && latest <= interval.high &&
        <b style={{ left: domain([interval.low, interval.high]).left(latest) }} />}
    </div>}
  </div>;
}

export function ResourceSeries({ op, row, order, timezone }: Rows) {
  return order.map(i => <SeriesRow key={i} op={op} index={i} row={row} timezone={timezone} />);
}
