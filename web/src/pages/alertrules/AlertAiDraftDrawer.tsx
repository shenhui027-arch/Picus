import { AlertTriangle, EyeOff, FileCheck2, Play, Send, ShieldCheck, Sparkles, Wand2 } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { Badge, Button, Drawer, Field, Segmented, Spinner, Textarea, toast } from '../../ui';
import type { RuleInput } from './api';
import { BacktestCard } from './BacktestCard';
import {
  customDraftToRuleInput,
  extractAnomalyKey,
  useAlertAiDraft,
  useAlertBacktest,
  useCreateConfigProposal,
  useSaveAnomalyDraft,
  type AIDraftResponse,
  type BacktestResult,
  type BacktestWindow,
  type DraftPreferredKind,
} from './copilotApi';

const quickChipKeys = ['growth', 'latency', 'disk'] as const;

export interface AlertAiDraftDrawerProps {
  open: boolean;
  canSaveAnomaly: boolean;
  canEditCustom: boolean;
  onClose: () => void;
  onOpenCustomEditor: (seed: Partial<RuleInput>) => void;
  onProposalCreated?: () => void;
}

/** Pure presentational preview of an AI draft result (also testable standalone). */
export function AlertAiDraftPreview({
  draft,
  draftJson,
  jsonError,
  backtest,
  backtesting,
  savingAnomaly,
  submittingProposal,
  canSaveAnomaly,
  canEditCustom,
  onDraftJsonChange,
  onRerunBacktest,
  onSaveAnomaly,
  onOpenCustomEditor,
  onSubmitProposal,
}: {
  draft: AIDraftResponse;
  draftJson: string;
  jsonError: string | null;
  backtest: BacktestResult | null;
  backtesting: boolean;
  savingAnomaly: boolean;
  submittingProposal: boolean;
  canSaveAnomaly: boolean;
  canEditCustom: boolean;
  onDraftJsonChange: (next: string) => void;
  onRerunBacktest: () => void;
  onSaveAnomaly: (mode: 'shadow' | 'active') => void;
  onOpenCustomEditor: () => void;
  onSubmitProposal: () => void;
}) {
  const { t } = useTranslation('alertrules');
  const isAnomaly = draft.kind === 'anomaly';
  const busy = savingAnomaly || submittingProposal || backtesting;

  return (
    <div className="ui-reveal flex flex-col gap-4 border-t border-panel-2 pt-4">
      <div className="flex flex-wrap items-center gap-2">
        <Badge tone={isAnomaly ? 'info' : 'accent'}>
          {t(`aiCopilot.kindBadge.${draft.kind}`)}
        </Badge>
        {isAnomaly && (draft.recommended_mode === 'shadow' || !draft.recommended_mode) && (
          <Badge tone="info">
            <span className="inline-flex items-center gap-1">
              <EyeOff size={11} aria-hidden />
              {t('aiCopilot.recommendedShadow')}
            </span>
          </Badge>
        )}
      </div>

      {draft.discovered_metrics?.length > 0 && (
        <div className="flex flex-col gap-1.5">
          <span className="text-xs font-medium text-dim">{t('aiCopilot.discoveredMetrics')}</span>
          <div className="flex flex-wrap gap-1.5">
            {draft.discovered_metrics.slice(0, 12).map(metric => (
              <span
                key={metric}
                className="rounded-md border border-line bg-panel-2/70 px-2 py-0.5 font-mono text-[11px] text-fg"
              >
                {metric}
              </span>
            ))}
          </div>
        </div>
      )}

      {draft.explanation && (
        <div className="rounded-lg border border-line bg-panel/50 px-3 py-2.5 text-[13px] leading-5">
          <div className="mb-1 text-xs font-semibold text-fg">{t('aiCopilot.explanation')}</div>
          <p className="m-0 text-muted">{draft.explanation}</p>
          {draft.recommendation && (
            <p className="mt-2 mb-0 border-t border-panel-2 pt-2 text-xs text-accent-text">
              <strong className="font-medium">{t('aiCopilot.recommendation')}：</strong>
              {draft.recommendation}
            </p>
          )}
        </div>
      )}

      {backtest ? <BacktestCard result={backtest} /> : (
        <p role="status" className="m-0 text-xs leading-5 text-muted">{t('aiCopilot.backtestStale')}</p>
      )}

      <div className="flex flex-col gap-2">
        <div className="flex flex-wrap items-center justify-between gap-2">
          <span className="text-xs font-semibold text-fg">{t('aiCopilot.draftPreview')}</span>
          <Button size="sm" disabled={busy || !!jsonError} onClick={onRerunBacktest}>
            {backtesting ? <Spinner size={13} /> : <Play size={13} aria-hidden />}
            {backtesting ? t('aiCopilot.backtesting') : t('aiCopilot.rerunBacktest')}
          </Button>
        </div>
        <Textarea
          aria-label={t('aiCopilot.draftPreview')}
          rows={10}
          spellCheck={false}
          value={draftJson}
          disabled={busy}
          onChange={e => onDraftJsonChange(e.target.value)}
          className="resize-y font-mono text-xs leading-5"
        />
        {jsonError && (
          <p role="alert" className="m-0 flex items-center gap-1.5 text-xs text-bad-text">
            <AlertTriangle size={13} aria-hidden />
            {jsonError}
          </p>
        )}
      </div>

      <div className="flex flex-col gap-2.5 rounded-xl border border-accent/30 bg-accent-soft/30 p-3">
        <p className="m-0 flex items-start gap-2 text-xs leading-5 text-muted">
          <ShieldCheck size={14} aria-hidden className="mt-0.5 shrink-0 text-accent-fg" />
          <span>{t('aiCopilot.humanConfirmHint')}</span>
        </p>
        <div className="flex flex-wrap items-center gap-2">
          {isAnomaly ? (
            <>
              <Button
                variant="primary"
                disabled={!canSaveAnomaly || busy || !!jsonError}
                onClick={() => onSaveAnomaly('shadow')}
              >
                {savingAnomaly ? <Spinner size={13} /> : <EyeOff size={14} aria-hidden />}
                {savingAnomaly ? t('aiCopilot.saving') : t('aiCopilot.saveShadow')}
              </Button>
              <Button
                disabled={!canSaveAnomaly || busy || !!jsonError}
                onClick={() => onSaveAnomaly('active')}
              >
                {t('aiCopilot.saveActive')}
              </Button>
            </>
          ) : (
            <Button
              variant="primary"
              disabled={!canEditCustom || busy || !!jsonError}
              onClick={onOpenCustomEditor}
            >
              <FileCheck2 size={14} aria-hidden />
              {t('aiCopilot.openInEditor')}
            </Button>
          )}
          <Button
            variant="secondary"
            disabled={busy || !!jsonError}
            onClick={onSubmitProposal}
          >
            {submittingProposal ? <Spinner size={13} /> : <Send size={14} aria-hidden />}
            {submittingProposal ? t('aiCopilot.submitting') : t('aiCopilot.submitProposal')}
          </Button>
        </div>
      </div>
    </div>
  );
}

