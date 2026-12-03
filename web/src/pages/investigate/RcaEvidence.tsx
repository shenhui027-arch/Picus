import type { TFunction } from 'i18next';
import { ChevronRight } from 'lucide-react';
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatClock, formatNumber } from '../../lib/format';
import { Badge, Tooltip, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import type { Step } from '../assistant/types';
import { useTimezone } from '../incidents/time';
import { CopyButton, Expand } from '../mcp/parts';
import { extractInlineRefs } from '../reports/format';
import type { Report } from './api';
import { InvestigateRefChips } from './EvidenceChips';
import { parseStep } from './LogEvidence';
import { rcaVerdictNote, rcaVerdictText, type RcaVerdictData } from './rcaVerdict';
import { Truncated } from './Truncated';

interface Support { signal?: string; text?: string; trace_ids?: string[]; template_ids?: string[]; query?: string }

interface Candidate {
  id?: string;
  object?: string;
  kind?: string;
  change?: { kind?: string; what?: string; at?: string; detail?: string };
  first_failure?: { service?: string; operation?: string; peer?: string };
  // The object's earliest change of any metric within the lookback: it can predate this fault.
  onset?: { start?: string; end?: string; metric?: string };
  ranks?: Record<string, number | null | undefined>;
  neutral_signals?: string[]; // signals unknown for this candidate: their rank is a placeholder
  recurring?: { earlier?: string[]; note?: string }; // the same anomaly appeared before this time
  supports?: (Support | string)[];
  against?: (Support | string)[];
}

/** A service name that stands for services in more than one scope: what is summed by that name is mixed. */
interface ScopeConflict { service?: string; scopes?: { namespace?: string; environment?: string }[] }

interface CandidatesData extends RcaVerdictData {
  ambiguous_scope?: ScopeConflict[];
  alert_service?: string;
  baseline_minutes?: number; // set with verdict insufficient_baseline: how much history there was
  elevated?: { object?: string; kind?: string; metric?: string; baseline?: number }[]; // with no_anomaly: error rates that are high all along
  baseline_required_minutes?: number;
  candidates?: Candidate[];
  affected?: string[];
  excluded?: { object?: string; kind?: string; rule?: string; reason?: string }[];
  blind_spots?: string[];
}

interface AnomalyMetric {
  metric?: string;
  status?: string;
  direction?: string;
  onset_start?: string;
  shape?: string;
  baseline?: number;
  peak?: number;
}

interface AnomaliesData {
  services?: { service?: string; kind?: string; metrics?: AnomalyMetric[] }[];
  edges?: { edge?: string; metrics?: AnomalyMetric[] }[];
  missing?: unknown[];
  ambiguous_scope?: ScopeConflict[];
}

interface Place { service?: string; operation?: string; peer?: string }

interface TracesData {
  locations?: (Place & { message?: string; share?: number; normal_share?: number; traces?: number; trace_ids?: string[] })[];
  slow?: (Place & { slow_median_ms?: number; normal_median_ms?: number; share?: number; trace_ids?: string[] })[];
  missing?: unknown[];
  incomplete?: unknown[];
  ambiguous_scope?: ScopeConflict[];
}

type Translate = TFunction<'investigate', 'rca'>;

const rankSignals = ['strength', 'trace', 'order', 'change', 'log'] as const;
const metricTone: Record<string, Tone> = { anomalous: 'bad', normal: 'ok', missing: 'warn', insufficient: 'warn' };

/** Any list entry as one line of text; the server may hand back strings or small objects. */
const line = (value: unknown): string => (typeof value === 'string' ? value : JSON.stringify(value));

const placeText = (place: Place | undefined) => (place?.service ? `${place.service}${place.operation ? ` · ${place.operation}` : ''}${place.peer ? ` → ${place.peer}` : ''}` : null);

function useAt() {
  const timezone = useTimezone();
  return (iso: string | undefined) => {
    if (!iso) return null;
    return Number.isNaN(Date.parse(iso)) ? iso : formatClock(iso, timezone);
  };
}

// The server writes instants into its sentences as RFC 3339; shown as the site's clock time instead.
const instant = /\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(?:\.\d+)?(?:Z|[+-]\d{2}:\d{2})/g;

function useSiteTimes() {
  const at = useAt();
  return (text: string | undefined) => text?.replace(instant, match => at(match) ?? match);
}

function Mono({ children }: { children: ReactNode }) {
  return <span className="font-mono text-xs text-code-fg">{children}</span>;
}

/** The server's scoping note under a no_anomaly verdict, as one secondary line. */
function VerdictNote({ data }: { data: RcaVerdictData }) {
  const siteTimes = useSiteTimes();
  const note = siteTimes(rcaVerdictNote(data) ?? undefined);
  if (!note) return null;
  return <p className="m-0 truncate text-xs text-dim" title={note}>{note}</p>;
}

/** Which scopes were mixed under one name; shown instead of evidence the tools would not give. */
function ScopeConflicts({ items }: { items: ScopeConflict[] | undefined }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'rca' });
  if (!items?.length) return null;
  return (
    <div className="flex flex-col gap-1 text-xs">
      <p className="m-0 text-warn">{t('reason.ambiguous_scope')}</p>
      <ul className="m-0 flex list-none flex-col gap-0.5 p-0">
        {items.map(item => (
          <li key={item.service} className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
            <Mono>{item.service ?? t('unknown')}</Mono>
            {(item.scopes ?? []).map(scope => {
              const text = [scope.namespace, scope.environment].filter(Boolean).join(' / ');
              return <Badge key={text}>{text}</Badge>;
            })}
          </li>
        ))}
      </ul>
    </div>
  );
}

