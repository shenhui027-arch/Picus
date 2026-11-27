import { Plus, Trash2 } from 'lucide-react';
import { useMemo, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Button,
  Field,
  Input,
  Panel,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Spinner,
  Switch,
  Textarea,
} from '../../ui';
import type { ConfigEdit, ConfigFormat, ParamKind, Plan, PlanKind, PlanParam, PlanPhase, PlanRole, PlanStep, RollbackStep, VersionPair } from './api';
import {
  configFieldsToText,
  configTextToFields,
  defaultConfigFormat,
  formatParamsText,
  normalizePlan,
  paramKinds,
  parseCommaList,
  parseEventIdList,
  parseLines,
  parseParamsText,
  planPhases,
} from './model';

interface StepDraft extends Omit<PlanStep, 'params' | 'probes' | 'evidence' | 'depends_on'> {
  paramsText: string;
  probesText: string;
  evidenceText: string;
  dependsText: string;
  /** The reviewed edit of a config.apply step. */
  configFile: string;
  configFormat: ConfigFormat;
  configFieldsText: string;
}

const configFormats: ConfigFormat[] = ['nginx', 'redis', 'properties'];

interface RollbackDraft extends Omit<RollbackStep, 'params'> {
  paramsText: string;
}

interface ParamDraft extends Omit<PlanParam, 'values' | 'min' | 'max'> {
  valuesText: string;
  minText: string;
  maxText: string;
}

interface EditorState {
  name: string;
  title: string;
  description: string;
  component: string;
  kind: PlanKind;
  summary: string;
  roles: PlanRole[];
  params: ParamDraft[];
  versionPairs: VersionPair[];
  steps: StepDraft[];
  rollback: RollbackDraft[];
  risksText: string;
  manualText: string;
  openQuestionsText: string;
}

function toEditorState(raw: Plan): EditorState {
  const plan = normalizePlan(raw);
  return {
    name: plan.name,
    title: plan.title,
    description: plan.description,
    component: plan.component,
    kind: plan.kind,
    summary: plan.summary,
    roles: plan.roles.map(r => ({ ...r })),
    params: plan.params.map(p => ({
      name: p.name,
      kind: p.kind,
      default: p.default ?? '',
      required: p.required,
      valuesText: (p.values ?? []).join(', '),
      minText: p.min !== undefined ? String(p.min) : '',
      maxText: p.max !== undefined ? String(p.max) : '',
    })),
    versionPairs: plan.version_pairs.map(v => ({ ...v })),
    steps: plan.steps.map(s => ({
      id: s.id,
      phase: s.phase,
      role: s.role,
      title: s.title,
      action: s.action ?? '',
      manual: s.manual ?? '',
      executable: s.executable,
      paramsText: formatParamsText(s.params),
      probesText: (s.probes ?? []).join(', '),
      evidenceText: (s.evidence ?? []).join(', '),
      dependsText: (s.depends_on ?? []).join(', '),
      configFile: plan.config_edits?.[s.id]?.file ?? '',
      configFormat: plan.config_edits?.[s.id]?.format ?? defaultConfigFormat(plan.component),
      configFieldsText: configFieldsToText(plan.config_edits?.[s.id]?.fields),
    })),
    rollback: plan.rollback.map(rb => ({
      for_step: rb.for_step,
      action: rb.action ?? '',
      manual: rb.manual ?? '',
      paramsText: formatParamsText(rb.params),
    })),
    risksText: plan.risks.join('\n'),
    manualText: plan.manual.join('\n'),
    openQuestionsText: plan.open_questions.join('\n'),
  };
}

