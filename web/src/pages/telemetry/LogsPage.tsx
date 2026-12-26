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
import { ExploreHeader, exploreTabParams, logSourceParams } from './ExploreTabs';
import { defaultLogQuery, exploreLogQuery, logIdentityLabels, logServiceScope, logServiceSelector } from './links';
import { fetchLogLabelValues, fetchLogs, fetchStructuredLogs, logLimit, logPageSizes, type LogQueryResult, type LogRecordRef, type StructuredLogFilter, type StructuredLogSourceKind } from './logsApi';
import { facetValue, toggleExclude, toggleFacet } from './logqlFacets';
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

/** The level filter the legend sets: Loki's detected_level, the label the facets count as well. */
const levelFacet = 'detected_level';

function parseSourceParam(raw: string | null): LogSourceKind | null {
  if (raw === 'loki' || raw === 'elasticsearch' || raw === 'opensearch') return raw;
  return null;
}

function parseRecordRefFromParams(params: URLSearchParams): LogRecordRef | null {
  const source = params.get('record_source');
  const index = params.get('record_index');
  const docId = params.get('record_doc_id');
  if ((source !== 'elasticsearch' && source !== 'opensearch') || !index || !docId) return null;
  return {
    source,
    index,
    doc_id: docId,
    environment: params.get('record_env') || params.get('environment') || undefined,
    timestamp: params.get('record_ts') || undefined,
  };
}

function parseStructuredFilter(params: URLSearchParams, source: StructuredLogSourceKind, boundEnv?: string): StructuredLogFilter {
  const rawIndices = params.get('indices') || params.get('index') || '';
  const indices = rawIndices
    .split(',')
    .map(item => item.trim())
    .filter(Boolean);
  const rawQ = params.get('q') ?? params.get('keyword') ?? '';
  // Do not carry a LogQL stream selector `{service_name=...}` as a literal ES keyword phrase.
  const keyword = !params.has('source') && rawQ.trim().startsWith('{') ? '' : rawQ;
  const order = params.get('order') === 'asc' ? 'asc' : 'desc';
  return {
    source,
    service: params.get('service') ?? '',
    environment: boundEnv || params.get('environment') || '',
    level: params.get('level') ?? '',
    trace_id: params.get('trace_id') ?? '',
    host: params.get('host') ?? '',
    indices,
    keyword,
    order,
  };
}

