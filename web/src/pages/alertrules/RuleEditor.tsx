import { useMutation } from '@tanstack/react-query';
import { Info, Plus, X } from 'lucide-react';
import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { diffValues, issueAt, useCatalogBatch, useCatalogEntry, useCatalogRestore, useCatalogSave, type CatalogIssue, type FieldChange } from '../../lib/catalog';
import { SaveDialog } from '../../ui/catalog';
import { formatNumber } from '../../lib/format';
import { Button, Drawer, Field, IconButton, InfoTip, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Spinner, Switch, Textarea, toast, ToggleChips, Tooltip } from '../../ui';
import { fetchInstant } from '../telemetry/metricsApi';
import { layerFor, rulesDir, toInput, toValue, useRulesRefresh, type Rule, type RuleInput, type RuleValue, type SeverityLevel } from './api';
import { useRuleFields } from './parts';

/** How the editor was opened: a new rule (with optional prefill seed), a rule of its own, or a copy of a built-in one. */
export type EditorTarget = { mode: 'create'; seed?: Partial<RuleInput> } | { mode: 'edit'; rule: Rule } | { mode: 'copy'; rule: Rule };

const durationChips = ['', '1m', '5m', '10m', '30m'];
const shownSeries = 5;

interface LabelRow {
  id: number;
  key: string;
  value: string;
}

/** The field a server error belongs beside; the rest show at the foot of the form. */
const fieldOf: Record<string, 'name' | 'expr' | 'for' | 'severity' | 'labels'> = {
  'alertrules.name_required': 'name',
  'alertrules.name_invalid': 'name',
  'alertrules.name_taken': 'name',
  'alertrules.expr_required': 'expr',
  'alertrules.expr_invalid': 'expr',
  'alertrules.for_invalid': 'for',
  'alertrules.severity_invalid': 'severity',
  'alertrules.label_invalid': 'labels',
  'alertrules.name_conflict': 'name',
  'alertrules.expr_too_long': 'expr',
  'alertrules.too_many_labels': 'labels',
  'alertrules.label_value_too_long': 'labels',
};

function initial(target: EditorTarget): RuleInput {
  if (target.mode === 'create') {
    return {
      name: '',
      expr: '',
      for: '5m',
      severity: 'warning',
      labels: {},
      summary: '',
      description: '',
      enabled: true,
      ...target.seed,
    };
  }
  if (target.mode === 'edit') return toInput(target.rule);
  return toInput(target.rule, { name: `${target.rule.name}Custom`, enabled: true });
}

/** `up{job="node", instance="a"}` for a series, the metric name first as PromQL writes it; an aggregate without labels reads as `{}`. */
function labelText(labels: Record<string, string>): string {
  const { __name__: metric = "", ...rest } = labels;
  return `${metric}{${Object.entries(rest).map(([key, value]) => `${key}="${value}"`).join(", ")}}`;
}

/** Wraps a field that the server just refused: it shakes once per attempt. */
function Refusable({ error, attempt, children }: { error: boolean; attempt: number; children: ReactNode }) {
  return <div key={error ? attempt : 'ok'} className={error ? 'ui-shake' : undefined}>{children}</div>;
}

