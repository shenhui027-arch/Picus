import {
  AlertTriangle,
  ChevronRight,
  CirclePlay,
  ExternalLink,
  Layers,
  ShieldAlert,
  Wrench,
  X,
} from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router';
import { Badge, Button, toast, Tooltip } from '../../ui';
import { prefersReducedMotion } from '../../ui/chart/theme';
import { cx } from '../../ui/cx';
import { clockText } from '../terminal/clock';
import {
  checkSessionReplayAccess,
  type CandidateKind,
  type CandidateStep,
  type ChangeSkillDraft,
  type EvidenceRef,
} from './api';
import {
  buildReplayUrl,
  groupStepsByPhase,
  isStepEvidenceUnused,
  normalizeEvidence,
  normalizeFindings,
  normalizePlan,
  partitionFindings,
  referencedEventIds,
  resolveThreeWayHighlight,
  stepsForEvent,
  type EvidenceSelection,
} from './model';

const kindTone: Record<CandidateKind, 'info' | 'warn' | 'accent'> = {
  check: 'info',
  write: 'accent',
  manual: 'warn',
};

function ReplayAction({
  evidenceRef,
  accessState,
  onOpen,
  compact = false,
}: {
  evidenceRef: EvidenceRef;
  accessState: 'checking' | 'allowed' | 'denied' | undefined;
  onOpen: (ref: EvidenceRef) => void;
  compact?: boolean;
}) {
  const { t } = useTranslation('changeSkills', { keyPrefix: 'evidence' });
  const timeLabel = clockText(evidenceRef.offset_ms);
  if (accessState === 'denied') {
    return (
      <span className="inline-flex items-center gap-1 text-xs text-warn">
        <ShieldAlert size={12} aria-hidden />
        {t('noReplayAccess')}
      </span>
    );
  }
  return (
    <Button
      size="sm"
      variant={compact ? 'ghost' : 'secondary'}
      disabled={accessState === 'checking'}
      onClick={event => {
        event.stopPropagation();
        onOpen(evidenceRef);
      }}
      className={compact ? 'h-6 px-2 text-xs' : undefined}
    >
      <CirclePlay size={12} aria-hidden />
      {t('replayAt', { time: timeLabel })}
    </Button>
  );
}

function CollapsibleGroup({
  title,
  count,
  open,
  onToggle,
  tone = 'neutral',
  children,
}: {
  title: string;
  count: number;
  open: boolean;
  onToggle: () => void;
  tone?: 'neutral' | 'warn';
  children: React.ReactNode;
}) {
  return (
    <section className="overflow-hidden rounded-[10px] border border-line bg-panel">
      <button
        type="button"
        aria-expanded={open}
        onClick={onToggle}
        className="motion-fast flex w-full items-center gap-2 border-b border-panel-2 px-3.5 py-2.5 text-left transition-colors hover:bg-panel-2/40"
      >
        <ChevronRight
          size={14}
          aria-hidden
          className={cx('motion-fast shrink-0 text-dim transition-transform', open && 'rotate-90')}
        />
        <span className="min-w-0 flex-1 text-[13px] font-semibold text-fg">{title}</span>
        <Badge tone={tone}>{count}</Badge>
      </button>
      {open && <div className="flex flex-col divide-y divide-panel-2">{children}</div>}
    </section>
  );
}

