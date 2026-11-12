import { useEffect, useId, useRef, useState, type FormEvent, type ReactNode } from 'react';
import { formatTime, useTimezone } from '../incidents/time';
import { useMe } from '../../lib/session';
import { Button, EmptyState, StatusPill, type Tone } from '../../ui';
import {
  useCreateModel, useDeleteModel, useModels, useSetDefaults, useTestModel, useUpdateModel,
  type Defaults, type Model, type Provider, type Purpose,
} from './api';

export { useModels, type Model } from './api';

const providerLabel: Record<Provider, string> = { anthropic: 'Anthropic', openai: 'OpenAI 兼容' };
const purposeLabel: Record<Purpose, string> = { chat: '对话', investigation: '事件调查' };

/** Quick-fill addresses for OpenAI-compatible providers; the address stays editable afterwards. */
const presets = [
  { key: 'deepseek', label: 'DeepSeek', url: 'https://api.deepseek.com/v1' },
  { key: 'zhipu', label: '智谱', url: 'https://open.bigmodel.cn/api/paas/v4' },
  { key: 'kimi', label: 'Kimi', url: 'https://api.moonshot.cn/v1' },
  { key: 'ollama', label: '本地 Ollama', url: 'http://127.0.0.1:11434/v1' },
];

const inputClass = 'h-8 w-full rounded-lg border border-line-strong bg-bg px-2.5 text-[13px] text-fg placeholder:text-dim disabled:opacity-60';

/** The host part of the address, shown as the server will reach it; local addresses are shown as they are. */
function hostOf(baseURL: string): string {
  if (!baseURL) return '官方地址';
  try {
    return new URL(baseURL).host || baseURL;
  } catch {
    return baseURL;
  }
}

function usageOf(model: Model, defaults: Defaults): string {
  const purposes = (Object.keys(purposeLabel) as Purpose[]).filter(purpose => defaults[purpose] === model.id);
  return purposes.length === 0 ? '' : `默认：${purposes.map(purpose => purposeLabel[purpose]).join('与')}`;
}

/** The status must never claim more than was tested: an untested model is "未测试", not usable. */
function statusOf(model: Model): { label: string; tone: Tone } {
  if (!model.enabled) return { label: '已停用', tone: 'neutral' };
  if (!model.tested_at) return { label: '未测试', tone: 'warn' };
  return model.test_ok ? { label: '可用', tone: 'ok' } : { label: '连接失败', tone: 'bad' };
}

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

/** A modal dialog on the native element, which brings the focus trap, Escape and the backdrop. */
function Dialog({ title, onClose, children }: { title: string; onClose: () => void; children: ReactNode }) {
  const ref = useRef<HTMLDialogElement>(null);
  const titleId = useId();
  useEffect(() => {
    const dialog = ref.current;
    if (dialog && !dialog.open) dialog.showModal();
  }, []);
  return (
    <dialog
      ref={ref} aria-labelledby={titleId} onClose={onClose}
      className="m-auto w-[min(560px,calc(100vw-32px))] rounded-[10px] border border-line bg-panel p-0 text-fg backdrop:bg-black/60"
    >
      <h2 id={titleId} className="border-b border-panel-2 px-4 py-3 text-sm font-semibold">{title}</h2>
      {children}
    </dialog>
  );
}

