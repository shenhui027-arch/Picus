import { useQueryClient } from '@tanstack/react-query';
import { Gauge } from 'lucide-react';
import { AlertTriangle, Check, CheckCircle2, Download, KeyRound, MoreHorizontal, Plus, Trash2, XCircle } from 'lucide-react';
import { useEffect, useRef, useState, type FormEvent, type KeyboardEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { formatDateTime } from '../../lib/format';
import { formatTokens, fullTokens } from '../../lib/tokens';
import { useSystemInfo } from '../../lib/session';
import {
  Badge, Button, ConfirmDialog, DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger, Input, Monogram, Spinner, Switch, toast, Tooltip, useArrivals, useLeaving,
} from '../../ui';
import {
  providerInput, reasonText, useAddModels, useKnownModel, useDeleteModel, useDeleteProvider, useSetDefaults, useTestProvider, useUpdateModel, useUpdateProvider,
  type Capability, type Defaults, type Model, type Provider, type Purpose,
} from './api';
import { DiscoverDialog, EditModelDialog } from './dialogs';
import { CapabilitySelect, ContextWindowButton, ModelSpecFields, specFrom, specValues, type ModelSpec } from './parts';

/** The right pane: one provider's name and switch, how to reach it, and its models. */
export function ProviderDetail({ provider, defaults, onDeleted }: { provider: Provider; defaults: Defaults; onDeleted: () => void }) {
  return (
    <div className="ui-swap flex min-w-0 flex-col">
      <Header provider={provider} defaults={defaults} onDeleted={onDeleted} />
      <Connection provider={provider} />
      <Models provider={provider} defaults={defaults} />
    </div>
  );
}

function Header({ provider, defaults, onDeleted }: { provider: Provider; defaults: Defaults; onDeleted: () => void }) {
  const { t } = useTranslation('llm');
  const update = useUpdateProvider();
  const remove = useDeleteProvider();
  const [confirming, setConfirming] = useState(false);
  // A failed rename puts the saved name back by remounting the field.
  const [nameKey, setNameKey] = useState(0);
  const enabled = update.isPending ? update.variables.enabled : provider.enabled;
  const usedAsDefault = provider.models.some(m => m.id === defaults.chat || m.id === defaults.investigation);

  const save = (patch: Partial<Provider>) =>
    update.mutate(providerInput(provider, patch), {
      onError: error => { setNameKey(key => key + 1); toast({ title: error.message, tone: 'bad' }); },
    });

  return (
    <div className="flex items-center gap-3 border-b border-panel-2 px-5 py-3.5">
      <Monogram name={provider.name} size="lg" muted={!enabled} />
      <div className="flex min-w-0 flex-1 items-center gap-2">
        <NameField key={`${provider.name}-${nameKey}`} value={provider.name} onSave={name => save({ name })} />
        <span className="@max-xl:hidden"><Badge>{t(`kind.${provider.kind}`)}</Badge></span>
      </div>
      <label className="flex shrink-0 items-center gap-2 text-[13px] text-muted">
        {t('provider.enabled')}
        <Switch checked={enabled} onCheckedChange={value => save({ enabled: value })} />
      </label>
      <Tooltip content={t('provider.delete')}>
        <button
          type="button"
          aria-label={t('provider.delete')}
          onClick={() => setConfirming(true)}
          className="motion-fast grid size-8 shrink-0 place-items-center rounded-lg text-dim transition-colors hover:bg-bad-soft hover:text-bad-text"
        >
          <Trash2 size={15} aria-hidden />
        </button>
      </Tooltip>
      <ConfirmDialog
        open={confirming}
        onOpenChange={setConfirming}
        title={t('delete.providerTitle', { name: provider.name })}
        confirm={t('delete.confirm')}
        pending={remove.isPending}
        onConfirm={() =>
          remove.mutate(provider.id, {
            onSuccess: () => {
              setConfirming(false);
              toast({ title: t('delete.deleted', { name: provider.name }), tone: 'ok' });
              onDeleted();
            },
            onError: error => toast({ title: error.message, tone: 'bad' }),
          })
        }
      >
        {provider.models.length > 0 || usedAsDefault ? t('delete.providerBody', { count: provider.models.length }) : null}
      </ConfirmDialog>
    </div>
  );
}

/** The name reads as a title and becomes a field on focus; Enter or leaving it saves, Esc puts it back. */
function NameField({ value, onSave }: { value: string; onSave: (name: string) => void }) {
  const { t } = useTranslation('llm');
  const [draft, setDraft] = useState(value);
  const commit = () => {
    const name = draft.trim();
    if (name && name !== value) onSave(name);
    else setDraft(value);
  };
  const onKeyDown = (event: KeyboardEvent<HTMLInputElement>) => {
    if (event.key === 'Enter') event.currentTarget.blur();
    if (event.key === 'Escape') { setDraft(value); requestAnimationFrame(() => (event.target as HTMLInputElement).blur()); }
  };
  // The field is as wide as its text: an invisible copy of the text sizes the grid cell the input fills.
  return (
    <span className="-ml-1.5 inline-grid min-w-0 text-[15px] font-semibold">
      <span aria-hidden className="invisible col-start-1 row-start-1 truncate whitespace-pre border border-transparent px-1.5">{draft || ' '}</span>
      <input
        aria-label={t('provider.name')}
        value={draft}
        maxLength={100}
        onChange={e => setDraft(e.target.value)}
        onBlur={commit}
        onKeyDown={onKeyDown}
        className="motion-fast col-start-1 row-start-1 h-8 w-full min-w-[4ch] truncate rounded-md border border-transparent bg-transparent px-1.5 text-fg transition-colors hover:border-line-strong focus:border-accent-fg focus:bg-bg focus-visible:outline-none"
      />
    </span>
  );
}

function Connection({ provider }: { provider: Provider }) {
  const { t } = useTranslation('llm');
  const update = useUpdateProvider();
  const [baseUrl, setBaseUrl] = useState(provider.base_url);
  const [editingKey, setEditingKey] = useState(false);
  const [apiKey, setApiKey] = useState('');
  const [justSaved, setJustSaved] = useState(false);
  const keyInput = useRef<HTMLInputElement>(null);

  const urlChanged = baseUrl.trim() !== provider.base_url;
  const dirty = urlChanged || (editingKey && apiKey.trim() !== '');
  const clearsKey = urlChanged && provider.has_key && apiKey.trim() === '';

  useEffect(() => {
    if (!justSaved) return;
    const timer = setTimeout(() => setJustSaved(false), 1800);
    return () => clearTimeout(timer);
  }, [justSaved]);

  const reset = () => { setBaseUrl(provider.base_url); setApiKey(''); setEditingKey(false); update.reset(); };
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!dirty) return;
    update.mutate(providerInput(provider, { base_url: baseUrl.trim(), api_key: apiKey.trim() }), {
      onSuccess: saved => { setBaseUrl(saved.base_url); setApiKey(''); setEditingKey(false); setJustSaved(true); },
    });
  };

  return (
    <form onSubmit={submit} autoComplete="off" className="flex flex-col gap-3 border-b border-panel-2 px-5 py-4">
      <h3 className="text-xs font-semibold text-dim">{t('connection.title')}</h3>
      <div className="grid grid-cols-[88px_minmax(0,1fr)] items-center gap-x-4 gap-y-3">
        <label htmlFor="provider-url" className="text-[13px] text-muted">{t('connection.baseUrl')}</label>
        <Input
          id="provider-url"
          value={baseUrl}
          onChange={e => setBaseUrl(e.target.value)}
          placeholder={provider.kind === 'anthropic' ? t('connection.officialUrl') : 'http://host:port/v1'}
          spellCheck={false}
          className="font-mono"
        />

        <span id="provider-key-label" className="text-[13px] text-muted">{t('connection.apiKey')}</span>
        <div className="flex min-h-8 min-w-0 items-center gap-2">
          {editingKey ? (
            <div key="edit" className="ui-reveal flex min-w-0 flex-1 items-center gap-2">
              <Input
                ref={keyInput}
                type="password"
                autoComplete="off"
                aria-labelledby="provider-key-label"
                value={apiKey}
                onChange={e => setApiKey(e.target.value)}
                onKeyDown={e => { if (e.key === 'Escape') { e.stopPropagation(); setApiKey(''); setEditingKey(false); } }}
                placeholder={t('connection.keyPlaceholder')}
                spellCheck={false}
                className="font-mono"
                autoFocus
              />
              <Button size="sm" variant="ghost" onClick={() => { setApiKey(''); setEditingKey(false); }}>{t('connection.cancel')}</Button>
            </div>
          ) : (
            <div key="state" className="flex min-w-0 items-center gap-2">
              <span className={`inline-flex items-center gap-1.5 text-[13px] ${provider.has_key && !clearsKey ? 'text-fg' : 'text-dim'}`}>
                <KeyRound size={14} aria-hidden className={provider.has_key && !clearsKey ? 'text-ok' : 'text-dim'} />
                {provider.has_key && !clearsKey ? t('connection.keySaved') : t('connection.keyNone')}
              </span>
              <Button size="sm" variant="ghost" onClick={() => setEditingKey(true)}>{provider.has_key ? t('connection.replace') : t('connection.set')}</Button>
            </div>
          )}
        </div>
        {clearsKey && (
          <p role="status" className="ui-reveal col-start-2 -mt-1.5 flex items-center gap-1.5 text-xs text-warn">
            <AlertTriangle size={13} aria-hidden className="shrink-0" />
            {t('connection.urlClearsKey')}
          </p>
        )}
      </div>

      <div className="flex min-h-[34px] flex-wrap items-center gap-x-3 gap-y-2 pl-[104px] max-sm:pl-0">
        <TestButton provider={provider} disabled={dirty} />
        <span className="ml-auto flex items-center gap-2">
          {dirty ? (
            <span className="ui-reveal flex items-center gap-2">
              <Button size="sm" variant="ghost" onClick={reset}>{t('connection.cancel')}</Button>
              <Button size="sm" type="submit" variant="primary" disabled={update.isPending}>
                {update.isPending && <Spinner size={13} />}
                {t('connection.save')}
              </Button>
            </span>
          ) : justSaved ? (
            <span role="status" className="ui-reveal flex items-center gap-1 text-[13px] text-ok"><Check size={14} aria-hidden />{t('connection.saved')}</span>
          ) : null}
        </span>
      </div>
      {update.isError && <p role="alert" className="ui-reveal pl-[104px] text-[13px] text-bad max-sm:pl-0">{update.error.message}</p>}
    </form>
  );
}