/** Each id opens the trace page on that trace. */
function TraceLinks({ ids }: { ids: string[] | undefined }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'rca' });
  if (!ids?.length) return null;
  return (
    <>
      {ids.map(id => (
        <Link key={id} to={`/traces?trace=${encodeURIComponent(id)}`} target="_blank" rel="noreferrer" aria-label={t('openTrace', { id })} className="font-mono text-[11px] text-accent-fg hover:underline">{id.slice(0, 8)}</Link>
      ))}
    </>
  );
}

function Fold({ title, count, children }: { title: string; count: number; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  return (
    <div className="flex flex-col gap-1">
      <button type="button" aria-expanded={open} onClick={() => setOpen(value => !value)} className="inline-flex w-fit items-center gap-1 text-[13px] font-medium text-accent-fg hover:underline">
        <ChevronRight size={14} aria-hidden className={`motion-base transition-transform ${open ? 'rotate-90' : ''}`} />
        {title}<span className="font-normal text-dim">· {count}</span>
      </button>
      <Expand open={open}><div className="ml-[18px] border-l border-line pl-3">{children}</div></Expand>
    </div>
  );
}

function Evidence({ item, against }: { item: Support; against: boolean }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'rca' });
  const siteTimes = useSiteTimes();
  const parsed = extractInlineRefs(siteTimes(item.text) ?? '');
  return (
    <li className="flex items-start gap-2 text-xs leading-5">
      <Badge tone={against ? 'warn' : 'neutral'}>{against ? t('against') : t('supports')}</Badge>
      {item.signal && <span className="shrink-0 text-dim">{t(`signal.${item.signal}`, { defaultValue: item.signal })}</span>}
      <span className="min-w-0 flex-1 break-words">
        {parsed.clean}
        <InvestigateRefChips refs={parsed.refs} citedText={parsed.clean} className="ml-1.5" />
        {item.trace_ids && item.trace_ids.length > 0 && <span className="ml-1.5 inline-flex flex-wrap gap-x-1.5"><TraceLinks ids={item.trace_ids} /></span>}
        {item.template_ids?.map(id => <span key={id} className="ml-1.5 font-mono text-[11px] text-dim">{id}</span>)}
        {item.query && <span className="ml-1 inline-flex align-middle"><CopyButton text={item.query} label={t('copyQuery')} showText={false} /></span>}
      </span>
    </li>
  );
}

