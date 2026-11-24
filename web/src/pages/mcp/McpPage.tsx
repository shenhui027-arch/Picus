import { Blocks, Pencil, RefreshCw, Trash2, TriangleAlert } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatAgo, formatNumber, formatRecent } from '../../lib/format';
import { useMe } from '../../lib/session';
import { Badge, Button, ConfirmDialog, EmptyState, IconButton, InfoTip, PageHeader, PinnedPage, Table, TBody, Td, Th, THead, Tooltip, Tr, useKept } from '../../ui';
import { useTimezone } from '../incidents/time';
import { useConnectServer, useDeleteServer, useServers, useToolStats, type McpServer, type ToolStats } from './api';
import { EndpointDialog } from './EndpointDialog';
import { SearchBox, ServerStatus, SkeletonRows, WriteCount } from './parts';
import { ServerDialog } from './ServerDialog';
import { ServerDrawer } from './ServerDrawer';
import { addressOf, type ServerActions } from './server';

function ServerRow({ server, stats, selected, actions, onOpen }: {
  server: McpServer; stats: ToolStats | undefined; selected: boolean; actions: ServerActions; onOpen: () => void;
}) {
  const { t } = useTranslation('mcp');
  const timezone = useTimezone();
  const busy = actions.testing(server);
  const address = addressOf(server);
  const stop = (event: { stopPropagation: () => void }) => event.stopPropagation();
  return (
    <Tr
      selected={selected} onClick={onOpen} tabIndex={0} aria-selected={selected} aria-label={t('list.open', { name: server.name })}
      onKeyDown={event => { if (event.target === event.currentTarget && (event.key === 'Enter' || event.key === ' ')) { event.preventDefault(); onOpen(); } }}
      data-quiet-focus className="motion-fast transition-colors focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]"
    >
      <Td className="max-w-[260px]">
        <span className="flex min-w-0 items-center gap-2">
          <span className="min-w-0 truncate font-medium text-fg">{server.name}</span>
          <Badge>{t(`transport.${server.transport}`)}</Badge>
        </span>
      </Td>
      <Td className="whitespace-nowrap"><ServerStatus server={server} /></Td>
      <Td className="whitespace-nowrap">
        <span className="inline-flex items-center gap-1.5 tabular-nums text-muted">
          {stats ? t('toolsEnabled', { enabled: formatNumber(stats.enabled), count: formatNumber(server.tool_count) }) : t('list.toolCount', { count: server.tool_count })}
          {server.omitted_tools > 0 && (
            <Tooltip content={t('omitted', { count: server.omitted_tools })}>
              <span tabIndex={0} role="img" aria-label={t('omitted', { count: server.omitted_tools })} className="inline-flex rounded-sm text-warn"><TriangleAlert size={14} aria-hidden /></span>
            </Tooltip>
          )}
          {!!stats?.writes && <WriteCount count={stats.writes} />}
        </span>
      </Td>
      <Td className="max-w-[280px]">
        {address ? (
          <Tooltip content={address}><span tabIndex={0} className="block truncate rounded-sm font-mono text-xs text-dim">{address}</span></Tooltip>
        ) : <span className="text-dim">—</span>}
      </Td>
      <Td className="whitespace-nowrap">
        {server.last_called_at ? (
          <Tooltip content={formatRecent(server.last_called_at, timezone)}><span tabIndex={0} className="rounded-sm tabular-nums text-muted">{formatAgo(server.last_called_at)}</span></Tooltip>
        ) : <span className="text-dim">{t('list.neverCalled')}</span>}
      </Td>
      <Td className="w-[1%] whitespace-nowrap">
        <span className="flex items-center justify-end gap-0.5" onClick={stop} onKeyDown={stop}>
          <IconButton label={t('actions.testNamed', { name: server.name })} disabled={busy} onClick={() => actions.test(server)}>
            <RefreshCw size={15} aria-hidden className={busy ? 'animate-spin' : ''} />
          </IconButton>
          <IconButton label={t('actions.editNamed', { name: server.name })} onClick={() => actions.edit(server)}><Pencil size={15} aria-hidden /></IconButton>
          <IconButton tone="danger" label={t('actions.removeNamed', { name: server.name })} onClick={() => actions.remove(server)}><Trash2 size={15} aria-hidden /></IconButton>
        </span>
      </Td>
    </Tr>
  );
}

