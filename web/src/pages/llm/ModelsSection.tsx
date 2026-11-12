import { Ellipsis } from 'lucide-react';
import { useId, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { formatDateTime } from '../../lib/format';
import { useMe, useSystemInfo } from '../../lib/session';
import {
  Button, Dialog, DialogClose, DialogContent, DialogFooter, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger, EmptyState, Field, InfoTip, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue,
  StatusPill, Switch, toast, type Tone,
} from '../../ui';
import {
  useCreateModel, useDeleteModel, useModels, useSetDefaults, useTestModel, useUpdateModel,
  type Defaults, type Model, type Provider, type Purpose,
} from './api';

export { useModels, type Model } from './api';

const providers: Provider[] = ['anthropic', 'openai'];
const purposes: Purpose[] = ['chat', 'investigation'];

/** Quick-fill addresses for OpenAI-compatible providers; the address stays editable afterwards. */
const presets = [
  { key: 'deepseek', url: 'https://api.deepseek.com/v1' },
  { key: 'zhipu', url: 'https://open.bigmodel.cn/api/paas/v4' },
  { key: 'kimi', url: 'https://api.moonshot.cn/v1' },
  { key: 'ollama', url: 'http://127.0.0.1:11434/v1' },
];

/** A moment in the site's time zone (the browser's while that is still loading). */
function useStamp(): (iso: string) => string {
  const zone = useSystemInfo().data?.site.timezone ?? Intl.DateTimeFormat().resolvedOptions().timeZone;
  return iso => formatDateTime(iso, zone, { dateStyle: 'medium', timeStyle: 'short' });
}

/** The host part of the address, shown as the server will reach it; local addresses are shown as they are. */
function hostOf(baseURL: string): string | null {
  if (!baseURL) return null;
  try {
    return new URL(baseURL).host || baseURL;
  } catch {
    return baseURL;
  }
}

/** A label with an info mark beside it, for the few facts that would make someone fill the field wrongly. */
function LabelWithTip({ label, tip }: { label: string; tip: string }) {
  return (
    <span className="inline-flex items-center gap-0.5">
      {label}
      <InfoTip>{tip}</InfoTip>
    </span>
  );
}

/** Adds a model, or edits one. The stored key is never shown: an empty key field means "keep it". */
function ModelDialog({ model, onDone }: { model?: Model; onDone: () => void }) {
  const { t } = useTranslation('llm');
  const create = useCreateModel();
  const update = useUpdateModel(model?.id ?? 0);
  const mutation = model ? update : create;
  const enabledId = useId();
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
    mutation.mutate(body, {
      onSuccess: () => {
        toast({ title: t('dialog.saved'), tone: 'ok' });
        onDone();
      },
    });
  }

  return (
    <Dialog open onOpenChange={open => !open && onDone()}>
      <DialogContent title={model ? t('dialog.edit', { name: model.name }) : t('dialog.add')} size="lg">
        <form onSubmit={submit} className="grid gap-x-4 gap-y-3 sm:grid-cols-2">
          <fieldset className="flex flex-col gap-1 sm:col-span-2">
            <legend className="mb-1 text-[13px] font-medium">{t('dialog.provider')}</legend>
            <div className="flex flex-wrap gap-x-5 gap-y-1">
              {providers.map(value => (
                <label key={value} className="inline-flex items-center gap-2 text-[13px]">
                  <input type="radio" name="provider" value={value} checked={provider === value} onChange={() => setProvider(value)} className="accent-accent" />
                  {t(`provider.${value}`)}
                </label>
              ))}
            </div>
          </fieldset>
          {provider === 'openai' && (
            <div className="sm:col-span-2">
              <Field label={t('dialog.preset')}>
                {control => (
                  <Select value={preset} onValueChange={value => setBaseURL(presets.find(item => item.key === value)?.url ?? '')}>
                    <SelectTrigger {...control}><SelectValue /></SelectTrigger>
                    <SelectContent>
                      {presets.map(item => <SelectItem key={item.key} value={item.key}>{t(`presets.${item.key}`)}</SelectItem>)}
                      <SelectItem value="custom">{t('presets.custom')}</SelectItem>
                    </SelectContent>
                  </Select>
                )}
              </Field>
            </div>
          )}
          <div className="sm:col-span-2">
            <Field label={<LabelWithTip label={provider === 'openai' ? t('dialog.baseUrl') : t('dialog.baseUrlOptional')} tip={t('dialog.baseUrlTip')} />}>
              {control => (
                <Input
                  {...control} type="text" required={provider === 'openai'} autoComplete="off" value={baseURL} onChange={event => setBaseURL(event.target.value)}
                  placeholder={provider === 'openai' ? 'https://' : t('dialog.baseUrlPlaceholderAnthropic')} className="font-mono text-xs"
                />
              )}
            </Field>
          </div>
          <Field label={t('dialog.displayName')}>
            {control => <Input {...control} required value={name} onChange={event => setName(event.target.value)} />}
          </Field>
          <Field label={t('dialog.modelId')}>
            {control => <Input {...control} required autoComplete="off" value={modelID} onChange={event => setModelID(event.target.value)} placeholder={t('dialog.modelIdPlaceholder')} className="font-mono text-xs" />}
          </Field>
          <div className="sm:col-span-2">
            <Field label={<LabelWithTip label={t('dialog.apiKey')} tip={t('dialog.apiKeyTip')} />}>
              {control => (
                <Input
                  {...control} type="password" autoComplete="off" value={apiKey} onChange={event => setApiKey(event.target.value)}
                  placeholder={keepsKey ? t('dialog.apiKeyKept') : ''}
                />
              )}
            </Field>
            {losesKey && <p role="status" className="ui-reveal m-0 mt-1 text-xs text-warn">{t('dialog.losesKey')}</p>}
          </div>
          <div className="flex items-center gap-2 sm:col-span-2">
            <Switch id={enabledId} checked={enabled} onCheckedChange={setEnabled} />
            <label htmlFor={enabledId} className="text-[13px]">{t('dialog.enabled')}</label>
          </div>
          {mutation.isError && <p role="alert" className="text-[13px] text-bad sm:col-span-2">{mutation.error.message}</p>}
          <div className="sm:col-span-2">
            <DialogFooter>
              <DialogClose asChild><Button>{t('dialog.cancel')}</Button></DialogClose>
              <Button type="submit" variant="primary" disabled={mutation.isPending}>{mutation.isPending ? t('dialog.saving') : t('dialog.save')}</Button>
            </DialogFooter>
          </div>
        </form>
      </DialogContent>
    </Dialog>
  );
}

