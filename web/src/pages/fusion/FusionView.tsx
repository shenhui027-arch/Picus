import { AlertTriangle, GitMerge, Network, Split } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { fieldRule, useCatalogBatch, useFieldRules, type CatalogEntry, type FieldChange } from '../../lib/catalog';
import { Button, EmptyState, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, StatusDot, toast, ToggleChips, Tooltip } from '../../ui';
import { AppendTags, EntryMenu, IssueList, SaveDialog, SourceBadge, TryPanel, useAppliedText, useCanEditCatalog, type FieldSpec } from '../../ui/catalog';
import { cx } from '../../ui/cx';
import type { Incident } from '../incidents/api';
import { reasonText } from '../incidents/group';
import { incidentTitle } from '../incidents/parts';
import { fusionDir, fusionLists, homeEntry, sideOf, tryFusion, useRecentIncidents, type FusionEntry, type FusionList, type FusionSide, type FusionTryResult } from './api';
import { globMatch, validGlob } from './glob';
import { LabelPairs, labelsOf, pairsOf, ScoreMeter, type Pair } from './parts';
import { useAllEntries, useOnChange } from './useEntries';

type Added = Record<FusionList, string[]>;
const none: Added = { host_rules: [], peer_labels: [], shared_labels: [] };
const unique = (list: string[]) => [...new Set(list)];

/** Labels that never name a group or a neighbourhood: they are offered as suggestions to nobody. */
const notSuggested = new Set(['alertname', 'severity', 'summary', 'description', 'source', 'prometheus', 'alertgroup']);

/**
 * How alerts are strung into fault groups, in the alerts module: which rule names are faults of the
 * host itself, and which labels name a group of peers or only a neighbourhood. The lists only grow:
 * what the server files have is locked. A try scores two alerts under the rules on screen.
 */