export function LogsPage() {
  const { t } = useTranslation('telemetry');
  const [params, setParams] = useExploreParams();
  const location = useLocation();
  const navigate = useNavigate();
  const depth = historyDepth(location.state);
  const config = useTelemetryConfig();
  const serviceLabel = config.data?.loki_service_label ?? 'service_name';
  const defaultQuery = defaultLogQuery(serviceLabel);
  const logSources = config.data?.log_sources ?? [];
  const initialRecordRef = useMemo(() => parseRecordRefFromParams(params), [params]);

  const activeSourceKind: LogSourceKind = useMemo(() => {
    const explicit = parseSourceParam(params.get('source'));
    if (explicit) return explicit;
    if (initialRecordRef) return initialRecordRef.source;
    const rawQ = params.get('q') ?? '';
    if (rawQ.trim().startsWith('{') && logSources.some(s => s.kind === 'loki')) return 'loki';
    const def = config.data?.default_log_source;
    if (def === 'loki' || def === 'elasticsearch' || def === 'opensearch') return def;
    return 'loki';
  }, [params, initialRecordRef, logSources, config.data?.default_log_source]);

  const isStructured = activeSourceKind === 'elasticsearch' || activeSourceKind === 'opensearch';
  const activeLogSource = logSources.find(item => item.kind === activeSourceKind);
  const missingInConfig = Array.isArray(config.data?.log_sources) && !activeLogSource;
  const serviceField = isStructured ? activeLogSource?.fields?.service || 'service.name' : serviceLabel;
  const levelField = isStructured ? activeLogSource?.fields?.level || 'log.level' : levelFacet;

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
  const partialScope = queryReady && !!requestedNamespace && requestedNamespace !== scope.namespace;

  // Loki query state
  const applied = exploreLogQuery(params, serviceLabel, scope);
  const [draft, setDraft] = useState(applied);
  useEffect(() => setDraft(applied), [applied]);

  // Structured ES/OpenSearch filter state
  const appliedStructured = useMemo<StructuredLogFilter>(
    () =>
      parseStructuredFilter(
        params,
        isStructured ? activeSourceKind : 'elasticsearch',
        activeLogSource?.environment,
      ),
    [params, isStructured, activeSourceKind, activeLogSource?.environment],
  );
  const [structuredDraft, setStructuredDraft] = useState<StructuredLogFilter>(appliedStructured);
  useEffect(() => setStructuredDraft(appliedStructured), [appliedStructured]);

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

  const runLoki = (input: string) => {
    const query = input.trim();
    startTransition(() => {
      const next = new URLSearchParams(params);
      if (query !== applied || next.has('q')) next.set('q', query);
      applyTimeParams(next);
      setParams(
        next,
        query === applied ? { replace: true, state: location.state } : { state: { logsDepth: depth + 1 } },
      );
      refresh();
      setRunSeq(n => n + 1);
    });
  };

  const runStructured = (filter: StructuredLogFilter) => {
    startTransition(() => {
      const next = new URLSearchParams(params);
      next.set('source', filter.source);
      const setOrDelete = (key: string, val?: string) => {
        const clean = (val ?? '').trim();
        if (clean) next.set(key, clean);
        else next.delete(key);
      };
      setOrDelete('service', filter.service);
      setOrDelete('environment', activeLogSource?.environment || filter.environment);
      setOrDelete('level', filter.level);
      setOrDelete('trace_id', filter.trace_id);
      setOrDelete('host', filter.host);
      setOrDelete('q', filter.keyword);
      next.delete('keyword');
      if (filter.indices && filter.indices.length > 0) next.set('indices', filter.indices.join(','));
      else {
        next.delete('indices');
        next.delete('index');
      }
      if (filter.order === 'asc') next.set('order', 'asc');
      else next.delete('order');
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
    const cleared: StructuredLogFilter = {
      source: isStructured ? activeSourceKind : 'elasticsearch',
      environment: activeLogSource?.environment ?? '',
      order: 'desc',
    };
    setStructuredDraft(cleared);
    runStructured(cleared);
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
    if (!params.has('record_doc_id') && !params.has('record_index')) return;
    const next = new URLSearchParams(params);
    next.delete('record_source');
    next.delete('record_index');
    next.delete('record_doc_id');
    next.delete('record_env');
    next.delete('record_ts');
    setParams(next, { replace: true, state: location.state });
  };

  const pick = (label: string, value: string) => {
    if (!isStructured) return runLoki(toggleFacet(applied, label, value, serviceLabel));
    const field = label === serviceField ? 'service' : 'level';
    runStructured({ ...appliedStructured, [field]: appliedStructured[field] === value ? '' : value });
  };
  const exclude = (label: string, value: string) => runLoki(toggleExclude(applied, label, value, serviceLabel));

  const [pageSize, setPageSize] = useState(logLimit);
  const resetKey = isStructured
    ? JSON.stringify([activeSourceKind, appliedStructured, range.start, range.end, runSeq, pageSize])
    : JSON.stringify(['loki', applied, range.start, range.end, runSeq, pageSize]);
  const pages = useCursorPages(resetKey);
  const defaultFirstPage = !runSeq && pageSize === logLimit && !pages.cursor;

  const logs = useQuery({
    queryKey: isStructured
      ? ['telemetry', 'logs', 'structured', activeSourceKind, appliedStructured, range.start, range.end, runSeq, pageSize, pages.cursor]
      : defaultFirstPage
        ? ['telemetry', 'logs', 'query', applied, range.start, range.end]
        : ['telemetry', 'logs', 'query', applied, range.start, range.end, runSeq, pageSize, pages.cursor],
    queryFn: () =>
      isStructured
        ? fetchStructuredLogs(appliedStructured, range, { cursor: pages.cursor, limit: pageSize })
        : fetchLogs(applied, range, { cursor: pages.cursor, limit: pageSize }),
    enabled: queryReady,
    placeholderData: pages.page > 0 ? keepPreviousData : undefined,
    staleTime: 30_000,
    retry: false,
  });

  const missingCode = `${activeSourceKind}_not_configured`;
  const sourceMissing = missingInConfig || (logs.error instanceof ApiError &&
    (logs.error.code === `telemetry.${missingCode}` || logs.error.code === 'telemetry.log_source_not_configured'));
  const statsScope = { query: isStructured ? appliedStructured : applied, range, runSeq };
  const facets = useQuery({
    ...logFacetsQuery(statsScope),
    enabled: queryReady && !sourceMissing,
  });
  const hasService = !isStructured || !facets.isSuccess || facets.data.coverage?.complete === false ||
    facets.data.items.some(group => group.label === serviceField && group.values.length > 0);
  const hitsTotal = isStructured && logs.data?.coverage?.complete !== false ? logs.data?.hits_total : undefined;
  const pickedLevel = isStructured ? appliedStructured.level : facetValue(applied, levelFacet, serviceLabel);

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
                if (isStructured) runStructured(structuredDraft);
                else runLoki(draft);
              }}
            >
              <IconButton size="md" label={t('logs.back')} disabled={depth === 0} onClick={() => navigate(-1)}>
                <Undo2 size={15} aria-hidden />
              </IconButton>
              <LogSourceSelector sources={logSources} value={activeSourceKind} onChange={switchSource} />
              {isStructured ? (
                <StructuredKeywordInput
                  value={structuredDraft.keyword ?? ''}
                  onChange={keyword => setStructuredDraft(prev => ({ ...prev, keyword }))}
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
              onApply={query => {
                setDraft(query);
                runLoki(query);
              }}
            />
          )}
          {isStructured && (
            <StructuredLogFilterRow
              draft={structuredDraft}
              onChange={patch => setStructuredDraft(prev => ({ ...prev, ...patch }))}
              activeSource={activeLogSource}
              onClear={clearStructuredFilters}
            />
          )}
          {partialScope && (
            <p role="status" className="ui-reveal m-0 text-xs text-warn [overflow-wrap:anywhere]">
              {t('scope.partial', { scope: [service, scope.namespace, scope.environment].filter(Boolean).join(' / ') })}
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
            serviceLabel={serviceField}
            levelLabel={levelField}
            onPick={pick}
            onExclude={isStructured ? undefined : exclude}
          />
          <div className="flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto">
            <VolumeSection
              {...statsScope}
              hitsTotal={hitsTotal}
              pickedLevel={pickedLevel === 'error,fatal' ? 'error' : pickedLevel}
              onPickLevel={level => pick(levelField, isStructured && level === 'error' && pickedLevel !== 'error' ? 'error,fatal' : level)}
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
                serviceLabel={serviceField}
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
