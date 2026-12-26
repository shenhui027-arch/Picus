import { useQuery } from '@tanstack/react-query';
import { stringify } from 'lossless-json';
import { FileWarning, GitBranch, Layers, FileJson, RefreshCw } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useTimezone } from '../../lib/session';
import { Badge, Button, CopyButton, Drawer, EmptyState, Segmented, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, StatusPill } from '../../ui';
import { errorMessage, formatTime, logLevelTone, Skeleton, SourceErrorState } from './common';
import { ExploreLink } from './exploreNavigation';
import { isRedactedLogRecord, logRecordKey, sourceDisplayName } from './logExplore';
import { classifyLogState, LogCoverageBanner } from './LogCoverageBanner';
import { fetchLogContext, fetchLogRecord, type LogContextResponse, type LogLine, type LogRecordRef, type LogRecordResponse } from './logsApi';

const contextWindows = [30, 60, 120, 300];
const contextLineCounts = [5, 10, 20, 50];

// Older servers can ignore the revision parameter and return the latest document.
function unavailableReason(ref: LogRecordRef | null, result?: LogRecordResponse | LogContextResponse) {
  if (!result?.available) return result?.reason || 'record_unavailable';
  if (!result.record_ref?.revision) return 'record_revision_missing';
  if (result.record_ref.revision !== ref?.revision) return 'record_changed';
}

