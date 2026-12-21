import type { HTMLAttributes, RefAttributes, ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { formatDateTime, formatPercent } from '../lib/format';
import { useChartMark } from '../../packages/ui/src/chartSelection';
import './operations.css';

export const operationKinds = ['trace','logs','resources','dependencies','timeline','distribution',
  'comparison','evidence','forecast','matrix','flame','change'] as const;
type Kind = typeof operationKinds[number];
type Row = Record<string, unknown>;

export interface Operation {
  kind: Kind;
  tool: string;
  ref: string;
  captured_at: string;
  items: Row[];
  partial?: boolean;
  unit?: string;
  trace_id?: string;
}

const record = (x: unknown): x is Row => x != null && typeof x === 'object' && !Array.isArray(x);
const scalar = (v: unknown) => typeof v === 'string' || typeof v === 'number' ? String(v) : '';
const numeric = (v: unknown): v is number => typeof v === 'number' && Number.isFinite(v);

export function readOperation(value: unknown): Operation | undefined {
  if (!record(value) || !operationKinds.some(k => k === value.kind) || typeof value.tool !== 'string' || typeof value.ref !== 'string' || !value.ref
    || typeof value.captured_at !== 'string' || !Number.isFinite(Date.parse(value.captured_at))
    || !Array.isArray(value.items) || !value.items.length || value.items.length > 100 || !value.items.every(record)) return;
  return value as unknown as Operation;
}

function identity(r: Row) {
  if (r.from || r.to) return [scalar(r.from) || scalar(r.from_id) || '—', scalar(r.to) || scalar(r.to_id) || '—'].join(' → ');
  if (record(r.labels) && Object.keys(r.labels).length) return Object.entries(r.labels).map(([k,v]) => k + '=' + scalar(v)).join(' · ');
  return [r.service_label ?? r.service ?? r.name ?? r.title ?? r.object ?? r.component ?? r.skill_name ?? r.id,
    r.operation ?? r.metric ?? r.reason ?? r.form ?? r.kind ?? r.type].map(scalar).filter(Boolean).join(' · ');
}

function reading(r: Row) {
  return [r.duration_ms, r.error_rate, r.current, r.self, r.total, r.last, r.value, r.downtime_seconds].find(numeric);
}

function valueText(r: Row, unit?: string) {
  if (numeric(r.duration_ms)) return r.duration_ms + ' ms';
  if (numeric(r.error_rate)) return formatPercent(r.error_rate);
  if (numeric(r.downtime_seconds)) return r.downtime_seconds + ' s';
  const n = reading(r);
  return n == null ? '' : n + (unit ? ' ' + unit : '');
}

// Plot measured timestamps only. A missing sample breaks the stroke.
function Samples({ samples, gaps }: { samples: unknown[]; gaps: unknown }) {
  const breaks = Array.isArray(gaps) ? gaps.filter(record).map(g => Date.parse(scalar(g.start))) : [];
  const series = samples.map(p => Array.isArray(p) && typeof p[0] === 'string' ? [Date.parse(p[0]), p[1]] : []);
  const good = series.filter(([at,n]) => numeric(at) && numeric(n));
  if (!good.length) return null;
  const lo = Math.min(...good.map(p => p[1])), hi = Math.max(...good.map(p => p[1]));
  const start = Math.min(...good.map(p => p[0])), end = Math.max(...good.map(p => p[0]));
  let pen = false, previous = 0;
  const path = series.map(([at,n]) => {
    if (!numeric(at) || !numeric(n)) { pen = false; return ''; }
    if (breaks.some(gap => gap > previous && gap <= at)) pen = false;
    previous = at;
    const x = 2 + 196 * (at - start) / (end - start || 1);
    const y = hi === lo ? 12 : 21 - 18 * (n - lo) / (hi - lo);
    const command = (pen ? 'L' : 'M') + x + ',' + y + 'h0';
    pen = true;
    return command;
  }).join('');
  return <svg aria-hidden viewBox="0 0 200 24" preserveAspectRatio="none" className="h-6 w-full">
    <path d={path} fill="none" stroke="currentColor" strokeWidth={2} strokeLinecap="round" vectorEffect="non-scaling-stroke" />
  </svg>;
}

type Target = HTMLAttributes<HTMLDivElement> & RefAttributes<HTMLDivElement>;
export function OperationFigure({ op, title, frame, row, action }: {
  op: Operation; title?: string; frame?: Target; row: (i: number) => Target | undefined; action?: ReactNode;
}) {
  const { t } = useTranslation('assistant');
  const start = Math.min(0, ...op.items.map(r => numeric(r.offset_ms) ? r.offset_ms : 0));
  const end = Math.max(0, ...op.items.map(r => numeric(r.offset_ms) && numeric(r.duration_ms) ? r.offset_ms + r.duration_ms : 0));
  const values = op.items.flatMap(r => [reading(r), r.baseline].filter(numeric));
  const minimum = Math.min(0, ...values), maximum = Math.max(0, ...values);
  const scale = maximum - minimum;
  const position = (v: number) => (v - minimum) / scale * 100 + '%';
  return <div className="picus-op min-w-0 rounded-lg border border-line bg-panel p-3 text-xs text-fg" {...frame}>
    <header className="mb-2 flex flex-wrap items-center gap-x-2 gap-y-1">
      <strong className="mr-auto text-[13px]">{title || t('a2ui.ops.' + op.kind)}</strong>
      <code className="text-accent-text">{op.ref}</code>
      <span className="text-muted">{formatDateTime(op.captured_at, undefined)}</span>
      {op.partial && <span className="text-warn">{t('a2ui.ops.partial')}</span>}{action}
    </header>
    <div className="max-h-80 overflow-auto">
      {op.items.map((r, i) => {
        const state = scalar(r.level ?? r.status ?? r.state ?? r.outcome);
        const date = scalar(r.time ?? r.at ?? r.started_at ?? r.created_at);
        const name = identity(r);
        const n = reading(r);
        const offset = r.offset_ms;
        const rowTime = numeric(r.time) && op.tool === 'query_apm' ? formatDateTime(r.time, undefined)
          : date && Number.isFinite(Date.parse(date)) ? formatDateTime(date, undefined) : date;
        const label = [rowTime, r.namespace, r.environment ?? r.deployment_environment,
          numeric(r.rps) ? r.rps + ' req/s' : '', r.from_version, r.to_version].map(scalar).filter(Boolean).join(' · ');
        return <div key={i} className="picus-op-row" {...row(i)}>
          <div className="min-w-0">
            <div className="font-medium">{name || (op.items.length === 1 ? op.tool : '#' + (i + 1))}</div>
            {label && <div className="text-[11px] text-muted">{label}</div>}
          </div>
          <div className={/^(error|failed|down|disconnected)$/i.test(state) ? 'text-bad' : 'text-accent-text'}>
            {Array.isArray(r.samples) && r.samples.length ? <Samples samples={r.samples} gaps={r.data_gaps} />
              : op.kind === 'trace' && numeric(offset) && numeric(r.duration_ms) && end > start ?
                <div className="picus-op-track"><i style={{ left: (offset-start)/(end-start)*100+'%', width: r.duration_ms/(end-start)*100+'%' }} /></div>
              : numeric(n) && scale > 0 && op.kind !== 'trace' ?
                <div className="picus-op-track"><i style={{ left: position(Math.min(n, 0)), width: Math.abs(n)/scale*100+'%' }} />
                  {minimum < 0 && <b style={{ left: position(0) }} />}
                  {numeric(r.baseline) && <b style={{ left: position(r.baseline) }} />}</div>
              : <span>{scalar(r.line) ? '' : scalar(r.relation)}</span>}
          </div>
          <div className="text-right tabular-nums">
            <strong>{valueText(r, scalar(op.unit))}</strong>
            {state && <div className="text-muted">{state}</div>}
            {numeric(r.baseline) && <div className="text-muted">{t('a2ui.ops.baseline')} {r.baseline}</div>}
          </div>
          {scalar(r.line) && <code className="col-span-full whitespace-pre-wrap text-muted">{scalar(r.line)}</code>}
        </div>;
      })}
    </div>
  </div>;
}

export function EvidenceFigure({ value }: { value: unknown }) {
  const op = readOperation(value);
  const mark = useChartMark(op?.tool, op && [op.tool, op.ref, op.captured_at, op.trace_id].join(':'));
  if (!op) return null;
  return <OperationFigure op={op} row={i => mark(op.ref + ' · ' + (i+1), JSON.stringify(op.items[i]))} />;
}
