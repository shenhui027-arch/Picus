import { ChevronRight, FlaskConical, Lock, Plus, ShieldAlert, Sparkles, X } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { fieldRule, issueAt, issuesOf, patchOver, unclaimedIssues, useCatalogRestore, useFieldRules, type CatalogEntry } from '../../lib/catalog';
import { useCanOperate } from '../../lib/session';
import { Button, EmptyState, Expand, IconButton, Input, Panel, Segmented, SkeletonRows, StatusDot, Switch, Textarea, ToggleChips, Tooltip } from '../../ui';
import { EntryMenu, IssueList, SourceBadge, TryPanel, useCanEditCatalog, useEntrySave, useSavedToast, type FieldSpec } from '../../ui/catalog';
import { cx } from '../../ui/cx';
import { SaveBar } from '../fusion/FusionView';
import { useAllEntries, useOnChange } from '../fusion/useEntries';
import { builtinRules, redactionDir, settingsKey, tryRedaction, type RedactionPattern, type RedactionSettings, type RedactionTryResult } from './api';
import { hasGroups, readPattern, segments, writePattern, type Scope, type Span } from './pattern';
import { RedactionAiDrawer } from './RedactionAiDrawer';

type Entry = CatalogEntry<RedactionSettings & RedactionPattern>;

const sampleText = 'POST /api/login password=Hunter2! token: "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJhZG1pbiJ9.c2lnbmF0dXJlX3h5eg"\nredis://:s3cr3t@cache:6379  Authorization: Bearer 9f8e7d6c5b4a39281706\nemployee CORP-204518 opened ticket';

/**
 * The redaction rules, in the agent's settings: what is masked before text reaches a model or an
 * archive. Built-in rules can be switched off (with the risk said), patterns of one's own added.
 * Writing needs an admin; the server says who may.
 */
export function RedactionSection() {
  // SaveBar and the label editor speak `fusion`: loaded up front, so showing them later does not suspend the form.
  const { t } = useTranslation(['redaction', 'fusion']);
  const all = useAllEntries<RedactionSettings & RedactionPattern>(redactionDir);
  const canEdit = useCanEditCatalog(redactionDir);
  const canOperate = useCanOperate();
  const [open, setOpen] = useState<string | null>(null);
  const [creating, setCreating] = useState(false);
  const [aiOpen, setAiOpen] = useState(false);
  const [draftSeed, setDraftSeed] = useState<{ pattern: RedactionPattern; nonce: number } | null>(null);
  const [settings, setSettings] = useState<RedactionSettings | null>(null);

  const ruleName = (name: string) => (builtinRules.includes(name as never) ? t(`builtin.${name}.name`) : name);
  const fields: FieldSpec[] = useMemo(() => [
    { path: 'name', hidden: true },
    { path: 'builtin', render: c => (c.after === false ? t('change.builtinOff') : t('change.builtinOn')) },
    { path: 'disable', render: c => (c.kind === 'added' ? t('change.disabled', { name: ruleName(String(c.after)) }) : t('change.enabled', { name: ruleName(String(c.before)) })) },
    { path: 'pattern', label: t('fields.pattern') },
    { path: 'samples', label: t('fields.samples'), format: v => (Array.isArray(v) ? t('samplesCount', { count: v.length }) : String(v)) },
    // eslint-disable-next-line react-hooks/exhaustive-deps
  ], [t]);

  if (all.error && !all.data) {
    return (
      <div className="max-w-[920px]">
        <Panel>
          <EmptyState compact tone="bad" title={t('load.failed')} action={<Button size="sm" onClick={all.refetch}>{t('load.retry')}</Button>}>{all.error.message}</EmptyState>
        </Panel>
      </div>
    );
  }
  if (!all.data) {
    return (
      <div className="max-w-[920px]">
        <Panel><SkeletonRows rows={5} label={t('load.loading')} /></Panel>
      </div>
    );
  }
  const entries = all.data as Entry[];
  const settingsEntry = entries.find(e => e.key === settingsKey);
  const patterns = entries.filter(e => e.key !== settingsKey);

  return (
    <div className="flex max-w-[920px] flex-col gap-4">
      <BuiltinPanel entry={settingsEntry} fields={fields} canEdit={canEdit} onCandidate={setSettings} />
      <Panel
        title={<span className="flex items-center gap-2">{t('custom.title')}<span className="text-xs font-normal tabular-nums text-dim">{patterns.length}</span></span>}
        actions={(
          <div className="flex flex-wrap items-center gap-1.5">
            <Button size="sm" variant="secondary" onClick={() => setAiOpen(true)}>
              <Sparkles size={14} aria-hidden className="text-accent-fg" />{t('ai.trigger')}
            </Button>
            {canEdit && !creating && (
              <Button size="sm" variant="ghost" onClick={() => { setDraftSeed(null); setCreating(true); setOpen(null); }}>
                <Plus size={14} aria-hidden />{t('custom.add')}
              </Button>
            )}
          </div>
        )}
      >
        <div className="flex flex-col">
          {creating && (
            <PatternRow
              key={draftSeed ? `ai:${draftSeed.nonce}` : 'blank'}
              entry={null}
              initialDraft={draftSeed?.pattern}
              open
              existing={patterns.map(p => p.key)}
              fields={fields}
              canEdit={canEdit}
              onToggle={() => {}}
              onDone={key => { setCreating(false); setDraftSeed(null); setOpen(key ?? null); }}
            />
          )}
          {patterns.length === 0 && !creating && <p className="m-0 px-4 py-3 text-[13px] text-dim">{t('custom.empty')}</p>}
          {patterns.map(entry => (
            <PatternRow key={entry.key} entry={entry} open={open === entry.key} existing={[]} fields={fields} canEdit={canEdit}
              onToggle={() => setOpen(o => (o === entry.key ? null : entry.key))} />
          ))}
        </div>
      </Panel>
      <RedactionTry settings={settings} canEdit={canEdit} ruleName={ruleName} />
      <RedactionAiDrawer
        open={aiOpen}
        onClose={() => setAiOpen(false)}
        canEdit={canEdit}
        canDraft={canOperate}
        onApply={draft => {
          setDraftSeed({ pattern: draft, nonce: Date.now() });
          setCreating(true);
          setOpen(null);
        }}
      />
    </div>
  );
}

