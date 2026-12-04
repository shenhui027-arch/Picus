import { useQuery } from '@tanstack/react-query';
import { ArrowRight, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Badge, Button, EmptyState, Panel, Table, TBody, Td, Th, THead, Tr } from '../../ui';
import { errorMessage, formatDuration, Skeleton } from './common';
import { compareTraces } from './tracesApi';

/** Side-by-side slow vs normal trace structural span comparison. */
export function TraceComparePanel({
  service,
  endpoint,
  slowTraceId,
  normalTraceId,
  onClose,
}: {
  service: string;
  endpoint: string;
  slowTraceId: string;
  normalTraceId: string;
  onClose: () => void;
}) {
  const { t } = useTranslation('telemetry');
  const query = useQuery({
    queryKey: ['telemetry', 'trace-compare', service, endpoint, slowTraceId, normalTraceId],
    queryFn: () => compareTraces({ service, endpoint, slow_trace_id: slowTraceId, normal_trace_id: normalTraceId }),
    enabled: Boolean(service && endpoint && slowTraceId && normalTraceId),
    retry: false,
  });

  return (
    <Panel
      title={t('traces.compare.title')}
      actions={
        <Button size="sm" variant="ghost" onClick={onClose}>
          <X size={14} aria-hidden />
          {t('traces.compare.close')}
        </Button>
      }
    >
      <div className="border-b border-panel-2 px-4 py-2.5 text-xs text-muted">
        <span className="font-mono font-medium text-fg">{service}</span>
        {' · '}
        <span className="font-mono">{endpoint}</span>
        <span className="ml-3 font-mono text-bad">{t('traces.compare.slow')}: {slowTraceId.slice(0, 12)}</span>
        <ArrowRight size={12} aria-hidden className="mx-1.5 inline text-dim" />
        <span className="font-mono text-ok">{t('traces.compare.normal')}: {normalTraceId.slice(0, 12)}</span>
      </div>

      {query.isPending ? (
        <div className="p-4"><Skeleton height={180} /></div>
      ) : query.isError ? (
        <EmptyState tone="bad" title={errorMessage(query.error)} action={<Button size="sm" onClick={() => void query.refetch()}>{t('common.retry')}</Button>} />
      ) : query.data.items.length === 0 ? (
        <EmptyState title={t('traces.compare.empty')} />
      ) : (
        <div className="overflow-x-auto">
          <Table className="tabular-nums">
            <THead>
              <Tr>
                <Th>{t('traces.detail.operation')}</Th>
                <Th className="text-right">{t('traces.compare.slow')}</Th>
                <Th className="text-right">{t('traces.compare.normal')}</Th>
                <Th className="text-right">{t('traces.compare.delta')}</Th>
              </Tr>
            </THead>
            <TBody>
              {query.data.items.map((item, idx) => {
                const slowMs = item.slow?.duration_ms ?? null;
                const normMs = item.normal?.duration_ms ?? null;
                const delta = item.delta_ms;
                return (
                  <Tr key={`${item.service}-${item.name}-${idx}`}>
                    <Td className="font-mono text-xs">
                      <span className="font-medium text-fg">{item.service}</span>
                      {' · '}
                      <span className="text-muted">{item.name}</span>
                    </Td>
                    <Td className="text-right font-mono text-xs">
                      {slowMs !== null ? formatDuration(slowMs) : <Badge tone="neutral">{t('traces.compare.missingSpan')}</Badge>}
                    </Td>
                    <Td className="text-right font-mono text-xs">
                      {normMs !== null ? formatDuration(normMs) : <Badge tone="neutral">{t('traces.compare.missingSpan')}</Badge>}
                    </Td>
                    <Td className={`text-right font-mono text-xs font-semibold ${delta !== null && delta > 0 ? 'text-bad' : delta !== null && delta < 0 ? 'text-ok' : 'text-dim'}`}>
                      {delta === null ? '—' : `${delta > 0 ? '+' : ''}${formatDuration(delta)}`}
                    </Td>
                  </Tr>
                );
              })}
            </TBody>
          </Table>
        </div>
      )}
    </Panel>
  );
}
