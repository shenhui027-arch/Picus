import { ChevronRight, FileCode2, Folder } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useParams, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { Button, EmptyState, Expand, Page, PageHeader, Panel, PinnedPage } from '../../ui';
import { codeLink, shortCommit, useCodeFile, useCodeTree, useRepos } from './api';
import { CodeView, parseLines } from './CodeView';
import { actionLink, RowsSkeleton } from './common';
import { SymbolsPane } from './SymbolsPane';

const treeRow = 'motion-fast flex min-w-0 items-center gap-1.5 rounded-md py-1 pr-2 text-[13px] no-underline transition-colors';

/**
 * One folder of the tree, read when it is opened. Folders on the way to the open file start open.
 * `rev` is what the links carry, so a page opened at a commit stays at it file after file.
 */
function TreeDir({ repo, rev, dir, current, depth }: { repo: number; rev: string; dir: string; current: string; depth: number }) {
  const tree = useCodeTree(repo, rev, dir);
  const { t } = useTranslation('knowledge');
  if (tree.isPending) return <div className="px-2"><RowsSkeleton rows={depth === 0 ? 6 : 2} /></div>;
  if (tree.isError) {
    return (
      <div className="flex items-center gap-2 px-2 py-1 text-[13px] text-bad-text" style={{ paddingLeft: 8 + depth * 14 }}>
        <span className="min-w-0 flex-1">{tree.error.message}</span>
        <Button size="sm" onClick={() => tree.refetch()}>{t('retry')}</Button>
      </div>
    );
  }
  return (
    <ul className="m-0 flex list-none flex-col p-0">
      {tree.data.entries.map(entry => {
        const path = dir ? `${dir}/${entry.name}` : entry.name;
        return entry.dir ? (
          <TreeFolder key={path} repo={repo} rev={rev} path={path} name={entry.name} current={current} depth={depth} />
        ) : (
          <li key={path}>
            <Link
              to={codeLink(repo, rev, path)}
              aria-current={path === current ? 'page' : undefined}
              className={`${treeRow} ${path === current ? 'bg-selected font-semibold text-accent-text' : 'text-fg hover:bg-panel-2'}`}
              style={{ paddingLeft: 8 + depth * 14 + 18 }}
            >
              <FileCode2 size={14} aria-hidden className={path === current ? 'shrink-0 text-accent-fg' : 'shrink-0 text-dim'} />
              <span className="truncate">{entry.name}</span>
            </Link>
          </li>
        );
      })}
      {tree.data.truncated && <li className="px-2 py-1 text-xs text-dim" style={{ paddingLeft: 8 + depth * 14 + 18 }}>{t('code.treeTruncated')}</li>}
    </ul>
  );
}

function TreeFolder({ repo, rev, path, name, current, depth }: { repo: number; rev: string; path: string; name: string; current: string; depth: number }) {
  const onPath = current.startsWith(`${path}/`);
  const [open, setOpen] = useState(onPath);
  // A file opened from elsewhere (a definition in the symbols pane) opens the folders on its way.
  const [shown, setShown] = useState(current);
  if (shown !== current) {
    setShown(current);
    if (onPath && !open) setOpen(true);
  }
  return (
    <li>
      <button type="button" onClick={() => setOpen(!open)} aria-expanded={open} className={`${treeRow} w-full text-left text-fg hover:bg-panel-2`} style={{ paddingLeft: 8 + depth * 14 }}>
        <ChevronRight size={14} aria-hidden className={`motion-fast shrink-0 text-dim transition-transform ${open ? 'rotate-90' : ''}`} />
        <Folder size={14} aria-hidden className="shrink-0 text-dim" />
        <span className="truncate">{name}</span>
      </button>
      <Expand open={open}><TreeDir repo={repo} rev={rev} dir={path} current={current} depth={depth + 1} /></Expand>
    </li>
  );
}

