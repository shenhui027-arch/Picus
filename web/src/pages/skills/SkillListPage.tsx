import { ArrowDownWideNarrow, Search } from 'lucide-react';
import { useMemo, useState } from 'react';
import { Navigate, useLocation, useNavigate } from 'react-router';
import { Button, EmptyState, PageHeader } from '../../ui';
import { useKept } from '../../ui/Drawer';
import { ease } from '../mcp/parts';
import { downloadExport, useSkills, type Skill } from './api';
import { ImportDialog } from './ImportDialog';
import { SkillDrawer } from './SkillDrawer';
import { SkillEditor } from './SkillEditor';
import { SourceTag, StateText, ToolTags, useCanOperate } from './parts';
import { strings as s } from './strings';

type Source = 'all' | 'builtin' | 'custom';

function Chip({ active, onClick, children }: { active: boolean; onClick: () => void; children: string }) {
  return (
    <button
      type="button" aria-pressed={active} onClick={onClick}
      className={`h-[30px] rounded-full border px-3 text-[13px] font-medium transition-[background-color,border-color,color,scale] ${ease} active:scale-[0.97]
        ${active ? 'border-accent bg-accent-soft text-accent-text' : 'border-line-strong text-muted hover:bg-panel hover:text-fg'}`}
    >
      {children}
    </button>
  );
}

function SkillCard({ skill, selected, onOpen }: { skill: Skill; selected: boolean; onOpen: () => void }) {
  return (
    <article
      className={`relative flex flex-col gap-2.5 rounded-[10px] border bg-panel px-4 py-3.5 transition-[border-color,background-color,translate,box-shadow] ${ease}
        hover:-translate-y-px hover:shadow-[0_8px_24px_-12px_rgb(0_0_0/0.6)] motion-reduce:hover:translate-y-0
        ${selected ? 'border-accent/70 bg-selected' : 'border-line hover:border-line-strong'}`}
    >
      <div className="flex items-center gap-2">
        <h2 className="min-w-0 flex-1 truncate text-[15px] font-semibold leading-[22px]">
          {/* The whole card is the click target; the button is what keyboard and screen readers reach. */}
          <button
            type="button" onClick={onOpen} aria-label={s.viewSkill(skill.name)}
            className="text-left after:absolute after:inset-0 after:rounded-[10px] after:content-[''] focus-visible:outline-none focus-visible:after:outline-2 focus-visible:after:outline-offset-2 focus-visible:after:outline-accent-fg"
          >
            {skill.name}
          </button>
        </h2>
        <SourceTag builtin={skill.builtin} />
      </div>
      <p className="line-clamp-2 min-h-10 text-[13px] leading-5 text-muted">{skill.description}</p>
      <ToolTags tools={skill.tools} max={3} />
      <div className="mt-auto flex items-center gap-3 pt-1 text-xs text-dim">
        <StateText skill={skill} />
        <span className="ml-auto tabular-nums">{s.usedTimes(skill.uses)}</span>
      </div>
    </article>
  );
}

function SkeletonCards() {
  return (
    <div aria-hidden className="grid gap-3.5 [grid-template-columns:repeat(auto-fill,minmax(300px,1fr))]">
      {Array.from({ length: 6 }, (_, index) => (
        <div key={index} className="flex h-[150px] flex-col gap-3 rounded-[10px] border border-line bg-panel px-4 py-4">
          <span className="h-4 w-2/5 animate-pulse rounded bg-panel-2 motion-reduce:animate-none" />
          <span className="h-3 w-full animate-pulse rounded bg-panel-2/70 motion-reduce:animate-none" />
          <span className="h-3 w-3/4 animate-pulse rounded bg-panel-2/70 motion-reduce:animate-none" />
          <span className="mt-auto h-3 w-1/3 animate-pulse rounded bg-panel-2 motion-reduce:animate-none" />
        </div>
      ))}
    </div>
  );
}

/** `/skills/:id`, `/skills/:id/edit` and `/skills/new` are this page with a drawer open, so a link opens the right one. */
const routePattern = /^\/skills(?:\/(?:(new)|(\d+)(\/edit)?))?\/?$/;

