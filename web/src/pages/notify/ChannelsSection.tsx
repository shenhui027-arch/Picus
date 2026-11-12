import { useEffect, useId, useState, type FormEvent, type ReactNode } from 'react';
import { Link } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatTime, useTimezone } from '../incidents/time';
import { Button, EmptyState, Pagination, Panel, StatusPill, WarningBanner, type Tone } from '../../ui';
import {
  deliveriesPageSize, useChannels, useCreateChannel, useDeleteChannel, useDeliveries, useRetryDelivery, useTestChannel, useUpdateChannel,
  type Channel, type ChannelKind, type DeliveryEvent, type DeliveryStatus,
} from './api';

const kindLabel: Record<ChannelKind, string> = { dingtalk: '钉钉', feishu: '飞书', wecom: '企业微信', webhook: '通用 Webhook' };
const eventLabel: Record<DeliveryEvent, string> = { created: '创建', reopened: '再次触发', resolved: '恢复', test: '测试' };
const statusLabel: Record<DeliveryStatus, string> = { pending: '等待', retrying: '重试中', sent: '已发送', failed: '失败' };
const statusTone: Record<DeliveryStatus, Tone> = { pending: 'neutral', retrying: 'warn', sent: 'ok', failed: 'bad' };

/** What the secret field means for each kind of channel; WeCom has none. */
const secretField: Record<ChannelKind, { label: string; hint: string } | null> = {
  dingtalk: { label: '加签密钥（可选）', hint: '机器人安全设置里选「加签」时给出的密钥，以 SEC 开头。' },
  feishu: { label: '签名校验密钥（可选）', hint: '机器人安全设置里开启「签名校验」时给出的密钥。' },
  wecom: null,
  webhook: { label: 'Bearer 令牌（可选）', hint: '设置后，每次请求都带上 Authorization: Bearer 令牌。' },
};

const th = 'px-2 py-2 font-medium first:pl-4 last:pr-4';
const td = 'px-2 py-2.5 align-top first:pl-4 last:pr-4';
const inputClass = 'h-8 w-full rounded-lg border border-line-strong bg-bg px-2.5 text-[13px] text-fg placeholder:text-dim disabled:opacity-60';

function Field({ label, hint, children }: { label: string; hint?: string; children: (props: { id: string; 'aria-describedby'?: string }) => ReactNode }) {
  const id = useId();
  return (
    <div className="flex flex-col gap-1">
      <label htmlFor={id} className="text-[13px] font-medium">{label}</label>
      {children({ id, 'aria-describedby': hint ? `${id}-hint` : undefined })}
      {hint && <p id={`${id}-hint`} className="text-xs text-dim">{hint}</p>}
    </div>
  );
}

/** Adds a channel, or edits one: the stored address and secret are never shown, so empty means "keep" unless they cannot be decrypted. */
function ChannelForm({ channel, onDone }: { channel?: Channel; onDone: () => void }) {
  const create = useCreateChannel();
  const update = useUpdateChannel(channel?.id ?? 0);
  const mutation = channel ? update : create;
  const [name, setName] = useState(channel?.name ?? '');
  const [kind, setKind] = useState<ChannelKind>(channel?.kind ?? 'dingtalk');
  const [url, setUrl] = useState('');
  const [secret, setSecret] = useState('');
  const [clearSecret, setClearSecret] = useState(false);
  const [enabled, setEnabled] = useState(channel?.enabled ?? true);
  const secretMeta = secretField[kind];
  // Undecryptable credentials cannot be kept, so the address (and secret) must be entered again.
  const broken = channel?.credentials_ok === false;
  const keepsSecret = !!channel?.has_secret && !broken;

  function submit(event: FormEvent) {
    event.preventDefault();
    const sentSecret = secretMeta && !clearSecret ? secret : '';
    if (channel) update.mutate({ name, url, secret: sentSecret, clear_secret: clearSecret, enabled }, { onSuccess: onDone });
    else create.mutate({ name, kind, url, secret: sentSecret, enabled }, { onSuccess: onDone });
  }

  return (
    <Panel title={channel ? `编辑渠道：${channel.name}` : '添加渠道'}>
      <form onSubmit={submit} className="grid gap-x-4 gap-y-3 px-4 py-3.5 sm:grid-cols-2">
        <Field label="名称">{props => <input {...props} required value={name} onChange={event => setName(event.target.value)} className={inputClass} />}</Field>
        <Field label="类型">
          {props => (
            <select {...props} value={kind} disabled={!!channel} onChange={event => setKind(event.target.value as ChannelKind)} className={inputClass}>
              {Object.entries(kindLabel).map(([value, label]) => <option key={value} value={value}>{label}</option>)}
            </select>
          )}
        </Field>
        <div className="sm:col-span-2">
          <Field label="Webhook 地址" hint="地址里含机器人的令牌，加密保存，保存后不再显示。平台会从服务器向这个地址发请求，内网地址也能访问到，只填你信任的接收端。">
            {props => (
              <input
                {...props} type="text" required={!channel || broken} autoComplete="off" value={url} onChange={event => setUrl(event.target.value)}
                placeholder={channel && !broken ? `留空表示不改（当前：${channel.target}）` : 'https://'} className={`${inputClass} font-mono text-xs`}
              />
            )}
          </Field>
        </div>
        {secretMeta && (
          <div className="sm:col-span-2">
            <Field label={secretMeta.label} hint={secretMeta.hint}>
              {props => (
                <input
                  {...props} type="password" autoComplete="off" value={secret} disabled={clearSecret} onChange={event => setSecret(event.target.value)}
                  placeholder={keepsSecret ? '已设置，留空表示不改' : ''} className={inputClass}
                />
              )}
            </Field>
            {keepsSecret && (
              <label className="mt-2 inline-flex items-center gap-2 text-[13px]">
                <input type="checkbox" checked={clearSecret} onChange={event => setClearSecret(event.target.checked)} className="accent-accent" />清除已保存的密钥
              </label>
            )}
          </div>
        )}
        <label className="inline-flex items-center gap-2 text-[13px] sm:col-span-2">
          <input type="checkbox" role="switch" checked={enabled} onChange={event => setEnabled(event.target.checked)} className="accent-accent" />启用
        </label>
        {mutation.isError && <p role="alert" className="text-[13px] text-bad sm:col-span-2">{mutation.error.message}</p>}
        <div className="flex gap-2 sm:col-span-2">
          <Button type="submit" variant="primary" disabled={mutation.isPending}>{mutation.isPending ? '正在保存' : '保存'}</Button>
          <Button onClick={onDone}>取消</Button>
        </div>
      </form>
    </Panel>
  );
}

