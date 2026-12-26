import { ChevronRight, ExternalLink, FileText } from 'lucide-react';
import { Suspense, useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatClock } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Badge, BlockError, Button, Dialog, DialogContent, Segmented, SkeletonRows, Table, TableScroll, TBody, Td, Th, THead, Tr, useKept, type Tone } from '../../ui';
import { useToolDisplayName } from '../assistant/toolDisplay';
import { formatSpan } from '../investigate/format';
import { formatDuration, useTelemetryConfig } from '../telemetry/common';
import { LogRecordDrawer } from '../telemetry/LogRecordDrawer';
import { sourceDisplayName } from '../telemetry/logExplore';
import { logRecordKey } from './logReplay';
import { EvidenceReader } from './EvidenceReader';
import { extractPrimaryQuery, extractRecordRefs, extractResultFacts, recordRefExploreHref, recordedLogs, recordedTraces, sourceLinkFor, stripStepHeader, type LogRecordRef } from './sourceLink';
import { EvidenceFigure } from '../../genui/OperationFigure';
import { ChartWorkspace } from '../../ui/chart/ChartWorkspace';
import './evidenceDialog.css';

export interface EvidenceItem {
  operation?: unknown;
  ref: string;
  tool: string;
  args: unknown;
  at: string;
  durationMs: number;
  status: string;
  summary: string;
  result?: string;
  /** The caller may only know the citation until its step is fetched. */
  loadFull?: () => Promise<string | EvidenceItem>;
  facts?: { label: string; value: string }[];
  citedText?: string;
  truncated?: boolean;
  summaryOnly?: boolean;
  redacted?: number;
  source?: { title: string; heading: string; link: string };
  conclusion?: string;
  stepId?: number;
}

const statusTone: Record<string, Tone> = { ok: 'ok', error: 'bad', denied: 'neutral', running: 'info' };

function Invocation({ item, serviceLabel, logQuery }: { item: EvidenceItem; serviceLabel: string | null | undefined; logQuery?: string }) {
  const { t } = useTranslation('evidence', { keyPrefix: 'drawer', useSuspense: false });
  const [all, setAll] = useState(false);
  const primary = useMemo(() => logQuery ? { kind: 'query' as const, text: logQuery }
    : extractPrimaryQuery(item.tool, item.args, serviceLabel), [item.tool, item.args, serviceLabel, logQuery]);
  const args = useMemo(() => typeof item.args === 'string' ? item.args : JSON.stringify(item.args, null, 2), [item.args]);
  const hasArgs = !!item.args && !!args && args !== '{}';
  if (!hasArgs && !primary) return null;
  return (
    <div className="min-w-0">
      {primary && <EvidenceReader compact text={primary.text} title={t(primary.kind)} />}
      {primary && hasArgs && (
        <button type="button" aria-expanded={all} onClick={() => setAll(value => !value)}
          className="mt-1 inline-flex min-h-7 items-center gap-1 text-xs text-muted hover:text-accent-fg">
          <ChevronRight size={13} aria-hidden className={`motion-base transition-transform ${all ? 'rotate-90' : ''}`} />
          {t('allArguments')}
        </button>
      )}
      {hasArgs && (!primary || all) && <EvidenceReader compact text={args} title={t('arguments')} />}
    </div>
  );
}

