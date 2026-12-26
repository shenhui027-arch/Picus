import { Activity, Play, RefreshCw, Send, Sparkles } from 'lucide-react';
import { useCallback, useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatDateTime, formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Badge, Button, Drawer, EmptyState, SkeletonRows, Spinner, toast, type Tone } from '../../ui';
import { useChatModels } from '../llm/api';
import { BacktestCard } from './BacktestCard';
import {
  useAlertBacktest,
  useCreateConfigProposal,
  useNoiseDiagnose,
  type BacktestResult,
  type NoiseDiagnoseResponse,
  type NoiseRecommendation,
  type NoisyRuleDiagnosis,
} from './copilotApi';

const gradeTone = (grade: string): Tone => {
  if (grade === 'high') return 'bad';
  if (grade === 'medium') return 'warn';
  if (grade === 'low') return 'ok';
  return 'neutral';
};

function NoiseCoverage({ data }: { data: NoiseDiagnoseResponse }) {
  const { t } = useTranslation('alertrules');
  const timezone = useTimezone();
  const { coverage, total } = data;
  const { status, first_firing: first, last_firing: last } = coverage;
  const heading = t(`noiseDiagnose.status.${status}`, { minimum: coverage.minimum_firings });
  const details = (
    <>
      {status !== 'unavailable' && status !== 'not_configured' && (
        <div className="tabular-nums">
          {t('noiseDiagnose.counts', {
            firings: formatNumber(coverage.firings), observed: formatNumber(coverage.observed_rules),
            assessed: formatNumber(coverage.assessed_rules), matched: formatNumber(total),
          })}
        </div>
      )}
      {first && last && (
        <div className="tabular-nums">
          {first === last
            ? t('noiseDiagnose.singleFiring', { time: formatDateTime(first, timezone) })
            : t('noiseDiagnose.range', { first: formatDateTime(first, timezone), last: formatDateTime(last, timezone) })}
        </div>
      )}
      {coverage.assessed_rules > 0 && (
        <div>{t('noiseDiagnose.threshold', { minimum: coverage.minimum_firings })}</div>
      )}
      {total > data.items.length && <div>{t('noiseDiagnose.limited', { count: data.items.length })}</div>}
      {coverage.gaps.map(gap => <div className="text-warn" key={gap}>{t(`noiseDiagnose.gaps.${gap}`)}</div>)}
    </>
  );
  if (!data.items.length) {
    return (
      <EmptyState icon={<Activity size={18} />} tone={status === 'unavailable' ? 'bad' : 'neutral'} title={heading}>
        {details}
      </EmptyState>
    );
  }
  return (
    <div className="space-y-1 text-[13px] leading-5 text-muted" role="status">
      <p className="m-0 font-medium text-fg">{heading}</p>
      {details}
    </div>
  );
}

function NoiseModelAction({ pending, error, onExplain }: {
  pending: boolean;
  error?: NoiseDiagnoseResponse['llm_error'];
  onExplain: (modelID: number) => void;
}) {
  const { t } = useTranslation('alertrules');
  const models = useChatModels();
  const model = models.data?.items.find(item => item.id === models.data?.defaults.chat);
  const { refetch } = models;
  useEffect(() => {
    if (error === 'model_changed' || error === 'unavailable') void refetch();
  }, [error, refetch]);
  if (models.isPending) return <SkeletonRows rows={1} label={t('noiseDiagnose.loadingModel')} />;
  if (models.isError || !model) {
    return (
      <div className="flex flex-wrap items-center gap-2 text-xs text-muted" role="status">
        <span>{t(models.isError ? 'noiseDiagnose.modelUnknown' : 'noiseDiagnose.modelMissing')}</span>
        <Button size="sm" disabled={models.isFetching} onClick={() => void models.refetch()}>{t('retry')}</Button>
      </div>
    );
  }
  return (
    <div className="flex flex-wrap items-center gap-3 border-t border-line pt-3">
      <div className="min-w-0 flex-[1_1_18rem] space-y-1 wrap-anywhere text-xs leading-5 text-muted">
        <div className="font-medium text-fg">{t('noiseDiagnose.model', { provider: model.provider, name: model.name })}</div>
        <div>{t('noiseDiagnose.disclosure')}</div>
        {error && <div role="alert" className="text-warn">{t(`noiseDiagnose.aiError.${error}`)}</div>}
      </div>
      <Button size="sm" disabled={pending || models.isFetching} onClick={() => onExplain(model.id)}>
        {pending ? <Spinner size={13} /> : <Sparkles size={13} aria-hidden />}
        {t(pending ? 'noiseDiagnose.explaining' : 'noiseDiagnose.explain')}
      </Button>
    </div>
  );
}

