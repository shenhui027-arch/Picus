import { useEffect, useId, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatTime, useTimezone } from '../incidents/time';
import {
  Button, EmptyState, Field, InfoTip, Input, Pagination, Panel, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, StatusPill, Switch,
  Table, TBody, Td, Th, THead, toast, Tooltip, Tr, WarningBanner, type Tone,
} from '../../ui';
import {
  deliveriesPageSize, useChannels, useCreateChannel, useDeleteChannel, useDeliveries, useRetryDelivery, useTestChannel, useUpdateChannel,
  type Channel, type ChannelKind, type DeliveryStatus,
} from './api';

const kinds: ChannelKind[] = ['dingtalk', 'feishu', 'wecom', 'webhook'];
const statusTone: Record<DeliveryStatus, Tone> = { pending: 'neutral', retrying: 'warn', sent: 'ok', failed: 'bad' };

/** WeCom has no secret; the other kinds each name it differently. */
const hasSecret = (kind: ChannelKind): kind is Exclude<ChannelKind, 'wecom'> => kind !== 'wecom';

const td = 'align-top';
const skeleton = (label: string) => (
  <div role="status" aria-label={label} className="flex flex-col gap-3 px-4 py-4">
    {[0, 1, 2].map(row => <div key={row} className="ui-skeleton h-5 rounded-md" />)}
  </div>
);

/** Adds a channel, or edits one: the stored address and secret are never shown, so empty means "keep" unless they cannot be decrypted. */
function ChannelForm({ channel, onDone }: { channel?: Channel; onDone: () => void }) {
  const { t } = useTranslation('notify');
  const create = useCreateChannel();
  const update = useUpdateChannel(channel?.id ?? 0);
  const mutation = channel ? update : create;
  const enabledId = useId();
  const [name, setName] = useState(channel?.name ?? '');
  const [kind, setKind] = useState<ChannelKind>(channel?.kind ?? 'dingtalk');
  const [url, setUrl] = useState('');
  const [secret, setSecret] = useState('');
  const [clearSecret, setClearSecret] = useState(false);
  const [enabled, setEnabled] = useState(channel?.enabled ?? true);
  const secretKind = hasSecret(kind) ? kind : null;
  // Undecryptable credentials cannot be kept, so the address (and secret) must be entered again.
  const broken = channel?.credentials_ok === false;
  const keepsSecret = !!channel?.has_secret && !broken;

  function submit(event: FormEvent) {
    event.preventDefault();
    const sentSecret = secretKind && !clearSecret ? secret : '';
    if (channel) update.mutate({ name, url, secret: sentSecret, clear_secret: clearSecret, enabled }, { onSuccess: onDone });
    else create.mutate({ name, kind, url, secret: sentSecret, enabled }, { onSuccess: onDone });
  }

  return (
    <Panel title={channel ? t('form.editTitle', { name: channel.name }) : t('form.addTitle')}>
      <form onSubmit={submit} className="ui-reveal grid gap-x-4 gap-y-3 px-4 py-3.5 sm:grid-cols-2">
        <Field label={t('form.name')}>{control => <Input {...control} required value={name} onChange={event => setName(event.target.value)} />}</Field>
        <Field label={t('form.kind')}>
          {control => (
            <Select value={kind} disabled={!!channel} onValueChange={value => setKind(value as ChannelKind)}>
              <SelectTrigger {...control}><SelectValue /></SelectTrigger>
              <SelectContent>{kinds.map(value => <SelectItem key={value} value={value}>{t(`kind.${value}`)}</SelectItem>)}</SelectContent>
            </Select>
          )}
        </Field>
        <div className="sm:col-span-2">
          <Field label={<span className="inline-flex items-center gap-1">{t('form.url')}<InfoTip>{t('form.urlHint')}</InfoTip></span>}>
            {control => (
              <Input
                {...control} type="text" required={!channel || broken} autoComplete="off" value={url} onChange={event => setUrl(event.target.value)}
                placeholder={channel && !broken ? t('form.urlKeep', { target: channel.target }) : 'https://'} className="font-mono text-xs"
              />
            )}
          </Field>
        </div>
        {secretKind && (
          <div className="sm:col-span-2">
            <Field label={t(`form.secret.${secretKind}`)}>
              {control => (
                <Input
                  {...control} type="password" autoComplete="off" value={secret} disabled={clearSecret} onChange={event => setSecret(event.target.value)}
                  placeholder={keepsSecret ? t('form.secretKeep') : ''}
                />
              )}
            </Field>
            {keepsSecret && (
              <label className="mt-2 inline-flex items-center gap-2 text-[13px]">
                <input type="checkbox" checked={clearSecret} onChange={event => setClearSecret(event.target.checked)} className="accent-accent" />{t('form.clearSecret')}
              </label>
            )}
          </div>
        )}
        <div className="inline-flex items-center gap-2 text-[13px] sm:col-span-2">
          <Switch id={enabledId} checked={enabled} onCheckedChange={setEnabled} />
          <label htmlFor={enabledId}>{t('form.enabled')}</label>
        </div>
        {mutation.isError && <p role="alert" className="text-[13px] text-bad sm:col-span-2">{mutation.error.message}</p>}
        <div className="flex gap-2 sm:col-span-2">
          <Button type="submit" variant="primary" disabled={mutation.isPending}>{mutation.isPending ? t('form.saving') : t('form.save')}</Button>
          <Button onClick={onDone}>{t('form.cancel')}</Button>
        </div>
      </form>
    </Panel>
  );
}

