import type { TFunction } from 'i18next';
import { ChevronRight } from 'lucide-react';
import { useEffect, useMemo, useRef, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatClock, formatNumber, formatPercent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Badge, CopyButton, Expand, StatusDot, Tooltip, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import type { Step } from '../assistant/types';
import { extractInlineRefs } from '../reports/format';
import type { Report } from './api';
import { InvestigateRefChips } from './EvidenceChips';
import { evidenceRows, evidenceText, type CandidateMessages, type RankingMessages } from './rcaMessages';
import { parseStep } from './LogEvidence';
import { rcaVerdictNote, rcaVerdictText, type RcaVerdictData } from './rcaVerdict';
import { Truncated } from './Truncated';

interface Support { localized?: boolean; signal?: string; text?: string; trace_ids?: string[]; template_ids?: string[]; query?: string }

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

interface Scope { namespace?: string; environment?: string }

export interface EvidenceScope {
  requested_scope?: Scope;
  scoped?: Scope;
  scope_unverified?: boolean;
  ambiguous_scope?: { service?: string; scopes?: Scope[] }[];
}

export interface CandidatesData extends RcaVerdictData, EvidenceScope {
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

interface AnomaliesData extends EvidenceScope {
  services?: { service?: string; kind?: string; metrics?: AnomalyMetric[] }[];
  edges?: { object?: string; edge?: string; metrics?: AnomalyMetric[] }[];
}

interface Place { service?: string; operation?: string; peer?: string; normal_known?: boolean; trace_ids?: string[] }

interface TracesData {
  sampling?: { fault_known?: number; fault_unknown?: number; failed?: number; slow?: number; normal?: number; slow_threshold_ms?: number | null };
  locations?: (Place & { message?: string; share?: number | null; normal_share?: number | null; traces?: number })[];
  slow?: (Place & { slow_median_ms?: number | null; normal_median_ms?: number | null })[];
}

interface RcaResult extends CandidatesData, AnomaliesData, TracesData {
  missing?: unknown[];
  incomplete?: unknown[];
  budget?: { incomplete?: unknown[] };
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

export function useSiteTimes() {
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
  return <Tooltip content={note}><p className="m-0 truncate text-xs text-dim">{note}</p></Tooltip>;
}

const scopeText = (scope?: Scope) => [scope?.namespace, scope?.environment].filter(Boolean).join(' / ');

/** A requested scope is not necessarily the one established by the source. */
export function ScopeNotice({ data }: { data: EvidenceScope }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'rca' });
  const items = data.ambiguous_scope;
  const requested = scopeText(data.requested_scope);
  const scoped = scopeText(data.scoped);
  if (!items?.length && !data.scope_unverified && !scoped) return null;
  return (
    <div className="flex flex-col gap-1 text-xs [overflow-wrap:anywhere]">
      {data.scope_unverified && (
        <p className="m-0 text-warn">{t('scopeUnverified')} {requested && <Mono>{requested}</Mono>}</p>
      )}
      {scoped && <p className="m-0 text-muted">{t('appliedScope')} <Mono>{scoped}</Mono></p>}
      {!!items?.length && <p className="m-0 text-warn">{t('reason.ambiguous_scope')}</p>}
      {!!items?.length && <ul className="m-0 flex list-none flex-col gap-0.5 p-0">
        {items.map(item => (
          <li key={item.service} className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
            <Mono>{item.service ?? t('unknown')}</Mono>
            {(item.scopes ?? []).map(scope => {
              const text = scopeText(scope);
              return <Badge key={text}>{text}</Badge>;
            })}
          </li>
        ))}
      </ul>}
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
        <Link key={id} to={`/traces?trace=${encodeURIComponent(id)}`} target="_blank" rel="noreferrer" aria-label={t('openTrace', { id })} className="font-mono text-xs text-accent-fg hover:underline">{id.slice(0, 8)}</Link>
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
  // Structured observations can contain literal [E3] strings from application logs.
  const parsed = item.localized ? { clean: item.text, refs: [] } : extractInlineRefs(siteTimes(item.text) ?? '');
  return (
    <li className="flex items-start gap-2 text-xs leading-5">
      <Badge tone={against ? 'warn' : 'neutral'}>{against ? t('against') : t('supports')}</Badge>
      {item.signal && <span className="shrink-0 text-dim">{t(`signal.${item.signal}`, { defaultValue: item.signal })}</span>}
      <span className="min-w-0 flex-1 break-words">
        {parsed.clean}
        <InvestigateRefChips refs={parsed.refs} citedText={parsed.clean} className="ml-1.5" />
        {item.trace_ids && item.trace_ids.length > 0 && <span className="ml-1.5 inline-flex flex-wrap gap-x-1.5"><TraceLinks ids={item.trace_ids} /></span>}
        {item.template_ids?.map(id => <span key={id} className="ml-1.5 font-mono text-xs text-dim">{id}</span>)}
        {item.query && <span className="ml-1 inline-flex align-middle"><CopyButton text={item.query} label={t('copyQuery')} showText={false} /></span>}
      </span>
    </li>
  );
}

function changeText(candidate: Candidate, t: Translate, messages?: CandidateMessages): string | null {
  const change = candidate.change;
  if (!change || (!change.kind && !change.what)) return null;
  const kind = change.kind ? t(`change.${change.kind}`, { defaultValue: change.kind }) : '';
  const what = messages && messages.id === candidate.id ? evidenceText(t, messages.change_what) : undefined;
  return [kind, what ?? change.what].filter(Boolean).join(' · ');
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
  messages,
  selected,
  tentative,
  maxBar,
  reason,
  reasonMark,
}: {
  index: number;
  candidate: Candidate;
  messages?: CandidateMessages;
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
  const change = changeText(candidate, t, messages);
  const onset = at(candidate.onset?.start);
  const unique = (side: 'supports' | 'against') => {
    const originals = (candidate[side] ?? []).map(row => typeof row === 'string' ? row : row.text);
    return evidenceRows(t, candidate, side, messages).filter((_, i) =>
      originals[i] !== reason && originals.indexOf(originals[i]) === i);
  };
  const supports = unique('supports');
  const against = unique('against');
  const neutral = new Set(candidate.neutral_signals ?? []);

  const { coverage, bar } = candidateBarScore(candidate);
  const barPct = bar !== null && maxBar > 0 ? Math.max(8, Math.round((bar / maxBar) * 100)) : 0;
  const cleanReason = extractInlineRefs(reason ?? '');

  return (
    <li className="border-b border-line py-2 last:border-0">
      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1.5">
        <button
          type="button"
          aria-expanded={open}
          onClick={() => setOpen(value => !value)}
          className="motion-fast flex min-w-0 flex-1 flex-wrap items-center gap-x-2 gap-y-1 text-left transition-colors hover:text-accent-fg"
        >
          <span className="w-4 shrink-0 font-mono text-xs tabular-nums text-dim">{index + 1}</span>
          <span className="min-w-0 break-all font-mono text-[13px] font-semibold text-fg">
            {candidate.object ?? t('unknown')}
          </span>
          {candidate.kind && <Badge>{t(`kind.${candidate.kind}`, { defaultValue: candidate.kind })}</Badge>}
          <div className="flex min-w-[96px] flex-1 items-center gap-2">
            <div className="h-2 min-w-[68px] max-w-[160px] flex-1 overflow-hidden rounded-full bg-panel-2">
              {bar !== null ? (
                <div
                  className={cx(
                    'motion-base h-full rounded-full transition-[width]',
                    reason !== undefined ? 'bg-dim/60' : 'bg-accent-fg',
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
                  <StatusDot key={signal} tone={known ? 'accent' : 'neutral'} size="xs" />
                );
              })}
            </span>
          </div>
          {(candidate.recurring?.earlier?.length ?? 0) > 0 && (
            <Badge tone="warn">{t('recurring', { count: candidate.recurring?.earlier?.length ?? 0 })}</Badge>
          )}
          {hasMixedEvidence(candidate) && <Badge tone="warn">{t('mixedEvidence')}</Badge>}
          {selected && <Badge tone="accent">{t('selected')}</Badge>}
          {reason !== undefined && <Badge>{t('ruledOut')}</Badge>}
          {!selected && reason === undefined && (
            <Badge tone={tentative ? 'warn' : 'neutral'}>{tentative ? t('tentativeLead') : t('undecided')}</Badge>
          )}
          <ChevronRight size={14} aria-hidden className={`motion-base shrink-0 text-dim transition-transform ${open ? 'rotate-90' : ''}`} />
        </button>
        <InvestigateRefChips refs={cleanReason.refs} citedText={cleanReason.clean} />
      </div>

      {(cleanReason.clean || change) && (
        <Tooltip content={cleanReason.clean || change || ''}>
          <p className="m-0 mt-1 break-words pl-6 text-xs text-muted">
            {cleanReason.clean || change}
            {reasonMark}
          </p>
        </Tooltip>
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
export function RcaScope({ data, messages, staticMode }: {
  data: Pick<CandidatesData, 'affected' | 'excluded' | 'blind_spots'>;
  messages?: RankingMessages['excluded'];
  staticMode?: boolean;
}) {
  const { t } = useTranslation('investigate', { keyPrefix: 'rca' });
  const affected = data.affected ?? [];
  const excluded = data.excluded ?? [];
  const reason = (item: (typeof excluded)[number], i: number) => {
    const row = messages?.[i];
    return row && row.object === item.object && row.rule === item.rule
      ? evidenceText(t, row.messages) ?? item.reason : item.reason;
  };
  const blind = data.blind_spots ?? [];
  if (affected.length + excluded.length + blind.length === 0) return null;
  if (staticMode) return (
    <div className="basis-full text-xs text-muted [overflow-wrap:anywhere]">
      {affected.length > 0 && <p className="m-0">{t('affected')} · {affected.join(t('listSeparator'))}</p>}
      {blind.length > 0 && <p className="m-0 text-warn">{t('blindSpots')} · {blind.join(t('listSeparator'))}</p>}
    </div>
  );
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
                <span className="min-w-0 basis-full break-words text-muted @[480px]:basis-auto @[480px]:flex-1">{reason(item, i)}</span>
              </li>
            ))}
          </ul>
        </Fold>
      )}
      {blind.length > 0 && <Fold title={t('blindSpots')} count={blind.length}><Lines items={blind} /></Fold>}
    </div>
  );
}

