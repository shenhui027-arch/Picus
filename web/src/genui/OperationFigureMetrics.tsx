import { useTranslation } from 'react-i18next';
import { isObject, type Json } from './format';
import { clock, domain, nameOf, numeric, reading, scalar, scope, stateOf, tone, unitOf, type Operation, type Rows } from './OperationFigureData';

function group(op: Operation, r: Json) {
  const unit = unitOf(op, r);
  const metric = scalar(r.metric) || (isObject(r.labels) ? scalar(r.labels.__name__ ?? r.labels.metric) : '');
  return unit ? 'unit:' + unit : 'metric:' + metric;
}

/** Each transport unit has its own numeric domain. Unknown metrics never borrow a declared unit. */
function scales(op: Operation, values: (r: Json) => unknown[], zero = true) {
  const groups = new Map<string, unknown[]>();
  for (const r of op.items) {
    const key = group(op, r);
    if (!groups.has(key)) groups.set(key, []);
    groups.get(key)!.push(...values(r));
  }
  const domains = new Map(Array.from(groups, ([key, numbers]) => [key, domain(numbers, zero)]));
  return (r: Json) => domains.get(group(op, r))!;
}

function Bar({ value, scale }: { value: unknown; scale: ReturnType<typeof domain> }) {
  if (!numeric(value)) return null;
  return <div className="picus-op-track" aria-hidden>
    <i className="bg-series-1" style={{ left: scale.left(Math.min(value, 0)), width: Math.abs(scale.position(value) - scale.position(0)) + '%' }} />
    {scale.min < 0 && <b style={{ left: scale.left(0) }} />}
  </div>;
}

const current = (r: Json) => [r.current, r.last, r.value].find(numeric);
const before = (r: Json) => [r.baseline, r.first].find(numeric);
const serviceMetrics = (r: Json) => 'rps' in r || 'error_rate' in r;
const serviceColumns = [
  { key: 'rps', unit: 'req/s', label: 'RPS' },
  { key: 'error_rate', unit: 'ratio', label: 'errorRate' },
];

export function Comparison({ op, order, row }: Rows) {
  const { t } = useTranslation('assistant');
  const scaleOf = scales(op, r => [current(r), before(r)]);
  const delta = (change: number, unit: string) => {
    if (unit !== 'ratio' && unit !== '%') return reading(change, unit, true);
    return reading(change, unit, true).replace(/%$/, ' ' + t('a2ui.ops.percentagePoints'));
  };
  const serviceScales = serviceColumns.map(c => domain(op.items.map(r => r[c.key]), true));
  return order.map(i => {
    const r = op.items[i], unit = unitOf(op, r), n = current(r), base = before(r), scale = scaleOf(r);
    const isRange = 'first' in r || 'last' in r;
    const pair = op.tool === 'query_apm' || 'baseline' in r || isRange;
    return <div key={i} className="picus-op-row" {...row(i)}>
      <div className="mb-1 flex flex-wrap items-baseline justify-between gap-x-2">
        <strong>{nameOf(r, i)}</strong><span className="text-muted">{scope(r)}</span>
      </div>
      {op.tool === 'get_service_overview' || serviceMetrics(r) ? serviceColumns.map((c, j) => <div key={c.key} className="picus-op-grid picus-op-compare">
        <span className="text-muted">{j ? t('a2ui.ops.errorRate') : c.label}</span>
        <div><Bar value={r[c.key]} scale={serviceScales[j]} /></div>
        <strong className="text-right">{reading(r[c.key], c.unit)}</strong>
      </div>) : <>
        <div className="picus-op-grid picus-op-compare">
          <span className="text-muted">{t(isRange ? 'a2ui.ops.latest' : 'a2ui.ops.current')}</span>
          <div className="picus-op-reference">
            <Bar value={n} scale={scale} />
            {numeric(base) && <i style={{ left: scale.left(base) }} />}
          </div>
          <strong className="text-right">{reading(n, unit)}</strong>
        </div>
        {pair && <div className="mt-1 flex flex-wrap justify-between gap-x-2 text-muted">
          <span>{t(isRange ? 'a2ui.ops.first' : 'a2ui.ops.baseline')} {reading(base, unit)}</span>
          <span>{t('a2ui.ops.delta')} {numeric(n) && numeric(base) ? delta(n - base, unit) : '—'}</span>
        </div>}
      </>}
    </div>;
  });
}