function changeText(candidate: Candidate, t: Translate): string | null {
  const change = candidate.change;
  if (!change || (!change.kind && !change.what)) return null;
  const kind = change.kind ? t(`change.${change.kind}`, { defaultValue: change.kind }) : '';
  return [kind, change.what].filter(Boolean).join(' · ');
}

function candidateBarScore(candidate: Candidate): { coverage: number; bar: number | null } {
  const neutral = new Set(candidate.neutral_signals ?? []);
  let sum = 0;
  let coverage = 0;
  for (const signal of rankSignals) {
    const rank = candidate.ranks?.[signal];
    if (typeof rank === 'number' && rank > 0 && !neutral.has(signal)) {
      coverage += 1;
      sum += rank;
    }
  }
  return { coverage, bar: coverage > 0 ? (100 * coverage) / sum : null };
}

function CandidateRow({
  index,
  candidate,
  selected,
  tentative,
  maxBar,
  reason,
  reasonMark,
}: {
  index: number;
  candidate: Candidate;
  selected: boolean;
  tentative: boolean;
  maxBar: number;
  reason: string | undefined;
  reasonMark?: ReactNode;
}) {
  const { t } = useTranslation('investigate', { keyPrefix: 'rca' });
  const at = useAt();
  const [open, setOpen] = useState(selected);
  const firstText = placeText(candidate.first_failure);
  const change = changeText(candidate, t);
  const onset = at(candidate.onset?.start);
  const asSupport = (item: Support | string): Support => (typeof item === 'string' ? { text: item } : item);
  const unique = (items: Support[]) =>
    items.filter((item, i) => item.text !== reason && items.findIndex(other => other.text === item.text) === i);
  const supports = unique((candidate.supports ?? []).map(asSupport));
  const against = unique((candidate.against ?? []).map(asSupport));
  const neutral = new Set(candidate.neutral_signals ?? []);

  const { coverage, bar } = candidateBarScore(candidate);
  const barPct = bar !== null && maxBar > 0 ? Math.max(8, Math.round((bar / maxBar) * 100)) : 0;
  const cleanReason = extractInlineRefs(reason ?? '');

  return (
    <li className={cx('rounded-lg border px-3 py-2', selected ? 'border-ok-line/80 bg-ok-soft/20' : 'border-panel-2 bg-bg/40')}>
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen(value => !value)}
          className="motion-fast flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1 text-left transition-colors hover:text-accent-fg"
        >
          <span className="w-4 shrink-0 font-mono text-xs tabular-nums text-dim">{index + 1}</span>
          <span className="max-w-[180px] truncate font-mono text-[13px] font-semibold text-fg">
            {candidate.object ?? t('unknown')}
          </span>
          {candidate.kind && <Badge>{t(`kind.${candidate.kind}`, { defaultValue: candidate.kind })}</Badge>}
          <div className="flex min-w-[96px] flex-1 items-center gap-2">
            <div className="h-2 min-w-[68px] max-w-[160px] flex-1 overflow-hidden rounded-full bg-panel-2">
              {bar !== null ? (
                <div
                  className={cx(
                    'motion-base h-full rounded-full transition-[width]',
                    selected ? 'bg-ok' : reason !== undefined ? 'bg-dim/60' : 'bg-accent-fg',
                  )}
                  style={{ width: `${barPct}%` }}
                />
              ) : (
                <div className="h-full w-full border border-dashed border-line-strong/60" />
              )}
            </div>
            <span className="hidden items-center gap-1 sm:inline-flex" aria-hidden>
              {rankSignals.map(signal => {
                const rank = candidate.ranks?.[signal];
                const known = typeof rank === 'number' && rank > 0 && !neutral.has(signal);
                return (
                  <Tooltip key={signal} content={`${t(`signal.${signal}`)}: ${known ? `#${rank}` : t('unknown')}`}>
                    <span className={cx('size-1.5 rounded-full', known ? (selected ? 'bg-ok' : 'bg-accent-fg') : 'bg-line-strong')} />
                  </Tooltip>
                );
              })}
            </span>
          </div>
          {(candidate.recurring?.earlier?.length ?? 0) > 0 && (
            <Badge tone="warn">{t('recurring', { count: candidate.recurring?.earlier?.length ?? 0 })}</Badge>
          )}
          {selected && <Badge tone="ok">{t('selected')}</Badge>}
          {reason !== undefined && <Badge>{t('ruledOut')}</Badge>}
          {!selected && reason === undefined && (
            <Badge tone={tentative ? 'warn' : 'neutral'}>{tentative ? t('tentativeLead') : t('undecided')}</Badge>
          )}
          <ChevronRight size={14} aria-hidden className={`motion-base shrink-0 text-dim transition-transform ${open ? 'rotate-90' : ''}`} />
        </button>
        <InvestigateRefChips refs={cleanReason.refs} citedText={cleanReason.clean} />
      </div>

      {(cleanReason.clean || change) && (
        <p className="m-0 mt-1 truncate pl-6 text-xs text-muted" title={cleanReason.clean || change || ''}>
          {cleanReason.clean || change}
          {reasonMark}
        </p>
      )}

      <Expand open={open}>
        <div className="ml-6 mt-2 flex flex-col gap-2 border-t border-panel-2 pt-2">
          <p className="m-0 flex flex-wrap gap-x-4 gap-y-0.5 text-xs text-muted">
            <span className="font-mono text-dim">{t('coverageLabel', { count: coverage, total: rankSignals.length })}</span>
            {rankSignals.map(signal => {
              const rank = candidate.ranks?.[signal];
              const known = typeof rank === 'number' && rank > 0 && !neutral.has(signal);
              return (
                <span key={signal}>
                  {t(`signal.${signal}`)}{' '}
                  <span className={cx('font-mono tabular-nums', known ? 'font-semibold text-code-fg' : 'text-dim')}>
                    {known ? `#${rank}` : t('unknown')}
                  </span>
                </span>
              );
            })}
          </p>
          <p className="m-0 flex flex-wrap gap-x-5 gap-y-0.5 text-xs text-muted">
            <span>{t('firstFailure')} {firstText ? <Mono>{firstText}</Mono> : <span className="text-dim">{t('missing')}</span>}</span>
            {onset && <Tooltip content={t('onsetHint')}><span tabIndex={0}>{t('onset')} <Mono>{onset}</Mono>{candidate.onset?.metric && <span className="text-dim"> · {candidate.onset.metric}</span>}</span></Tooltip>}
          </p>
          {(candidate.recurring?.earlier?.length ?? 0) > 0 && (
            <p className="m-0 text-xs text-muted">
              {t('recurringEarlier')} {candidate.recurring?.earlier?.map(time => <Mono key={time}>{at(time)}</Mono>).reduce<ReactNode[]>((all, item, i) => (i ? [...all, t('listSeparator'), item] : [item]), [])}
              <span className="ml-1.5">{t('recurringNote')}</span>
            </p>
          )}
          {supports.length + against.length > 0 && (
            <ul className="m-0 flex list-none flex-col gap-1 p-0">
              {supports.map((item, i) => <Evidence key={`s${i}`} item={item} against={false} />)}
              {against.map((item, i) => <Evidence key={`a${i}`} item={item} against />)}
            </ul>
          )}
        </div>
      </Expand>
    </li>
  );
}

