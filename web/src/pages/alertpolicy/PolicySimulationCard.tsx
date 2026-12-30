import { AlertTriangle, ArrowRight, CheckCircle2, ShieldAlert } from 'lucide-react';
import type { TFunction } from 'i18next';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, Table, TBody, Td, Th, THead, ToggleChips, Tr, type Tone } from '../../ui';
import { formatClock } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { cx } from '../../ui/cx';
import type { Matcher as SilenceMatcher } from '../silences/api';
import {
  rootPolicy,
  type InhibitEntry,
  type IntervalEntry,
  type Matcher,
  type MatchOp,
  type PolicyEntry,
  type PolicyKind,
  type PolicySimSample,
  type SilenceMatcherSpec,
  type SimulatePolicyResponse,
  type TimeRule,
} from './api';

const validOps = new Set<MatchOp>(['=', '!=', '=~', '!~']);

export function isP1Severity(severity: string | undefined, labels?: Record<string, string>): boolean {
  const check = (v?: string) => {
    const norm = (v ?? '').trim().toLowerCase();
    return norm === 'p1' || norm === 'critical' || norm === 'sev1' || norm === 'sev-1' || norm === 'fatal' || norm === 'emergency' || norm === 'disaster';
  };
  return check(severity) || check(labels?.severity) || check(labels?.priority);
}

function severityTone(severity: string, labels?: Record<string, string>): Tone {
  if (isP1Severity(severity, labels)) return 'bad';
  const norm = severity.trim().toLowerCase();
  if (norm === 'p2' || norm === 'warning' || norm === 'warn' || norm === 'high') return 'warn';
  if (norm === 'p3' || norm === 'info' || norm === 'low') return 'info';
  return 'neutral';
}

const riskTone: Record<SimulatePolicyResponse['risk_level'], Tone> = {
  low: 'ok',
  medium: 'warn',
  high: 'bad',
};

function sanitizeMatchers(raw: unknown): Matcher[] {
  if (!Array.isArray(raw)) return [];
  const out: Matcher[] = [];
  for (const item of raw) {
    if (!item || typeof item !== 'object') continue;
    const obj = item as Record<string, unknown>;
    const label = typeof obj.label === 'string' ? obj.label.trim() : typeof obj.name === 'string' ? obj.name.trim() : '';
    const opRaw = typeof obj.op === 'string' ? obj.op.trim() : '=';
    const op: MatchOp = validOps.has(opRaw as MatchOp) ? (opRaw as MatchOp) : '=';
    const value = typeof obj.value === 'string' ? obj.value : '';
    if (label) out.push({ label, op, value });
  }
  return out;
}

function stringList(raw: unknown): string[] | undefined {
  if (!Array.isArray(raw)) return undefined;
  return raw.filter((v): v is string => typeof v === 'string' && v.trim() !== '').map(v => v.trim());
}

/** Normalizes a candidate JSON object from AI/simulation into a safe PolicyEntry for the existing editor. */
export function normalizePolicyCandidate(raw: Record<string, unknown>, fallbackParent = rootPolicy): PolicyEntry {
  const name = typeof raw.name === 'string' ? raw.name.trim() : '';
  const parent = typeof raw.parent === 'string' && raw.parent.trim() ? raw.parent.trim() : fallbackParent;
  const order = typeof raw.order === 'number' && Number.isFinite(raw.order) ? raw.order : undefined;
  const matchers = sanitizeMatchers(raw.matchers);
  const channels = Array.isArray(raw.channels) ? raw.channels.filter((v): v is string => typeof v === 'string' && v.trim() !== '') : undefined;
  const group_by = stringList(raw.group_by);
  const active_time_intervals = stringList(raw.active_time_intervals);
  const mute_time_intervals = stringList(raw.mute_time_intervals);
  return {
    name,
    ...(name !== rootPolicy ? { parent } : {}),
    ...(order != null ? { order } : {}),
    ...(matchers.length > 0 ? { matchers } : {}),
    ...(channels !== undefined ? { channels } : {}),
    ...(raw.continue === true ? { continue: true } : {}),
    ...(group_by?.length ? { group_by } : {}),
    ...(typeof raw.group_wait === 'string' && raw.group_wait.trim() ? { group_wait: raw.group_wait.trim() } : {}),
    ...(typeof raw.group_interval === 'string' && raw.group_interval.trim() ? { group_interval: raw.group_interval.trim() } : {}),
    ...(typeof raw.repeat_interval === 'string' && raw.repeat_interval.trim() ? { repeat_interval: raw.repeat_interval.trim() } : {}),
    ...(active_time_intervals?.length ? { active_time_intervals } : {}),
    ...(mute_time_intervals?.length ? { mute_time_intervals } : {}),
  };
}