function BuiltinPanel({ entry, fields, canEdit, onCandidate }: { entry: Entry | undefined; fields: FieldSpec[]; canEdit: boolean; onCandidate: (s: RedactionSettings) => void }) {
  const { t } = useTranslation('redaction');
  const rules = useFieldRules(redactionDir);
  const savedToast = useSavedToast();
  const below: RedactionSettings = entry?.below_value ?? { builtin: true };
  const lockedOff = below.disable ?? [];
  const savedBuiltin = entry?.effective?.builtin ?? true;
  const savedAdded = useMemo(() => (entry?.effective?.disable ?? []).filter(r => !lockedOff.includes(r)), [entry]); // eslint-disable-line react-hooks/exhaustive-deps
  const [builtin, setBuiltin] = useState(savedBuiltin);
  const [off, setOff] = useState<string[]>(savedAdded);
  const savedKey = JSON.stringify([savedBuiltin, savedAdded]);
  useOnChange(savedKey, () => { setBuiltin(savedBuiltin); setOff(savedAdded); });
  const saver = useEntrySave({ dir: redactionDir, fields, title: t('saveTitle') });
  const restore = useCatalogRestore(redactionDir, result => savedToast(result));

  const value: RedactionSettings = {
    ...((below.builtin ?? true) !== builtin ? { builtin } : {}),
    ...(off.length ? { disable: off } : {}),
  };
  const after = { ...(entry?.effective ?? {}), builtin, disable: [...lockedOff, ...off] };
  const before = { ...(entry?.effective ?? {}), builtin: savedBuiltin, disable: [...lockedOff, ...savedAdded] };
  const count = (builtin !== savedBuiltin ? 1 : 0) + off.filter(r => !savedAdded.includes(r)).length + savedAdded.filter(r => !off.includes(r)).length;
  useEffect(() => onCandidate({ builtin, ...(off.length ? { disable: off } : {}) }), [builtin, off.join(',')]); // eslint-disable-line react-hooks/exhaustive-deps
  const lockNote = fieldRule(rules, 'disable')?.note;

  const save = () => {
    if (Object.keys(value).length === 0) {
      if (entry?.layers.ui) restore.mutate({ key: settingsKey, base_version: entry.version });
      return;
    }
    saver.request({ key: settingsKey, value, base_version: entry?.version ?? 0, before, after });
  };
  const risky = !builtin && savedBuiltin;

  return (
    <Panel
      title={<span className="flex items-center gap-2">{t('builtin.title')}{entry && <SourceBadge source={entry.source} />}{!canEdit && <span className="flex items-center gap-1 text-xs font-normal text-dim"><Lock size={12} aria-hidden />{t('adminOnly')}</span>}</span>}
      actions={entry && <EntryMenu dir={redactionDir} entry={entry} title={t('builtin.title')} fields={fields} />}
    >
      <div className="flex flex-col">
        <label className="flex items-center gap-3 border-b border-panel-2 px-4 py-3">
          <span className="flex min-w-0 flex-1 flex-col">
            <span className="text-[13px] font-medium">{t('builtin.master')}</span>
            <span className="text-xs text-dim">{t('builtin.masterHint')}</span>
          </span>
          <Switch checked={builtin} onCheckedChange={setBuiltin} disabled={!canEdit} aria-label={t('builtin.master')} />
        </label>
        <Risk show={risky} text={t('risk.all')} />
        <ul className={cx('m-0 list-none p-0 motion-base transition-opacity', !builtin && 'opacity-50')}>
          {builtinRules.map(rule => {
            const locked = lockedOff.includes(rule);
            const on = builtin && !locked && !off.includes(rule);
            const turnedOff = builtin && !locked && off.includes(rule) && !savedAdded.includes(rule);
            return (
              <li key={rule} className="border-b border-panel-2 last:border-b-0">
                <div className="flex items-center gap-3 px-4 py-2.5">
                  <span className="flex min-w-0 flex-1 flex-col gap-0.5">
                    <span className="flex flex-wrap items-center gap-x-2 gap-y-0.5">
                      <span className={cx('text-[13px] font-medium', !on && 'text-muted')}>{t(`builtin.${rule}.name`)}</span>
                      <code className="max-w-full truncate rounded bg-code-bg px-1.5 font-mono text-[11px] leading-5 text-code-fg">{t(`builtin.${rule}.example`)}</code>
                      {locked && <span className="inline-flex items-center gap-1 rounded bg-panel-2 px-1.5 text-[11px] leading-5 text-dim"><Lock size={10} aria-hidden />{t('builtin.lockedOff')}</span>}
                    </span>
                    <span className="text-xs leading-5 text-dim">{t(`builtin.${rule}.desc`)}</span>
                  </span>
                  {locked ? (
                    <Tooltip content={lockNote ?? t('builtin.lockedNote')}>
                      <span tabIndex={0} className="inline-flex"><Switch checked={false} disabled aria-label={t(`builtin.${rule}.name`)} /></span>
                    </Tooltip>
                  ) : (
                    <Switch checked={on} disabled={!canEdit || !builtin} aria-label={t(`builtin.${rule}.name`)}
                      onCheckedChange={next => setOff(o => (next ? o.filter(r => r !== rule) : [...o, rule]))} />
                  )}
                </div>
                <Risk show={turnedOff} text={t('risk.one')} />
              </li>
            );
          })}
        </ul>
        <div className="px-4 pb-3 empty:hidden">
          <IssueList issues={saver.issues} />
          {count > 0 && <div className="pt-3"><SaveBar count={count} canEdit={canEdit} readOnly={t('adminOnly')} saving={saver.saving || restore.isPending} onDiscard={() => { setBuiltin(savedBuiltin); setOff(savedAdded); }} onSave={save} /></div>}
        </div>
      </div>
      {saver.dialog}
    </Panel>
  );
}