function TraceResults({ traces }: { traces: NonNullable<ReturnType<typeof recordedTraces>> }) {
  const { t } = useTranslation('evidence', { useSuspense: false });
  const timezone = useTimezone();
  return (
    <div className="flex min-w-0 flex-col gap-2">
      {traces.rows.length > 0 && (
        <TableScroll className="rounded-lg border border-line">
          <Table className="min-w-[560px] text-xs" aria-label={t('drawer.traceResults')}>
            <THead>
              <Tr>
                <Th>{t('drawer.traceEntry')}</Th>
                <Th>{t('drawer.traceStart')}</Th>
                <Th className="text-right">{t('drawer.traceDuration')}</Th>
                <Th className="text-right">{t('drawer.traceErrors')}</Th>
              </Tr>
            </THead>
            <TBody>
              {traces.rows.map(row => {
                const link = sourceLinkFor({ tool: 'get_trace', args: { trace_id: row.id }, at: row.start });
                return (
                  <Tr key={row.id}>
                    <Td>
                      <div className="font-medium">{[row.service, row.operation].filter(Boolean).join(' · ')}</div>
                      {link ? <Link to={link.href} target="_blank" rel="noreferrer" title={t('source.traces')}
                        className="inline-flex min-h-6 items-center gap-1 font-mono text-xs text-accent-fg hover:underline">
                        {row.id}<ExternalLink size={12} aria-hidden />
                      </Link> : <code className="text-xs text-muted">{row.id}</code>}
                    </Td>
                    <Td><time dateTime={row.start} title={formatClock(row.start, timezone, true)}
                      className="tabular-nums">{formatClock(row.start, timezone)}</time></Td>
                    <Td className="whitespace-nowrap text-right tabular-nums">{formatDuration(row.duration)}</Td>
                    <Td className="text-right tabular-nums">
                      <span className={row.errors ? 'text-bad' : ''}>{row.errors}</span>
                      <span className="text-muted"> / {row.spans}</span>
                    </Td>
                  </Tr>
                );
              })}
            </TBody>
          </Table>
        </TableScroll>
      )}
      {(traces.note || !traces.rows.length) && <p className="m-0 text-xs text-muted">{traces.note || t('drawer.noTraces')}</p>}
    </div>
  );
}