export function Matrix({ op, order, row }: Rows) {
  const { t } = useTranslation('assistant');
  const services = op.tool === 'get_service_overview' || op.items.some(serviceMetrics);
  const columns = services ? serviceColumns : [
    { key: 'min', label: 'minimum', unit: '' }, { key: 'avg', label: 'average', unit: '' },
    { key: 'max', label: 'maximum', unit: '' }, { key: 'last', label: 'latest', unit: '' },
  ].filter(c => c.key === 'last' || op.items.some(r => numeric(r[c.key])));
  const value = (r: Json, key: string) => key === 'last' ? current(r) : r[key];
  const header = columns.map(c => c.key === 'rps' ? c.label : t('a2ui.ops.' + c.label));
  const byColumn = columns.map(c => scales(op, r => [value(r, c.key)]));
  const style = { gridTemplateColumns: 'minmax(0,1.6fr) repeat(' + (columns.length + Number(services)) + ',minmax(0,1fr))' };
  return <>
    <div className="picus-op-grid picus-op-head picus-op-matrix" style={style}>
      <span>{services && t('a2ui.ops.service')}</span>
      {header.map(label => <span key={label}>{label}</span>)}
      {services && <span>{t('a2ui.ops.status')}</span>}
    </div>
    {order.map(i => {
      const r = op.items[i], state = stateOf(r);
      const target = row(i);
      return <div key={i} className="picus-op-row picus-op-grid picus-op-matrix" {...target} style={{ ...style, ...target?.style }}>
        <div><strong>{nameOf(r, i)}</strong><div className="text-muted">{scope(r)}</div></div>
        {columns.map((c, j) => {
          const n = value(r, c.key), scale = byColumn[j](r);
          const intensity = numeric(n) ? Math.abs(scale.position(n) - scale.position(0)) * .23 : 0;
          const color = c.key === 'error_rate' ? 'var(--color-plot-bad)' : 'var(--color-series-1)';
          return <div key={c.key} className="picus-op-cell"
            style={{ backgroundColor: 'color-mix(in srgb, ' + color + ' ' + intensity + '%, transparent)' }}>
            <span className="picus-op-cell-label">{header[j]} </span>
            {reading(n, c.unit || unitOf(op, r))}
          </div>;
        })}
        {services && <div className={tone(state)}><span className="picus-op-cell-label">{t('a2ui.ops.status')} </span>{state || '—'}</div>}
      </div>;
    })}
  </>;
}

// APM latency buckets are disjoint increments. Do not subtract adjacent counts or treat missing buckets as zero.
function bucketCount(r: Json) {
  if (!Array.isArray(r.points) || !r.points.length) return;
  let total = 0;
  for (const p of r.points) {
    if (!Array.isArray(p) || !numeric(p[0]) || !numeric(p[1])) return;
    total += p[1];
  }
  return total;
}

function bucketLabel(r: Json, previous?: Json) {
  const lower = previous?.upper_ms;
  if (r.upper_ms === null) return numeric(lower) ? '> ' + reading(lower, 'ms') : '+∞';
  if (!numeric(r.upper_ms)) return '—';
  return numeric(lower) ? '(' + reading(lower) + ', ' + reading(r.upper_ms) + '] ms' : '≤ ' + reading(r.upper_ms, 'ms');
}

export function Distribution({ op, order, row, timezone }: Rows) {
  const { t } = useTranslation('assistant');
  const buckets = op.tool === 'query_apm' && op.items.every(r => 'upper_ms' in r);
  const values = (r: Json) => buckets ? bucketCount(r) : current(r);
  const extent = scales(op, r => [r.min, r.max, r.avg], false);
  const bars = scales(op, r => [values(r)]);
  return <>
    {buckets && <div className="picus-op-head flex justify-between"><span>ms</span><span>{t('a2ui.ops.requests')}</span></div>}
    {order.map(i => {
      const r = op.items[i], scale = extent(r), unit = buckets ? '' : unitOf(op, r);
      return <div key={i} className="picus-op-row" {...row(i)}>
        {numeric(r.min) && numeric(r.max) && r.min <= r.max ? <>
          <div className="flex flex-wrap justify-between gap-x-2">
            <strong>{nameOf(r, i)}</strong>
            <span>{t('a2ui.ops.average')} {reading(r.avg, unit)}</span>
          </div>
          <div className="picus-op-whisker" aria-hidden>
            <i style={{ left: scale.left(r.min), width: scale.position(r.max) - scale.position(r.min) + '%' }} />
            {numeric(r.avg) && <b style={{ left: scale.left(r.avg) }} />}
          </div>
          <div className="flex flex-wrap justify-between gap-x-2 text-muted">
            <span>{t('a2ui.ops.minimum')} {reading(r.min, unit)}</span>
            <span>{t('a2ui.ops.maximum')} {reading(r.max, unit)}</span>
          </div>
        </> : <div className="picus-op-grid picus-op-bin">
          <div>{buckets ? bucketLabel(r, op.items[i - 1]) : nameOf(r, i)}
            {!buckets && <div className="text-muted">{clock(r.time, timezone)}</div>}</div>
          <div><Bar value={values(r)} scale={bars(r)} /></div>
          <strong className="text-right">{reading(values(r), unit)}</strong>
        </div>}
      </div>;
    })}
  </>;
}