/** The test button with its result beside it: a tick and the time it took, or the reason in one line that opens on click. */
function TestButton({ provider, disabled }: { provider: Provider; disabled: boolean }) {
  const { t } = useTranslation('llm');
  const test = useTestProvider();
  const system = useSystemInfo();
  const [elapsed, setElapsed] = useState<number | null>(null);
  const [expanded, setExpanded] = useState(false);

  const run = () => {
    const started = performance.now();
    setElapsed(null);
    setExpanded(false);
    test.mutate(provider.id, {
      onSuccess: () => setElapsed(Math.round(performance.now() - started)),
      onError: error => toast({ title: error.message, tone: 'bad' }),
    });
  };
  const when = provider.tested_at && system.data ? t('connection.testedAt', { time: formatDateTime(provider.tested_at, system.data.site.timezone, { dateStyle: 'short', timeStyle: 'short' }) }) : '';

  const button = (
    <Button size="sm" onClick={run} disabled={disabled || test.isPending}>
      {test.isPending && <Spinner size={13} />}
      {test.isPending ? t('connection.testing') : t('connection.test')}
    </Button>
  );

  return (
    <>
      {disabled ? <Tooltip content={t('connection.saveFirst')}><span tabIndex={0}>{button}</span></Tooltip> : button}
      {!test.isPending && provider.tested_at && (
        <span key={provider.tested_at} className="ui-reveal min-w-0 flex-1">
          {provider.test_ok ? (
            <Tooltip content={when}>
              <span tabIndex={0} className="inline-flex items-center gap-1.5 text-[13px] text-ok">
                <CheckCircle2 size={15} aria-hidden />
                {elapsed !== null ? t('connection.okIn', { ms: elapsed }) : t('connection.ok')}
              </span>
            </Tooltip>
          ) : (
            <button
              type="button"
              onClick={() => setExpanded(value => !value)}
              aria-expanded={expanded}
              title={when}
              className="flex w-full min-w-0 items-start gap-1.5 text-left text-[13px] leading-5 text-bad-text"
            >
              <XCircle size={15} aria-hidden className="mt-[3px] shrink-0 text-bad" />
              <span className={expanded ? 'break-words' : 'truncate'}>{reasonText(t, provider.test_reason, provider.test_detail)}</span>
            </button>
          )}
        </span>
      )}
    </>
  );
}