function ModelCard({ model, defaults, admin, onEdit }: { model: Model; defaults: Defaults; admin: boolean; onEdit: () => void }) {
  const { t } = useTranslation('llm');
  const stamp = useStamp();
  const test = useTestModel(model.id);
  const remove = useDeleteModel(model.id);
  const setDefaults = useSetDefaults();
  const [confirming, setConfirming] = useState(false);
  const isDefault = (purpose: Purpose) => defaults[purpose] === model.id;
  const used = purposes.filter(isDefault);
  // The status must never claim more than was tested: an untested model is "not tested", not usable.
  const status: { label: string; tone: Tone } = !admin
    ? { label: t(model.enabled ? 'status.enabled' : 'status.disabled'), tone: model.enabled ? 'ok' : 'neutral' }
    : !model.enabled
      ? { label: t('status.disabled'), tone: 'neutral' }
      : !model.tested_at
        ? { label: t('status.untested'), tone: 'warn' }
        : model.test_ok
          ? { label: t('status.ok'), tone: 'ok' }
          : { label: t('status.failed'), tone: 'bad' };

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
          {t(`provider.${model.provider}`)}
          <span className="text-dim"> · </span>
          <span className="font-mono text-xs">{hostOf(model.base_url ?? '') ?? t('card.officialAddress')}</span>
        </span>
      )}
      {admin && <span className="break-all text-xs text-dim">{t('card.modelId')} <span className="font-mono">{model.model}</span></span>}
      <span className="min-h-4 text-xs text-dim">{used.length > 0 && t('card.defaultFor', { purposes: used.map(purpose => t(`purpose.${purpose}`)).join(t('card.purposeJoin')) })}</span>
      {admin && model.tested_at && !model.test_ok && (
        <p className="break-words text-xs text-bad">
          {model.test_reason ? t(`testReasons.${model.test_reason.code}`, { ...model.test_reason.params, context: model.test_reason.params?.detail ? 'detail' : undefined, defaultValue: model.test_detail }) : (model.test_detail || t('card.connectionFailed'))}
          <span className="text-dim">{t('card.failedAt', { time: stamp(model.tested_at) })}</span>
        </p>
      )}
      {admin && model.tested_at && model.test_ok && <p className="text-xs text-dim">{t('card.passedAt', { time: stamp(model.tested_at) })}</p>}
      <div role="status" className="text-xs text-muted">
        {test.isPending && t('card.testing')}
        {test.isError && <span className="text-bad">{t('card.testFailed', { reason: test.error.message })}</span>}
      </div>
      {admin && (
        <div className="mt-1 flex flex-wrap gap-1.5">
          <Button size="sm" disabled={test.isPending} onClick={() => test.mutate()}>{test.isPending ? t('card.testingShort') : t('card.test')}</Button>
          <Button size="sm" onClick={onEdit}>{t('card.edit')}</Button>
          {/* The occasional actions sit in a menu, so the card keeps one row of buttons in every language. */}
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button size="sm" aria-label={t('card.more')} className="ml-auto px-1.5"><Ellipsis size={15} aria-hidden /></Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent>
              {purposes.map(purpose => (
                <DropdownMenuItem key={purpose} disabled={setDefaults.isPending || (!model.enabled && !isDefault(purpose))} onSelect={() => toggleDefault(purpose)}>
                  {t(isDefault(purpose) ? 'card.clearDefault' : 'card.setDefault', { purpose: t(`purpose.${purpose}`) })}
                </DropdownMenuItem>
              ))}
              <DropdownMenuSeparator />
              <DropdownMenuItem tone="danger" onSelect={() => setConfirming(true)}>{t('card.delete')}</DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
      )}
      {setDefaults.isError && <p role="alert" className="text-xs text-bad">{setDefaults.error.message}</p>}
      <Dialog open={confirming} onOpenChange={setConfirming}>
        <DialogContent title={t('deleteDialog.title', { name: model.name })} description={t('deleteDialog.body')} size="sm">
          {remove.isError && <p role="alert" className="m-0 text-xs text-bad">{remove.error.message}</p>}
          <DialogFooter>
            <DialogClose asChild><Button>{t('deleteDialog.cancel')}</Button></DialogClose>
            <Button variant="danger" disabled={remove.isPending} onClick={() => remove.mutate()}>{t('deleteDialog.confirm')}</Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>
    </article>
  );
}

