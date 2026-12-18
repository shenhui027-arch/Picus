import { EyeOff, GitMerge, Pencil, Undo2, X } from 'lucide-react';
import { useEffect, useId, useMemo, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, EmptyState, Field, IconButton, Input, ScrollFade, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Spinner, toast } from '../../ui';
import { nodeDisplayName } from './format';
import { AddRelationButton } from './ManualRelation';
import type { TopoNode } from './api';
import { useDeleteOverride, useSaveOverride, useTopologyOverrides, type MapComponent, type MapView, type OverrideAction, type TopologyOverride } from './map/api';

/**
 * The right-hand panel of edit mode: with a component picked, rename it, move it to an
 * application, merge it into another or hide it; without one, every correction made so far,
 * each with its undo.
 */
export function EditPanel({
  map,
  selectedKey,
  nodes,
  onClose,
  onDeselect,
}: {
  map: MapView | undefined;
  selectedKey: string | null;
  nodes: TopoNode[];
  onClose: () => void;
  onDeselect: () => void;
}) {
  const { t } = useTranslation('topology');
  const overrides = useTopologyOverrides();
  const comp = selectedKey ? map?.components.find(c => c.key === selectedKey) : undefined;
  const names = useMemo(() => new Map(map?.components.map(c => [c.key, c.name]) ?? []), [map]);

  return (
    <aside
      aria-label={t('edit.panel')}
      className="topo-panel topo-panel-open w-full shrink-0 border-t border-panel-2 bg-sidebar lg:absolute lg:inset-y-0 lg:right-0 lg:z-30 lg:flex lg:w-[340px] lg:flex-col lg:overflow-hidden lg:border-l lg:border-t-0"
    >
      <IconButton size="sm" label={comp ? t('panel.deselect') : t('edit.done')} onClick={comp ? onDeselect : onClose} className="absolute right-3 top-3 z-10">
        <X size={15} aria-hidden />
      </IconButton>
      <ScrollFade surface="sidebar">
        <div key={comp?.key ?? 'list'} className="topo-fade-in flex min-h-full flex-col gap-4 px-5 py-4">
          {comp ? (
            <ComponentEditor comp={comp} map={map!} nodes={nodes} overrides={(overrides.data ?? []).filter(o => o.component_key === comp.key)} names={names} />
          ) : (
            <>
              <h2 className="pr-8 text-[15px] font-semibold">{t('edit.title')}</h2>
              {overrides.isPending ? (
                <EmptyState icon={<Spinner size={18} />} title={t('state.loading')} />
              ) : (overrides.data ?? []).length === 0 ? (
                <EmptyState title={t('edit.none')} />
              ) : (
                <OverrideList items={overrides.data ?? []} names={names} stale={new Set(map?.stale_overrides ?? [])} showTarget />
              )}
            </>
          )}
        </div>
      </ScrollFade>
    </aside>
  );
}

const actionIcon: Record<OverrideAction, typeof Pencil> = { rename: Pencil, hide: EyeOff, merge_into: GitMerge, set_system: GitMerge };

function OverrideList({ items, names, stale, showTarget }: { items: TopologyOverride[]; names: Map<string, string>; stale?: Set<number>; showTarget?: boolean }) {
  const { t } = useTranslation('topology');
  const remove = useDeleteOverride();
  return (
    <ul className="flex flex-col divide-y divide-line/60 overflow-hidden rounded-lg border border-line">
      {items.map(item => {
        const Icon = actionIcon[item.action];
        const value = item.action === 'merge_into' ? names.get(item.value) ?? item.value : item.value;
        return (
          <li key={item.id} className="topo-fade-in flex items-center gap-2.5 bg-panel/40 px-3 py-2">
            <Icon size={14} className="shrink-0 text-dim" aria-hidden />
            <span className="min-w-0 flex-1 text-[13px] leading-5">
              {showTarget && <span className="block truncate font-medium">{names.get(item.component_key) ?? keyLabel(item.component_key)}</span>}
              <span className="block truncate text-muted">
                {t(`edit.action.${item.action}`, { value })}
                {stale?.has(item.id) && <span className="ml-1.5 text-warn-text">{t('edit.stale')}</span>}
              </span>
            </span>
            <IconButton size="sm" label={t('edit.undo')} disabled={remove.isPending} onClick={() => remove.mutate(item.id)}>
              <Undo2 size={14} aria-hidden />
            </IconButton>
          </li>
        );
      })}
    </ul>
  );
}

/** "service:ns/env/name" → "name": what a hidden or merged-away component was called. */
function keyLabel(key: string): string {
  const tail = key.slice(key.indexOf(':') + 1);
  return tail.split('/').filter(Boolean).pop() ?? key;
}

