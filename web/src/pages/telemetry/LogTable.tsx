import { Fragment, useEffect, useRef, useState } from 'react';
import { type UseQueryResult } from '@tanstack/react-query';
import { CheckCircle2, FileText, GitBranch } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Badge, Button, buttonClass, Drawer, EmptyState, StaleStrip, StatusPill, Tooltip } from '../../ui';
import { formatTime, logLevelTone, Skeleton, SourceErrorState } from './common';
import { ExploreLink } from './exploreNavigation';
import { classifyLogState, LogCoverageBanner, StructuredLogEmptyOrError } from './LogCoverageBanner';
import { LogRecordDrawer } from './LogRecordDrawer';
import { logRecordKey } from './logExplore';
import type { LogLine, LogQueryResult, LogRecordRef } from './logsApi';
import { TraceDetailPanel } from './TraceDetail';

const previewChars = 600;

function LogRow({
  line,
  expanded,
  onToggle,
  onOpenTrace,
  onOpenRecord,
  timeZone,
  traceSearch,
}: {
  line: LogLine;
  expanded: boolean;
  onToggle: () => void;
  onOpenTrace: (traceId: string) => void;
  onOpenRecord: (ref: LogRecordRef) => void;
  timeZone: string | undefined;
  traceSearch: string;
}) {
  const { t } = useTranslation('telemetry');
  const traceId = line.trace_id || line.labels?.trace_id;
  const recordRef = line.record_ref;
  const exactTimestamp = line.timestamp || formatTime(line.time, timeZone, 'date');

  const activate = () => {
    if (recordRef) {
      onOpenRecord(recordRef);
    } else {
      onToggle();
    }
  };

  return (
    <>
      <tr
        tabIndex={0}
        aria-expanded={recordRef ? undefined : expanded}
        data-quiet-focus
        onClick={() => {
          if (window.getSelection()?.toString()) return;
          activate();
        }}
        onKeyDown={event => {
          if (event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) {
            event.preventDefault();
            activate();
          }
        }}
        className={`cursor-pointer border-t border-panel-2 align-top motion-fast transition-colors hover:bg-panel-2/40 focus-visible:bg-panel-2/60 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)] ${expanded ? 'bg-selected' : ''}`}
      >
        <td className="w-px whitespace-nowrap py-1.5 pl-4 pr-2 tabular-nums text-muted md:pl-5">
          <Tooltip content={exactTimestamp}>
            <span>{formatTime(line.time, timeZone, 'millis')}</span>
          </Tooltip>
        </td>
        <td className="w-px whitespace-nowrap px-2 py-1.5">
          {line.level && line.level.toLowerCase() !== 'unknown'
            ? <StatusPill tone={logLevelTone(line.level)}>{line.level}</StatusPill>
            : <span className="font-mono text-xs text-dim">—</span>}
        </td>
        <td className="w-px whitespace-nowrap px-2 py-1.5 text-muted">
          {line.service || '—'}
          {(line.environment === 'demo' || line.labels?.deployment_environment === 'demo') && (
            <span className="ml-1.5"><StatusPill tone="info">{t('common.demo')}</StatusPill></span>
          )}
        </td>
        <td className="py-1.5 pl-2 pr-4 [overflow-wrap:anywhere] md:pr-7">
          <div className="flex items-start justify-between gap-2">
            {expanded ? (
              <span className="min-w-0 flex-1 whitespace-pre-wrap">{line.line}</span>
            ) : (
              <span className="min-w-0 flex-1 line-clamp-3">
                {line.line.length > previewChars ? `${line.line.slice(0, previewChars)}…` : line.line}
              </span>
            )}
            <span className="flex shrink-0 items-center gap-1.5">
              {recordRef && (
                <Tooltip content={t('logs.record.inspectTooltip', { index: recordRef.index })}>
                  <button
                    type="button"
                    onClick={e => {
                      e.stopPropagation();
                      onOpenRecord(recordRef);
                    }}
                    className="inline-flex shrink-0 items-center gap-1 rounded border border-line bg-panel px-1.5 py-0.5 font-sans text-[11px] text-muted transition-colors hover:border-accent/50 hover:text-fg"
                  >
                    <FileText size={11} aria-hidden />
                    {t('logs.record.inspect')}
                  </button>
                </Tooltip>
              )}
              {traceId && (
                <Tooltip content={traceId}>
                  <button
                    type="button"
                    onClick={e => {
                      e.stopPropagation();
                      onOpenTrace(traceId);
                    }}
                    className="inline-flex shrink-0 items-center gap-1 rounded border border-accent/40 bg-accent-soft px-1.5 py-0.5 font-mono text-[11px] text-accent-text hover:brightness-110"
                  >
                    <GitBranch size={11} aria-hidden />
                    {traceId.slice(0, 8)}
                  </button>
                </Tooltip>
              )}
            </span>
          </div>
        </td>
      </tr>
      {!recordRef && expanded && (
        <tr className="bg-selected align-top">
          <td colSpan={4} className="py-2 pl-4 pr-4 md:pl-5 md:pr-7">
            <dl className="grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-0.5 text-[11px] leading-4">
              {Object.entries(line.labels ?? {}).map(([key, value]) => (
                <Fragment key={key}>
                  <dt className="text-dim">{key}</dt>
                  <dd className="[overflow-wrap:anywhere]">{value}</dd>
                </Fragment>
              ))}
            </dl>
            {traceId && (
              <ExploreLink to={`/explore?${traceSearch}&trace=${encodeURIComponent(traceId)}`} className="mt-2 inline-block font-sans text-[13px] text-accent-fg hover:underline">
                {t('logs.table.viewTrace')}
              </ExploreLink>
            )}
          </td>
        </tr>
      )}
    </>
  );
}

