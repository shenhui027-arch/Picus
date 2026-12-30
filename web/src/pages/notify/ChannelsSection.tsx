import { AlertTriangle, Bell, History, Lock, Plus, Send } from 'lucide-react';
import { useEffect, useId, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatClock } from '../../lib/format';
import { useIsAdmin, useTimezone } from '../../lib/session';
import { boundChat, imbotUrl, useChats, usePlatforms, type PlatformId } from '../imbot/api';
import { formatTime } from '../incidents/time';
import {
  Button, ConfirmDialog, EmptyState, Field, InfoTip, Input, Pagination, Panel, Popover, PopoverContent, PopoverTrigger,
  Select, SelectContent, SelectItem, SelectTrigger, SelectValue, SkeletonRows, StaleStrip, StatusPill, Switch,
  Table, TBody, Td, Th, THead, toast, Tooltip, Tr, WarningBanner,
} from '../../ui';
import {
  deliveriesPageSize, isUnconfirmedDelivery, useChannels, useCreateChannel, useDeleteChannel, useDeliveries, useRetryDelivery, useTestChannel, useUpdateChannel,
  type Channel, type ChannelKind, type Delivery, type EmailSettings,
} from './api';
import { DeliveryBadge, DeliveryError } from './DeliveryStatus';
import { DeliverySummaryCharts } from './DeliverySummaryCharts';
import { EmailFields, emailReady, emptyEmail } from './EmailFields';

const kinds: ChannelKind[] = ['dingtalk', 'feishu', 'wecom', 'webhook', 'imbot', 'email'];

/** WeCom and the IM bot have no secret; the other kinds each name it differently. */
const hasSecret = (kind: ChannelKind): kind is Exclude<ChannelKind, 'wecom' | 'imbot'> => kind !== 'wecom' && kind !== 'imbot';

/** An IM bot channel's stored address (imbot://feishu/…) in words, like "飞书 · 告警群"; null for any other address. */
function useImbotTarget() {
  const { t } = useTranslation(['notify', 'imbot']);
  const chats = useChats();
  return (target: string): string | null => {
    const match = /^imbot:\/\/([a-z]+)\/(.*)$/.exec(target);
    if (!match) return null;
    let chat = match[2];
    try { chat = decodeURIComponent(chat); } catch { /* masked tail: keep as is */ }
    const group = chats.data?.items.find(item => item.platform === match[1] && item.chat_id === chat)?.name;
    return `${t(`imbot:platform.${match[1]}`, { defaultValue: match[1] })} · ${chat === boundChat ? t('notify:target.bound') : group || t('notify:target.group')}`;
  };
}