export function LogRecordDrawer({
  recordRef,
  onClose,
  onOpenTrace,
  onSelectRecord,
  traceSearch,
}: {
  recordRef: LogRecordRef | null;
  onClose: () => void;
  onOpenTrace?: (traceId: string) => void;
  onSelectRecord?: (ref: LogRecordRef) => void;
  traceSearch?: string;
}) {
  const { t } = useTranslation('telemetry');
  const timeZone = useTimezone();
  const [tab, setTab] = useState<'document' | 'context'>('document');
  const [windowSeconds, setWindowSeconds] = useState(60);
  const [contextLines, setContextLines] = useState(10);
  const recordKey = recordRef && logRecordKey(recordRef);
  const canVerify = !!recordRef?.revision?.trim() && !isRedactedLogRecord(recordRef);

  const recordQuery = useQuery({
    queryKey: ['telemetry', 'logs', 'record', recordKey],
    queryFn: () => fetchLogRecord(recordRef!),
    // Cache the document intact. Rebuilding an arbitrary source as a plain
    // object on refetch can lose its own keys or its exact numeric values.
    structuralSharing: false,
    enabled: canVerify,
    staleTime: 60_000,
    retry: false,
  });

  const recordReason = unavailableReason(recordRef, recordQuery.data);
  const record = canVerify && !recordReason ? recordQuery.data : undefined;

  const contextQuery = useQuery({
    queryKey: ['telemetry', 'logs', 'context', recordKey, contextLines, windowSeconds],
    queryFn: () =>
      fetchLogContext(recordRef!, {
        before: contextLines,
        after: contextLines,
        windowSeconds,
      }),
    enabled: !!record && tab === 'context',
    staleTime: 30_000,
    retry: false,
  });
  const contextReason = unavailableReason(recordRef, contextQuery.data);

  const formattedJson = useMemo(() => record?.document ? stringify(record.document, null, 2) ?? '' : '', [record?.document]);

  const item = record?.item;
  const resolvedRef = record?.record_ref ?? recordRef;
  const displayTimestamp = item?.timestamp || resolvedRef?.timestamp || (item ? formatTime(item.time, timeZone, 'millis') : '');
  const traceId = item?.trace_id || item?.labels?.trace_id;

  const contextCoverageState = useMemo(() => {
    if (!contextQuery.data?.coverage) return 'ok' as const;
    const { before = [], same_time = [], after = [] } = contextQuery.data;
    const items = [...before, ...same_time, ...after];
    return classifyLogState(
      {
        items,
        total: items.length,
        limit: contextLines * 2,
        status: contextQuery.data.status,
        coverage: contextQuery.data.coverage,
      },
      contextQuery.error,
    );
  }, [contextQuery.data, contextQuery.error, contextLines]);

  return (
    <Drawer
      open={recordRef !== null}
      onClose={onClose}
      width="log-record-drawer w-[min(760px,100vw)]"
      title={t('logs.record.title')}
      meta={
        resolvedRef && (
          <span className="flex flex-wrap items-center gap-2 font-mono text-xs text-muted">
            <Badge tone="accent">{sourceDisplayName(resolvedRef.source)}</Badge>
            <span className="truncate">{resolvedRef.index}</span>
            <span className="text-dim">/</span>
            <span className="truncate text-fg">{resolvedRef.doc_id}</span>
            <CopyButton text={resolvedRef.doc_id} label={t('logs.record.copyDocId')} showText={false} size="xs" />
          </span>
        )
      }
      actions={
        canVerify && (
          <Button size="sm" variant="ghost" onClick={() => void recordQuery.refetch()} disabled={recordQuery.isFetching}>
            <RefreshCw size={13} aria-hidden />
            {t('common.refresh')}
          </Button>
        )
      }
    >
      {recordRef && (
        <div className="flex flex-col gap-4 p-5">
          {!canVerify ? (
            <RecordUnavailableState recordRef={recordRef} reason="record_revision_missing" />
          ) : recordQuery.isPending ? (
            <Skeleton height={220} />
          ) : recordQuery.isError ? (
            <SourceErrorState error={recordQuery.error} onRetry={() => void recordQuery.refetch()} />
          ) : recordReason ? (
            <RecordUnavailableState recordRef={recordRef} reason={recordReason} />
          ) : (
            <>
              <dl className="grid grid-cols-1 gap-x-4 gap-y-2 rounded-lg border border-panel-2 bg-bg/50 p-3 text-xs sm:grid-cols-2">
                <MetaRow label={t('logs.record.timestamp')} value={displayTimestamp} mono />
                <MetaRow label={t('logs.record.index')} value={resolvedRef?.index ?? '—'} mono />
                <MetaRow label={t('logs.record.docId')} value={resolvedRef?.doc_id ?? '—'} mono />
                <MetaRow label={t('logs.record.environment')} value={item?.environment || resolvedRef?.environment || '—'} mono />
                <MetaRow label={t('logs.table.service')} value={item?.service || '—'} mono />
                <MetaRow label={t('logs.record.host')} value={item?.host || '—'} mono />
                {item?.level && (
                  <div className="flex items-center gap-2">
                    <dt className="shrink-0 text-dim">{t('logs.table.level')}</dt>
                    <dd className="m-0">
                      <StatusPill tone={logLevelTone(item.level)}>{item.level}</StatusPill>
                    </dd>
                  </div>
                )}
                {traceId && (
                  <div className="flex items-center gap-2">
                    <dt className="shrink-0 text-dim">Trace ID</dt>
                    <dd className="m-0 flex min-w-0 items-center gap-1.5">
                      {onOpenTrace ? (
                        <button
                          type="button"
                          onClick={() => onOpenTrace(traceId)}
                          className="inline-flex items-center gap-1 rounded border border-accent/40 bg-accent-soft px-1.5 py-0.5 font-mono text-[11px] text-accent-text hover:brightness-110"
                        >
                          <GitBranch size={11} aria-hidden />
                          <span className="truncate">{traceId}</span>
                        </button>
                      ) : traceSearch ? (
                        <ExploreLink
                          to={`/explore?${traceSearch}&trace=${encodeURIComponent(traceId)}`}
                          className="truncate font-mono text-[11px] text-accent-fg hover:underline"
                        >
                          {traceId}
                        </ExploreLink>
                      ) : (
                        <span className="truncate font-mono text-[11px] text-fg">{traceId}</span>
                      )}
                    </dd>
                  </div>
                )}
              </dl>

              {item?.line && (
                <div className="rounded-lg border border-line bg-code-bg px-3 py-2.5 font-mono text-xs leading-5 text-code-fg whitespace-pre-wrap [overflow-wrap:anywhere]">
                  {item.line}
                </div>
              )}

              <div className="flex flex-wrap items-center justify-between gap-2">
                <Segmented<'document' | 'context'>
                  label={t('logs.record.view')}
                  value={tab}
                  onChange={setTab}
                  options={[
                    {
                      value: 'document',
                      label: (
                        <span className="inline-flex items-center gap-1.5">
                          <FileJson size={13} aria-hidden />
                          {t('logs.record.tabDocument')}
                        </span>
                      ),
                    },
                    {
                      value: 'context',
                      label: (
                        <span className="inline-flex items-center gap-1.5">
                          <Layers size={13} aria-hidden />
                          {t('logs.record.tabContext')}
                        </span>
                      ),
                    },
                  ]}
                />

                {tab === 'document' && formattedJson && (
                  <CopyButton text={formattedJson} label={t('logs.record.copyJson')} size="sm" />
                )}

                {tab === 'context' && (
                  <div className="flex flex-wrap items-center gap-2 text-xs">
                    <Select value={String(contextLines)} onValueChange={v => setContextLines(Number(v))}>
                      <SelectTrigger className="h-7 w-auto gap-1.5 px-2 text-xs" aria-label={t('logs.record.contextLines')}>
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {contextLineCounts.map(n => (
                          <SelectItem key={n} value={String(n)}>
                            {t('logs.record.linesOption', { count: n })}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                    <Select value={String(windowSeconds)} onValueChange={v => setWindowSeconds(Number(v))}>
                      <SelectTrigger className="h-7 w-auto gap-1.5 px-2 text-xs" aria-label={t('logs.record.contextWindow')}>
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {contextWindows.map(s => (
                          <SelectItem key={s} value={String(s)}>
                            {t('logs.record.windowOption', { seconds: s })}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  </div>
                )}
              </div>

              {tab === 'document' ? (
                <pre className="ui-scroll m-0 max-h-[52vh] overflow-auto rounded-lg border border-line bg-code-bg p-3 font-mono text-xs leading-5 text-code-fg">
                  {formattedJson || '{}'}
                </pre>
              ) : contextQuery.isPending ? (
                <Skeleton height={180} />
              ) : contextQuery.isError ? (
                <EmptyState
                  compact
                  tone="bad"
                  title={errorMessage(contextQuery.error)}
                  action={
                    <Button size="sm" onClick={() => void contextQuery.refetch()}>
                      {t('common.retry')}
                    </Button>
                  }
                />
              ) : contextReason ? (
                <RecordUnavailableState recordRef={recordRef} reason={contextReason} />
              ) : (
                <div className="flex flex-col gap-2">
                  <LogCoverageBanner
                    compact
                    coverage={contextQuery.data.coverage}
                    state={contextCoverageState}
                    onRetry={() => void contextQuery.refetch()}
                  />
                  <ContextLinesList
                    context={contextQuery.data}
                    anchor={contextQuery.data.anchor ?? item}
                    timeZone={timeZone}
                    onSelectRecord={onSelectRecord}
                  />
                </div>
              )}
            </>
          )}
        </div>
      )}
    </Drawer>
  );
}

export function RecordUnavailableState({
  recordRef,
  reason,
}: {
  recordRef: LogRecordRef;
  reason?: string;
}) {
  const { t } = useTranslation('telemetry');
  const state = reason === 'record_changed' ? 'changed' : reason === 'record_revision_missing' ? 'unverified' : 'unavailable';
  return (
    <div
      role="alert"
      className="flex flex-col gap-3 rounded-lg border border-warn/40 bg-warn-soft/50 p-4 text-[13px]"
    >
      <div className="flex items-start gap-2.5">
        <FileWarning size={18} aria-hidden className="mt-0.5 shrink-0 text-warn" />
        <div className="min-w-0 flex-1 space-y-1">
          <p className="m-0 font-semibold text-fg">
            {t(`logs.record.${state}Title`)}
          </p>
          <p className="m-0 text-xs leading-5 text-muted">
            {t(`logs.record.${state}Detail`)}
          </p>
        </div>
      </div>
      <dl className="grid grid-cols-1 gap-x-4 gap-y-1.5 border-t border-warn/20 pt-2.5 font-mono text-xs sm:grid-cols-2">
        <MetaRow label={t('logs.record.index')} value={recordRef.index} mono />
        <MetaRow label={t('logs.record.docId')} value={recordRef.doc_id} mono />
        {recordRef.environment && <MetaRow label={t('logs.record.environment')} value={recordRef.environment} mono />}
        {recordRef.timestamp && <MetaRow label={t('logs.record.timestamp')} value={recordRef.timestamp} mono />}
      </dl>
    </div>
  );
}

function MetaRow({ label, value, mono = false }: { label: string; value: string; mono?: boolean }) {
  return (
    <div className="flex min-w-0 items-baseline gap-2">
      <dt className="shrink-0 font-sans text-dim">{label}</dt>
      <dd className={`m-0 min-w-0 truncate text-fg ${mono ? 'font-mono tabular-nums' : ''}`} title={value}>
        {value}
      </dd>
    </div>
  );
}

export function ContextLinesList({
  context,
  anchor,
  timeZone,
  onSelectRecord,
}: {
  context: Pick<LogContextResponse, 'before' | 'same_time' | 'same_time_truncated' | 'after'>;
  anchor?: LogLine;
  timeZone: string | undefined;
  onSelectRecord?: (ref: LogRecordRef) => void;
}) {
  const { t } = useTranslation('telemetry');
  const { before = [], same_time: peers = [], after = [] } = context;

  if (!anchor && !before.length && !peers.length && !after.length && !context.same_time_truncated) {
    return <EmptyState compact title={t('logs.record.noContext')} />;
  }

  const renderLine = (line: LogLine, index: number, isAnchor = false) => {
    const ref = line.record_ref;
    const select = !isAnchor && ref && onSelectRecord && !isRedactedLogRecord(ref) ? () => onSelectRecord(ref) : undefined;
    const Row = select ? 'button' : 'div';
    return (
      <Row
        key={ref ? logRecordKey(ref) : index}
        type={select ? 'button' : undefined}
        onClick={select}
        className={`flex w-full flex-wrap items-baseline gap-x-2 gap-y-0.5 px-3 py-1.5 text-left leading-5 ${
          isAnchor
            ? 'bg-accent-soft/70 font-medium text-fg'
            : select
              ? 'cursor-pointer text-muted hover:bg-panel-2/50 hover:text-fg'
              : 'text-muted'
        }`}
      >
        <span className="shrink-0 tabular-nums text-[11px] text-dim">
          {line.timestamp ? line.timestamp.replace('T', ' ').replace('Z', '') : formatTime(line.time, timeZone, 'millis')}
        </span>
        {isAnchor && <Badge tone="accent">{t('logs.record.anchor')}</Badge>}
        {line.level && <StatusPill tone={logLevelTone(line.level)}>{line.level}</StatusPill>}
        <span className="min-w-0 flex-[1_1_12rem] break-all text-fg">{line.line}</span>
      </Row>
    );
  };

  return (
    <div className="ui-scroll max-h-[52vh] divide-y divide-panel-2 overflow-auto rounded-lg border border-line bg-bg font-mono text-xs">
      {before.map((line, i) => renderLine(line, i))}
      {peers.length > 0 || context.same_time_truncated ? (
        <section aria-label={t('logs.record.sameTime')} className="divide-y divide-panel-2 bg-panel/50">
          <div className="flex flex-wrap gap-x-2 px-3 py-1.5 font-sans leading-5 text-muted">
            <span>{t('logs.record.sameTime')}</span>
            {context.same_time_truncated && <span className="text-warn">{t('logs.record.sameTimeTruncated')}</span>}
          </div>
          {anchor && renderLine(anchor, 0, true)}
          {peers.map((line, i) => renderLine(line, i))}
        </section>
      ) : anchor && renderLine(anchor, 0, true)}
      {after.map((line, i) => renderLine(line, i))}
    </div>
  );
}
