import { Info, Wand2 } from 'lucide-react';
import { useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import { Badge, Button, Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectTrigger, SelectValue, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import { CoverPreview } from '../reports/blocks/Thumbnails';
import { usePageLabels } from '../reports/labels';
import { buildTemplateSnapshot } from '../reports/templatePreview';
import type { PageTemplate } from '../reports/types';
import type { Catalog, Edge, PageBinding, Step, StepOf } from './api';
import { Row, type Control } from './fields';
import { analyzePageScaffold, ancestorsOf, compatibleSlotPicks, workflowStepRefPrefix } from './model';
import { useWorkflowReportTemplates, type ResolvedTemplateEntry } from './parts';

type Errors = (field: string) => string | undefined;

export function TemplateSelect({
  control,
  value,
  disabled,
  allowAuto = false,
  onValueChange,
}: {
  control: Control;
  value: string;
  disabled?: boolean;
  allowAuto?: boolean;
  onValueChange: (next: string) => void;
}) {
  const { t } = useTranslation('workflows');
  const { presets, customs, personals, byKey, isPending } = useWorkflowReportTemplates();
  const autoValue = '\u0000';
  const effectiveValue = allowAuto ? (value || autoValue) : value;
  const missing = Boolean(value && !isPending && !byKey.has(value));

  return (
    <Select value={effectiveValue} disabled={disabled} onValueChange={next => onValueChange(next === autoValue ? '' : next)}>
      <SelectTrigger {...control}>
        <SelectValue placeholder={isPending ? t('loading') : t('page.pickTemplate')} />
      </SelectTrigger>
      <SelectContent>
        {allowAuto && (
          <SelectItem value={autoValue} className="text-muted">
            {t('ai.autoTemplate')}
          </SelectItem>
        )}
        {missing && (
          <SelectItem value={value} className="font-mono text-xs">
            {value}
          </SelectItem>
        )}
        {customs.length > 0 && (
          <SelectGroup>
            <SelectLabel>{t('page.customGroup')}</SelectLabel>
            {customs.map(({ custom, baseTitle }) => (
              <SelectItem key={custom.key} value={custom.key}>
                <span className="inline-flex items-center gap-1.5">
                  <span>{custom.name}</span>
                  <Badge tone={custom.scope === 'platform' ? 'accent' : 'neutral'}>
                    {t(custom.scope === 'platform' ? 'page.scopePlatform' : 'page.scopePersonal')}
                  </Badge>
                  {baseTitle && baseTitle !== custom.name && (
                    <span className="text-xs text-dim">{baseTitle}</span>
                  )}
                </span>
              </SelectItem>
            ))}
          </SelectGroup>
        )}
        {personals.length > 0 && (
          <SelectGroup>
            <SelectLabel>{t('page.personalGroup')}</SelectLabel>
            {personals.map(({ personal, baseTitle }) => (
              <SelectItem key={personal.key} value={personal.key}>
                <span className="inline-flex items-center gap-1.5">
                  <span>{personal.name}</span>
                  <span className="text-xs text-dim">{baseTitle}</span>
                </span>
              </SelectItem>
            ))}
          </SelectGroup>
        )}
        {presets.length > 0 && (
          <SelectGroup>
            <SelectLabel>{t('page.presetGroup')}</SelectLabel>
            {presets.map(tpl => {
              const entry = byKey.get(tpl.key);
              return (
                <SelectItem key={tpl.key} value={tpl.key}>
                  {entry?.title || tpl.title}
                </SelectItem>
              );
            })}
          </SelectGroup>
        )}
      </SelectContent>
    </Select>
  );
}

export function TemplateThumbnail({ entry }: { entry: ResolvedTemplateEntry }) {
  const { t } = useTranslation('reports');
  const snapshot = useMemo(
    () =>
      buildTemplateSnapshot(entry.template, true, t, {
        title: entry.title,
        summary: entry.summary,
        sampleKey: entry.sampleKey,
      }),
    [entry, t],
  );
  return (
    <div className="ui-reveal overflow-hidden rounded-lg border border-line bg-bg/50">
      <CoverPreview
        snapshot={snapshot}
        title={entry.title}
        summary={entry.summary}
        object={entry.template.key}
        templateLabel={entry.title}
        example={!entry.isPersonal && !entry.isCustom && entry.template.example}
      />
    </div>
  );
}

export function useUpstreamQueries(stepID: string, steps: Step[] | undefined, edges: Edge[] | undefined): StepOf<'query'>[] {
  return useMemo(() => {
    const byID = new Map((steps ?? []).map(item => [item.id, item]));
    return ancestorsOf(edges ?? [], stepID)
      .map(id => byID.get(id))
      .filter((item): item is StepOf<'query'> => item?.type === 'query');
  }, [steps, edges, stepID]);
}

export function PageForm({
  step,
  catalog,
  steps,
  edges,
  onChange,
  onScaffoldPage,
  error,
  disabled,
}: {
  step: StepOf<'page'>;
  catalog?: Catalog;
  steps?: Step[];
  edges?: Edge[];
  onChange: (step: Step) => void;
  onScaffoldPage?: (step: StepOf<'page'>, template: PageTemplate) => void;
  error: Errors;
  disabled?: boolean;
}) {
  const { t } = useTranslation('workflows');
  const { t: tReports } = useTranslation('reports');
  const { resolveLabel } = usePageLabels();
  const { byKey, isError } = useWorkflowReportTemplates();
  const upstreamQueries = useUpstreamQueries(step.id, steps, edges);
  const entry = step.config.template_key ? byKey.get(step.config.template_key) : undefined;
  const bindings = step.config.bindings ?? {};

  const setConfig = (patch: Partial<StepOf<'page'>['config']>) =>
    onChange({ ...step, config: { ...step.config, ...patch } });

  const handleTemplateChange = (nextKey: string) => {
    const nextEntry = byKey.get(nextKey);
    if (!nextEntry) {
      setConfig({ template_key: nextKey });
      return;
    }
    const allowedSlots = new Set(nextEntry.template.slots.map(s => s.key));
    const nextBindings: Record<string, PageBinding> = {};
    for (const [slotKey, binding] of Object.entries(bindings)) {
      if (allowedSlots.has(slotKey) && binding?.ref) nextBindings[slotKey] = binding;
    }
    setConfig({ template_key: nextKey, bindings: nextBindings });
  };

  const setSlotBinding = (slotKey: string, binding: PageBinding | undefined) => {
    const nextBindings = { ...bindings };
    if (!binding || !binding.ref) delete nextBindings[slotKey];
    else nextBindings[slotKey] = binding;
    setConfig({ bindings: nextBindings });
  };

  const slots = entry?.template.slots ?? [];
  const boundCount = slots.filter(slot => Boolean(bindings[slot.key]?.ref?.trim())).length;
  const missingRequired = slots.filter(slot => slot.required && !bindings[slot.key]?.ref?.trim());
  const { scaffoldableSlots, platformOnlyRequired } = useMemo(
    () => (entry ? analyzePageScaffold(step, entry.template, catalog, upstreamQueries) : { scaffoldableSlots: [], platformOnlyRequired: [] }),
    [entry, step, catalog, upstreamQueries],
  );
  const emptyOption = '\u0000';

  return (
    <>
      <Row label={t('page.template')} error={error('template_key')}>
        {control => (
          <TemplateSelect
            control={control}
            value={step.config.template_key}
            disabled={disabled}
            onValueChange={handleTemplateChange}
          />
        )}
      </Row>

      {isError && (
        <p role="alert" className="m-0 text-xs text-bad">
          {t('page.templatesLoadFailed')}
        </p>
      )}

      {entry && (
        <>
          <TemplateThumbnail entry={entry} />

          <div className="flex flex-col gap-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex items-center gap-1.5">
                <span className="text-[13px] font-medium text-fg">{t('page.bindingsTitle')}</span>
                <span className="font-mono text-[11px] tabular-nums text-dim">
                  {boundCount}/{slots.length}
                </span>
              </div>
              {missingRequired.length > 0 ? (
                <Badge tone="bad">{t('page.missingRequiredCount', { count: missingRequired.length })}</Badge>
              ) : slots.length > 0 ? (
                <Badge tone="ok">{t('page.slotsComplete')}</Badge>
              ) : null}
            </div>

            {!disabled && scaffoldableSlots.length > 0 && onScaffoldPage && (
              <Button
                size="sm"
                variant="secondary"
                className="w-full justify-center border-accent-fg/40 bg-accent-soft/40 text-accent-text hover:bg-accent-soft"
                onClick={() => onScaffoldPage(step, entry.template)}
              >
                <Wand2 size={13} aria-hidden />
                <span>{t('page.scaffoldQueries')}</span>
              </Button>
            )}

            {platformOnlyRequired.length > 0 && (
              <p className="m-0 flex items-start gap-2 rounded-lg border border-line bg-bg/40 px-3 py-2 text-xs leading-5 text-muted">
                <Info size={13} aria-hidden className="mt-0.5 shrink-0 text-dim" />
                <span>{t('page.platformSlotsHint', { count: platformOnlyRequired.length })}</span>
              </p>
            )}

            {upstreamQueries.length === 0 && !(platformOnlyRequired.length > 0 && scaffoldableSlots.length === 0) && (
              <p className="m-0 rounded-lg border border-dashed border-line-strong px-3 py-2 text-xs text-muted">
                {t('page.noUpstreamQueries')}
              </p>
            )}

            <div className="flex flex-col gap-2.5">
              {slots.map(slot => {
                const label = resolveLabel(slot.label_key, slot.label ?? slot.key);
                const binding = bindings[slot.key];
                const currentRef = binding?.ref ?? '';
                const currentPick = binding?.pick ?? '';
                const slotErr = error(`bindings.${slot.key}`);
                const isMissingReq = slot.required && !currentRef;

                const compatible: { query: StepOf<'query'>; picks: string[] }[] = [];
                const incompatible: StepOf<'query'>[] = [];
                for (const q of upstreamQueries) {
                  const picks = compatibleSlotPicks(slot, q);
                  if (picks.length > 0) compatible.push({ query: q, picks });
                  else incompatible.push(q);
                }

                const matchedCompat = compatible.find(item => `${workflowStepRefPrefix}${item.query.id}` === currentRef);
                const refOrphan = Boolean(currentRef && !matchedCompat);
                const multiPick = Boolean(matchedCompat && matchedCompat.picks.length > 1);
                const sourceHint = slot.sources
                  .map(s => {
                    if (s.kind === '*') return tReports('templates.anyReadSource');
                    const kindLabel = t(`page.sourceKind.${s.kind}`, { defaultValue: s.kind });
                    return s.pick ? `${kindLabel} · ${s.pick}` : kindLabel;
                  })
                  .join(' · ');

                return (
                  <div
                    key={slot.key}
                    className={cx(
                      'flex flex-col gap-2 rounded-lg border p-2.5 transition-colors',
                      slotErr || isMissingReq
                        ? 'border-bad-line/75 bg-bad-soft/20'
                        : currentRef
                          ? 'border-line bg-bg/50'
                          : 'border-line bg-bg/30',
                    )}
                  >
                    <div className="flex flex-wrap items-center justify-between gap-1.5">
                      <span className="flex min-w-0 items-center gap-1.5 text-xs font-medium text-fg">
                        <span className="truncate">{label}</span>
                        <span className="font-mono text-[10.5px] text-dim">{slot.key}</span>
                      </span>
                      <div className="flex shrink-0 items-center gap-1">
                        {isMissingReq && <Badge tone="bad">{t('page.missingSlot')}</Badge>}
                        {!isMissingReq && (
                          <Badge tone={slot.required ? 'warn' : 'neutral'}>
                            {slot.required ? t('page.required') : t('page.optional')}
                          </Badge>
                        )}
                      </div>
                    </div>

                    <Select
                      value={currentRef || (slot.required ? '' : emptyOption)}
                      disabled={disabled}
                      onValueChange={nextRef => {
                        if (nextRef === emptyOption) {
                          setSlotBinding(slot.key, undefined);
                          return;
                        }
                        const match = compatible.find(item => `${workflowStepRefPrefix}${item.query.id}` === nextRef);
                        if (!match) {
                          setSlotBinding(slot.key, { ref: nextRef });
                          return;
                        }
                        const autoPick = match.picks.includes(currentPick) ? currentPick : match.picks[0];
                        setSlotBinding(slot.key, autoPick ? { ref: nextRef, pick: autoPick } : { ref: nextRef });
                      }}
                    >
                      <SelectTrigger
                        aria-label={label}
                        aria-invalid={Boolean(slotErr) || isMissingReq || undefined}
                        className="text-xs"
                      >
                        <SelectValue placeholder={t('page.pickUpstream')} />
                      </SelectTrigger>
                      <SelectContent>
                        {!slot.required && (
                          <SelectItem value={emptyOption} className="text-dim">
                            {t('form.unset')}
                          </SelectItem>
                        )}
                        {refOrphan && (
                          <SelectItem value={currentRef} className="font-mono text-xs text-bad-text">
                            {currentRef}
                          </SelectItem>
                        )}
                        {compatible.length > 0 && (
                          <SelectGroup>
                            <SelectLabel>{t('page.compatibleQueries')}</SelectLabel>
                            {compatible.map(({ query: q }) => {
                              const refVal = `${workflowStepRefPrefix}${q.id}`;
                              return (
                                <SelectItem key={q.id} value={refVal}>
                                  <span className="inline-flex items-center gap-1.5">
                                    <span>{q.name || q.id}</span>
                                    <span className="font-mono text-[11px] text-dim">{q.config.tool}</span>
                                  </span>
                                </SelectItem>
                              );
                            })}
                          </SelectGroup>
                        )}
                        {incompatible.length > 0 && (
                          <SelectGroup>
                            <SelectLabel>{t('page.incompatibleQueries')}</SelectLabel>
                            {incompatible.map(q => (
                              <SelectItem key={q.id} value={`${workflowStepRefPrefix}${q.id}`} disabled>
                                <span className="inline-flex items-center gap-1.5">
                                  <span>{q.name || q.id}</span>
                                  <span className="font-mono text-[11px] text-dim">
                                    {q.config.tool || t('summary.noTool')}
                                  </span>
                                </span>
                              </SelectItem>
                            ))}
                          </SelectGroup>
                        )}
                      </SelectContent>
                    </Select>

                    {multiPick && matchedCompat && (
                      <div className="flex items-center gap-2">
                        <span className="shrink-0 text-[11px] text-dim">{t('page.pickSelector')}</span>
                        <Select
                          value={currentPick || (matchedCompat.picks.includes('') ? emptyOption : matchedCompat.picks[0])}
                          disabled={disabled}
                          onValueChange={nextPick => setSlotBinding(slot.key, nextPick === emptyOption ? { ref: currentRef } : { ref: currentRef, pick: nextPick })}
                        >
                          <SelectTrigger className="h-7 flex-1 font-mono text-[11px]">
                            <SelectValue />
                          </SelectTrigger>
                          <SelectContent>
                            {matchedCompat.picks.map(p => (
                              <SelectItem key={p || emptyOption} value={p || emptyOption} className="font-mono text-xs">
                                {p || t('page.wholeSource')}
                              </SelectItem>
                            ))}
                          </SelectContent>
                        </Select>
                      </div>
                    )}

                    <Tooltip content={sourceHint}>
                      <p className="m-0 truncate text-[11px] text-dim">
                        {sourceHint}
                      </p>
                    </Tooltip>

                    {slotErr && (
                      <p role="alert" className="m-0 text-xs text-bad-text">
                        {slotErr}
                      </p>
                    )}
                  </div>
                );
              })}
            </div>
          </div>
        </>
      )}
    </>
  );
}
