import { GitBranch, History, Info, Tag } from 'lucide-react';
import { useMutation, useQueryClient } from '@tanstack/react-query';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { errorText } from '../../lib/api';
import { formatNumber } from '../../lib/format';
import { useSystemInfo } from '../../lib/session';
import { Ago, Button, ConfirmDialog, Dialog, DialogContent, DialogFooter, EmptyState, Field, Input, Page, PageHeader, Panel, Spinner, StatusPill, Swap, Switch, Table, TBody, Td, Th, THead, toast, Tooltip, Tr, useKept, type Tone } from '../../ui';
import { codeLink, updateOfflineRepo, shortCommit, useCheckHistory, useDeleteRepo, useRepos, useSyncRepo, isFullRepo, type Repo, type RepoLimits, type RepoStatus, type RepoSummary } from './api';
import { actionLink, RepoReason, RowsSkeleton, useKnowledgeAccess } from './common';
import { intervalLabel, RepoDialog } from './RepoDialog';
import { useEmbedding } from '../llm/api';

const statusTone: Record<RepoStatus, Tone> = { pending: 'neutral', syncing: 'info', ok: 'ok', partial: 'warn', failed: 'bad' };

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
        <span title={repo.last_commit} className="ml-1.5 text-muted">{shortCommit(repo.last_commit)}</span>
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
  const { t } = useTranslation('knowledge');
  const check = useCheckHistory();
  const { status, detail } = repo.history;
  if (repo.offline) return (
    <span className="mt-1 flex flex-col text-xs leading-[18px] text-dim">
      <span>{t('pack.historyUnavailable')}</span>
      <span>{t('pack.offlineReason')}</span>
    </span>
  );
  const text =
    status === 'ok' ? t('repos.history.ok')
    : status === 'unsupported' ? t('repos.history.unsupported', { missing: detail.split(',').map(name => capabilityName[name.trim()] ?? name.trim()).join('、') })
    : status === 'failed' ? t('repos.history.failed')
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

/** Bytes in the largest whole unit, for a limit such as 1 MiB. */
function formatBytes(bytes: number): string {
  const units = ['B', 'KiB', 'MiB', 'GiB'];
  let value = bytes;
  let unit = 0;
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024;
    unit++;
  }
  return `${formatNumber(value, { maximumFractionDigits: 1 })} ${units[unit]}`;
}