export function hasMixedEvidence(candidate: Candidate) {
  return Boolean(candidate.supports?.length && candidate.against?.length);
}

/** Only compare signals attached to the same candidate. A ranking is not a review. */
export function CandidateLink({ items, onClick }: { items: Candidate[]; onClick: () => void }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'rca' });
  const mixed = items.find(hasMixedEvidence);
  if (!items.length) return null;
  return (
    <button type="button" onClick={onClick} className="inline-flex min-h-7 max-w-full flex-wrap items-center gap-x-2 text-left text-[13px] font-medium text-accent-fg hover:underline">
      {items.length > 1 ? t('compareCandidates', { count: items.length }) : !mixed && t('title')}
      {mixed && (
        <strong className="min-w-0 font-medium text-warn [overflow-wrap:anywhere]">
          {mixed.object || mixed.id} {t('mixedEvidence')}
        </strong>
      )}
      <ChevronRight size={13} aria-hidden />
    </button>
  );
}

/** In the report body, under the root cause: the 5-dimension ranked candidates, which one the report chose, and what was ruled out. */
export function RcaCandidates({ report, data, messages }: { report: Report; data: CandidatesData; messages?: RankingMessages }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'rca' });
  const candidates = data.candidates ?? [];
  const ruledOut = new Map((report.ruled_out ?? []).map(item => [item.candidate, item.reason]));
  const ruledOutIndex = new Map((report.ruled_out ?? []).map((item, i) => [item.candidate, i]));
  const ambiguous = (data.ambiguous_scope?.length ?? 0) > 0;
  const insufficient = data.verdict === 'insufficient_evidence';
  const none = !ambiguous && (data.verdict === 'no_anomaly' || candidates.length === 0);
  const leads = data.verdict === 'insufficient_baseline';
  const maxBar = Math.max(1, ...candidates.map(c => candidateBarScore(c).bar ?? 0));

  return (
    <div id="inv-candidates" tabIndex={-1} className={none && !leads ? 'flex flex-wrap items-baseline gap-x-4 gap-y-1' : 'flex flex-col gap-1.5'}>
      <h3 className="investigation-heading mb-0">
        {leads ? t('leadsTitle') : none || insufficient ? t('analysisTitle') : t('title')}
        {!none && candidates.length > 0 && <span className="ml-2 text-xs font-normal tabular-nums text-muted">{candidates.length}</span>}
        <Truncated report={report} field="ruled_out" />
      </h3>
      {leads && <p className="m-0 text-[13px] text-warn">{t('insufficientBaseline', { have: data.baseline_minutes ?? t('missing'), need: data.baseline_required_minutes ?? 30 })}</p>}
      <ScopeNotice data={data} />
      {insufficient ? (
        <p className="m-0 text-[13px] text-warn">{rcaVerdictText(data, t)}</p>
      ) : none ? (
        <p className="m-0 text-[13px] text-muted">{rcaVerdictText(data, t) ?? t('noCandidates')}</p>
      ) : null}
      {!ambiguous && <VerdictNote data={data} />}
      {data.verdict === 'no_anomaly' && (data.elevated?.length ?? 0) > 0 ? (
        <p className="m-0 flex flex-wrap gap-x-4 gap-y-0.5 text-xs text-warn">
          <span>{t('elevated')}</span>
          {data.elevated?.map(item => <span key={item.object}><Mono>{item.object ?? t('unknown')}</Mono> {typeof item.baseline === 'number' ? formatPercent(item.baseline) : t('missing')}</span>)}
        </p>
      ) : null}
      {none || candidates.length === 0 ? null : (
        <ol className="@container m-0 list-none p-0 text-[13px] leading-[22px]">
          {candidates.map((candidate, index) => (
            <CandidateRow
              key={candidate.id ?? index}
              index={index}
              candidate={candidate}
              messages={candidate.id ? messages?.candidates?.[candidate.id] : undefined}
              selected={!report.manual_root_cause && !leads && !!report.candidate && candidate.id === report.candidate}
              tentative={leads}
              maxBar={maxBar}
              reason={candidate.id !== undefined ? ruledOut.get(candidate.id) : undefined}
              reasonMark={candidate.id !== undefined && ruledOutIndex.has(candidate.id) ? <Truncated report={report} field={`ruled_out[${ruledOutIndex.get(candidate.id)}].reason`} /> : null}
            />
          ))}
        </ol>
      )}
      <RcaScope data={data} messages={messages?.excluded} />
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
    ...(data.edges ?? []).map(item => ({ name: item.object ?? item.edge ?? '', metrics: item.metrics })),
  ];
  const rows: { name: string; metric: AnomalyMetric }[] = [];
  let normal = 0;
  for (const group of groups) {
    for (const metric of group.metrics ?? []) {
      if (metric.status === 'normal') normal += 1;
      else rows.push({ name: group.name, metric });
    }
  }
  return (
    <>
      {rows.length > 0 && <ul className="m-0 flex list-none flex-col gap-0.5 p-0">{rows.map((row, i) => <MetricRow key={i} name={row.name} metric={row.metric} />)}</ul>}
      {normal > 0 && !data.scope_unverified && <p className="m-0 text-xs text-dim">{t('normalCount', { count: normal })}</p>}
    </>
  );
}