function ChannelRow({ channel, onEdit }: { channel: Channel; onEdit: () => void }) {
  const { t } = useTranslation('notify');
  const timezone = useTimezone();
  const test = useTestChannel(channel.id);
  const remove = useDeleteChannel(channel.id);
  const [confirming, setConfirming] = useState(false);
  const last = channel.last_delivery;
  const sendTest = (
    <Button size="sm" disabled={test.isPending || !channel.credentials_ok} onClick={() => test.mutate(undefined, { onSuccess: delivery => delivery.status === 'sent' && toast({ title: t('channels.testSent'), tone: 'ok' }) })}>
      {t('channels.sendTest')}
    </Button>
  );

  return (
    <Tr>
      <Td className={`${td} whitespace-nowrap font-semibold`}>{channel.name}</Td>
      <Td className={`${td} whitespace-nowrap`}>{t(`kind.${channel.kind}`)}</Td>
      <Td className={`${td} break-all font-mono text-xs leading-5 text-fg`}>{channel.target}</Td>
      <Td className={td}>
        {channel.credentials_ok ? (
          <StatusPill tone={channel.enabled ? 'ok' : 'neutral'}>{channel.enabled ? t('channels.enabled') : t('channels.disabled')}</StatusPill>
        ) : (
          <span className="inline-flex items-center gap-1">
            <StatusPill tone="bad">{t('channels.undecryptable')}</StatusPill>
            <InfoTip>{t('channels.undecryptableHint')}</InfoTip>
          </span>
        )}
      </Td>
      <Td className={td}>
        {last ? (
          <>
            <span className="flex items-center gap-2">
              <StatusPill tone={statusTone[last.status]}>{last.status === 'sent' ? t('channels.lastOk') : t(`status.${last.status}`)}</StatusPill>
              <span className="text-xs text-muted">{formatTime(last.at, timezone)}</span>
            </span>
            {last.error && <span className="mt-1 block max-w-[260px] break-words text-xs text-bad">{last.error}</span>}
          </>
        ) : (
          <span className="text-muted">{t('channels.never')}</span>
        )}
        <div role="status">
          {test.isPending && <span className="mt-1 block text-xs text-muted">{t('channels.testing')}</span>}
          {test.data && test.data.status !== 'sent' && <span className="mt-1 block max-w-[260px] break-words text-xs text-bad">{t('channels.testFailed', { reason: test.data.error })}</span>}
          {test.isError && <span className="mt-1 block text-xs text-bad">{t('channels.testFailed', { reason: test.error.message })}</span>}
        </div>
      </Td>
      <Td className={td}>
        {confirming ? (
          <span className="ui-reveal flex flex-wrap items-center gap-2">
            <span className="text-muted">{t('channels.deletePrompt')}</span>
            <Button size="sm" variant="danger" disabled={remove.isPending} onClick={() => remove.mutate()}>{t('channels.confirmDelete')}</Button>
            <Button size="sm" variant="ghost" onClick={() => setConfirming(false)}>{t('channels.cancel')}</Button>
          </span>
        ) : (
          <span className="flex flex-wrap gap-1.5">
            {/* A disabled button gets no pointer events, so the reason hangs on a focusable wrapper. */}
            {channel.credentials_ok ? sendTest : <Tooltip content={t('channels.sendTestBlocked')}><span tabIndex={0} className="inline-flex">{sendTest}</span></Tooltip>}
            <Button size="sm" onClick={onEdit}>{t('channels.edit')}</Button>
            <Button size="sm" variant="ghost" onClick={() => setConfirming(true)}>{t('channels.delete')}</Button>
          </span>
        )}
        {remove.isError && <p role="alert" className="mt-1 text-xs text-bad">{remove.error.message}</p>}
      </Td>
    </Tr>
  );
}

function DeliveryRetry({ id }: { id: number }) {
  const { t } = useTranslation('notify');
  const retry = useRetryDelivery(id);
  return (
    <>
      <Button size="sm" disabled={retry.isPending} onClick={() => retry.mutate()}>{t('deliveries.resend')}</Button>
      {retry.isError && <p role="alert" className="mt-1 text-xs text-bad">{retry.error.message}</p>}
    </>
  );
}

