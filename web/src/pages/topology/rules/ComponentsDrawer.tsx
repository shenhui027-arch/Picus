import { Plus, Search } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useCatalogEntries, type CatalogEntrySummary } from '../../../lib/catalog';
import { Button, Drawer, Input, useKept } from '../../../ui';
import { SourceBadge, useCanEditCatalog } from '../../../ui/catalog';
import { cx } from '../../../ui/cx';
import { catalogEntry, useCatalog } from '../catalog';
import { closeComponents, componentsDir, useComponentsRequest, type ComponentFamily, type ComponentsRequest } from './api';
import { ComponentEditor } from './ComponentEditor';
import { FamilyIcon, useWords } from './words';

interface Row {
  key: string;
  display: string;
  kind: string;
  icon: string;
  roles: number;
  aliases: string[];
  summary: CatalogEntrySummary;
}

const kindOrder = ['middleware', 'collector', 'tool', ''];

function useRows(): { rows: Row[]; pending: boolean; error?: Error } {
  const entries = useCatalogEntries(componentsDir);
  const catalog = useCatalog();
  const rows = useMemo(() => (entries.data ?? []).map(summary => {
    const family = catalogEntry(summary.key)?.family;
    return {
      key: summary.key, summary,
      display: family?.display ?? summary.key,
      kind: family?.kind ?? '',
      icon: family?.icon ?? 'generic',
      roles: family?.roles?.length ?? 0,
      aliases: family?.aliases ?? [],
    };
    // The catalog index updates in place; its data is the signal that it did.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }), [entries.data, catalog.data]);
  return { rows, pending: entries.isPending, error: entries.error ?? undefined };
}

function List({ rows, selected, onSelect, onCreate, canEdit, pending }: {
  rows: Row[]; selected: string | null; onSelect: (key: string) => void; onCreate: () => void; canEdit: boolean; pending: boolean;
}) {
  const { t } = useTranslation('topoRules');
  const w = useWords();
  const [query, setQuery] = useState('');
  const q = query.trim().toLowerCase();
  const shown = q ? rows.filter(r => [r.key, r.display, ...r.aliases].some(s => s.toLowerCase().includes(q))) : rows;
  const scroller = useRef<HTMLDivElement>(null);
  // The family opened from a node may be far down the list: bring it into view once.
  useEffect(() => {
    scroller.current?.querySelector<HTMLElement>('[aria-current]')?.scrollIntoView({ block: 'center' });
  }, [selected, pending]);
  const groups = kindOrder.map(kind => ({ kind, rows: shown.filter(r => (kindOrder.includes(r.kind) ? r.kind : '') === kind).sort((a, b) => a.display.localeCompare(b.display)) })).filter(g => g.rows.length);
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-center gap-2 border-b border-panel-2 p-3">
        <div className="relative min-w-0 flex-1">
          <Search size={14} aria-hidden className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-dim" />
          <Input aria-label={t('list.search')} value={query} onChange={e => setQuery(e.target.value)} placeholder={t('list.search')} className="pl-8" />
        </div>
        {canEdit && <Button size="sm" variant="primary" onClick={onCreate} aria-label={t('list.new')}><Plus size={14} aria-hidden />{t('list.newShort')}</Button>}
      </div>
      <div ref={scroller} className="min-h-0 flex-1 overflow-y-auto overscroll-contain px-2 py-2">
        {pending && [0, 1, 2, 3, 4, 5].map(i => <div key={i} className="ui-skeleton mx-1 my-1.5 h-10 rounded-lg" />)}
        {!pending && shown.length === 0 && <p className="m-0 px-3 py-6 text-[13px] text-dim">{t('list.empty')}</p>}
        {groups.map(g => (
          <div key={g.kind} className="mb-2">
            <div className="flex items-center gap-2 px-2.5 pb-1 pt-2 text-[11px] font-medium uppercase tracking-wide text-dim">
              {w.kind(g.kind)}<span className="tabular-nums">{g.rows.length}</span>
            </div>
            <ul className="m-0 flex list-none flex-col gap-0.5 p-0">
              {g.rows.map(r => (
                <li key={r.key}>
                  <button type="button" onClick={() => onSelect(r.key)} aria-current={selected === r.key || undefined}
                    className={cx('motion-fast group flex w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-left transition-colors', selected === r.key ? 'bg-selected text-fg' : 'text-fg hover:bg-panel-2/60')}>
                    <span className={cx('grid size-7 shrink-0 place-items-center rounded-md motion-fast transition-colors', selected === r.key ? 'bg-accent-soft text-accent-fg' : 'bg-panel-2 text-muted group-hover:text-fg')}>
                      <FamilyIcon icon={r.icon} size={15} />
                    </span>
                    <span className="flex min-w-0 flex-1 flex-col">
                      <span className="truncate text-[13px] font-medium leading-5">{r.display}</span>
                      <span className="truncate font-mono text-[11px] leading-4 text-dim">{r.key}{r.roles > 0 && <span className="ml-1.5 font-sans">{t('list.roles', { count: r.roles })}</span>}</span>
                    </span>
                    {r.summary.source !== 'builtin' && <SourceBadge source={r.summary.source} />}
                  </button>
                </li>
              ))}
            </ul>
          </div>
        ))}
      </div>
    </div>
  );
}

/**
 * Component recognition, opened from the topology toolbar or a node: the families on the left, the
 * chosen one's rules on the right (one at a time on a narrow screen). Keep it mounted once.
 */
export function ComponentsDrawer() {
  const { t } = useTranslation('topoRules');
  const request = useComponentsRequest();
  const kept = useKept<ComponentsRequest>(request);
  const canEdit = useCanEditCatalog(componentsDir);
  const { rows, pending, error } = useRows();
  const [selected, setSelected] = useState<string | null>(null);
  const [creating, setCreating] = useState<Partial<ComponentFamily> | null>(null);
  const [probe, setProbe] = useState<ComponentsRequest['probe']>();
  // On a narrow screen the list and the editor take turns.
  const [showList, setShowList] = useState(true);
  useEffect(() => {
    if (!request) return;
    setProbe(request.probe);
    if (request.create) { setCreating(request.create); setSelected(null); setShowList(false); return; }
    setCreating(null);
    setSelected(request.family ?? null);
    setShowList(!request.family);
  }, [request]);
  useEffect(() => {
    if (request && !selected && !creating && rows.length) setSelected(rows.find(r => r.kind === 'middleware')?.key ?? rows[0].key);
  }, [request, selected, creating, rows]);

  const pick = (key: string) => { setCreating(null); setProbe(undefined); setSelected(key); setShowList(false); };
  const editor = creating
    ? <ComponentEditor key={`new-${kept?.seq}`} familyKey={null} create={creating} probe={probe} onBack={() => setShowList(true)} onCreated={key => { setCreating(null); setSelected(key); }} />
    : selected
      ? <ComponentEditor key={selected} familyKey={selected} probe={probe} onBack={() => setShowList(true)} onCreated={() => {}} />
      : null;

  return (
    <Drawer open={request != null} onClose={closeComponents} width="w-[min(1080px,100vw)]"
      title={t('title')} meta={<span className="text-[13px] text-muted">{error ? <span className="text-bad">{error.message}</span> : t('list.count', { count: rows.length })}</span>}>
      <div className="flex h-full min-h-0">
        <aside className={cx('h-full w-full shrink-0 border-r border-panel-2 md:block md:w-[300px]', showList ? 'block' : 'hidden')}>
          <List rows={rows} selected={creating ? null : selected} onSelect={pick} canEdit={canEdit} pending={pending}
            onCreate={() => { setProbe(undefined); setCreating({}); setSelected(null); setShowList(false); }} />
        </aside>
        <div className={cx('min-w-0 flex-1 overflow-y-auto overscroll-contain md:block', showList ? 'hidden' : 'block')}>
          <div key={creating ? 'new' : selected ?? ''} className="page-enter min-h-full">{editor}</div>
        </div>
      </div>
    </Drawer>
  );
}