export function FusionView() {
  const { t } = useTranslation('fusion');
  const all = useAllEntries<FusionEntry>(fusionDir);
  const rules = useFieldRules(fusionDir);
  const canEdit = useCanEditCatalog(fusionDir);
  const recent = useRecentIncidents();
  const tc = useTranslation('catalog').t;
  const applied = useAppliedText();
  const [added, setAdded] = useState<Added>(none);
  const [confirming, setConfirming] = useState(false);

  const entries = all.data;
  const home = (list: FusionList) => entries?.find(e => e.key === homeEntry[list]);
  const saved = useMemo<Added>(() => {
    const out = { ...none };
    for (const list of fusionLists) {
      const entry = entries?.find(e => e.key === homeEntry[list]);
      const below = entry?.below_value?.[list] ?? [];
      out[list] = (entry?.ui_value?.[list] ?? []).filter(w => !below.includes(w));
    }
    return out;
  }, [entries]);
  // What the layers below hold, and which other entry an element comes from.
  const locked = useMemo(() => {
    const out: Record<FusionList, { words: string[]; from: Map<string, string> }> = {
      host_rules: { words: [], from: new Map() }, peer_labels: { words: [], from: new Map() }, shared_labels: { words: [], from: new Map() },
    };
    for (const list of fusionLists) {
      for (const entry of entries ?? []) {
        const words = entry.key === homeEntry[list] ? entry.below_value?.[list] ?? [] : entry.effective?.[list] ?? [];
        for (const w of words) {
          if (out[list].from.has(w)) continue;
          out[list].from.set(w, entry.key);
          out[list].words.push(w);
        }
      }
    }
    return out;
  }, [entries]);
  const savedKey = JSON.stringify(saved);
  useOnChange(savedKey, () => setAdded(saved));

  const dirty = fusionLists.filter(list => JSON.stringify([...added[list]].sort()) !== JSON.stringify([...saved[list]].sort()));
  const changes: FieldChange[] = dirty.flatMap(list => [
    ...added[list].filter(w => !saved[list].includes(w)).map(w => ({ path: list, kind: 'added' as const, item: true, after: w })),
    ...saved[list].filter(w => !added[list].includes(w)).map(w => ({ path: list, kind: 'removed' as const, item: true, before: w })),
  ]);
  const fields: FieldSpec[] = [
    { path: 'name', hidden: true },
    { path: 'samples', hidden: true },
    ...fusionLists.map(list => ({ path: list, label: t(`fields.${list}`) })),
  ];

  const batch = useCatalogBatch(fusionDir, result => {
    setConfirming(false);
    toast({ title: tc('saved'), description: result.warnings[0]?.message ?? applied(result.apply_mode), tone: result.warnings.length ? 'warn' : 'ok' });
  });
  const save = (note: string) => {
    const homes = unique(dirty.map(list => homeEntry[list]));
    type Item = { key: string; value: unknown } | { key: string; restore: true };
    const items = homes.flatMap((key): Item[] => {
      const entry = entries!.find(e => e.key === key)!;
      const value: Record<string, unknown> = { ...entry.ui_value, name: key };
      for (const list of fusionLists) if (homeEntry[list] === key) value[list] = added[list];
      for (const list of fusionLists) if (Array.isArray(value[list]) && (value[list] as string[]).length === 0) delete value[list];
      const hasList = fusionLists.some(list => value[list]);
      if (hasList) return [{ key, value }];
      return entry.layers.ui ? [{ key, restore: true }] : [];
    });
    batch.mutate({ items, note, base_versions: Object.fromEntries(homes.map(key => [key, entries!.find(e => e.key === key)!.version])) });
  };

  // The candidate a try runs with: everything added on screen, as one entry over the saved ones.
  const candidate: FusionEntry = {
    name: homeEntry.shared_labels,
    ...(added.host_rules.length ? { host_rules: added.host_rules } : {}),
    ...(added.peer_labels.length ? { peer_labels: added.peer_labels } : {}),
    shared_labels: unique([...(home('shared_labels')?.below_value?.shared_labels ?? []), ...added.shared_labels]),
  };

  if (all.error) {
    return <EmptyState icon={<AlertTriangle size={20} />} tone="bad" title={t('load.failed')} action={<Button size="sm" onClick={all.refetch}>{t('load.retry')}</Button>}>{all.error.message}</EmptyState>;
  }
  if (!entries) {
    return <div role="status" aria-label={t('load.loading')} className="flex flex-col gap-4">{[0, 1, 2].map(i => <div key={i} className="ui-skeleton h-24 rounded-xl" />)}</div>;
  }

  const incidents = recent.data ?? [];
  const section = (list: FusionList) => (
    <ListSection key={list} list={list} entry={home(list)} fields={fields} locked={locked[list]} value={added[list]} canEdit={canEdit}
      lockNote={fieldRule(rules, list)?.note} onChange={value => setAdded(a => ({ ...a, [list]: value }))} incidents={incidents}
      taken={fusionLists.filter(l => l !== list).flatMap(l => [...locked[l].words, ...added[l]])} />
  );

  return (
    <div className="grid gap-4 lg:grid-cols-[minmax(0,1fr)_380px] lg:items-start">
      <div className="flex min-w-0 flex-col gap-4">
        {section('host_rules')}
        {section('peer_labels')}
        {section('shared_labels')}
        <IssueList issues={batch.issues} />
        <SaveBar count={changes.length} canEdit={canEdit} onDiscard={() => { setAdded(saved); batch.reset(); }} onSave={() => { batch.reset(); setConfirming(true); }} />
      </div>
      <FusionTry candidate={candidate} incidents={incidents} recentPending={recent.isPending} pending={changes.length > 0} />
      <SaveDialog open={confirming} onOpenChange={setConfirming} title={t('saveTitle')} changes={changes} fields={fields} pending={batch.isPending}
        error={batch.error && !batch.issues.length ? batch.error.message : undefined} onConfirm={save} />
    </div>
  );
}

/** The bar under the lists while something is unsaved. */
export function SaveBar({ count, canEdit, onDiscard, onSave, saving, readOnly }: { count: number; canEdit: boolean; onDiscard: () => void; onSave: () => void; saving?: boolean; readOnly?: string }) {
  const { t } = useTranslation('fusion');
  return (
    <div className={cx('motion-base grid transition-[grid-template-rows,opacity]', count > 0 ? 'grid-rows-[1fr] opacity-100' : 'pointer-events-none grid-rows-[0fr] opacity-0')} aria-hidden={count === 0}>
      <div className="overflow-hidden">
        <div className="flex items-center gap-2 rounded-xl border border-accent/40 bg-accent-soft/40 px-3.5 py-2.5">
          <StatusDot tone="accent" pulse size="xs" />
          <span className="text-[13px] text-fg">{t('unsaved', { count })}</span>
          <span className="ml-auto flex gap-2">
            <Button size="sm" variant="ghost" onClick={onDiscard} tabIndex={count ? 0 : -1}>{t('discard')}</Button>
            <Tooltip content={readOnly ?? t('readOnly')} disabled={canEdit}>
              <span tabIndex={canEdit ? -1 : 0} className="inline-flex rounded-lg [&>button:disabled]:pointer-events-none"><Button size="sm" variant="primary" disabled={!canEdit || saving} onClick={onSave} tabIndex={count ? 0 : -1}>{t('save')}</Button></span>
            </Tooltip>
          </span>
        </div>
      </div>
    </div>
  );
}

