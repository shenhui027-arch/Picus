import { ChevronRight, ExternalLink, KeyRound, ShieldAlert, ShieldCheck, Trash2 } from 'lucide-react';
import { useId, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatRecent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Ago, Badge, Button, buttonClass, ConfirmDialog, CopyButton, Dialog, DialogContent, EmptyState, Expand, IconButton, Input, SkeletonRows, Switch, Tooltip } from '../../ui';
import {
  buildTokenScopes,
  useCreateToken,
  useDeleteToken,
  useEndpoint,
  useTokens,
  type AccessToken,
  type EndpointTool,
  type NewAccessToken,
  type TokenScope,
} from './api';

export function TokenScopeBadge({ scopes }: { scopes?: TokenScope[] }) {
  const { t } = useTranslation('mcp', { keyPrefix: 'tokens' });
  const canPropose = scopes?.includes('propose_rules') ?? false;
  return (
    <Badge tone={canPropose ? 'warn' : 'neutral'}>
      {t(canPropose ? 'scopeReadAndPropose' : 'scopeReadOnly')}
    </Badge>
  );
}

export function EndpointToolsSection({
  readTools,
  proposalTools,
  defaultExpanded = false,
  onNavigateProposals,
}: {
  readTools: EndpointTool[];
  proposalTools: EndpointTool[];
  defaultExpanded?: boolean;
  onNavigateProposals?: () => void;
}) {
  const { t } = useTranslation('mcp', { keyPrefix: 'endpoint' });
  const [showTools, setShowTools] = useState(defaultExpanded);
  const toolsID = useId();
  const totalCount = readTools.length + proposalTools.length;

  return (
    <section aria-label={t('tools')} className="flex flex-col">
      <button
        type="button"
        aria-expanded={showTools}
        aria-controls={toolsID}
        onClick={() => setShowTools(!showTools)}
        className="motion-fast -mx-2 flex items-center gap-1.5 rounded-md px-2 py-1 text-left text-[13px] font-semibold transition-colors hover:bg-panel-2/60"
      >
        <ChevronRight size={15} aria-hidden className={`motion-base text-dim transition-transform ${showTools ? 'rotate-90' : ''}`} />
        {t('tools')}
        <span className="font-normal tabular-nums text-dim">{t('toolsCount', { count: totalCount })}</span>
      </button>
      <Expand open={showTools} id={toolsID}>
        <div className="flex flex-col gap-3 pl-5 pt-2.5">
          <div className="flex flex-col gap-1.5">
            <div className="flex flex-wrap items-center gap-2">
              <span className="inline-flex items-center gap-1 text-xs font-medium text-fg">
                <ShieldCheck size={13} aria-hidden className="text-ok" />
                {t('readTools')}
              </span>
              <Badge tone="neutral">{t('scopeReadOnly')}</Badge>
              <span className="text-xs tabular-nums text-dim">{t('toolsCount', { count: readTools.length })}</span>
            </div>
            <ul className="m-0 flex list-none flex-wrap gap-1.5 p-0">
              {readTools.map(tool => (
                <li key={tool.name}>
                  <Tooltip content={tool.description}>
                    <span tabIndex={0} className="inline-block rounded bg-panel-2 px-1.5 font-mono text-xs leading-[22px] text-code-fg">{tool.name}</span>
                  </Tooltip>
                </li>
              ))}
            </ul>
          </div>

          <div className="flex flex-col gap-2 rounded-lg border border-warn/30 bg-warn-soft/30 p-2.5">
            <div className="flex flex-wrap items-center justify-between gap-2">
              <div className="flex flex-wrap items-center gap-2">
                <span className="inline-flex items-center gap-1 text-xs font-medium text-fg">
                  <ShieldAlert size={13} aria-hidden className="text-warn" />
                  {t('proposalTools')}
                </span>
                <Badge tone="warn">{t('scopeProposeRules')}</Badge>
                <span className="text-xs tabular-nums text-dim">{t('toolsCount', { count: proposalTools.length })}</span>
              </div>
              <Link
                to="/incidents?view=rules&proposals=1"
                onClick={onNavigateProposals}
                className={buttonClass({ size: 'sm', variant: 'ghost' })}
              >
                <ExternalLink size={12} aria-hidden />
                {t('openProposalsInbox')}
              </Link>
            </div>
            <p className="m-0 text-xs leading-4 text-muted">{t('proposalToolsHint')}</p>
            {proposalTools.length > 0 && (
              <ul className="m-0 flex list-none flex-wrap gap-1.5 p-0">
                {proposalTools.map(tool => (
                  <li key={tool.name}>
                    <Tooltip content={tool.description}>
                      <span tabIndex={0} className="inline-block rounded border border-warn/30 bg-bg/70 px-1.5 font-mono text-xs leading-[22px] text-code-fg">{tool.name}</span>
                    </Tooltip>
                  </li>
                ))}
              </ul>
            )}
          </div>
        </div>
      </Expand>
    </section>
  );
}