/** Only use archived call fields. Opening the source keeps this record available for comparison. */
function EvidenceRecord({ item, compact, children }: { item: EvidenceItem; compact?: boolean; children?: ReactNode }) {
  const { t } = useTranslation('evidence', { useSuspense: false });
  const timezone = useTimezone();
  const config = useTelemetryConfig();
  const serviceLabel = config.data?.loki_service_label ?? (config.isPending ? null : undefined);
  const result = useMemo(() => stripStepHeader(item.result ?? ''), [item.result]);
  const logs = useMemo(() => recordedLogs(item.tool, result, item.args), [item.tool, result, item.args]);
  const traces = useMemo(() => recordedTraces(item.tool, result), [item.tool, result]);
  const recordRefs = useMemo(() => extractRecordRefs(item.args, result), [item.args, result]);
  const [inspectingRecord, setInspectingRecord] = useState<LogRecordRef | null>(null);
  const [view, setView] = useState<'results' | 'record'>('results');
  const logText = view === 'results' ? logs?.text : undefined;
  const facts = useMemo(() => {
    const entries = new Map(item.facts?.map(fact => [fact.label, fact.value]));
    for (const fact of logs?.text !== undefined ? [] : extractResultFacts(item.tool, result)) {
      const label = t(`drawer.factLabels.${fact.key}`);
      if (!entries.has(label)) entries.set(label, fact.value);
    }
    return [...entries];
  }, [item.facts, item.tool, result, logs, t]);
  const source = !compact ? item.source : undefined;
  const link = item.source ? null : sourceLinkFor(logs ? { ...item, args: logs.args } : item, serviceLabel);
  const at = item.at && Number.isFinite(Date.parse(item.at)) ? formatClock(item.at, timezone, true) : '';
  return (
    <div className="flex min-w-0 flex-col gap-3 [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted">
        <Badge tone={statusTone[item.status] ?? 'neutral'}>{t(`status.${item.status}`, { defaultValue: item.status })}</Badge>
        <code>{item.tool}</code>
        {!!item.stepId && <span>{t('drawer.step', { id: item.stepId })}</span>}
        {at && <time dateTime={item.at} className="tabular-nums">{at}</time>}
        {item.durationMs > 0 && <span>{item.durationMs < 1000 ? `${item.durationMs} ms` : formatSpan(item.durationMs)}</span>}
        {!!item.redacted && <span>{t('drawer.redacted', { count: item.redacted })}</span>}
        {item.truncated && <Badge tone="warn">{t('drawer.truncated')}</Badge>}
      </div>
      {!compact && item.summary && <p className="m-0 text-[13px] leading-5 text-fg">{item.summary}</p>}
      {facts.length > 0 && (
        <dl className="m-0 flex flex-wrap gap-x-4 gap-y-1 text-xs">
          {facts.map(([label, value]) => (
            <div key={label} className="flex min-w-0 items-baseline gap-2">
              <dt className="shrink-0 text-muted">{label}</dt>
              <dd className="m-0 min-w-0 text-fg">{value}</dd>
            </div>
          ))}
        </dl>
      )}
      {(source || link) && (
        <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs">
          <Link to={source?.link ?? link!.href} target="_blank" rel="noreferrer"
            className="inline-flex min-h-7 items-center gap-1 font-medium text-accent-fg hover:underline">
            {source ? [source.title, source.heading].filter(Boolean).join(' › ') : t(`source.${link!.labelKey}`)}
            <ExternalLink size={13} className="shrink-0" aria-hidden />
          </Link>
          {link?.approximate && (
            <span className="text-warn">{t('drawer.approximateQuery')} · {t('drawer.droppedConditions', { conditions: link.dropped.join(', ') })}</span>
          )}
        </div>
      )}
      {item.operation != null && <EvidenceFigure value={item.operation} timezone={timezone} />}
      {recordRefs.length > 0 && (
        <div className="flex flex-col gap-2 rounded-lg border border-line bg-bg/60 p-3">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <span className="text-xs font-semibold text-fg">
              {t('drawer.originalRecords', { count: recordRefs.length })}
            </span>
            <span className="text-[11px] text-dim">{t('drawer.originalRecordsHint')}</span>
          </div>
          <ul className="m-0 flex list-none flex-col gap-1.5 p-0">
            {recordRefs.slice(0, 10).map(ref => (
              <li
                key={logRecordKey(ref)}
                className="flex flex-wrap items-center gap-2 rounded-md border border-panel-2 bg-panel px-2.5 py-1.5 text-xs"
              >
                <Badge tone="accent">{sourceDisplayName(ref.source)}</Badge>
                <span className="min-w-0 truncate font-mono text-fg" title={`${ref.index} / ${ref.doc_id}`}>
                  {ref.index} / {ref.doc_id}
                </span>
                {ref.environment && <Badge tone="neutral">{ref.environment}</Badge>}
                <span className="ml-auto flex shrink-0 items-center gap-1.5">
                  <Button size="sm" variant="secondary" aria-haspopup="dialog" onClick={event => {
                    event.currentTarget.focus({ preventScroll: true });
                    setInspectingRecord(ref);
                  }}>
                    <FileText size={12} aria-hidden />
                    {t('drawer.inspectOriginal')}
                  </Button>
                  <Link
                    to={recordRefExploreHref(ref)}
                    target="_blank"
                    rel="noreferrer"
                    className="inline-flex min-h-7 items-center gap-1 text-xs font-medium text-accent-fg hover:underline"
                  >
                    {t('drawer.openInLogs')}
                    <ExternalLink size={12} aria-hidden />
                  </Link>
                </span>
              </li>
            ))}
          </ul>
        </div>
      )}
      <Invocation item={item} serviceLabel={serviceLabel} logQuery={item.tool === 'log_samples' ? logs?.query ?? undefined : undefined} />
      {children}
      {item.conclusion && <EvidenceReader compact text={stripStepHeader(item.conclusion)} title={t('drawer.conclusion')} />}
      {(logs?.text || traces) && (
        <div className="flex flex-wrap items-center gap-2">
          <Segmented label={t('drawer.view')} value={view} onChange={setView}
            options={[{ value: 'results', label: traces ? t('drawer.traceResults') + ' (' + traces.rows.length + ')' : t('drawer.logs') },
              { value: 'record', label: t('drawer.rawResult') }]} />
          {traces?.source && <span className="text-xs text-muted">{traces.source}</span>}
          {logs?.partial && <span className="text-xs text-warn">{t('drawer.partialLogs')}</span>}
        </div>
      )}
      {traces && view === 'results' ? <TraceResults traces={traces} /> : result ? (
        <EvidenceReader key={view} text={logText || result}
          title={t(logText ? 'drawer.logs' : 'drawer.rawResult')} citedText={item.citedText} compact={compact} />
      ) : <p className="m-0 text-[13px] text-muted">{t(item.summaryOnly ? 'drawer.summaryOnly' : 'drawer.emptyResult')}</p>}
      {recordRefs.length > 0 && (
        // Loading the telemetry locale must not suspend the parent dialog and detach its focus scope.
        <Suspense fallback={null}>
          <LogRecordDrawer
            recordRef={inspectingRecord}
            onClose={() => setInspectingRecord(null)}
            onSelectRecord={setInspectingRecord}
          />
        </Suspense>
      )}
    </div>
  );
}