/** MCP: external services whose read-only tools the assistant and investigations can call, and this platform's own MCP address. */
export function McpPage() {
  const { t } = useTranslation('mcp');
  const me = useMe();
  const admin = me.data?.role === 'admin';
  const servers = useServers(admin);
  const connect = useConnectServer();
  const [query, setQuery] = useState('');
  const [openID, setOpenID] = useState<number | null>(null);
  // Each open of a dialog is a fresh instance (a new key), so its form starts empty; closing keeps it until it has animated out.
  const [editing, setEditing] = useState<{ server?: McpServer; key: number } | null>(null);
  const [removing, setRemoving] = useState<McpServer | null>(null);
  const [endpoint, setEndpoint] = useState<{ key: number; open: boolean } | null>(null);
  const [testError, setTestError] = useState<{ id: number; message: string; updatedAt: string; checkedAt: string | null } | null>(null);

  const items = useMemo(() => servers.data?.items ?? [], [servers.data]);
  const stats = useToolStats(useMemo(() => items.map(server => server.id), [items]));
  const needle = query.trim().toLowerCase();
  const shown = needle ? items.filter(server => [server.name, addressOf(server)].some(text => text.toLowerCase().includes(needle))) : items;
  const open = items.find(server => server.id === openID);
  const keptOpen = useKept(open);
  const keptEditing = useKept(editing);
  const keptRemoving = useKept(removing);

  const testedServer = testError ? items.find(item => item.id === testError.id) : undefined;
  const activeTestError = testError && testedServer && !(
    testedServer.enabled && testedServer.status === 'connected' &&
    (testedServer.updated_at !== testError.updatedAt || testedServer.last_checked_at !== testError.checkedAt)
  ) ? testError : null;

  const actions: ServerActions = {
    test: server => {
      setTestError(null);
      connect.mutate(server.id, {
        onError: error => setTestError({ id: server.id, message: error.message, updatedAt: server.updated_at, checkedAt: server.last_checked_at }),
      });
    },
    testing: server => connect.isPending && connect.variables === server.id,
    edit: server => setEditing({ server, key: Date.now() }),
    remove: server => setRemoving(server),
  };

  // The server list, its tools and the endpoint are admin-only; anyone else gets one line, not an error.
  if (me.data && !admin) {
    return (
      <div className="flex flex-col gap-4 px-7 py-5">
        <h1 className="text-xl font-semibold leading-7">{t('title')}</h1>
        <section className="rounded-[10px] border border-line bg-panel"><EmptyState title={t('adminOnly')} /></section>
      </div>
    );
  }

  const emptyList = Boolean(servers.data) && items.length === 0;

  return (
    <PinnedPage
      scroll="card"
      header={
        <>
          <PageHeader
            title={<span className="inline-flex items-center gap-1">{t('title')}<InfoTip>{t('about')}</InfoTip></span>}
            actions={(
              <>
                <Button onClick={() => setEndpoint({ key: Date.now(), open: true })}>{t('viewEndpoint')}</Button>
                {!emptyList && (
                  <Button variant="primary" onClick={() => setEditing({ key: Date.now() })}>{t('addServer')}</Button>
                )}
              </>
            )}
          />

          {items.length > 0 && (
            <div className="flex items-center gap-3">
              <SearchBox value={query} onChange={setQuery} label={t('search.label')} placeholder={t('search.placeholder')} className="w-[280px] max-w-full" />
              <span className="text-xs tabular-nums text-dim">{t('search.total', { count: needle ? shown.length : items.length })}</span>
            </div>
          )}
          {activeTestError && !open && <p role="alert" className="ui-reveal text-[13px] text-bad">{t('actions.testFailed', { message: activeTestError.message })}</p>}
        </>
      }
    >
      <div role="region" aria-label={t('list.label')}>
        {servers.isPending && <SkeletonRows rows={3} />}
        {servers.isError && (
          <EmptyState tone="bad" title={t('list.failed')} action={<Button size="sm" onClick={() => void servers.refetch()}>{t('retry')}</Button>}>{servers.error.message}</EmptyState>
        )}
        {servers.data && items.length === 0 && (
          <EmptyState
            icon={<Blocks size={18} strokeWidth={1.8} />}
            title={t('list.emptyTitle')}
            action={<Button variant="primary" onClick={() => setEditing({ key: Date.now() })}>{t('addServer')}</Button>}
          >
            {t('list.emptyHint')}
          </EmptyState>
        )}
        {items.length > 0 && (
          shown.length === 0 ? (
            <EmptyState title={t('list.noMatch')} action={<Button size="sm" onClick={() => setQuery('')}>{t('search.clear')}</Button>} />
          ) : (
            <Table className="min-w-[760px]">
              <THead>
                <Tr>
                  <Th>{t('list.columns.service')}</Th>
                  <Th>{t('list.columns.status')}</Th>
                  <Th>{t('list.columns.tools')}</Th>
                  <Th>{t('list.columns.address')}</Th>
                  <Th>{t('list.columns.lastCall')}</Th>
                  <Th><span className="sr-only">{t('list.columns.actions')}</span></Th>
                </Tr>
              </THead>
              <TBody>
                {shown.map(server => (
                  <ServerRow
                    key={server.id} server={server} stats={stats.get(server.id)} selected={server.id === openID}
                    actions={actions} onOpen={() => setOpenID(server.id)}
                  />
                ))}
              </TBody>
            </Table>
          )
        )}
      </div>

      <ServerDrawer
        open={!!open} server={open ?? keptOpen} actions={actions} onClose={() => setOpenID(null)}
        testError={activeTestError && activeTestError.id === (open ?? keptOpen)?.id ? activeTestError.message : ''}
      />
      {keptEditing && (
        <ServerDialog
          key={keptEditing.key} open={!!editing} server={keptEditing.server}
          stdioAllowed={servers.data?.stdio_allowed ?? false}
          onSaved={savedID => setTestError(current => (current?.id === savedID ? null : current))}
          onDone={() => setEditing(null)}
        />
      )}
      {keptRemoving && (
        <RemoveServer
          key={keptRemoving.id} server={keptRemoving} open={!!removing} onClose={() => setRemoving(null)}
          onRemoved={() => {
            if (openID === keptRemoving.id) setOpenID(null);
            setTestError(current => (current?.id === keptRemoving.id ? null : current));
          }}
        />
      )}
      {endpoint && <EndpointDialog key={endpoint.key} open={endpoint.open} onDone={() => setEndpoint({ ...endpoint, open: false })} />}
    </PinnedPage>
  );
}

function RemoveServer({ server, open, onClose, onRemoved }: { server: McpServer; open: boolean; onClose: () => void; onRemoved: () => void }) {
  const { t } = useTranslation('mcp');
  const remove = useDeleteServer(server.id);
  return (
    <ConfirmDialog
      open={open} onOpenChange={next => { if (!next) { remove.reset(); onClose(); } }}
      title={t('remove.title', { name: server.name })} confirm={t('actions.remove')} pending={remove.isPending}
      error={remove.isError ? remove.error.message : undefined}
      onConfirm={() => remove.mutate(undefined, { onSuccess: () => { onRemoved(); onClose(); } })}
    >
      {t('remove.text')}
    </ConfirmDialog>
  );
}