/** The warning under a rule being switched off: said, not enforced. */
function Risk({ show, text }: { show: boolean; text: string }) {
  return (
    <div className={cx('motion-base grid transition-[grid-template-rows,opacity]', show ? 'grid-rows-[1fr] opacity-100' : 'grid-rows-[0fr] opacity-0')} aria-hidden={!show}>
      <div className="overflow-hidden">
        <p role={show ? 'alert' : undefined} className="m-0 mx-4 mb-3 flex items-start gap-2 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2 text-xs leading-5 text-warn">
          <ShieldAlert size={14} aria-hidden className="mt-0.5 shrink-0" />{text}
        </p>
      </div>
    </div>
  );
}

const draftName = 'pattern_draft';

function PatternRow({ entry, initialDraft, open, onToggle, onDone, existing, fields, canEdit }: {
  entry: Entry | null;
  initialDraft?: RedactionPattern;
  open: boolean;
  onToggle: () => void;
  onDone?: (key?: string) => void;
  existing: string[];
  fields: FieldSpec[];
  canEdit: boolean;
}) {
  const { t } = useTranslation('redaction');
  const stored = entry?.effective?.pattern ?? initialDraft?.pattern ?? '';
  const read = readPattern(stored);
  const savedSamples = entry?.effective?.samples ?? [];
  const [name, setName] = useState(() => initialDraft?.name ?? '');
  const [regex, setRegex] = useState(read.regex);
  const [chosen, setChosen] = useState<Scope | null>(entry || initialDraft ? read.scope : null);
  // Until someone picks, the scope follows the regex as the server reads it: its group if it has one.
  const scope: Scope = chosen ?? (hasGroups(regex) ? 'group' : 'whole');
  const setScope = (v: Scope) => setChosen(v);
  const [samples, setSamples] = useState(() => initialDraft?.samples ?? savedSamples);
  const savedKey = JSON.stringify([entry?.effective?.pattern ?? '', savedSamples]);
  useOnChange(savedKey, () => {
    if (!entry) return;
    const r = readPattern(entry.effective?.pattern ?? '');
    setRegex(r.regex);
    setChosen(r.scope);
    setSamples(savedSamples);
  });
  const key = entry?.key ?? name.trim();
  const pattern = writePattern(regex, scope);
  const saver = useEntrySave({ dir: redactionDir, fields, onSaved: () => onDone?.(key) });
  const savedToast = useSavedToast();
  const restore = useCatalogRestore(redactionDir, result => savedToast(result));
  const value: RedactionPattern = { name: key, pattern: pattern ?? regex, ...(samples.length ? { samples } : {}) };
  const changed = !entry || pattern !== stored || JSON.stringify(samples) !== JSON.stringify(savedSamples);
  const replacesFile = Boolean(entry && entry.layers.file.length > 0);
  const nameError = !entry && name ? (!/^\S+$/.test(name) ? t('custom.nameInvalid') : existing.includes(name) || builtinRules.includes(name as never) || name === settingsKey ? t('custom.nameTaken') : undefined) : undefined;
  const scopeError = scope === 'group' && regex && !hasGroups(regex) ? t('custom.noGroup') : undefined;
  const count = changed && entry ? 1 : 0;

  return (
    <div className={cx('border-b border-panel-2 last:border-b-0', open && 'bg-bg/40')}>
      <div className="flex items-center gap-2 px-4 py-2.5">
        <button type="button" onClick={onToggle} aria-expanded={open} className="flex min-w-0 flex-1 items-center gap-2.5 text-left outline-offset-2">
          {entry && <ChevronRight size={15} aria-hidden className={cx('motion-base shrink-0 text-dim transition-transform', open && 'rotate-90')} />}
          <span className="flex min-w-0 flex-col">
            <span className="flex items-center gap-2">
              <span className="truncate text-[13px] font-medium">{entry ? entry.key : t('custom.new')}</span>
              {entry && changed && <StatusDot tone="accent" size="xs" />}
            </span>
            {entry && <code className="truncate font-mono text-xs text-muted">{read.regex}</code>}
          </span>
        </button>
        {entry && <span className="hidden shrink-0 rounded bg-panel-2 px-1.5 text-[11px] leading-5 text-muted sm:inline">{t(`scope.${read.scope}`)}</span>}
        {entry && <SourceBadge source={entry.source} />}
        {entry && <EntryMenu dir={redactionDir} entry={entry} title={entry.key} fields={fields} />}
      </div>
      {/* The form stays mounted once opened, so closing folds it away instead of emptying the row first. */}
      <Expand open={open}>
            <PatternForm
              entry={entry} name={name} onName={setName} nameError={issueAt(saver.issues, 'name') ?? nameError}
              regex={regex} onRegex={setRegex} scope={scope} onScope={setScope} scopeError={scopeError}
              samples={samples} onSamples={setSamples} replacesFile={replacesFile} canEdit={canEdit}
              patternError={issueAt(saver.issues, 'pattern')} samplesError={issueAt(saver.issues, 'samples')}
              tryKey={key || draftName} tryPattern={pattern}
              footer={(
                <>
                  <IssueList issues={unclaimedIssues(saver.issues, ['name', 'pattern', 'samples'])} />
                  {entry ? (
                    <SaveBar count={count} canEdit={canEdit && !scopeError} readOnly={t('adminOnly')} saving={saver.saving}
                      onDiscard={() => { setRegex(read.regex); setScope(read.scope); setSamples(savedSamples); saver.clearIssues(); }}
                      onSave={() => (patchOver<Record<string, unknown>>(entry.below_value as Record<string, unknown> | null, { ...value }, 'name') === null && entry.layers.ui
                        // Back to what the server file says: drop the console's copy instead of pinning it.
                        ? restore.mutate({ key, base_version: entry.version })
                        // A pattern replaces its namesake whole, so the whole entry is written, samples included.
                        : saver.request({ key, value, base_version: entry.version, before: entry.effective, after: { ...entry.effective, ...value } }))} />
                  ) : (
                    <div className="flex justify-end gap-2">
                      <Button size="sm" variant="ghost" onClick={() => onDone?.()}>{t('cancel')}</Button>
                      <Button size="sm" variant="primary" disabled={!canEdit || !key || Boolean(nameError) || !regex.trim() || Boolean(scopeError) || saver.saving}
                        onClick={() => saver.request({ key, value, base_version: 0, before: null, after: value })}>{t('create')}</Button>
                    </div>
                  )}
                </>
              )}
            />
      </Expand>
      {saver.dialog}
    </div>
  );
}

