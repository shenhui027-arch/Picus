import { useState } from 'react';
import { useMe } from '../../lib/session';
import { formatTime, useTimezone } from '../incidents/time';
import { Button, EmptyState, Page, PageHeader, StatusPill, type Tone } from '../../ui';
import {
  useConnectServer, useDeleteServer, useServers, useServerTools, useUpdateTool,
  type KindSource, type McpServer, type McpTool, type ToolKind,
} from './api';
import { EndpointDialog } from './EndpointDialog';
import { ServerDialog } from './ServerDialog';
import { s } from './strings';

const transportLabel = { http: s.transportHttp, stdio: s.transportStdio } as const;
const sourceLabel: Record<KindSource, string> = { annotation: s.sourceAnnotation, manual: s.sourceManual, default: s.sourceDefault };

/** The status never claims more than was observed: a service that was never connected is "未连接", not connected. */
function statusOf(server: McpServer): { label: string; tone: Tone } {
  if (!server.enabled) return { label: s.statusDisabled, tone: 'neutral' };
  if (server.status === 'connected') return { label: s.statusConnected, tone: 'ok' };
  if (server.status === 'failed') return { label: s.statusFailed, tone: 'bad' };
  return { label: s.statusUnknown, tone: 'warn' };
}

const addressOf = (server: McpServer) => (server.transport === 'http' ? server.url : [server.command, ...server.args].join(' '));

function ToolRow({ serverID, tool, admin }: { serverID: number; tool: McpTool; admin: boolean }) {
  const update = useUpdateTool(serverID, tool.id);
  const [confirming, setConfirming] = useState(false);
  const write = tool.kind === 'write';

  function setKind(kind: ToolKind) {
    // Marking a write tool read-only lets the agent call it directly, so it needs a deliberate second step.
    if (write && kind === 'read') setConfirming(true);
    else update.mutate({ enabled: tool.enabled, kind });
  }

  return (
    <li className={`flex flex-col gap-1 border-t border-panel-2 py-2 ${write ? 'opacity-70' : ''}`}>
      <div className="flex items-center gap-2.5">
        <span className="min-w-0 flex-1">
          <span className="block break-all font-mono text-xs font-medium leading-[18px]">{tool.name}</span>
          <span title={tool.description} className="line-clamp-2 text-xs leading-[18px] text-muted">{tool.description || s.noDescription}</span>
        </span>
        <StatusPill tone={write ? 'warn' : 'ok'}>{write ? s.kindWrite : s.kindRead}</StatusPill>
        <label className="flex items-center gap-1.5 text-xs text-muted" title={write ? s.writeBlocked : undefined}>
          <input
            type="checkbox" checked={tool.enabled} disabled={!admin || write || update.isPending} aria-label={s.enableTool(tool.name)}
            onChange={event => update.mutate({ enabled: event.target.checked, kind: tool.kind })} className="size-4 accent-accent"
          />
          {s.enable}
        </label>
      </div>
      <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-dim">
        <span>{s.kindSource(sourceLabel[tool.kind_source])}</span>
        {write && <span>{s.writeBlocked}</span>}
        {admin && (
          <select
            aria-label={s.kindSelectLabel(tool.name)} value={tool.kind} disabled={update.isPending}
            onChange={event => setKind(event.target.value as ToolKind)}
            className="h-6 rounded border border-line-strong bg-bg px-1 text-xs text-fg"
          >
            <option value="read">{s.markRead}</option>
            <option value="write">{s.markWrite}</option>
          </select>
        )}
      </div>
      {confirming && (
        <div role="alertdialog" aria-label={s.confirmReadLabel(tool.name)} className="flex flex-wrap items-center gap-2 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2">
          <span className="min-w-0 flex-1 text-xs leading-5">{s.confirmReadText}</span>
          <Button size="sm" disabled={update.isPending} onClick={() => update.mutate({ enabled: tool.enabled, kind: 'read' }, { onSuccess: () => setConfirming(false) })}>{s.confirmRead}</Button>
          <Button size="sm" variant="ghost" onClick={() => setConfirming(false)}>{s.cancel}</Button>
        </div>
      )}
      {update.isError && <p role="alert" className="text-xs text-bad">{update.error.message}</p>}
    </li>
  );
}

