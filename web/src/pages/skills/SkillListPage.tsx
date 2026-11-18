import { ArrowDownWideNarrow } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Navigate, useLocation, useNavigate } from 'react-router';
import { Button, EmptyState, PageHeader, toast, Tooltip, useKept } from '../../ui';
import { SearchBox } from '../mcp/parts';
import { downloadExport, useSkills, type Skill } from './api';
import { ImportDialog } from './ImportDialog';
import { SkillDrawer } from './SkillDrawer';
import { SkillEditor } from './SkillEditor';
import { SourceTag, StateText, ToolTags, useCategoryLabel, useIsAdmin } from './parts';

type Source = 'all' | 'builtin' | 'custom';

function Chip({ active, onClick, children }: { active: boolean; onClick: () => void; children: string }) {
  return (
    <button
      type="button" aria-pressed={active} onClick={onClick}
      className={`motion-fast h-[30px] rounded-full border px-3 text-[13px] font-medium transition-[background-color,border-color,color,scale] active:scale-[0.97]
        ${active ? 'border-accent bg-accent-soft text-accent-text' : 'border-line-strong text-muted hover:bg-panel hover:text-fg'}`}
    >
      {children}
    </button>
  );
}

function SkillCard({ skill, selected, onOpen }: { skill: Skill; selected: boolean; onOpen: () => void }) {
  const { t } = useTranslation('skills', { keyPrefix: 'list' });
  return (
    <article
      className={`motion-fast relative flex flex-col gap-2.5 rounded-[10px] border bg-panel px-4 py-3.5 transition-[border-color,background-color,translate,box-shadow]
        hover:-translate-y-px hover:shadow-xl hover:shadow-black/40
        ${selected ? 'border-accent/70 bg-selected' : 'border-line hover:border-line-strong'}`}
    >
      <div className="flex items-center gap-2">
        <h2 className="min-w-0 flex-1 truncate text-[15px] font-semibold leading-[22px]">
          {/* The whole card is the click target; the button is what keyboard and screen readers reach. */}
          <button
            type="button" onClick={onOpen} aria-label={t('view', { name: skill.display_name || skill.name })}
            className="text-left after:absolute after:inset-0 after:rounded-[10px] after:content-[''] focus-visible:outline-none focus-visible:after:outline-2 focus-visible:after:outline-offset-2 focus-visible:after:outline-accent-fg"
          >
            {skill.display_name || skill.name}
          </button>
        </h2>
        <SourceTag builtin={skill.builtin} />
      </div>
      <p className="line-clamp-2 min-h-10 text-[13px] leading-5 text-muted">{skill.display_description || skill.description}</p>
      <ToolTags tools={skill.tools} max={3} />
      <div className="mt-auto flex items-center gap-3 pt-1 text-xs text-dim">
        <StateText skill={skill} />
        <span className="ml-auto tabular-nums">{t('usedTimes', { count: skill.uses })}</span>
      </div>
    </article>
  );
}

function SkeletonCards() {
  return (
    <div aria-hidden className="grid gap-3.5 [grid-template-columns:repeat(auto-fill,minmax(300px,1fr))]">
      {Array.from({ length: 6 }, (_, index) => (
        <div key={index} className="flex h-[150px] flex-col gap-3 rounded-[10px] border border-line bg-panel px-4 py-4">
          <span className="ui-skeleton h-4 w-2/5 rounded" />
          <span className="ui-skeleton h-3 w-full rounded" />
          <span className="ui-skeleton h-3 w-3/4 rounded" />
          <span className="ui-skeleton mt-auto h-3 w-1/3 rounded" />
        </div>
      ))}
    </div>
  );
}

/** `/skills/:id`, `/skills/:id/edit` and `/skills/new` are this page with a drawer open, so a link opens the right one. */
const routePattern = /^\/skills(?:\/(?:(new)|(\d+)(\/edit)?))?\/?$/;

