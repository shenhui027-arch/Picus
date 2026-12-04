import { AlertTriangle, ArrowUpRight, CheckCircle2, ChevronRight, LayoutTemplate, Trash2, X } from 'lucide-react';
import { Link } from 'react-router';
import { useMemo, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { useIsAdmin } from '../../lib/session';
import { Badge, Expand, IconButton, InfoTip, Input, Select, SelectContent, SelectGroup, SelectItem, SelectLabel, SelectTrigger, SelectValue, Switch, Textarea, TagInput, ToggleChips, Tooltip } from '../../ui';
import { cx } from '../../ui/cx';
import { RiskBadge, useActionName } from '../actions/parts';
import { useDevices } from '../devices/api';
import { intervals, useIntervalLabel } from '../inspections/parts';
import { CoverPreview } from '../reports/blocks/Thumbnails';
import { usePageLabels } from '../reports/labels';
import { buildTemplateSnapshot } from '../reports/templatePreview';
import { useSkills } from '../skills/api';
import type { Catalog, ConditionOp, Edge, Issue, PageBinding, Schema, Step, StepOf, Trigger, TriggerType } from './api';
import { RefInput, Row, Section, type Control } from './fields';
import { ancestorsOf, BadJson, compatibleSlotPicks, defaultTimeout, timeoutMax, events, inputName, issueFor, limits, ops, severities, unary, workflowStepRefPrefix, type WfNode } from './model';
import { SkillGaps, triggerIcons, TypeMark, typeText, useIssueText, useSeconds, useWorkflowReportTemplates, type ResolvedTemplateEntry } from './parts';

type Errors = (field: string) => string | undefined;

function useErrors(issues: Issue[]): Errors {
  const text = useIssueText();
  return field => {
    const issue = issueFor(issues, field);
    return issue && text(issue);
  };
}

const numberOrUndefined = (text: string) => (text.trim() === '' ? undefined : Number(text));

// ——— Query ———

const typeOf = (schema: Schema) => (Array.isArray(schema.type) ? schema.type.find(type => type !== 'null') : schema.type);

/** A value typed into a number field: a number when it reads as one, otherwise kept as text (a reference). */
const numeric = (text: string): unknown => (text.trim() === '' ? undefined : /^-?\d+(\.\d+)?$/.test(text.trim()) ? Number(text) : text);

const isObject = (value: unknown) => typeof value === 'object' && value !== null && !Array.isArray(value);

/** A value typed as JSON. Text that does not read as JSON (or, with `object`, as an object) is kept as BadJson, which saving refuses. */
function JsonArg({ value, onChange, control, disabled, object }: { value: unknown; onChange: (value: unknown) => void; control: Control; disabled?: boolean; object?: boolean }) {
  const { t } = useTranslation('workflows');
  const [text, setText] = useState(() => (value instanceof BadJson ? value.text : value === undefined ? '' : JSON.stringify(value, null, 2)));
  const bad = value instanceof BadJson;
  return (
    <>
      <Textarea
        {...control} rows={3} value={text} disabled={disabled} spellCheck={false} aria-invalid={bad || control['aria-invalid'] || undefined}
        className="font-mono text-xs leading-5"
        onChange={event => {
          const next = event.target.value;
          setText(next);
          if (next.trim() === '') { onChange(undefined); return; }
          let parsed: unknown;
          try { parsed = JSON.parse(next); } catch { onChange(new BadJson(next)); return; }
          onChange(object && !isObject(parsed) ? new BadJson(next) : parsed);
        }}
      />
      {bad && !control['aria-invalid'] && <p className="ui-reveal m-0 text-xs text-bad">{t(object ? 'issue.bad_args' : 'issue.bad_json')}</p>}
    </>
  );
}

function ArgField({ name, schema, required, value, onChange, error, disabled }: {
  name: string; schema: Schema; required: boolean; value: unknown; onChange: (value: unknown) => void; error?: string; disabled?: boolean;
}) {
  const { t } = useTranslation('workflows');
  const type = typeOf(schema);
  const label = <span className="font-mono text-xs">{name}</span>;
  if (type === 'boolean') {
    return (
      <div className="flex items-center gap-2">
        <Switch checked={value === true} disabled={disabled} onCheckedChange={checked => onChange(checked)} aria-label={name} />
        {label}
        {schema.description && <InfoTip>{schema.description}</InfoTip>}
        {value !== undefined && !disabled && (
          <button type="button" onClick={() => onChange(undefined)} className="motion-fast ml-auto text-xs text-dim transition-colors hover:text-fg">{t('form.unset')}</button>
        )}
      </div>
    );
  }
  return (
    <Row label={label} tip={schema.description} optional={!required} error={error}>
      {control => {
        if (schema.enum && (type === 'string' || type === undefined)) {
          const unset = '\u0000';
          return (
            <Select value={value === undefined ? (required ? '' : unset) : String(value)} disabled={disabled} onValueChange={next => onChange(next === unset ? undefined : next)}>
              <SelectTrigger {...control} className="font-mono text-xs"><SelectValue /></SelectTrigger>
              <SelectContent>
                {!required && <SelectItem value={unset} className="text-dim">{t('form.unset')}</SelectItem>}
                {schema.enum.map(option => <SelectItem key={String(option)} value={String(option)} className="font-mono text-xs">{String(option)}</SelectItem>)}
              </SelectContent>
            </Select>
          );
        }
        if (type === 'array' && schema.items?.enum) {
          const chosen = Array.isArray(value) ? value.map(String) : [];
          return (
            <ToggleChips
              aria-label={name} disabled={disabled} invalid={!!error}
              options={schema.items.enum.map(option => ({ value: String(option), label: <span className="font-mono text-xs">{String(option)}</span> }))}
              value={chosen} onChange={next => onChange(next.length ? next : undefined)}
            />
          );
        }
        if (type === 'integer' || type === 'number') {
          return (
            <RefInput
              control={control} mono disabled={disabled} value={value === undefined ? '' : String(value)} onChange={text => onChange(numeric(text))}
              placeholder={schema.minimum !== undefined || schema.maximum !== undefined ? `${schema.minimum ?? ''}–${schema.maximum ?? ''}` : undefined}
            />
          );
        }
        if (type === 'string') return <RefInput control={control} disabled={disabled} value={typeof value === 'string' ? value : value === undefined ? '' : String(value)} onChange={text => onChange(text === '' ? undefined : text)} />;
        return <JsonArg control={control} value={value} onChange={onChange} disabled={disabled} />;
      }}
    </Row>
  );
}

function QueryForm({ step, catalog, onChange, error, disabled }: { step: StepOf<'query'>; catalog: Catalog | undefined; onChange: (step: Step) => void; error: Errors; disabled?: boolean }) {
  const { t } = useTranslation('workflows');
  const tool = catalog?.tools.find(item => item.name === step.config.tool);
  const properties = Object.entries(tool?.schema.properties ?? {});
  const required = new Set(tool?.schema.required ?? []);
  const setArg = (name: string, value: unknown) => {
    const args = { ...step.config.args };
    if (value === undefined) delete args[name];
    else args[name] = value;
    onChange({ ...step, config: { ...step.config, args } });
  };
  return (
    <>
      <Row label={t('query.tool')} tip={tool?.description} error={error('tool')}>
        {control => (
          <Select value={step.config.tool} disabled={disabled} onValueChange={name => onChange({ ...step, config: { tool: name, args: {} } })}>
            <SelectTrigger {...control} className="font-mono text-xs"><SelectValue placeholder={catalog ? t('query.pickTool') : t('loading')} /></SelectTrigger>
            <SelectContent>
              {catalog?.tools.map(item => <SelectItem key={item.name} value={item.name} className="font-mono text-xs">{item.name}</SelectItem>)}
            </SelectContent>
          </Select>
        )}
      </Row>
      {tool && properties.length > 0 && (
        <div key={tool.name} className="ui-reveal flex flex-col gap-3 rounded-lg border border-line bg-bg/40 p-3">
          {properties.map(([name, schema]) => (
            <ArgField key={name} name={name} schema={schema} required={required.has(name)} value={step.config.args[name]} onChange={value => setArg(name, value)} error={error(`args.${name}`)} disabled={disabled} />
          ))}
        </div>
      )}
      {tool && properties.length === 0 && Object.keys(tool.schema).length > 0 && !tool.schema.properties && (
        <Row label={t('query.args')} error={error('args')}>
          {control => <JsonArg key={tool.name} object control={control} value={step.config.args} onChange={value => onChange({ ...step, config: { ...step.config, args: (value as Record<string, unknown> | undefined) ?? {} } })} disabled={disabled} />}
        </Row>
      )}
    </>
  );
}

// ——— Condition ———

function ConditionForm({ step, onChange, error, disabled }: { step: StepOf<'condition'>; onChange: (step: Step) => void; error: Errors; disabled?: boolean }) {
  const { t } = useTranslation('workflows');
  const set = (patch: Partial<StepOf<'condition'>['config']>) => onChange({ ...step, config: { ...step.config, ...patch } });
  return (
    <>
      <Row label={t('condition.left')} error={error('left')}>
        {control => <RefInput control={control} mono disabled={disabled} value={step.config.left} onChange={left => set({ left })} placeholder="{{ steps.… }}" />}
      </Row>
      <Row label={t('condition.op')} error={error('op')}>
        {control => (
          <Select value={step.config.op} disabled={disabled} onValueChange={op => set({ op: op as ConditionOp })}>
            <SelectTrigger {...control}><SelectValue /></SelectTrigger>
            <SelectContent>{ops.map(op => <SelectItem key={op} value={op}>{t(`op.${op}`)}</SelectItem>)}</SelectContent>
          </Select>
        )}
      </Row>
      <Expand open={!unary(step.config.op)}>
        <Row label={t('condition.right')} error={error('right')}>
          {control => <RefInput control={control} mono disabled={disabled} value={step.config.right} onChange={right => set({ right })} />}
        </Row>
      </Expand>
    </>
  );
}

// ——— Template helpers (Page & AI) ———

function TemplateSelect({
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
  const { presets, personals, byKey, isPending } = useWorkflowReportTemplates();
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

function TemplateThumbnail({ entry }: { entry: ResolvedTemplateEntry }) {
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
        example={!entry.isPersonal && entry.template.example}
      />
    </div>
  );
}

function useUpstreamQueries(stepID: string, steps: Step[] | undefined, edges: Edge[] | undefined): StepOf<'query'>[] {
  return useMemo(() => {
    const byID = new Map((steps ?? []).map(item => [item.id, item]));
    return ancestorsOf(edges ?? [], stepID)
      .map(id => byID.get(id))
      .filter((item): item is StepOf<'query'> => item?.type === 'query');
  }, [steps, edges, stepID]);
}

// ——— Page ———

function PageForm({
  step,
  steps,
  edges,
  onChange,
  error,
  disabled,
}: {
  step: StepOf<'page'>;
  steps?: Step[];
  edges?: Edge[];
  onChange: (step: Step) => void;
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

            {upstreamQueries.length === 0 && (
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

// ——— AI ———

function AIForm({
  step,
  catalog,
  steps,
  edges,
  onChange,
  error,
  disabled,
}: {
  step: StepOf<'ai'>;
  catalog: Catalog | undefined;
  steps?: Step[];
  edges?: Edge[];
  onChange: (step: Step) => void;
  error: Errors;
  disabled?: boolean;
}) {
  const { t } = useTranslation('workflows');
  const { resolveLabel } = usePageLabels();
  const skills = useSkills();
  const { byKey } = useWorkflowReportTemplates();
  const upstreamQueries = useUpstreamQueries(step.id, steps, edges);
  const none = '\u0000';
  const enabled = skills.data?.items.filter(skill => skill.enabled) ?? [];
  const missing = step.config.skill && !enabled.some(skill => skill.name === step.config.skill);
  const pageCfg = step.config.page;
  const pageEnabled = pageCfg !== undefined;
  const selectedEntry = pageCfg?.template_key ? byKey.get(pageCfg.template_key) : undefined;

  return (
    <>
      <Row label={t('ai.prompt')} error={error('prompt')}>
        {control => <RefInput control={control} multiline rows={7} disabled={disabled} value={step.config.prompt} onChange={prompt => onChange({ ...step, config: { ...step.config, prompt } })} />}
      </Row>
      <Row label={t('ai.skill')} optional error={error('skill')}>
        {control => (
          <Select value={step.config.skill || none} disabled={disabled} onValueChange={skill => onChange({ ...step, config: { ...step.config, skill: skill === none ? undefined : skill } })}>
            <SelectTrigger {...control}><SelectValue /></SelectTrigger>
            <SelectContent>
              <SelectItem value={none} className="text-dim">{t('ai.noSkill')}</SelectItem>
              {missing && <SelectItem value={step.config.skill!}>{step.config.skill}</SelectItem>}
              {enabled.map(skill => <SelectItem key={skill.name} value={skill.name}>{skill.display_title || skill.title || skill.name}</SelectItem>)}
            </SelectContent>
          </Select>
        )}
      </Row>
      {step.config.skill && <SkillGaps key={step.config.skill} gaps={catalog?.skill_gaps?.[step.config.skill]} />}

      <div className="flex flex-col gap-3 rounded-lg border border-line bg-bg/40 p-3">
        <div className="flex items-start justify-between gap-2">
          <div className="min-w-0 flex-1">
            <div className="flex items-center gap-1.5 text-[13px] font-medium text-fg">
              <LayoutTemplate size={14} aria-hidden className="shrink-0 text-wf-page" />
              <span>{t('ai.enablePage')}</span>
              <span className="-my-1 -ml-1"><InfoTip>{t('ai.pageHint')}</InfoTip></span>
            </div>
          </div>
          <Switch
            checked={pageEnabled}
            disabled={disabled}
            aria-label={t('ai.enablePage')}
            onCheckedChange={checked =>
              onChange({
                ...step,
                config: {
                  ...step.config,
                  page: checked ? { template_key: pageCfg?.template_key } : undefined,
                },
              })
            }
          />
        </div>

        <Expand open={pageEnabled}>
          <div className="flex flex-col gap-3 pt-1">
            <Row label={t('ai.pageTemplate')} optional error={error('page.template_key')}>
              {control => (
                <TemplateSelect
                  control={control}
                  value={pageCfg?.template_key ?? ''}
                  disabled={disabled}
                  allowAuto
                  onValueChange={nextKey =>
                    onChange({
                      ...step,
                      config: {
                        ...step.config,
                        page: nextKey ? { template_key: nextKey } : {},
                      },
                    })
                  }
                />
              )}
            </Row>

            {selectedEntry && (
              <>
                <TemplateThumbnail entry={selectedEntry} />
                {selectedEntry.template.slots.length > 0 && (
                  <div className="flex flex-col gap-1.5 rounded-md border border-panel-2 bg-panel/60 p-2.5">
                    <span className="text-[11px] font-medium text-muted">{t('ai.slotsReady')}</span>
                    <ul className="m-0 flex list-none flex-col gap-1 p-0 text-xs">
                      {selectedEntry.template.slots.map(slot => {
                        const ready = upstreamQueries.some(q => compatibleSlotPicks(slot, q).length > 0);
                        return (
                          <li key={slot.key} className="flex items-center justify-between gap-2">
                            <span className="flex min-w-0 items-center gap-1.5">
                              {ready ? (
                                <CheckCircle2 size={12} aria-hidden className="shrink-0 text-ok" />
                              ) : (
                                <AlertTriangle size={12} aria-hidden className={cx('shrink-0', slot.required ? 'text-warn' : 'text-dim')} />
                              )}
                              <span className="truncate text-fg">{resolveLabel(slot.label_key, slot.label ?? slot.key)}</span>
                            </span>
                            <span className="shrink-0 font-mono text-[10.5px] text-dim">
                              {slot.required ? t('page.required') : t('page.optional')}
                            </span>
                          </li>
                        );
                      })}
                    </ul>
                  </div>
                )}
              </>
            )}
          </div>
        </Expand>
      </div>

      <p className="m-0 flex items-center gap-1.5 text-xs text-muted"><Badge tone="accent">{t('ai.candidate')}</Badge></p>
    </>
  );
}

// ——— Notify ———

function NotifyForm({ step, catalog, onChange, error, disabled }: { step: StepOf<'notify'>; catalog: Catalog | undefined; onChange: (step: Step) => void; error: Errors; disabled?: boolean }) {
  const { t } = useTranslation('workflows');
  const isAdmin = useIsAdmin();
  const set = (patch: Partial<StepOf<'notify'>['config']>) => onChange({ ...step, config: { ...step.config, ...patch } });
  const { channel_id: channelID } = step.config;
  // A channel deleted since it was picked still shows by its id, rather than as nothing chosen.
  const missing = !!catalog && channelID > 0 && !catalog.channels.some(channel => channel.id === channelID);
  return (
    <>
      <Row label={t('notify.channel')} error={error('channel_id')}>
        {control => catalog && catalog.channels.length === 0 && !missing ? (
          // Nothing to send to yet: for an admin, the way to set one up, instead of an empty list.
          <p className="m-0 flex flex-wrap items-center gap-x-2 rounded-lg border border-dashed border-line-strong px-2.5 py-1.5 text-[13px] text-muted">
            {t('notify.noChannels')}
            {isAdmin && <Link to="/incidents?view=channels" className="motion-fast inline-flex items-center gap-0.5 text-accent-fg transition-colors hover:text-accent-text">{t('notify.setUp')}<ArrowUpRight size={13} aria-hidden /></Link>}
          </p>
        ) : (
          <Select value={channelID ? String(channelID) : ''} disabled={disabled} onValueChange={id => set({ channel_id: Number(id) })}>
            <SelectTrigger {...control}><SelectValue placeholder={catalog ? t('notify.pickChannel') : t('loading')} /></SelectTrigger>
            <SelectContent>
              {missing && <SelectItem value={String(channelID)} className="font-mono text-xs">#{channelID}</SelectItem>}
              {catalog?.channels.map(channel => (
                <SelectItem key={channel.id} value={String(channel.id)} disabled={!channel.enabled && channel.id !== step.config.channel_id}>
                  <span className="inline-flex items-center gap-2">{channel.name}<span className="text-xs text-dim">{t(`notify.kind.${channel.kind}`, { defaultValue: channel.kind })}</span>{!channel.enabled && <Badge>{t('notify.disabled')}</Badge>}</span>
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
      </Row>
      <Row label={t('notify.title')} error={error('title')}>
        {control => <RefInput control={control} disabled={disabled} value={step.config.title} onChange={title => set({ title })} />}
      </Row>
      <Row label={t('notify.text')} error={error('text')}>
        {control => <RefInput control={control} multiline rows={5} disabled={disabled} value={step.config.text} onChange={text => set({ text })} />}
      </Row>
    </>
  );
}

// ——— Propose ———

function DeviceField({ value, onChange, error, disabled }: { value: number | string; onChange: (value: number | string) => void; error?: string; disabled?: boolean }) {
  const { t } = useTranslation('workflows');
  const devices = useDevices();
  const byRef = typeof value === 'string';
  // A device removed since it was picked still shows by its id, rather than as nothing chosen.
  const missing = !byRef && value > 0 && !!devices.data && !devices.data.items.some(device => device.id === value);
  const toggle = (
    <button
      type="button" disabled={disabled} onClick={() => onChange(byRef ? 0 : '')}
      className="motion-fast text-xs font-normal text-accent-fg transition-colors hover:text-accent-text disabled:opacity-50"
    >
      {byRef ? t('propose.pickDevice') : t('propose.byRef')}
    </button>
  );
  return (
    <div className="flex flex-col gap-1">
      <div className="flex items-center justify-between">
        <span className="text-[13px] font-medium">{t('propose.device')}</span>
        {toggle}
      </div>
      <Row label={<span className="sr-only">{t('propose.device')}</span>} error={error}>
        {control => byRef
          ? <RefInput control={control} mono disabled={disabled} value={value as string} onChange={onChange} placeholder="{{ trigger.inputs.device_id }}" />
          : (
            <Select value={value ? String(value) : ''} disabled={disabled} onValueChange={id => onChange(Number(id))}>
              <SelectTrigger {...control}><SelectValue placeholder={devices.isPending ? t('loading') : t('propose.pickDevice')} /></SelectTrigger>
              <SelectContent>
                {missing && <SelectItem value={String(value)} className="font-mono text-xs">#{value}</SelectItem>}
                {devices.data?.items.map(device => (
                  <SelectItem key={device.id} value={String(device.id)}>
                    <span className="inline-flex items-center gap-2">
                      {device.name}
                      {device.primary_ip && <span className="font-mono text-xs text-dim">{device.primary_ip}</span>}
                      {device.status === 'offline' && <Badge>{t('propose.offline')}</Badge>}
                    </span>
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )}
      </Row>
    </div>
  );
}

function ProposeForm({ step, catalog, onChange, error, disabled }: { step: StepOf<'propose'>; catalog: Catalog | undefined; onChange: (step: Step) => void; error: Errors; disabled?: boolean }) {
  const { t } = useTranslation('workflows');
  const { t: ta } = useTranslation('actions', { keyPrefix: 'params' });
  const actionName = useActionName();
  const set = (patch: Partial<StepOf<'propose'>['config']>) => onChange({ ...step, config: { ...step.config, ...patch } });
  const action = catalog?.actions.find(item => item.id === step.config.action);
  return (
    <>
      <Row label={t('propose.action')} error={error('action')}>
        {control => (
          <Select value={step.config.action} disabled={disabled} onValueChange={id => set({ action: id, params: {} })}>
            <SelectTrigger {...control}><SelectValue placeholder={catalog ? t('propose.pickAction') : t('loading')} /></SelectTrigger>
            <SelectContent>
              {catalog?.actions.map(item => (
                <SelectItem key={item.id} value={item.id}><span className="inline-flex items-center gap-2">{actionName(item.id)}<RiskBadge risk={item.risk} /></span></SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
      </Row>
      <DeviceField value={step.config.device_id} onChange={device_id => set({ device_id })} error={error('device_id')} disabled={disabled} />
      {action && action.params.length > 0 && (
        <div key={action.id} className="ui-reveal flex flex-col gap-3 rounded-lg border border-line bg-bg/40 p-3">
          {action.params.map(param => (
            <Row
              key={param.name} label={ta(`${param.name}.label`, { defaultValue: param.name })} tip={ta(`${param.name}.hint`, { defaultValue: '' }) || undefined}
              optional={!param.required} error={error(`params.${param.name}`)}
            >
              {control => (
                <RefInput
                  control={control} mono disabled={disabled} value={step.config.params[param.name] ?? ''}
                  placeholder={ta(`${param.name}.placeholder`, { defaultValue: '' })}
                  onChange={value => set({ params: { ...step.config.params, [param.name]: value } })}
                />
              )}
            </Row>
          ))}
        </div>
      )}
      <Row label={t('propose.reason')} error={error('reason')}>
        {control => <RefInput control={control} multiline rows={3} disabled={disabled} value={step.config.reason} onChange={reason => set({ reason })} />}
      </Row>
    </>
  );
}

// ——— Wait ———

function WaitForm({ step, onChange, error, disabled }: { step: StepOf<'wait'>; onChange: (step: Step) => void; error: Errors; disabled?: boolean }) {
  const { t } = useTranslation('workflows');
  const seconds = useSeconds();
  return (
    <Row label={t('wait.seconds')} error={error('seconds')}>
      {control => (
        <div className="flex items-center gap-2.5">
          <Input
            {...control} type="number" inputMode="numeric" min={1} max={limits.waitMax} disabled={disabled} className="w-32 tabular-nums"
            value={Number.isNaN(step.config.seconds) ? '' : String(step.config.seconds)}
            onChange={event => onChange({ ...step, config: { seconds: event.target.value === '' ? Number.NaN : Math.floor(Number(event.target.value)) } })}
          />
          {step.config.seconds >= 60 && <span className="text-[13px] text-muted">{seconds(step.config.seconds)}</span>}
        </div>
      )}
    </Row>
  );
}

// ——— Trigger ———

/** Settings most never touch, folded away; a problem inside keeps them open. */
function Advanced({ invalid, children }: { invalid: boolean; children: ReactNode }) {
  const { t } = useTranslation('workflows');
  const [unfolded, setUnfolded] = useState(false);
  const open = unfolded || invalid;
  return (
    <div className="flex flex-col">
      <button
        type="button" aria-expanded={open} onClick={() => setUnfolded(!open)}
        className="motion-fast inline-flex items-center gap-1 self-start rounded text-xs text-dim transition-colors hover:text-fg"
      >
        <ChevronRight size={13} aria-hidden className={`motion-fast transition-transform ${open ? 'rotate-90' : ''}`} />
        {t('trigger.advanced')}
      </button>
      <Expand open={open}><div className="flex flex-col gap-3 pt-3">{children}</div></Expand>
    </div>
  );
}

export interface RunLimits { max_concurrent?: number; dedupe_minutes?: number }

function TriggerForm({ trigger, onChange, limitsValue, onLimits, error, disabled }: {
  trigger: Trigger; onChange: (trigger: Trigger) => void; limitsValue: RunLimits; onLimits: (value: RunLimits) => void; error: Errors; disabled?: boolean;
}) {
  const { t } = useTranslation('workflows');
  const interval = useIntervalLabel();
  const types: TriggerType[] = ['manual', 'incident', 'schedule'];
  const setType = (type: TriggerType) => {
    if (type === trigger.type) return;
    const base = { position: trigger.position };
    if (type === 'manual') onChange({ ...base, type, inputs: [] });
    if (type === 'incident') onChange({ ...base, type, events: ['created'], severities: [], services: [] });
    if (type === 'schedule') onChange({ ...base, type, interval_minutes: 60 });
  };
  const minutes = trigger.interval_minutes;
  return (
    <>
      <Row label={t('trigger.kind')}>
        {() => (
          <ToggleChips
            single aria-label={t('trigger.kind')} disabled={disabled} value={[trigger.type]} onChange={([type]) => setType(type)}
            options={types.map(type => {
              const Icon = triggerIcons[type];
              return { value: type, label: <><Icon size={13} aria-hidden />{t(`trigger.type.${type}`)}</> };
            })}
          />
        )}
      </Row>

      <div key={trigger.type} className="ui-reveal flex flex-col gap-4">
        {trigger.type === 'manual' && (
          <Row label={t('trigger.inputs')} tip={t('trigger.inputsTip', { example: '{{ trigger.inputs.… }}' })} optional error={error('inputs')}>
            {control => (
              <TagInput
                {...control} mono disabled={disabled} max={limits.inputs} accept={word => inputName.test(word)} invalid={!!control['aria-invalid']}
                value={trigger.inputs ?? []} onChange={inputs => onChange({ ...trigger, inputs })} placeholder="device_id"
              />
            )}
          </Row>
        )}
        {trigger.type === 'incident' && (
          <>
            <Row label={t('trigger.events')} error={error('events')}>
              {control => (
                <ToggleChips
                  aria-labelledby={control.id} disabled={disabled} invalid={!!control['aria-invalid']}
                  options={events.map(event => ({ value: event, label: t(`trigger.event.${event}`) }))}
                  value={trigger.events ?? []} onChange={value => onChange({ ...trigger, events: value })}
                />
              )}
            </Row>
            <Row label={t('trigger.severities')} tip={t('trigger.emptyIsAll')} error={error('severities')}>
              {() => (
                <ToggleChips
                  aria-label={t('trigger.severities')} disabled={disabled}
                  options={severities.map(level => ({ value: level, label: level }))}
                  value={trigger.severities ?? []} onChange={value => onChange({ ...trigger, severities: value })}
                />
              )}
            </Row>
            <Row label={t('trigger.services')} tip={t('trigger.emptyIsAll')} error={error('services')}>
              {control => <TagInput {...control} mono disabled={disabled} value={trigger.services ?? []} onChange={services => onChange({ ...trigger, services })} placeholder="checkout" />}
            </Row>
          </>
        )}
        {trigger.type === 'schedule' && (
          <Row label={t('trigger.interval')} error={error('interval_minutes')}>
            {control => (
              <div className="flex flex-col gap-2">
                <ToggleChips
                  single aria-label={t('trigger.interval')} disabled={disabled}
                  options={intervals.map(value => ({ value: String(value), label: interval(value) }))}
                  value={minutes !== undefined ? [String(minutes)] : []} onChange={([value]) => onChange({ ...trigger, interval_minutes: Number(value) })}
                />
                <div className="flex items-center gap-2">
                  <Input
                    {...control} type="number" inputMode="numeric" min={limits.intervalMin} max={limits.intervalMax} disabled={disabled} className="w-28 tabular-nums"
                    value={minutes === undefined || Number.isNaN(minutes) ? '' : String(minutes)}
                    onChange={event => onChange({ ...trigger, interval_minutes: event.target.value === '' ? Number.NaN : Math.floor(Number(event.target.value)) })}
                  />
                  <span className="text-[13px] text-muted">{t('trigger.minutes')}</span>
                </div>
              </div>
            )}
          </Row>
        )}
      </div>

      <Advanced invalid={!!(error('max_concurrent') || error('dedupe_minutes'))}>
        <Row label={t('trigger.maxConcurrent')} tip={t('trigger.maxConcurrentTip')} error={error('max_concurrent')}>
          {control => (
            <Input
              {...control} type="number" inputMode="numeric" min={1} max={limits.concurrentMax} placeholder="1" disabled={disabled} className="w-24 tabular-nums"
              value={limitsValue.max_concurrent ?? ''} onChange={event => onLimits({ ...limitsValue, max_concurrent: numberOrUndefined(event.target.value) })}
            />
          )}
        </Row>
        {trigger.type === 'incident' && (
          <Row label={t('trigger.dedupe')} tip={t('trigger.dedupeTip')} error={error('dedupe_minutes')}>
            {control => (
              <Input
                {...control} type="number" inputMode="numeric" min={1} max={limits.dedupeMax} placeholder="10" disabled={disabled} className="w-24 tabular-nums"
                value={limitsValue.dedupe_minutes ?? ''} onChange={event => onLimits({ ...limitsValue, dedupe_minutes: numberOrUndefined(event.target.value) })}
              />
            )}
          </Row>
        )}
      </Advanced>
    </>
  );
}

// ——— The panel ———

export function Inspector({ node, catalog, steps, edges, issues, readOnly, limitsValue, onLimits, onStep, onTrigger, onDelete, onClose }: {
  node: WfNode;
  catalog: Catalog | undefined;
  steps?: Step[];
  edges?: Edge[];
  issues: Issue[];
  readOnly: boolean;
  limitsValue: RunLimits;
  onLimits: (value: RunLimits) => void;
  onStep: (step: Step) => void;
  onTrigger: (trigger: Trigger) => void;
  onDelete: () => void;
  onClose: () => void;
}) {
  const { t } = useTranslation('workflows');
  const error = useErrors(issues);
  const issueText = useIssueText();
  const general = issues.filter(issue => !issue.field);
  const isTrigger = node.type === 'trigger';
  const type = isTrigger ? 'trigger' : node.data.step.type;

  let form: ReactNode;
  if (node.type === 'trigger') {
    form = <TriggerForm trigger={node.data.trigger} onChange={onTrigger} limitsValue={limitsValue} onLimits={onLimits} error={error} disabled={readOnly} />;
  } else {
    const step = node.data.step;
    const props = { onChange: onStep, error, disabled: readOnly };
    switch (step.type) {
      case 'query': form = <QueryForm step={step} catalog={catalog} {...props} />; break;
      case 'condition': form = <ConditionForm step={step} {...props} />; break;
      case 'ai': form = <AIForm step={step} catalog={catalog} steps={steps} edges={edges} {...props} />; break;
      case 'page': form = <PageForm step={step} steps={steps} edges={edges} {...props} />; break;
      case 'notify': form = <NotifyForm step={step} catalog={catalog} {...props} />; break;
      case 'propose': form = <ProposeForm step={step} catalog={catalog} {...props} />; break;
      case 'wait': form = <WaitForm step={step} {...props} />; break;
    }
  }

  return (
    <div key={node.id} className="ui-swap flex h-full flex-col">
      <header className="flex shrink-0 items-start gap-2.5 border-b border-panel-2 px-4 py-3">
        <TypeMark type={type} trigger={isTrigger ? node.data.trigger.type : undefined} />
        <div className="min-w-0 flex-1">
          <p className={cx('m-0 text-xs font-semibold leading-4', typeText[type])}>{isTrigger ? t('trigger.title') : t(`type.${type}`)}</p>
          {node.type === 'trigger' ? (
            <p className="m-0 truncate text-sm font-semibold leading-6">{t(`trigger.type.${node.data.trigger.type}`)}</p>
          ) : (
            <input
              aria-label={t('form.name')} value={node.data.step.name} disabled={readOnly} maxLength={80}
              onChange={event => onStep({ ...node.data.step, name: event.target.value } as Step)}
              aria-invalid={!!error('name') || undefined} data-quiet-focus
              className="motion-fast -mx-1 w-[calc(100%+8px)] rounded-md border border-transparent bg-transparent px-1 text-sm font-semibold leading-6 text-fg transition-colors hover:border-line-strong focus-visible:border-accent-fg focus-visible:bg-bg aria-invalid:border-bad disabled:hover:border-transparent"
            />
          )}
        </div>
        {!isTrigger && !readOnly && (
          <IconButton label={t('editor.deleteStep')} tone="danger" onClick={onDelete}><Trash2 size={15} aria-hidden /></IconButton>
        )}
        <IconButton label={t('editor.closePanel')} onClick={onClose}><X size={15} aria-hidden /></IconButton>
      </header>

      <div className="min-h-0 flex-1 overflow-y-auto overscroll-contain">
        <fieldset disabled={readOnly} className="m-0 flex min-w-0 flex-col gap-4 border-0 px-4 py-4">
          {general.length > 0 && (
            <ul role="alert" className="ui-reveal m-0 flex list-none flex-col gap-1 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] text-bad-text">
              {general.map((issue, index) => <li key={index}>{issueText(issue)}</li>)}
            </ul>
          )}
          {form}
          {node.type === 'step' && (
            <Section title={t('form.more')}>
              <Row label={t('form.timeout')} optional error={error('timeout_seconds') && (node.data.step.type === 'ai' ? t('issue.bad_timeout_ai') : error('timeout_seconds'))}>
                {control => (
                  <Input
                    {...control} type="number" inputMode="numeric" min={1} max={timeoutMax(node.data.step.type)} className="w-32 tabular-nums"
                    placeholder={String(defaultTimeout(node.data.step))} value={node.data.step.timeout_seconds ?? ''}
                    onChange={event => onStep({ ...node.data.step, timeout_seconds: numberOrUndefined(event.target.value) } as Step)}
                  />
                )}
              </Row>
              <p className="m-0 flex items-center gap-1.5 text-xs text-dim">
                {t('form.id')}<code className="rounded bg-panel-2 px-1.5 font-mono text-[11px] text-muted">{node.id}</code>
              </p>
            </Section>
          )}
        </fieldset>
      </div>
    </div>
  );
}