function Traces({ data }: { data: TracesData }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'rca' });
  const reading = (value: number | null | undefined, format: (n: number) => string = formatNumber) =>
    typeof value === 'number' ? format(value) : t('missing');
  const s = data.sampling;
  // Older summaries can prove a failure but never establish coverage from the baseline.
  const observed = (s?.fault_known ?? 0) > 0 || (s?.failed ?? 0) > 0 || (s?.slow ?? 0) > 0 ||
    !!data.locations?.length || !!data.slow?.length;
  return (
    <>
      {s && (
        <p className="m-0 flex flex-wrap gap-x-3 gap-y-0.5 text-xs tabular-nums text-muted">
          {observed ? <span>{t('traceSample', {
            known: reading(s.fault_known), failed: reading(s.failed),
            slow: s.slow === 0 && s.slow_threshold_ms == null ? t('unknown') : reading(s.slow),
          })}</span> : <span className="text-warn">{t('noFaultTraces')}</span>}
          {!!s.fault_unknown && <span className="text-warn">{t('traceUnknown', { value: reading(s.fault_unknown) })}</span>}
          {s.normal != null && <span>{t('traceBaseline', { value: reading(s.normal) })}</span>}
        </p>
      )}
      <ul className="m-0 flex list-none flex-col gap-1 p-0 text-xs leading-[22px]">
        {(data.locations ?? []).map((item, i) => (
          <li key={`l${i}`} className="flex flex-wrap items-start gap-x-2 gap-y-0.5">
            <Mono>{placeText(item) ?? t('unknown')}</Mono>
            {item.message && <span className="min-w-0 break-all text-muted">{item.message}</span>}
            <span className="tabular-nums text-dim">{t('share', {
              share: reading(item.share, formatPercent), normal: reading(item.normal_known === false ? null : item.normal_share, formatPercent),
              traces: reading(item.traces),
            })}</span>
            <TraceLinks ids={item.trace_ids} />
          </li>
        ))}
        {(data.slow ?? []).map((item, i) => (
          <li key={`s${i}`} className="flex flex-wrap items-start gap-x-2 gap-y-0.5">
            <Badge tone="warn">{t('slow')}</Badge>
            <Mono>{placeText(item) ?? t('unknown')}</Mono>
            <span className="tabular-nums text-dim">{t('median', {
              slow: reading(item.slow_median_ms), normal: reading(item.normal_known === false ? null : item.normal_median_ms),
            })}</span>
            <TraceLinks ids={item.trace_ids} />
          </li>
        ))}
      </ul>
    </>
  );
}