export function SkillListPage() {
  const skills = useSkills();
  const canOperate = useCanOperate();
  const navigate = useNavigate();
  const location = useLocation();
  const [query, setQuery] = useState('');
  const [source, setSource] = useState<Source>('all');
  const [category, setCategory] = useState('');
  const [byUses, setByUses] = useState(false);
  const [importing, setImporting] = useState<{ key: number; open: boolean } | null>(null);
  const [exportError, setExportError] = useState('');

  const route = routePattern.exec(location.pathname);
  const openID = route?.[2] ?? null;
  const editing = route?.[1] ? 'new' : route?.[3] ? openID : null;
  const keptID = useKept(openID);
  const keptEditing = useKept(editing);
  // Each opening of the editor is a fresh form, even for the same skill.
  const [lastEditing, setLastEditing] = useState(editing);
  const [session, setSession] = useState(0);
  if (editing !== lastEditing) {
    setLastEditing(editing);
    if (editing) setSession(session + 1);
  }

  const items = useMemo(() => skills.data?.items ?? [], [skills.data]);
  const categories = useMemo(() => [...new Set(items.map(item => item.category).filter(Boolean))].sort(), [items]);
  const builtinCount = items.filter(item => item.builtin).length;
  const needle = query.trim().toLowerCase();
  const shown = useMemo(() => {
    const matched = items.filter(item => {
      if (source === 'builtin' && !item.builtin) return false;
      if (source === 'custom' && item.builtin) return false;
      if (category && item.category !== category) return false;
      if (!needle) return true;
      return [item.name, item.description, ...item.tools].some(text => text.toLowerCase().includes(needle));
    });
    // The server already returns them by uses; the toggle re-sorts so ties and a refetch stay stable.
    return byUses ? [...matched].sort((a, b) => b.uses - a.uses || a.name.localeCompare(b.name)) : matched;
  }, [items, source, category, needle, byUses]);

  if (!route) return <Navigate to="/skills" replace />;

  function pick(next: Source, nextCategory = '') {
    setSource(next);
    setCategory(nextCategory);
  }

  async function exportCustom() {
    setExportError('');
    try {
      await downloadExport([]);
    } catch (error) {
      setExportError(error instanceof Error ? error.message : s.exportFailedShort);
    }
  }

  return (
    <div className="flex flex-col gap-4 px-7 py-5">
      <PageHeader
        title={s.title}
        actions={canOperate && (
          <>
            <Button onClick={() => setImporting({ key: Date.now(), open: true })}>{s.importButton}</Button>
            <Button variant="primary" onClick={() => void navigate('/skills/new')}>{s.newButton}</Button>
          </>
        )}
      />

      {skills.isPending && <SkeletonCards />}
      {skills.isError && (
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState tone="bad" title={s.loadFailed} action={<Button size="sm" onClick={() => void skills.refetch()}>{s.retry}</Button>}>{skills.error.message}</EmptyState>
        </div>
      )}
      {skills.data && items.length === 0 && (
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState title={s.emptyTitle} action={canOperate ? <Button size="sm" onClick={() => void navigate('/skills/new')}>{s.newButton}</Button> : undefined} />
        </div>
      )}
      {items.length > 0 && (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <label className={`flex h-8 w-[260px] max-w-full items-center gap-2 rounded-lg border border-line-strong bg-panel px-2.5 transition-[border-color] ${ease} focus-within:border-accent-fg/60`}>
              <Search size={14} aria-hidden className="shrink-0 text-dim" />
              <span className="sr-only">{s.searchLabel}</span>
              <input
                type="search" value={query} onChange={event => setQuery(event.target.value)} placeholder={s.searchPlaceholder}
                className="min-w-0 flex-1 border-0 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim"
              />
            </label>
            <Chip active={source === 'all' && !category} onClick={() => pick('all')}>{s.chipAll(items.length)}</Chip>
            <Chip active={source === 'builtin' && !category} onClick={() => pick('builtin')}>{s.chipBuiltin(builtinCount)}</Chip>
            <Chip active={source === 'custom' && !category} onClick={() => pick('custom')}>{s.chipCustom(items.length - builtinCount)}</Chip>
            <span aria-hidden className="mx-1 h-4 w-px bg-line-strong" />
            {categories.map(name => <Chip key={name} active={category === name} onClick={() => pick('all', category === name ? '' : name)}>{name}</Chip>)}
            <button
              type="button" aria-pressed={byUses} onClick={() => setByUses(!byUses)} aria-label={s.sortByUses} title={s.sortByUses}
              className={`ml-auto inline-flex size-[30px] items-center justify-center rounded-lg transition-[background-color,color] ${ease} ${byUses ? 'bg-accent-soft text-accent-text' : 'text-dim hover:bg-panel hover:text-fg'}`}
            >
              <ArrowDownWideNarrow size={15} aria-hidden />
            </button>
          </div>
          {shown.length === 0 ? (
            <div className="rounded-[10px] border border-line bg-panel">
              <EmptyState title={s.noMatchTitle} action={<Button size="sm" onClick={() => { setQuery(''); pick('all'); }}>{s.clearFilters}</Button>} />
            </div>
          ) : (
            <div className="grid gap-3.5 [grid-template-columns:repeat(auto-fill,minmax(300px,1fr))]">
              {shown.map(skill => <SkillCard key={skill.id} skill={skill} selected={String(skill.id) === openID} onOpen={() => void navigate(`/skills/${skill.id}`)} />)}
            </div>
          )}
          {canOperate && (
            <div className="flex flex-wrap items-center gap-3 text-xs">
              <button type="button" aria-label={s.exportCustomLabel} onClick={() => void exportCustom()} className="text-accent-fg hover:underline">{s.exportCustom}</button>
              {exportError && <span role="alert" className="text-bad">{exportError}</span>}
            </div>
          )}
        </>
      )}

      {keptID && <SkillDrawer id={keptID} open={!!openID} onClose={() => void navigate('/skills')} />}
      {keptEditing && (
        <SkillEditor
          key={session} id={keptEditing === 'new' ? undefined : keptEditing} open={!!editing} categories={categories}
          onClose={() => void navigate(keptEditing === 'new' ? '/skills' : `/skills/${keptEditing}`)}
          onSaved={saved => void navigate(`/skills/${saved.id}`, { replace: true })}
        />
      )}
      {importing && <ImportDialog key={importing.key} open={importing.open} onDone={() => setImporting({ ...importing, open: false })} />}
    </div>
  );
}
