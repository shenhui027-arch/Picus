import { useContext } from 'react';
import { useTranslation } from 'react-i18next';
import { SourceContext, useSource } from './source';
import { useFigureRows } from './figureTarget';
import { OperationFigure, readOperation } from './OperationFigure';
import { SurfaceHost } from './host';

export function OperationView({ componentId, source, kind, title }: {
  componentId: string; source: string; kind: string; title?: string;
}) {
  const { t } = useTranslation('assistant');
  const id = useSource(componentId)?.component_id ?? componentId;
  const op = readOperation(useContext(SourceContext)?.operations?.[id]);
  const Trace = useContext(SurfaceHost)?.Trace;
  const valid = op && op.kind === kind && op.ref === source;
  const target = useFigureRows(valid ? componentId : '', title || t('a2ui.ops.' + kind), 'items', op?.items.map((_,i) => i) ?? []);
  if (!valid) return <div className="text-xs text-muted">{t('a2ui.ops.unavailable')}</div>;
  return <OperationFigure op={op} title={title} {...target}
    action={Trace && op.trace_id && <Trace traceId={op.trace_id} at={op.captured_at} />} />;
}
