import { AlertTriangle, HelpCircle, RotateCcw } from 'lucide-react';
import { useEffect, useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, Panel } from '../../ui';
import { prefersReducedMotion } from '../../ui/chart/theme';
import { cx } from '../../ui/cx';
import type { ChangeSkillDraft } from './api';
import {
  groupStepsByPhase,
  normalizeFindings,
  normalizePlan,
  partitionFindings,
} from './model';

export interface PlanFocusTarget {
  step?: string;
  field?: string;
}

export function scrollToPlanTarget(id: string) {
  document.getElementById(id)?.scrollIntoView({ behavior: prefersReducedMotion() ? 'auto' : 'smooth', block: 'center' });
}

/** The element id a focus target scrolls to, or '' when it names nothing on the plan. */
export function planTargetId(target: PlanFocusTarget): string {
  if (target.step) return `plan-step-${target.step}`;
  switch (target.field) {
    case 'version_pairs': return 'plan-version-pairs';
    case 'roles': return 'plan-roles';
    case 'params': return 'plan-params';
    case 'rollback': return 'plan-rollback';
    default: return '';
  }
}

export function PlanTab({
  draft,
  focusedTarget,
  onJumpToEvidence,
}: {
  draft: ChangeSkillDraft;
  focusedTarget: PlanFocusTarget | null;
  onJumpToEvidence: (eventId: number) => void;
}) {
  const { t } = useTranslation('changeSkills');
  const plan = useMemo(() => normalizePlan(draft.plan), [draft.plan]);
  const findings = useMemo(() => normalizeFindings(draft.findings), [draft.findings]);
  const { byStep, unregisteredSteps } = useMemo(() => partitionFindings(findings), [findings]);
  const phaseGroups = useMemo(() => groupStepsByPhase(plan.steps), [plan.steps]);
  const roles = useMemo(() => [...plan.roles].sort((a, b) => a.order - b.order), [plan.roles]);

  useEffect(() => {
    const targetId = focusedTarget ? planTargetId(focusedTarget) : '';
    if (!targetId) return;
    scrollToPlanTarget(targetId);
  }, [focusedTarget]);

  const scrollToStep = (stepId: string) => {
    scrollToPlanTarget(`plan-step-${stepId}`);
  };

  const metaCount = (roles.length > 0 ? 1 : 0) + (plan.version_pairs.length > 0 ? 1 : 0) + (plan.params.length > 0 ? 1 : 0);
  const hasOverview = Boolean(plan.description || plan.summary || metaCount > 0);

  return (
    <div className="flex flex-col gap-4">
      {hasOverview && (
        <Panel title={t('plan.summary')} className="flex flex-col divide-y divide-panel-2">
          {(plan.description || plan.summary) && (
            <div className="flex flex-col gap-1.5 px-4 py-3">
              {plan.description && <p className="m-0 text-[13px] leading-5 text-fg">{plan.description}</p>}
              {plan.summary && (
                <p className="m-0 whitespace-pre-line text-[13px] leading-5 text-muted">{plan.summary}</p>
              )}
            </div>
          )}
          {metaCount > 0 && (
            <div
              className={cx(
                'grid grid-cols-1 divide-y divide-panel-2 lg:divide-x lg:divide-y-0',
                metaCount === 3 ? 'lg:grid-cols-3' : metaCount === 2 ? 'lg:grid-cols-2' : '',
              )}
            >
              {roles.length > 0 && (
                <div id="plan-roles" className="flex min-w-0 flex-col gap-2 px-4 py-3">
                  <h3 className="m-0 text-xs font-medium text-muted">{t('plan.roles')}</h3>
                  <div className="flex flex-col gap-1.5">
                    {roles.map(role => (
                      <div key={role.name} className="flex items-center gap-2 text-[13px]">
                        <span className="font-mono font-medium text-fg">{role.name}</span>
                        <span className="ml-auto text-xs text-muted">
                          {t('plan.minNodes', { count: role.min_nodes })} · {t('plan.order', { order: role.order })}
                        </span>
                      </div>
                    ))}
                  </div>
                </div>
              )}

              {plan.version_pairs.length > 0 && (
                <div id="plan-version-pairs" className="flex min-w-0 flex-col gap-2 px-4 py-3">
                  <h3 className="m-0 text-xs font-medium text-muted">{t('plan.versionPairs')}</h3>
                  <div className="flex flex-wrap gap-2">
                    {plan.version_pairs.map((pair, idx) => (
                      <code
                        key={`${pair.from}-${pair.to}-${idx}`}
                        className={cx(
                          'rounded border px-2 py-1 font-mono text-xs',
                          focusedTarget?.field === 'version_pairs'
                            ? 'border-accent bg-accent-soft text-accent-text'
                            : 'border-line bg-code-bg text-code-fg',
                        )}
                      >
                        {pair.from} → {pair.to}
                      </code>
                    ))}
                  </div>
                </div>
              )}

              {plan.params.length > 0 && (
                <div id="plan-params" className="flex min-w-0 flex-col gap-2 px-4 py-3">
                  <h3 className="m-0 text-xs font-medium text-muted">{t('plan.params')}</h3>
                  <div className="flex flex-col gap-2">
                    {plan.params.map(param => (
                      <div key={param.name} className="flex flex-col gap-0.5 text-[13px]">
                        <div className="flex flex-wrap items-center gap-1.5">
                          <code className="font-mono font-medium text-fg">{param.name}</code>
                          <Badge tone="neutral">{t(`plan.paramKind.${param.kind}`, { defaultValue: param.kind })}</Badge>
                          {param.required && <Badge tone="info">{t('plan.required')}</Badge>}
                          {param.default && <span className="ml-auto text-xs text-dim">{t('plan.defaultValue', { value: param.default })}</span>}
                        </div>
                        {(param.values?.length ?? 0) > 0 && (
                          <p className="m-0 font-mono text-[11px] text-muted">{param.values!.join(', ')}</p>
                        )}
                        {(param.min !== undefined || param.max !== undefined) && (
                          <p className="m-0 font-mono text-[11px] text-muted">
                            {param.min ?? ''}..{param.max ?? ''}
                          </p>
                        )}
                      </div>
                    ))}
                  </div>
                </div>
              )}
            </div>
          )}
        </Panel>
      )}

      {plan.open_questions.length > 0 && (
        <section
          aria-label={t('detail.openQuestions')}
          className="flex flex-col gap-1.5 rounded-[10px] border border-warn/40 bg-warn-soft px-4 py-3"
        >
          <h3 className="m-0 flex items-center gap-1.5 text-[13px] font-semibold text-warn">
            <HelpCircle size={14} aria-hidden />
            {t('detail.openQuestions')}
          </h3>
          <ul className="m-0 flex list-disc flex-col gap-1 pl-5 text-[13px] leading-5 text-fg">
            {plan.open_questions.map((question, idx) => (
              <li key={idx}>{question}</li>
            ))}
          </ul>
        </section>
      )}

      {/* Steps grouped by phase */}
      {phaseGroups.length === 0 ? (
        <Panel className="px-4 py-6 text-center text-[13px] text-muted">{t('plan.emptySteps')}</Panel>
      ) : (
        <div className="flex flex-col gap-3">
          {phaseGroups.map(group => (
            <Panel
              key={group.phase}
              title={t(`plan.phase.${group.phase}`)}
              actions={<Badge tone="neutral">{group.steps.length}</Badge>}
            >
              <div className="flex flex-col divide-y divide-panel-2">
                {group.steps.map(step => {
                  const stepFindings = byStep.get(step.id) ?? [];
                  const unregistered = unregisteredSteps.has(step.id);
                  const isFocused = focusedTarget?.step === step.id;
                  const focusedField = isFocused ? focusedTarget?.field : undefined;

                  return (
                    <div
                      key={step.id}
                      id={`plan-step-${step.id}`}
                      className={cx(
                        'motion-fast flex flex-col gap-2.5 px-4 py-3.5 transition-colors',
                        isFocused && 'bg-selected shadow-[inset_3px_0_0_var(--color-accent-fg)]',
                      )}
                    >
                      <div className="flex flex-wrap items-center gap-2">
                        <span className="font-mono text-xs font-semibold text-accent-fg">{step.id}</span>
                        <Badge tone="neutral">{step.role}</Badge>
                        <h3 className="m-0 min-w-0 flex-1 text-sm font-semibold text-fg">{step.title}</h3>
                        {unregistered && <Badge tone="warn">{t('plan.unregistered')}</Badge>}
                        {!step.executable && <Badge tone="warn">{t('plan.notExecutable')}</Badge>}
                      </div>

                      {step.action && (
                        <div className="flex flex-wrap items-center gap-2 text-xs">
                          <span className="text-dim">{t('plan.action')}:</span>
                          <code
                            className={cx(
                              'rounded px-1.5 py-0.5 font-mono',
                              focusedField === 'action' ? 'bg-bad-soft text-bad-text' : 'bg-panel-2 text-code-fg',
                            )}
                          >
                            {step.action}
                          </code>
                          {step.params && Object.entries(step.params).map(([k, v]) => (
                            <code
                              key={k}
                              className={cx(
                                'rounded px-1.5 py-0.5 font-mono text-[11px]',
                                focusedField === `params.${k}` || focusedField === 'params'
                                  ? 'border border-bad-line bg-bad-soft text-bad-text'
                                  : 'bg-code-bg text-muted',
                              )}
                            >
                              {k}={v}
                            </code>
                          ))}
                        </div>
                      )}

                      {step.manual && (
                        <div
                          className={cx(
                            'rounded-lg border px-3 py-2 text-[13px] leading-5',
                            focusedField === 'manual'
                              ? 'border-bad-line bg-bad-soft text-bad-text'
                              : 'border-warn/35 bg-warn-soft/50 text-fg',
                          )}
                        >
                          <span className="mr-1.5 text-xs font-medium text-warn">{t('plan.manual')}:</span>
                          {step.manual}
                        </div>
                      )}

                      {step.probes && step.probes.length > 0 && (
                        <div className="flex flex-wrap items-center gap-1.5 text-xs">
                          <span className="text-dim">{t('plan.probes')}:</span>
                          {step.probes.map(probe => (
                            <code
                              key={probe}
                              className={cx(
                                'rounded px-1.5 py-0.5 font-mono text-[11px]',
                                focusedField === 'probes' ? 'bg-bad-soft text-bad-text' : 'bg-panel-2 text-code-fg',
                              )}
                            >
                              {probe}
                            </code>
                          ))}
                        </div>
                      )}

                      <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5 text-xs">
                        {(step.evidence?.length ?? 0) > 0 && (
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span className="text-dim">{t('plan.evidence')}:</span>
                            {step.evidence.map(evId => (
                              <button
                                key={evId}
                                type="button"
                                onClick={() => onJumpToEvidence(evId)}
                                className={cx(
                                  'rounded px-1.5 py-0.5 font-mono text-[11px] transition-colors',
                                  focusedField === 'evidence'
                                    ? 'bg-bad-soft text-bad-text hover:brightness-110'
                                    : 'bg-accent-soft text-accent-text hover:brightness-110',
                                )}
                              >
                                #{evId}
                              </button>
                            ))}
                          </div>
                        )}
                        {(step.depends_on?.length ?? 0) > 0 && (
                          <div className="flex flex-wrap items-center gap-1.5">
                            <span className="text-dim">{t('plan.dependsOn')}:</span>
                            {step.depends_on!.map(depId => (
                              <button
                                key={depId}
                                type="button"
                                onClick={() => scrollToStep(depId)}
                                className="rounded bg-panel-2 px-1.5 py-0.5 font-mono text-[11px] text-muted hover:text-fg"
                              >
                                {depId}
                              </button>
                            ))}
                          </div>
                        )}
                      </div>

                      {stepFindings.length > 0 && (
                        <ul className="m-0 flex list-none flex-col gap-1 p-0 pt-1">
                          {stepFindings.map((finding, idx) => (
                            <li key={`${finding.rule}-${idx}`} className="flex items-center gap-2 text-xs">
                              <Badge tone={finding.level === 'error' ? 'bad' : 'warn'}>
                                {t(`rule.${finding.rule}`, { defaultValue: finding.rule })}
                              </Badge>
                              {finding.field && <code className="font-mono text-[11px] text-dim">{finding.field}</code>}
                              <span className="text-muted">{finding.message}</span>
                            </li>
                          ))}
                        </ul>
                      )}
                    </div>
                  );
                })}
              </div>
            </Panel>
          ))}
        </div>
      )}

      {/* Rollback plan */}
      {plan.rollback.length === 0 ? (
        <p id="plan-rollback" className="m-0 flex items-center gap-1.5 px-1 text-xs text-dim">
          <RotateCcw size={12} aria-hidden />
          <span>{t('plan.rollback')}: —</span>
        </p>
      ) : (
        <div id="plan-rollback">
          <Panel
            title={
              <span className="inline-flex items-center gap-1.5">
                <RotateCcw size={14} aria-hidden className="text-muted" />
                {t('plan.rollback')}
              </span>
            }
          >
            <div className="flex flex-col divide-y divide-panel-2">
              {plan.rollback.map((rb, idx) => (
                <div key={`${rb.for_step}-${idx}`} className="flex flex-wrap items-center gap-2 px-4 py-2.5 text-[13px]">
                  <span className="text-xs text-dim">{t('plan.forStep')}:</span>
                  <code className="rounded bg-panel-2 px-1.5 py-0.5 font-mono text-xs text-accent-fg">{rb.for_step}</code>
                  {rb.action && (
                    <>
                      <code className="rounded bg-code-bg px-1.5 py-0.5 font-mono text-xs text-code-fg">{rb.action}</code>
                      {rb.params && Object.entries(rb.params).map(([k, v]) => (
                        <code key={k} className="rounded bg-code-bg px-1.5 py-0.5 font-mono text-[11px] text-muted">
                          {k}={v}
                        </code>
                      ))}
                    </>
                  )}
                  {rb.none && (
                    <>
                      <Badge tone="neutral">{t('plan.rollbackNone')}</Badge>
                      <span className="min-w-0 flex-1 text-muted">{rb.none}</span>
                    </>
                  )}
                  {rb.manual && <span className="min-w-0 flex-1 text-muted">{rb.manual}</span>}
                </div>
              ))}
            </div>
          </Panel>
        </div>
      )}

      {(plan.risks.length > 0 || plan.manual.length > 0) && (
        <div className={cx('grid grid-cols-1 items-start gap-4', plan.risks.length > 0 && plan.manual.length > 0 && 'lg:grid-cols-2')}>
          {plan.risks.length > 0 && (
            <Panel
              title={
                <span className="inline-flex items-center gap-1.5">
                  <AlertTriangle size={14} aria-hidden className="text-warn" />
                  {t('plan.risks')}
                </span>
              }
            >
              <ul className="m-0 flex list-disc flex-col gap-1.5 px-8 py-3 text-[13px] leading-5 text-fg">
                {plan.risks.map((risk, idx) => (
                  <li key={idx}>{risk}</li>
                ))}
              </ul>
            </Panel>
          )}
          {plan.manual.length > 0 && (
            <Panel title={t('plan.manual')}>
              <ul className="m-0 flex list-disc flex-col gap-1.5 px-8 py-3 text-[13px] leading-5 text-fg">
                {plan.manual.map((note, idx) => (
                  <li key={idx}>{note}</li>
                ))}
              </ul>
            </Panel>
          )}
        </div>
      )}
    </div>
  );
}
