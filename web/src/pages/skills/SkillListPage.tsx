import { ArrowDownWideNarrow } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, Navigate, useLocation, useNavigate } from 'react-router';
import { useMe } from '../../lib/session';
import { Badge, Button, EmptyState, PageHeader, PinnedPage, Tooltip, useKept } from '../../ui';
import { SearchBox } from '../mcp/parts';
import { useSkills, type Skill } from './api';
import { FromChangeBadge, SourceTag, StateText, ToolTags, useCategoryLabel, useIsAdmin } from './parts';
import { SkillDrawer } from './SkillDrawer';
import { SkillEditor } from './SkillEditor';
import { UploadDialog } from './UploadDialog';

type Source = 'all' | 'builtin' | 'user';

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

function SkillCard({ skill, selected, canViewRevision, onOpen }: { skill: Skill; selected: boolean; canViewRevision: boolean; onOpen: () => void }) {
  const { t } = useTranslation('skills', { keyPrefix: 'list' });
  const { t: tc } = useTranslation('skills');
  const title = skill.display_title || skill.title || skill.name;
  const revisionId = skill.change_revision ?? 0;
  return (
    <article
      className={`motion-fast relative flex flex-col gap-2.5 rounded-[10px] border bg-panel px-4 py-3.5 transition-[border-color,background-color,translate,box-shadow]
        hover:-translate-y-px hover:shadow-xl hover:shadow-black/40
        ${selected ? 'border-accent/70 bg-selected' : 'border-line hover:border-line-strong'}`}
    >
      <div className="flex items-start gap-2">
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2">
            <h2 className="min-w-0 truncate text-[15px] font-semibold leading-[22px]">
              {/* The whole card is the click target; the button is what keyboard and screen readers reach. */}
              <button
                type="button" onClick={onOpen} aria-label={t('view', { name: title })}
                className="text-left after:absolute after:inset-0 after:rounded-[10px] after:content-[''] focus-visible:outline-none focus-visible:after:outline-2 focus-visible:after:outline-offset-2 focus-visible:after:outline-accent-fg"
              >
                {title}
              </button>
            </h2>
            {skill.skill_tools.length > 0 && (
              <Badge tone="neutral">{t('toolCount', { count: skill.skill_tools.length })}</Badge>
            )}
          </div>
          {title !== skill.name && <p className="m-0 mt-0.5 truncate font-mono text-xs leading-4 text-dim">{skill.name}</p>}
        </div>
        <div className="flex shrink-0 items-center gap-1.5">
          <FromChangeBadge revision={skill.change_revision} />
          <SourceTag source={skill.source} />
        </div>
      </div>
      <p
        title={skill.display_description || skill.description}
        className="line-clamp-2 min-h-10 text-[13px] leading-5 text-muted"
      >
        {skill.display_description || skill.description}
      </p>
      <ToolTags tools={skill.tools} max={3} />
      <div className="mt-auto flex items-center gap-3 pt-1 text-xs text-dim">
        <StateText skill={skill} />
        {revisionId > 0 && canViewRevision && (
          <Link
            to={`/change-skills/${revisionId}`}
            onClick={event => event.stopPropagation()}
            className="relative z-10 text-accent-fg hover:underline"
          >
            {tc('source.viewRevision')}
          </Link>
        )}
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

/** `/skills/:name`, `/skills/:name/edit` and `/skills/new` are this page with a drawer open, so a link opens the right one. */
const routePattern = /^\/skills(?:\/(?:(new)|(?!new(?:\/|$)|upload(?:\/|$))([^/]+?)(\/edit)?))?\/?$/;

function decodeSegment(raw: string | undefined): string | null {
  if (!raw) return null;
  try {
    return decodeURIComponent(raw);
  } catch {
    return null;
  }
}

export function SkillListPage() {
  const { t, i18n } = useTranslation('skills');
  const categoryLabel = useCategoryLabel();
  const skills = useSkills();
  const isAdmin = useIsAdmin();
  const meRole = useMe().data?.role;
  const canViewRevision = meRole === 'admin' || meRole === 'operator';
  const navigate = useNavigate();
  const location = useLocation();
  const [query, setQuery] = useState('');
  const [source, setSource] = useState<Source>('all');
  const [category, setCategory] = useState('');
  const [byUses, setByUses] = useState(false);
  const [uploading, setUploading] = useState<{ key: number; open: boolean } | null>(null);

  const route = routePattern.exec(location.pathname);
  const openName = decodeSegment(route?.[2]);
  const badRoute = !route || (route[2] !== undefined && (!openName || openName === 'new' || openName === 'upload'));
  const editing = route?.[1] ? 'new' : route?.[3] ? openName : null;
  const keptName = useKept(openName);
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
  const builtinCount = items.filter(item => item.source === 'builtin').length;
  const userCount = items.length - builtinCount;
  const needle = query.trim().toLowerCase();
  const shown = useMemo(() => {
    const matched = items.filter(item => {
      if (source === 'builtin' && item.source !== 'builtin') return false;
      if (source === 'user' && item.source !== 'user') return false;
      if (category && item.category !== category) return false;
      if (!needle) return true;
      return [
        item.name,
        item.title,
        item.display_title,
        item.description,
        item.display_description,
        categoryLabel(item.category),
        ...item.tools,
        ...item.skill_tools.flatMap(tool => [tool.name, tool.title, tool.component]),
      ].some(text => text.toLowerCase().includes(needle));
    });
    const labelOf = (skill: Skill) => skill.display_title || skill.title || skill.name;
    return [...matched].sort((a, b) =>
      byUses
        ? b.uses - a.uses || labelOf(a).localeCompare(labelOf(b), i18n.language)
        : labelOf(a).localeCompare(labelOf(b), i18n.language),
    );
  }, [items, source, category, needle, byUses, categoryLabel, i18n.language]);

  if (badRoute) return <Navigate to="/skills" replace />;

  function pick(next: Source, nextCategory = '') {
    setSource(next);
    setCategory(nextCategory);
  }

  return (
    <PinnedPage
      header={(
        <>
          <PageHeader
            title={t('title')}
            actions={isAdmin && (
              <>
                <Button onClick={() => setUploading({ key: Date.now(), open: true })}>{t('upload.button')}</Button>
                <Button variant="primary" onClick={() => void navigate('/skills/new')}>{t('newButton')}</Button>
              </>
            )}
          />
          {items.length > 0 && (
            <div className="flex flex-col gap-2">
              <div className="flex flex-wrap items-center gap-2">
                <SearchBox value={query} onChange={setQuery} label={t('list.searchLabel')} placeholder={t('list.searchPlaceholder')} className="w-[260px] max-w-full" />
                <Chip active={source === 'all' && !category} onClick={() => pick('all')}>{t('list.chipAll', { count: items.length })}</Chip>
                <Chip active={source === 'builtin' && !category} onClick={() => pick('builtin')}>{t('list.chipBuiltin', { count: builtinCount })}</Chip>
                <Chip active={source === 'user' && !category} onClick={() => pick('user')}>{t('list.chipUser', { count: userCount })}</Chip>
                <Tooltip content={t('list.sortByUses')}>
                  <button
                    type="button" aria-pressed={byUses} onClick={() => setByUses(!byUses)} aria-label={t('list.sortByUses')}
                    className={`motion-fast ml-auto inline-flex size-[30px] items-center justify-center rounded-lg transition-[background-color,color] ${byUses ? 'bg-accent-soft text-accent-text' : 'text-dim hover:bg-panel hover:text-fg'}`}
                  >
                    <ArrowDownWideNarrow size={15} aria-hidden />
                  </button>
                </Tooltip>
              </div>
              {categories.length > 0 && (
                <div className="flex flex-wrap items-center gap-1.5">
                  {categories.map(name => <Chip key={name} active={category === name} onClick={() => pick('all', category === name ? '' : name)}>{categoryLabel(name)}</Chip>)}
                </div>
              )}
            </div>
          )}
        </>
      )}
    >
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
        shown.length === 0 ? (
          <div className="rounded-[10px] border border-line bg-panel">
            <EmptyState title={t('list.noMatch')} action={<Button size="sm" onClick={() => { setQuery(''); pick('all'); }}>{t('list.clearFilters')}</Button>} />
          </div>
        ) : (
          <div className="pt-0.5 grid gap-3.5 [grid-template-columns:repeat(auto-fill,minmax(300px,1fr))]">
            {shown.map(skill => (
              <SkillCard
                key={skill.name}
                skill={skill}
                selected={skill.name === openName}
                canViewRevision={canViewRevision}
                onOpen={() => void navigate(`/skills/${encodeURIComponent(skill.name)}`)}
              />
            ))}
          </div>
        )
      )}

      {keptName && <SkillDrawer name={keptName} open={!!openName} onClose={() => void navigate('/skills')} />}
      {keptEditing && (
        <SkillEditor
          key={session} name={keptEditing === 'new' ? undefined : keptEditing} open={!!editing} categories={categories}
          onClose={() => void navigate(keptEditing === 'new' ? '/skills' : `/skills/${encodeURIComponent(keptEditing)}`)}
          onSaved={saved => void navigate(`/skills/${encodeURIComponent(saved.name)}`, { replace: true })}
        />
      )}
      {uploading && <UploadDialog key={uploading.key} open={uploading.open} onDone={() => setUploading({ ...uploading, open: false })} />}
    </PinnedPage>
  );
}