function Models({ provider, defaults }: { provider: Provider; defaults: Defaults }) {
  const { t } = useTranslation('llm');
  const [discovering, setDiscovering] = useState(false);
  const [adding, setAdding] = useState(false);
  const [editing, setEditing] = useState<Model | null>(null);
  const [deleting, setDeleting] = useState<Model | null>(null);
  const remove = useDeleteModel();
  const isNew = useArrivals(provider.models.map(m => m.id));
  const leaving = useLeaving();
  const models = provider.models.filter(m => !leaving.isHidden(m.id));

  const confirmDelete = () => {
    const model = deleting!;
    setDeleting(null);
    leaving.leave(model.id, () =>
      remove.mutate(model.id, { onError: error => { leaving.restore(model.id); toast({ title: error.message, tone: 'bad' }); } }));
  };

  return (
    <section className="flex flex-col gap-3 px-5 py-4">
      <div className="flex items-center gap-2">
        <h3 className="text-xs font-semibold text-dim">
          {t('models.title')}
          {models.length > 0 && <span className="ml-1.5 font-normal tabular-nums">{models.length}</span>}
        </h3>
        <span className="flex-1" />
        {models.length > 0 && <Button size="sm" onClick={() => setDiscovering(true)} className="ui-reveal">
          <Download size={14} aria-hidden />
          {t('models.discover')}
        </Button>}
        <Tooltip content={t('models.addManual')}>
          <Button size="sm" aria-label={t('models.addManual')} onClick={() => setAdding(true)} className="w-7 !px-0">
            <Plus size={15} aria-hidden />
          </Button>
        </Tooltip>
      </div>

      {adding && <ManualAdd provider={provider} onClose={() => setAdding(false)} />}

      {models.length === 0 && !adding ? (
        <div className="flex flex-col items-center gap-2.5 rounded-lg border border-dashed border-line-strong px-4 py-8 text-center">
          <p className="text-[13px] text-muted">{t('models.empty')}</p>
          <Button size="sm" variant="primary" onClick={() => setDiscovering(true)}>
            <Download size={14} aria-hidden />
            {t('models.discover')}
          </Button>
        </div>
      ) : models.length > 0 && (
        <ul className="flex flex-col overflow-hidden rounded-lg border border-line">
          {models.map(model => (
            <ModelRow
              key={model.id}
              model={model}
              provider={provider}
              defaults={defaults}
              arriving={isNew(model.id)}
              leaveProps={leaving.rowProps(model.id)}
              onEdit={() => setEditing(model)}
              onDelete={() => setDeleting(model)}
            />
          ))}
        </ul>
      )}

      <DiscoverDialog providerId={provider.id} open={discovering} onOpenChange={setDiscovering} />
      <EditModelDialog model={editing} onOpenChange={open => { if (!open) setEditing(null); }} />
      <ConfirmDialog
        open={deleting !== null}
        onOpenChange={open => { if (!open) setDeleting(null); }}
        title={t('delete.modelTitle', { name: deleting?.name ?? '' })}
        confirm={t('delete.confirm')}
        onConfirm={confirmDelete}
      >
        {deleting && (deleting.id === defaults.chat || deleting.id === defaults.investigation) ? t('delete.modelBody') : null}
      </ConfirmDialog>
    </section>
  );
}