/** Normalizes a candidate JSON object into an InhibitEntry for InhibitEditor. */
export function normalizeInhibitCandidate(raw: Record<string, unknown>): InhibitEntry {
  const name = typeof raw.name === 'string' ? raw.name.trim() : '';
  const source = sanitizeMatchers(raw.source);
  const target = sanitizeMatchers(raw.target);
  const equal = stringList(raw.equal);
  return {
    name,
    source: source.length ? source : [{ label: 'alertname', op: '=', value: '' }],
    target: target.length ? target : [{ label: 'severity', op: '=~', value: 'warning|info' }],
    ...(equal?.length ? { equal } : {}),
    enabled: raw.enabled === false ? false : true,
  };
}

/** Normalizes a candidate JSON object into an IntervalEntry for IntervalEditor. */
export function normalizeIntervalCandidate(raw: Record<string, unknown>, fallbackZone = 'UTC'): IntervalEntry {
  const name = typeof raw.name === 'string' ? raw.name.trim() : '';
  const location = typeof raw.location === 'string' && raw.location.trim() ? raw.location.trim() : fallbackZone;
  const times = Array.isArray(raw.times) ? (raw.times.filter(item => item && typeof item === 'object') as TimeRule[]) : [];
  return {
    name,
    location,
    times: times.length ? times : [{ weekdays: ['saturday', 'sunday'] }],
  };
}

export interface SilenceDraftPayload {
  matchers: SilenceMatcher[];
  duration?: string;
  starts_at?: string;
  ends_at?: string;
  comment?: string;
}

/** ParseMatchers already rejected conflicting aliases and regexes in the successful replay. */
export function normalizeSilenceCandidate(raw: Record<string, unknown>): SilenceDraftPayload {
  const rawMatchers = Array.isArray(raw.matchers) ? (raw.matchers as SilenceMatcherSpec[]) : [];
  const matchers: SilenceDraftPayload['matchers'] = [];
  for (const m of rawMatchers) {
    if (!m || typeof m !== 'object') continue;
    const name = m.name?.trim() || m.label?.trim();
    const value = typeof m.value === 'string' ? m.value : '';
    if (!name) continue;
    const op = typeof m.op === 'string' ? m.op.trim() : '';
    const is_equal = m.is_equal ?? m.isEqual ?? (op !== '!=' && op !== '!~');
    const is_regex = m.is_regex === true || m.isRegex === true || op === '=~' || op === '!~';
    matchers.push({ name, value, is_equal, is_regex });
  }
  return {
    matchers,
    ...(typeof raw.duration === 'string' && raw.duration.trim() ? { duration: raw.duration.trim() } : {}),
    ...(typeof raw.starts_at === 'string' && raw.starts_at.trim() ? { starts_at: raw.starts_at.trim() } : {}),
    ...(typeof raw.ends_at === 'string' && raw.ends_at.trim() ? { ends_at: raw.ends_at.trim() } : {}),
    ...(typeof raw.comment === 'string' && raw.comment.trim() ? { comment: raw.comment.trim() } : {}),
  };
}

