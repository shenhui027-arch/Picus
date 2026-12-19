import { GitBranch, History, Info, MoreHorizontal, Tag } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { errorText } from '../../lib/api';
import { formatNumber } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Ago, Button, ConfirmDialog, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger, EmptyState, IconButton, PageHeader, PinnedPage, Spinner, StatusPill, Swap, Table, TBody, Td, Th, THead, toast, Tooltip, Tr, useKept } from '../../ui';
import { codeLink, shortCommit, useCheckHistory, useDeleteRepo, useRepos, useSyncRepo, isFullRepo, type Repo, type RepoLimits, type RepoSummary } from './api';
import { RepoReason, repoTone, RowsSkeleton, useKnowledgeAccess } from './common';
import { KnowledgeTabs } from './KnowledgeTabs';
import { intervalLabel, RepoDialog } from './RepoDialog';

/** What the index holds: the version (or branch) and commit of the last finished sync, and the version it moves to once a change of version has synced. */
function IndexedAt({ repo }: { repo: Repo }) {
  const { t } = useTranslation('knowledge');
  if (!repo.last_commit) return <span className="text-dim">—</span>;
  const moving = repo.version !== repo.indexed_version;
  // A failed switch leaves some files at the new version: the index is neither one nor the other.
  const stuck = moving && repo.status === 'failed';
  return (
    <span className="flex flex-col leading-5">
      <span>
        <span className="text-fg">{repo.indexed_version || repo.branch}</span>
        <Tooltip content={repo.last_commit}><span tabIndex={0} className="ml-1.5 rounded-sm text-muted">{shortCommit(repo.last_commit)}</span></Tooltip>
      </span>
      {moving && (
        <span className={`ui-reveal ${stuck ? 'text-warn' : 'text-dim'}`}>
          {t(stuck ? 'repos.switchIncomplete' : 'repos.movingTo', { version: repo.version || repo.branch })}
        </span>
      )}
    </span>
  );
}

/** The server capabilities version history needs, in the words an administrator acts on. */
const capabilityName: Record<string, string> = {
  shallow: 'shallow',
  'deepen-not': 'deepen-not',
  filter: 'uploadpack.allowFilter',
  'want-by-hash': 'uploadpack.allowReachableSHA1InWant',
};

/** Whether version history can be read from the source's server, and a re-check for administrators. */
function HistoryState({ repo, canManage }: { repo: Repo; canManage: boolean }) {
  const { t, i18n } = useTranslation('knowledge');
  const check = useCheckHistory();
  const { status, detail } = repo.history;
  const text =
    status === 'ok' ? t('repos.history.ok')
    : status === 'unsupported' ? t('repos.history.unsupported', { missing: new Intl.ListFormat(i18n.language).format(detail.split(',').map(name => capabilityName[name.trim()] ?? name.trim())) })
    : status === 'failed' ? (detail ? t('repos.history.failedReason', { reason: errorText(detail, null, detail) }) : t('repos.history.failed'))
    : t('repos.history.unchecked');
  return (
    <span className={`flex items-center gap-1.5 text-xs leading-[18px] ${status === 'unsupported' || status === 'failed' ? 'text-warn' : 'text-dim'}`}>
      <History size={12} aria-hidden />
      <Swap token={status}><span>{text}</span></Swap>
      {canManage && status !== 'ok' && (
        <button
          type="button"
          disabled={check.isPending}
          onClick={() => check.mutate(repo.id, { onError: error => toast({ title: error.message, tone: 'bad' }) })}
          className="motion-fast inline-flex items-center gap-1 text-accent-fg transition-colors hover:text-fg disabled:opacity-60"
        >
          {check.isPending && <Spinner size={10} />}
          {t('repos.history.check')}
        </button>
      )}
    </span>
  );
}

/** What the last sync left out of the release notes and why, on hover. */
function SkippedTip({ repo, limits }: { repo: Repo; limits: RepoLimits }) {
  const { t } = useTranslation('knowledge');
  const { stats } = repo;
  const lines = [
    ...stats.limits_hit.map(limit => ({ text: t(`repos.skipped.limit_${limit}`, { count: limits[limit] }), strong: true })),
    stats.notes_skipped > 0 && { text: t('repos.skipped.notesSkipped', { count: stats.notes_skipped }), strong: true },
    !!stats.notes_error && { text: t('repos.skipped.notes', { reason: errorText(stats.notes_error, null, stats.notes_error) }), strong: true },
  ].filter(line => !!line);
  if (lines.length === 0) return null;
  const label = lines.map(line => line.text).join('; ');
  return (
    <Tooltip
      content={
        <ul className="m-0 flex list-none flex-col gap-0.5 p-0">
          {lines.map(line => <li key={line.text} className={line.strong ? '' : 'text-muted'}>{line.text}</li>)}
        </ul>
      }
    >
      <button type="button" aria-label={label} className="motion-fast grid size-6 shrink-0 place-items-center rounded-md text-dim transition-colors hover:text-fg">
        <Info size={15} aria-hidden />
      </button>
    </Tooltip>
  );
}

