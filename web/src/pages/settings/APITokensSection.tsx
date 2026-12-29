import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query';
import { Plus } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { api } from '../../lib/api';
import { copyToClipboard } from '../../lib/clipboard';
import { formatDateTime } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import {
  Button, ConfirmDialog, Count, Dialog, DialogClose, DialogContent, DialogFooter, DialogTrigger, EmptyState, Field, InfoTip,
  Input, Panel, SkeletonRows, Spinner, StatusPill, Table, TableScroll, TBody, Td, Th, THead, toast, Tr,
} from '../../ui';
import { FormError } from './parts';

const scopes = ['incidents', 'reports', 'topology', 'telemetry'] as const;
type Scope = (typeof scopes)[number];
const tokensKey = ['api-tokens'];
const day = 86_400_000;

interface TokenRow {
  id: number;
  name: string;
  created_by: string;
  scopes: Scope[];
  expires_at: string;
  last_used_at: string | null;
  revoked_at: string | null;
}

export function APITokensSection() {
  const { t } = useTranslation('settings', { keyPrefix: 'apiTokens' });
  const timezone = useTimezone();
  const client = useQueryClient();
  const tokens = useQuery({ queryKey: tokensKey, queryFn: () => api<{ items: TokenRow[]; total: number }>('/api-tokens') });
  const refresh = () => void client.invalidateQueries({ queryKey: tokensKey });
  const [target, setTarget] = useState<TokenRow | null>(null);
  const revoke = useMutation({
    mutationFn: (id: number) => api<void>(`/api-tokens/${id}`, { method: 'DELETE' }),
    onSuccess: () => { setTarget(null); refresh(); toast({ title: t('revoked'), tone: 'ok' }); },
  });
  const items = tokens.data?.items ?? [];
  return (
    <Panel
      title={<>{t('title')}{tokens.data && <Count value={tokens.data.total ?? items.length} className="ml-2 font-normal text-dim" />}</>}
      actions={tokens.data && <CreateTokenDialog onCreated={refresh} />}
      className="max-w-[1120px]"
    >
      {tokens.isPending && <SkeletonRows rows={3} label={t('loading')} />}
      {tokens.isError && !tokens.data && (
        <EmptyState compact tone="bad" title={t('loadFailed')} action={<Button size="sm" onClick={() => void tokens.refetch()}>{t('retry')}</Button>}>
          {tokens.error.message}
        </EmptyState>
      )}
      {tokens.data?.items.length === 0 && (
        <EmptyState compact title={t('empty')} />
      )}
      {!!tokens.data?.items.length && (
        <TableScroll aria-label={t('title')}>
          <Table aria-label={t('title')} className="min-w-[760px]">
            <THead><Tr>
              <Th>{t('name')}</Th><Th>{t('scope')}</Th><Th>{t('createdBy')}</Th><Th>{t('expiresAt')}</Th>
              <Th>{t('lastUsed')}</Th><Th>{t('status.label')}</Th><Th><span className="sr-only">{t('revoke')}</span></Th>
            </Tr></THead>
            <TBody>{tokens.data.items.map(item => {
              const status = item.revoked_at ? 'revoked' : Date.parse(item.expires_at) <= Date.now() ? 'expired'
                : item.scopes.length ? 'active' : 'unusable';
              return (
                <Tr key={item.id}>
                  <Td className="max-w-[220px] break-words font-medium">{item.name}</Td>
                  <Td>{item.scopes.length ? item.scopes.map(scope => t(`scopes.${scope}`)).join(t('scopeSeparator')) : t('noScopes')}</Td>
                  <Td>{item.created_by}</Td>
                  <Td className="whitespace-nowrap text-muted">{formatDateTime(item.expires_at, timezone)}</Td>
                  <Td className="whitespace-nowrap text-muted">{item.last_used_at ? formatDateTime(item.last_used_at, timezone) : t('neverUsed')}</Td>
                  <Td className="whitespace-nowrap"><StatusPill tone={status === 'active' ? 'ok' : 'neutral'}>{t(`status.${status}`)}</StatusPill></Td>
                  <Td className="text-right">
                    {!item.revoked_at && <Button size="sm" variant="danger" onClick={() => { revoke.reset(); setTarget(item); }}>{t('revoke')}</Button>}
                  </Td>
                </Tr>
              );
            })}</TBody>
          </Table>
        </TableScroll>
      )}
      <ConfirmDialog
        open={target !== null}
        onOpenChange={open => { if (!open && !revoke.isPending) setTarget(null); }}
        title={t('revokeTitle')}
        confirm={t('revoke')}
        pending={revoke.isPending}
        error={revoke.error?.message}
        onConfirm={() => { if (target) revoke.mutate(target.id); }}
      >
        {t('revokeEffect', { name: target?.name })}
      </ConfirmDialog>
    </Panel>
  );
}

