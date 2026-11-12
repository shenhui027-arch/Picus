import { Pencil, RefreshCw, Trash2, TriangleAlert } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatAgo, formatRecent } from '../../lib/format';
import { useMe } from '../../lib/session';
import { Badge, Button, EmptyState, InfoTip, Tooltip, useKept } from '../../ui';
import { useTimezone } from '../incidents/time';
import { useConnectServer, useDeleteServer, useServers, useToolStats, type McpServer, type ToolStats } from './api';
import { EndpointDialog } from './EndpointDialog';
import { Confirm, IconButton, SearchBox, ServerStatus, SkeletonRows, WriteCount } from './parts';
import { ServerDialog } from './ServerDialog';
import { ServerDrawer } from './ServerDrawer';
import { addressOf, type ServerActions } from './server';

/** Columns shared by the header and every row, so they line up. */
const columns = (admin: boolean) =>
  `grid items-center gap-x-4 px-4 ${admin
    ? 'grid-cols-[minmax(180px,1.25fr)_88px_minmax(104px,auto)_minmax(140px,2fr)_92px_104px]'
    : 'grid-cols-[minmax(180px,1.25fr)_88px_minmax(104px,auto)_minmax(140px,2fr)_92px]'}`;

function ServerRow({ server, admin, stats, selected, actions, onOpen }: {
  server: McpServer; admin: boolean; stats: ToolStats | undefined; selected: boolean; actions: ServerActions; onOpen: () => void;
}) {
  const { t } = useTranslation('mcp');
  const timezone = useTimezone();
  const busy = actions.testing(server);
  return (
    <li
      className={`motion-fast group relative ${columns(admin)} h-[52px] border-t border-panel-2 text-[13px] transition-colors first:border-t-0
        ${selected ? 'bg-selected' : 'hover:bg-panel-2/50'}`}
    >
      <span aria-hidden className={`motion-fast absolute inset-y-0 left-0 w-[3px] bg-accent-fg transition-opacity ${selected ? 'opacity-100' : 'opacity-0'}`} />
      <span className="flex min-w-0 items-center gap-2">
        {/* The name is the row's click target, stretched over the whole row; the action buttons sit above it. */}
        <button
          type="button" onClick={onOpen} aria-label={t('list.open', { name: server.name })}
          className="min-w-0 truncate text-left font-medium after:absolute after:inset-0 after:content-[''] focus-visible:outline-none focus-visible:after:rounded-[9px] focus-visible:after:outline-2 focus-visible:after:-outline-offset-2 focus-visible:after:outline-accent-fg"
        >
          {server.name}
        </button>
        <Badge>{t(`transport.${server.transport}`)}</Badge>
      </span>
      <span><ServerStatus server={server} /></span>
      <span className="flex items-center gap-1.5 whitespace-nowrap tabular-nums text-muted">
        {stats ? t('toolsEnabled', { enabled: stats.enabled, count: server.tool_count }) : t('list.toolCount', { count: server.tool_count })}
        {server.omitted_tools > 0 && (
          <Tooltip content={t('omitted', { count: server.omitted_tools })}>
            <span tabIndex={0} role="img" aria-label={t('omitted', { count: server.omitted_tools })} className="inline-flex text-warn"><TriangleAlert size={14} aria-hidden /></span>
          </Tooltip>
        )}
        {!!stats?.writes && <WriteCount count={stats.writes} />}
      </span>
      {addressOf(server) ? (
        <Tooltip content={addressOf(server)}><span className="truncate font-mono text-xs text-dim">{addressOf(server)}</span></Tooltip>
      ) : <span className="text-dim">—</span>}
      {server.last_called_at ? (
        <Tooltip content={formatRecent(server.last_called_at, timezone)}><span className="whitespace-nowrap tabular-nums text-muted">{formatAgo(server.last_called_at)}</span></Tooltip>
      ) : <span className="whitespace-nowrap text-dim">{t('list.neverCalled')}</span>}
      {admin && (
        <span className="relative z-10 flex items-center justify-end gap-0.5">
          <IconButton label={t('actions.testNamed', { name: server.name })} disabled={busy} onClick={() => actions.test(server)}>
            <RefreshCw size={15} aria-hidden className={busy ? 'animate-spin' : ''} />
          </IconButton>
          <IconButton label={t('actions.editNamed', { name: server.name })} onClick={() => actions.edit(server)}><Pencil size={15} aria-hidden /></IconButton>
          <IconButton label={t('actions.removeNamed', { name: server.name })} onClick={() => actions.remove(server)} className="hover:text-bad"><Trash2 size={15} aria-hidden /></IconButton>
        </span>
      )}
    </li>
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
  const [testError, setTestError] = useState<{ id: number; message: string } | null>(null);

  const items = useMemo(() => servers.data?.items ?? [], [servers.data]);
  const stats = useToolStats(useMemo(() => items.map(server => server.id), [items]));
  const needle = query.trim().toLowerCase();
  const shown = needle ? items.filter(server => [server.name, addressOf(server)].some(text => text.toLowerCase().includes(needle))) : items;
  const open = items.find(server => server.id === openID);
  const keptOpen = useKept(open);
  const keptEditing = useKept(editing);
  const keptRemoving = useKept(removing);

  const actions: ServerActions = {
    test: server => {
      setTestError(null);
      connect.mutate(server.id, { onError: error => setTestError({ id: server.id, message: error.message }) });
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

  return (
    <div className="flex flex-col gap-4 px-7 py-5">
      <header className="flex flex-wrap items-center gap-x-3 gap-y-2.5">
        <div className="flex min-w-0 flex-1 items-center gap-1">
          <h1 className="text-xl font-semibold leading-7">{t('title')}</h1>
          <InfoTip>{t('about')}</InfoTip>
        </div>
        <Button onClick={() => setEndpoint({ key: Date.now(), open: true })}>{t('viewEndpoint')}</Button>
        <Button variant="primary" onClick={() => setEditing({ key: Date.now() })}>{t('addServer')}</Button>
      </header>

      {items.length > 0 && (
        <div className="flex items-center gap-3">
          <SearchBox value={query} onChange={setQuery} label={t('search.label')} placeholder={t('search.placeholder')} className="w-[280px] max-w-full" />
          <span className="text-xs tabular-nums text-dim">{t('search.total', { count: needle ? shown.length : items.length })}</span>
        </div>
      )}

      <section aria-label={t('list.label')} className="overflow-hidden rounded-[10px] border border-line bg-panel">
        {servers.isPending && <SkeletonRows rows={3} />}
        {servers.isError && (
          <EmptyState tone="bad" title={t('list.failed')} action={<Button size="sm" onClick={() => void servers.refetch()}>{t('retry')}</Button>}>{servers.error.message}</EmptyState>
        )}
        {servers.data && items.length === 0 && (
          <EmptyState title={t('list.emptyTitle')} action={<Button size="sm" onClick={() => setEditing({ key: Date.now() })}>{t('addServer')}</Button>} />
        )}
        {items.length > 0 && (
          <div className="overflow-x-auto">
            <div className="min-w-[760px]">
              <div aria-hidden className={`${columns(admin)} h-9 border-b border-panel-2 text-xs text-dim`}>
                <span>{t('list.columns.service')}</span><span>{t('list.columns.status')}</span><span>{t('list.columns.tools')}</span><span>{t('list.columns.address')}</span><span>{t('list.columns.lastCall')}</span>
                {admin && <span />}
              </div>
              {shown.length === 0 ? (
                <EmptyState title={t('list.noMatch')} action={<Button size="sm" onClick={() => setQuery('')}>{t('search.clear')}</Button>} />
              ) : (
                <ul className="m-0 list-none p-0">
                  {shown.map(server => (
                    <ServerRow
                      key={server.id} server={server} admin={admin} stats={stats.get(server.id)} selected={server.id === openID}
                      actions={actions} onOpen={() => setOpenID(server.id)}
                    />
                  ))}
                </ul>
              )}
            </div>
          </div>
        )}
      </section>
      {testError && !open && <p role="alert" className="ui-reveal text-[13px] text-bad">{t('actions.testFailed', { message: testError.message })}</p>}

      <ServerDrawer
        open={!!open} server={open ?? keptOpen} admin={admin} actions={actions} onClose={() => setOpenID(null)}
        testError={testError && testError.id === (open ?? keptOpen)?.id ? testError.message : ''}
      />
      {keptEditing && (
        <ServerDialog
          key={keptEditing.key} open={!!editing} server={keptEditing.server}
          stdioAllowed={servers.data?.stdio_allowed ?? false} onDone={() => setEditing(null)}
        />
      )}
      {keptRemoving && <RemoveServer key={keptRemoving.id} server={keptRemoving} open={!!removing} onClose={() => setRemoving(null)} onRemoved={() => { if (openID === keptRemoving.id) setOpenID(null); }} />}
      {endpoint && <EndpointDialog key={endpoint.key} open={endpoint.open} admin={admin} onDone={() => setEndpoint({ ...endpoint, open: false })} />}
    </div>
  );
}

function RemoveServer({ server, open, onClose, onRemoved }: { server: McpServer; open: boolean; onClose: () => void; onRemoved: () => void }) {
  const { t } = useTranslation('mcp');
  const remove = useDeleteServer(server.id);
  return (
    <Confirm
      open={open} danger title={t('remove.title', { name: server.name })} text={t('remove.text')} confirmLabel={t('actions.remove')} cancelLabel={t('cancel')} pending={remove.isPending}
      error={remove.isError ? remove.error.message : undefined} onClose={onClose}
      onConfirm={() => remove.mutate(undefined, { onSuccess: () => { onRemoved(); onClose(); } })}
    />
  );
}