/** What the last sync left out and why: the limits it hit and the files it skipped, on hover. */
function SkippedTip({ repo, limits }: { repo: Repo; limits: RepoLimits }) {
  const { t } = useTranslation('knowledge');
  const { stats } = repo;
  const lines = [
    ...stats.limits_hit.map(limit => ({ text: t(`repos.skipped.limit_${limit}`, { count: limits[limit] }), strong: true })),
    stats.skipped_large > 0 && { text: t('repos.skipped.large', { count: stats.skipped_large, size: formatBytes(limits.file_bytes) }), strong: true },
    stats.skipped_long_lines > 0 && { text: t('repos.skipped.longLines', { count: stats.skipped_long_lines }), strong: true },
    stats.skipped_conflict > 0 && { text: t('repos.skipped.conflict', { count: stats.skipped_conflict }), strong: true },
    stats.skipped_binary > 0 && { text: t('repos.skipped.binary', { count: stats.skipped_binary }), strong: false },
    stats.unindexed.length > 0 && {
      text: t('repos.skipped.unindexed', { dirs: stats.unindexed.map(d => `${d.dir} (${formatNumber(d.files)})`).join(', ') }),
      strong: true,
    },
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

/** The chunk count; on hover, how the files were cut and which ones the parser could not read. */
function ChunkedTip({ repo }: { repo: Repo }) {
  const { t } = useTranslation('knowledge');
  const { stats } = repo;
  const lines = [
    stats.syntax_files > 0 && t('repos.chunkedBy.syntax', { count: stats.syntax_files }),
    stats.markdown_files > 0 && t('repos.chunkedBy.markdown', { count: stats.markdown_files }),
    stats.line_files > 0 && t('repos.chunkedBy.lines', { count: stats.line_files }),
    stats.syntax_failed > 0 && t('repos.chunkedBy.failed', { count: stats.syntax_failed }),
    stats.notes_files > 0 && t('repos.chunkedBy.notes', { count: stats.notes_files }),
  ].filter((line): line is string => !!line);
  const count = t('repos.chunks', { count: stats.chunks + (stats.notes_chunks ?? 0) });
  if (lines.length === 0) return <span className="block text-xs text-muted">{count}</span>;
  return (
    <Tooltip
      content={
        <div className="flex max-w-[360px] flex-col gap-0.5">
          {lines.map(line => <span key={line}>{line}</span>)}
          {stats.syntax_failed_paths.length > 0 && (
            <ul className="m-0 mt-1 list-none p-0 font-mono text-[11px] leading-4 text-muted">
              {stats.syntax_failed_paths.map(path => <li key={path} className="break-all">{path}</li>)}
              {stats.syntax_failed > stats.syntax_failed_paths.length && <li>…</li>}
            </ul>
          )}
        </div>
      }
    >
      <button type="button" className="motion-fast block cursor-default text-left text-xs text-muted underline decoration-dotted decoration-line underline-offset-2 transition-colors hover:text-fg">
        {count}
        {stats.syntax_failed > 0 && <span aria-hidden className="ml-1 inline-block size-1.5 rounded-full bg-warn align-middle" />}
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
      <span className="mt-0.5 block w-fit text-xs font-normal leading-[18px] text-muted tabular-nums">
        {t('graph.title')} · {t('graph.files')} {formatNumber(s.files)} · {t('graph.symbols')} {formatNumber(s.symbols)} · <span className="font-mono" title={graph.commit}>{shortCommit(graph.commit)}</span>
        {repo.stats.graph_error && <span aria-hidden className="ml-1 inline-block size-1.5 rounded-full bg-warn align-middle" />}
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
          {repo.offline ? repo.name : <Link to={codeLink(repo.id, '', '')} title={t('code.browse')} className="motion-fast text-fg no-underline transition-colors hover:text-accent-fg">{repo.name}</Link>}
          {repo.vector_enabled && <StatusPill tone="accent">{t('repos.vector')}</StatusPill>}
        </span>
        {!repo.offline && <GraphLine repo={repo} />}
      </Td>
      <Td className={td}>
        <span className="block break-all font-mono text-xs leading-5 text-fg">{repo.url}</span>
        <span className="flex items-center gap-1 text-xs leading-[18px] text-dim">
          <GitBranch size={12} aria-hidden />
          <span className="font-mono">{repo.branch}</span>
          {repo.version && (
            <>
              <Tag size={12} aria-hidden className="ml-1" />
              <span className="font-mono text-fg" title={t('repos.version')}>{repo.version}</span>
            </>
          )}
          {!repo.offline && <span>· {intervalLabel(t, repo.interval_minutes)}</span>}
        </span>
        {(repo.version || repo.offline) && <HistoryState repo={repo} canManage={canManage} />}
      </Td>
      <Td className={td}>
        <span className="flex items-center gap-1">
          <Swap token={repo.status}>
            <StatusPill tone={statusTone[repo.status]}>
              <span className="inline-flex items-center gap-1">
                {syncing && <Spinner size={11} />}
                {repo.offline ? t('pack.offline') : t(`repos.status.${repo.status}`)}
              </span>
            </StatusPill>
          </Swap>
          {!syncing && <SkippedTip repo={repo} limits={limits} />}
        </span>
        {repo.status === 'failed' && <RepoReason code={repo.error_code} detail={repo.error_detail} className="mt-1 block max-w-[280px] text-xs leading-[18px] text-bad" />}
      </Td>
      <Td className={`${td} whitespace-nowrap`}>{repo.last_synced_at ? <Ago at={repo.last_synced_at} timezone={timezone} /> : <span className="text-dim">—</span>}</Td>
      <Td className={`${td} whitespace-nowrap tabular-nums`}>
        {repo.documents > 0 ? (
          <Link to={`/knowledge?repo=${repo.id}`} className="motion-fast text-fg no-underline transition-colors hover:text-accent-fg">{t('repos.files', { count: repo.documents })}</Link>
        ) : (
          <span className="text-dim">{t('repos.files', { count: 0 })}</span>
        )}
        <ChunkedTip repo={repo} />
      </Td>
      <Td className={`${td} font-mono text-xs`}><IndexedAt repo={repo} /></Td>
      {canManage && (
        <Td className={td}>
          <span className="flex flex-wrap gap-1.5">
            {!repo.offline && <Button
              size="sm"
              disabled={syncing || sync.isPending}
              onClick={() => sync.mutate(repo.id, { onError: error => toast({ title: error.message, tone: 'bad' }) })}
            >
              {t('repos.syncNow')}
            </Button>}
            <Button size="sm" onClick={onEdit}>{t(repo.offline ? 'pack.rename' : 'repos.edit')}</Button>
            <Button size="sm" variant="ghost" onClick={onDelete}>{t('repos.delete.action')}</Button>
          </span>
        </Td>
      )}
    </Tr>
  );
}

/** A non-admin sees only a source's name and status. */
function SummaryRow({ repo }: { repo: RepoSummary }) {
  const { t } = useTranslation('knowledge');
  return (
    <Tr>
      <Td className="py-2.5 font-semibold">{repo.offline ? repo.name : <Link to={codeLink(repo.id, '', '')} className="motion-fast text-fg no-underline transition-colors hover:text-accent-fg">{repo.name}</Link>}</Td>
      <Td className="py-2.5">
        <Swap token={repo.status}>
          <StatusPill tone={statusTone[repo.status]}>
            <span className="inline-flex items-center gap-1">
              {repo.status === 'syncing' && <Spinner size={11} />}
              {repo.offline ? t('pack.offline') : t(`repos.status.${repo.status}`)}
            </span>
          </StatusPill>
        </Swap>
      </Td>
    </Tr>
  );
}

/** The code repositories the knowledge base indexes: where they are, how fresh, and what was left out. */
export function ReposPage() {
  const { t } = useTranslation('knowledge');
  const { canManageRepos } = useKnowledgeAccess();
  const timezone = useSystemInfo().data?.site.timezone;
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
    <Page>
      <PageHeader
        title={t('repos.title')}
        actions={
          <>
            <Link to="/knowledge" className={`${actionLink} h-[34px]`}>{t('document.backToList')}</Link>
            {canManageRepos && data && data.items.length > 0 && <Button variant="primary" onClick={add}>{t('repos.add')}</Button>}
          </>
        }
      />

      <Panel className="overflow-x-auto">
        {repos.isError ? (
          <EmptyState tone="bad" title={repos.error.message} action={<Button onClick={() => repos.refetch()}>{t('retry')}</Button>} />
        ) : !data ? (
          <RowsSkeleton />
        ) : data.items.length === 0 ? (
          <EmptyState title={canManageRepos ? t('repos.empty') : t('repos.emptyNoAccess')} action={canManageRepos ? <Button variant="primary" onClick={add}>{t('repos.add')}</Button> : undefined} />
        ) : (
          <Table className={full ? 'min-w-[900px]' : undefined}>
            <THead>
              <Tr>
                <Th className="text-left">{t('repos.columns.name')}</Th>
                {full && <Th>{t('repos.columns.address')}</Th>}
                <Th>{t('repos.columns.status')}</Th>
                {full && <Th>{t('repos.columns.lastSynced')}</Th>}
                {full && <Th>{t('repos.columns.indexed')}</Th>}
                {full && <Th>{t('repos.columns.commit')}</Th>}
                {full && <Th>{t('list.columns.actions')}</Th>}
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
      </Panel>

      {editing && editing !== 'new' && editing.offline ? (
        <OfflineRenameDialog key={editing.id} repo={editing} onClose={() => setEditing(null)} />
      ) : editing && defaults && (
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
        {t('repos.delete.consequence', { count: shownDeleting?.documents ?? 0 })}
      </ConfirmDialog>
    </Page>
  );
}

function OfflineRenameDialog({ repo, onClose }: { repo: Repo; onClose: () => void }) {
  const { t } = useTranslation('knowledge');
  const [name, setName] = useState(repo.name);
  const [vector, setVector] = useState(repo.vector_enabled);
  const embedding = useEmbedding();
  const vectorHost = embedding.data?.model_id != null ? embedding.data.host : '';
  const client = useQueryClient();
  const save = useMutation({
    mutationFn: () => updateOfflineRepo(repo.id, name, vector === repo.vector_enabled ? undefined : vector),
    onSuccess: () => {
      void client.invalidateQueries({ queryKey: ['knowledge'] });
      onClose();
    },
  });
  return (
    <Dialog open onOpenChange={open => !open && !save.isPending && onClose()}>
      <DialogContent title={t('pack.rename')} size="sm">
        <Field label={t('repos.columns.name')}>{control => <Input {...control} data-autofocus value={name} maxLength={100} disabled={save.isPending} onChange={event => setName(event.target.value)} />}</Field>
        <div className="flex flex-col gap-1.5">
          <div className="flex items-center gap-2">
            <label htmlFor="offline-repo-vector" className="text-[13px] font-medium">{t('repos.form.vector')}</label>
            <Switch id="offline-repo-vector" className="ml-auto" checked={vector} disabled={save.isPending} onCheckedChange={setVector} />
          </div>
          {vector && (
            <p role="status" className="ui-reveal text-[13px] leading-5 text-warn">
              {vectorHost ? t('repos.form.vectorWarnHost', { host: vectorHost }) : t('repos.form.vectorWarn')}
            </p>
          )}
        </div>
        {save.error && <p role="alert" className="text-[13px] text-bad-text">{save.error.message}</p>}
        <DialogFooter>
          <Button disabled={save.isPending} onClick={onClose}>{t('pack.cancel')}</Button>
          <Button variant="primary" disabled={!name.trim() || save.isPending} onClick={() => save.mutate()}>
            {save.isPending && <Spinner />}{t('pack.save')}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
