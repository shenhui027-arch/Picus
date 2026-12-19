import { AlertTriangle, History, TerminalSquare } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link, Navigate, Route, Routes, useNavigate, useParams, useSearchParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatClock, formatDateTime } from '../../lib/format';
import { useMe, useTimezone } from '../../lib/session';
import {
  Ago,
  Badge,
  Button,
  buttonClass,
  EmptyState,
  Page,
  PageHeader,
  Pagination,
  Panel,
  PinnedPage,
  SkeletonRows,
  Table,
  TBody,
  Td,
  Th,
  THead,
  Tr,
} from '../../ui';
import { Crumbs } from '../devices/blocks';
import { changePageParam, changePageSize, lastChangePage, useChangeRecord, useChanges, useChangeSkills } from './api';
import { CloseChangeTrigger } from './CloseChangeDialog';
import { ExtractSkillTrigger } from './ExtractDialog';
import { ExecutableBadge, OutcomeBadge, RevisionStatusBadge } from './parts';

function ChangeListPage() {
  const { t } = useTranslation('changeSkills');
  const { t: tc } = useTranslation('common');
  const navigate = useNavigate();
  const timezone = useTimezone();
  const me = useMe();
  const role = me.data?.role;
  const allowed = role === 'admin' || role === 'operator';
  const [params, setParams] = useSearchParams();
  const page = changePageParam(params.get('page'));
  const list = useChanges('', allowed, page);
  const total = list.data?.total;

  // The page lives in the URL, so a refresh or coming back from a change keeps it; page 1 stays implicit.
  function update(changes: { page: number }) {
    const next = new URLSearchParams(params);
    if (changes.page <= 1) next.delete('page');
    else next.set('page', String(changes.page));
    setParams(next);
  }

  if (me.isPending) {
    return (
      <Page>
        <Panel>
          <SkeletonRows rows={5} />
        </Panel>
      </Page>
    );
  }

  if (!allowed) {
    return (
      <Page>
        <Panel>
          <EmptyState title={t('change.viewerForbidden')} />
        </Panel>
      </Page>
    );
  }

  const items = list.data?.items ?? [];
  const last = lastChangePage(total ?? 0);
  // A stale link past the end shows an empty page with a way back instead of the "no changes yet" text.
  const pastEnd = !!list.data && !list.isPlaceholderData && items.length === 0 && page > 1;

  return (
    <PinnedPage
      scroll="card"
      scrollKey={page}
      fill={items.length > 0}
      footer={total !== undefined && total > changePageSize && !pastEnd && (
        <Pagination page={page} pageSize={changePageSize} total={total} onPage={next => update({ page: next })} />
      )}
      header={
        <PageHeader
          title={t('change.title')}
          actions={
            <Link
              to="/change-skills"
              className={buttonClass()}
            >
              {t('title')}
            </Link>
          }
        />
      }
    >
      {list.isPending && <SkeletonRows rows={5} />}
      {list.isError && !list.data && (
        <EmptyState
          tone="bad"
          title={t('change.loadFailed')}
          action={
            <Button size="sm" onClick={() => void list.refetch()}>
              {tc('retry')}
            </Button>
          }
        >
          {list.error.message}
        </EmptyState>
      )}
      {pastEnd && (
        <EmptyState
          title={t('change.pastEnd')}
          action={
            <div className="flex items-center gap-2">
              {last > 1 && (
                <Button size="sm" variant="primary" onClick={() => update({ page: last })}>
                  {t('change.lastPage', { page: last })}
                </Button>
              )}
              <Button size="sm" onClick={() => update({ page: 1 })}>
                {t('change.firstPage')}
              </Button>
            </div>
          }
        />
      )}
      {list.data && items.length === 0 && !pastEnd && <EmptyState title={t('change.empty')} />}
      {items.length > 0 && (
        <Table className="ui-record-table change-records min-w-[780px]">
          <THead>
            <Tr>
              <Th>{t('plan.title')}</Th>
              {/* Short columns keep one line; the title takes what is left and wraps. */}
              <Th>{t('list.columns.component')}</Th>
              <Th>{t('plan.versionPairs')}</Th>
              <Th>{t('change.createdBy')}</Th>
              <Th>{t('list.columns.status')}</Th>
              <Th>{t('detail.sourceOutcome')}</Th>
              <Th className="text-right">{t('list.columns.updated')}</Th>
            </Tr>
          </THead>
          <TBody>
            {items.map(item => (
              <Tr
                key={item.id}
                onClick={() => void navigate(`/changes/${item.id}`)}
                className="motion-fast h-[56px] transition-colors"
              >
                <Td className="min-w-[240px]">
                  <span className="font-medium text-fg [overflow-wrap:anywhere]">{item.title}</span>
                  <span className="block text-xs text-dim">
                    {t('change.stats', {
                      hosts: item.host_count,
                      windows: item.window_count,
                      commands: item.command_count,
                    })}
                  </span>
                </Td>
                <Td className="whitespace-nowrap font-mono text-xs">{item.component || '—'}</Td>
                <Td className="whitespace-nowrap font-mono text-xs text-muted">
                  {item.from_version || item.to_version
                    ? `${item.from_version || '?'} → ${item.to_version || '?'}`
                    : '—'}
                </Td>
                <Td className="whitespace-nowrap">{item.created_by || '—'}</Td>
                <Td>
                  <Badge tone={item.status === 'closed' ? 'neutral' : 'info'}>
                    {t(`change.status.${item.status}`)}
                  </Badge>
                </Td>
                <Td>
                  <OutcomeBadge outcome={item.outcome} />
                </Td>
                <Td className="whitespace-nowrap text-right">
                  <Ago at={item.closed_at || item.created_at} timezone={timezone} />
                </Td>
              </Tr>
            ))}
          </TBody>
        </Table>
      )}
    </PinnedPage>
  );
}

