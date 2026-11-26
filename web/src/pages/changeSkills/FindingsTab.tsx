import { CheckCircle2, MapPin } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, Button, EmptyState, Panel } from '../../ui';
import type { ChangeSkillDraft, Finding } from './api';
import { normalizeFindings, normalizePlan, partitionFindings } from './model';
import type { PlanFocusTarget } from './PlanTab';

function FindingRows({
  items,
  stepTitles,
  onLocate,
}: {
  items: Finding[];
  stepTitles: Map<string, string>;
  onLocate: (target: PlanFocusTarget) => void;
}) {
  const { t } = useTranslation('changeSkills');
  return (
    <ul className="m-0 flex list-none flex-col divide-y divide-panel-2 p-0">
      {items.map((item, idx) => {
        const title = item.step ? stepTitles.get(item.step) : undefined;
        const canLocate = Boolean(item.step || item.field);
        return (
          <li key={`${item.rule}-${item.step ?? ''}-${item.field ?? ''}-${idx}`} className="flex flex-wrap items-start gap-3 px-4 py-3">
            <Badge tone={item.level === 'error' ? 'bad' : 'warn'}>
              {t(`rule.${item.rule}`, { defaultValue: item.rule })}
            </Badge>
            <div className="min-w-0 flex-1">
              <p className="m-0 text-[13px] leading-5 text-fg">{item.message}</p>
              <div className="mt-1 flex flex-wrap items-center gap-2 font-mono text-[11px] text-dim">
                <span>{item.rule}</span>
                {item.step && (
                  <span>
                    {item.step}
                    {title ? ` (${title})` : ''}
                  </span>
                )}
                {item.field && <span>{item.field}</span>}
              </div>
            </div>
            {canLocate && (
              <Button size="sm" onClick={() => onLocate({ step: item.step, field: item.field })}>
                <MapPin size={12} aria-hidden />
                {t('findings.locate')}
              </Button>
            )}
          </li>
        );
      })}
    </ul>
  );
}

export function FindingsTab({
  draft,
  onLocate,
}: {
  draft: ChangeSkillDraft;
  onLocate: (target: PlanFocusTarget) => void;
}) {
  const { t } = useTranslation('changeSkills', { keyPrefix: 'findings' });
  const findings = useMemo(() => normalizeFindings(draft.findings), [draft.findings]);
  const plan = useMemo(() => normalizePlan(draft.plan), [draft.plan]);
  const { errors, warnings } = useMemo(() => partitionFindings(findings), [findings]);
  const stepTitles = useMemo(
    () => new Map(plan.steps.map(step => [step.id, step.title])),
    [plan.steps],
  );

  if (findings.length === 0) {
    return (
      <Panel>
        <EmptyState icon={<CheckCircle2 size={18} className="text-ok" />} title={t('empty')} />
      </Panel>
    );
  }

  return (
    <div className="flex flex-col gap-4">
      {errors.length > 0 && (
        <Panel title={t('errorsHeading')} actions={<Badge tone="bad">{errors.length}</Badge>}>
          <FindingRows items={errors} stepTitles={stepTitles} onLocate={onLocate} />
        </Panel>
      )}
      {warnings.length > 0 && (
        <Panel title={t('warningsHeading')} actions={<Badge tone="warn">{warnings.length}</Badge>}>
          <FindingRows items={warnings} stepTitles={stepTitles} onLocate={onLocate} />
        </Panel>
      )}
    </div>
  );
}