function ComponentEditor({
  comp,
  map,
  nodes,
  overrides,
  names,
}: {
  comp: MapComponent;
  map: MapView;
  nodes: TopoNode[];
  overrides: TopologyOverride[];
  names: Map<string, string>;
}) {
  const { t } = useTranslation('topology');
  const save = useSaveOverride();
  const systemsId = useId();
  const [name, setName] = useState(comp.name);
  const currentSystem = map.systems.find(s => comp.system_ids.includes(s.id))?.name ?? '';
  const [system, setSystem] = useState(currentSystem);
  const [mergeTarget, setMergeTarget] = useState('');
  useEffect(() => {
    setName(comp.name);
    setSystem(currentSystem);
    setMergeTarget('');
  }, [comp.key, comp.name, currentSystem]);

  const peers = useMemo(
    () => map.components.filter(c => c.key !== comp.key && c.kind === comp.kind).sort((a, b) => a.name.localeCompare(b.name)),
    [map.components, comp.key, comp.kind],
  );
  const node = nodes.find(n => n.id === comp.node_ids[0]);

  const apply = (action: OverrideAction, value: string, done: string) =>
    save.mutate(
      { component_key: comp.key, action, value },
      {
        onSuccess: () => toast({ title: done, tone: 'ok' }),
        onError: error => toast({ title: t('edit.failed'), description: error.message, tone: 'bad' }),
      },
    );

  const submitName = (e: FormEvent) => {
    e.preventDefault();
    const next = name.trim();
    if (next && next !== comp.name) apply('rename', next, t('edit.renamed'));
  };
  const submitSystem = (e: FormEvent) => {
    e.preventDefault();
    const next = system.trim();
    if (next && next !== currentSystem) apply('set_system', next, t('edit.moved', { name: next }));
  };

  return (
    <>
      <div className="pr-8">
        <h2 className="truncate text-[15px] font-semibold" title={comp.name}>{comp.name}</h2>
        <p className="mt-0.5 truncate text-xs text-muted">{[comp.family || t(`kind.${comp.kind}`), t('edit.instances', { count: comp.instances })].join(' · ')}</p>
      </div>

      <form onSubmit={submitName} className="flex items-end gap-2">
        <div className="min-w-0 flex-1">
          <Field label={t('edit.name')}>{control => <Input {...control} value={name} maxLength={80} onChange={e => setName(e.target.value)} />}</Field>
        </div>
        <Button type="submit" disabled={save.isPending || !name.trim() || name.trim() === comp.name}>{t('edit.save')}</Button>
      </form>

      <form onSubmit={submitSystem} className="flex items-end gap-2">
        <div className="min-w-0 flex-1">
          <Field label={t('edit.system')}>
            {control => <Input {...control} list={systemsId} value={system} maxLength={80} placeholder={t('edit.systemPlaceholder')} onChange={e => setSystem(e.target.value)} />}
          </Field>
          <datalist id={systemsId}>
            {map.systems.map(s => <option key={s.id} value={s.name} />)}
          </datalist>
        </div>
        <Button type="submit" disabled={save.isPending || !system.trim() || system.trim() === currentSystem}>{t('edit.save')}</Button>
      </form>

      <div className="flex items-end gap-2">
        <div className="flex min-w-0 flex-1 flex-col gap-1">
          <span className="text-[13px] font-medium">{t('edit.mergeInto')}</span>
          <Select value={mergeTarget} onValueChange={setMergeTarget}>
            <SelectTrigger aria-label={t('edit.mergeInto')} className="w-full">
              <SelectValue placeholder={t('edit.mergePlaceholder')} />
            </SelectTrigger>
            <SelectContent>
              {peers.map(p => <SelectItem key={p.key} value={p.key}>{p.name}</SelectItem>)}
            </SelectContent>
          </Select>
        </div>
        <Button
          disabled={save.isPending || !mergeTarget}
          onClick={() => apply('merge_into', mergeTarget, t('edit.merged', { name: names.get(mergeTarget) ?? mergeTarget }))}
        >
          {t('edit.merge')}
        </Button>
      </div>

      <div className="flex flex-wrap items-center gap-2 border-t border-line/60 pt-3">
        {node && <AddRelationButton node={{ id: node.id, name: nodeDisplayName(node), kind: node.kind, subtype: node.subtype }} nodes={nodes} canOperate />}
        <Button variant="ghost" disabled={save.isPending} onClick={() => apply('hide', '', t('edit.hidden', { name: comp.name }))}>
          <EyeOff size={14} aria-hidden />{t('edit.hide')}
        </Button>
      </div>

      {overrides.length > 0 && (
        <section className="flex flex-col gap-2">
          <h3 className="text-xs font-medium text-muted">{t('edit.applied')}</h3>
          <OverrideList items={overrides} names={names} />
        </section>
      )}
    </>
  );
}