/** The code graph in one line: files and symbols, and, on hover, what each language has. */
function GraphLine({ repo }: { repo: Repo }) {
  const { t } = useTranslation('knowledge');
  const graph = repo.graph;
  if (!graph) {
    return <span className="mt-0.5 block text-xs font-normal leading-[18px] text-dim">{t('graph.title')} · {repo.stats.graph_error ? <RepoReason code={repo.stats.graph_error} /> : t('graph.none')}</span>;
  }
  const s = graph.stats;
  const languages = Object.entries(s.languages).filter(([lang]) => lang !== '').sort((a, b) => b[1].files - a[1].files);
  return (
    <Tooltip
      content={
        <ul className="m-0 flex list-none flex-col gap-0.5 p-0 text-xs">
          {languages.map(([lang, l]) => (
            <li key={lang} className="flex gap-3 tabular-nums">
              <span className="w-20 font-mono">{lang}</span>
              <span>{t('graph.files')} {formatNumber(l.files)}</span>
              <span>{t('graph.symbols')} {formatNumber(l.symbols)}</span>
              <span>{l.calls > 0 ? `${t('graph.calls')} ${formatNumber(l.calls)}` : t('graph.noCalls')}</span>
            </li>
          ))}
        </ul>
      }
    >
      <span tabIndex={0} className="mt-0.5 block w-fit text-xs font-normal leading-[18px] text-muted tabular-nums">
        {t('graph.title')} · {t('graph.files')} {formatNumber(s.files)} · {t('graph.symbols')} {formatNumber(s.symbols)} · <span className="font-mono">{shortCommit(graph.commit)}</span>
        {repo.stats.graph_error && <> · <RepoReason code={repo.stats.graph_error} className="text-warn" /></>}
      </span>
    </Tooltip>
  );
}

function RepoRow({ repo, limits, timezone, canManage, onEdit, onDelete }: { repo: Repo; limits: RepoLimits; timezone: string | undefined; canManage: boolean; onEdit: () => void; onDelete: () => void }) {
  const { t } = useTranslation('knowledge');
  const sync = useSyncRepo();
  const syncing = repo.status === 'syncing';
  const td = 'py-2.5 align-top';

  return (
    <Tr>
      <Td className={`${td} font-semibold`}>
        <span className="flex items-center gap-2">
          <Tooltip content={t('code.browse')}><Link to={codeLink(repo.id, '', '')} className="motion-fast text-fg no-underline transition-colors hover:text-accent-fg">{repo.name}</Link></Tooltip>
        </span>
        <GraphLine repo={repo} />
      </Td>
      <Td className={td}>
        <span className="block break-all font-mono text-xs leading-5 text-fg">{repo.url}</span>
        <span className="flex items-center gap-1 text-xs leading-[18px] text-dim">
          <GitBranch size={12} aria-hidden />
          <span className="font-mono">{repo.branch}</span>
          {repo.version && (
            <>
              <Tag size={12} aria-hidden className="ml-1" />
              <Tooltip content={t('repos.version')}><span tabIndex={0} className="rounded-sm font-mono text-fg">{repo.version}</span></Tooltip>
            </>
          )}
          <span>· {intervalLabel(t, repo.interval_minutes)}</span>
        </span>
        {repo.version && <HistoryState repo={repo} canManage={canManage} />}
      </Td>
      <Td className={td}>
        <span className="flex items-center gap-1">
          <Swap token={repo.status}>
            <StatusPill tone={repoTone[repo.status]}>
              <span className="inline-flex items-center gap-1">
                {syncing && <Spinner size={11} />}
                {t(`repos.status.${repo.status}`)}
              </span>
            </StatusPill>
          </Swap>
          {!syncing && <SkippedTip repo={repo} limits={limits} />}
        </span>
        {repo.status === 'failed' && <RepoReason code={repo.error_code} detail={repo.error_detail} className="mt-1 block max-w-[280px] text-xs leading-[18px] text-bad" />}
      </Td>
      <Td className={`${td} whitespace-nowrap text-right`}>{repo.last_synced_at ? <Ago at={repo.last_synced_at} timezone={timezone} /> : <span className="text-dim">—</span>}</Td>
      <Td className={`${td} font-mono text-xs`}><IndexedAt repo={repo} /></Td>
      {canManage && (
        <Td className={`${td} w-px whitespace-nowrap`}>
          <span className="flex items-center gap-1">
            <Button
              size="sm"
              disabled={syncing || sync.isPending}
              onClick={() => sync.mutate(repo.id, { onError: error => toast({ title: error.message, tone: 'bad' }) })}
            >
              {t('repos.syncNow')}
            </Button>
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <IconButton tooltip={false} label={t('list.columns.actions')}>
                  <MoreHorizontal size={15} aria-hidden />
                </IconButton>
              </DropdownMenuTrigger>
              <DropdownMenuContent>
                <DropdownMenuItem onSelect={onEdit}>{t('repos.edit')}</DropdownMenuItem>
                <DropdownMenuSeparator />
                <DropdownMenuItem tone="danger" onSelect={onDelete}>{t('repos.delete.action')}</DropdownMenuItem>
              </DropdownMenuContent>
            </DropdownMenu>
          </span>
        </Td>
      )}
    </Tr>
  );
}