function DetailPanel({ server, admin, onEdit }: { server: McpServer; admin: boolean; onEdit: (server: McpServer) => void }) {
  const timezone = useTimezone();
  const tools = useServerTools(server.id);
  const connect = useConnectServer();
  const remove = useDeleteServer(server.id);
  const [confirming, setConfirming] = useState(false);
  const status = statusOf(server);

  return (
    <aside aria-label={s.detailLabel(server.name)} className="flex min-w-0 flex-col gap-3 rounded-[10px] border border-line bg-panel p-4">
      <div className="flex flex-wrap items-center gap-2">
        <h2 className="min-w-0 flex-1 break-all text-base font-semibold leading-6">{server.name}</h2>
        {admin && !confirming && (
          <>
            <Button size="sm" aria-label={s.reconnectLabel(server.name)} disabled={connect.isPending} onClick={() => connect.mutate(server.id)}>{connect.isPending ? s.reconnecting : s.reconnect}</Button>
            <Button size="sm" aria-label={s.editLabel(server.name)} onClick={() => onEdit(server)}>{s.edit}</Button>
            <Button size="sm" variant="ghost" aria-label={s.removeLabel(server.name)} onClick={() => setConfirming(true)}>{s.remove}</Button>
          </>
        )}
      </div>
      {confirming && (
        <div role="alertdialog" aria-label={s.confirmRemoveLabel(server.name)} className="flex flex-wrap items-center gap-2 rounded-lg border border-bad-line bg-bad-soft px-3 py-2">
          <span className="min-w-0 flex-1 text-xs leading-5 text-bad-text">{s.confirmRemoveText}</span>
          <Button size="sm" variant="danger" disabled={remove.isPending} onClick={() => remove.mutate()}>{s.confirmRemove}</Button>
          <Button size="sm" variant="ghost" onClick={() => setConfirming(false)}>{s.cancel}</Button>
        </div>
      )}
      {remove.isError && <p role="alert" className="text-xs text-bad">{remove.error.message}</p>}
      <div role="status" className="text-xs">
        {connect.isError && <p className="text-bad">{s.reconnectFailed(connect.error.message)}</p>}
      </div>
      <dl className="m-0 grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-1.5 text-[13px]">
        <dt className="text-muted">{server.transport === 'http' ? s.address : s.command}</dt>
        <dd className="m-0 break-all font-mono text-xs leading-5">{addressOf(server) || s.noAddress}</dd>
        <dt className="text-muted">{s.credentials}</dt>
        <dd className="m-0">{server.has_credentials ? s.credentialsSaved : s.credentialsNone}</dd>
        <dt className="text-muted">{s.status}</dt>
        <dd className="m-0 flex flex-col gap-1">
          <span><StatusPill tone={status.tone}>{status.label}</StatusPill></span>
          {server.status === 'failed' && server.last_error && <span className="break-words text-xs text-bad-text">{s.failureReason(server.last_error)}</span>}
          {server.status === 'unknown' && server.enabled && <span className="text-xs text-dim">{s.neverConnected}</span>}
        </dd>
        <dt className="text-muted">{s.lastChecked}</dt>
        <dd className="m-0 tabular-nums">{server.last_checked_at ? formatTime(server.last_checked_at, timezone) : s.neverChecked}</dd>
      </dl>
      <h3 className="mt-1 border-t border-panel-2 pt-3 text-[13px] font-semibold">{s.toolsHeading(tools.data ? tools.data.total : server.tool_count)}</h3>
      {tools.isPending && <EmptyState title={s.loadingTools} />}
      {tools.isError && <EmptyState tone="bad" title={s.toolsFailed} action={<Button onClick={() => void tools.refetch()}>{s.retry}</Button>}>{tools.error.message}</EmptyState>}
      {tools.data && tools.data.total === 0 && <p className="text-[13px] text-muted">{admin ? s.noToolsAdmin : s.noToolsViewer}</p>}
      {tools.data && tools.data.total > 0 && (
        <ul className="m-0 flex list-none flex-col p-0">
          {tools.data.items.map(tool => <ToolRow key={tool.id} serverID={server.id} tool={tool} admin={admin} />)}
        </ul>
      )}
      <p className="text-xs leading-[18px] text-dim">{s.toolsFooter}</p>
    </aside>
  );
}

const th = 'px-2 py-2.5 font-medium first:pl-4 last:pr-4';
const td = 'px-2 py-2.5 first:pl-4 last:pr-4';