function sampleRuleNote(sample: PolicySimSample, t: TFunction<'alertpolicy'>): string {
  if (sample.inhibited_by) return t('ai.sample.inhibitedBy', { rule: sample.inhibited_by });
  if (sample.silenced_by) return t('ai.sample.silencedBy', { rule: sample.silenced_by });
  if (sample.after_action === 'silenced') return t('ai.sample.silencedBy', { rule: sample.matched_rule || 'candidate_silence' });
  if (sample.after_action.startsWith('muted:')) return t('ai.sample.mutedBy', { rule: sample.after_action.slice('muted:'.length) });
  return sample.matched_rule || '—';
}

export function hasCompleteReplay(simulation: SimulatePolicyResponse): boolean {
  return simulation.valid && simulation.coverage?.complete === true && simulation.coverage.history_available !== false && simulation.unknown_count === 0;
}

/** Older results can have full historical coverage but lack route and channel evidence. */
export function isLowRiskReplay(simulation: SimulatePolicyResponse, kind?: PolicyKind): boolean {
  if ((kind === 'interval' || simulation.interval_scope) && simulation.interval_scope?.mode !== 'referenced') return false;
  return hasCompleteReplay(simulation) && simulation.risk_level === 'low' && !simulation.risk_warnings.length
    && simulation.p1_affected_count === 0 && simulation.channel_scope?.status === 'enabled';
}

function ReplayAction({ action, status, className }: {
  action: string;
  status?: PolicySimSample['before_channel_status'];
  className: string;
}) {
  const { t } = useTranslation('alertpolicy');
  return (
    <span className="inline-flex max-w-[220px] flex-col items-start gap-0.5 whitespace-normal [overflow-wrap:anywhere]">
      <span className={cx('rounded px-1.5 py-0.5', className)}>{action === 'unknown' ? t('ai.sample.unknown') : action}</span>
      {status && (
        <span className={cx('px-1.5 font-sans', status === 'enabled' ? 'text-muted' : 'text-warn')}>
          {t(`ai.target.${status}`)}
        </span>
      )}
    </span>
  );
}

