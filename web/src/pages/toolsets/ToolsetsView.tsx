import type { TFunction } from 'i18next';
import { AlertTriangle, ChevronRight, Lock, Plus } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { diffValues, fieldRule, issueAt, unclaimedIssues, useCatalogRestore, useFieldRules, type CatalogEntry, type FieldRule } from '../../lib/catalog';
import { Button, EmptyState, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Tooltip } from '../../ui';
import { AppendTags, EntryMenu, IssueList, SourceBadge, TryPanel, useCanEditCatalog, useEntrySave, useSavedToast, type FieldSpec } from '../../ui/catalog';
import { cx } from '../../ui/cx';
import { validGlob } from '../fusion/glob';
import { LabelPairs, labelsOf, pairsOf, type Pair } from '../fusion/parts';
import { SaveBar } from '../fusion/FusionView';
import { useAllEntries, useOnChange } from '../fusion/useEntries';
import { objectKinds, toolsetsDir, tryToolsets, useComponentFamilies, useInvestigationTools, useToolText, type InvestigationTool, type ToolsetRule, type ToolsetsTryResult } from './api';
import { Picker, type PickerOption } from './Picker';

type ListField = 'object_kinds' | 'has_labels' | 'rules' | 'families' | 'resident' | 'on_demand';
const matchFields: ListField[] = ['object_kinds', 'has_labels', 'rules', 'families'];
const path = (f: ListField) => (matchFields.includes(f) ? `match.${f}` : f);
const listOf = (rule: ToolsetRule | null | undefined, f: ListField): string[] =>
  (matchFields.includes(f) ? (rule?.match as Record<string, string[] | undefined> | undefined)?.[f] : (rule as Record<string, unknown> | null | undefined)?.[f] as string[] | undefined) ?? [];
const unique = (list: string[]) => [...new Set(list)];
const builtinRules = ['default', 'host_security', 'kubernetes'];

/** The investigation settings of the alerts module: which tools an investigation of an alert has from its first turn. */
export function ToolsetsView() {
  // SaveBar and the label editor speak `fusion`: loaded up front, so showing them later does not suspend the form.
  const { t } = useTranslation(['toolsets', 'fusion']);
  const all = useAllEntries<ToolsetRule>(toolsetsDir);
  const tools = useInvestigationTools();
  const families = useComponentFamilies();
  const rules = useFieldRules(toolsetsDir);
  const canEdit = useCanEditCatalog(toolsetsDir);
  const text = useToolText(tools.data);
  const [open, setOpen] = useState<string | null>(null);
  const [creating, setCreating] = useState(false);
  const [candidate, setCandidate] = useState<ToolsetRule | null>(null);

  const kindLabel = (k: string) => t(`kinds.${k}`, { defaultValue: k });
  const fields: FieldSpec[] = useMemo(() => [
    { path: 'id', hidden: true },
    { path: 'samples', hidden: true },
    { path: 'match.object_kinds', label: t('fields.object_kinds'), format: v => kindLabel(String(v)) },
    { path: 'match.has_labels', label: t('fields.has_labels') },
    { path: 'match.labels.*', label: ([k]) => t('fields.label', { name: k }) },
    { path: 'match.rules', label: t('fields.rules') },
    { path: 'match.families', label: t('fields.families') },
    { path: 'resident', label: t('fields.resident'), format: v => text.name(String(v)) },
    { path: 'on_demand', label: t('fields.on_demand'), format: v => text.name(String(v)) },
    // eslint-disable-next-line react-hooks/exhaustive-deps
  ], [t, tools.data]);

  if (all.error) {
    return <EmptyState tone="bad" icon={<AlertTriangle size={20} />} title={t('load.failed')} action={<Button size="sm" onClick={all.refetch}>{t('load.retry')}</Button>}>{all.error.message}</EmptyState>;
  }
  if (!all.data) {
    return <div role="status" aria-label={t('load.loading')} className="flex flex-col gap-3 p-5">{[0, 1, 2].map(i => <div key={i} className="ui-skeleton h-16 rounded-xl" />)}</div>;
  }
  const entries = [...all.data].sort((a, b) => order(a.key) - order(b.key) || a.key.localeCompare(b.key));
  const fallback = entries.find(e => e.key === 'default') ?? entries[0];
  const tryWith: ToolsetRule = candidate ?? { ...(fallback?.ui_value ?? {}), id: fallback?.key ?? 'default' };
  const shared = { fields, rules, canEdit, tools: tools.data, families, onCandidate: setCandidate };

  return (
    <div className="grid gap-4 md:gap-5 lg:grid-cols-[minmax(0,1fr)_380px] lg:items-start">
      <div className="flex min-w-0 flex-col gap-2.5">
        <div className="flex items-center gap-2">
          <h3 className="m-0 text-sm font-semibold">{t('title')}</h3>
          <span className="text-xs tabular-nums text-dim">{entries.length}</span>
          {canEdit && !creating && (
            <Button size="sm" variant="primary" className="ml-auto" onClick={() => { setCreating(true); setOpen(null); }}><Plus size={14} aria-hidden />{t('add')}</Button>
          )}
        </div>
        {creating && <RuleCard entry={null} open existing={entries.map(e => e.key)} onToggle={() => {}} onDone={id => { setCreating(false); setOpen(id ?? null); setCandidate(null); }} {...shared} />}
        {entries.map(entry => (
          <RuleCard key={entry.key} entry={entry} open={open === entry.key} existing={[]} onToggle={() => setOpen(o => (o === entry.key ? null : entry.key))} {...shared} />
        ))}
      </div>
      <ToolsetsTry candidate={tryWith} text={text} />
    </div>
  );
}