function TokenRow({ token }: { token: AccessToken }) {
  const { t } = useTranslation('mcp', { keyPrefix: 'tokens' });
  const { t: tc } = useTranslation('mcp');
  const timezone = useTimezone();
  const remove = useDeleteToken(token.id);
  const [confirming, setConfirming] = useState(false);
  return (
    <li className="flex items-center gap-3 border-t border-panel-2 py-2.5 first:border-t-0">
      <KeyRound size={15} aria-hidden className="shrink-0 text-dim" />
      <span className="flex min-w-0 flex-1 flex-col">
        <span className="flex flex-wrap items-center gap-1.5">
          <span className="truncate text-[13px] font-medium">{token.name}</span>
          <TokenScopeBadge scopes={token.scopes} />
        </span>
        <span className="truncate text-xs text-dim">
          {t('meta', { creator: token.created_by_name || token.created_by || '—', created: formatRecent(token.created_at, timezone) })}
        </span>
      </span>
      {token.last_used_at ? (
        <Ago at={token.last_used_at} timezone={timezone} className="whitespace-nowrap text-xs tabular-nums text-muted" />
      ) : <span className="whitespace-nowrap text-xs text-dim">{t('neverUsed')}</span>}
      <IconButton tone="danger" label={t('removeNamed', { name: token.name })} onClick={() => { remove.reset(); setConfirming(true); }}><Trash2 size={15} aria-hidden /></IconButton>
      <ConfirmDialog
        open={confirming} onOpenChange={next => { if (!next) { remove.reset(); setConfirming(false); } }}
        title={t('removeNamed', { name: token.name })} confirm={tc('actions.remove')}
        pending={remove.isPending} error={remove.isError ? remove.error.message : undefined}
        onConfirm={() => remove.mutate(undefined, { onSuccess: () => setConfirming(false) })}
      >
        {t('removeText')}
      </ConfirmDialog>
    </li>
  );
}

