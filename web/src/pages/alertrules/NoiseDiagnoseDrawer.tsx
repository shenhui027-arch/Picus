import { Activity, Play, RefreshCw, Send, Sparkles } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { Badge, Button, Drawer, EmptyState, SkeletonRows, Spinner, toast, type Tone } from '../../ui';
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

/** Presentational list of noisy rule diagnoses with 1-click backtest & proposal submission. */
export function NoiseDiagnoseList({
  data,
  backtestResults,
  backtestingKey,
  proposingKey,
  onBacktest,
  onPropose,
}: {
  data: NoiseDiagnoseResponse;
  backtestResults: Record<string, BacktestResult>;
  backtestingKey: string | null;
  proposingKey: string | null;
  onBacktest: (item: NoisyRuleDiagnosis, rec: NoiseRecommendation, key: string) => void;
  onPropose: (item: NoisyRuleDiagnosis, rec: NoiseRecommendation, key: string) => void;
}) {
  const { t } = useTranslation('alertrules');

  if (data.items.length === 0) {
    return (
      <EmptyState icon={<Activity size={18} />} title={t('noiseDiagnose.emptyTitle')}>
        {data.summary}
      </EmptyState>
    );
  }

  return (
    <div className="flex flex-col gap-3">
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-line bg-panel/50 px-3 py-2.5 text-xs">
        <span className="min-w-0 flex-1 text-muted">{data.summary}</span>
        <Badge tone={data.llm_enriched ? 'accent' : 'neutral'}>
          {t(data.llm_enriched ? 'noiseDiagnose.llmEnriched' : 'noiseDiagnose.deterministic')}
        </Badge>
      </div>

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

          {item.diagnosis && (
            <p className="m-0 text-xs leading-5 text-muted">{item.diagnosis}</p>
          )}

          {item.recommendations.length > 0 && (
            <div className="flex flex-col gap-2 border-t border-panel-2 pt-2.5">
              <span className="text-[11px] font-semibold text-dim">{t('noiseDiagnose.recommendations')}</span>
              {item.recommendations.map((rec, idx) => {
                const recKey = `${item.rule_key}:${rec.action}:${idx}`;
                const bt = backtestResults[recKey];
                const isBtPending = backtestingKey === recKey;
                const isProposePending = proposingKey === recKey;
                return (
                  <div key={recKey} className="flex flex-col gap-2 rounded-lg border border-panel-2 bg-bg/50 p-2.5">
                    <div className="flex flex-wrap items-start justify-between gap-2">
                      <div className="min-w-0 flex-1 space-y-0.5">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <Badge tone="info">
                            {t(`noiseDiagnose.action.${rec.action}`, { defaultValue: rec.action })}
                          </Badge>
                          <span className="text-xs font-medium text-fg">{rec.title}</span>
                        </div>
                        <p className="m-0 text-xs leading-4 text-muted">{rec.reason}</p>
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

/** AI Noise Diagnosis Drawer: surfaces flapping/noisy rules and 1-click backtestable tuning proposals. */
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
  const backtest = useAlertBacktest();
  const createProposal = useCreateConfigProposal();
  const [backtestResults, setBacktestResults] = useState<Record<string, BacktestResult>>({});
  const [backtestingKey, setBacktestingKey] = useState<string | null>(null);
  const [proposingKey, setProposingKey] = useState<string | null>(null);

  const runDiagnose = () => {
    diagnose.mutate({
      limit: 20,
      language: i18n.language?.startsWith('en') ? 'en' : 'zh',
    });
  };

  useEffect(() => {
    if (open && !diagnose.data && !diagnose.isPending) {
      runDiagnose();
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open]);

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
        title: `${item.rule_name} · ${rec.title}`.slice(0, 120),
        summary: rec.reason,
        payload: rec.candidate_patch,
        backtest: backtestResults[key],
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
          <Sparkles size={16} aria-hidden className="text-accent-fg" />
          {t('noiseDiagnose.title')}
        </span>
      }
      meta={<span className="text-xs text-muted">{t('noiseDiagnose.subtitle')}</span>}
      actions={
        <Button size="sm" disabled={diagnose.isPending} onClick={runDiagnose}>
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
            data={diagnose.data}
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