/** The two selects that stand in for the address of an IM bot channel: which platform, and which group (or everyone bound). */
function ImbotTarget({ platform, chat, onPlatform, onChat, keep }: {
  platform: PlatformId | '';
  chat: string;
  onPlatform: (platform: PlatformId) => void;
  onChat: (chat: string) => void;
  /** The current address of the channel being edited, in words: empty selects leave it as it is. */
  keep?: string;
}) {
  const { t } = useTranslation(['notify', 'imbot']);
  const platforms = usePlatforms();
  const chats = useChats();
  const enabled = platforms.data?.items.filter(item => item.enabled) ?? [];
  const groups = chats.data?.items.filter(item => item.platform === platform) ?? [];
  const keepNote = keep ? t('notify:form.imbotKeep', { target: keep }) : undefined;
  return (
    <>
      <Field label={<span className="inline-flex items-center gap-1">{t('notify:form.imbotPlatform')}{platforms.data && enabled.length === 0 && <InfoTip>{t('notify:form.imbotNoPlatform')}</InfoTip>}</span>}>
        {control => (
          <Select value={platform} onValueChange={value => onPlatform(value as PlatformId)} disabled={enabled.length === 0}>
            <SelectTrigger {...control}><SelectValue placeholder={keepNote} /></SelectTrigger>
            <SelectContent>{enabled.map(item => <SelectItem key={item.platform} value={item.platform}>{t(`imbot:platform.${item.platform}`)}</SelectItem>)}</SelectContent>
          </Select>
        )}
      </Field>
      <Field label={<span className="inline-flex items-center gap-1">{t('notify:form.imbotChat')}{chats.data && platform && platform !== 'wecom' && groups.length === 0 && <InfoTip>{t('notify:form.imbotNoChats')}</InfoTip>}</span>}>
        {control => (
          <Select value={chat} onValueChange={onChat} disabled={!platform}>
            <SelectTrigger {...control}><SelectValue placeholder={platform ? undefined : keepNote} /></SelectTrigger>
            <SelectContent>
              <SelectItem value={boundChat}>{t('notify:form.imbotBound')}</SelectItem>
              {groups.map(item => <SelectItem key={item.chat_id} value={item.chat_id}>{item.name || item.chat_id}</SelectItem>)}
            </SelectContent>
          </Select>
        )}
      </Field>
      {(platforms.isError || chats.isError) && (
        <p role="alert" className="ui-reveal flex items-center gap-2 text-[13px] text-bad sm:col-span-2">
          {t('notify:form.imbotFailed')}
          <Button size="sm" variant="ghost" onClick={() => { void platforms.refetch(); void chats.refetch(); }}>{t('notify:channels.retry')}</Button>
        </p>
      )}
    </>
  );
}

const td = 'align-top';

