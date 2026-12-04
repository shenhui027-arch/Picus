import { CircleSlash, EyeOff, Trash2 } from 'lucide-react';
import { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { incidentTitle } from '../incidents/parts';
import { Link } from 'react-router';
import { useTimezone } from '../../lib/session';
import { Ago, Button, ConfirmDialog, Drawer, EmptyState, Spinner, Tabs, TabsList, TabsTrigger, toast, WarningBanner } from '../../ui';
import { useConfirmOffline, useOffline, type NodeKind, type OfflineItem } from './api';
import { listText, typeName } from './format';

type Tab = 'disconnected' | 'known_offline';

/**
 * What the topology no longer sees, for a person to decide: remove it (found again, it comes back as
 * new) or keep it as known offline (shown, no longer asked about). Pick one, several or all.
 */
export function OfflinePanel({ open, onClose, canOperate, defaultTab, onSelect }: {
  open: boolean;
  onClose: () => void;
  canOperate: boolean;
  /** The tab it opens on. */
  defaultTab: Tab;
  onSelect: (id: number, hint: { kind: NodeKind; gone: boolean }) => void;
}) {
  const { t } = useTranslation(['topology', 'incidents']);
  const [tab, setTab] = useState<Tab>(defaultTab);
  const [wasOpen, setWasOpen] = useState(open);
  if (open !== wasOpen) {
    setWasOpen(open);
    if (open) setTab(defaultTab);
  }
  const list = useOffline(tab, open);
  const confirm = useConfirmOffline();
  const items = useMemo(() => list.data?.items ?? [], [list.data]);
  const [picked, setPicked] = useState<Set<string>>(new Set());
  const [asking, setAsking] = useState(false);
  // What was picked and has since gone (decided elsewhere, seen again) is no longer picked.
  useEffect(() => {
    setPicked(previous => {
      const present = new Set(items.map(item => item.object));
      const next = new Set([...previous].filter(object => present.has(object)));
      return next.size === previous.size ? previous : next;
    });
  }, [items]);
  useEffect(() => { setPicked(new Set()); }, [tab]);

  const all = items.length > 0 && picked.size === items.length;
  const removable = items.filter(item => picked.has(item.object) && !item.managed);
  // Everything asked about was decided elsewhere or seen again while the question was open: nothing is left to ask.
  useEffect(() => { if (removable.length === 0) setAsking(false); }, [removable.length]);
  const decide = (action: 'remove' | 'keep', objects: string[]) => {
    confirm.mutate({ action, objects }, {
      onSuccess: result => {
        const done = result.done?.length ?? 0;
        const refused = result.refused?.length ?? 0;
        toast({ title: t(`offline.done.${action}`, { count: done }), tone: done > 0 ? 'ok' : 'neutral' });
        if (refused > 0) toast({ title: t('offline.refused', { count: refused }), tone: 'neutral' });
        setPicked(new Set());
        setAsking(false);
      },
      onError: error => toast({ title: error.message, tone: 'bad' }),
    });
  };
  const counts = list.data?.counts;

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width="w-[min(560px,100vw)]"
      title={t('offline.title')}
      meta={
        <Tabs value={tab} onValueChange={value => setTab(value as Tab)}>
          <TabsList>
            <TabsTrigger value="disconnected">{t('offline.tab.disconnected')}{counts ? ` ${counts.nodes + counts.edges}` : ''}</TabsTrigger>
            <TabsTrigger value="known_offline">{t('offline.tab.known')}{counts ? ` ${counts.known_offline}` : ''}</TabsTrigger>
          </TabsList>
        </Tabs>
      }
      footer={canOperate && items.length > 0 ? (
        <>
          <label className="mr-auto inline-flex items-center gap-2 text-[13px] text-muted">
            <input type="checkbox" className="accent-accent" checked={all} ref={box => { if (box) box.indeterminate = picked.size > 0 && !all; }} onChange={event => setPicked(event.target.checked ? new Set(items.map(item => item.object)) : new Set())} />
            {picked.size > 0 ? t('offline.picked', { count: picked.size }) : t('offline.pickAll')}
          </label>
          {tab === 'disconnected' && (
            <Button disabled={picked.size === 0 || confirm.isPending} onClick={() => decide('keep', [...picked])}>
              <EyeOff size={14} aria-hidden />{t('offline.keep')}
            </Button>
          )}
          <Button variant="danger" disabled={removable.length === 0 || confirm.isPending} onClick={() => setAsking(true)}>
            <Trash2 size={14} aria-hidden />{t('offline.remove')}
          </Button>
        </>
      ) : undefined}
    >
      {list.isPending && <div className="flex justify-center py-10"><Spinner /></div>}
      {list.isError && !list.data && (
        <EmptyState tone="bad" title={t('offline.failed')} action={<Button onClick={() => void list.refetch()}>{t('state.retry')}</Button>}>{list.error.message}</EmptyState>
      )}
      {list.isError && list.data && <div className="px-5 pt-3"><WarningBanner title={t('offline.refreshFailed')}>{list.error.message}</WarningBanner></div>}
      {list.data && items.length === 0 && (
        <EmptyState title={t(tab === 'disconnected' ? 'offline.emptyTitle' : 'offline.emptyKept')}>{tab === 'disconnected' ? t('offline.emptyHelp') : undefined}</EmptyState>
      )}
      {items.length > 0 && (
        <ul className="m-0 list-none p-0">
          {items.map(item => (
            <Row
              key={item.object}
              item={item}
              picked={picked.has(item.object)}
              canOperate={canOperate}
              onPick={on => setPicked(previous => {
                const next = new Set(previous);
                if (on) next.add(item.object);
                else next.delete(item.object);
                return next;
              })}
              onSelect={(id, kind) => { onSelect(id, { kind, gone: true }); onClose(); }}
            />
          ))}
        </ul>
      )}
      <ConfirmDialog
        open={asking}
        onOpenChange={setAsking}
        title={t('offline.removeTitle', { count: removable.length })}
        confirm={t('offline.remove')}
        pending={confirm.isPending}
        onConfirm={() => decide('remove', removable.map(item => item.object))}
      >
        {t('offline.removeText')}
        {removable.length < picked.size && <span className="mt-2 block text-warn">{t('offline.managedSkipped', { count: picked.size - removable.length })}</span>}
      </ConfirmDialog>
    </Drawer>
  );
}