/** Adds a model, or edits one. The stored key is never shown: an empty key field means "keep it". */
function ModelDialog({ model, onDone }: { model?: Model; onDone: () => void }) {
  const create = useCreateModel();
  const update = useUpdateModel(model?.id ?? 0);
  const mutation = model ? update : create;
  // The dialog is only opened by admins, who get every field.
  const [provider, setProvider] = useState<Provider>(model?.provider ?? 'openai');
  const [name, setName] = useState(model?.name ?? '');
  const [baseURL, setBaseURL] = useState(model?.base_url ?? '');
  const [modelID, setModelID] = useState(model?.model ?? '');
  const [apiKey, setApiKey] = useState('');
  const [enabled, setEnabled] = useState(model?.enabled ?? true);
  const preset = presets.find(item => item.url === baseURL)?.key ?? 'custom';
  const keepsKey = !!model?.has_key;
  // The server clears the stored key when the provider or address changes without a new key.
  const losesKey = keepsKey && apiKey === '' && (provider !== model?.provider || baseURL.trim() !== (model?.base_url ?? ''));

  function submit(event: FormEvent) {
    event.preventDefault();
    const body = { name: name.trim(), provider, base_url: baseURL.trim(), model: modelID.trim(), api_key: apiKey, enabled };
    mutation.mutate(body, { onSuccess: onDone });
  }

  return (
    <Dialog title={model ? `编辑模型：${model.name}` : '添加模型'} onClose={onDone}>
      <form onSubmit={submit} className="grid gap-x-4 gap-y-3 px-4 py-3.5 sm:grid-cols-2">
        <fieldset className="flex flex-col gap-1 sm:col-span-2">
          <legend className="mb-1 text-[13px] font-medium">提供方</legend>
          <div className="flex flex-wrap gap-x-5 gap-y-1">
            {(Object.keys(providerLabel) as Provider[]).map(value => (
              <label key={value} className="inline-flex items-center gap-2 text-[13px]">
                <input type="radio" name="provider" value={value} checked={provider === value} onChange={() => setProvider(value)} className="accent-accent" />
                {providerLabel[value]}
              </label>
            ))}
          </div>
        </fieldset>
        {provider === 'openai' && (
          <div className="sm:col-span-2">
            <Field label="常用预设" hint="选一个快速填好下面的地址，也可以自己改。">
              {props => (
                <select
                  {...props} value={preset} className={inputClass}
                  onChange={event => setBaseURL(presets.find(item => item.key === event.target.value)?.url ?? '')}
                >
                  {presets.map(item => <option key={item.key} value={item.key}>{item.label}</option>)}
                  <option value="custom">自定义</option>
                </select>
              )}
            </Field>
          </div>
        )}
        <div className="sm:col-span-2">
          <Field
            label={provider === 'openai' ? '接口地址' : '接口地址（可选）'}
            hint="平台服务器要能访问到这个地址。内网没有外网时，请用本地部署的模型。"
          >
            {props => (
              <input
                {...props} type="text" required={provider === 'openai'} autoComplete="off" value={baseURL} onChange={event => setBaseURL(event.target.value)}
                placeholder={provider === 'openai' ? 'https://' : '留空使用 Anthropic 官方地址'} className={`${inputClass} font-mono text-xs`}
              />
            )}
          </Field>
        </div>
        <Field label="显示名" hint="在对话和设置里看到的名字，不能与其他模型重复。">
          {props => <input {...props} required value={name} onChange={event => setName(event.target.value)} className={inputClass} />}
        </Field>
        <Field label="模型名" hint="发给提供方的模型名称，例如 deepseek-chat。">
          {props => <input {...props} required autoComplete="off" value={modelID} onChange={event => setModelID(event.target.value)} className={`${inputClass} font-mono text-xs`} />}
        </Field>
        <div className="sm:col-span-2">
          <Field
            label="API 密钥"
            hint={keepsKey ? '已保存密钥，留空则不修改。密钥加密保存，保存后不再显示。' : '加密保存，保存后不再显示。本地部署的模型通常不需要密钥，可以留空。'}
          >
            {props => (
              <input
                {...props} type="password" autoComplete="off" value={apiKey} onChange={event => setApiKey(event.target.value)}
                placeholder={keepsKey ? '已保存，留空表示不改' : ''} className={inputClass}
              />
            )}
          </Field>
          {losesKey && <p role="status" className="m-0 mt-1 text-xs text-warn">接口地址或提供方变了，已保存的密钥会被清除，请重新填写密钥（本地模型不需要密钥时可以留空）</p>}
        </div>
        <label className="inline-flex items-center gap-2 text-[13px] sm:col-span-2">
          <input type="checkbox" role="switch" checked={enabled} onChange={event => setEnabled(event.target.checked)} className="accent-accent" />启用
        </label>
        {mutation.isError && <p role="alert" className="text-[13px] text-bad sm:col-span-2">{mutation.error.message}</p>}
        <div className="flex gap-2 sm:col-span-2">
          <Button type="submit" variant="primary" disabled={mutation.isPending}>{mutation.isPending ? '正在保存' : '保存'}</Button>
          <Button onClick={onDone}>取消</Button>
        </div>
      </form>
    </Dialog>
  );
}