export function SkillListPage() {
  const { t, i18n } = useTranslation('skills');
  const categoryLabel = useCategoryLabel();
  const skills = useSkills();
  const isAdmin = useIsAdmin();
  const navigate = useNavigate();
  const location = useLocation();
  const [query, setQuery] = useState('');
  const [source, setSource] = useState<Source>('all');
  const [category, setCategory] = useState('');
  const [byUses, setByUses] = useState(false);
  const [importing, setImporting] = useState<{ key: number; open: boolean } | null>(null);
  const [exporting, setExporting] = useState(false);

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
  if (skills.data && category && !categories.includes(category)) setCategory('');
  const builtinCount = items.filter(item => item.builtin).length;
  const customCount = items.length - builtinCount;
  const needle = query.trim().toLowerCase();
  const shown = useMemo(() => {
    const matched = items.filter(item => {
      if (source === 'builtin' && !item.builtin) return false;
      if (source === 'custom' && item.builtin) return false;
      if (category && item.category !== category) return false;
      if (!needle) return true;
      return [item.name, item.description, item.display_name ?? '', item.display_description ?? '', categoryLabel(item.category), ...item.tools]
        .some(text => text.toLowerCase().includes(needle));
    });
    const labelOf = (skill: Skill) => skill.display_name || skill.name;
    return [...matched].sort((a, b) =>
      byUses
        ? b.uses - a.uses || labelOf(a).localeCompare(labelOf(b), i18n.language)
        : labelOf(a).localeCompare(labelOf(b), i18n.language),
    );
  }, [items, source, category, needle, byUses, categoryLabel, i18n.language]);

  if (!route) return <Navigate to="/skills" replace />;

  function pick(next: Source, nextCategory = '') {
    setSource(next);
    setCategory(nextCategory);
  }

  async function exportCustom() {
    if (exporting) return;
    setExporting(true);
    try {
      await downloadExport([]);
    } catch (error) {
      toast({ title: t('list.exportFailed'), description: error instanceof Error ? error.message : undefined, tone: 'bad' });
    } finally {
      setExporting(false);
    }
  }

  return (
    <div className="flex flex-col gap-4 px-7 py-5">
      <PageHeader
        title={t('title')}
        actions={(customCount > 0 || isAdmin) && (
          <>
            {customCount > 0 && (
              <Button disabled={exporting} aria-label={t('list.exportCustomLabel')} onClick={() => void exportCustom()}>
                {t('list.exportCustom')}
              </Button>
            )}
            {isAdmin && (
              <>
                <Button onClick={() => setImporting({ key: Date.now(), open: true })}>{t('importButton')}</Button>
                <Button variant="primary" onClick={() => void navigate('/skills/new')}>{t('newButton')}</Button>
              </>
            )}
          </>
        )}
      />

      {skills.isPending && <SkeletonCards />}
      {skills.isError && (
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState tone="bad" title={t('list.loadFailed')} action={<Button size="sm" onClick={() => void skills.refetch()}>{t('retry')}</Button>}>{skills.error.message}</EmptyState>
        </div>
      )}
      {skills.data && items.length === 0 && (
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState title={t('list.emptyTitle')} action={isAdmin ? <Button size="sm" onClick={() => void navigate('/skills/new')}>{t('newButton')}</Button> : undefined} />
        </div>
      )}
      {items.length > 0 && (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <SearchBox value={query} onChange={setQuery} label={t('list.searchLabel')} placeholder={t('list.searchPlaceholder')} className="w-[260px] max-w-full" />
            <Chip active={source === 'all' && !category} onClick={() => pick('all')}>{t('list.chipAll', { count: items.length })}</Chip>
            <Chip active={source === 'builtin' && !category} onClick={() => pick('builtin')}>{t('list.chipBuiltin', { count: builtinCount })}</Chip>
            <Chip active={source === 'custom' && !category} onClick={() => pick('custom')}>{t('list.chipCustom', { count: customCount })}</Chip>
            <span aria-hidden className="mx-1 h-4 w-px bg-line-strong" />
            {categories.map(name => <Chip key={name} active={category === name} onClick={() => pick('all', category === name ? '' : name)}>{categoryLabel(name)}</Chip>)}
            <Tooltip content={t('list.sortByUses')}>
              <button
                type="button" aria-pressed={byUses} onClick={() => setByUses(!byUses)} aria-label={t('list.sortByUses')}
                className={`motion-fast ml-auto inline-flex size-[30px] items-center justify-center rounded-lg transition-[background-color,color] ${byUses ? 'bg-accent-soft text-accent-text' : 'text-dim hover:bg-panel hover:text-fg'}`}
              >
                <ArrowDownWideNarrow size={15} aria-hidden />
              </button>
            </Tooltip>
          </div>
          {shown.length === 0 ? (
            <div className="rounded-[10px] border border-line bg-panel">
              <EmptyState title={t('list.noMatch')} action={<Button size="sm" onClick={() => { setQuery(''); pick('all'); }}>{t('list.clearFilters')}</Button>} />
            </div>
          ) : (
            <div className="grid gap-3.5 [grid-template-columns:repeat(auto-fill,minmax(300px,1fr))]">
              {shown.map(skill => <SkillCard key={skill.id} skill={skill} selected={String(skill.id) === openID} onOpen={() => void navigate(`/skills/${skill.id}`)} />)}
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
