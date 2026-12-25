import { AlertTriangle, Play, Plus, ShieldOff, Sparkles } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { issueAt, patchOver, unclaimedIssues, useCatalogBatch, type CatalogEntry } from '../../lib/catalog';
import { Button, Drawer, EmptyState, Field, Input, Switch, TagInput, toast, Tooltip } from '../../ui';
import { EntryMenu, IssueList, SourceBadge, TryPanel, useAppliedText, useCanEditCatalog, useEntrySave, type FieldSpec } from '../../ui/catalog';
import { cx } from '../../ui/cx';
import { LabelPairs, labelsOf, type Pair } from '../fusion/parts';
import { useAllEntries, useOnChange } from '../fusion/useEntries';
import { inhibitDir, tryInhibit, type InhibitEntry, type InhibitTryResult, type Matcher } from './api';
import { PolicyAiDrawer } from './PolicyAiDrawer';
import { normalizeInhibitCandidate } from './PolicySimulationCard';
import { MatcherChip, matcherIssue, MatcherRows, sameValue } from './parts';

type Entry = CatalogEntry<InhibitEntry>;
const validName = (s: string) => /^[\p{L}\p{N}_][\p{L}\p{N}_.-]{0,62}$/u.test(s);
const equalHints = ['host', 'instance', 'alertname', 'service', 'namespace', 'cluster'];

/** A rule as one sentence: when these fire, the alerts like these on the same host are held back. */
function Sentence({ rule, highlight }: { rule: Pick<InhibitEntry, 'source' | 'target' | 'equal'>; highlight?: { source?: boolean; target?: boolean } }) {
  const { t, i18n } = useTranslation('alertpolicy');
  const sep = i18n.language.startsWith('en') ? ', ' : '、';
  const chips = (list: Matcher[], on?: boolean) => (list.length === 0
    ? <span className="text-dim">{t('inhibit.anyAlert')}</span>
    : list.map((m, i) => <MatcherChip key={i} matcher={m} hit={on === undefined ? undefined : on} />));
  return (
    <span className="flex flex-wrap items-center gap-x-1.5 gap-y-1 text-[13px] leading-6 text-muted">
      <span>{t('inhibit.when')}</span>{chips(rule.source, highlight?.source)}<span>{t('inhibit.fires')}</span>
      <span>{t('inhibit.mutes')}</span>
      {rule.equal?.length ? <span>{t('inhibit.sameOn', { labels: rule.equal.join(sep) })}</span> : <span>{t('inhibit.anywhere')}</span>}
      {chips(rule.target, highlight?.target)}<span>{t('inhibit.alerts')}</span>
    </span>
  );
}