function ListSection({ list, entry, fields, locked, value, onChange, lockNote, canEdit, incidents, taken }: {
  list: FusionList;
  entry: CatalogEntry<FusionEntry> | undefined;
  fields: FieldSpec[];
  locked: { words: string[]; from: Map<string, string> };
  value: string[];
  onChange: (value: string[]) => void;
  lockNote?: string;
  canEdit: boolean;
  incidents: Incident[];
  /** Labels the other list already has: not suggested here. */
  taken: string[];
}) {
  const { t } = useTranslation('fusion');
  const [hover, setHover] = useState<string | null>(null);
  const [draft, setDraft] = useState('');
  const [hoverExample, setHoverExample] = useState<string | null>(null);
  const isRules = list === 'host_rules';
  const words = [...locked.words, ...value];
  const title = t(`sections.${list}.title`);
  const fromNote = (w: string) => {
    const from = locked.from.get(w);
    return from && entry && from !== entry.key ? t('fromEntry', { name: from }) : undefined;
  };

  // Rule names to show the patterns against: recent alerts first, then the catalog's own samples.
  const examples = useMemo(() => {
    if (!isRules) return [];
    const names = incidents.map(i => i.rule || i.labels?.alertname || '').filter(Boolean);
    const samples = (entry?.effective?.samples ?? []).map(s => s.rule ?? '').filter(Boolean);
    return unique([...names, ...samples]).slice(0, 24);
  }, [isRules, incidents, entry]);
  const preview = hover ? [hover] : draft.trim() && validGlob(draft.trim()) ? [draft.trim()] : words;
  const hits = examples.filter(name => preview.some(p => globMatch(p, name)));

  // Label names seen on recent alerts and in neither list yet, the most frequent first.
  const suggestions = useMemo(() => {
    if (isRules) return [];
    const count = new Map<string, number>();
    for (const i of incidents) for (const k of Object.keys(i.labels ?? {})) if (!notSuggested.has(k)) count.set(k, (count.get(k) ?? 0) + 1);
    return [...count.entries()].sort((a, b) => b[1] - a[1]).map(([k]) => k);
  }, [isRules, incidents]);
  const offered = suggestions.filter(k => !words.includes(k) && !taken.includes(k)).slice(0, 8);

  return (
    <section aria-label={title} className="flex flex-col gap-3 rounded-xl border border-line bg-bg/40 p-3.5 md:p-4">
      <header className="flex items-start gap-2">
        <div className="flex min-w-0 flex-1 flex-col gap-0.5">
          <div className="flex items-center gap-2">
            <h3 className="m-0 text-sm font-semibold text-fg">{title}</h3>
            <span className="text-xs tabular-nums text-dim">{words.length}</span>
            {entry && <SourceBadge source={entry.source} />}
          </div>
          <p className="m-0 text-xs leading-5 text-dim">{t(`sections.${list}.hint`)}</p>
        </div>
        {entry && <EntryMenu dir={fusionDir} entry={entry} title={title} fields={fields} />}
      </header>
      <AppendTags
        aria-label={title} locked={locked.words} value={value} onChange={onChange} lockNote={lockNote} disabled={!canEdit} mono
        placeholder={t(`placeholder.${list}`)} accept={isRules ? validGlob : w => /^\S+$/.test(w)}
        chip={w => fromNote(w)} onHover={setHover} onDraft={setDraft}
        highlight={isRules && hoverExample ? w => globMatch(w, hoverExample) === true : undefined}
      />
      {isRules && draft.trim() && !validGlob(draft.trim()) && <p className="ui-reveal m-0 text-xs text-bad">{t('invalidGlob')}</p>}
      {isRules && (
        <div className="flex flex-col gap-1.5">
          <div className="flex items-center gap-2 text-[11.5px] text-dim">
            <span>{t('examples.title')}</span>
            {examples.length > 0 && (
              <span key={preview.join('|')} className="ui-reveal tabular-nums">
                {hover || (draft.trim() && validGlob(draft.trim()))
                  ? t('examples.pattern', { pattern: preview[0], count: hits.length })
                  : t('examples.hits', { hits: hits.length, total: examples.length })}
              </span>
            )}
          </div>
          {examples.length === 0 && <p className="m-0 text-xs text-dim">{t('examples.empty')}</p>}
          <div className="flex flex-wrap gap-1">
            {examples.map(name => {
              const hit = hits.includes(name);
              return (
                <span key={name} onMouseEnter={() => setHoverExample(name)} onMouseLeave={() => setHoverExample(null)}
                  className={cx('motion-base inline-flex h-[22px] items-center rounded px-1.5 font-mono text-[11px] transition-[background-color,color,opacity]',
                    hit ? 'bg-accent-soft text-accent-text' : 'bg-panel-2/50 text-dim')}>
                  {name}
                </span>
              );
            })}
          </div>
        </div>
      )}
      {!isRules && offered.length > 0 && canEdit && (
        <div className="flex flex-wrap items-center gap-1">
          <span className="mr-1 text-[11.5px] text-dim">{t('suggest')}</span>
          {offered.map(k => (
            <button key={k} type="button" onClick={() => onChange([...value, k])}
              className="motion-fast inline-flex h-[22px] items-center gap-0.5 rounded border border-dashed border-line-strong px-1.5 font-mono text-[11px] text-muted transition-colors hover:border-accent hover:text-fg active:scale-[0.97]">
              +{k}
            </button>
          ))}
        </div>
      )}
    </section>
  );
}