function toPlanPayload(state: EditorState): Plan {
  const configEdits: Record<string, ConfigEdit> = {};
  for (const s of state.steps) {
    if (s.action?.trim() !== 'config.apply' || (!s.configFile.trim() && !s.configFieldsText.trim())) continue;
    configEdits[s.id.trim()] = { file: s.configFile.trim(), format: s.configFormat, fields: configTextToFields(s.configFieldsText) };
  }
  return {
    name: state.name,
    title: state.title.trim(),
    description: state.description.trim(),
    component: state.component,
    kind: state.kind,
    summary: state.summary.trim(),
    roles: state.roles.map(r => ({
      name: r.name.trim(),
      min_nodes: Number(r.min_nodes) || 0,
      order: Number(r.order) || 1,
      ...(r.source_devices ? { source_devices: r.source_devices } : {}),
    })),
    params: state.params.map(p => {
      const values = parseCommaList(p.valuesText);
      const min = p.minText.trim() !== '' && Number.isFinite(Number(p.minText)) ? Number(p.minText) : undefined;
      const max = p.maxText.trim() !== '' && Number.isFinite(Number(p.maxText)) ? Number(p.maxText) : undefined;
      return {
        name: p.name.trim(),
        kind: p.kind,
        ...(values.length > 0 ? { values } : {}),
        ...(min !== undefined ? { min } : {}),
        ...(max !== undefined ? { max } : {}),
        ...(p.default?.trim() ? { default: p.default.trim() } : {}),
        required: p.required,
      };
    }),
    version_pairs: state.versionPairs.map(v => ({ from: v.from.trim(), to: v.to.trim() })),
    steps: state.steps.map(s => {
      const params = parseParamsText(s.paramsText);
      const probes = parseCommaList(s.probesText);
      const dependsOn = parseCommaList(s.dependsText);
      return {
        id: s.id.trim(),
        phase: s.phase,
        role: s.role.trim(),
        title: s.title.trim(),
        ...(s.action?.trim() ? { action: s.action.trim() } : {}),
        ...(params ? { params } : {}),
        ...(probes.length > 0 ? { probes } : {}),
        ...(s.manual?.trim() ? { manual: s.manual.trim() } : {}),
        evidence: parseEventIdList(s.evidenceText),
        ...(dependsOn.length > 0 ? { depends_on: dependsOn } : {}),
        executable: s.executable,
      };
    }),
    rollback: state.rollback.map(rb => {
      const params = parseParamsText(rb.paramsText);
      return {
        for_step: rb.for_step.trim(),
        ...(rb.action?.trim() ? { action: rb.action.trim() } : {}),
        ...(params ? { params } : {}),
        ...(rb.manual?.trim() ? { manual: rb.manual.trim() } : {}),
      };
    }),
    risks: parseLines(state.risksText),
    manual: parseLines(state.manualText),
    open_questions: parseLines(state.openQuestionsText),
    ...(Object.keys(configEdits).length > 0 ? { config_edits: configEdits } : {}),
  };
}