/** Adds a channel, or edits one: the stored address and secret are never shown, so empty means "keep" unless they cannot be decrypted. */
function ChannelForm({ channel, onDone }: { channel?: Channel; onDone: () => void }) {
  const { t } = useTranslation('notify');
  const create = useCreateChannel();
  const update = useUpdateChannel(channel?.id ?? 0);
  const mutation = channel ? update : create;
  const enabledId = useId();
  const [name, setName] = useState(channel?.name ?? '');
  const [kind, setKind] = useState<ChannelKind>(channel?.kind ?? 'dingtalk');
  const [plainUrl, setUrl] = useState('');
  const [botPlatform, setBotPlatform] = useState<PlatformId | ''>('');
  const [botChat, setBotChat] = useState('');
  const [secret, setSecret] = useState('');
  const [clearSecret, setClearSecret] = useState(false);
  const [enabled, setEnabled] = useState(channel?.enabled ?? true);
  const [email, setEmail] = useState<EmailSettings>(channel?.email ?? emptyEmail);
  const isEmail = kind === 'email';
  const secretKind = hasSecret(kind) ? kind : null;
  // Undecryptable credentials cannot be kept, so the address (and secret) must be entered again.
  const broken = channel?.credentials_ok === false;
  // A new address does not take the old secret along: it is sent again or dropped.
  const keepsSecret = !!channel?.has_secret && !broken && (isEmail || !plainUrl.trim());
  const botUrl = botPlatform && botChat ? imbotUrl(botPlatform, botChat) : '';
  // An existing IM bot channel keeps its address unless both selects are set; half a choice is not one.
  const botIncomplete = kind === 'imbot' && (!channel || broken ? !botUrl : !!botPlatform !== !!botChat);
  const readable = useImbotTarget();

  function submit(event: FormEvent) {
    event.preventDefault();
    const url = kind === 'imbot' ? botUrl : isEmail ? '' : plainUrl;
    const dropSecret = keepsSecret ? clearSecret : !!channel?.has_secret && !secret;
    const sentSecret = secretKind && !dropSecret ? secret : '';
    const settings = isEmail ? { email: { ...email, host: email.host.trim(), from: email.from.trim() } } : {};
    if (channel) update.mutate({ name, url, secret: sentSecret, clear_secret: dropSecret, enabled, ...settings }, { onSuccess: onDone });
    else create.mutate({ name, kind, url, secret: sentSecret, enabled, ...settings }, { onSuccess: onDone });
  }

  const secretField = secretKind && (
          <div className={isEmail ? '' : 'sm:col-span-2'}>
            <Field label={t(`form.secret.${secretKind}`)}>
              {control => (
                <Input
                  {...control} type="password" autoComplete="off" value={secret} disabled={keepsSecret && clearSecret} onChange={event => setSecret(event.target.value)}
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
  );

  return (
    <Panel title={channel ? t('form.editTitle', { name: channel.name }) : t('form.addTitle')}>
      <form onSubmit={submit} className="ui-reveal grid gap-x-4 gap-y-3 px-4 py-3.5 sm:grid-cols-2">
        <Field label={t('form.name')}>{control => <Input {...control} required value={name} onChange={event => setName(event.target.value)} />}</Field>
        <Field label={t('form.kind')}>
          {control => (
            <Select value={kind} disabled={!!channel} onValueChange={value => { setKind(value as ChannelKind); setSecret(''); create.reset(); }}>
              <SelectTrigger {...control}><SelectValue /></SelectTrigger>
              <SelectContent>{kinds.map(value => <SelectItem key={value} value={value}>{t(`kind.${value}`)}</SelectItem>)}</SelectContent>
            </Select>
          )}
        </Field>
        {isEmail ? (
          <EmailFields value={email} onChange={setEmail} password={secretField} />
        ) : kind === 'imbot' ? (
          <ImbotTarget
            platform={botPlatform} chat={botChat} keep={channel && !broken ? readable(channel.target) ?? channel.target : undefined}
            onPlatform={value => { setBotPlatform(value); setBotChat(''); }} onChat={setBotChat}
          />
        ) : (
          <div className="sm:col-span-2">
            <Field label={<span className="inline-flex items-center gap-1">{t('form.url')}<InfoTip>{t('form.urlHint')}</InfoTip></span>}>
              {control => (
                <Input
                  {...control} type="text" required={!channel || broken} autoComplete="off" value={plainUrl} onChange={event => setUrl(event.target.value)}
                  placeholder={channel && !broken ? t('form.urlKeep', { target: channel.target }) : 'https://'} className="font-mono text-xs"
                />
              )}
            </Field>
          </div>
        )}
        {secretKind && !isEmail && secretField}
        <div className="inline-flex items-center gap-2 text-[13px] sm:col-span-2">
          <Switch id={enabledId} checked={enabled} onCheckedChange={setEnabled} />
          <label htmlFor={enabledId}>{t('form.enabled')}</label>
        </div>
        {mutation.isError && <p role="alert" className="text-[13px] text-bad sm:col-span-2">{mutation.error.message}</p>}
        <div className="flex gap-2 sm:col-span-2">
          <Button type="submit" variant="primary" disabled={mutation.isPending || botIncomplete || (isEmail && !emailReady(email))}>{mutation.isPending ? t('form.saving') : t('form.save')}</Button>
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
  const imbotText = useImbotTarget()(channel.target);
  const last = channel.last_delivery;
  const testBlocked = !channel.enabled || !channel.credentials_ok;
  const sendTest = (
    <Button size="sm" disabled={test.isPending || testBlocked} onClick={() => test.mutate(undefined, { onSuccess: delivery => delivery.status === 'sent' && toast({ title: t('channels.testSent'), tone: 'ok' }) })}>
      {t('channels.sendTest')}
    </Button>
  );

  return (
    <Tr>
      <Td className={`${td} whitespace-nowrap font-semibold`}>{channel.name}</Td>
      <Td className={`${td} whitespace-nowrap`}>{t(`kind.${channel.kind}`)}</Td>
      <Td className={imbotText ? `${td} text-[13px]` : `${td} break-all font-mono text-xs leading-5 text-fg`}>
        {imbotText ?? channel.target}
        {channel.email && <span className="mt-0.5 block font-sans text-xs text-muted">{t('email.recipientCount', { count: channel.email.recipients.length })}</span>}
      </Td>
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
              <DeliveryBadge delivery={last} last />
              <span className="text-xs text-muted">{formatTime(last.at, timezone)}</span>
            </span>
            <span className="mt-1 block max-w-[260px] break-words text-xs empty:hidden"><DeliveryError delivery={last} /></span>
          </>
        ) : (
          <span className="text-muted">{t('channels.never')}</span>
        )}
        <div role="status">
          {test.isPending && <span className="mt-1 block text-xs text-muted">{t('channels.testing')}</span>}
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
            {testBlocked ? (
              <Tooltip content={t(channel.enabled ? 'channels.sendTestBlocked' : 'stopReason.channel_disabled')}>
                <span tabIndex={0} className="inline-flex rounded-lg [&>button:disabled]:pointer-events-none">{sendTest}</span>
              </Tooltip>
            ) : sendTest}
            <Button size="sm" onClick={onEdit}>{t('channels.edit')}</Button>
            <Button size="sm" variant="ghost" onClick={() => setConfirming(true)}>{t('channels.delete')}</Button>
          </span>
        )}
        {remove.isError && <p role="alert" className="mt-1 text-xs text-bad">{remove.error.message}</p>}
      </Td>
    </Tr>
  );
}