/** A long line shows its first two lines until clicked. */
function Line({ text }: { text: string }) {
  const [open, setOpen] = useState(false);
  const [clipped, setClipped] = useState(false);
  const ref = useRef<HTMLSpanElement>(null);
  useEffect(() => {
    const el = ref.current;
    if (!el || open) return;
    const check = () => setClipped(el.scrollHeight > el.clientHeight + 1);
    check();
    const observer = new ResizeObserver(check);
    observer.observe(el);
    return () => observer.disconnect();
  }, [text, open]);
  const body = <span ref={ref} className={open ? '' : 'line-clamp-2'}>{text}</span>;
  if (!clipped && !open) return <li className="break-words">{body}</li>;
  return (
    <li className="break-words">
      <button type="button" aria-expanded={open} onClick={() => setOpen(value => !value)} className="block w-full cursor-pointer break-words text-left">
        {body}
      </button>
    </li>
  );
}

function Lines({ items }: { items: string[] }) {
  return <ul className="m-0 flex list-disc flex-col gap-0.5 pl-5 text-xs text-muted">{items.map((text, i) => <Line key={i} text={text} />)}</ul>;
}

/** The folds under the candidates: how far it reaches, what was ruled out, what could not be seen. */
function Sections({ data }: { data: CandidatesData }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'rca' });
  const affected = data.affected ?? [];
  const excluded = data.excluded ?? [];
  const blind = data.blind_spots ?? [];
  if (affected.length + excluded.length + blind.length === 0) return null;
  return (
    <div className="flex flex-wrap gap-x-4 gap-y-1.5">
      {affected.length > 0 && <Fold title={t('affected')} count={affected.length}><p className="m-0 flex flex-wrap gap-x-3 gap-y-0.5">{affected.map(name => <Mono key={name}>{name}</Mono>)}</p></Fold>}
      {excluded.length > 0 && (
        <Fold title={t('excluded')} count={excluded.length}>
          <ul className="@container m-0 flex list-none flex-col gap-1 p-0 text-xs">
            {excluded.map((item, i) => (
              <li key={i} className="flex flex-wrap items-start gap-x-2 gap-y-0.5 @[480px]:flex-nowrap">
                <span className="min-w-0 break-words"><Mono>{item.object}</Mono></span>
                {item.rule && <Badge>{t(`rule.${item.rule}`, { defaultValue: item.rule })}</Badge>}
                <span className="min-w-0 basis-full break-words text-muted @[480px]:basis-auto @[480px]:flex-1">{item.reason}</span>
              </li>
            ))}
          </ul>
        </Fold>
      )}
      {blind.length > 0 && <Fold title={t('blindSpots')} count={blind.length}><Lines items={blind} /></Fold>}
    </div>
  );
}