/** Creates a custom rule, edits one, or starts one from a copy; the expression can be tried against live data before saving. */
export function RuleEditor({ open, target, severities, onClose }: { open: boolean; target: EditorTarget; severities: SeverityLevel[]; onClose: () => void }) {
  const { t } = useTranslation(['alertrules', 'telemetry']);
  const editing = target.mode === 'edit' ? target.rule : null;
  const fields = useRuleFields();
  const refresh = useRulesRefresh();
  const entry = useCatalogEntry<RuleValue>(rulesDir, editing?.name ?? null);
  const done = () => {
    refresh();
    toast({ title: t(editing ? 'editor.saved' : 'editor.created', { name: name.trim() }), tone: 'ok' });
    setConfirm(null);
    onClose();
  };
  const put = useCatalogSave(rulesDir, done);
  const batch = useCatalogBatch(rulesDir, done);
  const restore = useCatalogRestore(rulesDir, done);
  const save = put.isError ? put : batch.isError ? batch : restore;
  const pending = put.isPending || batch.isPending || restore.isPending;
  const issues: CatalogIssue[] = [...put.issues, ...batch.issues, ...restore.issues];
  const [confirm, setConfirm] = useState<{ changes: FieldChange[]; run: (note: string) => void } | null>(null);
  // A rule a server file also defines keeps its name: the console can only override it.
  const nameLocked = !!editing && (entry.data?.layers.file.length ?? 0) > 0;
  const trial = useMutation({ mutationFn: fetchInstant });
  const formID = useId();
  const enabledID = useId();
  const nextRow = useRef(0);
  const fresh = useRef(new Set<number>()).current;
  const footRef = useRef<HTMLDivElement>(null);

  const [start] = useState(() => initial(target));
  const [name, setName] = useState(start.name);
  const [expr, setExpr] = useState(start.expr);
  const [duration, setDuration] = useState(start.for);
  // The form offers only the levels incidents know. A copied rule with another severity label (or none)
  // starts at the level incidents would have filed it under.
  const [severity, setSeverity] = useState(() => {
    if (severities.some(level => level.value === start.severity)) return start.severity;
    const filedAs = target.mode === 'create' ? '' : target.rule.incident_severity;
    return severities.find(level => level.incident_severity === filedAs)?.value ?? severities[0]?.value ?? '';
  });
  const [rows, setRows] = useState<LabelRow[]>(() => Object.entries(start.labels).map(([key, value]) => ({ id: nextRow.current++, key, value })));
  const [summary, setSummary] = useState(start.summary);
  const [description, setDescription] = useState(start.description);
  const [enabled, setEnabled] = useState(start.enabled);
  const [tried, setTried] = useState(false);
  const [attempt, setAttempt] = useState(0);

  const error = save.error instanceof ApiError ? save.error : null;
  const field = (error?.code ? fieldOf[error.code] : undefined) ?? (['name', 'expr', 'for', 'severity', 'labels'] as const).find(f => issueAt(issues, f));
  const claimed = ['name', 'expr', 'for', 'severity', 'labels'];
  const unclaimed = issues.filter(i => !claimed.some(f => issueAt([i], f)));
  const foot = save.isError && !field ? (unclaimed[0]?.message ?? save.error?.message ?? null) : null;
  const errorFor = (which: NonNullable<typeof field>) => issueAt(issues, which) ?? (field === which && !issues.length ? error?.message : undefined);
  const missing = { name: !name.trim(), expr: !expr.trim() };
  const duplicateKey = (() => {
    const seen = new Set<string>();
    for (const row of rows) {
      const key = row.key.trim();
      if (!key) continue;
      if (seen.has(key)) return key;
      seen.add(key);
    }
    return '';
  })();
  const labelsError = (tried && duplicateKey ? t('editor.duplicateLabel', { name: duplicateKey }) : undefined) ?? errorFor('labels');

  // A refusal belongs to the values just sent; editing starts a clean attempt.
  const touch = () => { if (save.isError) { put.reset(); batch.reset(); restore.reset(); } };
  // The message at the foot of a long form may be below the fold.
  useEffect(() => {
    if (!foot) return;
    const behavior = window.matchMedia('(prefers-reduced-motion: reduce)').matches ? 'auto' : 'smooth';
    footRef.current?.scrollIntoView({ block: 'nearest', behavior });
  }, [foot]);

  function submit(event: FormEvent) {
    event.preventDefault();
    setTried(true);
    setAttempt(count => count + 1);
    if (missing.name || missing.expr || duplicateKey) return;
    const labels: Record<string, string> = {};
    for (const row of rows) if (row.key.trim() || row.value.trim()) labels[row.key.trim()] = row.value.trim();
    const body: RuleInput = {
      name: name.trim(), expr: expr.trim(), for: duration.trim(), severity,
      labels, summary: summary.trim(), description: description.trim(), enabled,
    };
    const value = toValue(body);
    const current = editing ? (entry.data?.effective ?? toValue(toInput(editing))) : null;
    const changes = diffValues(current, value);
    if (!editing) {
      setConfirm({ changes, run: note => put.mutate({ key: value.name, value, note, base_version: 0 }) });
      return;
    }
    const base = entry.data?.version ?? editing.version;
    if (value.name !== editing.name) {
      setConfirm({
        changes,
        run: note => batch.mutate({ items: [{ key: value.name, value }, { key: editing.name, restore: true }], note, base_versions: { [value.name]: 0, [editing.name]: base } }),
      });
      return;
    }
    const layer = layerFor(entry.data, value);
    setConfirm({
      changes,
      run: note => (layer === null
        ? restore.mutate({ key: editing.name, note, base_version: base })
        : put.mutate({ key: editing.name, value: layer, note, base_version: base })),
    });
  }

  // A refusal lands on the form (beside its field, or at the foot), not in the confirmation.
  useEffect(() => { if (save.isError) setConfirm(null); }, [save.isError]);

  const tested = trial.variables === expr.trim() && !trial.isIdle;
  const sample = trial.data?.items.slice(0, shownSeries) ?? [];

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width="w-[min(680px,100vw)]"
      title={t(`editor.title.${target.mode}`)}
      footer={
        <>
          <span className="flex-1" />
          <Button onClick={onClose}>{t('editor.cancel')}</Button>
          <Button type="submit" form={formID} variant="primary" disabled={pending || (!!editing && entry.isPending)}>
            {pending && <Spinner />}
            {t('editor.save')}
          </Button>
        </>
      }
    >
      <form id={formID} onSubmit={submit} noValidate className="flex flex-col gap-4 px-5 py-4">
        {target.mode === 'copy' && (
          <p className="m-0 flex items-start gap-2 rounded-lg bg-panel-2 px-3 py-2 text-[13px] leading-5 text-muted">
            <Info size={14} aria-hidden className="mt-[3px] shrink-0 text-dim" />
            <span>{t('editor.copyNotice', { name: target.rule.name })}</span>
          </p>
        )}
        <Refusable error={field === 'name' || (tried && missing.name)} attempt={attempt}>
          <Field label={t('editor.name')} error={(tried && missing.name ? t('editor.required') : undefined) ?? errorFor('name')}>
            {control => (
              <Tooltip content={t('editor.nameLocked')} disabled={!nameLocked}>
                <Input {...control} data-autofocus autoFocus className="font-mono" value={name} spellCheck={false} disabled={nameLocked} onChange={event => { setName(event.target.value); touch(); }} />
              </Tooltip>
            )}
          </Field>
        </Refusable>

        <div className="flex flex-col gap-2">
          <Refusable error={field === 'expr' || (tried && missing.expr)} attempt={attempt}>
            <Field label={t('editor.expr')} error={(tried && missing.expr ? t('editor.required') : undefined) ?? errorFor('expr')}>
              {control => (
                <Textarea
                  {...control} rows={4} spellCheck={false} className="resize-y font-mono text-xs leading-5" value={expr}
                  onChange={event => { setExpr(event.target.value); touch(); }}
                />
              )}
            </Field>
          </Refusable>
          <div className="flex flex-col gap-2">
            <div>
              <Button size="sm" disabled={!expr.trim() || trial.isPending} onClick={() => trial.mutate(expr.trim())}>
                {trial.isPending && <Spinner size={13} />}
                {t('editor.trial')}
              </Button>
            </div>
            {tested && trial.isError && <p role="alert" className="ui-reveal m-0 text-[13px] leading-5 text-bad">{trial.error.message}</p>}
            {tested && trial.data && (
              <div role="status" className="ui-reveal flex flex-col gap-1.5 rounded-lg border border-line bg-bg px-3 py-2.5">
                <p className="m-0 text-[13px] font-medium">{t('editor.trialCount', { count: trial.data.total })}</p>
                {sample.length > 0 && (
                  <ul className="m-0 flex list-none flex-col gap-1 p-0">
                    {sample.map((item, index) => (
                      <li key={index} className="flex items-baseline gap-3 font-mono text-xs leading-5">
                        <span className="min-w-0 flex-1 break-words text-muted">{labelText(item.labels)}</span>
                        <span className="shrink-0 tabular-nums text-fg">{item.value === null ? '—' : formatNumber(item.value, { maximumFractionDigits: 4 })}</span>
                      </li>
                    ))}
                  </ul>
                )}
                {trial.data.total > sample.length && <p className="m-0 text-xs text-dim">{t('editor.trialMore', { count: trial.data.total - sample.length })}</p>}
              </div>
            )}
          </div>
        </div>

        <div className="grid grid-cols-1 gap-4 min-[560px]:grid-cols-2">
          <Refusable error={field === 'for'} attempt={attempt}>
            <Field label={<span className="inline-flex items-center gap-0.5">{t('editor.for')}<InfoTip>{t('editor.forHint')}</InfoTip></span>} error={errorFor('for')}>
              {control => (
                <div className="flex flex-col gap-2">
                  <Input {...control} className="font-mono" value={duration} placeholder={t('editor.forNow')} spellCheck={false} onChange={event => { setDuration(event.target.value); touch(); }} />
                  <ToggleChips
                    aria-label={t('editor.for')} single value={[duration.trim()]} onChange={([next]) => { setDuration(next); touch(); }}
                    options={durationChips.map(value => ({ value, label: value === '' ? t('editor.forNow') : value }))}
                  />
                </div>
              )}
            </Field>
          </Refusable>
          <Refusable error={field === 'severity'} attempt={attempt}>
            <Field label={<span className="inline-flex items-center gap-0.5">{t('editor.severity')}<InfoTip>{t('editor.severityHint')}</InfoTip></span>} error={errorFor('severity')}>
              {control => (
                <Select value={severity} onValueChange={value => { setSeverity(value); touch(); }}>
                  <SelectTrigger {...control}><SelectValue /></SelectTrigger>
                  <SelectContent>
                    {severities.map(level => (
                      <SelectItem key={level.value} value={level.value}>
                        {`${level.incident_severity} · ${t(`severity.${level.value}`, { defaultValue: level.value })}`}
                      </SelectItem>
                    ))}
                  </SelectContent>
                </Select>
              )}
            </Field>
          </Refusable>
        </div>

        <Refusable error={field === 'labels' || (tried && !!duplicateKey)} attempt={attempt}>
          <fieldset className="m-0 flex flex-col gap-2 border-0 p-0">
            <legend className="mb-1.5 p-0 text-[13px] font-medium">{t('editor.labels')}</legend>
            {rows.map(row => (
              <div key={row.id} className={`flex items-center gap-2 ${fresh.has(row.id) ? 'ui-reveal' : ''}`}>
                <Input
                  aria-label={t('editor.labelKey')} className="min-w-0 flex-1 font-mono text-xs" placeholder={t('editor.labelKey')} spellCheck={false} value={row.key}
                  aria-invalid={tried && !!duplicateKey && row.key.trim() === duplicateKey ? true : undefined}
                  onChange={event => { setRows(rows.map(item => (item.id === row.id ? { ...item, key: event.target.value } : item))); touch(); }}
                />
                <span aria-hidden className="text-dim">=</span>
                <Input
                  aria-label={t('editor.labelValue')} className="min-w-0 flex-1 font-mono text-xs" placeholder={t('editor.labelValue')} spellCheck={false} value={row.value}
                  onChange={event => { setRows(rows.map(item => (item.id === row.id ? { ...item, value: event.target.value } : item))); touch(); }}
                />
                <IconButton label={t('editor.removeLabel')} onClick={() => { setRows(rows.filter(item => item.id !== row.id)); touch(); }}><X size={15} aria-hidden /></IconButton>
              </div>
            ))}
            <div>
              <Button size="sm" variant="ghost" onClick={() => { const id = nextRow.current++; fresh.add(id); setRows([...rows, { id, key: '', value: '' }]); }}><Plus size={14} aria-hidden />{t('editor.addLabel')}</Button>
            </div>
            {labelsError && <p role="alert" className="ui-reveal m-0 text-xs text-bad">{labelsError}</p>}
          </fieldset>
        </Refusable>

        <Field label={t('editor.summary')} error={issueAt(issues, 'summary')}>
          {control => <Input {...control} value={summary} onChange={event => { setSummary(event.target.value); touch(); }} />}
        </Field>
        <Field label={t('editor.description')} error={issueAt(issues, 'description')}>
          {control => <Textarea {...control} rows={3} value={description} onChange={event => { setDescription(event.target.value); touch(); }} />}
        </Field>

        <div className="flex h-8 items-center gap-2">
          <Switch id={enabledID} checked={enabled} onCheckedChange={setEnabled} />
          <label htmlFor={enabledID} className="cursor-pointer select-none text-[13px]">{t('editor.enabled')}</label>
        </div>

        <div ref={footRef}>
          {foot && <p role="alert" className="ui-reveal m-0 break-words rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] leading-5 text-bad-text">{foot}</p>}
        </div>
      </form>
      <SaveDialog
        open={confirm != null} onOpenChange={next => { if (!next) setConfirm(null); }} changes={confirm?.changes ?? []} fields={fields}
        pending={pending}
        onConfirm={note => confirm?.run(note)}
      />
    </Drawer>
  );
}