function DeliveryAttempts({ delivery, timezone }: { delivery: Delivery; timezone?: string }) {
  const { t } = useTranslation('notify');
  const history = delivery.attempt_history;
  if (!delivery.delivery_key && !history?.length) return delivery.attempts;
  // The current attempt enters the history before its receipt increments attempts.
  const count = Math.max(delivery.attempts, history?.at(-1)?.number ?? 0);
  const label = t('deliveries.history', { channel: delivery.channel_name, count });
  return (
    <Popover>
      <PopoverTrigger asChild>
        <Button size="sm" variant="ghost" aria-label={label} className="tabular-nums">
          <History size={14} aria-hidden />{count}
        </Button>
      </PopoverTrigger>
      <PopoverContent aria-label={label} className="w-80 [overflow-wrap:anywhere]">
        {delivery.delivery_key && (
          <div className="text-xs text-muted">
            {t('deliveries.key')}
            <code className="mt-1 block select-all text-fg">{delivery.delivery_key}</code>
          </div>
        )}
        {!!history?.length && (
          <ol className="m-0 list-none divide-y divide-line p-0">
            {history.map(attempt => (
              <li key={attempt.number} className="py-2 last:pb-0">
                <div className="flex items-baseline gap-2 font-medium">
                  <span className="tabular-nums">#{attempt.number}</span>
                  {t(`status.${attempt.outcome}`)}
                  {attempt.http_status != null && <code className="ml-auto text-xs">HTTP {attempt.http_status}</code>}
                </div>
                <div className="text-xs tabular-nums text-muted">
                  <time dateTime={attempt.started_at}>{formatClock(attempt.started_at, timezone, true)}</time>
                  {attempt.finished_at && <> – <time dateTime={attempt.finished_at}>{formatClock(attempt.finished_at, timezone, true)}</time></>}
                </div>
                {attempt.error_code && <code className="text-xs text-muted">{attempt.error_code}</code>}
              </li>
            ))}
          </ol>
        )}
      </PopoverContent>
    </Popover>
  );
}

function duplicateRisk(delivery: Delivery) {
  return delivery.duplicate_risk || isUnconfirmedDelivery(delivery) || delivery.attempt_history?.some(attempt => attempt.outcome === 'unknown');
}