type SideState = { mode: 'recent' | 'manual'; incident: number | null; pairs: Pair[] };

const emptySide = (incident: number | null): SideState => ({ mode: incident ? 'recent' : 'manual', incident, pairs: incident ? [] : [['', '']] });

function FusionTry({ candidate, incidents, recentPending, pending }: { candidate: FusionEntry; incidents: Incident[]; recentPending: boolean; pending: boolean }) {
  const { t } = useTranslation(['fusion', 'incidents']);
  const [sides, setSides] = useState<[SideState, SideState] | null>(null);
  const [result, setResult] = useState<FusionTryResult | null>(null);
  const [error, setError] = useState('');
  const [running, setRunning] = useState(false);
  const seq = useRef(0);

  // Two recent alerts to start with, once they arrive; hand-typed labels when there are none.
  useEffect(() => {
    if (sides || recentPending) return;
    setSides([emptySide(incidents[0]?.id ?? null), emptySide(incidents[1]?.id ?? null)]);
  }, [incidents, recentPending, sides]);

  const sideInput = (s: SideState): FusionSide | null => {
    if (s.mode === 'recent') {
      const inc = incidents.find(i => i.id === s.incident);
      return inc ? sideOf(inc) : null;
    }
    const labels = labelsOf(s.pairs);
    return Object.keys(labels).length ? { labels } : null;
  };
  const run = () => {
    if (!sides) return;
    const [a, b] = sides.map(sideInput);
    if (!a || !b) { setError(t('try.labelsRequired')); setResult(null); return; }
    const n = ++seq.current;
    setRunning(true);
    setError('');
    tryFusion(candidate, { a, b }).then(
      r => { if (n === seq.current) { setResult(r); setRunning(false); } },
      (e: Error) => { if (n === seq.current) { setError(e.message); setResult(null); setRunning(false); } },
    );
  };
  // A result follows the rules on screen.
  const candidateKey = JSON.stringify(candidate);
  useEffect(() => {
    if (!result) return;
    const timer = setTimeout(run, 350);
    return () => clearTimeout(timer);
  }, [candidateKey]); // eslint-disable-line react-hooks/exhaustive-deps

  const set = (i: 0 | 1, next: Partial<SideState>) => setSides(s => (s ? (s.map((x, n) => (n === i ? { ...x, ...next } : x)) as [SideState, SideState]) : s));

  return (
    <TryPanel
      className="lg:sticky lg:top-5"
      running={running}
      onRun={run}
      error={error}
      inputs={sides && (
        <div className="flex flex-col gap-3">
          {([0, 1] as const).map(i => (
            <SideInput key={i} label={t(i === 0 ? 'try.a' : 'try.b')} side={sides[i]} incidents={incidents} onChange={next => set(i, next)} />
          ))}
          {pending && <p className="m-0 text-[11.5px] text-dim">{t('try.unsavedHint')}</p>}
        </div>
      )}
      result={result && <TryResult result={result} />}
    />
  );
}