/** A non-admin sees a source's name, indexed version, status and a link to browse code. */
function SummaryRow({ repo }: { repo: RepoSummary }) {
  const { t } = useTranslation('knowledge');
  return (
    <Tr>
      <Td className="py-2.5 font-semibold"><Link to={codeLink(repo.id, '', '')} className="motion-fast text-fg no-underline transition-colors hover:text-accent-fg">{repo.name}</Link></Td>
      <Td className="py-2.5 font-mono text-xs text-muted">{repo.indexed_version || <span className="font-sans text-dim">—</span>}</Td>
      <Td className="w-[1%] whitespace-nowrap py-2.5">
        <Swap token={repo.status}>
          <StatusPill tone={repoTone[repo.status]}>
            <span className="inline-flex items-center gap-1">
              {repo.status === 'syncing' && <Spinner size={11} />}
              {t(`repos.status.${repo.status}`)}
            </span>
          </StatusPill>
        </Swap>
      </Td>
      <Td className="w-[1%] whitespace-nowrap py-2.5 text-right">
        <Link to={codeLink(repo.id, '', '')} className="motion-fast text-xs font-medium text-accent-fg no-underline transition-colors hover:underline">
          {t('code.browse')}
        </Link>
      </Td>
    </Tr>
  );
}

/** The code repositories: where they are, how fresh, their code graph and release notes. */
export function ReposPage() {
  const { t } = useTranslation('knowledge');
  const { canManageRepos } = useKnowledgeAccess();
  const timezone = useTimezone();
  const repos = useRepos();
  const remove = useDeleteRepo();
  const [editing, setEditing] = useState<Repo | 'new' | null>(null);
  const [deleting, setDeleting] = useState<Repo | null>(null);
  const data = repos.data;
  const limits = data?.limits;
  const defaults = data?.defaults;
  const full = canManageRepos && !!limits && !!defaults;
  // The dialog keeps its text while it fades out after the row was cleared.
  const shownDeleting = useKept(deleting);
  const add = () => setEditing('new');

  return (
    <PinnedPage
      scroll="card"
      header={
        <>
          <PageHeader
            title={t('hubTitle')}
            actions={canManageRepos && data && data.items.length > 0 && <Button variant="primary" onClick={add}>{t('repos.add')}</Button>}
          />
          <KnowledgeTabs activeTab="repos" />
        </>
      }
    >
      <div>
        {repos.isError && !data ? (
          <EmptyState tone="bad" title={repos.error.message} action={<Button size="sm" onClick={() => void repos.refetch()}>{t('retry')}</Button>} />
        ) : !data ? (
          <RowsSkeleton />
        ) : data.items.length === 0 ? (
          <EmptyState title={canManageRepos ? t('repos.empty') : t('repos.emptyNoAccess')} action={canManageRepos ? <Button variant="primary" onClick={add}>{t('repos.add')}</Button> : undefined} />
        ) : (
          <Table>
            <THead>
              <Tr>
                <Th className="text-left">{t('repos.columns.name')}</Th>
                {full ? <Th>{t('repos.columns.address')}</Th> : <Th>{t('repos.columns.commit')}</Th>}
                <Th className={full ? undefined : 'w-[1%] whitespace-nowrap'}>{t('repos.columns.status')}</Th>
                {full && <Th className="text-right">{t('repos.columns.lastSynced')}</Th>}
                {full && <Th>{t('repos.columns.commit')}</Th>}
                {full ? <Th className="w-px whitespace-nowrap">{t('list.columns.actions')}</Th> : <Th className="w-[1%] whitespace-nowrap text-right"><span className="sr-only">{t('code.browse')}</span></Th>}
              </Tr>
            </THead>
            <TBody>
              {data.items.map(repo =>
                full && limits && isFullRepo(repo) ? (
                  <RepoRow key={repo.id} repo={repo} limits={limits} timezone={timezone} canManage onEdit={() => setEditing(repo)} onDelete={() => setDeleting(repo)} />
                ) : (
                  <SummaryRow key={repo.id} repo={repo} />
                ),
              )}
            </TBody>
          </Table>
        )}
      </div>

      {editing && defaults && (
        <RepoDialog key={editing === 'new' ? 'new' : editing.id} repo={editing === 'new' ? undefined : editing} defaults={defaults} onClose={() => setEditing(null)} />
      )}
      <ConfirmDialog
        open={deleting !== null}
        onOpenChange={open => !open && !remove.isPending && setDeleting(null)}
        title={t('repos.delete.title', { name: shownDeleting?.name ?? '' })}
        confirm={t('repos.delete.confirm')}
        pending={remove.isPending}
        onConfirm={() =>
          deleting &&
          remove.mutate(deleting.id, {
            onSuccess: () => setDeleting(null),
            onError: error => toast({ title: error.message, tone: 'bad' }),
          })
        }
      >
        {t('repos.delete.consequence')}
      </ConfirmDialog>
    </PinnedPage>
  );
}