function ChannelRow({ channel, onEdit }: { channel: Channel; onEdit: () => void }) {
  const timezone = useTimezone();
  const test = useTestChannel(channel.id);
  const remove = useDeleteChannel(channel.id);
  const [confirming, setConfirming] = useState(false);
  const last = channel.last_delivery;

  return (
    <tr className="border-t border-panel-2">
      <td className={`${td} whitespace-nowrap font-semibold`}>{channel.name}</td>
      <td className={`${td} whitespace-nowrap`}>{kindLabel[channel.kind]}</td>
      <td className={`${td} break-all font-mono text-xs leading-5 text-fg`}>{channel.target}</td>
      <td className={td}>
        {channel.credentials_ok ? (
          <StatusPill tone={channel.enabled ? 'ok' : 'neutral'}>{channel.enabled ? '启用' : '停用'}</StatusPill>
        ) : (
          <>
            <StatusPill tone="bad">凭据无法解密</StatusPill>
            <span className="mt-1 block max-w-[220px] text-xs text-bad">保存这个渠道时用的主密钥与现在的不一致。点「编辑」重新填写地址（和密钥）即可恢复，发送记录会保留。</span>
          </>
        )}
      </td>
      <td className={td}>
        {last ? (
          <>
            <span className="flex items-center gap-2">
              <StatusPill tone={statusTone[last.status]}>{last.status === 'sent' ? '成功' : statusLabel[last.status]}</StatusPill>
              <span className="text-xs text-muted">{formatTime(last.at, timezone)}</span>
            </span>
            {last.error && <span className="mt-1 block max-w-[260px] break-words text-xs text-bad">{last.error}</span>}
          </>
        ) : (
          <span className="text-muted">还没发送过</span>
        )}
        <div role="status">
          {test.isPending && <span className="mt-1 block text-xs text-muted">正在发送测试消息</span>}
          {test.data && (
            <span className={`mt-1 block max-w-[260px] break-words text-xs ${test.data.status === 'sent' ? 'text-ok' : 'text-bad'}`}>
              {test.data.status === 'sent' ? '测试消息已发送' : `测试失败：${test.data.error}`}
            </span>
          )}
          {test.isError && <span className="mt-1 block text-xs text-bad">测试失败：{test.error.message}</span>}
        </div>
      </td>
      <td className={td}>
        {confirming ? (
          <span className="flex flex-wrap items-center gap-2">
            <span className="text-muted">删除后不能恢复，确认？</span>
            <Button size="sm" variant="danger" disabled={remove.isPending} onClick={() => remove.mutate()}>确认删除</Button>
            <Button size="sm" variant="ghost" onClick={() => setConfirming(false)}>取消</Button>
          </span>
        ) : (
          <span className="flex flex-wrap gap-1.5">
            <Button size="sm" disabled={test.isPending || !channel.credentials_ok} title={channel.credentials_ok ? undefined : '凭据无法解密，请先编辑并重新填写地址'} onClick={() => test.mutate()}>发送测试</Button>
            <Button size="sm" onClick={onEdit}>编辑</Button>
            <Button size="sm" variant="ghost" onClick={() => setConfirming(true)}>删除</Button>
          </span>
        )}
        {remove.isError && <p role="alert" className="mt-1 text-xs text-bad">{remove.error.message}</p>}
      </td>
    </tr>
  );
}

function DeliveryRetry({ id }: { id: number }) {
  const retry = useRetryDelivery(id);
  return (
    <>
      <Button size="sm" disabled={retry.isPending} onClick={() => retry.mutate()}>重发</Button>
      {retry.isError && <p role="alert" className="mt-1 text-xs text-bad">{retry.error.message}</p>}
    </>
  );
}