function SideInput({ label, side, incidents, onChange }: { label: string; side: SideState; incidents: Incident[]; onChange: (next: Partial<SideState>) => void }) {
  const { t } = useTranslation(['fusion', 'incidents']);
  return (
    <div className="flex flex-col gap-2 rounded-lg border border-line bg-panel/60 p-3">
      <div className="flex items-center gap-2">
        <span className="grid size-5 place-items-center rounded bg-panel-2 text-[11px] font-semibold text-muted">{label.slice(-1)}</span>
        <span className="text-[13px] font-medium">{label}</span>
        <ToggleChips single className="ml-auto" aria-label={label} value={[side.mode]}
          options={[{ value: 'recent', label: t('try.recent') }, { value: 'manual', label: t('try.manual') }]}
          onChange={([mode]) => onChange({ mode, pairs: mode === 'manual' && side.pairs.length === 0 ? (pairsFromIncident(incidents, side.incident)) : side.pairs })} />
      </div>
      {side.mode === 'recent' ? (
        incidents.length === 0 ? <p className="m-0 text-xs text-dim">{t('try.noRecent')}</p> : (
          <Select value={side.incident ? String(side.incident) : undefined} onValueChange={v => onChange({ incident: Number(v) })}>
            <SelectTrigger aria-label={t('try.pick')}><SelectValue placeholder={t('try.pick')} /></SelectTrigger>
            <SelectContent>
              {incidents.map(i => (
                <SelectItem key={i.id} value={String(i.id)}>
                  <span className="truncate">{incidentTitle(i, t)}</span>
                  {i.object && <span className="ml-1.5 font-mono text-[11px] text-dim">{i.object}</span>}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        )
      ) : (
        <LabelPairs value={side.pairs} onChange={pairs => onChange({ pairs })} compact />
      )}
    </div>
  );
}

function pairsFromIncident(incidents: Incident[], id: number | null): Pair[] {
  const pairs = pairsOf(incidents.find(i => i.id === id)?.labels);
  return pairs.length ? pairs : [['', '']];
}

function TryResult({ result }: { result: FusionTryResult }) {
  const { t } = useTranslation(['fusion', 'incidents']);
  const ti = useTranslation('incidents').t;
  const main = result.reasons;
  return (
    <div className="flex flex-col gap-3 rounded-lg border border-line bg-panel/60 p-3">
      <div key={String(result.grouped)} className="ui-reveal flex items-center gap-2">
        <span className={cx('grid size-7 place-items-center rounded-lg', result.grouped ? 'bg-accent-soft text-accent-fg' : 'bg-panel-2 text-muted')}>
          {result.grouped ? <GitMerge size={15} aria-hidden /> : <Split size={15} aria-hidden />}
        </span>
        <span className="text-sm font-semibold">{t(result.grouped ? 'try.grouped' : 'try.separate')}</span>
      </div>
      <ScoreMeter score={result.score} threshold={result.threshold} grouped={result.grouped} />
      <div className="flex flex-col gap-1">
        <span className="text-[11.5px] text-dim">{t('try.reasons')}</span>
        {main.length === 0 && <span className="text-[13px] text-muted">{t('try.noReason')}</span>}
        <ul className="m-0 flex list-none flex-col gap-1 p-0">
          {main.map((r, i) => (
            <li key={i} className={cx('ui-reveal flex items-start gap-2 text-[13px] leading-5', (r.code === 'topology_unknown' || r.params?.weak) ? 'text-muted' : 'text-fg')} style={{ animationDelay: `${Math.min(i, 4) * 20}ms` }}>
              <span className="mt-2 size-1 shrink-0 rounded-full bg-dim" aria-hidden />{reasonText(r, ti)}
            </li>
          ))}
        </ul>
      </div>
      <div className="flex flex-wrap gap-1.5">
        {(['a', 'b'] as const).map(k => result[k].host_rule && (
          <span key={k} className="inline-flex h-6 items-center gap-1 rounded-md bg-warn-soft px-2 text-xs text-warn">{t(`try.${k}`)} · {t('try.hostRule')}</span>
        ))}
      </div>
      {result.topology !== 'used' && (
        <p className="m-0 flex items-center gap-1.5 text-[11.5px] text-dim"><Network size={12} aria-hidden />{t(`try.topology.${result.topology}`)}</p>
      )}
    </div>
  );
}
