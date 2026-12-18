import { ArrowLeftRight, Check, Pin, Plus, Trash2 } from 'lucide-react';
import { useId, useMemo, useState, type FormEvent, type KeyboardEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, ConfirmDialog, Dialog, DialogContent, DialogFooter, Field, IconButton, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, toast, Tooltip } from '../../ui';
import { useCreateRelation, useDeleteManualRelation, type NodeKind, type Relation, type TopoNode } from './api';
import { nodeDisplayName, relationLabel, typeName } from './format';
import { manualRelations } from './marks';

const maxMatches = 6;

type End = { id: number; name: string; display_name?: string; kind: NodeKind; subtype?: string };

/** The pin that marks a hand-made relation, wherever one is listed. */
export function ManualPin({ className = '' }: { className?: string }) {
  const { t } = useTranslation('topology');
  return (
    <Tooltip content={t('manual.badge')}>
      <span tabIndex={0} aria-label={t('manual.badge')} className={`inline-grid size-4 shrink-0 place-items-center rounded text-accent-fg ${className}`}>
        <Pin size={11} strokeWidth={2.2} aria-hidden />
      </span>
    </Tooltip>
  );
}

/** "Add a dependency" in the relations heading; a viewer sees it greyed, with why on hover. */
export function AddRelationButton({ node, nodes, canOperate }: { node: End; nodes: TopoNode[]; canOperate: boolean }) {
  const { t } = useTranslation('topology');
  const [open, setOpen] = useState(false);
  const button = (
    <button
      type="button"
      disabled={!canOperate}
      onClick={() => setOpen(true)}
      className="motion-fast ml-auto inline-flex h-6 items-center gap-1 rounded-md px-1.5 text-xs font-medium text-accent-fg transition-[background-color,transform] hover:bg-panel-2 active:scale-95 disabled:pointer-events-none disabled:text-dim"
    >
      <Plus size={13} strokeWidth={2.2} aria-hidden />{t('manual.add')}
    </button>
  );
  return (
    <>
      {canOperate ? button : <Tooltip content={t('manual.needOperator')}><span tabIndex={0} className="ml-auto inline-flex rounded-md">{button}</span></Tooltip>}
      {canOperate && <AddRelationDialog open={open} onOpenChange={setOpen} node={node} nodes={nodes} />}
    </>
  );
}

function EndChip({ end, placeholder }: { end: End | null; placeholder?: string }) {
  return (
    <Tooltip content={end ? nodeDisplayName(end) : ''} disabled={!end?.name}>
      <span className={`min-w-0 flex-1 truncate rounded-md border px-2 py-1 text-center font-mono text-xs leading-5 transition-colors ${end ? 'border-line-strong bg-panel-2 text-fg' : 'border-dashed border-line text-dim'}`}>
        {end ? nodeDisplayName(end) : placeholder}
      </span>
    </Tooltip>
  );
}

/** Picks the other end and the kind of relation; which way it runs flips with one button. */
function AddRelationDialog({ open, onOpenChange, node, nodes }: { open: boolean; onOpenChange: (open: boolean) => void; node: End; nodes: TopoNode[] }) {
  const { t } = useTranslation('topology');
  const create = useCreateRelation();
  return (
    <Dialog open={open} onOpenChange={next => { if (!create.isPending) { onOpenChange(next); if (!next) create.reset(); } }}>
      <DialogContent title={t('manual.addTitle')}>
        <AddRelationForm node={node} nodes={nodes} create={create} onDone={() => { onOpenChange(false); create.reset(); }} />
      </DialogContent>
    </Dialog>
  );
}

