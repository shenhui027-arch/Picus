import { ArrowRight, CornerDownRight } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { isObject } from './format';
import { clock, domain, eventTime, join, nameOf, numeric, reading, scalar, stateOf, tone, unitOf, type Rows } from './OperationFigureData';

export function Waterfall({ op: { items }, order, row }: Rows) {
  const { t } = useTranslation('assistant');
  const scale = domain(items.flatMap(r => numeric(r.offset_ms) && numeric(r.duration_ms) && r.duration_ms >= 0
    ? [r.offset_ms, r.offset_ms + r.duration_ms] : []), true);
  const spans = new Map(items.filter(r => r.span_id).map(r => [r.span_id, r.parent_id]));
  function depth(id: unknown) {
    const seen = new Set();
    while (spans.has(id) && !seen.has(id)) {
      seen.add(id);
      id = spans.get(id);
    }
    return Math.min(4, seen.size);
  }
  return <>
    {scale.max > scale.min && <div className="picus-op-grid picus-op-waterfall picus-op-head">
      <span>{t('a2ui.ops.service')}</span>
      <div className="flex justify-between"><span>{reading(scale.min, 'ms')}</span><span>{reading(scale.max, 'ms')}</span></div>
      <span className="text-right">ms</span>
    </div>}
    {order.map(i => {
      const r = items[i], state = stateOf(r), indent = depth(r.parent_id);
      const start = r.offset_ms, duration = r.duration_ms;
      return <div key={i} className="picus-op-row picus-op-grid picus-op-waterfall" {...row(i)}>
        <div style={{ paddingInlineStart: indent * .5 + 'rem' }}>
          <div className="font-medium">{indent > 0 && <CornerDownRight aria-hidden size={12} className="mr-1 inline text-muted" />}
            {scalar(r.service) || scalar(r.span_id) || '—'}</div>
          <div className="text-muted">{scalar(r.operation)}</div>
        </div>
        <div className="picus-op-span">
          {numeric(start) && numeric(duration) && duration >= 0 && scale.max > scale.min &&
            <i className={state === 'error' ? 'bg-plot-bad' : 'bg-series-1'}
              style={{ left: scale.left(start), width: duration / (scale.max - scale.min) * 100 + '%' }} />}
          {numeric(start) && <span className="text-muted">{t('a2ui.ops.offset')} {reading(start, 'ms')}</span>}
        </div>
        <div className="text-right"><strong>{reading(duration, 'ms')}</strong><div className={tone(state)}>{state}</div></div>
      </div>;
    })}
  </>;
}

export function Logs({ op, order, row, timezone }: Rows) {
  return order.map(i => {
    const r = op.items[i], state = stateOf(r);
    return <div key={i} className="picus-op-row picus-op-log" {...row(i)}>
      <div className="flex flex-wrap gap-x-2">
        <time className="text-muted">{clock(r.time, timezone)}</time>
        <strong className={tone(state)}>{state}</strong>
        <span>{scalar(r.service)}</span>
        {scalar(r.trace_id) && <code className="text-muted">{scalar(r.trace_id)}</code>}
      </div>
      <code className="block whitespace-pre-wrap">{scalar(r.line) || '—'}</code>
    </div>;
  });
}

