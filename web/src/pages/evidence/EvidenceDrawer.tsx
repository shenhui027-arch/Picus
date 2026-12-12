import { ChevronRight, ExternalLink } from 'lucide-react';
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatClock } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Badge, BlockError, Drawer, Segmented, SkeletonRows, useKept, type Tone } from '../../ui';
import { useToolDisplayName } from '../assistant/toolDisplay';
import { formatSpan } from '../investigate/format';
import { useTelemetryConfig } from '../telemetry/common';
import { EvidenceReader } from './EvidenceReader';
import { extractPrimaryQuery, extractResultFacts, recordedLogs, sourceLinkFor, stripStepHeader } from './sourceLink';

export interface EvidenceItem {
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

/** Only use archived call fields. Opening the source keeps this record available for comparison. */
function EvidenceRecord({ item, compact, children }: { item: EvidenceItem; compact?: boolean; children?: ReactNode }) {
  const { t } = useTranslation('evidence', { useSuspense: false });
  const timezone = useTimezone();
  const config = useTelemetryConfig();
  const serviceLabel = config.data?.loki_service_label ?? (config.isPending ? null : undefined);
  const result = useMemo(() => stripStepHeader(item.result ?? ''), [item.result]);
  const logs = useMemo(() => recordedLogs(item.tool, result), [item.tool, result]);
  const [view, setView] = useState<'logs' | 'record'>('logs');
  const showLogs = !!logs?.text && view === 'logs';
  const facts = useMemo(() => {
    const entries = new Map(item.facts?.map(fact => [fact.label, fact.value]));
    for (const fact of logs ? [] : extractResultFacts(item.tool, result)) {
      const label = t(`drawer.factLabels.${fact.key}`);
      if (!entries.has(label)) entries.set(label, fact.value);
    }
    return [...entries];
  }, [item.facts, item.tool, result, logs, t]);
  const source = !compact ? item.source : undefined;
  const link = item.source ? null : sourceLinkFor(logs?.args ? { ...item, args: logs.args } : item, serviceLabel);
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
      <Invocation item={item} serviceLabel={serviceLabel} logQuery={item.tool === 'log_samples' ? logs?.args?.query : undefined} />
      {children}
      {item.conclusion && <EvidenceReader compact text={stripStepHeader(item.conclusion)} title={t('drawer.conclusion')} />}
      {logs?.text && (
        <div className="flex flex-wrap items-center gap-2">
          <Segmented label={t('drawer.view')} value={view} onChange={setView}
            options={[{ value: 'logs', label: t('drawer.logs') }, { value: 'record', label: t('drawer.rawResult') }]} />
          {logs.partial && <span className="text-xs text-warn">{t('drawer.partialLogs')}</span>}
        </div>
      )}
      {result ? (
        <EvidenceReader key={view} text={showLogs ? logs.text : result}
          title={t(showLogs ? 'drawer.logs' : 'drawer.rawResult')} citedText={item.citedText} compact={compact} />
      ) : <p className="m-0 text-[13px] text-muted">{t(item.summaryOnly ? 'drawer.summaryOnly' : 'drawer.emptyResult')}</p>}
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

export function EvidenceDrawer({ item, onClose }: { item: EvidenceItem | null; onClose: () => void }): ReactNode {
  const toolDisplay = useToolDisplayName();
  const shown = useKept(item);
  if (!shown) return null;
  return (
    <Drawer open={item !== null} onClose={onClose} width="w-[min(760px,100vw)]"
      title={
        <span className="flex flex-wrap items-center gap-2">
          <code className="rounded bg-accent-soft px-1.5 text-xs font-semibold text-accent-text">{shown.ref}</code>
          <span className="min-w-0 [overflow-wrap:anywhere]">{toolDisplay(shown.tool)}</span>
        </span>
      }>
      <div className="p-4 sm:p-5">
        <EvidenceContent key={`${shown.ref}:${shown.stepId ?? shown.at}`} item={shown} />
      </div>
    </Drawer>
  );
}