/** Statistics stay visible while the operator requests an optional interpretation. */
export function NoiseDiagnoseList({
  data,
  onExplain,
  explaining = false,
  explanationFailed = false,
  backtestResults,
  backtestingKey,
  proposingKey,
  onBacktest,
  onPropose,
}: {
  data: NoiseDiagnoseResponse;
  onExplain?: (modelID: number) => void;
  explaining?: boolean;
  explanationFailed?: boolean;
  backtestResults: Record<string, BacktestResult>;
  backtestingKey: string | null;
  proposingKey: string | null;
  onBacktest: (item: NoisyRuleDiagnosis, rec: NoiseRecommendation, key: string) => void;
  onPropose: (item: NoisyRuleDiagnosis, rec: NoiseRecommendation, key: string) => void;
}) {
  const { t } = useTranslation('alertrules');

  return (
    <div className="ui-reveal flex min-w-0 flex-col gap-3">
      <NoiseCoverage data={data} />
      {data.llm_enriched ? (
        <div role="status" className="space-y-1.5 border-t border-line pt-3 text-[13px] leading-5 wrap-anywhere">
          <Badge tone="accent">{t('noiseDiagnose.llmEnriched')}</Badge>
          <p className="m-0">{data.summary}</p>
        </div>
      ) : data.coverage.status === 'noisy' && onExplain && (
        <NoiseModelAction pending={explaining} error={explanationFailed ? 'failed' : data.llm_error} onExplain={onExplain} />
      )}

      {data.items.map(item => (
        <article
          key={item.rule_key}
          className="flex flex-col gap-3 rounded-xl border border-line bg-panel/40 p-3.5"
        >
          <header className="flex flex-wrap items-center justify-between gap-2">
            <div className="flex min-w-0 flex-wrap items-center gap-2">
              <span className="truncate font-mono text-[13px] font-semibold text-fg">{item.rule_name}</span>
              <Badge tone="neutral">{t(`source.${item.source}`, { defaultValue: item.source })}</Badge>
              <Badge tone={gradeTone(item.noise_grade)}>
                {t(`backtest.risk.${item.noise_grade}`, { defaultValue: item.noise_grade })}
              </Badge>
            </div>
            <span className="rounded-md bg-panel-2 px-2 py-0.5 text-xs font-medium tabular-nums text-fg">
              {t('noiseDiagnose.score', { score: item.noise_score })}
            </span>
          </header>

          <div className="grid grid-cols-2 gap-2 text-xs sm:grid-cols-4">
            <div className="rounded-lg bg-bg/60 px-2.5 py-1.5">
              <div className="text-[11px] text-dim">{t('noiseDiagnose.firings7d')}</div>
              <div className="font-semibold tabular-nums text-fg">{item.firings_7d}</div>
            </div>
            <div className="rounded-lg bg-bg/60 px-2.5 py-1.5">
              <div className="text-[11px] text-dim">{t('noiseDiagnose.firings30d')}</div>
              <div className="font-semibold tabular-nums text-fg">{item.firings_30d}</div>
            </div>
            <div className="rounded-lg bg-bg/60 px-2.5 py-1.5">
              <div className="text-[11px] text-dim">{t('noiseDiagnose.avgMinutes')}</div>
              <div className="font-semibold tabular-nums text-fg">
                {item.avg_minutes_30d == null
                  ? '—'
                  : t('noise.minutes', { value: formatNumber(item.avg_minutes_30d, { maximumFractionDigits: 1 }) })}
              </div>
            </div>
            <div className="rounded-lg bg-bg/60 px-2.5 py-1.5">
              <div className="text-[11px] text-dim">{t('noiseDiagnose.falseAlarm')}</div>
              <div className="font-semibold tabular-nums text-fg">
                {item.investigated_30d > 0
                  ? `${Math.round(item.false_alarm_ratio * 100)}% (${item.no_fault_30d}/${item.investigated_30d})`
                  : '—'}
              </div>
            </div>
          </div>

          {data.llm_enriched && item.diagnosis && (
            <p className="m-0 text-xs leading-5 wrap-anywhere text-muted">{item.diagnosis}</p>
          )}

          {item.recommendations.length > 0 && (
            <div className="flex flex-col gap-2 border-t border-panel-2 pt-2.5">
              <span className="text-[11px] font-semibold text-dim">{t('noiseDiagnose.recommendations')}</span>
              {item.recommendations.map((rec, idx) => {
                const recKey = `${item.rule_key}:${rec.action}:${idx}:${JSON.stringify(rec.candidate_patch)}`;
                const bt = backtestResults[recKey];
                const isBtPending = backtestingKey === recKey;
                const isProposePending = proposingKey === recKey;
                return (
                  <div key={recKey} className="flex flex-col gap-2 rounded-lg border border-panel-2 bg-bg/50 p-2.5">
                    <div className="flex flex-wrap items-start justify-between gap-2">
                      <div className="min-w-0 flex-[1_1_14rem] space-y-0.5">
                        <p className="m-0 text-[13px] font-medium text-fg">{t(`noiseDiagnose.action.${rec.action}`)}</p>
                        <p className="m-0 text-xs leading-5 text-muted">
                          {t(`noiseDiagnose.suggestion.${rec.action}`, { duration: rec.candidate_patch.for, ratio: rec.candidate_patch.ratio })}
                        </p>
                      </div>
                      <div className="flex flex-wrap items-center gap-1.5">
                        <Button
                          size="sm"
                          disabled={isBtPending}
                          onClick={() => onBacktest(item, rec, recKey)}
                        >
                          {isBtPending ? <Spinner size={12} /> : <Play size={12} aria-hidden />}
                          {t('noiseDiagnose.backtestAction')}
                        </Button>
                        <Button
                          size="sm"
                          variant="secondary"
                          disabled={isProposePending}
                          onClick={() => onPropose(item, rec, recKey)}
                        >
                          {isProposePending ? <Spinner size={12} /> : <Send size={12} aria-hidden />}
                          {t('noiseDiagnose.proposeAction')}
                        </Button>
                      </div>
                    </div>
                    {bt && <BacktestCard result={bt} compact />}
                  </div>
                );
              })}
            </div>
          )}
        </article>
      ))}
    </div>
  );
}

