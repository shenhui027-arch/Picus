import { AlertTriangle, ArrowDown, ArrowUp, BellOff, Clock3, CornerDownRight, Forward, Play, Plus, Repeat2, Sparkles } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { issueAt, patchOver, unclaimedIssues, useCatalogBatch, useCatalogEntries, type CatalogEntry } from '../../lib/catalog';
import { Button, Drawer, EmptyState, Expand, Field, IconButton, InfoTip, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Switch, TagInput, toast, ToggleChips, Tooltip } from '../../ui';
import { EntryMenu, IssueList, SourceBadge, TryPanel, useAppliedText, useCanEditCatalog, useEntrySave, type FieldSpec } from '../../ui/catalog';
import { cx } from '../../ui/cx';
import { incidentTitle } from '../incidents/parts';
import { useRecentIncidents } from '../fusion/api';
import { LabelPairs, labelsOf, pairsOf, type Pair } from '../fusion/parts';
import { useAllEntries, useOnChange } from '../fusion/useEntries';
import { intervalDir, policyDir, rootPolicy, tryPolicies, useChannelNames, type ChannelList, type Matcher, type PolicyEntry, type PolicyTryResult } from './api';
import { AlertmanagerBar } from './AlertmanagerBar';
import { PolicyAiDrawer } from './PolicyAiDrawer';
import { normalizePolicyCandidate } from './PolicySimulationCard';
import { ChannelChips, ChannelPicker, DurationInput, MatcherChip, matcherHolds, matcherIssue, MatcherRows, useDurationText, type ChannelMode } from './parts';

type Entry = CatalogEntry<PolicyEntry>;
const byOrder = (a: Entry, b: Entry) => (a.effective?.order ?? 0) - (b.effective?.order ?? 0) || a.key.localeCompare(b.key);
const validName = (s: string) => /^[\p{L}\p{N}_][\p{L}\p{N}_.-]{0,62}$/u.test(s);

/** What a node ends up with after inheritance, for the cards and the editor's "as above" hints. */
interface Resolved {
  channels: string[];
  repeat: string;
  inheritedChannels: boolean;
  inheritedRepeat: boolean;
}

function resolveTree(entries: Entry[]) {
  const children = new Map<string, Entry[]>();
  for (const e of entries) {
    if (e.key === rootPolicy) continue;
    const parent = e.effective?.parent ?? rootPolicy;
    children.set(parent, [...(children.get(parent) ?? []), e]);
  }
  for (const list of children.values()) list.sort(byOrder);
  const resolved = new Map<string, Resolved>();
  const walk = (e: Entry, above: Resolved) => {
    const v = e.effective ?? { name: e.key };
    const own: Resolved = {
      channels: v.channels ?? above.channels,
      repeat: v.repeat_interval || above.repeat,
      inheritedChannels: v.channels == null,
      inheritedRepeat: !v.repeat_interval,
    };
    resolved.set(e.key, own);
    for (const c of children.get(e.key) ?? []) walk(c, own);
  };
  const root = entries.find(e => e.key === rootPolicy);
  // Without a repeat interval anywhere above, Picus tells a channel once per alert cycle.
  if (root) walk(root, { channels: ['*'], repeat: '', inheritedChannels: false, inheritedRepeat: false });
  return { children, resolved, root };
}