/** Remounted on a change of step, so a late response cannot replace the next citation. */
export function EvidenceContent({ item, compact, children }: { item: EvidenceItem; compact?: boolean; children?: ReactNode }) {
  const { t } = useTranslation('evidence', { keyPrefix: 'drawer', useSuspense: false });
  const load = useRef(item.loadFull);
  const [loaded, setLoaded] = useState<string | EvidenceItem>();
  const [failure, setFailure] = useState<string | null>(null);
  const [attempt, setAttempt] = useState(0);
  useEffect(() => {
    if (!load.current) return;
    let cancelled = false;
    load.current().then(value => {
      if (!cancelled) setLoaded(value);
    }, (error: unknown) => {
      if (!cancelled) setFailure(error instanceof Error ? error.message : String(error));
    });
    return () => { cancelled = true; };
  }, [attempt]);
  if (failure !== null) {
    return <BlockError message={t('loadFailed', { error: failure })} retryLabel={t('retry')}
      onRetry={() => { setFailure(null); setAttempt(n => n + 1); }} />;
  }
  if (item.loadFull && loaded === undefined) return <SkeletonRows rows={3} label={t('loading')} />;
  const resolved = typeof loaded === 'string' ? { ...item, result: loaded } : loaded ?? item;
  return <EvidenceRecord item={resolved} compact={compact}>{children}</EvidenceRecord>;
}

export function EvidenceTitle({ item }: { item: Pick<EvidenceItem, 'tool' | 'ref'> }) {
  const toolDisplay = useToolDisplayName();
  return (
    <span className="flex flex-wrap items-center gap-2">
      {item.ref && <code className="rounded bg-accent-soft px-1.5 text-xs font-semibold text-accent-text">{item.ref}</code>}
      <span className="min-w-0 [overflow-wrap:anywhere]">{toolDisplay(item.tool)}</span>
    </span>
  );
}

type ViewerProps = { item: EvidenceItem | null; onClose: () => void };

export function EvidenceDialog({ item, onClose }: ViewerProps) {
  const shown = useKept(item);
  if (!shown) return null;
  return (
    <Dialog open={item !== null} onOpenChange={open => { if (!open) onClose(); }}>
      <DialogContent size="xl" className="investigation-dialog" title={<EvidenceTitle item={shown} />}>
        <div className="investigation-dialog-body ui-scroll">
          <ChartWorkspace scope={'evidence:' + shown.ref + ':' + (shown.stepId ?? shown.at)} onAsk={onClose}>
            <EvidenceContent key={`${shown.ref}:${shown.stepId ?? shown.at}`} item={shown} />
          </ChartWorkspace>
        </div>
      </DialogContent>
    </Dialog>
  );
}