export function PlanEditor({
  initialPlan,
  pending,
  error,
  onDirtyChange,
  onSave,
  onCancel,
}: {
  initialPlan: Plan;
  pending: boolean;
  error?: string;
  onDirtyChange: (dirty: boolean) => void;
  onSave: (plan: Plan) => void;
  onCancel: () => void;
}) {
  const { t } = useTranslation('changeSkills');
  const baseline = useMemo(() => JSON.stringify(toPlanPayload(toEditorState(initialPlan))), [initialPlan]);
  const [state, setState] = useState<EditorState>(() => toEditorState(initialPlan));

  function setStep(idx: number, patch: Partial<StepDraft>) {
    update(prev => ({ ...prev, steps: prev.steps.map((item, i) => (i === idx ? { ...item, ...patch } : item)) }));
  }

  function update(updater: (prev: EditorState) => EditorState) {
    const next = updater(state);
    setState(next);
    onDirtyChange(JSON.stringify(toPlanPayload(next)) !== baseline);
  }

  function handleSubmit(event: FormEvent) {
    event.preventDefault();
    onSave(toPlanPayload(state));
  }

  return (
    <form onSubmit={handleSubmit} className="flex flex-col gap-4">
      <Panel className="flex flex-col gap-3 p-4">
        <div className="grid grid-cols-1 gap-3 md:grid-cols-3">
          <Field label={t('plan.title')}>
            {control => (
              <Input
                {...control}
                value={state.title}
                onChange={event => update(prev => ({ ...prev, title: event.target.value }))}
              />
            )}
          </Field>
          <Field label={t('plan.kind')}>
            {control => (
              <Select
                value={state.kind}
                onValueChange={val => update(prev => ({ ...prev, kind: val as PlanKind }))}
              >
                <SelectTrigger id={control.id}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value="upgrade">{t('extract.kinds.upgrade')}</SelectItem>
                  <SelectItem value="config_change">{t('extract.kinds.config_change')}</SelectItem>
                </SelectContent>
              </Select>
            )}
          </Field>
          <Field label={t('list.columns.name')}>
            {control => <Input {...control} value={state.name} disabled className="font-mono" />}
          </Field>
        </div>

        <Field label={t('plan.description')}>
          {control => (
            <Textarea
              {...control}
              rows={2}
              value={state.description}
              onChange={event => update(prev => ({ ...prev, description: event.target.value }))}
            />
          )}
        </Field>
        <Field label={t('plan.summary')}>
          {control => (
            <Textarea
              {...control}
              rows={3}
              value={state.summary}
              onChange={event => update(prev => ({ ...prev, summary: event.target.value }))}
            />
          )}
        </Field>
      </Panel>

      {/* Roles & version pairs */}
      <div className="grid grid-cols-1 gap-4 lg:grid-cols-2">
        <Panel
          title={t('plan.roles')}
          actions={
            <Button
              size="sm"
              onClick={() =>
                update(prev => ({
                  ...prev,
                  roles: [...prev.roles, { name: '', min_nodes: 1, order: prev.roles.length + 1 }],
                }))
              }
            >
              <Plus size={13} aria-hidden />
              {t('plan.addRole')}
            </Button>
          }
        >
          <div className="flex flex-col gap-2 p-4">
            {state.roles.map((role, idx) => (
              <div key={idx} className="grid grid-cols-[minmax(0,1fr)_84px_76px_auto] items-end gap-2">
                <Field label={idx === 0 ? t('plan.role') : <span className="sr-only">{t('plan.role')}</span>}>
                  {control => (
                    <Input
                      {...control}
                      value={role.name}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          roles: prev.roles.map((item, i) => (i === idx ? { ...item, name: event.target.value } : item)),
                        }))
                      }
                    />
                  )}
                </Field>
                <Field label={idx === 0 ? t('plan.minNodesLabel') : <span className="sr-only">{t('plan.minNodesLabel')}</span>}>
                  {control => (
                    <Input
                      {...control}
                      type="number"
                      min={0}
                      max={64}
                      value={role.min_nodes}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          roles: prev.roles.map((item, i) =>
                            i === idx ? { ...item, min_nodes: Number(event.target.value) } : item,
                          ),
                        }))
                      }
                    />
                  )}
                </Field>
                <Field label={idx === 0 ? t('plan.orderLabel') : <span className="sr-only">{t('plan.orderLabel')}</span>}>
                  {control => (
                    <Input
                      {...control}
                      type="number"
                      min={1}
                      max={8}
                      value={role.order}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          roles: prev.roles.map((item, i) =>
                            i === idx ? { ...item, order: Number(event.target.value) } : item,
                          ),
                        }))
                      }
                    />
                  )}
                </Field>
                <Button
                  size="sm"
                  variant="ghost"
                  aria-label={t('plan.remove')}
                  onClick={() =>
                    update(prev => ({ ...prev, roles: prev.roles.filter((_, i) => i !== idx) }))
                  }
                >
                  <Trash2 size={14} aria-hidden />
                </Button>
              </div>
            ))}
          </div>
        </Panel>

        <Panel
          title={t('plan.versionPairs')}
          actions={
            <Button
              size="sm"
              onClick={() =>
                update(prev => ({
                  ...prev,
                  versionPairs: [...prev.versionPairs, { from: '', to: '' }],
                }))
              }
            >
              <Plus size={13} aria-hidden />
              {t('plan.addVersionPair')}
            </Button>
          }
        >
          <div className="flex flex-col gap-2 p-4">
            {state.versionPairs.map((pair, idx) => (
              <div key={idx} className="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] items-end gap-2">
                <Field label={idx === 0 ? t('plan.fromVersion') : <span className="sr-only">{t('plan.fromVersion')}</span>}>
                  {control => (
                    <Input
                      {...control}
                      className="font-mono"
                      value={pair.from}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          versionPairs: prev.versionPairs.map((item, i) =>
                            i === idx ? { ...item, from: event.target.value } : item,
                          ),
                        }))
                      }
                    />
                  )}
                </Field>
                <Field label={idx === 0 ? t('plan.toVersion') : <span className="sr-only">{t('plan.toVersion')}</span>}>
                  {control => (
                    <Input
                      {...control}
                      className="font-mono"
                      value={pair.to}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          versionPairs: prev.versionPairs.map((item, i) =>
                            i === idx ? { ...item, to: event.target.value } : item,
                          ),
                        }))
                      }
                    />
                  )}
                </Field>
                <Button
                  size="sm"
                  variant="ghost"
                  aria-label={t('plan.remove')}
                  onClick={() =>
                    update(prev => ({
                      ...prev,
                      versionPairs: prev.versionPairs.filter((_, i) => i !== idx),
                    }))
                  }
                >
                  <Trash2 size={14} aria-hidden />
                </Button>
              </div>
            ))}
          </div>
        </Panel>
      </div>

      {/* Parameters */}
      <Panel
        title={t('plan.params')}
        actions={
          <Button
            size="sm"
            onClick={() =>
              update(prev => ({
                ...prev,
                params: [
                  ...prev.params,
                  { name: '', kind: 'unit', default: '', required: true, valuesText: '', minText: '', maxText: '' },
                ],
              }))
            }
          >
            <Plus size={13} aria-hidden />
            {t('plan.addParam')}
          </Button>
        }
      >
        <div className="flex flex-col divide-y divide-panel-2">
          {state.params.map((param, idx) => (
            <div key={idx} className="flex flex-col gap-2.5 p-4">
              <div className="grid grid-cols-1 gap-2 sm:grid-cols-[minmax(0,1fr)_160px_140px_auto_auto] sm:items-end">
                <Field label={t('plan.paramName')}>
                  {control => (
                    <Input
                      {...control}
                      className="font-mono"
                      value={param.name}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          params: prev.params.map((item, i) =>
                            i === idx ? { ...item, name: event.target.value } : item,
                          ),
                        }))
                      }
                    />
                  )}
                </Field>
                <Field label={t('plan.paramKindLabel')}>
                  {control => (
                    <Select
                      value={param.kind}
                      onValueChange={val =>
                        update(prev => ({
                          ...prev,
                          params: prev.params.map((item, i) =>
                            i === idx ? { ...item, kind: val as ParamKind } : item,
                          ),
                        }))
                      }
                    >
                      <SelectTrigger id={control.id}>
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {paramKinds.map(kind => (
                          <SelectItem key={kind} value={kind}>
                            {t(`plan.paramKind.${kind}`)}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  )}
                </Field>
                <Field label={t('plan.paramDefault')}>
                  {control => (
                    <Input
                      {...control}
                      className="font-mono"
                      value={param.default ?? ''}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          params: prev.params.map((item, i) =>
                            i === idx ? { ...item, default: event.target.value } : item,
                          ),
                        }))
                      }
                    />
                  )}
                </Field>
                <label className="inline-flex h-8 items-center gap-2 text-[13px]">
                  <Switch
                    checked={param.required}
                    onCheckedChange={checked =>
                      update(prev => ({
                        ...prev,
                        params: prev.params.map((item, i) =>
                          i === idx ? { ...item, required: checked } : item,
                        ),
                      }))
                    }
                  />
                  {t('plan.required')}
                </label>
                <Button
                  size="sm"
                  variant="ghost"
                  aria-label={t('plan.remove')}
                  onClick={() =>
                    update(prev => ({ ...prev, params: prev.params.filter((_, i) => i !== idx) }))
                  }
                >
                  <Trash2 size={14} aria-hidden />
                </Button>
              </div>
              <div className="grid grid-cols-1 gap-2 sm:grid-cols-[minmax(0,1fr)_100px_100px]">
                <Field label={t('plan.paramValues')}>
                  {control => (
                    <Input
                      {...control}
                      className="font-mono"
                      value={param.valuesText}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          params: prev.params.map((item, i) =>
                            i === idx ? { ...item, valuesText: event.target.value } : item,
                          ),
                        }))
                      }
                    />
                  )}
                </Field>
                <Field label={t('plan.paramMin')}>
                  {control => (
                    <Input
                      {...control}
                      type="number"
                      value={param.minText}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          params: prev.params.map((item, i) =>
                            i === idx ? { ...item, minText: event.target.value } : item,
                          ),
                        }))
                      }
                    />
                  )}
                </Field>
                <Field label={t('plan.paramMax')}>
                  {control => (
                    <Input
                      {...control}
                      type="number"
                      value={param.maxText}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          params: prev.params.map((item, i) =>
                            i === idx ? { ...item, maxText: event.target.value } : item,
                          ),
                        }))
                      }
                    />
                  )}
                </Field>
              </div>
            </div>
          ))}
        </div>
      </Panel>

      {/* Steps */}
      <Panel
        title={t('detail.tabs.plan')}
        actions={
          <Button
            size="sm"
            onClick={() =>
              update(prev => ({
                ...prev,
                steps: [
                  ...prev.steps,
                  {
                    id: `s${prev.steps.length + 1}`,
                    phase: 'change',
                    role: prev.roles[0]?.name ?? 'canary',
                    title: '',
                    action: '',
                    manual: '',
                    executable: false,
                    paramsText: '',
                    probesText: '',
                    evidenceText: '',
                    dependsText: '',
                    configFile: '',
                    configFormat: defaultConfigFormat(prev.component),
                    configFieldsText: '',
                  },
                ],
              }))
            }
          >
            <Plus size={13} aria-hidden />
            {t('plan.addStep')}
          </Button>
        }
      >
        <div className="flex flex-col divide-y divide-panel-2">
          {state.steps.map((step, idx) => (
            <div key={idx} className="flex flex-col gap-3 p-4">
              <div className="grid grid-cols-1 gap-2 sm:grid-cols-[88px_150px_140px_minmax(0,1fr)_auto] sm:items-end">
                <Field label="ID">
                  {control => (
                    <Input
                      {...control}
                      className="font-mono"
                      value={step.id}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          steps: prev.steps.map((item, i) =>
                            i === idx ? { ...item, id: event.target.value } : item,
                          ),
                        }))
                      }
                    />
                  )}
                </Field>
                <Field label={t('plan.phaseLabel')}>
                  {control => (
                    <Select
                      value={step.phase}
                      onValueChange={val =>
                        update(prev => ({
                          ...prev,
                          steps: prev.steps.map((item, i) =>
                            i === idx ? { ...item, phase: val as PlanPhase } : item,
                          ),
                        }))
                      }
                    >
                      <SelectTrigger id={control.id}>
                        <SelectValue />
                      </SelectTrigger>
                      <SelectContent>
                        {planPhases.map(phase => (
                          <SelectItem key={phase} value={phase}>
                            {t(`plan.phase.${phase}`)}
                          </SelectItem>
                        ))}
                      </SelectContent>
                    </Select>
                  )}
                </Field>
                <Field label={t('plan.role')}>
                  {control => (
                    <Input
                      {...control}
                      className="font-mono"
                      value={step.role}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          steps: prev.steps.map((item, i) =>
                            i === idx ? { ...item, role: event.target.value } : item,
                          ),
                        }))
                      }
                    />
                  )}
                </Field>
                <Field label={t('plan.stepTitle')}>
                  {control => (
                    <Input
                      {...control}
                      value={step.title}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          steps: prev.steps.map((item, i) =>
                            i === idx ? { ...item, title: event.target.value } : item,
                          ),
                        }))
                      }
                    />
                  )}
                </Field>
                <Button
                  size="sm"
                  variant="ghost"
                  aria-label={t('plan.remove')}
                  onClick={() =>
                    update(prev => ({ ...prev, steps: prev.steps.filter((_, i) => i !== idx) }))
                  }
                >
                  <Trash2 size={14} aria-hidden />
                </Button>
              </div>

              <div className="grid grid-cols-1 gap-2 md:grid-cols-2">
                <Field label={t('plan.action')}>
                  {control => (
                    <Input
                      {...control}
                      className="font-mono"
                      value={step.action ?? ''}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          steps: prev.steps.map((item, i) =>
                            i === idx ? { ...item, action: event.target.value } : item,
                          ),
                        }))
                      }
                    />
                  )}
                </Field>
                <Field label={t('plan.probes')}>
                  {control => (
                    <Input
                      {...control}
                      className="font-mono"
                      placeholder={t('plan.probesPlaceholder')}
                      value={step.probesText}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          steps: prev.steps.map((item, i) =>
                            i === idx ? { ...item, probesText: event.target.value } : item,
                          ),
                        }))
                      }
                    />
                  )}
                </Field>
              </div>

              <div className="grid grid-cols-1 gap-2 md:grid-cols-2">
                <Field label={t('plan.params')}>
                  {control => (
                    <Textarea
                      {...control}
                      rows={2}
                      className="font-mono"
                      placeholder={t('plan.stepParamsPlaceholder')}
                      value={step.paramsText}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          steps: prev.steps.map((item, i) =>
                            i === idx ? { ...item, paramsText: event.target.value } : item,
                          ),
                        }))
                      }
                    />
                  )}
                </Field>
                <Field label={t('plan.manual')}>
                  {control => (
                    <Textarea
                      {...control}
                      rows={2}
                      value={step.manual ?? ''}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          steps: prev.steps.map((item, i) =>
                            i === idx ? { ...item, manual: event.target.value } : item,
                          ),
                        }))
                      }
                    />
                  )}
                </Field>
              </div>

              {step.action?.trim() === 'config.apply' && (
                <fieldset className="ui-reveal m-0 grid grid-cols-1 gap-2 rounded-lg border border-line p-3 md:grid-cols-[1fr_140px]">
                  <legend className="px-1 text-xs font-medium text-muted">{t('plan.configEdit')}</legend>
                  <Field label={t('plan.configFile')}>
                    {control => (
                      <Input
                        {...control}
                        className="font-mono"
                        placeholder="nginx.conf"
                        value={step.configFile}
                        onChange={event => setStep(idx, { configFile: event.target.value })}
                      />
                    )}
                  </Field>
                  <Field label={t('plan.configFormat')}>
                    {control => (
                      <Select value={step.configFormat} onValueChange={value => setStep(idx, { configFormat: value as ConfigFormat })}>
                        <SelectTrigger id={control.id} aria-label={t('plan.configFormat')}><SelectValue /></SelectTrigger>
                        <SelectContent>
                          {configFormats.map(format => <SelectItem key={format} value={format}>{format}</SelectItem>)}
                        </SelectContent>
                      </Select>
                    )}
                  </Field>
                  <div className="md:col-span-2">
                    <Field label={t('plan.configFields')}>
                      {control => (
                        <Textarea
                          {...control}
                          rows={3}
                          className="font-mono"
                          placeholder="worker_processes=2"
                          value={step.configFieldsText}
                          onChange={event => setStep(idx, { configFieldsText: event.target.value })}
                        />
                      )}
                    </Field>
                  </div>
                </fieldset>
              )}

              <div className="grid grid-cols-1 gap-2 md:grid-cols-2">
                <Field label={t('plan.evidence')}>
                  {control => (
                    <Input
                      {...control}
                      className="font-mono"
                      placeholder={t('plan.evidencePlaceholder')}
                      value={step.evidenceText}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          steps: prev.steps.map((item, i) =>
                            i === idx ? { ...item, evidenceText: event.target.value } : item,
                          ),
                        }))
                      }
                    />
                  )}
                </Field>
                <Field label={t('plan.dependsOn')}>
                  {control => (
                    <Input
                      {...control}
                      className="font-mono"
                      placeholder={t('plan.dependsPlaceholder')}
                      value={step.dependsText}
                      onChange={event =>
                        update(prev => ({
                          ...prev,
                          steps: prev.steps.map((item, i) =>
                            i === idx ? { ...item, dependsText: event.target.value } : item,
                          ),
                        }))
                      }
                    />
                  )}
                </Field>
              </div>
            </div>
          ))}
        </div>
      </Panel>

      {/* Rollback */}
      <Panel
        title={t('plan.rollback')}
        actions={
          <Button
            size="sm"
            onClick={() =>
              update(prev => ({
                ...prev,
                rollback: [...prev.rollback, { for_step: '', action: '', manual: '', paramsText: '' }],
              }))
            }
          >
            <Plus size={13} aria-hidden />
            {t('plan.addRollback')}
          </Button>
        }
      >
        <div className="flex flex-col divide-y divide-panel-2">
          {state.rollback.map((rb, idx) => (
            <div key={idx} className="grid grid-cols-1 gap-2 p-4 md:grid-cols-[100px_180px_minmax(0,1fr)_minmax(0,1fr)_auto] md:items-end">
              <Field label={idx === 0 ? t('plan.forStep') : <span className="sr-only">{t('plan.forStep')}</span>}>
                {control => (
                  <Input
                    {...control}
                    className="font-mono"
                    value={rb.for_step}
                    onChange={event =>
                      update(prev => ({
                        ...prev,
                        rollback: prev.rollback.map((item, i) =>
                          i === idx ? { ...item, for_step: event.target.value } : item,
                        ),
                      }))
                    }
                  />
                )}
              </Field>
              <Field label={idx === 0 ? t('plan.action') : <span className="sr-only">{t('plan.action')}</span>}>
                {control => (
                  <Input
                    {...control}
                    className="font-mono"
                    value={rb.action ?? ''}
                    onChange={event =>
                      update(prev => ({
                        ...prev,
                        rollback: prev.rollback.map((item, i) =>
                          i === idx ? { ...item, action: event.target.value } : item,
                        ),
                      }))
                    }
                  />
                )}
              </Field>
              <Field label={idx === 0 ? t('plan.params') : <span className="sr-only">{t('plan.params')}</span>}>
                {control => (
                  <Input
                    {...control}
                    className="font-mono"
                    placeholder={t('plan.stepParamsPlaceholder')}
                    value={rb.paramsText}
                    onChange={event =>
                      update(prev => ({
                        ...prev,
                        rollback: prev.rollback.map((item, i) =>
                          i === idx ? { ...item, paramsText: event.target.value } : item,
                        ),
                      }))
                    }
                  />
                )}
              </Field>
              <Field label={idx === 0 ? t('plan.manual') : <span className="sr-only">{t('plan.manual')}</span>}>
                {control => (
                  <Input
                    {...control}
                    value={rb.manual ?? ''}
                    onChange={event =>
                      update(prev => ({
                        ...prev,
                        rollback: prev.rollback.map((item, i) =>
                          i === idx ? { ...item, manual: event.target.value } : item,
                        ),
                      }))
                    }
                  />
                )}
              </Field>
              <Button
                size="sm"
                variant="ghost"
                aria-label={t('plan.remove')}
                onClick={() =>
                  update(prev => ({ ...prev, rollback: prev.rollback.filter((_, i) => i !== idx) }))
                }
              >
                <Trash2 size={14} aria-hidden />
              </Button>
            </div>
          ))}
        </div>
      </Panel>

      {/* Risks, manual notes, open questions */}
      <Panel className="grid grid-cols-1 gap-3 p-4 md:grid-cols-3">
        <Field label={t('plan.risks')}>
          {control => (
            <Textarea
              {...control}
              rows={3}
              placeholder={t('plan.linesPlaceholder')}
              value={state.risksText}
              onChange={event => update(prev => ({ ...prev, risksText: event.target.value }))}
            />
          )}
        </Field>
        <Field label={t('plan.manual')}>
          {control => (
            <Textarea
              {...control}
              rows={3}
              placeholder={t('plan.linesPlaceholder')}
              value={state.manualText}
              onChange={event => update(prev => ({ ...prev, manualText: event.target.value }))}
            />
          )}
        </Field>
        <Field label={t('detail.openQuestions')}>
          {control => (
            <Textarea
              {...control}
              rows={3}
              placeholder={t('plan.linesPlaceholder')}
              value={state.openQuestionsText}
              onChange={event => update(prev => ({ ...prev, openQuestionsText: event.target.value }))}
            />
          )}
        </Field>
      </Panel>

      {error && (
        <p role="alert" className="ui-reveal m-0 rounded-lg border border-bad-line bg-bad-soft px-3.5 py-2 text-[13px] text-bad-text">
          {error}
        </p>
      )}

      <div className="flex justify-end gap-2">
        <Button disabled={pending} onClick={onCancel}>
          {t('review.cancel')}
        </Button>
        <Button type="submit" variant="primary" disabled={pending}>
          {pending && <Spinner />}
          {t('review.save')}
        </Button>
      </div>
    </form>
  );
}