function DeliveriesPanel() {
  const { t } = useTranslation('notify');
  const timezone = useTimezone();
  const [page, setPage] = useState(1);
  const deliveries = useDeliveries(page);

  // A page past the end (rows were cleaned up) has nothing to show: move to the last page.
  const total = deliveries.data?.total ?? 0;
  const stale = deliveries.isPlaceholderData;
  useEffect(() => {
    const last = Math.max(1, Math.ceil(total / deliveriesPageSize));
    if (!stale && total > 0 && page > last) setPage(last);
  }, [stale, total, page]);
  return (
    <Panel title={t('deliveries.title')} className="overflow-x-auto">
      {deliveries.isPending && skeleton(t('deliveries.loading'))}
      {deliveries.isError && <EmptyState tone="bad" title={t('deliveries.failed')} action={<Button onClick={() => void deliveries.refetch()}>{t('deliveries.retry')}</Button>}>{deliveries.error.message}</EmptyState>}
      {deliveries.data?.total === 0 && <EmptyState title={t('deliveries.empty')} />}
      {deliveries.data && deliveries.data.total > 0 && (
        <>
          <Table className="min-w-[820px]">
            <THead>
              <Tr>
                <Th>{t('deliveries.columns.time')}</Th><Th>{t('deliveries.columns.channel')}</Th><Th>{t('deliveries.columns.event')}</Th><Th>{t('deliveries.columns.incident')}</Th>
                <Th>{t('deliveries.columns.status')}</Th><Th>{t('deliveries.columns.attempts')}</Th><Th>{t('deliveries.columns.error')}</Th><Th>{t('deliveries.columns.actions')}</Th>
              </Tr>
            </THead>
            <TBody>
              {deliveries.data.items.map(delivery => (
                <Tr key={delivery.id}>
                  <Td className={`${td} whitespace-nowrap`}>{formatTime(delivery.created_at, timezone)}</Td>
                  <Td className={td}>{delivery.channel_name}</Td>
                  <Td className={td}>{t(`event.${delivery.event}`)}</Td>
                  <Td className={td}>
                    {delivery.incident_id === null ? <span className="text-dim">—</span> : <Link to={`/incidents/${delivery.incident_id}`} className="motion-fast text-accent-fg transition-colors hover:underline">#{delivery.incident_id}</Link>}
                  </Td>
                  <Td className={td}><StatusPill tone={statusTone[delivery.status]}>{t(`status.${delivery.status}`)}</StatusPill></Td>
                  <Td className={td}>{delivery.attempts}</Td>
                  <Td className={`${td} max-w-[280px] break-words text-xs ${delivery.error ? 'text-bad' : ''}`}>{delivery.error || <span className="text-dim">—</span>}</Td>
                  <Td className={td}>{delivery.status === 'failed' && <DeliveryRetry id={delivery.id} />}</Td>
                </Tr>
              ))}
            </TBody>
          </Table>
          <Pagination page={page} pageSize={deliveriesPageSize} total={deliveries.data.total} onPage={setPage} />
        </>
      )}
    </Panel>
  );
}

/** Settings → notification channels: where incident messages go, and whether they got there. */
export function ChannelsSection() {
  const { t } = useTranslation('notify');
  const channels = useChannels();
  const [editing, setEditing] = useState<Channel | 'new' | null>(null);
  const forbidden = channels.error instanceof ApiError && channels.error.status === 403;
  const broken = channels.data?.items.filter(channel => !channel.credentials_ok).length ?? 0;

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <h2 className="min-w-0 flex-[1_1_320px] text-base font-semibold leading-6">{t('title')}</h2>
        {channels.data && !editing && <Button variant="primary" onClick={() => setEditing('new')}>{t('channels.add')}</Button>}
      </div>
      {channels.isPending && <Panel>{skeleton(t('channels.loading'))}</Panel>}
      {forbidden && <Panel><EmptyState title={t('channels.forbidden')} /></Panel>}
      {channels.isError && !forbidden && (
        <Panel><EmptyState tone="bad" title={t('channels.failed')} action={<Button onClick={() => void channels.refetch()}>{t('channels.retry')}</Button>}>{channels.error.message}</EmptyState></Panel>
      )}
      {channels.data && (
        <>
          {broken > 0 && <WarningBanner title={t('channels.brokenBanner', { count: broken })} />}
          {editing && <ChannelForm key={editing === 'new' ? 'new' : editing.id} channel={editing === 'new' ? undefined : editing} onDone={() => setEditing(null)} />}
          <Panel className="overflow-x-auto">
            {channels.data.total === 0 ? (
              <EmptyState title={t('channels.empty')} action={editing ? undefined : <Button onClick={() => setEditing('new')}>{t('channels.add')}</Button>} />
            ) : (
              <Table className="min-w-[820px]">
                <THead>
                  <Tr>
                    <Th>{t('channels.columns.name')}</Th><Th>{t('channels.columns.kind')}</Th><Th>{t('channels.columns.target')}</Th>
                    <Th>{t('channels.columns.status')}</Th><Th>{t('channels.columns.lastDelivery')}</Th><Th>{t('channels.columns.actions')}</Th>
                  </Tr>
                </THead>
                <TBody>
                  {channels.data.items.map(channel => <ChannelRow key={channel.id} channel={channel} onEdit={() => setEditing(channel)} />)}
                </TBody>
              </Table>
            )}
          </Panel>
          <DeliveriesPanel />
        </>
      )}
    </div>
  );
}