function DeliveriesPanel() {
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
    <Panel title="最近发送" className="overflow-x-auto">
      {deliveries.isPending && <EmptyState title="正在载入发送记录" />}
      {deliveries.isError && <EmptyState tone="bad" title="发送记录读取失败" action={<Button onClick={() => void deliveries.refetch()}>重试</Button>}>{deliveries.error.message}</EmptyState>}
      {deliveries.data?.total === 0 && <EmptyState title="还没有发送记录">事件创建或恢复时发出的通知，以及「发送测试」，都会记在这里。</EmptyState>}
      {deliveries.data && deliveries.data.total > 0 && (
        <>
          <table className="w-full min-w-[820px] border-collapse text-left text-[13px] leading-5">
            <thead className="text-xs text-dim">
              <tr><th className={th}>时间</th><th className={th}>渠道</th><th className={th}>事件类型</th><th className={th}>关联事件</th><th className={th}>状态</th><th className={th}>次数</th><th className={th}>错误</th><th className={th}>操作</th></tr>
            </thead>
            <tbody>
              {deliveries.data.items.map(delivery => (
                <tr key={delivery.id} className="border-t border-panel-2">
                  <td className={`${td} whitespace-nowrap tabular-nums`}>{formatTime(delivery.created_at, timezone)}</td>
                  <td className={td}>{delivery.channel_name}</td>
                  <td className={td}>{eventLabel[delivery.event]}</td>
                  <td className={td}>
                    {delivery.incident_id === null ? <span className="text-dim">—</span> : <Link to={`/incidents/${delivery.incident_id}`} className="text-accent-fg hover:underline">#{delivery.incident_id}</Link>}
                  </td>
                  <td className={td}><StatusPill tone={statusTone[delivery.status]}>{statusLabel[delivery.status]}</StatusPill></td>
                  <td className={`${td} tabular-nums`}>{delivery.attempts}</td>
                  <td className={`${td} max-w-[280px] break-words text-xs ${delivery.error ? 'text-bad' : ''}`}>{delivery.error || <span className="text-dim">—</span>}</td>
                  <td className={td}>{delivery.status === 'failed' && <DeliveryRetry id={delivery.id} />}</td>
                </tr>
              ))}
            </tbody>
          </table>
          <Pagination page={page} pageSize={deliveriesPageSize} total={deliveries.data.total} onPage={setPage} />
        </>
      )}
    </Panel>
  );
}

/** Settings → notification channels: where incident messages go, and whether they got there. */
export function ChannelsSection() {
  const channels = useChannels();
  const [editing, setEditing] = useState<Channel | 'new' | null>(null);
  const forbidden = channels.error instanceof ApiError && channels.error.status === 403;
  const broken = channels.data?.items.filter(channel => !channel.credentials_ok).length ?? 0;

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <div className="min-w-0 flex-[1_1_320px]">
          <h2 className="text-base font-semibold leading-6">通知渠道</h2>
          <p className="mt-0.5 text-[13px] text-muted">事件创建和恢复时发到这些渠道。地址和密钥加密保存，保存后不再显示。</p>
        </div>
        {channels.data && !editing && <Button variant="primary" onClick={() => setEditing('new')}>添加渠道</Button>}
      </div>
      {channels.isPending && <Panel><EmptyState title="正在载入通知渠道" /></Panel>}
      {forbidden && <Panel><EmptyState title="只有管理员可以管理通知渠道">请用管理员账号登录后再来。</EmptyState></Panel>}
      {channels.isError && !forbidden && (
        <Panel><EmptyState tone="bad" title="通知渠道读取失败" action={<Button onClick={() => void channels.refetch()}>重试</Button>}>{channels.error.message}</EmptyState></Panel>
      )}
      {channels.data && (
        <>
          {broken > 0 && (
            <WarningBanner title={`有 ${broken} 个渠道的凭据用当前的 PICUS_SECRET_KEY 解不开，它们发不出通知。`} />
          )}
          {editing && <ChannelForm key={editing === 'new' ? 'new' : editing.id} channel={editing === 'new' ? undefined : editing} onDone={() => setEditing(null)} />}
          <Panel className="overflow-x-auto">
            {channels.data.total === 0 ? (
              <EmptyState title="还没有通知渠道">添加钉钉、飞书、企业微信机器人或通用 Webhook 后，新事件和恢复会发到那里。</EmptyState>
            ) : (
              <table className="w-full min-w-[820px] border-collapse text-left text-[13px] leading-5">
                <thead className="text-xs text-dim">
                  <tr><th className={th}>名称</th><th className={th}>类型</th><th className={th}>地址</th><th className={th}>状态</th><th className={th}>最近一次发送</th><th className={th}>操作</th></tr>
                </thead>
                <tbody>
                  {channels.data.items.map(channel => <ChannelRow key={channel.id} channel={channel} onEdit={() => setEditing(channel)} />)}
                </tbody>
              </table>
            )}
          </Panel>
          <DeliveriesPanel />
        </>
      )}
    </div>
  );
}
