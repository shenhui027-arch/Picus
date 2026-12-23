import { drawRecord } from './drawing';
import { useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useChartMark } from '../../packages/ui/src/chartSelection';
import { formatDateTime } from '../lib/format';
import { Input } from '../ui/Input';
import { useFigureRows } from './figureTarget';
import { operationOrder, readOperation, type Operation, type Rows, type Target } from './OperationFigureData';
import { Candidates, Changes, Dependencies, Hotspots, Logs, Timeline, Waterfall } from './OperationFigureEvents';
import { Comparison, Distribution, Matrix } from './OperationFigureMetrics';
import { ResourceSeries } from './OperationFigureSeries';
import './operations.css';

export { operationKinds, readOperation, type Operation } from './OperationFigureData';

function Body(props: Rows) {
  switch (props.op.kind) {
    case 'trace': return <Waterfall {...props} />;
    case 'logs': return <Logs {...props} />;
    case 'resources':
    case 'forecast': return <ResourceSeries {...props} />;
    case 'dependencies': return <Dependencies {...props} />;
    case 'timeline': return <Timeline {...props} />;
    case 'distribution': return <Distribution {...props} />;
    case 'comparison': return <Comparison {...props} />;
    case 'evidence': return <Candidates {...props} />;
    case 'matrix': return <Matrix {...props} />;
    case 'flame': return <Hotspots {...props} />;
    case 'change': return <Changes {...props} />;
  }
}

export function OperationFigure({ op, title, frame, row, action, componentId, timezone }: {
  op: Operation; title?: string; frame?: Target; row?: Rows['row']; action?: ReactNode; componentId?: string; timezone?: string;
}) {
  const { t } = useTranslation('assistant');
  const caption = title || t('a2ui.ops.' + op.kind);
  const [filter, setFilter] = useState('');
  const order = operationOrder(op, filter);
  const label = caption + ' · ' + op.ref;
  const targets = useFigureRows(componentId ?? '', label, 'items', order);
  const positions = new Map(order.map((index, position) => [index, position]));
  const item = (index: number) => {
    const target: Target | undefined = (row ?? targets.row)(index);
    const entrance = drawRecord(positions.get(index) ?? 0);
    return { ...target, ...entrance, style: { ...target?.style, ...entrance.style } };
  };
  const results = (
    <>
      {op.kind === 'logs' && <div className="mb-2 flex items-center gap-2">
        <Input size="sm" type="search" value={filter} aria-label={t('a2ui.ops.searchLogs')} placeholder={t('a2ui.ops.searchLogs')}
          onChange={event => setFilter(event.target.value)} />
        <output className="shrink-0 text-muted">{order.length} / {op.items.length}</output>
      </div>}
      <div className="picus-op-scroll">
        {order.length ? <Body op={op} order={order} row={item} timezone={timezone} />
          : <div role="status" className="py-3 text-muted">{t('a2ui.ops.noMatches')}</div>}
      </div>
    </>
  );
  return <div className="picus-op min-w-0 rounded-lg border border-line bg-panel p-3 text-xs text-fg"
    role="group" data-operation={op.kind} data-evidence-ref={op.ref} aria-label={label} {...(componentId ? targets.frame : frame)}>
    <header className="mb-2 flex flex-wrap items-center gap-x-2 gap-y-1">
      <strong className="mr-auto text-[13px]">{caption}</strong>
      <code className="text-accent-text">{op.ref}</code>
      <time dateTime={op.captured_at} className="text-muted">{formatDateTime(op.captured_at, timezone)}</time>
      {op.partial && <span className="text-warn">{t('a2ui.ops.partial')}</span>}{action}
    </header>
    {componentId && op.kind === 'logs' && op.items.length > 3 ? (
      <details>
        <summary className="cursor-pointer text-accent-fg hover:underline">{t('a2ui.details', { count: op.items.length })}</summary>
        <div className="pt-2">{results}</div>
      </details>
    ) : results}
  </div>;
}

export function EvidenceFigure({ value, timezone }: { value: unknown; timezone?: string }) {
  const op = readOperation(value);
  const mark = useChartMark(op?.tool, op && [op.tool, op.ref, op.captured_at, op.trace_id].join(':'));
  if (!op) return null;
  return <OperationFigure key={op.ref + op.captured_at} op={op} timezone={timezone}
    row={i => mark(op.ref + ' · ' + (i + 1), JSON.stringify(op.items[i]))} />;
}
