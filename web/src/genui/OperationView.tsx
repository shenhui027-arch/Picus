import { useContext } from 'react';
import { useTranslation } from 'react-i18next';
import { SourceContext, useSource } from './source';
import { useA2uiReply } from './context';
import { OperationFigure, readOperation } from './OperationFigure';
import { SurfaceHost } from './host';

export function OperationView({ componentId, source, kind, title }: {
  componentId: string; source: string; kind: string; title?: string;
}) {
  const { t } = useTranslation('assistant');
  const { timezone } = useA2uiReply();
  const id = useSource(componentId)?.component_id ?? componentId;
  const op = readOperation(useContext(SourceContext)?.operations?.[id]);
  const Trace = useContext(SurfaceHost)?.Trace;
  if (!op || op.kind !== kind || op.ref !== source) return <div className="text-xs text-muted">{t('a2ui.ops.unavailable')}</div>;
  return <OperationFigure key={id + op.ref + op.captured_at} op={op} title={title} componentId={componentId} timezone={timezone}
    action={Trace && op.trace_id && <Trace traceId={op.trace_id} at={op.captured_at} />} />;
}
