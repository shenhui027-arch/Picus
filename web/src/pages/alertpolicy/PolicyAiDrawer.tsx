import { AlertCircle, CheckCircle2, Code2, Play, Sparkles, Wand2 } from 'lucide-react';
import { useEffect, useRef, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, Button, Drawer, Segmented, Spinner, Textarea, ToggleChips, Tooltip } from '../../ui';
import {
  useDraftPolicy,
  useSimulatePolicy,
  type PolicyKind,
  type SimulatePolicyResponse,
} from './api';
import { hasCompleteReplay, SimulationImpactCard } from './PolicySimulationCard';

const LOOKBACK_OPTIONS = [7, 14, 30] as const;

const PRESETS_BY_KIND: Record<PolicyKind, readonly [string, string, string]> = {
  policy: ['nightP3Digest', 'dbP1OnCall', 'stagingMute'],
  inhibit: ['dbDownInhibit500', 'nodeDownInhibitAll', 'netPartitionInhibitLatency'],
  silence: ['maintSilenceStaging', 'upgradeSilenceCheckout', 'nodeRebuildNonP1'],
  interval: ['nightNonCoreWindow', 'weekendMuteWindow', 'sundayReleaseWindow'],
};

const SAMPLE_CANDIDATES: Record<PolicyKind, Record<string, unknown>> = {
  policy: {
    name: 'night-p3-digest',
    parent: 'default',
    order: 20,
    matchers: [{ label: 'severity', op: '=', value: 'info' }],
    channels: ['ops-digest'],
    group_by: ['alertname', 'service'],
    group_wait: '1m',
    repeat_interval: '6h',
  },
  inhibit: {
    name: 'db-down-inhibits-upstream-500',
    source: [{ label: 'alertname', op: '=', value: 'DatabaseDown' }],
    target: [{ label: 'alertname', op: '=~', value: '.*HTTP500.*' }],
    equal: ['cluster', 'namespace'],
    enabled: true,
  },
  silence: {
    comment: 'Planned staging maintenance window',
    duration: '2h',
    matchers: [{ label: 'env', op: '=', value: 'staging' }],
  },
  interval: {
    name: 'night-mute-window',
    location: 'Asia/Shanghai',
    times: [{ weekdays: ['monday:friday'], times: [{ start_time: '22:00', end_time: '24:00' }] }],
  },
};

export interface PolicyAiInitialResult {
  kind?: PolicyKind;
  explanation?: string;
  candidate?: Record<string, unknown>;
  simulation?: SimulatePolicyResponse | null;
  issues?: string[];
}

export interface PolicyAiDrawerProps {
  open: boolean;
  onClose: () => void;
  kind: PolicyKind | 'auto';
  initialCandidate?: Record<string, unknown> | null;
  initialMode?: 'ai' | 'simulate';
  canDraft?: boolean;
  canApply?: boolean;
  onApply: (candidate: Record<string, unknown>, kind: PolicyKind) => void;
  initialResult?: PolicyAiInitialResult;
}

/** Resolves the effective policy kind to send to /simulate (always uses current resultKind, never stale prop 'auto'). */
export function resolveSimulateKind(propKind: PolicyKind | 'auto', resultKind: PolicyKind): PolicyKind {
  return resultKind || (propKind === 'auto' ? 'policy' : propKind);
}

/** Returns whether a drafted/simulated candidate may be applied to the target form without kind mismatch. */
export function isPolicyCandidateApplicable({
  kind,
  resultKind,
  candidate,
  canApply,
  simulation,
  lookbackDays,
}: {
  kind: PolicyKind | 'auto';
  resultKind: PolicyKind;
  candidate: Record<string, unknown> | null;
  canApply: boolean;
  simulation: SimulatePolicyResponse | null;
  lookbackDays?: number;
}): boolean {
  if (!candidate || !canApply) return false;
  if (kind !== 'auto' && resultKind !== kind) return false;
  // Only the server can validate all silence matcher aliases and time bounds together.
  if (resultKind === 'silence' && !simulation) return false;
  return !simulation || (simulation.valid && (lookbackDays === undefined || simulation.lookback_days === lookbackDays));
}