const order = (id: string) => (builtinRules.includes(id) ? builtinRules.indexOf(id) : 99);

function RuleCard({ entry, open, onToggle, onDone, existing, fields, rules, canEdit, tools, families, onCandidate }: {
  entry: CatalogEntry<ToolsetRule> | null;
  open: boolean;
  onToggle: () => void;
  /** For a new rule: saved (its id) or dropped. */
  onDone?: (id?: string) => void;
  existing: string[];
  fields: FieldSpec[];
  rules: FieldRule[] | undefined;
  canEdit: boolean;
  tools: InvestigationTool[] | undefined;
  families: string[];
  onCandidate: (rule: ToolsetRule | null) => void;
}) {
  const { t } = useTranslation('toolsets');
  const text = useToolText(tools);
  const below = entry?.below_value ?? null;
  const effective = entry?.effective ?? null;
  const savedAdded = useMemo(() => Object.fromEntries((['object_kinds', 'has_labels', 'rules', 'families', 'resident', 'on_demand'] as ListField[])
    .map(f => [f, listOf(effective, f).filter(w => !listOf(below, f).includes(w))])) as Record<ListField, string[]>, [effective, below]);
  const savedPairs = useMemo(() => pairsOf(effective?.match?.labels), [effective]);
  const [id, setId] = useState('');
  const [added, setAdded] = useState(savedAdded);
  const [pairs, setPairs] = useState<Pair[]>(savedPairs);
  const savedKey = JSON.stringify([savedAdded, savedPairs]);
  useOnChange(savedKey, () => { setAdded(savedAdded); setPairs(savedPairs); });
  const key = entry?.key ?? id.trim();
  const title = entry ? t(`rules.${entry.key}.title`, { defaultValue: entry.key }) : t('newRule');

  const belowLabels = below?.match?.labels ?? {};
  const full = (f: ListField) => unique([...listOf(below, f), ...added[f]]);
  const labels = labelsOf(pairs);
  // The form as it reads (for the change list), and the console's layer to save: only what differs from below.
  const after: ToolsetRule = {
    ...(effective ?? {}), id: key,
    match: { ...(effective?.match ?? {}), object_kinds: full('object_kinds'), has_labels: full('has_labels'), labels, rules: full('rules'), families: full('families') },
    resident: full('resident'), on_demand: full('on_demand'),
  };
  const uiLabels = Object.fromEntries(Object.entries(labels).filter(([k, v]) => belowLabels[k] !== v));
  const match = Object.fromEntries([
    ...matchFields.filter(f => added[f].length).map(f => [f, added[f]] as const),
    ...(Object.keys(uiLabels).length ? [['labels', uiLabels] as const] : []),
  ]);
  const value: ToolsetRule = {
    ...(entry?.ui_value?.samples ? { samples: entry.ui_value.samples } : {}),
    id: key,
    ...(Object.keys(match).length ? { match } : {}),
    ...(added.resident.length ? { resident: added.resident } : {}),
    ...(added.on_demand.length ? { on_demand: added.on_demand } : {}),
  };
  const normalize = (r: ToolsetRule | null) => {
    const m = r?.match ?? {};
    return { ...m, object_kinds: m.object_kinds ?? [], has_labels: m.has_labels ?? [], labels: m.labels ?? {}, rules: m.rules ?? [], families: m.families ?? [], resident: r?.resident ?? [], on_demand: r?.on_demand ?? [] };
  };
  const changes = diffValues(normalize(effective), normalize(after));
  const dirty = !entry || changes.length > 0;
  const saver = useEntrySave({ dir: toolsetsDir, fields, onSaved: () => onDone?.(key) });
  const savedToast = useSavedToast();
  const restore = useCatalogRestore(toolsetsDir, result => savedToast(result));
  // Nothing left of the console's layer: drop it instead of pinning an empty one.
  const empty = Object.keys(value).every(k => k === 'id' || k === 'samples');

  const valueKey = JSON.stringify(value);
  const lastSent = useRef<string | null>(null);
  useEffect(() => {
    const next = dirty && key ? value : null;
    const sig = JSON.stringify(next);
    const prev = lastSent.current;
    if (sig === prev) return;
    lastSent.current = sig;
    if (next || prev !== null) onCandidate(next);
  }, [valueKey, dirty]); // eslint-disable-line react-hooks/exhaustive-deps

  const lock = (f: ListField) => fieldRule(rules, path(f))?.note;
  const toolOptions = useMemo<PickerOption[]>(() => {
    const list = tools ?? [];
    const servers = unique(list.filter(x => x.source.startsWith('mcp:')).map(x => x.source));
    return [
      ...list.filter(x => !x.source.startsWith('mcp:')).map(x => ({ value: x.name, label: text.name(x.name), hint: text.brief(x.name), group: t(`picker.group.${x.source === 'skill' ? 'skill' : 'builtin'}`) })),
      { value: 'mcp:*', label: text.name('mcp:*'), hint: text.brief('mcp:*'), group: t('picker.group.mcp') },
      ...servers.map(s => ({ value: s, label: text.name(s), hint: text.brief(s), group: t('picker.group.mcp') })),
    ];
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [tools, t]);
  const tags = (f: ListField, props: Partial<Parameters<typeof AppendTags>[0]> = {}) => (
    <AppendTags aria-label={t(`fields.${f}`)} locked={listOf(below, f)} value={added[f]} onChange={v => setAdded(a => ({ ...a, [f]: v }))}
      lockNote={lock(f)} disabled={!canEdit} invalid={Boolean(issueAt(saver.issues, path(f)))} {...props} />
  );
  const toolTags = (f: 'resident' | 'on_demand') => tags(f, {
    label: w => text.name(w), chip: w => text.brief(w) || undefined,
    adder: canEdit ? <Picker label={t('picker.addTool')} options={toolOptions} taken={full(f)} onPick={w => setAdded(a => ({ ...a, [f]: [...a[f], w] }))} /> : <span />,
  });
  const summary = matchSummary(entry?.effective ?? after, t);
  const residentCount = full('resident').length;
  const onDemandCount = full('on_demand').length;
  const claimed = ['id', 'match', 'resident', 'on_demand'];

  return (
    <section className={cx('motion-base overflow-hidden rounded-xl border transition-colors', open ? 'border-line-strong bg-bg/50' : 'border-line bg-bg/30 hover:border-line-strong')}>
      <div className="flex items-center gap-2 px-3.5 py-3">
        <button type="button" onClick={onToggle} aria-expanded={open} className="flex min-w-0 flex-1 items-center gap-2.5 text-left outline-offset-2">
          <ChevronRight size={15} aria-hidden className={cx('motion-base shrink-0 text-dim transition-transform', open && 'rotate-90')} />
          <span className="flex min-w-0 flex-col gap-0.5">
            <span className="flex items-center gap-2">
              <span className="truncate text-[13.5px] font-semibold text-fg">{title}</span>
              {entry && dirty && <span className="size-1.5 rounded-full bg-accent" aria-label={t('unsavedDot')} />}
            </span>
            <span className="truncate text-xs text-dim">{summary}</span>
          </span>
        </button>
        <span className="hidden shrink-0 items-center gap-1.5 text-[11.5px] tabular-nums text-muted sm:flex">
          <span className="rounded bg-accent-soft/60 px-1.5 py-0.5 text-accent-text">{t('count.resident', { count: residentCount })}</span>
          <span className="rounded bg-panel-2 px-1.5 py-0.5">{t('count.on_demand', { count: onDemandCount })}</span>
        </span>
        {entry && <SourceBadge source={entry.source} />}
        {entry && <EntryMenu dir={toolsetsDir} entry={entry} title={title} fields={fields} />}
      </div>
      <div className={cx('motion-base grid transition-[grid-template-rows]', open ? 'grid-rows-[1fr]' : 'grid-rows-[0fr]')} inert={!open}>
        <div className="min-h-0 overflow-hidden">
          <div className="flex flex-col gap-4 border-t border-line px-4 pb-4 pt-3.5">
            {entry && builtinRules.includes(entry.key) && <p className="m-0 text-xs leading-5 text-dim">{t(`rules.${entry.key}.desc`)}</p>}
            {!entry && (
              <Row label={t('fields.id')} error={issueAt(saver.issues, 'id') ?? (id && (!/^[a-z0-9_-]+$/.test(id) ? t('idInvalid') : existing.includes(id) ? t('idTaken') : undefined))}>
                <Input value={id} onChange={e => setId(e.target.value)} placeholder="payment_db" spellCheck={false} className="max-w-xs font-mono text-xs" aria-label={t('fields.id')} autoFocus />
              </Row>
            )}
            <Group title={t('group.match')} hint={t('group.matchHint')} error={issueAt(saver.issues, 'match')}>
              <Row label={t('fields.object_kinds')} error={issueAt(saver.issues, 'match.object_kinds')}>
                <KindChips locked={listOf(below, 'object_kinds')} value={added.object_kinds} onChange={v => setAdded(a => ({ ...a, object_kinds: v }))} lockNote={lock('object_kinds')} disabled={!canEdit} />
              </Row>
              <Row label={t('fields.has_labels')} error={issueAt(saver.issues, 'match.has_labels')}>{tags('has_labels', { mono: true, placeholder: t('placeholder.has_labels'), accept: w => /^\S+$/.test(w) })}</Row>
              <Row label={t('fields.labels')} error={issueAt(saver.issues, 'match.labels')}>
                <LabelPairs value={pairs} onChange={setPairs} lockedKeys={Object.keys(belowLabels)} lockNote={fieldRule(rules, 'match.labels')?.note} disabled={!canEdit} compact />
              </Row>
              <Row label={t('fields.rules')} error={issueAt(saver.issues, 'match.rules')}>{tags('rules', { mono: true, placeholder: t('placeholder.rules'), accept: validGlob })}</Row>
              <Row label={t('fields.families')} error={issueAt(saver.issues, 'match.families')}>
                {tags('families', {
                  mono: true,
                  adder: canEdit ? <Picker label={t('picker.addFamily')} options={families.map(f => ({ value: f, label: f }))} taken={full('families')} empty={t('picker.noFamilies')}
                    onPick={w => setAdded(a => ({ ...a, families: [...a.families, w] }))} /> : <span />,
                })}
              </Row>
            </Group>
            <Group title={t('group.tools')}>
              <Row label={t('fields.resident')} hint={t('hint.resident')} error={issueAt(saver.issues, 'resident')}>{toolTags('resident')}</Row>
              <Row label={t('fields.on_demand')} hint={t('hint.on_demand')} error={issueAt(saver.issues, 'on_demand')}>{toolTags('on_demand')}</Row>
            </Group>
            <IssueList issues={unclaimedIssues(saver.issues, claimed)} />
            {entry ? (
              <SaveBar count={changes.length} canEdit={canEdit} saving={saver.saving}
                onDiscard={() => { setAdded(savedAdded); setPairs(savedPairs); saver.clearIssues(); }}
                onSave={() => (empty && entry.layers.ui
                  ? restore.mutate({ key, base_version: entry.version })
                  : saver.request({ key, value, base_version: entry.version, before: entry.effective, after }))} />
            ) : (
              <div className="flex justify-end gap-2">
                <Button size="sm" variant="ghost" onClick={() => { onCandidate(null); onDone?.(); }}>{t('cancel')}</Button>
                <Button size="sm" variant="primary" disabled={!canEdit || !/^[a-z0-9_-]+$/.test(key) || existing.includes(key) || saver.saving}
                  onClick={() => saver.request({ key, value, base_version: 0, before: null, after: value })}>{t('create')}</Button>
              </div>
            )}
          </div>
        </div>
      </div>
      {saver.dialog}
    </section>
  );
}

function matchSummary(rule: ToolsetRule, t: TFunction): string {
  const m = rule.match ?? {};
  const parts: string[] = [];
  const list = (xs: string[] | undefined, f: (x: string) => string = x => x) => {
    const shown = (xs ?? []).slice(0, 3).map(f).join('、');
    return (xs?.length ?? 0) > 3 ? t('summary.more', { list: shown, count: xs!.length }) : shown;
  };
  if (m.object_kinds?.length) parts.push(t('summary.kinds', { list: list(m.object_kinds, k => t(`kinds.${k}`, { defaultValue: k })) }));
  if (m.has_labels?.length) parts.push(t('summary.hasLabels', { list: list(m.has_labels) }));
  const pairs = Object.entries(m.labels ?? {});
  if (pairs.length) parts.push(t('summary.labels', { list: list(pairs.map(([k, v]) => `${k}=${v}`)) }));
  if (m.rules?.length) parts.push(t('summary.rules', { list: list(m.rules) }));
  if (m.families?.length) parts.push(t('summary.families', { list: list(m.families) }));
  return parts.length ? parts.join(t('summary.or')) : t('summary.all');
}

function Group({ title, hint, error, children }: { title: string; hint?: string; error?: string; children: React.ReactNode }) {
  return (
    <div className="flex flex-col gap-3">
      <div className="flex items-baseline gap-2">
        <span className="text-[11.5px] font-semibold uppercase tracking-wide text-muted">{title}</span>
        {hint && <span className="text-[11.5px] text-dim">{hint}</span>}
      </div>
      {error && <p className="ui-reveal m-0 text-xs text-bad">{error}</p>}
      <div className="flex flex-col gap-3">{children}</div>
    </div>
  );
}

function Row({ label, hint, error, children }: { label: string; hint?: string; error?: string; children: React.ReactNode }) {
  return (
    <div className="grid gap-1.5 md:grid-cols-[112px_minmax(0,1fr)] md:gap-3">
      <div className="flex flex-col pt-1.5">
        <span className="text-[13px] text-fg">{label}</span>
        {hint && <span className="text-[11px] leading-4 text-dim">{hint}</span>}
      </div>
      <div className="flex min-w-0 flex-col gap-1">
        {children}
        {error && <p className="ui-reveal m-0 text-xs text-bad">{error}</p>}
      </div>
    </div>
  );
}

/** The object kinds as chips: the ones from below stay pressed and locked. */
function KindChips({ locked, value, onChange, lockNote, disabled }: { locked: string[]; value: string[]; onChange: (v: string[]) => void; lockNote?: string; disabled?: boolean }) {
  const { t } = useTranslation('toolsets');
  return (
    <div role="group" aria-label={t('fields.object_kinds')} className="flex flex-wrap gap-1.5">
      {objectKinds.map(k => {
        const isLocked = locked.includes(k);
        const on = isLocked || value.includes(k);
        const chip = (
          <button key={k} type="button" aria-pressed={on} disabled={disabled || isLocked}
            onClick={() => onChange(value.includes(k) ? value.filter(x => x !== k) : [...value, k])}
            className={cx(
              'motion-fast inline-flex h-8 items-center gap-1.5 rounded-md border px-2.5 text-[13px] transition-[background-color,border-color,color,transform] active:scale-[0.97]',
              on ? 'border-accent bg-accent-soft font-medium text-accent-text' : 'border-line-strong bg-bg text-muted hover:border-dim hover:text-fg',
              isLocked && 'cursor-default border-accent/50 bg-accent-soft/50 active:scale-100',
              disabled && !isLocked && 'cursor-not-allowed opacity-60',
            )}>
            {isLocked && <Lock size={10} aria-hidden />}
            {t(`kinds.${k}`)}
          </button>
        );
        return isLocked ? <Tooltip key={k} content={lockNote ?? t('locked')}><span tabIndex={0} className="inline-flex">{chip}</span></Tooltip> : chip;
      })}
    </div>
  );
}

const anyKind = 'any';

function ToolsetsTry({ candidate, text }: { candidate: ToolsetRule; text: ReturnType<typeof useToolText> }) {
  const { t } = useTranslation('toolsets');
  const [kind, setKind] = useState<string>('pod');
  const [rule, setRule] = useState('KubePodCrashLooping');
  const [pairs, setPairs] = useState<Pair[]>([['namespace', 'shop'], ['pod', 'checkout-7d9f']]);
  const [result, setResult] = useState<ToolsetsTryResult | null>(null);
  const [error, setError] = useState('');
  const [running, setRunning] = useState(false);
  const seq = useRef(0);
  const run = () => {
    const n = ++seq.current;
    setRunning(true);
    setError('');
    tryToolsets(candidate, { ...(kind !== anyKind ? { object_kind: kind } : {}), labels: labelsOf(pairs), ...(rule.trim() ? { rule: rule.trim() } : {}) }).then(
      r => { if (n === seq.current) { setResult(r); setRunning(false); } },
      (e: Error) => { if (n === seq.current) { setError(e.message); setResult(null); setRunning(false); } },
    );
  };
  const candidateKey = JSON.stringify(candidate);
  useEffect(() => {
    if (!result) return;
    const timer = setTimeout(run, 350);
    return () => clearTimeout(timer);
  }, [candidateKey]); // eslint-disable-line react-hooks/exhaustive-deps

  return (
    <TryPanel
      className="lg:sticky lg:top-5"
      running={running}
      onRun={run}
      error={error}
      inputs={(
        <>
          <div className="grid grid-cols-2 gap-2">
            <label className="flex flex-col gap-1 text-xs text-muted">
              {t('try.kind')}
              <Select value={kind} onValueChange={setKind}>
                <SelectTrigger aria-label={t('try.kind')}><SelectValue /></SelectTrigger>
                <SelectContent>
                  <SelectItem value={anyKind}>{t('try.anyKind')}</SelectItem>
                  {objectKinds.map(k => <SelectItem key={k} value={k}>{t(`kinds.${k}`)}</SelectItem>)}
                </SelectContent>
              </Select>
            </label>
            <label className="flex flex-col gap-1 text-xs text-muted">
              {t('try.rule')}
              <Input value={rule} onChange={e => setRule(e.target.value)} spellCheck={false} className="font-mono text-xs" placeholder="HostDown" />
            </label>
          </div>
          <div className="flex flex-col gap-1 text-xs text-muted">
            {t('try.labels')}
            <LabelPairs value={pairs} onChange={setPairs} compact />
          </div>
        </>
      )}
      result={result && <ToolsetsResult result={result} text={text} />}
    />
  );
}

function ToolsetsResult({ result, text }: { result: ToolsetsTryResult; text: ReturnType<typeof useToolText> }) {
  const { t } = useTranslation('toolsets');
  const [showAll, setShowAll] = useState<{ resident?: boolean; onDemand?: boolean }>({});
  const ruleTitle = (id: string) => t(`rules.${id}.title`, { defaultValue: id });
  // What the rules made resident first; the tools resident by default follow, folded.
  const resident = [...result.resident].sort((a, b) => Number(b.by.length > 0) - Number(a.by.length > 0));
  const byRules = resident.filter(r => r.by.length).length;
  const residentShown = showAll.resident ? resident : resident.slice(0, Math.max(byRules, 8));
  const onDemand = showAll.onDemand ? result.on_demand : result.on_demand.slice(0, 10);
  return (
    <div className="flex flex-col gap-3 rounded-lg border border-line bg-panel/60 p-3">
      <div className="flex flex-col gap-1.5">
        <span className="text-[11.5px] text-dim">{t('try.matched')}</span>
        {result.matched.length === 0 && <span className="text-[13px] text-muted">{t('try.noMatch')}</span>}
        {result.matched.map((m, i) => (
          <div key={m.id} className="ui-reveal flex flex-wrap items-center gap-1.5" style={{ animationDelay: `${Math.min(i * 40, 80)}ms` }}>
            <span className="text-[13px] font-medium">{ruleTitle(m.id)}</span>
            {m.because.map((b, j) => (
              <span key={j} className="rounded bg-panel-2 px-1.5 font-mono text-[11px] leading-5 text-muted">{t(`because.${b.kind}`, { value: b.value })}</span>
            ))}
          </div>
        ))}
        {result.family && <span className="text-[11.5px] text-dim">{t('try.family', { family: result.family })}</span>}
      </div>
      <ToolList title={t('try.resident', { count: result.resident.length })} items={residentShown} text={text} tone="accent" by={by => (by.length ? t('try.residentBy', { rules: by.map(ruleTitle).join('、') }) : t('try.residentDefault'))}
        more={residentShown.length < resident.length ? () => setShowAll(s => ({ ...s, resident: true })) : undefined} moreCount={resident.length - residentShown.length} />
      <ToolList title={t('try.onDemand', { count: result.on_demand.length })} items={onDemand} text={text} by={by => t('try.onDemandBy', { rules: by.map(ruleTitle).join('、') })}
        more={onDemand.length < result.on_demand.length ? () => setShowAll(s => ({ ...s, onDemand: true })) : undefined} moreCount={result.on_demand.length - onDemand.length} />
      {!result.tools_known && <p className="m-0 text-[11.5px] text-dim">{t('try.toolsUnknown')}</p>}
    </div>
  );
}

function ToolList({ title, items, text, by, tone, more, moreCount }: {
  title: string; items: { name: string; by: string[] }[]; text: ReturnType<typeof useToolText>; by: (by: string[]) => string; tone?: 'accent'; more?: () => void; moreCount?: number;
}) {
  const { t } = useTranslation('toolsets');
  return (
    <div className="flex flex-col gap-1.5">
      <span className="text-[11.5px] text-dim">{title}</span>
      <div className="flex flex-wrap gap-1">
        {items.map(item => (
          <Tooltip key={item.name} content={<><span className="text-fg">{text.brief(item.name) || item.name}</span><br /><span className="text-muted">{by(item.by)}</span></>}>
            <span tabIndex={0} className={cx('ui-reveal inline-flex h-6 items-center rounded-md px-2 text-xs', tone === 'accent' && item.by.length ? 'bg-accent-soft text-accent-text' : tone === 'accent' ? 'bg-panel-2 text-fg' : 'bg-panel-2 text-muted')}>
              {text.name(item.name)}
            </span>
          </Tooltip>
        ))}
        {more && <Button size="sm" variant="ghost" onClick={more} className="text-xs text-accent-fg">{t('try.more', { count: moreCount })}</Button>}
      </div>
    </div>
  );
}