function PatternForm({ entry, name, onName, nameError, regex, onRegex, scope, onScope, scopeError, samples, onSamples, replacesFile, canEdit, patternError, samplesError, tryKey, tryPattern, footer }: {
  entry: Entry | null;
  name: string; onName: (v: string) => void; nameError?: string;
  regex: string; onRegex: (v: string) => void;
  scope: Scope; onScope: (v: Scope) => void; scopeError?: string;
  samples: { input: string; expect: string }[]; onSamples: (v: { input: string; expect: string }[]) => void;
  replacesFile: boolean; canEdit: boolean; patternError?: string; samplesError?: string;
  tryKey: string; tryPattern: string | null;
  footer: React.ReactNode;
}) {
  const { t } = useTranslation('redaction');
  const [text, setText] = useState(sampleText);
  const [live, setLive] = useState<{ spans: Span[]; error: string } | null>(null);
  const [checking, setChecking] = useState(false);
  const seq = useRef(0);
  // The matches as the server finds them (RE2, not the browser's regex), a moment after typing stops.
  useEffect(() => {
    if (!canEdit || !regex.trim() || !tryPattern) { setLive(null); return; }
    const n = ++seq.current;
    setChecking(true);
    const timer = setTimeout(() => {
      tryRedaction(tryKey, { name: tryKey, pattern: tryPattern }, text).then(
        r => { if (n === seq.current) { setLive({ spans: r.spans.filter(s => s.rule === tryKey), error: '' }); setChecking(false); } },
        (e: Error) => { if (n === seq.current) { setLive({ spans: [], error: issuesOf(e)[0]?.message ?? e.message }); setChecking(false); } },
      );
    }, 280);
    return () => clearTimeout(timer);
  }, [regex, tryPattern, text, tryKey, canEdit]);
  const spans = live?.spans ?? [];
  const masked = segments(text, spans).map(s => (s.rules.length ? '[REDACTED]' : s.text)).join('');
  const error = patternError ?? live?.error;

  return (
    <div className="flex flex-col gap-3.5 border-t border-panel-2 px-4 pb-4 pt-3.5">
      {replacesFile && <p className="m-0 rounded-lg border border-info/40 bg-info-soft px-3 py-2 text-xs leading-5 text-info">{t('custom.replacesFile')}</p>}
      {!entry && (
        <FormRow label={t('fields.name')} error={nameError}>
          <Input value={name} onChange={e => onName(e.target.value)} placeholder="employee_id" spellCheck={false} autoFocus className="max-w-xs font-mono text-xs" aria-label={t('fields.name')} />
        </FormRow>
      )}
      <FormRow label={t('fields.pattern')} error={error}>
        <Input value={regex} onChange={e => onRegex(e.target.value)} disabled={!canEdit} spellCheck={false} aria-invalid={error ? true : undefined}
          placeholder="CORP-[0-9]{6}" className="font-mono text-xs" aria-label={t('fields.pattern')} />
      </FormRow>
      <FormRow label={t('fields.scope')} error={scopeError}>
        <ToggleChips single aria-label={t('fields.scope')} value={[scope]} onChange={([v]) => onScope(v)} disabled={!canEdit}
          options={[{ value: 'whole', label: t('scope.whole') }, { value: 'group', label: t('scope.group') }]} />
      </FormRow>
      <FormRow label={t('fields.text')} hint={t('textHint')}>
        <Textarea value={text} onChange={e => setText(e.target.value)} rows={4} spellCheck={false} className="font-mono text-xs leading-5" aria-label={t('fields.text')} />
        <div className="relative overflow-hidden rounded-lg border border-line bg-code-bg px-3 py-2">
          <div className="mb-1 flex items-center gap-2 text-[11px] text-dim">
            <span>{t('preview.matches', { count: spans.length })}</span>
            {checking && <StatusDot tone="accent" size="xs" pulse />}
          </div>
          <Marked text={text} spans={spans} />
          {spans.length > 0 && <div className="mt-1.5 border-t border-line pt-1.5 font-mono text-[12px] leading-5 text-muted whitespace-pre-wrap break-all"><span className="mr-2 text-[11px] text-dim">→</span>{masked}</div>}
        </div>
      </FormRow>
      {samples.length > 0 && (
        <FormRow label={t('fields.samples')} hint={t('samplesHint')} error={samplesError}>
          <ul className="m-0 flex list-none flex-col gap-1 p-0">
            {samples.map((s, i) => (
              <li key={i} className="flex items-center gap-2 rounded-md bg-panel-2/50 px-2 py-1 font-mono text-xs">
                <span className="min-w-0 flex-1 truncate text-muted">{s.input}</span>
                <span className="text-dim">→</span>
                <span className="min-w-0 flex-1 truncate text-fg">{s.expect}</span>
                {canEdit && (
                  <IconButton tone="danger" label={t('removeSample')} onClick={() => onSamples(samples.filter((_, n) => n !== i))} size="sm">
                    <X size={11} aria-hidden />
                  </IconButton>
                )}
              </li>
            ))}
          </ul>
        </FormRow>
      )}
      {footer}
    </div>
  );
}

