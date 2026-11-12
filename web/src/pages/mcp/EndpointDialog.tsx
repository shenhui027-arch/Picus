import { useState, type FormEvent } from 'react';
import { formatTime, useTimezone } from '../incidents/time';
import { Button, EmptyState } from '../../ui';
import { useCreateToken, useDeleteToken, useEndpoint, useTokens, type AccessToken, type NewAccessToken } from './api';
import { CopyButton, Dialog, Field, inputClass } from './parts';
import { s } from './strings';

function TokenRow({ token }: { token: AccessToken }) {
  const timezone = useTimezone();
  const remove = useDeleteToken(token.id);
  const [confirming, setConfirming] = useState(false);
  const td = 'px-2 py-2 align-top first:pl-0 last:pr-0';
  return (
    <tr className="border-t border-panel-2">
      <td className={`${td} font-medium`}>{token.name}</td>
      <td className={td}>{token.created_by_name || token.created_by || s.dash}</td>
      <td className={`${td} whitespace-nowrap tabular-nums`}>{formatTime(token.created_at, timezone)}</td>
      <td className={`${td} whitespace-nowrap tabular-nums`}>{token.last_used_at ? formatTime(token.last_used_at, timezone) : <span className="text-dim">{s.neverUsed}</span>}</td>
      <td className={td}>
        {confirming ? (
          <span className="flex flex-wrap items-center gap-2">
            <span className="text-xs text-muted">{s.tokenRemoveText}</span>
            <Button size="sm" variant="danger" aria-label={s.confirmRemoveToken(token.name)} disabled={remove.isPending} onClick={() => remove.mutate()}>{s.confirmRemove}</Button>
            <Button size="sm" variant="ghost" onClick={() => setConfirming(false)}>{s.cancel}</Button>
          </span>
        ) : (
          <Button size="sm" variant="ghost" aria-label={s.removeToken(token.name)} onClick={() => setConfirming(true)}>{s.remove}</Button>
        )}
        {remove.isError && <p role="alert" className="mt-1 text-xs text-bad">{remove.error.message}</p>}
      </td>
    </tr>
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

  const th = 'px-2 py-1.5 font-medium first:pl-0 last:pr-0';
  return (
    <section aria-label={s.tokens} className="flex flex-col gap-2 border-t border-panel-2 pt-3">
      <h3 className="text-[13px] font-semibold">{s.tokens}</h3>
      {created && (
        <div role="status" className="flex flex-col gap-1.5 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2.5">
          <p className="text-xs font-semibold text-warn">{s.tokenOnce}</p>
          <div className="flex items-center gap-2">
            <code className="min-w-0 flex-1 break-all rounded bg-code-bg px-2 py-1 font-mono text-xs text-code-fg">{created.token}</code>
            <CopyButton text={created.token} label={s.copyToken} />
          </div>
          <div><Button size="sm" variant="ghost" onClick={() => setCreated(null)}>{s.hideToken}</Button></div>
        </div>
      )}
      <form onSubmit={submit} className="flex items-end gap-2">
        <div className="min-w-0 flex-1">
          <Field label={s.newTokenName}>
            {props => <input {...props} required value={name} onChange={event => setName(event.target.value)} placeholder={s.newTokenPlaceholder} className={inputClass} />}
          </Field>
        </div>
        <Button type="submit" aria-label={s.newToken} disabled={create.isPending || name.trim() === ''}>{create.isPending ? s.creating : s.create}</Button>
      </form>
      {create.isError && <p role="alert" className="text-xs text-bad">{create.error.message}</p>}
      {tokens.isPending && <EmptyState title={s.loadingTokens} />}
      {tokens.isError && <EmptyState tone="bad" title={s.tokensFailed} action={<Button onClick={() => void tokens.refetch()}>{s.retry}</Button>}>{tokens.error.message}</EmptyState>}
      {tokens.data && tokens.data.total === 0 && <p className="text-[13px] text-muted">{s.noTokens}</p>}
      {tokens.data && tokens.data.total > 0 && (
        <div className="overflow-x-auto">
          <table className="w-full min-w-[520px] border-collapse text-left text-[13px] leading-5">
            <thead className="text-xs text-dim">
              <tr><th className={th}>{s.tokenName}</th><th className={th}>{s.tokenCreator}</th><th className={th}>{s.tokenCreated}</th><th className={th}>{s.tokenLastUsed}</th><th className={th}>{s.tokenActions}</th></tr>
            </thead>
            <tbody>{tokens.data.items.map(token => <TokenRow key={token.id} token={token} />)}</tbody>
          </table>
        </div>
      )}
    </section>
  );
}

/** The address of this platform's own MCP service, how to authenticate, a config example and (for admins) the tokens. */
export function EndpointDialog({ admin, onDone }: { admin: boolean; onDone: () => void }) {
  const endpoint = useEndpoint();
  const url = endpoint.data?.url ?? '';
  const example = JSON.stringify({ mcpServers: { picus: { type: 'http', url, headers: { Authorization: `Bearer ${s.tokenPlaceholder}` } } } }, null, 2);

  return (
    <Dialog title={s.endpointTitle} onClose={onDone} wide>
      <div className="flex max-h-[calc(100vh-120px)] flex-col gap-3 overflow-y-auto px-4 py-3.5">
        {endpoint.isPending && <EmptyState title={s.loading} />}
        {endpoint.isError && <EmptyState tone="bad" title={s.loadFailed} action={<Button onClick={() => void endpoint.refetch()}>{s.retry}</Button>}>{endpoint.error.message}</EmptyState>}
        {endpoint.data && (
          <>
            <p className="text-[13px] text-muted">{s.endpointIntro}</p>
            <div className="flex items-center gap-2">
              <code aria-label={s.endpointLabel} className="min-w-0 flex-1 break-all rounded-lg border border-line bg-code-bg px-2.5 py-1.5 font-mono text-xs text-code-fg">{endpoint.data.url}</code>
              <CopyButton text={endpoint.data.url} label={s.copyEndpoint} />
            </div>
            <section aria-label={s.auth} className="flex flex-col gap-1">
              <h3 className="text-[13px] font-semibold">{s.auth}</h3>
              <p className="text-[13px] text-muted">{s.authText1}<code className="font-mono text-xs text-fg">{s.authHeader}</code>{s.authText2}</p>
              {!admin && <p className="text-xs text-dim">{s.tokensByAdmin}</p>}
            </section>
            <section aria-label={s.clientExample} className="flex flex-col gap-1">
              <div className="flex items-center gap-2">
                <h3 className="flex-1 text-[13px] font-semibold">{s.clientExample}</h3>
                <CopyButton text={example} label={s.copyExample} />
              </div>
              <pre className="overflow-x-auto rounded-lg border border-line bg-code-bg p-2.5 font-mono text-xs leading-5 text-code-fg">{example}</pre>
            </section>
            <section aria-label={s.exposedToolsLabel} className="flex flex-col gap-1">
              <h3 className="text-[13px] font-semibold">{s.exposedTools(endpoint.data.tools.length)}</h3>
              <ul className="m-0 flex list-none flex-col p-0">
                {endpoint.data.tools.map(tool => (
                  <li key={tool.name} className="flex flex-col border-t border-panel-2 py-1.5">
                    <span className="font-mono text-xs font-medium">{tool.name}</span>
                    <span className="text-xs text-muted">{tool.description}</span>
                  </li>
                ))}
              </ul>
            </section>
          </>
        )}
        {admin && <Tokens />}
        <div><Button onClick={onDone}>{s.close}</Button></div>
      </div>
    </Dialog>
  );
}