/** In the report body, under the root cause: the 5-dimension ranked candidates, which one the report chose, and what was ruled out. */
export function RcaCandidates({ report, step, headingClass }: { report: Report; step: Step | null | undefined; headingClass: string }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'rca' });
  const data = useMemo(() => (step ? parseStep<CandidatesData>(step) : null), [step]);
  if (!data) return null;
  const candidates = data.candidates ?? [];
  const ruledOut = new Map((report.ruled_out ?? []).map(item => [item.candidate, item.reason]));
  const ruledOutIndex = new Map((report.ruled_out ?? []).map((item, i) => [item.candidate, i]));
  const ambiguous = (data.ambiguous_scope?.length ?? 0) > 0;
  const insufficient = data.verdict === 'insufficient_evidence';
  const none = !ambiguous && (data.verdict === 'no_anomaly' || candidates.length === 0);
  const leads = data.verdict === 'insufficient_baseline';
  const maxBar = Math.max(1, ...candidates.map(c => candidateBarScore(c).bar ?? 0));

  return (
    <div className="flex flex-col gap-2">
      <div className="flex items-center justify-between gap-2">
        <h3 className={`m-0 text-xs font-semibold leading-[18px] ${headingClass}`}>
          {leads ? t('leadsTitle') : t('title')}
          {!none && candidates.length > 0 && <span className="ml-1.5 font-mono font-normal text-dim">({candidates.length})</span>}
          <Truncated report={report} field="ruled_out" />
        </h3>
      </div>
      {leads && <p className="m-0 rounded-md border border-warn/35 bg-warn-soft/40 px-2.5 py-1.5 text-xs text-warn">{t('insufficientBaseline', { have: data.baseline_minutes ?? t('missing'), need: data.baseline_required_minutes ?? 30 })}</p>}
      <ScopeConflicts items={data.ambiguous_scope} />
      {insufficient ? (
        <p className="m-0 text-[13px] text-warn">{rcaVerdictText(data, t)}</p>
      ) : none ? (
        <p className="m-0 text-[13px] text-muted">{rcaVerdictText(data, t) ?? t('noCandidates')}</p>
      ) : null}
      {!ambiguous && <VerdictNote data={data} />}
      {data.verdict === 'no_anomaly' && (data.elevated?.length ?? 0) > 0 ? (
        <p className="m-0 flex flex-wrap gap-x-4 gap-y-0.5 text-xs text-warn">
          <span>{t('elevated')}</span>
          {data.elevated?.map(item => <span key={item.object}><Mono>{item.object ?? t('unknown')}</Mono> {typeof item.baseline === 'number' ? formatNumber(item.baseline, { style: 'percent', maximumFractionDigits: 1 }) : t('missing')}</span>)}
        </p>
      ) : null}
      {none || candidates.length === 0 ? null : (
        <ol className="@container m-0 flex list-none flex-col gap-1.5 p-0 text-[13px] leading-[22px]">
          {candidates.map((candidate, index) => (
            <CandidateRow
              key={candidate.id ?? index}
              index={index}
              candidate={candidate}
              selected={!report.manual_root_cause && !leads && !!report.candidate && candidate.id === report.candidate}
              tentative={leads}
              maxBar={maxBar}
              reason={candidate.id !== undefined ? ruledOut.get(candidate.id) : undefined}
              reasonMark={candidate.id !== undefined && ruledOutIndex.has(candidate.id) ? <Truncated report={report} field={`ruled_out[${ruledOutIndex.get(candidate.id)}].reason`} /> : null}
            />
          ))}
        </ol>
      )}
      <Sections data={data} />
    </div>
  );
}