/** Settings → models: the language models the assistant and automatic investigations use. */
export function ModelsSection() {
  const { t } = useTranslation('llm');
  const me = useMe();
  const models = useModels();
  const [editing, setEditing] = useState<Model | 'new' | null>(null);
  const admin = me.data?.role === 'admin';

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <div className="flex min-w-0 flex-[1_1_320px] items-center gap-0.5">
          <h2 className="text-base font-semibold leading-6">{t('title')}</h2>
          {me.data && !admin && <InfoTip>{t('adminOnlyTip')}</InfoTip>}
        </div>
        {admin && models.data && models.data.total > 0 && <Button variant="primary" onClick={() => setEditing('new')}>{t('addModel')}</Button>}
      </div>
      {models.isPending && (
        <div role="status" aria-label={t('loading', { ns: 'common' })} className="grid gap-3 [grid-template-columns:repeat(auto-fill,minmax(280px,1fr))]">
          <div className="ui-skeleton h-28 rounded-[10px]" />
          <div className="ui-skeleton h-28 rounded-[10px]" />
        </div>
      )}
      {models.isError && <EmptyState tone="bad" title={t('loadFailed', { reason: models.error.message })} action={<Button onClick={() => void models.refetch()}>{t('retry')}</Button>} />}
      {models.data && models.data.total === 0 && (
        <div className="rounded-[10px] border border-line bg-panel">
          <EmptyState
            title={admin ? t('empty') : t('emptyViewer')}
            action={admin ? <Button variant="primary" onClick={() => setEditing('new')}>{t('addModel')}</Button> : undefined}
          />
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