function DeliveryRetry({ delivery, channelEnabled }: { delivery: Delivery; channelEnabled: boolean | undefined }) {
  const { t } = useTranslation('notify');
  const retry = useRetryDelivery(delivery.id);
  const [confirmation, setConfirmation] = useState({ open: false, attempts: delivery.attempts });
  const blocked = !channelEnabled || !!delivery.retry_blocked;
  const reason = delivery.retry_blocked_reason || (channelEnabled === false ? 'channel_disabled' : '');
  const reasonShown = (delivery.error_code === 'notify.delivery_abandoned' || isUnconfirmedDelivery(delivery)) && reason === delivery.error_params?.reason;
  const risky = duplicateRisk(delivery);
  // A background poll must never carry consent over to a newer attempt.
  const changed = confirmation.attempts !== delivery.attempts ||
    (retry.error instanceof ApiError && retry.error.code === 'notify.retry_confirmation_required');
  function setConfirming(open: boolean) {
    if (open) retry.reset();
    setConfirmation({ open, attempts: delivery.attempts });
  }
  return (
    <>
      <Button size="sm" disabled={blocked || retry.isPending} onClick={() => risky ? setConfirming(true) : retry.mutate({})}>{t('deliveries.resend')}</Button>
      {risky && !blocked && (
        <ConfirmDialog
          open={confirmation.open}
          onOpenChange={setConfirming}
          title={t('deliveries.resendTitle', { target: delivery.recipient || delivery.channel_name })}
          confirm={t('deliveries.confirmResend')}
          pending={retry.isPending}
          disabled={changed}
          error={changed ? t('errors.retry_confirmation_required') : retry.error?.message}
          onConfirm={() => {
            if (changed) return;
            retry.mutate({ confirmed_attempts: confirmation.attempts }, { onSuccess: () => setConfirming(false) });
          }}
        >
          {t('deliveries.resendWarning', { count: confirmation.attempts })}
        </ConfirmDialog>
      )}
      {blocked && !reasonShown && (
        <span className="mt-1 block text-xs text-muted">{reason ? t(`stopReason.${reason}`, { defaultValue: t('errors.retry_forbidden') }) : t('errors.retry_forbidden')}</span>
      )}
      {!blocked && !confirmation.open && retry.isError && <p role="alert" className="mt-1 text-xs text-bad">{retry.error.message}</p>}
    </>
  );
}