function localDateInput(value: number): string {
  const date = new Date(value);
  return new Date(value - date.getTimezoneOffset() * 60_000).toISOString().slice(0, 16);
}

function CreateTokenDialog({ onCreated }: { onCreated: () => void }) {
  const { t } = useTranslation('settings', { keyPrefix: 'apiTokens' });
  const { t: ui } = useTranslation('ui');
  const [open, setOpen] = useState(false);
  const [name, setName] = useState('');
  const [selected, setSelected] = useState<Scope[]>([...scopes]);
  const [expires, setExpires] = useState('');
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<Error | null>(null);
  // The plaintext lives in this dialog only, outside the query and mutation caches.
  const [secret, setSecret] = useState('');
  const changeOpen = (next: boolean) => {
    if (pending) return;
    setOpen(next);
    setSecret('');
    if (next) {
      setName('');
      setSelected([...scopes]);
      setExpires(localDateInput(Date.now() + 30 * day));
      setError(null);
    }
  };
  const create = async (event: FormEvent) => {
    event.preventDefault();
    if (pending || selected.length === 0) return;
    setPending(true);
    setError(null);
    try {
      const { token } = await api<{ token: string }>('/api-tokens', {
        method: 'POST', body: { name, scopes: selected, expires_at: new Date(expires).toISOString() },
      });
      setSecret(token);
      onCreated();
    } catch (cause) {
      setError(cause instanceof Error ? cause : new Error(t('createFailed')));
    } finally {
      setPending(false);
    }
  };
  return (
    <Dialog open={open} onOpenChange={changeOpen}>
      <DialogTrigger asChild><Button variant="primary" size="sm"><Plus size={15} aria-hidden />{t('create')}</Button></DialogTrigger>
      <DialogContent title={secret ? t('createdTitle') : t('create')} description={secret ? t('showOnce') : undefined}>
        {secret ? (
          <>
            <Field label={t('title')}>{control => (
              <Input {...control} value={secret} readOnly autoFocus autoComplete="off" spellCheck={false} className="font-mono" onFocus={event => event.target.select()} />
            )}</Field>
            <DialogFooter>
              <DialogClose asChild><Button>{ui('dialog.close')}</Button></DialogClose>
              <Button variant="primary" onClick={async () => {
                const copied = await copyToClipboard(secret);
                toast({ title: t(copied ? 'copied' : 'copyFailed'), tone: copied ? 'ok' : 'bad' });
              }}>{t('copy')}</Button>
            </DialogFooter>
          </>
        ) : (
          <form className="flex flex-col gap-3" onSubmit={create}>
            <Field label={t('name')}>{control => <Input {...control} data-autofocus required value={name} onChange={event => setName(event.target.value)} />}</Field>
            <Field label={t('expiresAt')} hint={t('expiryHint')}>{control => (
              <Input {...control} type="datetime-local" required min={localDateInput(Date.now())} max={localDateInput(Date.now() + 365 * day)} value={expires} onChange={event => setExpires(event.target.value)} />
            )}</Field>
            <fieldset className="flex min-w-0 flex-col gap-1.5">
              <legend className="mb-1 inline-flex items-center gap-0.5 text-[13px] font-medium">{t('scope')}<InfoTip>{t('scopeHint')}</InfoTip></legend>
              <div className="grid grid-cols-2 gap-2">
                {scopes.map(scope => (
                  <label key={scope} className="motion-fast flex min-h-11 cursor-pointer items-center gap-2 rounded-lg border border-line px-2.5 py-2 text-[13px] transition-colors hover:border-dim has-checked:border-accent-fg has-checked:bg-accent-soft">
                    <input type="checkbox" className="accent-accent" checked={selected.includes(scope)} onChange={event => setSelected(event.target.checked ? [...selected, scope] : selected.filter(value => value !== scope))} />
                    {t(`scopes.${scope}`)}
                  </label>
                ))}
              </div>
            </fieldset>
            <FormError message={error?.message} />
            <DialogFooter>
              <DialogClose asChild><Button disabled={pending}>{ui('dialog.cancel')}</Button></DialogClose>
              <Button type="submit" variant="primary" disabled={pending || !name.trim() || !expires || selected.length === 0}>{pending && <Spinner />}{t('create')}</Button>
            </DialogFooter>
          </form>
        )}
      </DialogContent>
    </Dialog>
  );
}