/** The text with the stretches a rule masks marked; `tone` per rule when several are shown. */
function Marked({ text, spans, ruleName }: { text: string; spans: Span[]; ruleName?: (rule: string) => string }) {
  return (
    <div className="max-h-48 overflow-auto whitespace-pre-wrap break-all font-mono text-[12px] leading-5 text-code-fg">
      {segments(text, spans).map((s, i) => {
        if (!s.rules.length) return <span key={i}>{s.text}</span>;
        const tip = ruleName ? s.rules.map(ruleName).join('、') : '';
        return (
          <Tooltip key={i} content={tip} disabled={!tip}>
            <mark tabIndex={tip ? 0 : undefined} className="ui-reveal rounded-[3px] bg-accent-soft px-px text-accent-text shadow-[inset_0_-1.5px_0_var(--color-accent)]">{s.text}</mark>
          </Tooltip>
        );
      })}
    </div>
  );
}

function FormRow({ label, hint, error, children }: { label: string; hint?: string; error?: string; children: React.ReactNode }) {
  return (
    <div className="grid gap-1.5 md:grid-cols-[96px_minmax(0,1fr)] md:gap-3">
      <div className="flex flex-col pt-1.5">
        <span className="text-[13px]">{label}</span>
        {hint && <span className="text-[11px] leading-4 text-dim">{hint}</span>}
      </div>
      <div className="flex min-w-0 flex-col gap-1.5">
        {children}
        {error && <p className="ui-reveal m-0 text-xs text-bad">{error}</p>}
      </div>
    </div>
  );
}