/** Opening and refreshing only run local statistics. */
export function NoiseDiagnoseDrawer({
  open,
  onClose,
  onProposalCreated,
}: {
  open: boolean;
  onClose: () => void;
  onProposalCreated?: () => void;
}) {
  const { t, i18n } = useTranslation('alertrules');
  const diagnose = useNoiseDiagnose();
  const explain = useNoiseDiagnose();
  const backtest = useAlertBacktest();
  const createProposal = useCreateConfigProposal();
  const [backtestResults, setBacktestResults] = useState<Record<string, BacktestResult>>({});
  const [backtestingKey, setBacktestingKey] = useState<string | null>(null);
  const [proposingKey, setProposingKey] = useState<string | null>(null);

  const { mutate: runLocal } = diagnose;
  const { reset: resetExplanation } = explain;
  const runDiagnose = useCallback(() => {
    resetExplanation();
    setBacktestResults({});
    runLocal({ limit: 20 });
  }, [resetExplanation, runLocal]);

  useEffect(() => {
    if (open) runDiagnose();
  }, [open, runDiagnose]);

  const handleBacktest = (_item: NoisyRuleDiagnosis, rec: NoiseRecommendation, key: string) => {
    setBacktestingKey(key);
    backtest.mutate(
      { kind: rec.backtest_kind, window: '24h', rule: rec.candidate_patch },
      {
        onSuccess: res => setBacktestResults(prev => ({ ...prev, [key]: res })),
        onError: err => toast({ title: err.message, tone: 'bad' }),
        onSettled: () => setBacktestingKey(current => (current === key ? null : current)),
      },
    );
  };

  const handlePropose = (item: NoisyRuleDiagnosis, rec: NoiseRecommendation, key: string) => {
    setProposingKey(key);
    const domain = rec.backtest_kind === 'anomaly' ? 'anomaly_rule' : 'alert_rule';
    const entryKey = typeof rec.candidate_patch.name === 'string' ? rec.candidate_patch.name : item.rule_name;
    createProposal.mutate(
      {
        domain,
        entry_key: entryKey,
        title: `${item.rule_name} · ${t(`noiseDiagnose.action.${rec.action}`)}`.slice(0, 120),
        summary: t(`noiseDiagnose.suggestion.${rec.action}`, { duration: rec.candidate_patch.for, ratio: rec.candidate_patch.ratio }),
        payload: rec.candidate_patch,
        window: '24h',
        source: 'copilot',
      },
      {
        onSuccess: created => {
          toast({ title: t('noiseDiagnose.proposedToast', { name: item.rule_name, id: created.id }), tone: 'ok' });
          onProposalCreated?.();
        },
        onError: err => toast({ title: err.message, tone: 'bad' }),
        onSettled: () => setProposingKey(current => (current === key ? null : current)),
      },
    );
  };

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width="w-[min(760px,100vw)]"
      title={
        <span className="inline-flex items-center gap-2">
          <Activity size={16} aria-hidden className="text-accent-fg" />
          {t('noiseDiagnose.title')}
        </span>
      }
      meta={<span className="text-xs text-muted">{t('noiseDiagnose.deterministic')}</span>}
      actions={
        <Button size="sm" disabled={diagnose.isPending || explain.isPending} onClick={runDiagnose}>
          {diagnose.isPending ? <Spinner size={13} /> : <RefreshCw size={13} aria-hidden />}
          {t('noiseDiagnose.run')}
        </Button>
      }
    >
      <div className="flex flex-col gap-4 px-5 py-4">
        {diagnose.isPending && !diagnose.data && (
          <div role="status" aria-label={t('noiseDiagnose.running')}>
            <SkeletonRows rows={4} />
          </div>
        )}
        {diagnose.isError && !diagnose.data && (
          <EmptyState
            tone="bad"
            title={diagnose.error.message}
            action={<Button size="sm" onClick={runDiagnose}>{t('retry')}</Button>}
          />
        )}
        {diagnose.data && (
          <NoiseDiagnoseList
            data={explain.data ?? diagnose.data}
            onExplain={modelID => explain.mutate({ limit: 20, use_ai: true, model_id: modelID, language: i18n.language })}
            explaining={explain.isPending}
            explanationFailed={explain.isError}
            backtestResults={backtestResults}
            backtestingKey={backtestingKey}
            proposingKey={proposingKey}
            onBacktest={handleBacktest}
            onPropose={handlePropose}
          />
        )}
      </div>
    </Drawer>
  );
}
