import { startTransition, useEffect, useMemo, useState } from 'react';
import { useLocation, useNavigate } from 'react-router';
import { useExploreParams } from './exploreNavigation';
import { Undo2 } from 'lucide-react';
import { keepPreviousData, useQueries, useQuery } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { usePageSubject } from '../../lib/assistantDock';
import { Button, IconButton, Input, PinnedPage } from '../../ui';
import { fixedRange, GrafanaLink, Pager, useCursorPages, parseRangeSeconds, Skeleton, SourceErrorState, TimeRangePicker, rangeToIso, useTelemetryConfig, useTimeRange, type LogSourceKind, type TimeRange } from './common';
import { ExploreHeader, exploreTabParams } from './ExploreTabs';
import { applyLokiQuery, clearLogRecord, exploreLokiRequest, logSourceParams, resolveLogExplore, structuredExploreParams, volumeLevelSelection } from './logExplore';
import { defaultLogQuery, exploreLogQuery, logIdentityLabels, logServiceScope, logServiceSelector } from './links';
import { fetchLogLabelValues, fetchLogs, fetchStructuredLogs, logLimit, logPageSizes, type LogQueryResult, type StructuredLogFilter } from './logsApi';
import { toggleExclude, toggleFacet } from './logqlFacets';
import { FacetsAside, logFacetsQuery, TopServicesStatsSection, VolumeSection } from './LogStatistics';
import { LogTable } from './LogTable';
import { QueryTranslateBar } from './QueryTranslateBar';
import { LogSourceSelector, StructuredKeywordInput, StructuredLogFilterRow } from './StructuredLogBar';

export interface RetainedStructuredResult {
  key: string;
  data: LogQueryResult;
}

export function resolveRetainedStructuredData(
  isStructured: boolean,
  resetKey: string,
  retained: RetainedStructuredResult | null,
): LogQueryResult | undefined {
  return isStructured && retained?.key === resetKey ? retained.data : undefined;
}

function historyDepth(state: unknown): number {
  if (typeof state !== 'object' || state === null || !('logsDepth' in state)) return 0;
  const depth = state.logsDepth;
  return typeof depth === 'number' && Number.isInteger(depth) && depth >= 0 ? depth : 0;
}

