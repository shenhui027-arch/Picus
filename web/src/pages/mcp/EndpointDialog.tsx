import { ChevronRight, KeyRound, Trash2 } from 'lucide-react';
import { useId, useState, type FormEvent } from 'react';
import { formatAgo, formatTime, useTimezone } from '../incidents/time';
import { Button, EmptyState } from '../../ui';
import { useCreateToken, useDeleteToken, useEndpoint, useTokens, type AccessToken, type NewAccessToken } from './api';
import { Confirm, CopyButton, Dialog, Expand, IconButton, SkeletonRows, ease, easeBase, inputClass } from './parts';
import { s } from './strings';

function TokenRow({ token }: { token: AccessToken }) {
  const timezone = useTimezone();
  const remove = useDeleteToken(token.id);
  const [confirming, setConfirming] = useState(false);
  return (
    <li className="flex items-center gap-3 border-t border-panel-2 py-2.5 first:border-t-0">
      <KeyRound size={15} aria-hidden className="shrink-0 text-dim" />
      <span className="flex min-w-0 flex-1 flex-col">
        <span className="truncate text-[13px] font-medium">{token.name}</span>
        <span className="truncate text-xs text-dim">
          {s.tokenMeta(token.created_by_name || token.created_by || s.dash, formatTime(token.created_at, timezone))}
        </span>
      </span>
      <span className="whitespace-nowrap text-xs tabular-nums text-muted" title={token.last_used_at ? formatTime(token.last_used_at, timezone) : undefined}>
        {token.last_used_at ? s.tokenUsed(formatAgo(token.last_used_at)) : <span className="text-dim">{s.neverUsed}</span>}
      </span>
      <IconButton label={s.removeToken(token.name)} onClick={() => setConfirming(true)} className="hover:text-bad"><Trash2 size={15} aria-hidden /></IconButton>
      <Confirm
        open={confirming} danger title={s.removeToken(token.name)} text={s.tokenRemoveText} confirmLabel={s.confirmRemove}
        pending={remove.isPending} error={remove.isError ? remove.error.message : undefined} onClose={() => setConfirming(false)}
        onConfirm={() => remove.mutate(undefined, { onSuccess: () => setConfirming(false) })}
      />
    </li>
  );
}

/** Admin: lists, creates and deletes access tokens. The plaintext of a new token lives only in this component's state. */
function Tokens() {
  const tokens = useTokens(true);
  const create = useCreateToken();
  const [name, setName] = useState('');
  const [created, setCreated] = useState<NewAccessToken | null>(null);

  function submit(event: FormEvent) {
    event.preventDefault();
    create.mutate(name.trim(), { onSuccess: token => { setCreated(token); setName(''); } });
  }

  return (
    <section aria-label={s.tokens} className="flex flex-col gap-3">
      <h3 className="text-[13px] font-semibold">{s.tokens}</h3>
      <Expand open={!!created}>
        {created && (
          <div role="status" className="flex flex-col gap-2.5 rounded-lg border border-accent/60 bg-accent-soft px-3.5 py-3">
            <p className="flex flex-wrap items-baseline gap-x-2 text-xs">
              <span className="font-semibold text-accent-text">{s.tokenOnce}</span>
              <span className="text-muted">{s.tokenOnceHint}</span>
            </p>
            <div className="flex items-center gap-2">
              <code className="min-w-0 flex-1 select-all break-all rounded-md border border-line bg-code-bg px-2.5 py-1.5 font-mono text-xs text-code-fg">{created.token}</code>
              <CopyButton text={created.token} label={s.copyToken} variant="primary" />
            </div>
            <div><Button size="sm" variant="ghost" className="-ml-2" onClick={() => setCreated(null)}>{s.tokenSaved}</Button></div>
          </div>
        )}
      </Expand>
      <form onSubmit={submit} className="flex items-center gap-2">
        <input
          aria-label={s.newTokenName} required value={name} onChange={event => setName(event.target.value)} placeholder={s.newTokenPlaceholder}
          className={`${inputClass} min-w-0 flex-1`}
        />
        <Button type="submit" disabled={create.isPending || name.trim() === ''} className="h-8 active:scale-[0.97]">{create.isPending ? s.creating : s.newToken}</Button>
      </form>
      {create.isError && <p role="alert" className="text-xs text-bad">{create.error.message}</p>}
      {tokens.isPending && <SkeletonRows rows={2} />}
      {tokens.isError && <EmptyState tone="bad" title={s.tokensFailed} action={<Button size="sm" onClick={() => void tokens.refetch()}>{s.retry}</Button>}>{tokens.error.message}</EmptyState>}
      {tokens.data && tokens.data.total === 0 && <p className="text-[13px] text-dim">{s.noTokens}</p>}
      {tokens.data && tokens.data.total > 0 && (
        <ul className="m-0 list-none rounded-lg border border-line px-3 py-0">{tokens.data.items.map(token => <TokenRow key={token.id} token={token} />)}</ul>
      )}
    </section>
  );
}