function CandidateSummary({ data, messages }: { data: CandidatesData; messages?: RankingMessages }) {
  const { t } = useTranslation('investigate', { keyPrefix: 'rca' });
  const candidates = data.candidates ?? [];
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
            <span className="min-w-0 break-words text-muted @[400px]:flex-1">
              {changeText(item, t, item.id ? messages?.candidates?.[item.id] : undefined) ?? t('unknown')}
            </span>
          </span>
        </li>
      ))}
    </ol>
  );
}

/** For the three root-cause tools, a compact view of what they found, shown inside the step that ran them. */
export function RcaEvidence({ step }: {
  step: Pick<Step, 'name' | 'status' | 'result' | 'concluded' | 'full_result'> & { rca_messages?: RankingMessages };
}) {
  const known = step.name === 'get_rca_candidates' || step.name === 'service_anomalies' || step.name === 'trace_error_summary';
  const data = useMemo(() => (step.status === 'ok' && known ? parseStep<RcaResult>(step) : null), [step, known]);
  if (!data) return null;
  const notes = [...new Set([
    ...(data.missing ?? []), ...(data.incomplete ?? []), ...(data.budget?.incomplete ?? []), ...(data.blind_spots ?? []),
  ].map(line))];
  return (
    <div className="flex flex-col gap-1.5">
      <ScopeNotice data={data} />
      {!data.ambiguous_scope?.length && (
        step.name === 'get_rca_candidates' ? <CandidateSummary data={data} messages={step.rca_messages} />
          : step.name === 'service_anomalies' ? <Anomalies data={data} /> : <Traces data={data} />
      )}
      {notes.length > 0 && <Lines items={notes} />}
    </div>
  );
}