/** Admin: lists, creates and deletes access tokens. The plaintext of a new token lives only in this component's state. */
function Tokens() {
  const { t } = useTranslation('mcp', { keyPrefix: 'tokens' });
  const { t: tc } = useTranslation('mcp');
  const tokens = useTokens(true);
  const create = useCreateToken();
  const [name, setName] = useState('');
  const [allowPropose, setAllowPropose] = useState(false);
  const [created, setCreated] = useState<NewAccessToken | null>(null);
  const proposeSwitchID = useId();

  const trimmed = name.trim();
  const tooLong = Array.from(trimmed).length > 60;

  function submit(event: FormEvent) {
    event.preventDefault();
    if (!trimmed || tooLong) return;
    create.mutate(
      { name: trimmed, scopes: buildTokenScopes(allowPropose) },
      {
        onSuccess: token => {
          setCreated(token);
          setName('');
          setAllowPropose(false);
        },
      },
    );
  }

  return (
    <section aria-label={t('title')} className="flex flex-col gap-3">
      <h3 className="text-[13px] font-semibold">{t('title')}</h3>
      <Expand open={!!created}>
        {created && (
          <div role="status" className="flex flex-col gap-2.5 rounded-lg border border-accent/60 bg-accent-soft px-3.5 py-3">
            <div className="flex flex-wrap items-center gap-2 text-xs">
              <span className="font-semibold text-accent-text">{t('once')}</span>
              <span className="text-muted">{t('onceHint')}</span>
              <TokenScopeBadge scopes={created.scopes} />
            </div>
            <div className="flex items-center gap-2">
              <code className="min-w-0 flex-1 select-all break-all rounded-md border border-line bg-code-bg px-2.5 py-1.5 font-mono text-xs text-code-fg">{created.token}</code>
              <CopyButton text={created.token} label={t('copy')} variant="primary" />
            </div>
            <div><Button size="sm" variant="ghost" className="-ml-2" onClick={() => setCreated(null)}>{t('saved')}</Button></div>
          </div>
        )}
      </Expand>
      <form onSubmit={submit} noValidate className="flex flex-col gap-2.5">
        <div className="flex items-center gap-2">
          <Input aria-label={t('nameLabel')} maxLength={60} value={name} onChange={event => setName(event.target.value)} placeholder={t('namePlaceholder')} className="min-w-0 flex-1" />
          <Button type="submit" disabled={create.isPending || trimmed === '' || tooLong}>{create.isPending ? t('creating') : t('create')}</Button>
        </div>
        <div className="flex items-start gap-2.5 rounded-lg border border-line bg-bg/50 px-3 py-2">
          <Switch
            id={proposeSwitchID}
            checked={allowPropose}
            onCheckedChange={setAllowPropose}
            className="mt-0.5 shrink-0"
          />
          <label htmlFor={proposeSwitchID} className="cursor-pointer select-none space-y-0.5">
            <span className="block text-xs font-medium text-fg">{t('proposeScopeLabel')}</span>
            <span className="block text-[11px] leading-4 text-muted">{t('proposeScopeHint')}</span>
          </label>
        </div>
      </form>
      {tooLong && <p role="alert" className="ui-reveal text-xs text-bad">{t('nameTooLong')}</p>}
      {create.isError && <p role="alert" className="ui-reveal text-xs text-bad">{create.error.message}</p>}
      {tokens.isPending && <SkeletonRows rows={2} />}
      {tokens.isError && !tokens.data && <EmptyState tone="bad" title={t('failed')} action={<Button size="sm" onClick={() => void tokens.refetch()}>{tc('retry')}</Button>}>{tokens.error.message}</EmptyState>}
      {tokens.data && tokens.data.total === 0 && <p className="text-[13px] text-dim">{t('none')}</p>}
      {tokens.data && tokens.data.total > 0 && (
        <ul className="m-0 list-none rounded-lg border border-line px-3 py-0">{tokens.data.items.map(token => <TokenRow key={token.id} token={token} />)}</ul>
      )}
    </section>
  );
}

/** The address of this platform's own MCP service, what it offers, a client config, and the access tokens. */
export function EndpointDialog({ open, onDone }: { open: boolean; onDone: () => void }) {
  const { t } = useTranslation('mcp', { keyPrefix: 'endpoint' });
  const { t: tc } = useTranslation('mcp');
  const endpoint = useEndpoint();
  const url = endpoint.data?.url ?? '';
  const config = JSON.stringify({ mcpServers: { picus: { type: 'http', url, headers: { Authorization: `Bearer ${t('tokenPlaceholder')}` } } } }, null, 2);

  return (
    <Dialog open={open} onOpenChange={next => { if (!next) onDone(); }}>
      <DialogContent size="lg" title={t('title')}>
        <div className="flex flex-col gap-5 pt-1">
          {endpoint.isPending && <SkeletonRows rows={3} />}
          {endpoint.isError && !endpoint.data && <EmptyState tone="bad" title={t('failed')} action={<Button size="sm" onClick={() => void endpoint.refetch()}>{tc('retry')}</Button>}>{endpoint.error.message}</EmptyState>}
          {endpoint.data && (
            <>
              <div className="flex items-center gap-2">
                <code aria-label={t('addressLabel')} className="min-w-0 flex-1 select-all break-all rounded-lg border border-line bg-code-bg px-3 py-2 font-mono text-[13px] text-code-fg">{endpoint.data.url}</code>
                <CopyButton text={endpoint.data.url} label={t('copyAddress')} />
              </div>

              <EndpointToolsSection
                readTools={endpoint.data.tools ?? []}
                proposalTools={endpoint.data.proposal_tools ?? []}
                onNavigateProposals={onDone}
              />

              <section aria-label={t('clientConfig')} className="flex flex-col gap-2">
                <div className="flex items-center gap-2">
                  <h3 className="flex-1 text-[13px] font-semibold">{t('clientConfig')}</h3>
                  <CopyButton text={config} label={t('copyConfig')} />
                </div>
                <pre className="m-0 overflow-x-auto rounded-lg border border-line bg-code-bg px-3 py-2.5 font-mono text-xs leading-5 text-code-fg">{config}</pre>
              </section>
            </>
          )}
          <div className="border-t border-panel-2 pt-4"><Tokens /></div>
        </div>
      </DialogContent>
    </Dialog>
  );
}
