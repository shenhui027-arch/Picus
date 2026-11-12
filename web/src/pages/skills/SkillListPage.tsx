import { useMemo, useState } from 'react';
import { Link, useNavigate } from 'react-router';
import { Button, EmptyState, Page, PageHeader } from '../../ui';
import { downloadExport, useSkills, type Skill } from './api';
import { ImportDialog } from './ImportDialog';
import { SourceTag, StateText, ToolTags, useCanOperate } from './parts';
import { strings as s } from './strings';

type Source = 'all' | 'builtin' | 'custom';

function Chip({ active, onClick, children }: { active: boolean; onClick: () => void; children: string }) {
  return (
    <button
      type="button" aria-pressed={active} onClick={onClick}
      className={`h-[30px] rounded-full border px-3 text-[13px] font-medium ${active ? 'border-accent bg-accent-soft text-accent-text' : 'border-line-strong text-muted hover:bg-panel'}`}
    >
      {children}
    </button>
  );
}

function SkillCard({ skill }: { skill: Skill }) {
  return (
    <article className="relative flex flex-col gap-2 rounded-[10px] border border-line bg-panel px-4 py-3.5 focus-within:border-accent hover:border-line-strong">
      <div className="flex items-center gap-2">
        <h2 className="min-w-0 flex-1 text-[15px] font-semibold leading-[22px]">
          {/* The whole card is the click target; the link is what keyboard and screen readers reach. */}
          <Link to={`/skills/${skill.id}`} aria-label={s.viewSkill(skill.name)} className="break-words after:absolute after:inset-0 focus:outline-none">{skill.name}</Link>
        </h2>
        <SourceTag builtin={skill.builtin} />
      </div>
      <p className="line-clamp-2 min-h-10 text-[13px] leading-5 text-muted">{skill.description}</p>
      <ToolTags tools={skill.tools} />
      <div className="mt-auto flex items-center gap-3 border-t border-panel-2 pt-2 text-xs text-dim">
        <span>{s.usedTimes(skill.uses)}</span>
        <span className="min-w-0 truncate">{skill.owner}</span>
        <span className="ml-auto"><StateText skill={skill} /></span>
      </div>
    </article>
  );
}

export function SkillListPage() {
  const skills = useSkills();
  const canOperate = useCanOperate();
  const navigate = useNavigate();
  const [query, setQuery] = useState('');
  const [source, setSource] = useState<Source>('all');
  const [category, setCategory] = useState('');
  const [byUses, setByUses] = useState(false);
  const [importing, setImporting] = useState(false);
  const [exportError, setExportError] = useState('');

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
    <Page>
      <PageHeader
        title={s.title}
        description={`${s.intro}${s.howItWorks}`}
        actions={canOperate && (
          <>
            <Button aria-label={s.importButton} onClick={() => setImporting(true)}>{s.importButton}</Button>
            <Button aria-label={s.newButton} variant="primary" onClick={() => void navigate('/skills/new')}>{s.newButton}</Button>
          </>
        )}
      />

      {skills.isPending && <EmptyState title={s.loading} />}
      {skills.isError && (
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState tone="bad" title={s.loadFailed} action={<Button onClick={() => void skills.refetch()}>{s.retry}</Button>}>{skills.error.message}</EmptyState>
        </div>
      )}
      {skills.data && items.length === 0 && (
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState title={s.emptyTitle}>{s.emptyBody}{canOperate ? s.emptyBodyOperator : ''}</EmptyState>
        </div>
      )}
      {items.length > 0 && (
        <>
          <div className="flex flex-wrap items-center gap-2">
            <label className="flex h-[34px] flex-[0_1_280px] items-center rounded-lg border border-line-strong bg-panel px-3">
              <span className="sr-only">{s.searchLabel}</span>
              <input
                type="search" value={query} onChange={event => setQuery(event.target.value)} placeholder={s.searchPlaceholder}
                className="min-w-0 flex-1 border-0 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim"
              />
            </label>
            <Chip active={source === 'all' && !category} onClick={() => pick('all')}>{s.chipAll(items.length)}</Chip>
            <Chip active={source === 'builtin' && !category} onClick={() => pick('builtin')}>{s.chipBuiltin(builtinCount)}</Chip>
            <Chip active={source === 'custom' && !category} onClick={() => pick('custom')}>{s.chipCustom(items.length - builtinCount)}</Chip>
            {categories.map(name => <Chip key={name} active={category === name} onClick={() => pick('all', category === name ? '' : name)}>{name}</Chip>)}
            <label className="ml-auto inline-flex items-center gap-2 text-xs text-dim">
              <input type="checkbox" checked={byUses} onChange={event => setByUses(event.target.checked)} className="accent-accent" />{s.sortByUses}
            </label>
          </div>
          {shown.length === 0 ? (
            <div className="rounded-[10px] border border-line bg-panel">
              <EmptyState title={s.noMatchTitle}>{s.noMatchBody}</EmptyState>
            </div>
          ) : (
            <div className="grid gap-3.5 [grid-template-columns:repeat(auto-fill,minmax(320px,1fr))]">
              {shown.map(skill => <SkillCard key={skill.id} skill={skill} />)}
            </div>
          )}
          <div className="flex flex-wrap items-center gap-3 text-xs text-dim">
            <span>{s.usesNote}</span>
            <button type="button" aria-label={s.exportCustomLabel} onClick={() => void exportCustom()} className="text-accent-fg hover:underline">{s.exportCustom}</button>
            {exportError && <span role="alert" className="text-bad">{exportError}</span>}
          </div>
        </>
      )}
      {importing && <ImportDialog onDone={() => setImporting(false)} />}
    </Page>
  );
}