/** The address of this platform's own MCP service, what it offers, a client config, and (for admins) the access tokens. */
export function EndpointDialog({ open, admin, onDone }: { open: boolean; admin: boolean; onDone: () => void }) {
  const endpoint = useEndpoint();
  const [showTools, setShowTools] = useState(false);
  const toolsID = useId();
  const url = endpoint.data?.url ?? '';
  const config = JSON.stringify({ mcpServers: { picus: { type: 'http', url, headers: { Authorization: `Bearer ${s.tokenPlaceholder}` } } } }, null, 2);

  return (
    <Dialog open={open} title={s.endpointTitle} onClose={onDone} width="w-[640px]">
      <div className="flex flex-col gap-5 px-5 py-4">
        {endpoint.isPending && <SkeletonRows rows={3} />}
        {endpoint.isError && <EmptyState tone="bad" title={s.loadFailed} action={<Button size="sm" onClick={() => void endpoint.refetch()}>{s.retry}</Button>}>{endpoint.error.message}</EmptyState>}
        {endpoint.data && (
          <>
            <div className="flex items-center gap-2">
              <code aria-label={s.endpointLabel} className="min-w-0 flex-1 select-all break-all rounded-lg border border-line bg-code-bg px-3 py-2 font-mono text-[13px] text-code-fg">{endpoint.data.url}</code>
              <CopyButton text={endpoint.data.url} label={s.copyEndpoint} />
            </div>

            <section aria-label={s.exposedTools} className="flex flex-col">
              <button
                type="button" aria-expanded={showTools} aria-controls={toolsID} onClick={() => setShowTools(!showTools)}
                className={`-mx-2 flex items-center gap-1.5 rounded-md px-2 py-1 text-left text-[13px] font-semibold transition-colors ${ease} hover:bg-panel-2/60`}
              >
                <ChevronRight size={15} aria-hidden className={`text-dim transition-transform ${easeBase} ${showTools ? 'rotate-90' : ''}`} />
                {s.exposedTools}
                <span className="font-normal tabular-nums text-dim">{s.exposedToolsCount(endpoint.data.tools.length)}</span>
              </button>
              <Expand open={showTools} id={toolsID}>
                <ul className="m-0 flex list-none flex-wrap gap-1.5 p-0 pl-6 pt-2">
                  {endpoint.data.tools.map(tool => (
                    <li key={tool.name} title={tool.description} className="rounded bg-panel-2 px-1.5 font-mono text-xs leading-[22px] text-code-fg">{tool.name}</li>
                  ))}
                </ul>
              </Expand>
            </section>

            <section aria-label={s.clientConfig} className="flex flex-col gap-2">
              <div className="flex items-center gap-2">
                <h3 className="flex-1 text-[13px] font-semibold">{s.clientConfig}</h3>
                <CopyButton text={config} label={s.copyConfig} />
              </div>
              <pre className="m-0 overflow-x-auto rounded-lg border border-line bg-code-bg px-3 py-2.5 font-mono text-xs leading-5 text-code-fg">{config}</pre>
            </section>
          </>
        )}
        {admin && <div className="border-t border-panel-2 pt-4"><Tokens /></div>}
      </div>
    </Dialog>
  );
}