export function LogsPage() {
  const { t } = useTranslation('telemetry');
  const [params, setParams] = useExploreParams();
  const location = useLocation();
  const navigate = useNavigate();
  const depth = historyDepth(location.state);
  const config = useTelemetryConfig();
  const logSources = config.data?.log_sources ?? [];
  const {
    kind: activeSourceKind, source: activeLogSource, record: initialRecordRef, missing: missingInConfig,
    filter: appliedStructured, serviceLabel, levelLabel,
  } = useMemo(() => resolveLogExplore(params, config.data), [params, config.data]);
  const isStructured = appliedStructured !== null;
  const defaultQuery = defaultLogQuery(serviceLabel);

  const fromParam = params.get('from');
  const toParam = params.get('to');
  const fixed = useMemo(() => fixedRange(fromParam, toParam), [fromParam, toParam]);
  const { range, seconds, setSeconds, refresh } = useTimeRange(parseRangeSeconds(params.get('range')), fixed);

  // Loki identity label probing (only active in Loki mode)
  const service = !isStructured && !params.has('q') ? params.get('service') ?? '' : '';
  const requestedNamespace = service ? params.get('namespace') ?? '' : '';
  const requestedEnvironment = !isStructured && !params.has('q') ? params.get('environment') ?? '' : '';
  const serviceSelector = service ? logServiceSelector(serviceLabel, service) : defaultQuery;
  const identity = useQueries({
    queries: logIdentityLabels.map(label => ({
      queryKey: ['telemetry', 'log-label', label, serviceSelector, range.start, range.end],
      queryFn: () => fetchLogLabelValues(label, range, serviceSelector),
      enabled: !missingInConfig && !config.isPending && (label === 'service_namespace' ? !!requestedNamespace : !!requestedEnvironment),
      staleTime: 60_000,
      retry: false,
    })),
  });
  const scope = logServiceScope(params, Object.fromEntries(logIdentityLabels.map((label, index) => [label, identity[index]?.data])));
  const queryReady = !missingInConfig && !config.isPending && !identity.some(query => query.isLoading);
  const partialScope = queryReady && (
    (!!requestedNamespace && requestedNamespace !== scope.namespace) ||
    (!!requestedEnvironment && requestedEnvironment !== scope.environment)
  );

  // Loki query state
  const applied = exploreLogQuery(params, serviceLabel, scope);
  const lokiRequest = exploreLokiRequest(params, applied);
  const hostScoped = typeof lokiRequest !== 'string';
  // An edit is native LogQL even if the final text equals the generated query.
  const [editedQuery, setDraft] = useState<string>();
  const draft = editedQuery ?? applied;
  useEffect(() => setDraft(undefined), [applied, hostScoped]);

  const [changes, setChanges] = useState<Partial<StructuredLogFilter>>({});
  const structuredDraft = appliedStructured && { ...appliedStructured, ...changes };
  useEffect(() => setChanges({}), [appliedStructured]);

  const [runSeq, setRunSeq] = useState(0);
  const subjectRange = useMemo(() => rangeToIso(range), [range]);
  const subjectId = isStructured
    ? `${activeSourceKind}:${appliedStructured.service || appliedStructured.keyword || '*'}`
    : applied;
  usePageSubject(subjectId.trim() ? { kind: 'log_query', id: subjectId, name: subjectId, range: subjectRange } : null);

  const switchSource = (nextKind: LogSourceKind) => {
    startTransition(() => {
      const boundEnv = logSources.find(source => source.kind === nextKind)?.environment || activeLogSource?.environment;
      const next = logSourceParams(params, activeSourceKind, nextKind, serviceLabel, boundEnv);
      setParams(next, { state: { logsDepth: depth + 1 } });
      setRunSeq(n => n + 1);
    });
  };

  const applyTimeParams = (next: URLSearchParams) => {
    if (fixed) {
      next.set('from', String(fixed.start));
      next.set('to', String(fixed.end));
      next.delete('range');
    } else {
      next.set('range', String(seconds));
      next.delete('from');
      next.delete('to');
    }
  };

  const runLoki = (input: string, keepHostScope = false) => {
    startTransition(() => {
      const { next, changed } = applyLokiQuery(params, lokiRequest, input, keepHostScope);
      applyTimeParams(next);
      setParams(
        next,
        changed ? { state: { logsDepth: depth + 1 } } : { replace: true, state: location.state },
      );
      refresh();
      setRunSeq(n => n + 1);
    });
  };

  const runStructured = (filter: StructuredLogFilter) => {
    startTransition(() => {
      const next = structuredExploreParams(params, filter, activeLogSource?.environment);
      applyTimeParams(next);
      const changed = JSON.stringify(filter) !== JSON.stringify(appliedStructured);
      setParams(
        next,
        changed ? { state: { logsDepth: depth + 1 } } : { replace: true, state: location.state },
      );
      refresh();
      setRunSeq(n => n + 1);
    });
  };

  const clearStructuredFilters = () => {
    if (!appliedStructured) return;
    setChanges({});
    runStructured({ source: appliedStructured.source, environment: activeLogSource?.environment ?? '', order: 'desc' });
  };

  const changeRange = (value: number) => {
    startTransition(() => {
      setSeconds(value);
      const next = new URLSearchParams(params);
      next.set('range', String(value));
      next.delete('from');
      next.delete('to');
      setParams(next, { state: { logsDepth: depth + 1 } });
    });
  };

  const changeFixed = (window: TimeRange) => {
    startTransition(() => {
      const next = new URLSearchParams(params);
      next.set('from', String(window.start));
      next.set('to', String(window.end));
      next.delete('range');
      setParams(next, { state: { logsDepth: depth + 1 } });
    });
  };

  const clearInitialRecordParams = () => {
    if (!initialRecordRef) return;
    const next = new URLSearchParams(params);
    clearLogRecord(next);
    setParams(next, { replace: true, state: location.state });
  };

  const pick = (label: string, value: string) => {
    if (!isStructured) return runLoki(toggleFacet(applied, label, value, serviceLabel), hostScoped);
    const field = label === serviceLabel ? 'service' : 'level';
    runStructured({ ...appliedStructured, [field]: appliedStructured[field] === value ? '' : value });
  };
  const exclude = (label: string, value: string) => runLoki(toggleExclude(applied, label, value, serviceLabel), hostScoped);

  const [pageSize, setPageSize] = useState(logLimit);
  const resetKey = isStructured
    ? JSON.stringify([activeSourceKind, appliedStructured, range.start, range.end, runSeq, pageSize])
    : JSON.stringify(['loki', lokiRequest, range.start, range.end, runSeq, pageSize]);
  const pages = useCursorPages(resetKey);
  const defaultFirstPage = !runSeq && pageSize === logLimit && !pages.cursor;

  const logs = useQuery({
    queryKey: isStructured
      ? ['telemetry', 'logs', 'structured', activeSourceKind, appliedStructured, range.start, range.end, runSeq, pageSize, pages.cursor]
      : defaultFirstPage
        ? ['telemetry', 'logs', 'query', lokiRequest, range.start, range.end]
        : ['telemetry', 'logs', 'query', lokiRequest, range.start, range.end, runSeq, pageSize, pages.cursor],
    queryFn: () =>
      isStructured
        ? fetchStructuredLogs(appliedStructured, range, { cursor: pages.cursor, limit: pageSize })
        : fetchLogs(lokiRequest, range, { cursor: pages.cursor, limit: pageSize }),
    enabled: queryReady,
    placeholderData: pages.page > 0 ? keepPreviousData : undefined,
    staleTime: 30_000,
    retry: false,
  });

  const missingCode = `${activeSourceKind}_not_configured`;
  const sourceMissing = missingInConfig || (logs.error instanceof ApiError &&
    (logs.error.code === `telemetry.${missingCode}` || logs.error.code === 'telemetry.log_source_not_configured'));
  const statsScope = { query: isStructured ? appliedStructured : lokiRequest, range, runSeq };
  const facets = useQuery({
    ...logFacetsQuery(statsScope),
    enabled: queryReady && !sourceMissing,
  });
  const hasService = !isStructured || !facets.isSuccess || facets.data.coverage?.complete === false ||
    facets.data.items.some(group => group.label === serviceLabel && group.values.length > 0);
  const hitsTotal = isStructured && logs.data?.coverage?.complete !== false ? logs.data?.hits_total : undefined;
  const levelSelection = volumeLevelSelection(statsScope.query, serviceLabel, levelLabel);

  // Retain the last successful structured query rows scoped to non-cursor query params (`resetKey`),
  // so an HTTP 410 `cursor_expired` on page 2 keeps page-1 rows inspectable under the top banner.
  const [lastStructuredResult, setLastStructuredResult] = useState<RetainedStructuredResult | null>(null);
  useEffect(() => {
    if (!isStructured) {
      setLastStructuredResult(null);
      return;
    }
    if (logs.isSuccess && !logs.isPlaceholderData && logs.data) {
      setLastStructuredResult({ key: resetKey, data: logs.data });
    }
  }, [isStructured, resetKey, logs.isSuccess, logs.isPlaceholderData, logs.data]);
  const retainedStructuredData = resolveRetainedStructuredData(isStructured, resetKey, lastStructuredResult);

  const restartStructuredQuery = () => {
    setLastStructuredResult(null);
    pages.first();
    setRunSeq(n => n + 1);
  };

  return (
    <PinnedPage
      flush
      scroll="none"
      header={
        <ExploreHeader
          tab="logs"
          links={!isStructured && queryReady && !sourceMissing && <GrafanaLink source="loki" query={applied} range={range} />}
          query={
            <form
              id="logs-query"
              className="flex min-w-0 flex-1 flex-wrap items-center gap-2"
              onSubmit={event => {
                event.preventDefault();
                if (structuredDraft) runStructured(structuredDraft);
                else runLoki(draft, hostScoped && editedQuery === undefined);
              }}
            >
              <IconButton size="md" label={t('logs.back')} disabled={depth === 0} onClick={() => navigate(-1)}>
                <Undo2 size={15} aria-hidden />
              </IconButton>
              <LogSourceSelector sources={logSources} value={activeSourceKind} onChange={switchSource} />
              {structuredDraft ? (
                <StructuredKeywordInput
                  value={structuredDraft.keyword ?? ''}
                  onChange={keyword => setChanges(prev => ({ ...prev, keyword }))}
                />
              ) : (
                <div className="relative min-w-0 flex-1">
                  <span aria-hidden className="pointer-events-none absolute left-2 top-1/2 -translate-y-1/2 rounded bg-panel-2 px-1.5 text-[11px] leading-[18px] text-muted">LogQL</span>
                  <Input type="text" aria-label={t('logs.query')} value={draft} onChange={event => setDraft(event.target.value)} spellCheck={false} className="pl-[60px] font-mono" />
                </div>
              )}
            </form>
          }
          range={<TimeRangePicker seconds={seconds} onChange={changeRange} fixed={fixed} onFixed={changeFixed} />}
          run={<Button type="submit" form="logs-query" variant="primary" disabled={!queryReady || sourceMissing}>{t('explore.run')}</Button>}
        >
          {!isStructured && !sourceMissing && (
            <QueryTranslateBar
              dialect="logql"
              currentQuery={draft.trim() || applied}
              onInsert={setDraft}
              onApply={query => {
                setDraft(query);
                runLoki(query);
              }}
            />
          )}
          {structuredDraft && (
            <StructuredLogFilterRow
              draft={structuredDraft}
              onChange={patch => setChanges(prev => ({ ...prev, ...patch }))}
              activeSource={activeLogSource}
              onClear={clearStructuredFilters}
            />
          )}
          {partialScope && (
            <p role="status" className="ui-reveal m-0 text-xs text-warn [overflow-wrap:anywhere]">
              {t('scope.partial', { scope: [service, scope.namespace, scope.environment].filter(Boolean).join(' / ') || applied })}
            </p>
          )}
        </ExploreHeader>
      }
    >
      {sourceMissing ? (
        <SourceErrorState
          preferSettings
          code={`telemetry.${missingCode}`}
          title={t(`errors.${missingCode}`)}
          onRetry={() => {
            void config.refetch();
            setRunSeq(n => n + 1);
          }}
        />
      ) : !queryReady ? (
        <div className="px-4 py-5 md:px-7"><Skeleton height={24} /></div>
      ) : (
        <div className="flex min-h-0 flex-1 flex-col md:flex-row">
          <FacetsAside
            {...statsScope}
            facets={facets}
            serviceLabel={serviceLabel}
            levelLabel={levelLabel}
            onPick={pick}
            onExclude={isStructured ? undefined : exclude}
          />
          <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto">
            <VolumeSection
              {...statsScope}
              hitsTotal={hitsTotal}
              pickedLevel={levelSelection.picked}
              onPickLevel={level => pick(levelLabel, levelSelection.value(level))}
              onZoomRange={changeFixed}
              shown={
                logs.data && !logs.isPlaceholderData && logs.data.items.length > 0 && (pages.page > 0 || !!logs.data.next_cursor)
                  ? { from: pages.page * pageSize + 1, to: pages.page * pageSize + logs.data.items.length }
                  : undefined
              }
            />
            {hasService && (
              <TopServicesStatsSection
                {...statsScope}
                serviceLabel={serviceLabel}
                hitsTotal={hitsTotal}
                onPickService={pick}
              />
            )}
            <LogTable
              key={activeSourceKind}
              logs={logs}
              retainedData={retainedStructuredData}
              structured={isStructured}
              traceSearch={exploreTabParams(params, 'logs', 'traces', serviceLabel).toString()}
              onReset={isStructured ? clearStructuredFilters : applied === defaultQuery ? undefined : () => runLoki(defaultQuery)}
              onRestartQuery={restartStructuredQuery}
              initialRecordRef={initialRecordRef}
              onClearInitialRecord={clearInitialRecordParams}
            />
            {logs.data && (pages.page > 0 || !!logs.data.next_cursor) && (
              <Pager
                page={pages.page}
                nextCursor={logs.data.next_cursor ?? ''}
                onPrev={pages.prev}
                onNext={pages.next}
                onFirst={pages.first}
                size={pageSize}
                sizes={logPageSizes}
                onSize={setPageSize}
                busy={logs.isPlaceholderData}
              />
            )}
          </div>
        </div>
      )}
    </PinnedPage>
  );
}