/** The notification policies as a tree of cards, the way Alertmanager walks them; a try lights up where a set of labels lands. */
export function PoliciesView() {
  const { t } = useTranslation('alertpolicy');
  const all = useAllEntries<PolicyEntry>(policyDir);
  const channels = useChannelNames();
  const intervals = useCatalogEntries(intervalDir);
  const canEdit = useCanEditCatalog(policyDir);
  const applied = useAppliedText();
  const [editing, setEditing] = useState<{ key: string | null; parent: string; seed?: PolicyEntry; nonce?: number } | null>(null);
  const [draft, setDraft] = useState<PolicyEntry | null>(null);
  const [hits, setHits] = useState<PolicyTryResult | null>(null);
  const [aiState, setAiState] = useState<{ open: boolean; mode: 'ai' | 'simulate'; candidate?: Record<string, unknown> | null }>({ open: false, mode: 'ai' });
  const reorder = useCatalogBatch(policyDir, result => toast({ title: t('policy.reordered'), description: applied(result.apply_mode), tone: 'ok' }));

  const entries = all.data;
  const tree = useMemo(() => (entries ? resolveTree(entries) : null), [entries]);
  const channelList = channels.isSuccess ? channels.data : channels.status;
  const intervalNames = (intervals.data ?? []).map(i => i.key);

  if (all.error) {
    return <EmptyState tone="bad" icon={<AlertTriangle size={20} />} title={t('load.failed')} action={<Button size="sm" onClick={all.refetch}>{t('load.retry')}</Button>}>{all.error.message}</EmptyState>;
  }
  if (!entries || !tree) {
    return <div role="status" aria-label={t('load.loading')} className="flex flex-col gap-3 p-5">{[0, 1, 2].map(i => <div key={i} className="ui-skeleton h-20 rounded-xl" style={{ marginLeft: i * 28 }} />)}</div>;
  }
  if (!tree.root) {
    return <EmptyState tone="bad" icon={<AlertTriangle size={20} />} title={t('load.failed')} action={<Button size="sm" onClick={all.refetch}>{t('load.retry')}</Button>} />;
  }

  const hitNames = new Set(hits?.hits.map(h => h.name) ?? []);
  const pathNames = new Set(hits?.hits.flatMap(h => h.path) ?? []);
  const move = (e: Entry, delta: -1 | 1) => {
    const siblings = tree.children.get(e.effective?.parent ?? rootPolicy) ?? [];
    const i = siblings.findIndex(s => s.key === e.key);
    const j = i + delta;
    if (j < 0 || j >= siblings.length) return;
    const next = [...siblings];
    [next[i], next[j]] = [next[j], next[i]];
    const items = next.flatMap((s, n) => {
      const order = (n + 1) * 10;
      return s.effective?.order === order ? [] : [{ key: s.key, value: { ...s.ui_value, name: s.key, order } }];
    });
    reorder.mutate({ items, base_versions: Object.fromEntries(next.map(s => [s.key, s.version])) });
  };

  const editingEntry = editing?.key ? entries.find(e => e.key === editing.key) : undefined;
  const tryCandidate: { key: string; value: PolicyEntry } = draft
    ? { key: draft.name, value: draft }
    : { key: rootPolicy, value: { ...(tree.root.effective ?? { name: rootPolicy }), name: rootPolicy } };

  const renderNode = (e: Entry, depth: number, index: number, count: number) => (
    <li key={e.key} className="relative flex flex-col gap-2">
      <PolicyCard entry={e} resolved={tree.resolved.get(e.key)!} channels={channelList} depth={depth}
        hit={hitNames.has(e.key)} onPath={pathNames.has(e.key)} dimmed={hits != null && !pathNames.has(e.key)}
        canEdit={canEdit} first={index === 0} last={index === count - 1} moving={reorder.isPending}
        onEdit={() => setEditing({ key: e.key, parent: e.effective?.parent ?? '' })}
        onAdd={() => setEditing({ key: null, parent: e.key })}
        onMove={d => move(e, d)} />
      {(tree.children.get(e.key)?.length ?? 0) > 0 && (
        <ol className="relative m-0 ml-3 flex list-none flex-col gap-2 border-l border-line pl-4 md:ml-5 md:pl-5">
          {tree.children.get(e.key)!.map((c, i, list) => renderNode(c, depth + 1, i, list.length))}
        </ol>
      )}
    </li>
  );

  const applyAiCandidate = (raw: Record<string, unknown>) => {
    const normalized = normalizePolicyCandidate(raw, rootPolicy);
    const existing = entries.find(e => e.key === normalized.name);
    const parentName = normalized.parent && entries.some(e => e.key === normalized.parent) ? normalized.parent : rootPolicy;
    setEditing({
      key: existing ? existing.key : null,
      parent: existing ? (existing.effective?.parent ?? rootPolicy) : parentName,
      seed: { ...normalized, parent: existing ? (existing.effective?.parent ?? normalized.parent) : parentName },
      nonce: Date.now(),
    });
  };

  return (
    <div className="grid gap-4 md:gap-5 lg:grid-cols-[minmax(0,1fr)_380px] lg:items-start">
      <div className="flex min-w-0 flex-col gap-4">
        <AlertmanagerBar />
        <div className="flex flex-wrap items-center justify-end gap-2">
          <Button size="sm" variant="secondary" onClick={() => setAiState({ open: true, mode: 'ai', candidate: draft ? (draft as unknown as Record<string, unknown>) : null })}>
            <Sparkles size={14} aria-hidden className="text-accent-fg" />{t('ai.trigger')}
          </Button>
        </div>
        <IssueList issues={reorder.issues} />
        {reorder.error && !reorder.issues.length && <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">{reorder.error.message}</p>}
        <ol className="m-0 flex list-none flex-col gap-2 p-0">{renderNode(tree.root, 0, 0, 1)}</ol>
      </div>
      <PolicyTry candidate={tryCandidate} channels={channelList} pending={draft != null} onResult={setHits} />
      <PolicyEditor key={editing ? `${editing.key ?? 'new'}:${editing.parent}:${editing.nonce ?? 0}` : 'closed'} open={editing != null} entry={editingEntry} seed={editing?.seed} parent={editing?.parent ?? rootPolicy}
        entries={entries} tree={tree} channels={channelList} intervals={intervalNames} canEdit={canEdit}
        onDraft={setDraft} onSimulateDraft={candidate => setAiState({ open: true, mode: 'simulate', candidate: candidate as unknown as Record<string, unknown> })}
        onClose={() => { setEditing(null); setDraft(null); }} />
      <PolicyAiDrawer
        open={aiState.open}
        onClose={() => setAiState(s => ({ ...s, open: false }))}
        kind="policy"
        initialMode={aiState.mode}
        initialCandidate={aiState.candidate}
        canDraft={canEdit}
        canApply={canEdit}
        onApply={applyAiCandidate}
      />
    </div>
  );
}

function PolicyCard({ entry, resolved, channels, depth, hit, onPath, dimmed, canEdit, first, last, moving, onEdit, onAdd, onMove }: {
  entry: Entry;
  resolved: Resolved;
  channels: ChannelList;
  depth: number;
  hit: boolean;
  onPath: boolean;
  dimmed: boolean;
  canEdit: boolean;
  first: boolean;
  last: boolean;
  moving: boolean;
  onEdit: () => void;
  onAdd: () => void;
  onMove: (delta: -1 | 1) => void;
}) {
  const { t } = useTranslation('alertpolicy');
  const fields = usePolicyFields();
  const duration = useDurationText();
  const v = entry.effective ?? { name: entry.key };
  const root = entry.key === rootPolicy;
  const title = root ? t('policy.root') : entry.key;
  const windows = [...(v.active_time_intervals ?? []).map(n => ({ n, kind: 'active' as const })), ...(v.mute_time_intervals ?? []).map(n => ({ n, kind: 'mute' as const }))];
  return (
    <div
      className={cx(
        'motion-base group relative rounded-xl border bg-bg/50 transition-[border-color,background-color,opacity,box-shadow]',
        hit ? 'border-accent bg-accent-soft/30 shadow-[0_0_0_3px_var(--color-accent-soft)]' : onPath ? 'border-accent/50' : 'border-line hover:border-line-strong',
        dimmed && 'opacity-55',
      )}
    >
      {depth > 0 && <span aria-hidden className="absolute -left-4 top-6 h-px w-4 bg-line md:-left-5 md:w-5" />}
      <div className="flex items-start gap-2 px-3.5 pt-3">
        <button type="button" onClick={onEdit} className="flex min-w-0 flex-1 flex-col items-start gap-1.5 text-left outline-offset-4">
          <span className="flex min-w-0 flex-wrap items-center gap-2">
            <span className="truncate text-sm font-semibold text-fg">{title}</span>
            <SourceBadge source={entry.source} />
            {hit && <span className="ui-reveal inline-flex h-5 items-center rounded bg-accent px-1.5 text-[11px] font-semibold text-on-accent">{t('try.matched')}</span>}
          </span>
          <span className="flex flex-wrap items-center gap-1">
            {root
              ? <span className="text-xs text-dim">{t('policy.everything')}</span>
              : (v.matchers ?? []).length === 0
                ? <span className="text-xs text-dim">{t('policy.noMatchers')}</span>
                : (v.matchers ?? []).map((m, i) => <MatcherChip key={i} matcher={m} />)}
          </span>
        </button>
        <div className="flex shrink-0 items-center gap-0.5">
          {!root && canEdit && (
            <span className="flex opacity-0 transition-opacity group-focus-within:opacity-100 group-hover:opacity-100 max-md:opacity-100">
              <IconButton label={t('policy.moveUp')} disabled={first || moving} onClick={() => onMove(-1)}><ArrowUp size={14} aria-hidden /></IconButton>
              <IconButton label={t('policy.moveDown')} disabled={last || moving} onClick={() => onMove(1)}><ArrowDown size={14} aria-hidden /></IconButton>
            </span>
          )}
          {canEdit && <IconButton label={t('policy.addChild')} onClick={onAdd}><Plus size={15} aria-hidden /></IconButton>}
          <EntryMenu dir={policyDir} entry={entry} title={title} fields={fields} />
        </div>
      </div>
      <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5 px-3.5 pb-3 pt-2 text-xs text-muted">
        <span className="flex min-w-0 flex-wrap items-center gap-1.5">
          <span className="text-dim">{t('policy.sendTo')}</span>
          <ChannelChips names={resolved.channels} channels={channels} dim={resolved.inheritedChannels} />
          {resolved.inheritedChannels && <span className="text-dim">{t('policy.inherited')}</span>}
        </span>
        {resolved.channels.length > 0 && resolved.repeat && (
          <span className="flex items-center gap-1"><Repeat2 size={12} aria-hidden className="text-dim" />{t('policy.repeatEvery', { duration: duration(resolved.repeat) })}</span>
        )}
        {windows.map(w => (
          <span key={w.kind + w.n} className={cx('inline-flex items-center gap-1', w.kind === 'mute' ? 'text-warn' : 'text-info')}>
            {w.kind === 'mute' ? <BellOff size={12} aria-hidden /> : <Clock3 size={12} aria-hidden />}{t(`policy.window.${w.kind}`, { name: w.n })}
          </span>
        ))}
        {v.continue && <span className="inline-flex items-center gap-1 text-dim"><CornerDownRight size={12} aria-hidden />{t('policy.continues')}</span>}
        {v.passthrough && (
          <Tooltip content={t('policy.passthroughHint')}>
            <span tabIndex={0} className="inline-flex items-center gap-1 rounded bg-panel-2 px-1.5 leading-5 text-muted"><Forward size={12} aria-hidden />{t('policy.passthrough', { name: v.passthrough })}</span>
          </Tooltip>
        )}
      </div>
    </div>
  );
}

function usePolicyFields(): FieldSpec[] {
  const { t, i18n } = useTranslation('alertpolicy');
  const duration = useDurationText();
  const listSep = i18n.language.startsWith('zh') ? '、' : ', ';
  const matcherSep = i18n.language.startsWith('zh') ? '；' : '; ';
  const list = (v: unknown) => (Array.isArray(v) ? v.join(listSep) : String(v ?? ''));
  const matchers = (v: unknown) => (Array.isArray(v) ? (v as Matcher[]).map(m => `${m.label} ${t(`op.${m.op}`)} ${m.value}`).join(matcherSep) : '');
  return [
    { path: 'name', hidden: true },
    { path: 'samples', hidden: true },
    { path: 'parent', label: t('policy.parent') },
    { path: 'order', label: t('policy.order') },
    { path: 'matchers', label: t('policy.matchers'), format: matchers },
    { path: 'channels', label: t('policy.channels'), format: v => (Array.isArray(v) && v.length === 0 ? t('channels.none') : list(v).replace('*', t('channels.all'))) },
    { path: 'repeat_interval', label: t('policy.repeat'), format: v => duration(String(v)) },
    { path: 'active_time_intervals', label: t('policy.activeWindows'), format: list },
    { path: 'mute_time_intervals', label: t('policy.muteWindows'), format: list },
    { path: 'continue', label: t('policy.continue'), format: v => (v ? t('on') : t('off')) },
    { path: 'group_by', label: t('policy.groupBy'), format: list },
    { path: 'group_wait', label: t('policy.groupWait'), format: v => duration(String(v)) },
    { path: 'group_interval', label: t('policy.groupInterval'), format: v => duration(String(v)) },
    { path: 'passthrough', label: t('policy.passthroughField') },
  ];
}

interface Form {
  name: string;
  matchers: Matcher[];
  channelMode: ChannelMode;
  channels: string[];
  repeatInherit: boolean;
  repeat: string;
  active: string[];
  mute: string[];
  cont: boolean;
  groupInherit: boolean;
  groupBy: string[];
  groupWait: string;
  groupInterval: string;
}

function formOf(v: PolicyEntry | null, root: boolean): Form {
  return {
    name: v?.name ?? '',
    matchers: v?.matchers ?? (root ? [] : [{ label: '', op: '=', value: '' }]),
    channelMode: v?.channels == null ? (root ? 'pick' : 'inherit') : v.channels.length === 0 ? 'none' : 'pick',
    channels: v?.channels ?? (root ? ['*'] : []),
    repeatInherit: !v?.repeat_interval,
    repeat: v?.repeat_interval || '4h',
    active: v?.active_time_intervals ?? [],
    mute: v?.mute_time_intervals ?? [],
    cont: v?.continue ?? false,
    groupInherit: !(v?.group_by?.length),
    groupBy: v?.group_by ?? [],
    groupWait: v?.group_wait ?? '',
    groupInterval: v?.group_interval ?? '',
  };
}

/** The form back to an entry: only what is set, so unset fields keep following the parent. */
function entryOf(f: Form, base: PolicyEntry): PolicyEntry {
  const out: PolicyEntry = { name: f.name.trim(), ...(base.parent ? { parent: base.parent } : {}), ...(base.order != null ? { order: base.order } : {}) };
  if (base.name !== rootPolicy) out.matchers = f.matchers.filter(m => m.label.trim() !== '').map(m => ({ ...m, label: m.label.trim() }));
  if (f.channelMode === 'pick') out.channels = f.channels;
  if (f.channelMode === 'none') out.channels = [];
  if (!f.repeatInherit) out.repeat_interval = f.repeat;
  if (f.active.length) out.active_time_intervals = f.active;
  if (f.mute.length) out.mute_time_intervals = f.mute;
  if (f.cont) out.continue = true;
  if (!f.groupInherit && f.groupBy.length) out.group_by = f.groupBy;
  if (f.groupWait) out.group_wait = f.groupWait;
  if (f.groupInterval) out.group_interval = f.groupInterval;
  if (base.passthrough) out.passthrough = base.passthrough;
  if (base.samples) out.samples = base.samples;
  return out;
}

function PolicyEditor({ open, entry, seed, parent, entries, tree, channels, intervals, canEdit, onDraft, onSimulateDraft, onClose }: {
  open: boolean;
  entry: Entry | undefined;
  seed?: PolicyEntry;
  parent: string;
  entries: Entry[];
  tree: ReturnType<typeof resolveTree>;
  channels: ChannelList;
  intervals: string[];
  canEdit: boolean;
  onDraft: (draft: PolicyEntry | null) => void;
  onSimulateDraft: (candidate: PolicyEntry) => void;
  onClose: () => void;
}) {
  const { t } = useTranslation('alertpolicy');
  const fields = usePolicyFields();
  const duration = useDurationText();
  const recent = useRecentIncidents();
  const isNew = !entry;
  const root = entry?.key === rootPolicy;
  const saved = entry?.effective ?? null;
  const initialSource = seed ?? saved;
  const [form, setForm] = useState<Form>(() => formOf(initialSource, root));
  const [advanced, setAdvanced] = useState(() => Boolean(initialSource?.group_by?.length || initialSource?.group_wait || initialSource?.group_interval));
  const saver = useEntrySave({ dir: policyDir, fields, title: t(isNew ? 'policy.createTitle' : 'policy.saveTitle'), onSaved: onClose });
  useOnChange(`${entry?.key}:${entry?.version}`, () => { if (!seed) setForm(formOf(saved, root)); });

  const siblings = tree.children.get(parent) ?? [];
  const base: PolicyEntry = saved ?? { name: '', parent, order: ((siblings.at(-1)?.effective?.order ?? 0) + 10) };
  const value = entryOf(form, base);
  const above = tree.resolved.get(isNew ? parent : (saved?.parent ?? rootPolicy));
  const set = (patch: Partial<Form>) => setForm(f => ({ ...f, ...patch }));

  const nameTaken = isNew && entries.some(e => e.key === form.name.trim());
  const nameBad = isNew && form.name.trim() !== '' && !validName(form.name.trim());
  const badMatcher = form.matchers.some(m => m.label.trim() !== '' && matcherIssue(m));
  const valid = !nameTaken && !nameBad && form.name.trim() !== '' && !badMatcher && (form.channelMode !== 'pick' || form.channels.length > 0);
  const dirty = JSON.stringify(value) !== JSON.stringify(saved ? entryOf(formOf(saved, root), base) : null);

  const draftKey = JSON.stringify(value);
  useEffect(() => { onDraft(open && valid && dirty ? value : null); }, [draftKey, open, valid, dirty]); // eslint-disable-line react-hooks/exhaustive-deps

  const labelHints = useMemo(() => {
    const seen = new Set<string>();
    for (const i of recent.data ?? []) for (const k of Object.keys(i.labels ?? {})) seen.add(k);
    return [...seen].sort();
  }, [recent.data]);

  const save = () => {
    const layer = entry ? patchOver(entry.below_value as Record<string, unknown> | null, value as unknown as Record<string, unknown>, 'name') ?? { name: value.name } : value;
    saver.request({ key: value.name, value: layer, base_version: entry?.version ?? 0, before: saved, after: value });
  };
  const claimed = ['matchers', 'channels', 'repeat_interval', 'active_time_intervals', 'mute_time_intervals', 'group_by', 'group_wait', 'group_interval', 'name'];
  const parentTitle = parent === rootPolicy ? t('policy.root') : parent;

  return (
    <Drawer open={open} onClose={onClose} width="w-[min(560px,100vw)]"
      title={isNew ? t('policy.newTitle') : root ? t('policy.root') : entry!.key}
      meta={isNew
        ? <span className="text-xs text-dim">{t('policy.under', { parent: parentTitle })}</span>
        : <span className="flex items-center gap-2">{entry && <SourceBadge source={entry.source} />}{!root && <span className="text-xs text-dim">{t('policy.under', { parent: saved?.parent === rootPolicy ? t('policy.root') : saved?.parent })}</span>}</span>}
      footer={(
        <div className="flex w-full flex-wrap items-center justify-between gap-2">
          <Button size="sm" variant="ghost" disabled={!valid} onClick={() => onSimulateDraft(value)}>
            <Play size={13} aria-hidden />{t('ai.simulateDraft')}
          </Button>
          <div className="flex items-center gap-2">
            <Button variant="ghost" onClick={onClose}>{t('cancel')}</Button>
            <Tooltip content={t('readOnly')} disabled={canEdit}>
              <span tabIndex={canEdit ? undefined : 0}><Button variant="primary" disabled={!canEdit || !valid || !dirty || saver.saving} onClick={save}>{isNew ? t('policy.create') : t('save')}</Button></span>
            </Tooltip>
          </div>
        </div>
      )}>
      <div className="flex flex-col gap-5 px-5 py-4">
        {isNew && (
          <Field label={t('policy.name')} error={nameTaken ? t('policy.nameTaken') : nameBad ? t('policy.nameInvalid') : issueAt(saver.issues, 'name')}>
            {c => <Input {...c} autoFocus value={form.name} disabled={!canEdit} spellCheck={false} placeholder={t('policy.namePlaceholder')} onChange={e => set({ name: e.target.value })} />}
          </Field>
        )}
        {!root && (
          <section className="flex flex-col gap-2">
            <h3 className="m-0 text-[13px] font-medium">{t('policy.matchers')}</h3>
            <MatcherRows value={form.matchers} onChange={matchers => set({ matchers })} disabled={!canEdit} idPrefix="policy-matcher" labelHints={labelHints} />
            {issueAt(saver.issues, 'matchers') && <p className="m-0 text-xs text-bad">{issueAt(saver.issues, 'matchers')}</p>}
            <MatcherPreview matchers={form.matchers} incidents={recent.data ?? []} />
          </section>
        )}
        <section className="flex flex-col gap-2">
          <h3 className="m-0 text-[13px] font-medium">{t('policy.channels')}</h3>
          <ChannelPicker mode={form.channelMode} value={form.channels} channels={channels} inheritable={!root} disabled={!canEdit}
            inheritedText={above ? t('policy.inheritedChannels', { channels: above.channels.map(c => (c === '*' ? t('channels.all') : c)).join('、') || t('channels.none') }) : undefined}
            onMode={channelMode => set({ channelMode, channels: channelMode === 'pick' && form.channels.length === 0 ? ['*'] : form.channels })}
            onChange={channels => set({ channels })} />
          {issueAt(saver.issues, 'channels') && <p className="m-0 text-xs text-bad">{issueAt(saver.issues, 'channels')}</p>}
        </section>
        {form.channelMode !== 'none' && (
          <section className="ui-reveal flex flex-col gap-2">
            <div className="flex items-center gap-2">
              <h3 className="m-0 flex-1 text-[13px] font-medium">{t('policy.repeat')}</h3>
              {root ? (
                <Switch checked={!form.repeatInherit} disabled={!canEdit} onCheckedChange={on => set({ repeatInherit: !on })} aria-label={t('policy.repeat')} />
              ) : (
                <label className="flex items-center gap-2 text-xs text-muted">
                  {t('policy.inheritShort')}<Switch checked={form.repeatInherit} disabled={!canEdit} onCheckedChange={repeatInherit => set({ repeatInherit })} aria-label={t('policy.inheritShort')} />
                </label>
              )}
            </div>
            {form.repeatInherit
              ? <p className="m-0 text-xs text-dim">{root || !above?.repeat ? t(root ? 'policy.noRepeat' : 'policy.inheritedNoRepeat') : t('policy.inheritedRepeat', { duration: duration(above.repeat) })}</p>
              : <DurationInput value={form.repeat} onChange={repeat => set({ repeat })} disabled={!canEdit} invalid={Boolean(issueAt(saver.issues, 'repeat_interval'))} />}
          </section>
        )}
        <section className="flex flex-col gap-2.5">
          <h3 className="m-0 text-[13px] font-medium">{t('policy.windows')}</h3>
          {intervals.length === 0 ? <p className="m-0 text-xs text-dim">{t('policy.noWindows')}</p> : (
            <>
              <WindowPick label={t('policy.activeWindows')} hint={t('policy.activeHint')} value={form.active} options={intervals} disabled={!canEdit} onChange={active => set({ active })} />
              <WindowPick label={t('policy.muteWindows')} hint={t('policy.muteHint')} value={form.mute} options={intervals} disabled={!canEdit} onChange={mute => set({ mute })} />
            </>
          )}
          {(issueAt(saver.issues, 'active_time_intervals') || issueAt(saver.issues, 'mute_time_intervals')) && (
            <p className="m-0 text-xs text-bad">{issueAt(saver.issues, 'active_time_intervals') ?? issueAt(saver.issues, 'mute_time_intervals')}</p>
          )}
        </section>
        {!root && (
          <label className="flex items-start gap-3 rounded-lg border border-line bg-panel/40 px-3 py-2.5">
            <span className="flex flex-1 flex-col gap-0.5">
              <span className="text-[13px] font-medium">{t('policy.continue')}</span>
              <span className="text-xs text-dim">{t('policy.continueHint')}</span>
            </span>
            <Switch checked={form.cont} disabled={!canEdit} onCheckedChange={cont => set({ cont })} aria-label={t('policy.continue')} />
          </label>
        )}
        {saved?.passthrough && (
          <div className="flex items-start gap-2 rounded-lg bg-panel-2/50 px-3 py-2.5 text-xs text-muted">
            <Forward size={14} aria-hidden className="mt-0.5 shrink-0 text-dim" />
            <span>{t('policy.passthroughLong', { name: saved.passthrough })}</span>
          </div>
        )}
        <section className="flex flex-col gap-2">
          <div className="flex items-center gap-0.5 self-start">
            <button type="button" onClick={() => setAdvanced(a => !a)} aria-expanded={advanced}
              className="motion-fast flex items-center gap-1.5 rounded text-[13px] text-muted transition-colors hover:text-fg">
              <span className={cx('motion-fast inline-block transition-transform', advanced && 'rotate-90')} aria-hidden>›</span>{t('policy.advanced')}
            </button>
            <InfoTip>{t('policy.advancedHint')}</InfoTip>
          </div>
          <Expand open={advanced}>
            <div className="flex flex-col gap-3">
              <div className="flex items-center gap-2">
                <span className="flex-1 text-[13px]">{t('policy.groupBy')}</span>
                <label className="flex items-center gap-2 text-xs text-muted">
                  {t('policy.inheritShort')}<Switch checked={form.groupInherit} disabled={!canEdit} onCheckedChange={groupInherit => set({ groupInherit })} aria-label={t('policy.groupBy')} />
                </label>
              </div>
              {!form.groupInherit && <TagInput value={form.groupBy} onChange={groupBy => set({ groupBy })} disabled={!canEdit} mono aria-label={t('policy.groupBy')} placeholder={t('policy.groupByPlaceholder')} />}
              <div className="grid grid-cols-2 gap-3 max-sm:grid-cols-1">
                <OptionalDuration label={t('policy.groupWait')} value={form.groupWait} onChange={groupWait => set({ groupWait })} disabled={!canEdit} />
                <OptionalDuration label={t('policy.groupInterval')} value={form.groupInterval} onChange={groupInterval => set({ groupInterval })} disabled={!canEdit} />
              </div>
            </div>
          </Expand>
        </section>
        <IssueList issues={unclaimedIssues(saver.issues, claimed)} />
      </div>
      {saver.dialog}
    </Drawer>
  );
}

function WindowPick({ label, hint, value, options, onChange, disabled }: { label: string; hint: string; value: string[]; options: string[]; onChange: (v: string[]) => void; disabled?: boolean }) {
  return (
    <div className="flex flex-col gap-1.5">
      <span className="flex items-baseline gap-2 text-[13px]">{label}<span className="text-xs text-dim">{hint}</span></span>
      <ToggleChips aria-label={label} value={value} onChange={onChange} disabled={disabled}
        options={[...options, ...value.filter(v => !options.includes(v))].map(n => ({ value: n, label: n }))} />
    </div>
  );
}

function OptionalDuration({ label, value, onChange, disabled }: { label: string; value: string; onChange: (v: string) => void; disabled?: boolean }) {
  const { t } = useTranslation('alertpolicy');
  return (
    <div className="flex flex-col gap-1.5">
      <span className="flex items-center gap-2 text-[13px]">
        <span className="flex-1">{label}</span>
        <Switch checked={value === ''} disabled={disabled} onCheckedChange={inherit => onChange(inherit ? '' : '5m')} aria-label={t('policy.inheritShort')} />
      </span>
      {value === '' ? <span className="text-xs text-dim">{t('policy.inheritShort')}</span> : <DurationInput value={value} onChange={onChange} disabled={disabled} />}
    </div>
  );
}

/** Which recent alerts the conditions on screen would catch, as they are typed. */
function MatcherPreview({ matchers, incidents }: { matchers: Matcher[]; incidents: { id: number; labels?: Record<string, string> | null; title: string }[] }) {
  const { t } = useTranslation('alertpolicy');
  const usable = matchers.filter(m => m.label.trim() !== '' && !matcherIssue(m));
  if (incidents.length === 0 || usable.length === 0) return null;
  const caught = incidents.filter(i => usable.every(m => matcherHolds({ ...m, label: m.label.trim() }, i.labels ?? {}) === true));
  return (
    <p key={caught.length} className="ui-reveal m-0 text-xs text-dim">
      {t('policy.preview', { hits: caught.length, total: incidents.length })}
      {caught.slice(0, 3).map(i => <span key={i.id} className="ml-1.5 rounded bg-panel-2 px-1 text-muted">{i.title}</span>)}
    </p>
  );
}

function PolicyTry({ candidate, channels, pending, onResult }: {
  candidate: { key: string; value: PolicyEntry };
  channels: ChannelList;
  pending: boolean;
  onResult: (r: PolicyTryResult | null) => void;
}) {
  const { t } = useTranslation(['alertpolicy', 'incidents']);
  const recent = useRecentIncidents();
  const incidents = recent.data ?? [];
  const [mode, setMode] = useState<'recent' | 'manual'>('manual');
  const [incident, setIncident] = useState<number | null>(null);
  const [pairs, setPairs] = useState<Pair[]>([['alertname', ''], ['severity', 'critical']]);
  const [result, setResult] = useState<PolicyTryResult | null>(null);
  const [error, setError] = useState('');
  const [running, setRunning] = useState(false);
  const seq = useRef(0);

  const labels = mode === 'recent' ? incidents.find(i => i.id === incident)?.labels ?? {} : labelsOf(pairs);
  const run = () => {
    if (Object.keys(labels).length === 0) { setError(t('try.labelsRequired')); setResult(null); onResult(null); return; }
    const n = ++seq.current;
    setRunning(true);
    setError('');
    tryPolicies(candidate.value, { labels }).then(
      r => { if (n === seq.current) { setResult(r); onResult(r); setRunning(false); } },
      (e: Error) => { if (n === seq.current) { setError(e.message); setResult(null); onResult(null); setRunning(false); } },
    );
  };
  const key = JSON.stringify(candidate);
  useEffect(() => {
    if (!result) return;
    const timer = setTimeout(run, 350);
    return () => clearTimeout(timer);
  }, [key]); // eslint-disable-line react-hooks/exhaustive-deps

  const enabled = typeof channels === 'object' ? channels.items.filter(c => c.enabled).map(c => c.name) : [];
  return (
    <TryPanel
      className="lg:sticky lg:top-5"
      running={running}
      onRun={run}
      error={error}
      inputs={(
        <div className="flex flex-col gap-2">
          <ToggleChips single className="self-start" aria-label={t('try.source')} value={[mode]}
            options={[{ value: 'manual', label: t('try.manual') }, { value: 'recent', label: t('try.recent') }]}
            onChange={([m]) => { setMode(m); if (m === 'recent' && incident == null) setIncident(incidents[0]?.id ?? null); if (m === 'manual' && incident != null) setPairs(pairsOf(incidents.find(i => i.id === incident)?.labels)); }} />
          {mode === 'recent' ? (
            incidents.length === 0 ? <p className="m-0 text-xs text-dim">{t('try.noRecent')}</p> : (
              <Select value={incident ? String(incident) : undefined} onValueChange={v => setIncident(Number(v))}>
                <SelectTrigger aria-label={t('try.pick')}><SelectValue placeholder={t('try.pick')} /></SelectTrigger>
                <SelectContent>{incidents.map(i => <SelectItem key={i.id} value={String(i.id)}><span className="truncate">{incidentTitle(i, t)}</span></SelectItem>)}</SelectContent>
              </Select>
            )
          ) : <LabelPairs value={pairs} onChange={setPairs} compact />}
          {pending && <p className="m-0 text-[11.5px] text-dim">{t('try.unsavedHint')}</p>}
        </div>
      )}
      result={result && (
        <div className="flex flex-col gap-3 rounded-lg border border-line bg-panel/60 p-3">
          {result.hits.length === 0 && <p className="m-0 text-[13px] text-muted">{t('try.noHit')}</p>}
          {result.hits.map((h, i) => {
            const names = h.channels.includes('*') && typeof channels === 'object' && channels.complete && enabled.length ? enabled : h.channels;
            const silenced = h.muted || result.inhibited_by.length > 0;
            return (
              <div key={h.name + i} className="ui-reveal flex flex-col gap-2" style={{ animationDelay: `${Math.min(i, 4) * 20}ms` }}>
                <div className="flex flex-wrap items-center gap-1 text-[11.5px] text-dim">
                  {h.path.map((p, n) => <span key={n} className="flex items-center gap-1">{n > 0 && <span aria-hidden>›</span>}<span className={n === h.path.length - 1 ? 'font-medium text-fg' : undefined}>{p === rootPolicy ? t('policy.root') : p}</span></span>)}
                </div>
                <div className="flex flex-wrap items-center gap-1.5 text-[13px]">
                  <span className={cx(silenced && 'text-dim line-through')}>{t('try.sendsTo')}</span>
                  <ChannelChips names={names} channels={channels} dim={silenced} />
                </div>
                {h.passthrough && <span className="text-xs text-muted">{t('policy.passthrough', { name: h.passthrough })}</span>}
                {h.muted && (
                  <span className="inline-flex items-center gap-1.5 text-xs text-warn"><BellOff size={12} aria-hidden />{h.outside_active ? t('try.outsideActive') : t('try.mutedBy', { name: h.muted_by })}</span>
                )}
                {!h.muted && names.some(name => enabled.includes(name)) && h.repeat_interval && <span className="text-xs text-dim">{t('try.repeat', { duration: h.repeat_interval })}</span>}
              </div>
            );
          })}
          {result.hits.some(h => h.channels.length || h.passthrough) && (
            <p className="m-0 text-xs text-muted">{t('try.deliveryUnverified')}</p>
          )}
          {result.inhibited_by.length > 0 && (
            <div className="ui-reveal flex flex-col gap-1 border-t border-line pt-2.5">
              <span className="text-xs text-warn">{t('try.inhibitedIf')}</span>
              {result.inhibited_by.map(r => (
                <span key={r.rule} className="flex flex-wrap items-center gap-1 text-xs text-muted">
                  <span className="font-medium text-fg">{r.rule}</span>
                  {r.source.map((m, n) => <MatcherChip key={n} matcher={m} />)}
                  {r.equal?.length ? <span>{t('try.sameLabels', { labels: r.equal.join('、') })}</span> : null}
                </span>
              ))}
            </div>
          )}
        </div>
      )}
    />
  );
}