export function LogTable({
  logs,
  retainedData,
  traceSearch,
  structured = false,
  onReset,
  onRestartQuery,
  initialRecordRef,
  onClearInitialRecord,
}: {
  logs: UseQueryResult<LogQueryResult>;
  retainedData?: LogQueryResult;
  traceSearch: string;
  structured?: boolean;
  onReset?: () => void;
  onRestartQuery?: () => void;
  initialRecordRef?: LogRecordRef | null;
  onClearInitialRecord?: () => void;
}) {
  const { t } = useTranslation('telemetry');
  const timeZone = useTimezone();
  const [expanded, setExpanded] = useState<string | null>(null);
  const [drawerTraceId, setDrawerTraceId] = useState<string | null>(null);
  const [activeRecord, setActiveRecord] = useState<LogRecordRef | null>(initialRecordRef ?? null);
  const initialRecordKey = initialRecordRef && logRecordKey(initialRecordRef);

  useEffect(() => {
    setActiveRecord(initialRecordRef ?? null);
  }, [initialRecordKey]);

  const closeRecord = () => {
    setActiveRecord(null);
    onClearInitialRecord?.();
  };

  const displayData = logs.data ?? (structured ? retainedData : undefined);

  const sectionRef = useRef<HTMLElement>(null);
  // A new result set (another page, say) invalidates the row identities: close whatever was open and start at its top.
  useEffect(() => {
    setExpanded(null);
    sectionRef.current?.scrollTo({ top: 0 });
  }, [displayData]);

  const coverageState = structured
    ? classifyLogState(displayData, logs.isError ? logs.error : null)
    : 'ok';

  const verifiedHits = structured && coverageState === 'ok' ? displayData?.hits_total : undefined;
  const showTopCoverageBanner =
    structured &&
    displayData !== undefined && displayData.items.length > 0 &&
    (coverageState === 'partial' ||
      coverageState === 'partial_shards_failed' ||
      coverageState === 'cursor_expired' ||
      coverageState === 'timeout' ||
      coverageState === 'forbidden');

  let body;
  if (logs.isError && !displayData) {
    body = structured ? (
      <StructuredLogEmptyOrError
        state={coverageState}
        coverage={undefined}
        error={logs.error}
        onRetry={() => void logs.refetch()}
        onRestartQuery={onRestartQuery ?? (() => void logs.refetch())}
        onResetFilters={onReset}
      />
    ) : (
      <SourceErrorState error={logs.error} onRetry={() => void logs.refetch()} />
    );
  } else if (!displayData) {
    body = <div className="px-4 py-4 md:px-5"><Skeleton height={160} /></div>;
  } else if (displayData.items.length === 0) {
    body = structured ? (
      <StructuredLogEmptyOrError
        state={coverageState}
        coverage={displayData.coverage}
        error={logs.isError ? logs.error : undefined}
        onRetry={() => void logs.refetch()}
        onRestartQuery={onRestartQuery ?? (() => void logs.refetch())}
        onResetFilters={onReset}
      />
    ) : (
      <EmptyState
        title={t('logs.table.empty')}
        action={onReset && <Button size="sm" onClick={onReset}>{t('logs.table.resetQuery')}</Button>}
      />
    );
  } else {
    const items = displayData.items;
    const cov = displayData.coverage;
    body = (
      <>
        {structured && cov && (
          <div className="flex flex-wrap items-center gap-x-3 gap-y-1 border-b border-panel-2 bg-bg/50 px-4 py-1.5 text-xs text-muted md:px-5">
            {verifiedHits !== undefined && (
              <span className="tabular-nums">
                {t('logs.coverage.hitsTotal', { count: verifiedHits })}
              </span>
            )}
            {cov.shards_total > 0 && (
              <span className="inline-flex items-center gap-1 tabular-nums">
                {cov.complete && <CheckCircle2 size={12} aria-hidden className="text-ok" />}
                {t('logs.coverage.shardsRatio', {
                  successful: cov.shards_successful,
                  total: cov.shards_total,
                })}
              </span>
            )}
            {displayData.environment && (
              <Badge tone="neutral">{displayData.environment}</Badge>
            )}
            <span className="ml-auto text-[11px] text-dim">{t('logs.record.clickRowHint')}</span>
          </div>
        )}
        <table className="w-full min-w-[760px] border-collapse font-mono text-xs leading-5">
          <thead className="sticky top-0 z-[1] bg-bg shadow-[inset_0_-1px_0_var(--color-panel-2)]">
            <tr className="text-left font-sans text-dim">
              <th className="w-px whitespace-nowrap py-2 pl-4 pr-2 font-medium md:pl-5">{t('logs.table.time')}</th>
              <th className="w-px whitespace-nowrap p-2 font-medium">{t('logs.table.level')}</th>
              <th className="w-px whitespace-nowrap p-2 font-medium">{t('logs.table.service')}</th>
              <th className="py-2 pl-2 pr-4 font-medium md:pr-7">{t('logs.table.message')}</th>
            </tr>
          </thead>
          <tbody>
            {items.map((line, i) => {
              const id = line.record_ref ? logRecordKey(line.record_ref) : `${i}-${line.time}`;
              return (
                <LogRow
                  key={id}
                  line={line}
                  timeZone={timeZone}
                  traceSearch={traceSearch}
                  expanded={expanded === id}
                  onToggle={() => setExpanded(expanded === id ? null : id)}
                  onOpenTrace={setDrawerTraceId}
                  onOpenRecord={setActiveRecord}
                />
              );
            })}
          </tbody>
        </table>
        <p className="px-4 py-1.5 text-xs tabular-nums text-dim md:px-5">
          {verifiedHits !== undefined
            ? t('logs.table.shownOfTotal', { count: items.length, total: formatNumber(verifiedHits) })
            : t('logs.table.shown', { count: items.length })}
        </p>
      </>
    );
  }

  return (
    <section
      ref={sectionRef}
      aria-label={t('logs.table.label')}
      className={`motion-base min-h-[180px] shrink-0 overflow-x-auto transition-opacity md:min-h-[180px] md:flex-1 md:shrink md:overflow-auto ${logs.isPlaceholderData ? 'opacity-60' : ''}`}
    >
      {showTopCoverageBanner ? (
        <LogCoverageBanner
          coverage={displayData?.coverage}
          state={coverageState}
          error={logs.isError ? logs.error : undefined}
          onRestartQuery={onRestartQuery}
          onRetry={() => void logs.refetch()}
        />
      ) : (
        logs.isError && displayData && <StaleStrip onRetry={() => void logs.refetch()} />
      )}
      {body}
      <LogRecordDrawer
        recordRef={activeRecord}
        onClose={closeRecord}
        onOpenTrace={traceId => setDrawerTraceId(traceId)}
        onSelectRecord={setActiveRecord}
        traceSearch={traceSearch}
      />
      <Drawer
        open={drawerTraceId !== null}
        onClose={() => setDrawerTraceId(null)}
        title={<span className="font-mono text-sm">{drawerTraceId}</span>}
        width="w-[min(920px,100vw)]"
        actions={
          drawerTraceId && (
            <ExploreLink
              to={`/explore?${traceSearch}&trace=${encodeURIComponent(drawerTraceId)}`}
              className={buttonClass({ size: 'sm' })}
            >
              {t('logs.table.viewTrace')}
            </ExploreLink>
          )
        }
      >
        {drawerTraceId && (
          <div className="p-4">
            <TraceDetailPanel traceId={drawerTraceId} />
          </div>
        )}
      </Drawer>
    </section>
  );
}