function ManualAdd({ provider, onClose }: { provider: Provider; onClose: () => void }) {
  const providerId = provider.id;
  const { t } = useTranslation('llm');
  const add = useAddModels();
  const [model, setModel] = useState('');
  const [capability, setCapability] = useState<Capability>('chat');
  // The table is asked once typing pauses; what the admin set stays theirs.
  const [asked, setAsked] = useState('');
  useEffect(() => {
    const timer = setTimeout(() => setAsked(model.trim()), 300);
    return () => clearTimeout(timer);
  }, [model]);
  const lookup = useKnownModel(capability === 'chat' ? asked : '', provider);
  const [spec, setSpec] = useState<ModelSpec | null>(null);
  const shown = spec ?? specFrom({ context_window: lookup.data?.context_window ?? 0, max_output: lookup.data?.max_output ?? 0, reasoning: lookup.data?.reasoning ?? false });
  const values = specValues(shown);
  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!model.trim() || (capability === 'chat' && values === null)) return;
    // Values only when the admin set them or the table knew the model: otherwise the server looks
    // the name up itself rather than storing "unknown" over what it knows.
    const described = spec !== null || !!lookup.data?.described;
    const entry = capability === 'chat' && values && described ? { model: model.trim(), capability, ...values } : { model: model.trim(), capability };
    add.mutate({ providerId, models: [entry] }, { onSuccess: onClose });
  };
  return (
    <form onSubmit={submit} className="ui-reveal flex flex-col gap-1.5">
      <div className="flex items-center gap-2">
        <Input
          autoFocus
          value={model}
          onChange={e => { setModel(e.target.value); setSpec(null); add.reset(); }}
          onKeyDown={e => { if (e.key === 'Escape') onClose(); }}
          placeholder={t('models.manualPlaceholder')}
          aria-label={t('models.addManual')}
          spellCheck={false}
          maxLength={200}
          className="font-mono"
        />
        <CapabilitySelect value={capability} onChange={setCapability} label={t('capability.label')} className="!h-7" />
        <Button size="sm" type="submit" variant="primary" disabled={!model.trim() || (capability === 'chat' && values === null) || add.isPending}>
          {add.isPending && <Spinner size={13} />}
          {t('models.add')}
        </Button>
        <Button size="sm" variant="ghost" onClick={onClose}>{t('models.cancel')}</Button>
      </div>
      {capability === 'chat' && asked !== '' && lookup.data && (
        <div className="ui-reveal">
          <ModelSpecFields compact unknown={!lookup.data.described && spec === null} spec={shown} onChange={setSpec} />
        </div>
      )}
      {add.isError && <p role="alert" className="ui-reveal text-[13px] text-bad">{add.error.message}</p>}
    </form>
  );
}