/** AI Alert Copilot drawer: natural language -> live metric discovery -> PromQL/Anomaly draft -> historical backtest -> human confirmation. */
export function AlertAiDraftDrawer({
  open,
  canSaveAnomaly,
  canEditCustom,
  onClose,
  onOpenCustomEditor,
  onProposalCreated,
}: AlertAiDraftDrawerProps) {
  const { t, i18n } = useTranslation('alertrules');
  const aiDraft = useAlertAiDraft();
  const backtestMut = useAlertBacktest();
  const saveAnomaly = useSaveAnomalyDraft();
  const createProposal = useCreateConfigProposal();

  const [prompt, setPrompt] = useState('');
  const [preferredKind, setPreferredKind] = useState<DraftPreferredKind>('auto');
  const [window, setWindow] = useState<BacktestWindow>('24h');
  const [result, setResult] = useState<AIDraftResponse | null>(null);
  const [draftJson, setDraftJson] = useState('');
  const [preview, setPreview] = useState<{ draft: string; result: BacktestResult } | null>(null);
  const activeBacktest = preview?.draft === draftJson && preview.result.window === window ? preview.result : null;

  const busy = aiDraft.isPending || backtestMut.isPending || saveAnomaly.isPending || createProposal.isPending;

  const parseDraftJson = (): { value: Record<string, unknown> | null; error: string | null } => {
    if (!draftJson.trim()) return { value: null, error: t('aiCopilot.invalidJson') };
    try {
      const parsed = JSON.parse(draftJson) as unknown;
      if (!parsed || typeof parsed !== 'object' || Array.isArray(parsed)) {
        return { value: null, error: t('aiCopilot.invalidJson') };
      }
      return { value: parsed as Record<string, unknown>, error: null };
    } catch {
      return { value: null, error: t('aiCopilot.invalidJson') };
    }
  };

  const parsed = result ? parseDraftJson() : { value: null, error: null };

  const submit = (event: FormEvent) => {
    event.preventDefault();
    const trimmed = prompt.trim();
    if (!trimmed || busy) return;
    setResult(null);
    setPreview(null);
    aiDraft.mutate(
      {
        prompt: trimmed,
        preferred_kind: preferredKind,
        window,
        language: i18n.language?.startsWith('en') ? 'en' : 'zh',
      },
      {
        onSuccess: data => {
          setResult(data);
          const draft = JSON.stringify(data.rule_draft, null, 2);
          setDraftJson(draft);
          setPreview({ draft, result: data.backtest });
        },
      },
    );
  };

  const rerunBacktest = () => {
    if (busy || !result || !parsed.value) return;
    setPreview(null);
    backtestMut.mutate(
      { kind: result.kind, window, rule: parsed.value },
      {
        onSuccess: bt => setPreview({ draft: draftJson, result: bt }),
        onError: err => toast({ title: err.message, tone: 'bad' }),
      },
    );
  };

  const handleSaveAnomaly = (mode: 'shadow' | 'active') => {
    if (!canSaveAnomaly || busy || !parsed.value) return;
    const key = extractAnomalyKey(parsed.value);
    saveAnomaly.mutate(
      { draft: parsed.value, mode },
      {
        onSuccess: () => {
          toast({
            title: t('aiCopilot.savedAnomaly', {
              name: key || String(parsed.value?.title ?? ''),
              mode: t(`aiCopilot.modeText.${mode}`),
            }),
            tone: 'ok',
          });
          onClose();
        },
        onError: err => toast({ title: err.message, tone: 'bad' }),
      },
    );
  };

  const handleOpenEditor = () => {
    if (!parsed.value) return;
    onOpenCustomEditor(customDraftToRuleInput(parsed.value));
    onClose();
  };

  const handleSubmitProposal = () => {
    if (busy || !result || !parsed.value) return;
    const isAnomaly = result.kind === 'anomaly';
    const key = typeof parsed.value.name === 'string' ? parsed.value.name.trim() : '';
    const title =
      (typeof parsed.value.title === 'string' && parsed.value.title.trim()) ||
      key ||
      prompt.trim().slice(0, 60);
    createProposal.mutate(
      {
        domain: isAnomaly ? 'anomaly_rule' : 'alert_rule',
        entry_key: key,
        title,
        summary: result.explanation || prompt.trim(),
        payload: parsed.value,
        window,
        source: 'copilot',
      },
      {
        onSuccess: created => {
          toast({ title: t('aiCopilot.proposalSubmitted', { id: created.id }), tone: 'ok' });
          onProposalCreated?.();
          onClose();
        },
        onError: err => toast({ title: err.message, tone: 'bad' }),
      },
    );
  };

  const draftError =
    aiDraft.error instanceof ApiError && aiDraft.error.code === 'alertrules.model_unavailable'
      ? t('aiCopilot.modelUnavailable')
      : aiDraft.error?.message;

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width="w-[min(760px,100vw)]"
      title={
        <span className="inline-flex items-center gap-2">
          <Sparkles size={16} aria-hidden className="text-accent-fg" />
          {t('aiCopilot.title')}
        </span>
      }
      meta={<span className="text-xs text-muted">{t('aiCopilot.subtitle')}</span>}
    >
      <div className="flex flex-col gap-4 px-5 py-4">
        <form onSubmit={submit} className="flex flex-col gap-3.5">
          <Field label={t('aiCopilot.promptLabel')}>
            {control => (
              <Textarea
                {...control}
                data-autofocus
                rows={3}
                value={prompt}
                onChange={e => setPrompt(e.target.value)}
                placeholder={t('aiCopilot.promptPlaceholder')}
              />
            )}
          </Field>

          <div className="flex flex-col gap-1.5">
            <span className="text-xs text-dim">{t('aiCopilot.quickPrompts')}</span>
            <div className="flex flex-wrap gap-1.5">
              {quickChipKeys.map(key => {
                const text = t(`aiCopilot.chips.${key}`);
                return (
                  <button
                    key={key}
                    type="button"
                    onClick={() => setPrompt(text)}
                    className="motion-fast rounded-lg border border-line bg-panel/60 px-2.5 py-1 text-left text-xs text-muted transition-colors hover:border-accent/50 hover:bg-panel-2 hover:text-fg"
                  >
                    {text}
                  </button>
                );
              })}
            </div>
          </div>

          <div className="flex flex-wrap items-end justify-between gap-3">
            <div className="flex flex-col gap-1">
              <span className="text-xs text-dim">{t('aiCopilot.modeLabel')}</span>
              <Segmented<DraftPreferredKind>
                value={preferredKind}
                onChange={setPreferredKind}
                label={t('aiCopilot.modeLabel')}
                options={[
                  { value: 'auto', label: t('aiCopilot.mode.auto') },
                  { value: 'anomaly', label: t('aiCopilot.mode.anomaly') },
                  { value: 'custom', label: t('aiCopilot.mode.custom') },
                ]}
              />
            </div>

            <div className="flex flex-col gap-1">
              <span className="text-xs text-dim">{t('aiCopilot.windowLabel')}</span>
              <Segmented<BacktestWindow>
                value={window}
                onChange={setWindow}
                label={t('aiCopilot.windowLabel')}
                options={[
                  { value: '24h', label: '24h' },
                  { value: '7d', label: '7d' },
                ]}
              />
            </div>

            <Button type="submit" variant="primary" disabled={!prompt.trim() || busy}>
              {aiDraft.isPending ? <Spinner size={14} /> : <Wand2 size={14} aria-hidden />}
              {aiDraft.isPending ? t('aiCopilot.generating') : t('aiCopilot.generate')}
            </Button>
          </div>
        </form>

        {draftError && (
          <p role="alert" className="ui-reveal m-0 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] text-bad-text">
            {draftError}
          </p>
        )}

        {result && (
          <AlertAiDraftPreview
            draft={result}
            draftJson={draftJson}
            jsonError={parsed.error}
            backtest={activeBacktest}
            backtesting={backtestMut.isPending}
            savingAnomaly={saveAnomaly.isPending}
            submittingProposal={createProposal.isPending}
            canSaveAnomaly={canSaveAnomaly}
            canEditCustom={canEditCustom}
            onDraftJsonChange={setDraftJson}
            onRerunBacktest={rerunBacktest}
            onSaveAnomaly={handleSaveAnomaly}
            onOpenCustomEditor={handleOpenEditor}
            onSubmitProposal={handleSubmitProposal}
          />
        )}
      </div>
    </Drawer>
  );
}