export function InhibitsView() {
  const { t, i18n } = useTranslation('alertpolicy');
  const sep = i18n.language.startsWith('en') ? ', ' : '、';
  const all = useAllEntries<InhibitEntry>(inhibitDir);
  const canEdit = useCanEditCatalog(inhibitDir);
  const applied = useAppliedText();
  const [editing, setEditing] = useState<{ key: string | null; seed?: InhibitEntry; nonce?: number } | null>(null);
  const [draft, setDraft] = useState<InhibitEntry | null>(null);
  const [result, setResult] = useState<InhibitTryResult | null>(null);
  const [aiState, setAiState] = useState<{ open: boolean; mode: 'ai' | 'simulate'; candidate?: Record<string, unknown> | null }>({ open: false, mode: 'ai' });
  const toggle = useCatalogBatch(inhibitDir, r => toast({ title: t('inhibit.toggled'), description: applied(r.apply_mode), tone: 'ok' }));
  const fields = useInhibitFields();

  if (all.error) return <EmptyState icon={<AlertTriangle size={20} />} tone="bad" title={t('load.failed')} action={<Button size="sm" onClick={all.refetch}>{t('load.retry')}</Button>}>{all.error.message}</EmptyState>;
  if (!all.data) return <div role="status" aria-label={t('load.loading')} className="flex flex-col gap-3">{[0, 1].map(i => <div key={i} className="ui-skeleton h-20 rounded-xl" />)}</div>;
  const entries = [...all.data].sort((a, b) => a.key.localeCompare(b.key));
  const verdict = new Map(result?.rules.map(r => [r.name, r]) ?? []);
  const setEnabled = (e: Entry, enabled: boolean) => {
    const value = patchOver(e.below_value as Record<string, unknown> | null, { ...(e.effective as InhibitEntry), name: e.key, enabled } as unknown as Record<string, unknown>, 'name');
    toggle.mutate({ items: [value ? { key: e.key, value } : { key: e.key, restore: true }], base_versions: { [e.key]: e.version } });
  };
  const candidate = draft ?? entries[0]?.effective ?? null;

  const applyAiCandidate = (raw: Record<string, unknown>) => {
    const normalized = normalizeInhibitCandidate(raw);
    const existing = entries.find(e => e.key === normalized.name);
    setEditing({ key: existing ? existing.key : null, seed: normalized, nonce: Date.now() });
  };

  return (
    <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_380px] lg:items-start">
      <div className="flex min-w-0 flex-col gap-3">
        <div className="flex flex-wrap items-center justify-end gap-2">
          <Button size="sm" variant="secondary" onClick={() => setAiState({ open: true, mode: 'ai', candidate: draft ? (draft as unknown as Record<string, unknown>) : null })}>
            <Sparkles size={14} aria-hidden className="text-accent-fg" />{t('ai.trigger')}
          </Button>
          <Tooltip content={t('readOnly')} disabled={canEdit}>
            <span tabIndex={canEdit ? -1 : 0} className="inline-flex rounded-lg [&>button:disabled]:pointer-events-none">
              <Button size="sm" variant="primary" disabled={!canEdit} onClick={() => setEditing({ key: null })}><Plus size={14} aria-hidden />{t('inhibit.new')}</Button>
            </span>
          </Tooltip>
        </div>
        <IssueList issues={toggle.issues} />
        {entries.length === 0 && (
          <EmptyState
            icon={<ShieldOff size={20} />}
            title={t('inhibit.empty')}
            action={canEdit ? <Button size="sm" variant="primary" onClick={() => setEditing({ key: null })}><Plus size={14} aria-hidden />{t('inhibit.new')}</Button> : undefined}
          />
        )}
        <ul className="m-0 flex list-none flex-col gap-2 p-0">
          {entries.map((e, i) => {
            const v = e.effective;
            if (!v) return null;
            const r = verdict.get(e.key);
            return (
              <li key={e.key} className={cx('ui-reveal motion-base group flex items-start gap-3 rounded-xl border bg-bg/50 px-3.5 py-3 transition-[border-color,opacity]',
                r?.inhibited ? 'border-accent shadow-[0_0_0_3px_var(--color-accent-soft)]' : 'border-line hover:border-line-strong', !v.enabled && 'opacity-70')} style={{ animationDelay: `${Math.min(i, 4) * 20}ms` }}>
                <span className={cx('mt-0.5 grid size-7 shrink-0 place-items-center rounded-lg', v.enabled ? 'bg-warn-soft text-warn' : 'bg-panel-2 text-dim')}><ShieldOff size={14} aria-hidden /></span>
                <button type="button" onClick={() => setEditing({ key: e.key })} className="flex min-w-0 flex-1 flex-col items-start gap-1 text-left outline-offset-4">
                  <span className="flex items-center gap-2"><span className="text-sm font-semibold">{e.key}</span><SourceBadge source={e.source} />
                    {r && <span className="ui-reveal text-xs text-muted">{t(r.inhibited ? 'inhibit.tryYes' : 'inhibit.tryNo')}</span>}</span>
                  <Sentence rule={v} highlight={r ? { source: r.source_matches, target: r.target_matches } : undefined} />
                  {r && r.equal_mismatch.length > 0 && <span className="text-xs text-warn">{t('inhibit.mismatch', { labels: r.equal_mismatch.join(sep) })}</span>}
                </button>
                <div className="flex shrink-0 items-center gap-1">
                  <Switch checked={v.enabled} disabled={!canEdit || toggle.isPending} onCheckedChange={on => setEnabled(e, on)} aria-label={t('inhibit.enabled')} />
                  <EntryMenu dir={inhibitDir} entry={e} title={e.key} fields={fields} />
                </div>
              </li>
            );
          })}
        </ul>
      </div>
      {candidate && <InhibitTry candidate={candidate} pending={draft != null} onResult={setResult} />}
      <InhibitEditor key={editing ? `${editing.key ?? 'new'}:${editing.nonce ?? 0}` : 'closed'} open={editing !== null} entry={editing?.key ? entries.find(e => e.key === editing.key) : undefined} seed={editing?.seed} entries={entries} canEdit={canEdit}
        onDraft={setDraft} onSimulateDraft={cand => setAiState({ open: true, mode: 'simulate', candidate: cand as unknown as Record<string, unknown> })}
        onClose={() => { setEditing(null); setDraft(null); }} />
      <PolicyAiDrawer
        open={aiState.open}
        onClose={() => setAiState(s => ({ ...s, open: false }))}
        kind="inhibit"
        initialMode={aiState.mode}
        initialCandidate={aiState.candidate}
        canDraft={canEdit}
        canApply={canEdit}
        onApply={applyAiCandidate}
      />
    </div>
  );
}