function ModelCard({ model, defaults, admin, onEdit }: { model: Model; defaults: Defaults; admin: boolean; onEdit: () => void }) {
  const timezone = useTimezone();
  const test = useTestModel(model.id);
  const remove = useDeleteModel(model.id);
  const setDefaults = useSetDefaults();
  const [confirming, setConfirming] = useState(false);
  const status = admin ? statusOf(model) : { label: model.enabled ? '已启用' : '已停用', tone: (model.enabled ? 'ok' : 'neutral') as Tone };
  const usage = usageOf(model, defaults);
  const isDefault = (purpose: Purpose) => defaults[purpose] === model.id;

  function toggleDefault(purpose: Purpose) {
    setDefaults.mutate({ ...defaults, [purpose]: isDefault(purpose) ? null : model.id });
  }

  return (
    <article className="flex flex-col gap-1.5 rounded-[10px] border border-line bg-panel px-3.5 py-3">
      <div className="flex items-center gap-2">
        <h3 className="min-w-0 flex-1 break-all font-mono text-sm font-semibold leading-[22px]">{model.name}</h3>
        <StatusPill tone={status.tone}>{status.label}</StatusPill>
      </div>
      {admin && model.provider && (
        <span className="break-all text-[13px] text-muted">
          {providerLabel[model.provider]}
          <span className="text-dim"> · </span>
          <span className="font-mono text-xs">{hostOf(model.base_url ?? '')}</span>
        </span>
      )}
      {admin && <span className="break-all text-xs text-dim">模型名 <span className="font-mono">{model.model}</span></span>}
      <span className="min-h-4 text-xs text-dim">{usage}</span>
      {!admin && <p className="text-xs text-dim">模型的地址、连接状态等配置只有管理员可以查看。</p>}
      {admin && model.tested_at && !model.test_ok && (
        <p className="break-words text-xs text-bad">
          {model.test_detail || '连接失败'}
          <span className="text-dim">（{formatTime(model.tested_at, timezone)} 测试）</span>
        </p>
      )}
      {admin && model.tested_at && model.test_ok && <p className="text-xs text-dim">{formatTime(model.tested_at, timezone)} 测试通过</p>}
      <div role="status" className="text-xs text-muted">
        {test.isPending && '正在测试连接，最长需要 20 秒'}
        {test.isError && <span className="text-bad">测试没有完成：{test.error.message}</span>}
      </div>
      {admin && (
        confirming ? (
          <div className="flex flex-wrap items-center gap-2">
            <span className="text-xs text-muted">删除后不能恢复；如果它是默认模型，默认设置也会一并清除。确认？</span>
            <Button size="sm" variant="danger" disabled={remove.isPending} onClick={() => remove.mutate()}>确认删除</Button>
            <Button size="sm" variant="ghost" onClick={() => setConfirming(false)}>取消</Button>
          </div>
        ) : (
          <div className="mt-1 flex flex-wrap gap-1.5">
            <Button size="sm" disabled={test.isPending} onClick={() => test.mutate()}>{test.isPending ? '正在测试' : '测试连接'}</Button>
            <Button size="sm" onClick={onEdit}>编辑</Button>
            {(Object.keys(purposeLabel) as Purpose[]).map(purpose => (
              <Button
                key={purpose} size="sm" variant="ghost" disabled={setDefaults.isPending || (!model.enabled && !isDefault(purpose))}
                title={!model.enabled && !isDefault(purpose) ? '已停用的模型不能设为默认' : undefined} onClick={() => toggleDefault(purpose)}
              >
                {isDefault(purpose) ? `取消默认：${purposeLabel[purpose]}` : `设为默认：${purposeLabel[purpose]}`}
              </Button>
            ))}
            <Button size="sm" variant="ghost" onClick={() => setConfirming(true)}>删除</Button>
          </div>
        )
      )}
      {setDefaults.isError && <p role="alert" className="text-xs text-bad">{setDefaults.error.message}</p>}
      {remove.isError && <p role="alert" className="text-xs text-bad">{remove.error.message}</p>}
    </article>
  );
}

/** Settings → models: the language models the assistant and automatic investigations use. */
export function ModelsSection() {
  const me = useMe();
  const models = useModels();
  const [editing, setEditing] = useState<Model | 'new' | null>(null);
  const admin = me.data?.role === 'admin';

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <div className="min-w-0 flex-[1_1_320px]">
          <h2 className="text-base font-semibold leading-6">模型</h2>
          <p className="mt-0.5 text-[13px] text-muted">可以同时配置多个，按用途指定默认模型。平台服务器要能访问到模型的地址；内网没有外网时，用本地部署的模型。</p>
        </div>
        {admin && models.data && models.data.total > 0 && <Button variant="primary" onClick={() => setEditing('new')}>添加模型</Button>}
      </div>
      {me.data && !admin && <p className="text-[13px] text-muted">只有管理员可以修改模型配置。</p>}
      {models.isPending && <EmptyState title="正在载入模型" />}
      {models.isError && (
        <EmptyState tone="bad" title="模型配置读取失败" action={<Button onClick={() => void models.refetch()}>重试</Button>}>
          {models.error.message}
        </EmptyState>
      )}
      {models.data && models.data.total === 0 && (
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState
            title="还没有配置模型"
            action={admin ? <Button variant="primary" onClick={() => setEditing('new')}>添加模型</Button> : undefined}
          >
            配置模型后，AI 助手和事件的自动调查才可用。{admin ? '' : '请联系管理员添加。'}
          </EmptyState>
        </div>
      )}
      {models.data && models.data.total > 0 && (
        <div className="grid gap-3 [grid-template-columns:repeat(auto-fill,minmax(280px,1fr))]">
          {models.data.items.map(model => (
            <ModelCard key={model.id} model={model} defaults={models.data.defaults} admin={admin} onEdit={() => setEditing(model)} />
          ))}
        </div>
      )}
      {editing && <ModelDialog key={editing === 'new' ? 'new' : editing.id} model={editing === 'new' ? undefined : editing} onDone={() => setEditing(null)} />}
    </div>
  );
}