function MetricRow({ name, metric }: { name?: string; metric: AnomalyMetric }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'rca' });
  const at = useAt();
  const status = metric.status ?? 'missing';
  const onset = at(metric.onset_start);
  return (
    <li className="flex flex-wrap items-center gap-x-2 gap-y-0.5 text-xs leading-[22px]">
      {name && <Mono>{name}</Mono>}
      <span className="text-muted">{metric.metric ?? t('unknown')}</span>
      <Badge tone={metricTone[status] ?? 'neutral'}>{t(`metric.${status}`, { defaultValue: status })}</Badge>
      {status === 'anomalous' && (
        <>
          {metric.direction && <span aria-label={t(`direction.${metric.direction}`, { defaultValue: metric.direction })} className="text-muted">{metric.direction === 'down' ? '↓' : '↑'}</span>}
          {metric.shape && <span className="text-dim">{t(`shape.${metric.shape}`, { defaultValue: metric.shape })}</span>}
          {onset && <span className="text-dim">{onset}</span>}
          {metric.baseline !== undefined && metric.peak !== undefined && <span className="font-mono tabular-nums text-muted">{metric.baseline} → {metric.peak}</span>}
        </>
      )}
    </li>
  );
}

function Anomalies({ data }: { data: AnomaliesData }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'rca' });
  const groups = [
    ...(data.services ?? []).map(item => ({ name: item.service ?? '', metrics: item.metrics })),
    ...(data.edges ?? []).map(item => ({ name: item.edge ?? '', metrics: item.metrics })),
  ];
  const rows: { name: string; metric: AnomalyMetric }[] = [];
  let normal = 0;
  for (const group of groups) {
    for (const metric of group.metrics ?? []) {
      if (metric.status === 'normal') normal += 1;
      else rows.push({ name: group.name, metric });
    }
  }
  const missing = (data.missing ?? []).map(line);
  return (
    <div className="flex flex-col gap-1.5">
      <ScopeConflicts items={data.ambiguous_scope} />
      {rows.length > 0 && <ul className="m-0 flex list-none flex-col gap-0.5 p-0">{rows.map((row, i) => <MetricRow key={i} name={row.name} metric={row.metric} />)}</ul>}
      {normal > 0 && <p className="m-0 text-xs text-dim">{t('normalCount', { count: normal })}</p>}
      {missing.length > 0 && <Lines items={missing} />}
    </div>
  );
}