function CandidateCard({
  step,
  unused,
  highlighted,
  linkedStepIds,
  accessState,
  onSelect,
  onOpenReplay,
  onJumpToStep,
}: {
  step: CandidateStep;
  unused: boolean;
  highlighted: boolean;
  linkedStepIds: string[];
  accessState: 'checking' | 'allowed' | 'denied' | undefined;
  onSelect: () => void;
  onOpenReplay: (ref: EvidenceRef) => void;
  onJumpToStep: (stepId: string) => void;
}) {
  const { t } = useTranslation('changeSkills', { keyPrefix: 'evidence' });
  const exitFailed = step.exit_code !== null && step.exit_code !== undefined && step.exit_code !== 0;

  return (
    <div
      role="button"
      tabIndex={0}
      data-event-id={step.ref.event_id}
      onClick={onSelect}
      onKeyDown={event => {
        if (event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) {
          event.preventDefault();
          onSelect();
        }
      }}
      className={cx(
        'motion-fast flex cursor-pointer flex-col gap-2 px-3.5 py-3 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-fg/70',
        highlighted ? 'bg-selected shadow-[inset_3px_0_0_var(--color-accent-fg)]' : 'hover:bg-panel-2/40',
      )}
    >
      <div className="flex flex-wrap items-center gap-1.5">
        <span className="font-mono text-xs font-semibold tabular-nums text-muted">#{step.index}</span>
        <span className="font-mono text-[11px] tabular-nums text-dim">ev:{step.ref.event_id}</span>
        <Badge tone={kindTone[step.kind] ?? 'neutral'}>{t(`kind.${step.kind}`, { defaultValue: step.kind })}</Badge>
        {step.exit_code !== null && step.exit_code !== undefined && (
          <Badge tone={exitFailed ? 'bad' : 'ok'}>{t('exitCode', { code: step.exit_code })}</Badge>
        )}
        {step.needs_review && <Badge tone="warn">{t('needsReview')}</Badge>}
        {unused && <Badge tone="neutral">{t('unused')}</Badge>}
        <span className="ml-auto">
          <ReplayAction evidenceRef={step.ref} accessState={accessState} onOpen={onOpenReplay} compact />
        </span>
      </div>

      <pre className="m-0 overflow-x-auto rounded-md border border-line bg-code-bg px-2.5 py-1.5 font-mono text-xs leading-5 text-code-fg whitespace-pre-wrap break-all">
        <span className="select-none text-dim">$ </span>
        {step.command || '—'}
      </pre>

      <div className="flex flex-wrap items-center gap-x-2.5 gap-y-1 text-xs">
        {step.cwd && <span className="font-mono text-[11px] text-dim">{step.cwd}</span>}
        {step.action && (
          <span className="inline-flex items-center gap-1 rounded bg-panel-2 px-1.5 py-0.5 font-mono text-[11px] text-accent-text">
            <Wrench size={11} aria-hidden />
            {t('suggestedAction')}: {step.action}
          </span>
        )}
        {(step.repeats?.length ?? 0) > 0 && (
          <Badge tone="neutral">{t('repeats', { count: step.repeats!.length })}</Badge>
        )}
      </div>

      {(step.reasons?.length ?? 0) > 0 && (
        <div className="flex flex-wrap items-center gap-1">
          {step.reasons!.map(reason => (
            <span key={reason} className="rounded bg-panel-2/80 px-1.5 py-0.5 text-[11px] text-muted">
              {t(`reason.${reason}`, { defaultValue: reason })}
            </span>
          ))}
        </div>
      )}

      {linkedStepIds.length > 0 && (
        <div className="flex flex-wrap items-center gap-1.5 pt-0.5 text-[11px]">
          <span className="text-dim">{t('linkedSteps')}:</span>
          {linkedStepIds.map(id => (
            <button
              key={id}
              type="button"
              onClick={event => {
                event.stopPropagation();
                onJumpToStep(id);
              }}
              className="rounded bg-accent-soft px-1.5 py-0.5 font-mono font-medium text-accent-text hover:brightness-110"
            >
              {id}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

export function EvidenceCompareTab({
  draft,
  selection,
  onSelect,
  onJumpToStep,
}: {
  draft: ChangeSkillDraft;
  selection: EvidenceSelection;
  onSelect: (next: EvidenceSelection) => void;
  onJumpToStep: (stepId: string) => void;
}) {
  const { t } = useTranslation(['changeSkills', 'terminal']);
  const navigate = useNavigate();

  const evidence = useMemo(() => normalizeEvidence(draft.evidence), [draft.evidence]);
  const plan = useMemo(() => normalizePlan(draft.plan), [draft.plan]);
  const findings = useMemo(() => normalizeFindings(draft.findings), [draft.findings]);
  const { unregisteredSteps } = useMemo(() => partitionFindings(findings), [findings]);
  const referenced = useMemo(() => referencedEventIds(plan), [plan]);
  const highlight = useMemo(
    () => resolveThreeWayHighlight(selection, plan, evidence),
    [selection, plan, evidence],
  );
  const phaseGroups = useMemo(() => groupStepsByPhase(plan.steps), [plan.steps]);

  const [openGroups, setOpenGroups] = useState({
    steps: true,
    side: evidence.side.length > 0,
    gaps: evidence.gaps.length > 0,
    folded: false,
  });
  const [replayAccess, setReplayAccess] = useState<Record<number, 'checking' | 'allowed' | 'denied'>>({});

  const leftRef = useRef<HTMLDivElement>(null);
  const rightRef = useRef<HTMLDivElement>(null);

  const foldedHasMatch = evidence.folded.some(item => highlight.eventIds.has(item.ref.event_id));
  const sideHasMatch = evidence.side.some(item => highlight.eventIds.has(item.ref.event_id));
  const gapsHasMatch = evidence.gaps.some(item => highlight.eventIds.has(item.ref.event_id));

  useEffect(() => {
    if (!selection) return;
    const behavior = prefersReducedMotion() ? 'auto' : 'smooth';
    if (selection.kind === 'step') {
      const firstId = [...highlight.eventIds][0];
      if (firstId && leftRef.current) {
        leftRef.current
          .querySelector<HTMLElement>(`[data-event-id="${firstId}"]`)
          ?.scrollIntoView({ behavior, block: 'nearest' });
      }
    } else if (selection.kind === 'event') {
      const firstStep = [...highlight.stepIds][0];
      if (firstStep && rightRef.current) {
        rightRef.current
          .querySelector<HTMLElement>(`[data-step-id="${CSS.escape(firstStep)}"]`)
          ?.scrollIntoView({ behavior, block: 'nearest' });
      }
    }
  }, [selection, highlight.eventIds, highlight.stepIds]);

  async function openReplay(ref: EvidenceRef) {
    const cached = replayAccess[ref.session_id];
    if (cached === 'denied') {
      toast({ title: t('changeSkills:evidence.noReplayAccess'), tone: 'warn' });
      return;
    }
    if (cached === 'allowed') {
      void navigate(buildReplayUrl(ref, draft.source_change_id));
      return;
    }
    setReplayAccess(prev => ({ ...prev, [ref.session_id]: 'checking' }));
    try {
      const result = await checkSessionReplayAccess(ref.session_id);
      setReplayAccess(prev => ({ ...prev, [ref.session_id]: result }));
      if (result === 'allowed') {
        void navigate(buildReplayUrl(ref, draft.source_change_id));
      } else {
        toast({ title: t('changeSkills:evidence.noReplayAccess'), tone: 'warn' });
      }
    } catch (error) {
      setReplayAccess(prev => {
        const next = { ...prev };
        delete next[ref.session_id];
        return next;
      });
      toast({ title: error instanceof Error ? error.message : t('changeSkills:evidence.noReplayAccess'), tone: 'bad' });
    }
  }

  const totalEvents =
    evidence.steps.length + evidence.side.length + evidence.gaps.length + evidence.folded.length;

  return (
    <div className="flex flex-col gap-3">
      {/* Three-way linkage bar: command record <-> plan step <-> replay timestamp */}
      {selection ? (
        <div className="sticky top-0 z-10 flex flex-wrap items-center gap-3 rounded-[10px] border border-line bg-panel px-4 py-2.5 text-[13px] shadow-sm">
          <div className="flex min-w-0 flex-[1_1_220px] items-center gap-2">
            <span className="shrink-0 text-xs text-dim">{t('changeSkills:evidence.record')}</span>
            {highlight.primaryEventId !== null ? (
              <code className="truncate rounded bg-code-bg px-2 py-0.5 font-mono text-xs text-code-fg">
                #{highlight.primaryEventId}{' '}
                {highlight.recordCommand ||
                  (highlight.recordGap
                    ? t(`terminal:replay.timeline.gap.${highlight.recordGap}`, { defaultValue: highlight.recordGap })
                    : '')}
              </code>
            ) : (
              <span className="text-xs text-dim">—</span>
            )}
          </div>
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="text-xs text-dim">{t('changeSkills:evidence.linkedSteps')}</span>
            {highlight.stepIds.size > 0 ? (
              [...highlight.stepIds].map(stepId => (
                <button
                  key={stepId}
                  type="button"
                  onClick={() => onJumpToStep(stepId)}
                  className="rounded bg-accent-soft px-2 py-0.5 font-mono text-xs font-medium text-accent-text hover:brightness-110"
                >
                  {stepId}
                </button>
              ))
            ) : (
              <Badge tone="neutral">{t('changeSkills:evidence.unused')}</Badge>
            )}
          </div>
          <div className="ml-auto flex items-center gap-2">
            {highlight.replayRef && (
              <ReplayAction
                evidenceRef={highlight.replayRef}
                accessState={replayAccess[highlight.replayRef.session_id]}
                onOpen={ref => void openReplay(ref)}
              />
            )}
            <Button size="sm" variant="ghost" onClick={() => onSelect(null)}>
              <X size={13} aria-hidden />
              {t('changeSkills:evidence.clearSelection')}
            </Button>
          </div>
        </div>
      ) : (
        <p className="m-0 flex items-center gap-2 px-1 text-xs text-muted">
          <Layers size={14} aria-hidden className="shrink-0 text-accent-fg" />
          {t('changeSkills:evidence.selectHint')}
        </p>
      )}

      <div className="grid grid-cols-1 items-start gap-4 lg:grid-cols-2">
        {/* Left column: denoised evidence grouped into 4 sections */}
        <div ref={leftRef} className="ui-scroll flex min-w-0 flex-col gap-3 lg:max-h-[calc(100vh-260px)] lg:overflow-y-auto">
          {totalEvents === 0 ? (
            <div className="rounded-[10px] border border-line bg-panel px-4 py-8 text-center text-[13px] text-muted">
              {t('changeSkills:evidence.empty')}
            </div>
          ) : (
            <>
              <CollapsibleGroup
                title={t('changeSkills:evidence.steps')}
                count={evidence.steps.length}
                open={openGroups.steps}
                onToggle={() => setOpenGroups(prev => ({ ...prev, steps: !prev.steps }))}
              >
                {evidence.steps.length === 0 ? (
                  <p className="m-0 px-3.5 py-4 text-xs text-dim">—</p>
                ) : (
                  evidence.steps.map(step => {
                    const matched =
                      highlight.eventIds.has(step.ref.event_id) ||
                      (step.repeats ?? []).some(r => highlight.eventIds.has(r.event_id));
                    const linkedSteps = stepsForEvent(plan, step.ref.event_id, evidence).map(s => s.id);
                    return (
                      <CandidateCard
                        key={step.ref.event_id}
                        step={step}
                        unused={isStepEvidenceUnused(step, referenced)}
                        highlighted={matched}
                        linkedStepIds={linkedSteps}
                        accessState={replayAccess[step.ref.session_id]}
                        onSelect={() => onSelect({ kind: 'event', eventId: step.ref.event_id })}
                        onOpenReplay={ref => void openReplay(ref)}
                        onJumpToStep={onJumpToStep}
                      />
                    );
                  })
                )}
              </CollapsibleGroup>

              {evidence.side.length > 0 && (
                <CollapsibleGroup
                  title={t('changeSkills:evidence.side')}
                  count={evidence.side.length}
                  open={openGroups.side || sideHasMatch}
                  onToggle={() => setOpenGroups(prev => ({ ...prev, side: !prev.side }))}
                >
                  {evidence.side.map(item => {
                    const matched = highlight.eventIds.has(item.ref.event_id);
                    return (
                      <div
                        key={item.ref.event_id}
                        role="button"
                        tabIndex={0}
                        data-event-id={item.ref.event_id}
                        onClick={() => onSelect({ kind: 'event', eventId: item.ref.event_id })}
                        onKeyDown={event => {
                          if (event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) {
                            event.preventDefault();
                            onSelect({ kind: 'event', eventId: item.ref.event_id });
                          }
                        }}
                        className={cx(
                          'motion-fast flex cursor-pointer flex-col gap-1.5 px-3.5 py-2.5 transition-colors',
                          matched ? 'bg-selected shadow-[inset_3px_0_0_var(--color-accent-fg)]' : 'hover:bg-panel-2/40',
                        )}
                      >
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="font-mono text-[11px] tabular-nums text-dim">ev:{item.ref.event_id}</span>
                          <Badge tone="neutral">
                            {t(`changeSkills:evidence.sideReason.${item.reason}`, { defaultValue: item.reason })}
                          </Badge>
                          {item.exit_code !== null && item.exit_code !== undefined && (
                            <Badge tone={item.exit_code !== 0 ? 'bad' : 'ok'}>
                              {t('changeSkills:evidence.exitCode', { code: item.exit_code })}
                            </Badge>
                          )}
                          {item.retried_by ? (
                            <Badge tone="ok">
                              {t('changeSkills:evidence.retriedBy', { index: item.retried_by })}
                            </Badge>
                          ) : null}
                          <span className="ml-auto">
                            <ReplayAction
                              evidenceRef={item.ref}
                              accessState={replayAccess[item.ref.session_id]}
                              onOpen={ref => void openReplay(ref)}
                              compact
                            />
                          </span>
                        </div>
                        <pre className="m-0 overflow-x-auto rounded border border-line bg-code-bg px-2.5 py-1.5 font-mono text-xs text-code-fg whitespace-pre-wrap break-all">
                          <span className="select-none text-dim">$ </span>
                          {item.command}
                        </pre>
                      </div>
                    );
                  })}
                </CollapsibleGroup>
              )}

              {evidence.gaps.length > 0 && (
                <CollapsibleGroup
                  title={t('changeSkills:evidence.gaps')}
                  count={evidence.gaps.length}
                  open={openGroups.gaps || gapsHasMatch}
                  tone="warn"
                  onToggle={() => setOpenGroups(prev => ({ ...prev, gaps: !prev.gaps }))}
                >
                  {evidence.gaps.map(item => {
                    const matched = highlight.eventIds.has(item.ref.event_id);
                    return (
                      <div
                        key={item.ref.event_id}
                        role="button"
                        tabIndex={0}
                        data-event-id={item.ref.event_id}
                        onClick={() => onSelect({ kind: 'event', eventId: item.ref.event_id })}
                        onKeyDown={event => {
                          if (event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) {
                            event.preventDefault();
                            onSelect({ kind: 'event', eventId: item.ref.event_id });
                          }
                        }}
                        className={cx(
                          'motion-fast flex cursor-pointer items-center gap-2 px-3.5 py-2.5 text-xs transition-colors',
                          matched ? 'bg-selected shadow-[inset_3px_0_0_var(--color-accent-fg)]' : 'hover:bg-panel-2/40',
                        )}
                      >
                        <AlertTriangle size={14} aria-hidden className="shrink-0 text-warn" />
                        <span className="font-mono text-[11px] tabular-nums text-dim">ev:{item.ref.event_id}</span>
                        <span className="min-w-0 flex-1 text-warn">
                          {t(`terminal:replay.timeline.gap.${item.gap}`, { defaultValue: item.gap })}
                        </span>
                        <ReplayAction
                          evidenceRef={item.ref}
                          accessState={replayAccess[item.ref.session_id]}
                          onOpen={ref => void openReplay(ref)}
                          compact
                        />
                      </div>
                    );
                  })}
                </CollapsibleGroup>
              )}

              {evidence.folded.length > 0 && (
                <CollapsibleGroup
                  title={t('changeSkills:evidence.folded')}
                  count={evidence.folded.length}
                  open={openGroups.folded || foldedHasMatch}
                  onToggle={() => setOpenGroups(prev => ({ ...prev, folded: !prev.folded }))}
                >
                  {evidence.folded.map(item => {
                    const matched = highlight.eventIds.has(item.ref.event_id);
                    return (
                      <div
                        key={item.ref.event_id}
                        role="button"
                        tabIndex={0}
                        data-event-id={item.ref.event_id}
                        onClick={() => onSelect({ kind: 'event', eventId: item.ref.event_id })}
                        onKeyDown={event => {
                          if (event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) {
                            event.preventDefault();
                            onSelect({ kind: 'event', eventId: item.ref.event_id });
                          }
                        }}
                        className={cx(
                          'motion-fast flex cursor-pointer flex-col gap-1 px-3.5 py-2 transition-colors',
                          matched ? 'bg-selected shadow-[inset_3px_0_0_var(--color-accent-fg)]' : 'hover:bg-panel-2/40',
                        )}
                      >
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="font-mono text-[11px] tabular-nums text-dim">ev:{item.ref.event_id}</span>
                          <Badge tone="neutral">
                            {t(`changeSkills:evidence.fold.${item.reason}`, { defaultValue: item.reason })}
                          </Badge>
                          <span className="ml-auto">
                            <ReplayAction
                              evidenceRef={item.ref}
                              accessState={replayAccess[item.ref.session_id]}
                              onOpen={ref => void openReplay(ref)}
                              compact
                            />
                          </span>
                        </div>
                        <p className="m-0 break-all font-mono text-xs text-muted">
                          <span className="select-none text-dim">$ </span>
                          {item.command}
                        </p>
                      </div>
                    );
                  })}
                </CollapsibleGroup>
              )}
            </>
          )}
        </div>

        {/* Right column: plan steps grouped by phase */}
        <div ref={rightRef} className="ui-scroll flex min-w-0 flex-col gap-3 lg:max-h-[calc(100vh-260px)] lg:overflow-y-auto">
          {phaseGroups.length === 0 ? (
            <div className="rounded-[10px] border border-line bg-panel px-4 py-8 text-center text-[13px] text-muted">
              {t('changeSkills:plan.emptySteps')}
            </div>
          ) : (
            phaseGroups.map(group => (
              <section key={group.phase} className="overflow-hidden rounded-[10px] border border-line bg-panel">
                <div className="flex items-center justify-between border-b border-panel-2 px-3.5 py-2.5">
                  <h3 className="m-0 text-[13px] font-semibold text-fg">
                    {t(`changeSkills:plan.phase.${group.phase}`)}
                  </h3>
                  <Badge tone="neutral">{group.steps.length}</Badge>
                </div>
                <div className="flex flex-col divide-y divide-panel-2">
                  {group.steps.map(step => {
                    const matched = highlight.stepIds.has(step.id);
                    const unregistered = unregisteredSteps.has(step.id);
                    return (
                      <div
                        key={step.id}
                        role="button"
                        tabIndex={0}
                        data-step-id={step.id}
                        onClick={() => onSelect({ kind: 'step', stepId: step.id })}
                        onKeyDown={event => {
                          if (event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) {
                            event.preventDefault();
                            onSelect({ kind: 'step', stepId: step.id });
                          }
                        }}
                        className={cx(
                          'motion-fast flex cursor-pointer flex-col gap-2 px-3.5 py-3 text-left transition-colors focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-fg/70',
                          matched ? 'bg-selected shadow-[inset_3px_0_0_var(--color-accent-fg)]' : 'hover:bg-panel-2/40',
                        )}
                      >
                        <div className="flex flex-wrap items-center gap-1.5">
                          <span className="font-mono text-xs font-semibold text-accent-fg">{step.id}</span>
                          <Badge tone="neutral">{step.role}</Badge>
                          <span className="min-w-0 flex-1 truncate text-[13px] font-medium text-fg">{step.title}</span>
                          {unregistered && <Badge tone="warn">{t('changeSkills:plan.unregistered')}</Badge>}
                          {!step.executable && <Badge tone="warn">{t('changeSkills:plan.notExecutable')}</Badge>}
                          <Tooltip content={t('changeSkills:detail.tabs.plan')}>
                            <button
                              type="button"
                              aria-label={`${step.id} ${t('changeSkills:detail.tabs.plan')}`}
                              onClick={event => {
                                event.stopPropagation();
                                onJumpToStep(step.id);
                              }}
                              className="rounded p-1 text-dim hover:bg-panel-2 hover:text-fg"
                            >
                              <ExternalLink size={12} aria-hidden />
                            </button>
                          </Tooltip>
                        </div>

                        {step.action && (
                          <div className="flex flex-wrap items-center gap-1.5 text-xs">
                            <span className="text-dim">{t('changeSkills:plan.action')}:</span>
                            <code className="rounded bg-panel-2 px-1.5 py-0.5 font-mono text-code-fg">{step.action}</code>
                            {step.params && Object.entries(step.params).map(([k, v]) => (
                              <code key={k} className="rounded bg-code-bg px-1.5 py-0.5 font-mono text-[11px] text-muted">
                                {k}={v}
                              </code>
                            ))}
                          </div>
                        )}

                        {step.manual && (
                          <p className="m-0 rounded border border-warn/30 bg-warn-soft/50 px-2.5 py-1.5 text-xs leading-5 text-fg">
                            {step.manual}
                          </p>
                        )}

                        {step.probes && step.probes.length > 0 && (
                          <div className="flex flex-wrap items-center gap-1 text-xs">
                            <span className="text-dim">{t('changeSkills:plan.probes')}:</span>
                            {step.probes.map(probe => (
                              <code key={probe} className="rounded bg-panel-2 px-1.5 py-0.5 font-mono text-[11px] text-code-fg">
                                {probe}
                              </code>
                            ))}
                          </div>
                        )}

                        {(step.evidence?.length ?? 0) > 0 && (
                          <div className="flex flex-wrap items-center gap-1 text-xs">
                            <span className="text-dim">{t('changeSkills:plan.evidence')}:</span>
                            {step.evidence.map(evId => (
                              <button
                                key={evId}
                                type="button"
                                onClick={event => {
                                  event.stopPropagation();
                                  onSelect({ kind: 'event', eventId: evId });
                                }}
                                className={cx(
                                  'rounded px-1.5 py-0.5 font-mono text-[11px] transition-colors',
                                  highlight.eventIds.has(evId)
                                    ? 'bg-accent-soft font-semibold text-accent-text'
                                    : 'bg-panel-2 text-muted hover:text-fg',
                                )}
                              >
                                #{evId}
                              </button>
                            ))}
                          </div>
                        )}
                      </div>
                    );
                  })}
                </div>
              </section>
            ))
          )}
        </div>
      </div>
    </div>
  );
}