export function Dependencies({ op: { items }, order, row }: Rows) {
  const [active, setActive] = useState<number>();
  // Only explicit node IDs establish an adjacent edge. Names are not globally unique.
  const connected = active == null || !items[active] ? [] : [items[active].from_id, items[active].to_id].map(scalar).filter(Boolean);
  return order.map(i => {
    const r = items[i], state = stateOf(r);
    const endpoint = (name: unknown, id: unknown) => <div className={connected.includes(scalar(id)) ? 'text-accent-text' : ''}>
      <strong>{scalar(name) || scalar(id) || '—'}</strong>
      {scalar(name) && scalar(id) && <div className="text-muted">#{scalar(id)}</div>}
    </div>;
    return <div key={i} className="picus-op-row picus-op-grid picus-op-edge"
      onMouseEnter={() => setActive(i)} onMouseLeave={() => setActive(undefined)}
      onFocus={() => setActive(i)} onBlur={() => setActive(undefined)} {...row(i)}>
      {endpoint(r.from, r.from_id)}
      <div className="text-center">
        <div>{scalar(r.relation)}</div>
        <div className="picus-op-arrow" aria-hidden><ArrowRight size={14} /></div>
        <div className={tone(state)}>{state}</div>
      </div>
      {endpoint(r.to, r.to_id)}
    </div>;
  });
}

export function Timeline({ op, order, row, timezone }: Rows) {
  const { t } = useTranslation('assistant');
  return order.map(i => {
    const r = op.items[i];
    const end = clock(r.up_at ?? r.ended_at ?? r.finished_at, timezone);
    return <div key={i} className="picus-op-row picus-op-time" {...row(i)}>
      <div className="flex flex-wrap items-baseline justify-between gap-x-2">
        <strong>{nameOf(r, i)}</strong>
        {numeric(r.downtime_seconds) && <span>{t('a2ui.ops.downtime')} {reading(r.downtime_seconds, 's')}</span>}
      </div>
      <div className="text-muted">{join(r.host, r.form, r.reason, r.trigger, r.precision, r.type, stateOf(r))}</div>
      <time>{clock(eventTime(r), timezone) || '—'}{end && <> – {end}</>}</time>
    </div>;
  });
}

export function Changes({ op, order, row, timezone }: Rows) {
  return order.map(i => {
    const r = op.items[i], state = stateOf(r);
    return <div key={i} className="picus-op-row picus-op-grid picus-op-change" {...row(i)}>
      <div>
        <strong>{nameOf(r, i)}</strong>
        <div className="text-muted">{join(r.type, r.id)}</div>
      </div>
      <div>
        {(r.from_version != null || r.to_version != null) && <div className="flex items-center gap-1 font-mono">
          <span>{scalar(r.from_version) || '—'}</span><ArrowRight size={14} aria-hidden className="shrink-0 text-muted" />
          <span>{scalar(r.to_version) || '—'}</span>
        </div>}
        <time className="text-muted">{join(clock(eventTime(r), timezone), clock(r.finished_at, timezone)) || '—'}</time>
      </div>
      <strong className={tone(state) + ' text-right'}>{state || '—'}</strong>
    </div>;
  });
}

export function Candidates({ op, order, row }: Rows) {
  const { t } = useTranslation('assistant');
  return order.map(i => {
    const r = op.items[i];
    const supports = Array.isArray(r.supports) ? r.supports.filter(isObject).map(v => join(v.signal, v.text)).filter(Boolean) : [];
    const against = Array.isArray(r.against) ? r.against.map(scalar).filter(Boolean) : [];
    return <div key={i} className="picus-op-row" {...row(i)}>
      <div className="flex flex-wrap items-baseline gap-x-2">
        <code className="text-accent-text">{scalar(r.id)}</code>
        <strong>{scalar(r.object) || '—'}</strong><span className="text-muted">{scalar(r.kind)}</span>
      </div>
      {(supports.length > 0 || against.length > 0) && <div className="picus-op-grid picus-op-reasons">
        {[supports, against].map((values, side) => <div key={side}>
          <div className="text-muted">{t(side ? 'a2ui.ops.against' : 'a2ui.ops.supports')}</div>
          {values.length ? values.map((text, j) => <div key={j}>{text}</div>) : '—'}
        </div>)}
      </div>}
    </div>;
  });
}

export function Hotspots({ op, order, row }: Rows) {
  const { t } = useTranslation('assistant');
  const max = Math.max(0, ...op.items.map(r => r.self).filter(numeric));
  return order.map((i, rank) => {
    const r = op.items[i], unit = unitOf(op, r);
    return <div key={i} className="picus-op-row picus-op-grid picus-op-hotspot" {...row(i)}>
      <span className="text-right text-muted">{rank + 1}</span>
      <div>
        <code>{nameOf(r, i)}</code>
        {numeric(r.self) && r.self >= 0 && max > 0 && <div className="picus-op-track mt-1" aria-hidden>
          <i className="bg-series-2" style={{ width: r.self / max * 100 + '%' }} />
        </div>}
      </div>
      <div className="text-right">{t('a2ui.ops.self')} <strong>{reading(r.self, unit)}</strong>
        {numeric(r.total) && <div className="text-muted">{t('a2ui.ops.total')} {reading(r.total, unit)}</div>}
      </div>
    </div>;
  });
}