function Traces({ data }: { data: TracesData }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'rca' });
  const percent = (value: number | undefined) => (value === undefined ? t('missing') : formatNumber(value, { style: 'percent', maximumFractionDigits: 1 }));
  const notes = [...(data.missing ?? []), ...(data.incomplete ?? [])].map(line);
  return (
    <div className="flex flex-col gap-1.5">
      <ScopeConflicts items={data.ambiguous_scope} />
      <ul className="m-0 flex list-none flex-col gap-1 p-0 text-xs leading-[22px]">
        {(data.locations ?? []).map((item, i) => (
          <li key={`l${i}`} className="flex flex-wrap items-start gap-x-2 gap-y-0.5">
            <Mono>{placeText(item) ?? t('unknown')}</Mono>
            {item.message && <span className="min-w-0 break-all text-muted">{item.message}</span>}
            <span className="tabular-nums text-dim">{t('share', { share: percent(item.share), normal: percent(item.normal_share), count: item.traces ?? 0 })}</span>
            <TraceLinks ids={item.trace_ids} />
          </li>
        ))}
        {(data.slow ?? []).map((item, i) => (
          <li key={`s${i}`} className="flex flex-wrap items-start gap-x-2 gap-y-0.5">
            <Badge tone="warn">{t('slow')}</Badge>
            <Mono>{placeText(item) ?? t('unknown')}</Mono>
            <span className="tabular-nums text-dim">{t('median', { slow: item.slow_median_ms === undefined ? t('missing') : formatNumber(item.slow_median_ms), normal: item.normal_median_ms === undefined ? t('missing') : formatNumber(item.normal_median_ms) })}</span>
            <TraceLinks ids={item.trace_ids} />
          </li>
        ))}
      </ul>
      {notes.length > 0 && <Lines items={notes} />}
    </div>
  );
}

function CandidateSummary({ data }: { data: CandidatesData }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'rca' });
  const candidates = data.candidates ?? [];
  if ((data.ambiguous_scope?.length ?? 0) > 0) return <ScopeConflicts items={data.ambiguous_scope} />;
  if (data.verdict === 'insufficient_evidence') return <p className="m-0 text-xs text-warn">{rcaVerdictText(data, t)}</p>;
  if (data.verdict === 'no_anomaly') {
    return (
      <div className="flex flex-col gap-0.5">
        <p className="m-0 text-xs text-muted">{rcaVerdictText(data, t)}</p>
        <VerdictNote data={data} />
      </div>
    );
  }
  if (candidates.length === 0) return <p className="m-0 text-xs text-muted">{t('noCandidates')}</p>;
  return (
    <ol className="@container m-0 flex list-none flex-col gap-1 p-0 text-xs leading-[22px]">
      {candidates.map((item, i) => (
        <li key={item.id ?? i} className="flex items-start gap-2">
          <span className="shrink-0 font-mono text-dim">{item.id ?? i + 1}</span>
          <span className="flex min-w-0 flex-1 flex-wrap items-start gap-x-2 @[400px]:flex-nowrap">
            <span className="min-w-0 break-words"><Mono>{item.object ?? t('unknown')}</Mono></span>
            {item.kind && <Badge>{t(`kind.${item.kind}`, { defaultValue: item.kind })}</Badge>}
            <span className="min-w-0 break-words text-muted @[400px]:flex-1">{changeText(item, t) ?? t('unknown')}</span>
          </span>
        </li>
      ))}
    </ol>
  );
}

/** For the three root-cause tools, a compact view of what they found, shown inside the step that ran them. */
export function RcaEvidence({ step }: { step: Step }) {
  const known = step.name === 'get_rca_candidates' || step.name === 'service_anomalies' || step.name === 'trace_error_summary';
  const data = useMemo(() => (step.status === 'ok' && known ? parseStep<CandidatesData & AnomaliesData & TracesData>(step) : null), [step, known]);
  if (!data) return null;
  if (step.name === 'get_rca_candidates') return <CandidateSummary data={data} />;
  if (step.name === 'service_anomalies') return <Anomalies data={data} />;
  return <Traces data={data} />;
}