function AddRelationForm({ node, nodes, create, onDone }: { node: End; nodes: TopoNode[]; create: ReturnType<typeof useCreateRelation>; onDone: () => void }) {
  const { t } = useTranslation('topology');
  const [relation, setRelation] = useState<Relation>('depends_on');
  const [outgoing, setOutgoing] = useState(true);
  const [query, setQuery] = useState('');
  const [target, setTarget] = useState<End | null>(null);
  const [active, setActive] = useState(0);
  const listId = useId();
  const text = query.trim().toLowerCase();
  const matches = useMemo(() => {
    const found: TopoNode[] = [];
    for (const item of nodes) {
      if (item.id === node.id) continue;
      if (text && !item.name.toLowerCase().includes(text) && !nodeDisplayName(item).toLowerCase().includes(text) && !typeName(item.kind, item.subtype).toLowerCase().includes(text)) continue;
      found.push(item);
      if (found.length === maxMatches) break;
    }
    return found;
  }, [nodes, node.id, text]);
  const from = outgoing ? node : target;
  const to = outgoing ? target : node;

  const pick = (item: TopoNode) => {
    setTarget({ id: item.id, name: nodeDisplayName(item), kind: item.kind, subtype: item.subtype });
    create.reset();
  };
  const onKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'ArrowDown') { event.preventDefault(); setActive(index => Math.min(index + 1, matches.length - 1)); }
    if (event.key === 'ArrowUp') { event.preventDefault(); setActive(index => Math.max(index - 1, 0)); }
    if (event.key === 'Enter' && matches[active] && target?.id !== matches[active].id) { event.preventDefault(); pick(matches[active]); }
  };
  function submit(event: FormEvent) {
    event.preventDefault();
    if (!from || !to) return;
    create.mutate({ from: from.id, to: to.id, relation }, {
      onSuccess: () => {
        toast({ title: t('manual.added'), description: `${nodeDisplayName(from)} → ${nodeDisplayName(to)}`, tone: 'ok' });
        onDone();
      },
    });
  }

  return (
    <form onSubmit={submit} className="flex flex-col gap-3">
      <div className="flex items-center gap-2 rounded-lg border border-line bg-bg/60 p-2">
        <span key={`from-${outgoing}`} className="topo-fade-in flex min-w-0 flex-1"><EndChip end={from} placeholder={t('manual.pickTarget')} /></span>
        <span className="flex shrink-0 flex-col items-center gap-0.5 px-1">
          <span className="text-[11px] leading-4 text-muted">{relationLabel(relation, 'out')}</span>
          <svg aria-hidden width="44" height="8" className="topo-manual-arrow"><path d="M1 4H39" /><path d="M43 4L37 1V7Z" /></svg>
        </span>
        <span key={`to-${outgoing}`} className="topo-fade-in flex min-w-0 flex-1"><EndChip end={to} placeholder={t('manual.pickTarget')} /></span>
        <IconButton label={t('manual.swap')} onClick={() => setOutgoing(value => !value)}>
          <ArrowLeftRight size={14} aria-hidden />
        </IconButton>
      </div>
      <Field label={t('manual.relation')}>
        {control => (
          <Select value={relation} onValueChange={value => { setRelation(value as Relation); create.reset(); }}>
            <SelectTrigger {...control}><SelectValue /></SelectTrigger>
            <SelectContent>{manualRelations.map(value => <SelectItem key={value} value={value}>{relationLabel(value, 'out')}</SelectItem>)}</SelectContent>
          </Select>
        )}
      </Field>
      <Field label={t('manual.target')}>
        {control => (
          <div className="flex flex-col gap-1.5">
            <Input
              {...control}
              data-autofocus=""
              type="search"
              role="combobox"
              aria-expanded={matches.length > 0}
              aria-controls={listId}
              aria-activedescendant={matches[active] ? `${listId}-${matches[active].id}` : undefined}
              autoComplete="off"
              value={query}
              onChange={event => { setQuery(event.target.value); setActive(0); }}
              onKeyDown={onKeyDown}
              placeholder={t('manual.searchPlaceholder')}
              className="font-mono"
            />
            <ul id={listId} role="listbox" aria-label={t('manual.target')} className="flex max-h-[204px] flex-col overflow-y-auto rounded-lg border border-line bg-bg/60 py-0.5">
              {matches.length === 0 && <li className="px-3 py-1.5 text-[13px] text-muted">{t('canvas.searchNone', { query: query.trim() })}</li>}
              {matches.map((item, index) => {
                const chosen = target?.id === item.id;
                return (
                  <li
                    key={item.id}
                    id={`${listId}-${item.id}`}
                    role="option"
                    aria-selected={chosen}
                    onMouseEnter={() => setActive(index)}
                    onMouseDown={event => { event.preventDefault(); pick(item); }}
                    className={`motion-fast flex cursor-pointer items-center gap-2 px-3 py-1.5 transition-colors ${index === active ? 'bg-panel-2' : ''}`}
                  >
                    <span className={`grid size-3.5 shrink-0 place-items-center text-accent-fg transition-opacity ${chosen ? 'opacity-100' : 'opacity-0'}`}><Check size={13} strokeWidth={2.4} aria-hidden /></span>
                    <span className={`min-w-0 flex-1 truncate font-mono text-xs ${chosen ? 'text-accent-fg' : 'text-fg'}`}>{nodeDisplayName(item)}</span>
                    <span className="shrink-0 text-xs text-dim">{typeName(item.kind, item.subtype)}</span>
                  </li>
                );
              })}
            </ul>
          </div>
        )}
      </Field>
      {create.isError && <p role="alert" className="ui-reveal m-0 text-[13px] leading-5 text-bad">{create.error.message}</p>}
      <DialogFooter>
        <Button onClick={onDone} disabled={create.isPending}>{t('newNode.cancel')}</Button>
        <Button type="submit" variant="primary" disabled={create.isPending || !target}>{t(create.isPending ? 'manual.adding' : 'manual.confirmAdd')}</Button>
      </DialogFooter>
    </form>
  );
}

/** Deletes the hand-made rows of one relation, after asking; a viewer sees the button greyed. */
export function DeleteManualRelation({ ids, from, to, relation, canOperate }: { ids: number[]; from: string; to: string; relation: Relation; canOperate: boolean }) {
  const { t } = useTranslation('topology');
  const remove = useDeleteManualRelation();
  const [open, setOpen] = useState(false);
  return (
    <>
      <IconButton
        label={canOperate ? t('manual.delete') : t('manual.needOperator')}
        tone="danger"
        disabled={!canOperate}
        onClick={() => setOpen(true)}
        className="-my-1 size-6"
      >
        <Trash2 size={13} aria-hidden />
      </IconButton>
      <ConfirmDialog
        open={open}
        onOpenChange={next => { if (!remove.isPending) setOpen(next); }}
        title={t('manual.deleteTitle')}
        confirm={t('manual.confirmDelete')}
        pending={remove.isPending}
        onConfirm={() => remove.mutate(ids, {
          onSuccess: () => { setOpen(false); toast({ title: t('manual.deleted'), description: `${from} → ${to}`, tone: 'ok' }); },
          onError: error => toast({ title: t('manual.deleteFailed'), description: error.message, tone: 'bad' }),
        })}
      >
        <span className="font-mono text-xs text-fg">{from}</span>
        <span className="mx-1.5 text-dim">→</span>
        <span className="font-mono text-xs text-fg">{to}</span>
        <span className="ml-1.5 text-dim">· {relationLabel(relation, 'out')}</span>
      </ConfirmDialog>
    </>
  );
}