/** MCP: external services whose read-only tools the assistant and investigations can call, and this platform's own MCP address. */
export function McpPage() {
  const me = useMe();
  const servers = useServers();
  const timezone = useTimezone();
  const admin = me.data?.role === 'admin';
  const [selected, setSelected] = useState<number | null>(null);
  const [editing, setEditing] = useState<McpServer | 'new' | null>(null);
  const [showEndpoint, setShowEndpoint] = useState(false);
  const items = servers.data?.items ?? [];
  const current = items.find(server => server.id === selected) ?? items[0];

  return (
    <Page>
      <PageHeader
        title={s.title}
        description={s.description}
        actions={(
          <>
            <Button aria-label={s.viewEndpoint} onClick={() => setShowEndpoint(true)}>{s.viewEndpoint}</Button>
            {admin && <Button variant="primary" aria-label={s.addServer} onClick={() => setEditing('new')}>{s.addServer}</Button>}
          </>
        )}
      />
      {servers.isPending && <div className="rounded-[10px] border border-line bg-panel"><EmptyState title={s.loadingServers} /></div>}
      {servers.isError && (
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState tone="bad" title={s.serversFailed} action={<Button onClick={() => void servers.refetch()}>{s.retry}</Button>}>{servers.error.message}</EmptyState>
        </div>
      )}
      {servers.data && servers.data.total === 0 && (
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState
            title={s.emptyTitle}
            action={admin ? <Button variant="primary" onClick={() => setEditing('new')}>{s.addServer}</Button> : undefined}
          >
            {s.emptyBody}{admin ? s.emptyAdmin : s.emptyViewer}
          </EmptyState>
        </div>
      )}
      {servers.data && servers.data.total > 0 && current && (
        <div className="flex flex-wrap items-start gap-4">
          <section aria-label={s.serverList} className="min-w-0 flex-[999_1_560px] overflow-x-auto rounded-[10px] border border-line bg-panel">
            <table className="w-full min-w-[680px] border-collapse text-left text-[13px] leading-5">
              <thead className="text-xs text-dim">
                <tr><th className={th}>{s.colService}</th><th className={th}>{s.colTransport}</th><th className={th}>{s.colStatus}</th><th className={`${th} text-right`}>{s.colTools}</th><th className={th}>{s.colLastCall}</th></tr>
              </thead>
              <tbody>
                {items.map(server => {
                  const status = statusOf(server);
                  const active = server.id === current.id;
                  return (
                    <tr
                      key={server.id} tabIndex={0} aria-selected={active} aria-label={s.selectServer(server.name)}
                      onClick={() => setSelected(server.id)}
                      onKeyDown={event => { if (event.key === 'Enter' || event.key === ' ') { event.preventDefault(); setSelected(server.id); } }}
                      className={`cursor-pointer border-t border-panel-2 ${active ? 'bg-selected shadow-[inset_3px_0_0_var(--color-accent-fg)]' : 'hover:bg-panel-2'}`}
                    >
                      <td className={td}>
                        <span className="block font-semibold">{server.name}</span>
                        <span className="block break-all font-mono text-xs leading-[18px] text-muted">{addressOf(server)}</span>
                      </td>
                      <td className={`${td} text-muted`}>{transportLabel[server.transport]}</td>
                      <td className={td}><StatusPill tone={status.tone}>{status.label}</StatusPill></td>
                      <td className={`${td} text-right tabular-nums`}>{server.tool_count}</td>
                      <td className={`${td} whitespace-nowrap text-muted`}>{server.last_called_at ? formatTime(server.last_called_at, timezone) : s.neverCalled}</td>
                    </tr>
                  );
                })}
              </tbody>
            </table>
          </section>
          <div className="min-w-0 flex-[1_1_360px]">
            <DetailPanel key={current.id} server={current} admin={admin} onEdit={setEditing} />
          </div>
        </div>
      )}
      {editing && (
        <ServerDialog
          key={editing === 'new' ? 'new' : editing.id} server={editing === 'new' ? undefined : editing}
          stdioAllowed={servers.data?.stdio_allowed ?? false} onDone={() => setEditing(null)}
        />
      )}
      {showEndpoint && <EndpointDialog admin={admin} onDone={() => setShowEndpoint(false)} />}
    </Page>
  );
}