function DeliveriesPanel({ channels }: { channels: Channel[] }) {
  const { t } = useTranslation('notify');
  const timezone = useTimezone();
  const admin = useIsAdmin();
  const [page, setPage] = useState(1);
  const deliveries = useDeliveries(page);
  const enabled = new Map(channels.map(channel => [channel.id, channel.enabled]));

  // A page past the end (rows were cleaned up) has nothing to show: move to the last page.
  const total = deliveries.data?.total ?? 0;
  const stale = deliveries.isPlaceholderData;
  useEffect(() => {
    const last = Math.max(1, Math.ceil(total / deliveriesPageSize));
    if (deliveries.data && !stale && page > last) setPage(last);
  }, [deliveries.data, stale, total, page]);
  return (
    <Panel title={t('deliveries.title')}>
      <DeliverySummaryCharts deliveries={deliveries.data?.items} total={deliveries.data?.total ?? 0} />
      {deliveries.isPending && !deliveries.data && <SkeletonRows rows={3} label={t('deliveries.loading')} />}
      {deliveries.isError && !deliveries.data && <EmptyState icon={<AlertTriangle size={20} />} tone="bad" title={t('deliveries.failed')} action={<Button size="sm" onClick={() => void deliveries.refetch()}>{t('deliveries.retry')}</Button>}>{deliveries.error.message}</EmptyState>}
      {deliveries.isError && deliveries.data && <StaleStrip onRetry={() => void deliveries.refetch()} className="rounded-none border-x-0 border-t-0" />}
      {deliveries.data?.total === 0 && <EmptyState icon={<Send size={20} />} title={t('deliveries.empty')} />}
      {deliveries.data && deliveries.data.total > 0 && (
        <>
          <div className="overflow-x-auto">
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
                  <Td className={td}>
                    {delivery.channel_name}
                    {delivery.recipient && <span className="block font-mono text-xs text-muted">{delivery.recipient}</span>}
                  </Td>
                  <Td className={td}>{t(`event.${delivery.event}`)}</Td>
                  <Td className={td}>
                    {delivery.incident_id === null ? <span className="text-dim">—</span> : <Link to={`/incidents/${delivery.incident_id}`} className="motion-fast text-accent-fg transition-colors hover:underline">#{delivery.incident_id}</Link>}
                  </Td>
                  <Td className={td}>
                    <DeliveryBadge delivery={delivery} />
                    {duplicateRisk(delivery) && <span className="mt-1 block text-xs text-warn">{t('deliveries.duplicateRisk')}</span>}
                  </Td>
                  <Td className={td}><DeliveryAttempts delivery={delivery} timezone={timezone} /></Td>
                  <Td className={`${td} max-w-[280px] break-words text-xs`}><DeliveryError delivery={delivery} placeholder /></Td>
                  <Td className={td}>
                    {admin && (delivery.status === 'failed' || isUnconfirmedDelivery(delivery)) && (
                      <DeliveryRetry delivery={delivery} channelEnabled={enabled.get(delivery.channel_id)} />
                    )}
                  </Td>
                </Tr>
              ))}
            </TBody>
            </Table>
          </div>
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
  const [editing, setEditing] = useState<number | 'new' | null>(null);
  // Looked up in the live list, so a channel deleted meanwhile closes its form.
  const form = editing === 'new' ? 'new' : channels.data?.items.find(channel => channel.id === editing) ?? null;
  const forbidden = channels.error instanceof ApiError && channels.error.status === 403;
  const broken = channels.data?.items.filter(channel => !channel.credentials_ok).length ?? 0;

  return (
    <div className="flex max-w-[1120px] flex-col gap-4">
      {broken > 0 && <WarningBanner title={t('channels.brokenBanner', { count: broken })} />}
      {form && <ChannelForm key={form === 'new' ? 'new' : form.id} channel={form === 'new' ? undefined : form} onDone={() => setEditing(null)} />}
      <Panel
        title={t('title')}
        actions={channels.data && !form && <Button variant="primary" size="sm" onClick={() => setEditing('new')}><Plus size={14} aria-hidden />{t('channels.add')}</Button>}
      >
        {channels.isPending && !channels.data && <SkeletonRows rows={3} label={t('channels.loading')} />}
        {forbidden && <EmptyState icon={<Lock size={20} />} title={t('channels.forbidden')} />}
        {channels.isError && !forbidden && !channels.data && (
          <EmptyState icon={<AlertTriangle size={20} />} tone="bad" title={t('channels.failed')} action={<Button size="sm" onClick={() => void channels.refetch()}>{t('channels.retry')}</Button>}>{channels.error.message}</EmptyState>
        )}
        {channels.isError && !forbidden && channels.data && <StaleStrip onRetry={() => void channels.refetch()} className="rounded-none border-x-0 border-t-0" />}
        {channels.data?.total === 0 && (
          <EmptyState
            icon={<Bell size={20} />}
            title={t('channels.empty')}
            action={!form ? <Button variant="primary" size="sm" onClick={() => setEditing('new')}><Plus size={14} aria-hidden />{t('channels.add')}</Button> : undefined}
          />
        )}
        {channels.data && channels.data.total > 0 && (
          <div className="overflow-x-auto">
            <Table className="min-w-[820px]">
            <THead>
              <Tr>
                <Th>{t('channels.columns.name')}</Th><Th>{t('channels.columns.kind')}</Th><Th>{t('channels.columns.target')}</Th>
                <Th>{t('channels.columns.status')}</Th><Th>{t('channels.columns.lastDelivery')}</Th><Th>{t('channels.columns.actions')}</Th>
              </Tr>
            </THead>
            <TBody>
              {channels.data.items.map(channel => <ChannelRow key={channel.id} channel={channel} onEdit={() => setEditing(channel.id)} />)}
            </TBody>
            </Table>
          </div>
        )}
      </Panel>
      {channels.data && <DeliveriesPanel channels={channels.data.items} />}
    </div>
  );
}