/**
 * Unified AI Policy & 7-Day Historical Replay Simulation Drawer for Alertmanager Policies,
 * Inhibit Rules, Time Intervals, and Silences. Strictly read-only: applying hands the candidate
 * into the existing editor dialog and NEVER auto-saves without human review.
 */
export function PolicyAiDrawer({
  open,
  onClose,
  kind,
  initialCandidate,
  initialMode = 'ai',
  canDraft = true,
  canApply = true,
  onApply,
  initialResult,
}: PolicyAiDrawerProps) {
  const { t, i18n } = useTranslation('alertpolicy');
  const draftMutation = useDraftPolicy();
  const simMutation = useSimulatePolicy();

  const fallbackKind: PolicyKind = kind === 'auto' ? 'policy' : kind;
  const initialResolvedKind: PolicyKind = initialResult?.kind ?? fallbackKind;

  const [mode, setMode] = useState<'ai' | 'simulate'>(initialMode);
  const [prompt, setPrompt] = useState('');
  const [lookbackDays, setLookbackDays] = useState(initialResult?.simulation?.lookback_days ?? 7);
  const [candidateText, setCandidateText] = useState(() =>
    JSON.stringify(initialResult?.candidate ?? initialCandidate ?? SAMPLE_CANDIDATES[initialResolvedKind], null, 2),
  );
  const [jsonError, setJsonError] = useState('');
  const [explanation, setExplanation] = useState(initialResult?.explanation ?? '');
  const [candidate, setCandidate] = useState<Record<string, unknown> | null>(
    initialResult?.candidate ?? initialCandidate ?? null,
  );
  const [resultKind, setResultKind] = useState<PolicyKind>(initialResolvedKind);
  const [simulation, setSimulation] = useState<SimulatePolicyResponse | null>(initialResult?.simulation ?? null);
  const [issues, setIssues] = useState<string[]>(initialResult?.issues ?? []);

  const prevOpenRef = useRef(false);
  useEffect(() => {
    if (open && !prevOpenRef.current) {
      const nextKind = initialResult?.kind ?? fallbackKind;
      setMode(initialMode);
      setResultKind(nextKind);
      const next = initialResult?.candidate ?? initialCandidate ?? null;
      setCandidate(next);
      setCandidateText(JSON.stringify(next ?? SAMPLE_CANDIDATES[nextKind], null, 2));
      setJsonError('');
      setPrompt('');
      setExplanation(initialResult?.explanation ?? '');
      setIssues(initialResult?.issues ?? []);
      setSimulation(initialResult?.simulation ?? null);
      if (initialResult?.simulation) setLookbackDays(initialResult.simulation.lookback_days);
      if (initialMode === 'simulate' && initialCandidate && !initialResult) {
        simMutation.mutate(
          { kind: nextKind, candidate: initialCandidate, lookback_days: lookbackDays },
          { onSuccess: res => setSimulation(res) },
        );
      }
    }
    prevOpenRef.current = open;
  }, [open, initialMode, initialCandidate, kind]); // eslint-disable-line react-hooks/exhaustive-deps

  const busy = draftMutation.isPending || simMutation.isPending;
  const displayKind: PolicyKind = kind === 'auto' ? resultKind : kind;
  const presets = PRESETS_BY_KIND[displayKind];

  // Editing the JSON invalidates the parsed candidate and its replay together.
  const editCandidate = (text: string) => {
    setCandidateText(text);
    setCandidate(null);
    setSimulation(null);
    setIssues([]);
    setExplanation('');
    setJsonError('');
    if (draftMutation.isError) draftMutation.reset();
    if (simMutation.isError) simMutation.reset();
  };

  const runDraft = (event?: FormEvent) => {
    event?.preventDefault();
    const trimmed = prompt.trim();
    if (!trimmed || busy || !canDraft) return;
    editCandidate('');
    draftMutation.mutate(
      { prompt: trimmed, kind, lookback_days: lookbackDays, language: i18n.language },
      {
        onSuccess: res => {
          setResultKind(res.kind || fallbackKind);
          setExplanation(res.explanation || '');
          setCandidate(res.candidate && typeof res.candidate === 'object' ? res.candidate : null);
          setCandidateText(JSON.stringify(res.candidate ?? {}, null, 2));
          setSimulation(res.simulation ?? null);
          setIssues(res.issues ?? []);
        },
      },
    );
  };

  const runSimulate = (overrideCandidate?: Record<string, unknown>) => {
    if (busy) return;
    let parsed: Record<string, unknown>;
    if (overrideCandidate) {
      parsed = overrideCandidate;
    } else {
      try {
        const raw = JSON.parse(candidateText);
        if (!raw || typeof raw !== 'object' || Array.isArray(raw)) {
          setJsonError(t('ai.jsonMustBeObject'));
          return;
        }
        parsed = raw as Record<string, unknown>;
      } catch (err) {
        setJsonError(t('ai.jsonInvalid', { message: err instanceof Error ? err.message : String(err) }));
        return;
      }
    }
    const simKind = resolveSimulateKind(kind, resultKind);
    setJsonError('');
    draftMutation.reset();
    setCandidate(parsed);
    setExplanation('');
    setSimulation(null);
    setIssues([]);
    simMutation.mutate(
      { kind: simKind, candidate: parsed, lookback_days: lookbackDays },
      {
        onSuccess: res => {
          setSimulation(res);
          setIssues(res.valid ? [] : res.issues ?? []);
        },
      },
    );
  };

  const handleClose = () => {
    draftMutation.reset();
    simMutation.reset();
    onClose();
  };

  const kindMismatch = kind !== 'auto' && resultKind !== kind;
  const canApplyNow = !busy && !simMutation.isError && isPolicyCandidateApplicable({ kind, resultKind, candidate, canApply, simulation, lookbackDays });

  const handleApply = () => {
    if (!candidate || !canApplyNow) return;
    onApply(candidate, resultKind);
    handleClose();
  };

  const apiError = draftMutation.error?.message || simMutation.error?.message;
  const applyDisabledTooltip = !canApply
    ? t('readOnly')
    : kindMismatch
      ? t('ai.kindMismatch', {
          actual: t(`ai.kind.${resultKind}`),
          expected: t(`ai.kind.${displayKind}`),
        })
      : '';

  return (
    <Drawer
      open={open}
      onClose={handleClose}
      width="w-[min(740px,100vw)]"
      title={
        <span className="inline-flex items-center gap-2">
          <Sparkles size={16} aria-hidden className="text-accent-fg" />
          <span>{t('ai.title')}</span>
        </span>
      }
      meta={
        <span className="flex flex-wrap items-center gap-2 text-xs text-dim">
          <Badge tone="accent">{t(`ai.kind.${displayKind}`)}</Badge>
          <span>{t(`ai.subtitle.${displayKind}`)}</span>
        </span>
      }
      footer={
        <div className="flex w-full flex-wrap items-center justify-between gap-2">
          <span className="text-[11.5px] text-dim">{t('ai.safetyNote')}</span>
          <div className="flex items-center gap-2">
            <Button variant="ghost" onClick={handleClose}>{t('cancel')}</Button>
            <Tooltip content={applyDisabledTooltip} disabled={!applyDisabledTooltip}>
              <span tabIndex={applyDisabledTooltip ? 0 : undefined} className="inline-flex">
                <Button variant="primary" disabled={!canApplyNow} onClick={handleApply}>
                  <CheckCircle2 size={14} aria-hidden />
                  <span>{t('ai.applyToForm')}</span>
                </Button>
              </span>
            </Tooltip>
          </div>
        </div>
      }
    >
      <div className="flex flex-col gap-4 px-5 py-4">
        <div className="flex flex-wrap items-center justify-between gap-2.5">
          <Segmented<'ai' | 'simulate'>
            value={mode}
            onChange={setMode}
            label={t('ai.modeLabel')}
            options={[
              { value: 'ai', label: t('ai.mode.ai') },
              { value: 'simulate', label: t('ai.mode.simulate') },
            ]}
          />
          <div className="flex items-center gap-2">
            <span className="text-xs text-dim">{t('ai.lookback')}</span>
            <ToggleChips
              single
              aria-label={t('ai.lookback')}
              value={[String(lookbackDays)]}
              disabled={busy}
              onChange={([v]) => {
                if (!v || Number(v) === lookbackDays) return;
                setLookbackDays(Number(v));
                setSimulation(null);
                setIssues([]);
                setExplanation('');
                simMutation.reset();
              }}
              options={LOOKBACK_OPTIONS.map(days => ({
                value: String(days),
                label: t('ai.lookbackDays', { days }),
              }))}
            />
          </div>
        </div>

        {mode === 'ai' ? (
          <form onSubmit={runDraft} className="flex flex-col gap-3 rounded-xl border border-line bg-bg/40 p-3.5">
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="mr-0.5 text-[11.5px] text-dim">{t('ai.presetsLabel')}</span>
              {presets.map(presetKey => (
                <button
                  key={presetKey}
                  type="button"
                  disabled={busy}
                  onClick={() => setPrompt(t(`ai.presets.${presetKey}.prompt`))}
                  className="motion-fast rounded-full border border-line bg-panel px-2.5 py-1 text-xs text-muted transition-colors hover:border-line-strong hover:bg-panel-2 hover:text-fg disabled:opacity-50"
                >
                  {t(`ai.presets.${presetKey}.label`)}
                </button>
              ))}
            </div>

            <Textarea
              data-autofocus
              rows={3}
              aria-label={t('ai.promptLabel')}
              placeholder={t(`ai.promptPlaceholder.${displayKind}`)}
              value={prompt}
              disabled={busy || !canDraft}
              onChange={e => setPrompt(e.target.value)}
              onKeyDown={e => {
                if ((e.ctrlKey || e.metaKey) && e.key === 'Enter') {
                  e.preventDefault();
                  runDraft();
                }
              }}
            />

            <div className="flex flex-wrap items-center justify-between gap-2">
              <span className="text-xs text-dim">
                {canDraft ? t('ai.promptHint') : t('readOnly')}
              </span>
              <div className="flex flex-wrap items-center gap-2">
                {candidate && (
                  <Button
                    type="button"
                    size="sm"
                    variant="ghost"
                    disabled={busy}
                    onClick={() => runSimulate(candidate)}
                  >
                    <Play size={13} aria-hidden />
                    <span>{t('ai.resimulate')}</span>
                  </Button>
                )}
                <Button type="submit" variant="primary" disabled={!canDraft || !prompt.trim() || busy}>
                  {draftMutation.isPending ? <Spinner size={13} /> : <Wand2 size={14} aria-hidden />}
                  <span>{draftMutation.isPending ? t('ai.generating') : t('ai.generateAndSimulate')}</span>
                </Button>
              </div>
            </div>
          </form>
        ) : (
          <div className="flex flex-col gap-3 rounded-xl border border-line bg-bg/40 p-3.5">
            <div className="flex items-center justify-between gap-2">
              <span className="flex items-center gap-1.5 text-xs font-medium text-fg">
                <Code2 size={14} aria-hidden className="text-muted" />
                {t('ai.candidateJson')}
              </span>
              <button
                type="button"
                disabled={busy}
                onClick={() => {
                  editCandidate(JSON.stringify(SAMPLE_CANDIDATES[displayKind], null, 2));
                  setResultKind(displayKind);
                }}
                className="motion-fast text-xs text-muted transition-colors hover:text-fg disabled:opacity-50"
              >
                {t('ai.fillTemplate')}
              </button>
            </div>
            <Textarea
              data-autofocus
              editor
              rows={9}
              spellCheck={false}
              aria-label={t('ai.candidateJson')}
              aria-invalid={jsonError ? true : undefined}
              value={candidateText}
              disabled={busy}
              onChange={e => editCandidate(e.target.value)}
              className="font-mono text-xs leading-5"
            />
            {jsonError && <p role="alert" className="m-0 text-xs text-bad">{jsonError}</p>}
            <div className="flex items-center justify-between gap-2">
              <span className="text-xs text-dim">{t('ai.simulateHint')}</span>
              <Button variant="primary" disabled={busy || !candidateText.trim()} onClick={() => runSimulate()}>
                {simMutation.isPending ? <Spinner size={13} /> : <Play size={14} aria-hidden />}
                <span>{simMutation.isPending ? t('ai.simulating') : t('ai.simulateDraft')}</span>
              </Button>
            </div>
          </div>
        )}

        {apiError && (
          <div role="alert" className="ui-reveal flex items-start gap-2 rounded-lg border border-bad-line bg-bad-soft px-3 py-2.5 text-[13px] text-bad-text">
            <AlertCircle size={15} aria-hidden className="mt-0.5 shrink-0" />
            <span>{apiError}</span>
          </div>
        )}

        {kindMismatch && (
          <div
            role="alert"
            data-testid="kind-mismatch-warning"
            className="ui-reveal flex items-start gap-2 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2 text-xs leading-5 text-warn"
          >
            <AlertCircle size={14} aria-hidden className="mt-0.5 shrink-0" />
            <span>
              {t('ai.kindMismatch', {
                actual: t(`ai.kind.${resultKind}`),
                expected: t(`ai.kind.${displayKind}`),
              })}
            </span>
          </div>
        )}

        {explanation && simulation && hasCompleteReplay(simulation) && simulation.risk_level === 'low' && (
          <div className="ui-reveal rounded-xl border border-line bg-panel/60 px-3.5 py-2.5 text-xs leading-5 text-fg">
            <span className="mr-1.5 font-semibold text-accent-text">{t('ai.explanationLabel')}</span>
            <span>{explanation}</span>
          </div>
        )}

        {issues.length > 0 && (!simulation || simulation.valid) && (
          <div role="alert" className="ui-reveal rounded-lg border border-warn/40 bg-warn-soft px-3 py-2 text-xs text-warn">
            <ul className="m-0 list-disc space-y-0.5 pl-4">
              {issues.map((issue, idx) => <li key={idx}>{issue}</li>)}
            </ul>
          </div>
        )}

        {simulation && <SimulationImpactCard simulation={simulation} />}

        {candidate && mode === 'ai' && (
          <section className="ui-reveal flex flex-col gap-2 rounded-xl border border-line bg-bg/40 p-3.5">
            <div className="flex items-center justify-between gap-2">
              <span className="flex items-center gap-1.5 text-xs font-semibold text-fg">
                <Code2 size={14} aria-hidden className="text-muted" />
                {t('ai.candidatePreview')}
              </span>
              <Button
                size="sm"
                variant="ghost"
                onClick={() => {
                  setCandidateText(JSON.stringify(candidate, null, 2));
                  setMode('simulate');
                }}
              >
                {t('ai.editAndResimulate')}
              </Button>
            </div>
            <pre className="m-0 max-h-52 overflow-auto rounded-lg border border-line bg-code-bg p-3 font-mono text-[11.5px] leading-5 text-code-fg">
              {JSON.stringify(candidate, null, 2)}
            </pre>
          </section>
        )}
      </div>
    </Drawer>
  );
}