function RedactionTry({ settings, canEdit, ruleName }: { settings: RedactionSettings | null; canEdit: boolean; ruleName: (r: string) => string }) {
  const { t } = useTranslation('redaction');
  const { t: tc } = useTranslation('catalog');
  const [open, setOpen] = useState(false);
  const [text, setText] = useState(sampleText);
  const [result, setResult] = useState<{ ran: RedactionTryResult; text: string } | null>(null);
  const [view, setView] = useState<'marked' | 'output'>('marked');
  const [error, setError] = useState('');
  const [running, setRunning] = useState(false);
  const run = () => {
    setRunning(true);
    setError('');
    tryRedaction(settingsKey, settings ?? { builtin: true }, text).then(
      r => { setResult({ ran: r, text }); setRunning(false); },
      (e: Error) => { setError(e.message); setResult(null); setRunning(false); },
    );
  };
  const ran = result?.ran;
  return (
    <Panel
      title={<span className="inline-flex items-center gap-2"><FlaskConical size={14} aria-hidden className="text-accent-fg" />{tc('try.title')}</span>}
      actions={(
        <Button size="sm" variant="ghost" aria-expanded={open} onClick={() => setOpen(v => !v)}>
          <ChevronRight size={14} aria-hidden className={cx('motion-fast transition-transform', open && 'rotate-90')} />
          {tc('try.title')}
        </Button>
      )}
    >
      {open && (
        <TryPanel
          className="rounded-none border-0 bg-transparent p-4 [&>div:first-child]:hidden"
          running={running}
          onRun={canEdit ? run : () => setError(t('adminOnly'))}
          error={error}
          inputs={<Textarea value={text} onChange={e => setText(e.target.value)} rows={4} spellCheck={false} className="font-mono text-xs leading-5" aria-label={t('fields.text')} placeholder={t('try.placeholder')} />}
          result={ran && result && (
            <div className="flex flex-col gap-2.5">
              <div className="flex flex-wrap items-center gap-1.5">
                <span className="mr-1 text-[13px] font-medium">{t('try.count', { count: ran.count })}</span>
                {ran.hits.map(h => <span key={h.rule} className="rounded-md bg-accent-soft px-2 text-xs leading-6 text-accent-text">{ruleName(h.rule)} · {h.count}</span>)}
                <Segmented<'marked' | 'output'>
                  value={view}
                  onChange={setView}
                  label={t('try.view')}
                  className="ml-auto"
                  options={[{ value: 'marked', label: t('try.marked') }, { value: 'output', label: t('try.output') }]}
                />
              </div>
              <div className="rounded-lg border border-line bg-code-bg px-3 py-2">
                {view === 'marked'
                  ? <Marked text={result.text} spans={ran.spans} ruleName={ruleName} />
                  : <div className="max-h-48 overflow-auto whitespace-pre-wrap break-all font-mono text-[12px] leading-5 text-code-fg">{highlightPlaceholders(ran.output)}</div>}
              </div>
              <p className="m-0 text-[11px] text-dim">{t('try.private')}</p>
            </div>
          )}
        />
      )}
    </Panel>
  );
}

function highlightPlaceholders(output: string) {
  return output.split(/(\[REDACTED\])/).map((part, i) => (part === '[REDACTED]'
    ? <span key={i} className="rounded-[3px] bg-panel-2 px-0.5 text-accent-fg">{part}</span>
    : <span key={i}>{part}</span>));
}