/** The open file: its lines, or why they cannot be shown. */
function FileView({ repo, rev, path, onWord }: { repo: number; rev: string; path: string; onWord: (word: string) => void }) {
  const { t } = useTranslation('knowledge');
  const [params] = useSearchParams();
  const file = useCodeFile(repo, rev, path);
  if (!path) return <EmptyState title={t('code.pickFile')} />;
  if (file.isPending) return <RowsSkeleton rows={8} />;
  if (file.isError) {
    return <EmptyState tone="bad" title={file.error.message} action={<Button onClick={() => file.refetch()}>{t('retry')}</Button>} />;
  }
  if (file.data.too_large) return <EmptyState title={t(file.data.binary ? 'code.binary' : 'code.tooLarge')} />;
  return <CodeView body={file.data.text} lines={parseLines(params.get('lines'))} onWord={onWord} />;
}

/**
 * A source's code at a version, read from its Git server: `?rev=` (a tag, branch or commit; none
 * is the version in use), `?path=` the open file, `?lines=10-48` marked, `?symbol=Name` open in
 * the symbols pane. Report citations link here.
 */
export function CodePage() {
  const { t } = useTranslation('knowledge');
  const id = Number(useParams().id);
  const repo = Number.isInteger(id) && id > 0 ? id : null;
  const [params, setParams] = useSearchParams();
  const rev = params.get('rev') ?? '';
  const path = params.get('path') ?? '';
  const symbol = params.get('symbol');
  const source = useRepos().data?.items.find(r => r.id === repo);
  const root = useCodeTree(repo, rev, '');
  const file = useCodeFile(repo, rev, path);
  const commit = file.data?.commit ?? root.data?.commit ?? '';

  const openSymbol = (name: string | null) =>
    setParams(
      current => {
        const next = new URLSearchParams(current);
        if (name === null) next.delete('symbol');
        else next.set('symbol', name);
        return next;
      },
      { replace: true },
    );

  const version = rev && !/^[0-9a-f]{7,40}$/.test(rev) ? rev : rev ? '' : source?.indexed_version || '';
  if (repo === null || (root.error instanceof ApiError && root.error.code === 'knowledge.repo_source_not_found')) {
    return (
      <Page>
        <Panel><EmptyState title={t('code.notFound')} action={<Link to="/knowledge?tab=repos" className={actionLink}>{t('code.backToRepos')}</Link>} /></Panel>
      </Page>
    );
  }
  return (
    <PinnedPage
      scroll="none"
      header={(
        <PageHeader
          title={source?.name ?? t('code.title')}
          description={
            <span className="break-words">
              {version && <>{version} · </>}
              {commit && <span className="font-mono text-xs" title={commit}>{shortCommit(commit)}</span>}
              {path && <> · <span className="break-all font-mono text-xs">{path}</span></>}
            </span>
          }
          actions={<Link to="/knowledge?tab=repos" className={actionLink}>{t('code.backToRepos')}</Link>}
        />
      )}
    >
      <div className="grid min-h-0 flex-1 gap-4 lg:items-start lg:grid-cols-[240px_minmax(0,1fr)] lg:has-[>aside]:grid-cols-[220px_minmax(0,1fr)_260px] xl:has-[>aside]:grid-cols-[240px_minmax(0,1fr)_300px]">
        <Panel className="max-h-[40vh] overflow-y-auto overscroll-contain p-1.5 lg:max-h-full">
          <TreeDir repo={repo} rev={rev} dir="" current={path} depth={0} />
        </Panel>
        <Panel className="min-w-0 p-3 lg:max-h-full lg:overflow-y-auto lg:overscroll-contain">
          <FileView repo={repo} rev={rev} path={path} onWord={openSymbol} />
        </Panel>
        {file.isSuccess && <SymbolsPane at={{ repo, commit, rev, path }} symbol={symbol} onSymbol={openSymbol} />}
      </div>
    </PinnedPage>
  );
}