function useInhibitFields(): FieldSpec[] {
  const { t, i18n } = useTranslation('alertpolicy');
  const en = i18n.language.startsWith('en');
  const semi = en ? '; ' : '；';
  const sep = en ? ', ' : '、';
  const matchers = (v: unknown) => (Array.isArray(v) ? (v as Matcher[]).map(m => `${m.label} ${t(`op.${m.op}`)} ${m.value}`).join(semi) : '');
  return [
    { path: 'name', hidden: true },
    { path: 'samples', hidden: true },
    { path: 'source', label: t('inhibit.source'), format: matchers },
    { path: 'target', label: t('inhibit.target'), format: matchers },
    { path: 'equal', label: t('inhibit.equal'), format: v => (Array.isArray(v) ? v.join(sep) : String(v ?? '')) },
    { path: 'enabled', label: t('inhibit.enabled'), format: v => (v ? t('on') : t('off')) },
  ];
}

function InhibitEditor({ open, entry, seed, entries, canEdit, onDraft, onSimulateDraft, onClose }: {
  open: boolean;
  entry: Entry | undefined;
  seed?: InhibitEntry;
  entries: Entry[];
  canEdit: boolean;
  onDraft: (d: InhibitEntry | null) => void;
  onSimulateDraft: (d: InhibitEntry) => void;
  onClose: () => void;
}) {
  const { t } = useTranslation('alertpolicy');
  const fields = useInhibitFields();
  const isNew = !entry;
  const saved = entry?.effective ?? null;
  const initial = (): InhibitEntry => seed ?? saved ?? { name: '', source: [{ label: 'alertname', op: '=', value: '' }], target: [{ label: 'severity', op: '=~', value: 'warning|info' }], equal: ['host'], enabled: true };
  const [form, setForm] = useState<InhibitEntry>(initial);
  useOnChange(`${entry?.key}:${entry?.version}`, () => { if (!seed) setForm(initial()); });
  const saver = useEntrySave({ dir: inhibitDir, fields, title: t(isNew ? 'inhibit.createTitle' : 'inhibit.saveTitle'), onSaved: onClose });

  const clean = (list: Matcher[]) => list.filter(m => m.label.trim() !== '').map(m => ({ ...m, label: m.label.trim() }));
  const value: InhibitEntry = {
    name: form.name.trim(), source: clean(form.source), target: clean(form.target), enabled: form.enabled,
    ...(form.equal?.length ? { equal: form.equal } : {}), ...(saved?.samples ? { samples: saved.samples } : {}),
  };
  const nameTaken = isNew && entries.some(e => e.key === value.name);
  const nameBad = isNew && value.name !== '' && !validName(value.name);
  const bad = [...form.source, ...form.target].some(m => m.label.trim() !== '' && matcherIssue(m));
  const valid = value.name !== '' && !nameTaken && !nameBad && !bad && (value.source.length > 0 || value.target.length > 0);
  const dirty = !sameValue(value, saved);
  const key = JSON.stringify(value);
  useEffect(() => { onDraft(open && valid && dirty ? value : null); }, [key, open, valid, dirty]); // eslint-disable-line react-hooks/exhaustive-deps

  const save = () => {
    const layer = entry ? patchOver(entry.below_value as Record<string, unknown> | null, value as unknown as Record<string, unknown>, 'name') ?? { name: value.name } : value;
    saver.request({ key: value.name, value: layer, base_version: entry?.version ?? 0, before: saved, after: value });
  };

  return (
    <Drawer open={open} onClose={onClose} width="w-[min(560px,100vw)]" title={isNew ? t('inhibit.new') : entry!.key}
      meta={entry && <SourceBadge source={entry.source} />}
      footer={(
        <div className="flex w-full flex-wrap items-center justify-between gap-2">
          <Button size="sm" variant="ghost" disabled={!valid} onClick={() => onSimulateDraft(value)}>
            <Play size={13} aria-hidden />{t('ai.simulateDraft')}
          </Button>
          <div className="flex items-center gap-2">
            <Button variant="ghost" onClick={onClose}>{t('cancel')}</Button>
            <Tooltip content={t('readOnly')} disabled={canEdit}>
              <span tabIndex={canEdit ? -1 : 0} className="inline-flex rounded-lg [&>button:disabled]:pointer-events-none"><Button variant="primary" disabled={!canEdit || !valid || !dirty || saver.saving} onClick={save}>{isNew ? t('inhibit.create') : t('save')}</Button></span>
            </Tooltip>
          </div>
        </div>
      )}>
      <div className="flex flex-col gap-5 px-5 py-4">
        <div className="rounded-lg border border-line bg-panel/50 px-3 py-2.5"><Sentence rule={value} /></div>
        {isNew && (
          <Field label={t('inhibit.name')} error={nameTaken ? t('policy.nameTaken') : nameBad ? t('policy.nameInvalid') : issueAt(saver.issues, 'name')}>
            {c => <Input {...c} autoFocus value={form.name} spellCheck={false} disabled={!canEdit} placeholder={t('inhibit.namePlaceholder')} onChange={e => setForm(f => ({ ...f, name: e.target.value }))} />}
          </Field>
        )}
        <section className="flex flex-col gap-2">
          <h3 className="m-0 text-[13px] font-medium">{t('inhibit.source')}</h3>
          <MatcherRows value={form.source} onChange={source => setForm(f => ({ ...f, source }))} disabled={!canEdit} idPrefix="inhibit-source" />
        </section>
        <section className="flex flex-col gap-2">
          <h3 className="m-0 text-[13px] font-medium">{t('inhibit.target')}</h3>
          <MatcherRows value={form.target} onChange={target => setForm(f => ({ ...f, target }))} disabled={!canEdit} idPrefix="inhibit-target" />
        </section>
        <section className="flex flex-col gap-2">
          <h3 className="m-0 flex items-baseline gap-2 text-[13px] font-medium">{t('inhibit.equal')}<span className="text-xs font-normal text-dim">{t('inhibit.equalHint')}</span></h3>
          <TagInput value={form.equal ?? []} onChange={equal => setForm(f => ({ ...f, equal }))} disabled={!canEdit} mono aria-label={t('inhibit.equal')} placeholder={t('inhibit.equalPlaceholder')} />
          <div className="flex flex-wrap gap-1">
            {equalHints.filter(h => !(form.equal ?? []).includes(h)).map(h => (
              <button key={h} type="button" disabled={!canEdit} onClick={() => setForm(f => ({ ...f, equal: [...(f.equal ?? []), h] }))}
                className="motion-fast inline-flex h-[22px] items-center rounded border border-dashed border-line-strong px-1.5 font-mono text-[11px] text-muted transition-colors hover:border-accent hover:text-fg active:scale-[0.97]">+{h}</button>
            ))}
          </div>
        </section>
        <label className="flex items-center gap-3 rounded-lg border border-line bg-panel/40 px-3 py-2.5">
          <span className="flex-1 text-[13px] font-medium">{t('inhibit.enabled')}</span>
          <Switch checked={form.enabled} disabled={!canEdit} onCheckedChange={enabled => setForm(f => ({ ...f, enabled }))} aria-label={t('inhibit.enabled')} />
        </label>
        <IssueList issues={unclaimedIssues(saver.issues, ['name', 'source', 'target', 'equal'])} />
      </div>
      {saver.dialog}
    </Drawer>
  );
}