function ModelRow({ model, provider, defaults, arriving, leaveProps, onEdit, onDelete }: {
  model: Model;
  provider: Provider;
  defaults: Defaults;
  arriving: boolean;
  leaveProps: { className?: string; onAnimationEnd?: () => void };
  onEdit: () => void;
  onDelete: () => void;
}) {
  const { t } = useTranslation('llm');
  const update = useUpdateModel();
  const setDefaults = useSetDefaults();
  const client = useQueryClient();
  const enabled = update.isPending && update.variables.enabled !== undefined ? update.variables.enabled : model.enabled;
  const isDefault = (purpose: Purpose) => defaults[purpose] === model.id;
  const usable = model.enabled && provider.enabled;

  const toggleDefault = (purpose: Purpose) => {
    const next = { ...defaults, [purpose]: isDefault(purpose) ? null : model.id };
    // Shown at once; the refetch after the request confirms it (or puts it back).
    client.setQueryData<{ items: Provider[]; defaults: Defaults }>(['llm', 'providers'], data => (data ? { ...data, defaults: next } : data));
    setDefaults.mutate(next, { onError: error => toast({ title: error.message, tone: 'bad' }) });
  };

  return (
    <li
      onAnimationEnd={leaveProps.onAnimationEnd}
      className={`group flex h-11 items-center gap-3 border-b border-line px-3 last:border-b-0 motion-fast transition-colors hover:bg-panel-2/40 ${arriving ? 'ui-reveal' : ''} ${leaveProps.className ?? ''}`}
    >
      <div className="flex min-w-0 flex-1 items-center gap-2">
        {/* On a phone the name keeps its room; the defaults are shown at the top of the page as well. */}
        <span className={`min-w-16 truncate font-mono text-[13px] ${enabled ? 'text-fg' : 'text-dim'}`} title={model.model}>{model.model}</span>
        {model.name !== model.model && <span className="truncate text-xs text-dim max-sm:hidden" title={model.name}>{model.name}</span>}
        <span className="contents max-sm:hidden">
          {isDefault('chat') && <Badge tone="accent">{t('models.defaultChat')}</Badge>}
          {isDefault('investigation') && <Badge tone="accent">{t('models.defaultInvestigation')}</Badge>}
        </span>
        {model.capability !== 'chat' && <Badge tone="info">{t(`capability.${model.capability}`)}</Badge>}
      </div>
      {model.reasoning && (
        <Tooltip content={t('models.reasoning')}>
          <span tabIndex={0} className="shrink-0 text-dim"><Gauge size={14} aria-label={t('models.reasoning')} /></span>
        </Tooltip>
      )}
      {model.capability === 'chat' ? (
        <ContextWindowButton
          value={model.context_window}
          saving={update.isPending && update.variables.context_window !== undefined}
          onSave={(tokens, done) => update.mutate({ id: model.id, context_window: tokens }, { onSuccess: done, onError: error => toast({ title: error.message, tone: 'bad' }) })}
        />
      ) : model.context_window > 0 && (
        <Tooltip content={t('models.context', { tokens: fullTokens(model.context_window) })}>
          <span tabIndex={0} className="w-12 shrink-0 text-right text-xs tabular-nums text-dim">{formatTokens(model.context_window)}</span>
        </Tooltip>
      )}
      <Switch
        aria-label={t('models.toggle', { name: model.name })}
        checked={enabled}
        onCheckedChange={value => update.mutate({ id: model.id, enabled: value }, { onError: error => toast({ title: error.message, tone: 'bad' }) })}
      />
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <button type="button" aria-label={t('models.more')} className="motion-fast -mr-1 grid size-7 shrink-0 place-items-center rounded-md text-dim transition-colors hover:bg-panel-2 hover:text-fg data-[state=open]:bg-panel-2 data-[state=open]:text-fg">
            <MoreHorizontal size={16} aria-hidden />
          </button>
        </DropdownMenuTrigger>
        <DropdownMenuContent>
          {model.capability === 'chat' && (
            <>
              <DropdownMenuItem disabled={!usable && !isDefault('chat')} onSelect={() => toggleDefault('chat')}>
                {isDefault('chat') ? t('models.unsetChat') : t('models.setChat')}
              </DropdownMenuItem>
              <DropdownMenuItem disabled={!usable && !isDefault('investigation')} onSelect={() => toggleDefault('investigation')}>
                {isDefault('investigation') ? t('models.unsetInvestigation') : t('models.setInvestigation')}
              </DropdownMenuItem>
              <DropdownMenuSeparator />
            </>
          )}
          <DropdownMenuItem onSelect={onEdit}>{t('models.edit')}</DropdownMenuItem>
          <DropdownMenuItem tone="danger" onSelect={onDelete}>{t('models.delete')}</DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
    </li>
  );
}