function Row({ item, picked, canOperate, onPick, onSelect }: { item: OfflineItem; picked: boolean; canOperate: boolean; onPick: (on: boolean) => void; onSelect: (id: number, kind: NodeKind) => void }) {
  const { t } = useTranslation(['topology', 'incidents']);
  const timezone = useTimezone();
  const p = item.presence;
  const kind = item.type === 'node' && item.kind ? typeName(item.kind, '') : t(`relation.${item.relation}_out`);
  // A relation is gone to by its first end.
  const target = item.type === 'node' ? (item.id && item.kind ? { id: item.id, kind: item.kind } : undefined) : item.from;
  return (
    <li className={`motion-fast flex items-start gap-3 border-b border-panel-2 px-5 py-3 transition-colors ${picked ? 'bg-selected' : 'hover:bg-panel-2/40'}`}>
      {canOperate && <input type="checkbox" aria-label={item.name} className="accent-accent mt-1" checked={picked} onChange={event => onPick(event.target.checked)} />}
      <div className="flex min-w-0 flex-1 flex-col gap-1">
        <div className="flex min-w-0 items-center gap-2">
          <CircleSlash size={13} aria-hidden className={`shrink-0 ${p.state === 'known_offline' ? 'text-dim' : 'text-warn'}`} />
          {target ? (
            <button type="button" onClick={() => onSelect(target.id, target.kind)} className="min-w-0 truncate font-mono text-[13px] text-fg hover:text-accent-text hover:underline">{item.name}</button>
          ) : <span className="min-w-0 truncate font-mono text-[13px]">{item.name}</span>}
          <span className="shrink-0 text-xs text-dim">{kind}</span>
          {item.managed && <span className="shrink-0 rounded border border-line px-1 text-[10px] leading-[14px] text-dim">{t('offline.managed')}</span>}
        </div>
        <div className="flex flex-wrap items-center gap-x-3 gap-y-0.5 text-xs text-muted">
          {p.last_seen_at ? <span className="inline-flex items-center gap-1">{t('offline.lastSeen')}<Ago at={p.last_seen_at} timezone={timezone} className="tabular-nums text-muted" /></span> : <span>{t('presence.neverSeen')}</span>}
          {(p.sources ?? []).length > 0 && <span>{listText((p.sources ?? []).map(source => t(`presence.source.${source}`)))}</span>}
          {item.with > 0 && <span>{t('offline.with', { count: item.with })}</span>}
        </div>
        {(item.incidents ?? []).length > 0 && (
          <div className="flex flex-wrap gap-1.5 pt-0.5">
            {(item.incidents ?? []).map(incident => (
              <Link key={incident.id} to={`/incidents/${incident.id}`} className="inline-flex max-w-full items-center gap-1 truncate rounded bg-bad-soft px-1.5 text-[11px] leading-[18px] text-bad-text hover:brightness-125">
                <span className="font-semibold">{incident.severity}</span>{incidentTitle(incident, t)}
              </Link>
            ))}
          </div>
        )}
      </div>
    </li>
  );
}
