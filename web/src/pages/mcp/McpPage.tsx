import { Pencil, RefreshCw, Search, Trash2 } from 'lucide-react';
import { useMemo, useState } from 'react';
import { useMe } from '../../lib/session';
import { formatAgo, formatTime, useTimezone } from '../incidents/time';
import { Button, EmptyState, StatusPill } from '../../ui';
import { useKept } from '../../ui/Drawer';
import { useConnectServer, useDeleteServer, useServers, useWriteCounts, type McpServer } from './api';
import { EndpointDialog } from './EndpointDialog';
import { Confirm, IconButton, InfoTip, SkeletonRows, Tag, ease } from './parts';
import { ServerDialog } from './ServerDialog';
import { ServerDrawer } from './ServerDrawer';
import { addressOf, statusOf, transportLabel, type ServerActions } from './server';
import { s } from './strings';

/** Columns shared by the header and every row, so they line up. */
const columns = (admin: boolean) =>
  `grid items-center gap-x-4 px-4 ${admin
    ? 'grid-cols-[minmax(180px,1.25fr)_88px_minmax(104px,auto)_minmax(140px,2fr)_92px_104px]'
    : 'grid-cols-[minmax(180px,1.25fr)_88px_minmax(104px,auto)_minmax(140px,2fr)_92px]'}`;

function ServerRow({ server, admin, writes, selected, actions, onOpen }: {
  server: McpServer; admin: boolean; writes: number | undefined; selected: boolean; actions: ServerActions; onOpen: () => void;
}) {
  const timezone = useTimezone();
  const status = statusOf(server);
  const busy = actions.testing(server);
  return (
    <li
      className={`group relative ${columns(admin)} h-[52px] border-t border-panel-2 text-[13px] transition-colors ${ease} first:border-t-0
        ${selected ? 'bg-selected' : 'hover:bg-panel-2/50'}`}
    >
      <span aria-hidden className={`absolute inset-y-0 left-0 w-[3px] bg-accent-fg transition-opacity ${ease} ${selected ? 'opacity-100' : 'opacity-0'}`} />
      <span className="flex min-w-0 items-center gap-2">
        {/* The name is the row's click target, stretched over the whole row; the action buttons sit above it. */}
        <button
          type="button" onClick={onOpen} aria-label={s.openServer(server.name)}
          className="min-w-0 truncate text-left font-medium after:absolute after:inset-0 after:content-[''] focus-visible:outline-none focus-visible:after:rounded-[9px] focus-visible:after:outline-2 focus-visible:after:-outline-offset-2 focus-visible:after:outline-accent-fg"
        >
          {server.name}
        </button>
        <Tag>{transportLabel[server.transport]}</Tag>
      </span>
      <span title={server.status === 'failed' ? server.last_error : undefined}><StatusPill tone={status.tone}>{status.label}</StatusPill></span>
      <span className="flex items-center gap-1.5 whitespace-nowrap tabular-nums text-muted">
        {s.toolCount(server.tool_count)}
        {!!writes && <Tag tone="warn" title={s.writeCountLabel(writes)}>{s.writeCount(writes)}</Tag>}
      </span>
      <span className="truncate font-mono text-xs text-dim" title={addressOf(server)}>{addressOf(server) || s.dash}</span>
      <span className="whitespace-nowrap tabular-nums text-muted" title={server.last_called_at ? formatTime(server.last_called_at, timezone) : undefined}>
        {server.last_called_at ? formatAgo(server.last_called_at) : <span className="text-dim">{s.neverCalled}</span>}
      </span>
      {admin && (
        <span className="relative z-10 flex items-center justify-end gap-0.5">
          <IconButton label={s.testLabel(server.name)} disabled={busy} onClick={() => actions.test(server)}>
            <RefreshCw size={15} aria-hidden className={busy ? 'animate-spin motion-reduce:animate-none' : ''} />
          </IconButton>
          <IconButton label={s.editLabel(server.name)} onClick={() => actions.edit(server)}><Pencil size={15} aria-hidden /></IconButton>
          <IconButton label={s.removeLabel(server.name)} onClick={() => actions.remove(server)} className="hover:text-bad"><Trash2 size={15} aria-hidden /></IconButton>
        </span>
      )}
    </li>
  );
}