/** The server caps example rows independently of the historical replay sample. */
export function SimulationImpactCard({ simulation, kind }: { simulation: SimulatePolicyResponse; kind?: PolicyKind }) {
  const { t, i18n } = useTranslation('alertpolicy');
  const [filter, setFilter] = useState<'all' | 'changed'>('all');

  const timezone = useTimezone();
  const { coverage, unknown_count: unknown, interval_scope: interval, channel_scope: channels } = simulation;
  const assumed = interval?.mode === 'global_assumption';
  const hasInterval = kind === 'interval' || !!interval;
  const historyUnavailable = coverage?.history_available === false;
  const noReplay = historyUnavailable && simulation.total_replayed === 0;
  const title = historyUnavailable && !assumed
    ? `${t('ai.lookback')} · ${t('ai.lookbackDays', { days: simulation.lookback_days })}`
    : t(assumed ? 'ai.assumedImpactTitle' : 'ai.impactTitle', { days: simulation.lookback_days });
  const incomplete = !hasCompleteReplay(simulation);
  const highRisk = simulation.p1_affected_count > 0 || simulation.risk_level === 'high';
  const changed = simulation.rerouted_count + simulation.newly_silenced_count + simulation.newly_inhibited_count;
  const rows = filter === 'changed' ? simulation.samples.filter(s => s.changed) : simulation.samples;
  const showLowRisk = isLowRiskReplay(simulation, kind);

  const metrics = [
    { key: 'total', label: t('ai.metrics.totalReplayed'), value: simulation.total_replayed, accent: 'neutral' as const },
    { key: 'rerouted', label: t('ai.metrics.rerouted'), value: simulation.rerouted_count, accent: simulation.rerouted_count > 0 ? 'info' as const : 'neutral' as const },
    { key: 'silenced', label: t('ai.metrics.newlySilenced'), value: simulation.newly_silenced_count, accent: simulation.newly_silenced_count > 0 ? 'warn' as const : 'neutral' as const },
    { key: 'inhibited', label: t('ai.metrics.newlyInhibited'), value: simulation.newly_inhibited_count, accent: simulation.newly_inhibited_count > 0 ? 'warn' as const : 'neutral' as const },
    { key: 'p1', label: t('ai.metrics.p1Affected'), value: simulation.p1_affected_count, accent: simulation.p1_affected_count > 0 ? 'bad' as const : showLowRisk ? 'ok' as const : 'neutral' as const },
  ];

  return (
    <section aria-label={title} className="ui-reveal flex min-w-0 flex-col gap-3 rounded-xl border border-line bg-bg/50 p-3.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <h3 className="m-0 text-[13px] font-semibold text-fg">
            {title}
          </h3>
          {simulation.valid && !noReplay && (
            <span className="text-xs tabular-nums text-muted">
              {t('ai.replayBreakdown', {
                real: historyUnavailable ? '—' : simulation.real_alert_count,
                total: historyUnavailable ? '—' : coverage?.real_alert_total ?? '—',
                synthetic: simulation.synthetic_count, unknown: unknown ?? '—',
              })}
            </span>
          )}
        </div>
        {!highRisk && (incomplete || (simulation.risk_level === 'low' && !showLowRisk)) ? (
          <Badge tone="warn">{t('ai.risk.incomplete')}</Badge>
        ) : (
          <Badge tone={riskTone[simulation.risk_level]}>
            {t(`ai.risk.${simulation.risk_level}`)}
          </Badge>
        )}
      </div>

      {coverage && (
        <p className="m-0 text-xs tabular-nums text-muted">
          <time dateTime={coverage.window_start}>{formatClock(coverage.window_start, timezone, true)}</time>
          {' – '}
          <time dateTime={coverage.window_end}>{formatClock(coverage.window_end, timezone, true)}</time>
          {timezone && ` (${timezone})`}
        </p>
      )}

      {simulation.valid && (
        <dl className="m-0 grid grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 text-xs leading-5 text-fg">
          {hasInterval && (
            <>
              <dt className="text-muted">{t('ai.scope.replay')}</dt>
              <dd className={cx('m-0', assumed && 'font-medium text-warn')}>
                {t(`ai.scope.${interval?.mode ?? 'unknown'}`)}
              </dd>
              <dt className="text-muted">{t('ai.scope.references')}</dt>
              <dd className="m-0 [overflow-wrap:anywhere]">
                {assumed ? t('ai.scope.unreferenced') : interval?.referenced_policies.join(i18n.language.startsWith('zh') ? '、' : ', ') || t('ai.scope.unknown')}
              </dd>
            </>
          )}
          <dt className="text-muted">{t('ai.scope.channels')}</dt>
          <dd className={cx('m-0 tabular-nums', channels?.status !== 'enabled' && 'text-warn')}>
            {channels ? t(`channels.status.${channels.status}`, { count: channels.enabled_count }) : t('ai.scope.unknown')}
          </dd>
          <dt className="text-muted">{t('ai.scope.delivery')}</dt>
          <dd className="m-0">{t('ai.scope.unverified')}</dd>
        </dl>
      )}

      {simulation.valid && incomplete && (
        <div role="status" className="flex flex-col gap-1 text-xs leading-5 text-warn">
          {!coverage && <span>{t('ai.coverageUnavailable')}</span>}
          {historyUnavailable && <span>{t('ai.historyUnavailable')}</span>}
          {coverage?.targets_truncated && (
            <span>{t('ai.targetsTruncated', { count: coverage.real_alert_total - simulation.real_alert_count })}</span>
          )}
          {coverage?.sources_truncated && <span>{t('ai.sourcesTruncated')}</span>}
          {coverage && !historyUnavailable && simulation.real_alert_count === 0 && <span>{t('ai.noHistoricalTargets')}</span>}
          {unknown != null && unknown > 0 && <span>{t('ai.unknownSamples', { count: unknown })}</span>}
        </div>
      )}

      {!simulation.valid && simulation.issues.length > 0 && (
        <div role="alert" className="ui-reveal flex flex-col gap-1 rounded-lg border border-bad-line bg-bad-soft px-3 py-2.5 text-xs text-bad-text">
          <span className="flex items-center gap-1.5 font-semibold">
            <AlertTriangle size={14} aria-hidden className="shrink-0" />
            {t('ai.validationFailed')}
          </span>
          <ul className="m-0 list-disc space-y-0.5 pl-4">
            {simulation.issues.map((issue, idx) => <li key={idx}>{issue}</li>)}
          </ul>
        </div>
      )}

      {highRisk && (
        <div
          role="alert"
          data-testid="p1-safety-banner"
          className="ui-reveal flex items-start gap-2.5 rounded-lg border border-bad-line bg-bad-soft px-3.5 py-3 text-xs leading-5 text-bad-text"
        >
          <ShieldAlert size={16} aria-hidden className="mt-0.5 shrink-0" />
          <div className="flex min-w-0 flex-1 flex-col gap-1">
            <span className="font-semibold">
              {simulation.p1_affected_count > 0
                ? t(assumed ? 'ai.assumedP1' : 'ai.p1BannerTitle', { count: simulation.p1_affected_count })
                : t(assumed ? 'ai.assumedHighRisk' : 'ai.highRiskBannerTitle')}
            </span>
            {simulation.risk_warnings.length > 0 ? (
              <ul className="m-0 list-disc space-y-0.5 pl-4">
                {simulation.risk_warnings.map((w, idx) => <li key={idx}>{w}</li>)}
              </ul>
            ) : (
              <p className="m-0">{t('ai.p1BannerFallback')}</p>
            )}
          </div>
        </div>
      )}

      {!highRisk && simulation.risk_warnings.length > 0 && (
        <div role="status" className="ui-reveal flex items-start gap-2 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2.5 text-xs leading-5 text-warn">
          <AlertTriangle size={14} aria-hidden className="mt-0.5 shrink-0" />
          <ul className="m-0 list-disc space-y-0.5 pl-4">
            {simulation.risk_warnings.map((w, idx) => <li key={idx}>{w}</li>)}
          </ul>
        </div>
      )}

      {showLowRisk && (
        <div className="flex items-center gap-2 rounded-lg border border-ok-line bg-ok-soft px-3 py-2 text-xs text-ok">
          <CheckCircle2 size={14} aria-hidden className="shrink-0" />
          <span>{t('ai.p1SafeHint')}</span>
        </div>
      )}

      {!noReplay && <div className="grid grid-cols-2 gap-2 sm:grid-cols-5">
        {metrics.map(m => (
          <div
            key={m.key}
            className={cx(
              'flex flex-col gap-0.5 rounded-lg border px-2.5 py-2 transition-colors motion-fast',
              m.key === 'total' && 'col-span-2 sm:col-span-1',
              m.accent === 'bad'
                ? 'border-bad-line bg-bad-soft/70'
                : m.accent === 'warn'
                  ? 'border-warn/35 bg-warn-soft/50'
                  : m.accent === 'ok'
                    ? 'border-ok-line bg-ok-soft/40'
                    : 'border-line bg-panel/70',
            )}
          >
            <span
              className={cx(
                'text-lg font-semibold leading-tight tabular-nums',
                m.accent === 'bad'
                  ? 'text-bad-text'
                  : m.accent === 'warn'
                    ? 'text-warn'
                    : m.accent === 'ok'
                      ? 'text-ok'
                      : m.accent === 'info'
                        ? 'text-info'
                        : 'text-fg',
              )}
            >
              {m.value}
            </span>
            <span className="text-[11px] leading-4 text-dim">{m.label}</span>
          </div>
        ))}
      </div>}

      {!noReplay && <div className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span aria-live="polite" className="text-xs font-medium tabular-nums text-muted">
            {t('ai.diffTitle', { changed, total: simulation.total_replayed, shown: rows.length })}
          </span>
          {simulation.samples.length > 0 && (
            <ToggleChips
              single
              aria-label={t('ai.diffFilter')}
              value={[filter]}
              onChange={([v]) => setFilter(v)}
              options={[
                { value: 'all', label: t('ai.filterAll', { count: simulation.total_replayed }) },
                { value: 'changed', label: t('ai.filterChanged', { count: changed }) },
              ]}
            />
          )}
        </div>

        {rows.length === 0 ? (
          <p className="m-0 rounded-lg border border-dashed border-line px-3 py-4 text-center text-xs text-dim">
            {simulation.samples.length === 0 ? t('ai.noSamples') : t('ai.noChangedSamples')}
          </p>
        ) : (
          <div className="max-h-72 overflow-auto rounded-lg border border-line bg-panel/60">
            <Table className="min-w-[560px]">
              <THead>
                <Tr>
                  <Th>{t('ai.columns.alert')}</Th>
                  <Th>{t('ai.columns.severity')}</Th>
                  <Th>{t('ai.columns.service')}</Th>
                  <Th>{t(assumed ? 'ai.columns.assumedTransition' : 'ai.columns.transition')}</Th>
                  <Th>{t('ai.columns.rule')}</Th>
                </Tr>
              </THead>
              <TBody>
                {rows.map((sample, idx) => {
                  const p1 = isP1Severity(sample.severity, sample.labels);
                  return (
                    <Tr
                      key={`${sample.alertname}-${sample.service}-${idx}`}
                      data-changed={sample.changed ? 'true' : 'false'}
                      className={cx(
                        'motion-fast transition-colors',
                        sample.changed && p1
                          ? 'bg-bad-soft/45'
                          : sample.changed
                            ? 'bg-warn-soft/35'
                            : 'hover:bg-panel-2/60',
                      )}
                    >
                      <Td className="font-medium">
                        <span className="flex items-center gap-1.5">
                          <span className="truncate max-w-[160px]" title={sample.alertname}>{sample.alertname || '—'}</span>
                          {sample.changed && (
                            <Badge tone={p1 ? 'bad' : 'warn'}>{t('ai.changedBadge')}</Badge>
                          )}
                        </span>
                        {sample.fired_at && (
                          <span className="mt-0.5 block text-[11px] font-normal tabular-nums text-muted">
                            <time dateTime={sample.fired_at}>{formatClock(sample.fired_at, timezone, true)}</time>
                            {sample.ends_at && <> → <time dateTime={sample.ends_at}>{formatClock(sample.ends_at, timezone, true)}</time></>}
                          </span>
                        )}
                      </Td>
                      <Td className="whitespace-nowrap">
                        <Badge tone={severityTone(sample.severity, sample.labels)}>{sample.severity || '—'}</Badge>
                      </Td>
                      <Td className="whitespace-nowrap font-mono text-xs text-muted">
                        {sample.service || '—'}
                      </Td>
                      <Td className="whitespace-nowrap font-mono text-[11.5px]">
                        <span className="inline-flex items-center gap-1.5">
                          <ReplayAction action={sample.before_action} status={sample.before_channel_status}
                            className={cx('bg-panel-2 text-muted', sample.changed && 'line-through decoration-dim/70')} />
                          <ArrowRight size={11} aria-hidden className="shrink-0 text-dim" />
                          <ReplayAction action={sample.after_action} status={sample.after_channel_status}
                            className={sample.changed
                              ? p1 ? 'bg-bad-soft font-semibold text-bad-text' : 'bg-accent-soft font-semibold text-accent-text'
                              : 'bg-panel-2 text-muted'} />
                        </span>
                      </Td>
                      <Td className="max-w-[170px] truncate font-mono text-[11.5px] text-muted" title={sampleRuleNote(sample, t)}>
                        {sampleRuleNote(sample, t)}
                      </Td>
                    </Tr>
                  );
                })}
              </TBody>
            </Table>
          </div>
        )}
      </div>}
    </section>
  );
}