function InhibitTry({ candidate, pending, onResult }: { candidate: InhibitEntry; pending: boolean; onResult: (r: InhibitTryResult | null) => void }) {
  const { t, i18n } = useTranslation('alertpolicy');
  const sep = i18n.language.startsWith('en') ? ', ' : '、';
  const [source, setSource] = useState<Pair[]>([['alertname', 'HostDown'], ['host', 'web-01']]);
  const [target, setTarget] = useState<Pair[]>([['alertname', 'HighLatency'], ['severity', 'warning'], ['host', 'web-01']]);
  const [result, setResult] = useState<InhibitTryResult | null>(null);
  const [error, setError] = useState('');
  const [running, setRunning] = useState(false);
  const seq = useRef(0);
  const run = () => {
    const s = labelsOf(source);
    const tg = labelsOf(target);
    if (!Object.keys(s).length || !Object.keys(tg).length) { setError(t('try.labelsRequired')); return; }
    const n = ++seq.current;
    setRunning(true);
    setError('');
    tryInhibit(candidate, { source: s, target: tg }).then(
      r => { if (n === seq.current) { setResult(r); onResult(r); setRunning(false); } },
      (e: Error) => { if (n === seq.current) { setError(e.message); setResult(null); onResult(null); setRunning(false); } },
    );
  };
  const key = JSON.stringify(candidate);
  useEffect(() => { if (!result) return; const timer = setTimeout(run, 350); return () => clearTimeout(timer); }, [key]); // eslint-disable-line react-hooks/exhaustive-deps
  const inhibited = useMemo(() => result?.rules.filter(r => r.inhibited && r.enabled) ?? [], [result]);
  return (
    <TryPanel className="lg:sticky lg:top-5" running={running} onRun={run} error={error}
      inputs={(
        <div className="flex flex-col gap-3">
          <div className="flex flex-col gap-1.5"><span className="text-xs text-dim">{t('inhibit.trySource')}</span><LabelPairs value={source} onChange={setSource} compact /></div>
          <div className="flex flex-col gap-1.5"><span className="text-xs text-dim">{t('inhibit.tryTarget')}</span><LabelPairs value={target} onChange={setTarget} compact /></div>
          {pending && <p className="m-0 text-[11.5px] text-dim">{t('try.unsavedHint')}</p>}
        </div>
      )}
      result={result && (
        <div key={inhibited.length} className="ui-reveal flex items-center gap-2 rounded-lg border border-line bg-panel/60 p-3 text-[13px]">
          <span className={cx('size-2 rounded-full', inhibited.length ? 'bg-warn' : 'bg-ok')} aria-hidden />
          {inhibited.length ? t('inhibit.tryResultYes', { rules: inhibited.map(r => r.name).join(sep) }) : t('inhibit.tryResultNo')}
        </div>
      )} />
  );
}