/** MCP: external services whose read-only tools the assistant and investigations can call, and this platform's own MCP address. */
export function McpPage() {
  const me = useMe();
  const servers = useServers();
  const admin = me.data?.role === 'admin';
  const connect = useConnectServer();
  const [query, setQuery] = useState('');
  const [openID, setOpenID] = useState<number | null>(null);
  // Each open of a dialog is a fresh instance (a new key), so its form starts empty; closing keeps it until it has animated out.
  const [editing, setEditing] = useState<{ server?: McpServer; key: number } | null>(null);
  const [removing, setRemoving] = useState<McpServer | null>(null);
  const [endpoint, setEndpoint] = useState<{ key: number; open: boolean } | null>(null);
  const [testError, setTestError] = useState<{ id: number; message: string } | null>(null);

  const items = useMemo(() => servers.data?.items ?? [], [servers.data]);
  const writes = useWriteCounts(useMemo(() => items.map(server => server.id), [items]));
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

  return (
    <div className="flex flex-col gap-4 px-7 py-5">
      <header className="flex flex-wrap items-center gap-x-3 gap-y-2.5">
        <div className="flex min-w-0 flex-1 items-center gap-1">
          <h1 className="text-xl font-semibold leading-7">{s.title}</h1>
          <InfoTip label={s.aboutLabel}>{s.about}</InfoTip>
        </div>
        <Button onClick={() => setEndpoint({ key: Date.now(), open: true })}>{s.viewEndpoint}</Button>
        {admin && <Button variant="primary" onClick={() => setEditing({ key: Date.now() })}>{s.addServer}</Button>}
      </header>

      {items.length > 0 && (
        <div className="flex items-center gap-3">
          <label className={`flex h-8 w-[280px] max-w-full items-center gap-2 rounded-lg border border-line-strong bg-panel px-2.5 transition-[border-color] ${ease} focus-within:border-accent-fg/60`}>
            <Search size={14} aria-hidden className="shrink-0 text-dim" />
            <span className="sr-only">{s.searchLabel}</span>
            <input
              type="search" value={query} onChange={event => setQuery(event.target.value)} placeholder={s.searchPlaceholder}
              className="min-w-0 flex-1 border-0 bg-transparent text-[13px] text-fg outline-none placeholder:text-dim"
            />
          </label>
          <span className="text-xs tabular-nums text-dim">{s.total(needle ? shown.length : items.length)}</span>
        </div>
      )}

      <section aria-label={s.serverList} className="overflow-hidden rounded-[10px] border border-line bg-panel">
        {servers.isPending && <SkeletonRows rows={3} />}
        {servers.isError && (
          <EmptyState tone="bad" title={s.serversFailed} action={<Button size="sm" onClick={() => void servers.refetch()}>{s.retry}</Button>}>{servers.error.message}</EmptyState>
        )}
        {servers.data && items.length === 0 && (
          <EmptyState title={s.emptyTitle} action={admin ? <Button size="sm" onClick={() => setEditing({ key: Date.now() })}>{s.addServer}</Button> : undefined}>
            {admin ? null : s.emptyViewer}
          </EmptyState>
        )}
        {items.length > 0 && (
          <div className="overflow-x-auto">
            <div className="min-w-[760px]">
              <div aria-hidden className={`${columns(admin)} h-9 border-b border-panel-2 text-xs text-dim`}>
                <span>{s.colService}</span><span>{s.colStatus}</span><span>{s.colTools}</span><span>{s.colAddress}</span><span>{s.colLastCall}</span>
                {admin && <span />}
              </div>
              {shown.length === 0 ? (
                <EmptyState title={s.noMatch} action={<Button size="sm" onClick={() => setQuery('')}>{s.clearSearch}</Button>} />
              ) : (
                <ul className="m-0 list-none p-0">
                  {shown.map(server => (
                    <ServerRow
                      key={server.id} server={server} admin={admin} writes={writes.get(server.id)} selected={server.id === openID}
                      actions={actions} onOpen={() => setOpenID(server.id)}
                    />
                  ))}
                </ul>
              )}
            </div>
          </div>
        )}
      </section>
      {testError && !open && <p role="alert" className="text-[13px] text-bad">{s.testFailed(testError.message)}</p>}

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
  const remove = useDeleteServer(server.id);
  return (
    <Confirm
      open={open} danger title={s.removeTitle(server.name)} text={s.removeText} confirmLabel={s.confirmRemove} pending={remove.isPending}
      error={remove.isError ? remove.error.message : undefined} onClose={onClose}
      onConfirm={() => remove.mutate(undefined, { onSuccess: () => { onRemoved(); onClose(); } })}
    />
  );
}