function ChangeDetailPage() {
  const { t } = useTranslation(['changeSkills', 'terminal', 'common']);
  const id = Number(useParams().id);
  const timezone = useTimezone();
  const meQuery = useMe();
  const me = meQuery.data;
  const role = me?.role;
  const allowed = role === 'admin' || role === 'operator';
  const detailQuery = useChangeRecord(id, allowed);
  const draftsQuery = useChangeSkills({ changeId: id }, allowed && id > 0);

  if (meQuery.isPending) {
    return (
      <Page>
        <Crumbs items={[{ label: t('changeSkills:change.title'), to: '/changes' }, { label: `#${id}` }]} />
        <Panel>
          <SkeletonRows rows={5} />
        </Panel>
      </Page>
    );
  }

  if (!allowed) {
    return (
      <Page>
        <Panel>
          <EmptyState title={t('changeSkills:change.viewerForbidden')} />
        </Panel>
      </Page>
    );
  }

  if (detailQuery.isPending) {
    return (
      <Page>
        <Crumbs items={[{ label: t('changeSkills:change.title'), to: '/changes' }, { label: `#${id}` }]} />
        <Panel>
          <SkeletonRows rows={5} />
        </Panel>
      </Page>
    );
  }

  if (detailQuery.isError || !detailQuery.data) {
    const missing = detailQuery.error instanceof ApiError && detailQuery.error.status === 404;
    return (
      <Page>
        <Crumbs items={[{ label: t('changeSkills:change.title'), to: '/changes' }, { label: `#${id}` }]} />
        <Panel>
          <EmptyState
            tone={missing ? 'neutral' : 'bad'}
            title={missing ? t('changeSkills:change.notFound') : t('changeSkills:change.loadFailed')}
            action={
              !missing ? (
                <Button size="sm" onClick={() => void detailQuery.refetch()}>
                  {t('common:retry')}
                </Button>
              ) : undefined
            }
          >
            {!missing && detailQuery.error?.message}
          </EmptyState>
        </Panel>
      </Page>
    );
  }

  const record = detailQuery.data;
  const windows = record.windows ?? [];
  const events = record.events ?? [];
  const drafts = draftsQuery.data?.items ?? [];
  const singleLineNote = Boolean(record.note) && !record.note.includes('\n');
  const singleWindow = windows.length === 1 ? windows[0] : null;
  const showWindowsPanel = windows.length > 1;

  return (
    <Page>
      <div className="flex flex-col gap-3">
        <Crumbs items={[{ label: t('changeSkills:change.title'), to: '/changes' }, { label: `#${record.id} ${record.title}` }]} />

        <header className="flex flex-wrap items-start justify-between gap-3">
          <div className="flex min-w-0 flex-[1_1_20rem] flex-col gap-1 [overflow-wrap:anywhere]">
            <div className="flex flex-wrap items-center gap-2">
              <h1 className="m-0 text-xl font-semibold leading-7">{record.title}</h1>
              <Badge tone={record.status === 'closed' ? 'neutral' : 'info'}>
                {t(`changeSkills:change.status.${record.status}`)}
              </Badge>
              <OutcomeBadge outcome={record.outcome} />
            </div>
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted">
              {record.component && <code className="font-mono text-fg">{record.component}</code>}
              {(record.from_version || record.to_version) && (
                <code className="font-mono text-fg">
                  {record.from_version || '?'} → {record.to_version || '?'}
                </code>
              )}
              <span>
                {t('changeSkills:change.stats', {
                  hosts: record.host_count,
                  windows: record.window_count,
                  commands: record.command_count,
                })}
              </span>
              <span>
                {t('changeSkills:change.createdBy')}: {record.created_by}
              </span>
              {record.closed_by && (
                <span>
                  {t('changeSkills:change.closedBy')}: {record.closed_by}
                </span>
              )}
            </div>
            {singleWindow && (
              <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted">
                <span className="text-dim">{t('changeSkills:change.windows')}:</span>
                <span className="font-mono font-medium text-fg">{singleWindow.device_name}</span>
                <span className="tabular-nums text-dim">
                  {formatDateTime(singleWindow.starts_at, timezone, { dateStyle: 'short', timeStyle: 'short' })}
                </span>
                <span>{singleWindow.requester}</span>
                {(singleWindow.sessions ?? []).map((sid, idx) => (
                  <Link
                    key={sid}
                    to={`/terminal/sessions/${sid}?change=${record.id}`}
                    className="inline-flex items-center gap-1 rounded bg-panel-2 px-1.5 py-0.5 text-[11px] text-accent-fg hover:text-accent-text"
                  >
                    <History size={11} aria-hidden />
                    {t('terminal:replay.side.terminal', { n: idx + 1 })}
                  </Link>
                ))}
              </div>
            )}
            {singleLineNote && (
              <p className="m-0 text-xs text-muted [overflow-wrap:anywhere]">
                <span className="mr-1.5 text-dim">{t('changeSkills:change.note')}:</span>
                <span className="text-fg">{record.note}</span>
              </p>
            )}
          </div>

          <div className="flex flex-wrap items-center gap-2.5">
            {record.status === 'open' && (me?.role === 'admin' || me?.username === record.created_by) && (
              <CloseChangeTrigger changeId={record.id} />
            )}
            <ExtractSkillTrigger
              changeId={record.id}
              status={record.status}
              defaultComponent={record.component}
            />
          </div>
        </header>

        {record.note && !singleLineNote && (
          <Panel className="px-4 py-3 text-[13px]">
            <span className="mr-2 text-xs font-medium text-dim">{t('changeSkills:change.note')}:</span>
            <span className="whitespace-pre-line text-fg [overflow-wrap:anywhere]">{record.note}</span>
          </Panel>
        )}
      </div>

      {drafts.length > 0 && (
        <Panel title={t('changeSkills:change.draftsHeading')} actions={<Badge tone="neutral">{drafts.length}</Badge>}>
          <ul className="m-0 flex list-none flex-col divide-y divide-panel-2 p-0">
            {drafts.map(item => (
              <li key={item.id}>
                <Link
                  to={`/change-skills/${item.id}`}
                  className="motion-fast flex flex-wrap items-center gap-2.5 px-4 py-2.5 text-[13px] transition-colors hover:bg-panel-2/40"
                >
                  <span className="font-medium text-fg">{item.title || item.skill_name}</span>
                  <span className="text-xs text-dim">
                    {t('changeSkills:detail.revision', { revision: item.revision })}
                  </span>
                  <RevisionStatusBadge status={item.status} />
                  <ExecutableBadge executable={item.executable} />
                  <span className="ml-auto">
                    <Ago at={item.updated_at} timezone={timezone} />
                  </span>
                </Link>
              </li>
            ))}
          </ul>
        </Panel>
      )}

      <div className={showWindowsPanel ? 'grid grid-cols-1 items-start gap-4 lg:grid-cols-[340px_minmax(0,1fr)]' : ''}>
        {showWindowsPanel && (
          <Panel
            title={t('changeSkills:change.windows')}
            actions={<Badge tone="neutral">{windows.length}</Badge>}
            className="ui-scroll lg:sticky lg:top-4 lg:max-h-[calc(100vh-120px)] lg:overflow-y-auto"
          >
            <div className="flex flex-col divide-y divide-panel-2">
              {windows.map(win => (
                <div key={win.window_id} className="flex flex-col gap-1.5 px-4 py-3 text-[13px]">
                  <div className="flex items-center justify-between gap-2">
                    <span className="font-mono text-xs font-semibold text-fg">{win.device_name}</span>
                    <span className="text-xs tabular-nums text-dim">
                      {formatDateTime(win.starts_at, timezone, { dateStyle: 'short', timeStyle: 'short' })}
                    </span>
                  </div>
                  <div className="flex flex-wrap items-center gap-1.5 text-xs text-muted">
                    <span>{win.requester}</span>
                    {(win.sessions ?? []).map((sid, idx) => (
                      <Link
                        key={sid}
                        to={`/terminal/sessions/${sid}?change=${record.id}`}
                        className="inline-flex items-center gap-1 rounded bg-panel-2 px-1.5 py-0.5 text-[11px] text-accent-fg hover:text-accent-text"
                      >
                        <History size={11} aria-hidden />
                        {t('terminal:replay.side.terminal', { n: idx + 1 })}
                      </Link>
                    ))}
                  </div>
                </div>
              ))}
            </div>
          </Panel>
        )}

        <Panel title={t('changeSkills:change.timeline')} actions={<Badge tone="neutral">{events.length}</Badge>}>
          {events.length === 0 ? (
            <p className="m-0 px-4 py-6 text-center text-[13px] text-dim">{t('changeSkills:change.noEvents')}</p>
          ) : (
            <ol className="m-0 flex list-none flex-col divide-y divide-panel-2 p-0">
              {events.map(ev => (
                <li key={ev.id} className="flex flex-col gap-1 px-4 py-2.5 text-xs">
                  <div className="flex flex-wrap items-center gap-2">
                    <span className="tabular-nums text-dim">{formatClock(ev.started_at, timezone, true)}</span>
                    <span className="font-mono text-muted">{ev.device_name}</span>
                    {ev.kind === 'gap' ? (
                      <span className="inline-flex items-center gap-1 text-warn">
                        <AlertTriangle size={12} aria-hidden />
                        {t(`terminal:replay.timeline.gap.${ev.gap ?? ''}`, { defaultValue: ev.gap ?? '' })}
                      </span>
                    ) : (
                      ev.exit_code !== null &&
                      ev.exit_code !== undefined && (
                        <Badge tone={ev.exit_code !== 0 ? 'bad' : 'ok'}>
                          {t('changeSkills:evidence.exitCode', { code: ev.exit_code })}
                        </Badge>
                      )
                    )}
                    <Link
                      to={`/terminal/sessions/${ev.session_id}?change=${record.id}`}
                      className="ml-auto inline-flex items-center gap-1 text-accent-fg hover:underline"
                    >
                      <TerminalSquare size={12} aria-hidden />
                      {t('changeSkills:evidence.replay')}
                    </Link>
                  </div>
                  {ev.kind !== 'gap' && (
                    <pre className="m-0 overflow-x-auto rounded border border-line bg-code-bg px-2.5 py-1.5 font-mono text-xs text-code-fg whitespace-pre-wrap break-all">
                      <span className="select-none text-dim">$ </span>
                      {ev.command || '—'}
                    </pre>
                  )}
                </li>
              ))}
            </ol>
          )}
        </Panel>
      </div>
    </Page>
  );
}

export function ChangesRoutes() {
  return (
    <Routes>
      <Route index element={<ChangeListPage />} />
      <Route path=":id" element={<ChangeDetailPage />} />
      <Route path="*" element={<Navigate to="/changes" replace />} />
    </Routes>
  );
}
