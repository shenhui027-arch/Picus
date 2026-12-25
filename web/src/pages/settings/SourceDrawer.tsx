import { ArrowRight, CheckCircle2, Radar, RotateCcw, XCircle } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { formatRecent } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import {
  Badge, Button, ConfirmDialog, Drawer, Field, IconButton, InfoTip, Input, Segmented, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Spinner, toast, useKept,
} from '../../ui';
import {
  authTypes, isLogStoreKind, logStoreAuthTypes, mergeInferredFields, savedDraft, useGrafanaCatalog, useInspectSource, usePreviewReset, usePreviewSource, useResetSource, useSaveSource, useTestSource, viaGrafanaKinds, type AuthType, type Draft, type LogFieldMapping, type Source, type SourceKind, type UnboundSource,
} from './api';
import { LogStoreFields, LogStoreProbeCard } from './LogStoreFields';
import { FormError, probeText, useOpenCount } from './parts';
import { SourceInspectCard } from './SourceInspectCard';

/** Editing one data source in a side drawer; `source` null closes it. */
export function SourceDrawer({ source, rebind, onClose, onUnbound }: {
  source: Source | null; rebind: boolean; onClose: () => void; onUnbound: (items: UnboundSource[]) => void;
}) {
  const { t } = useTranslation('datasources');
  const timezone = useTimezone();
  const kept = useKept(source);
  const reset = useResetSource();
  const resetPreview = usePreviewReset();
  const [confirming, setConfirming] = useState(false);
  const [resetItems, setResetItems] = useState<UnboundSource[]>([]);
  const opened = useOpenCount(!!source);

  // Resetting Grafana drops the sources picked from its catalog as well: the server says which before
  // the question is asked, and the reset names the set that was confirmed, so a changed set is asked about again.
  const previewReset = (then?: (items: UnboundSource[]) => void) =>
    resetPreview.mutate(kept!.kind, {
      onSuccess: ({ items }) => { setResetItems(items); then?.(items); },
      onSettled: () => setConfirming(true),
    });
  const askReset = () => {
    reset.reset();
    setResetItems([]);
    if (kept!.kind === 'grafana') previewReset();
    else setConfirming(true);
  };
  const restore = (items: UnboundSource[]) =>
    reset.mutate({ kind: kept!.kind, confirmed: kept!.kind === 'grafana' ? items.map(item => item.confirm_token) : undefined }, {
      onSuccess: saved => {
        setConfirming(false);
        toast({ title: t('reset.done', { name: kept!.name }), tone: 'ok' });
        if (saved.unbound?.length) onUnbound(saved.unbound);
        onClose();
      },
      onError: error => {
        if (error instanceof ApiError && error.code === 'datasources.unbind_changed') previewReset(next => { if (!next.length) restore(next); });
      },
    });
  const closeReset = (open: boolean) => {
    if (open || reset.isPending || resetPreview.isPending) return;
    setConfirming(false);
    reset.reset();
    resetPreview.reset();
  };

  return (
    <Drawer
      open={!!source}
      onClose={onClose}
      width="w-[min(500px,100vw)]"
      title={kept ? t('drawer.title', { name: kept.name }) : ''}
      meta={kept && (
        <span className="flex items-center gap-2 text-xs text-dim">
          <Badge tone={kept.origin === 'saved' ? 'accent' : 'neutral'}>{t(`origin.${kept.origin}`)}</Badge>
          {kept.origin === 'saved' && kept.updated_at && t('origin.savedBy', { who: kept.updated_by || '—', when: formatRecent(kept.updated_at, timezone) })}
        </span>
      )}
      actions={kept?.origin === 'saved' && (
        <IconButton label={t('reset.action')} disabled={resetPreview.isPending} onClick={askReset} className="size-8 rounded-lg">
          {resetPreview.isPending && !confirming ? <Spinner /> : <RotateCcw size={15} aria-hidden />}
        </IconButton>
      )}
    >
      {kept && <SourceForm key={`${kept.kind}-${opened}`} source={kept} rebind={rebind} onDone={onClose} onUnbound={onUnbound} />}
      <ConfirmDialog
        open={confirming}
        onOpenChange={closeReset}
        title={t('reset.title', { name: kept?.name ?? '' })}
        confirm={t(resetItems.length ? 'reset.confirmUnbind' : 'reset.confirm')}
        pending={reset.isPending || resetPreview.isPending}
        disabled={!!resetPreview.error}
        error={resetPreview.error?.message ?? reset.error?.message}
        onConfirm={() => restore(resetItems)}
      >
        {t('reset.body')}
        {resetItems.length > 0 && <span className="mt-2 block">{t('reset.unbinds', { count: resetItems.length })}</span>}
        <UnbindList items={resetItems} />
      </ConfirmDialog>
    </Drawer>
  );
}

/** Which field an error code belongs to; the rest go under the form. */
const fieldOf: Record<string, keyof Draft> = {
  'datasources.invalid_url': 'url',
  'datasources.url_required': 'url',
  'datasources.username_required': 'username',
  'datasources.secret_required': 'secret',
  'datasources.secret_unreadable': 'secret',
  'datasources.grafana_unknown_source': 'grafana_uid',
  'datasources.invalid_grafana_uid': 'grafana_uid',
  'datasources.grafana_not_configured': 'grafana_uid',
  'datasources.grafana_auth': 'grafana_uid',
  'datasources.grafana_unreachable': 'grafana_uid',
  'datasources.invalid_environment': 'environment',
  'datasources.invalid_index': 'indices',
  'datasources.indices_required': 'indices',
  'datasources.too_many_indices': 'indices',
  'datasources.invalid_field': 'fields',
};

function SourceForm({ source, rebind, onDone, onUnbound }: {
  source: Source; rebind: boolean; onDone: () => void; onUnbound: (items: UnboundSource[]) => void;
}) {
  const { t } = useTranslation(['datasources', 'home']);
  const save = useSaveSource();
  const preview = usePreviewSource();
  const [confirmation, setConfirmation] = useState<{ draft: Draft; items: UnboundSource[] } | null>(null);
  const busy = save.isPending || preview.isPending;
  const test = useTestSource();
  const inspect = useInspectSource();
  const [draft, setDraft] = useState<Draft>(savedDraft(source));
  const [expandFieldsSignal, setExpandFieldsSignal] = useState(0);
  const canUseGrafana = viaGrafanaKinds.includes(source.kind);
  const [via, setVia] = useState<'direct' | 'grafana'>(source.grafana_uid || rebind ? 'grafana' : 'direct');
  const viaGrafana = canUseGrafana && via === 'grafana';
  const catalog = useGrafanaCatalog(viaGrafana);
  // A saved choice that Grafana no longer lists cannot be tested or saved: it is picked again.
  const picked = !!catalog.data?.items.some(entry => entry.kind === source.kind && entry.uid === draft.grafana_uid);
  // The saved secret is kept only while the kind of sign-in and the origin stay the same: it was entered for that scheme and host.
  const origin = originOf(draft.url);
  const keepsSecret = source.has_secret && !source.secret_unreadable && draft.auth_type === source.auth_type && origin !== null && origin === originOf(source.url);

  const change = (patch: Partial<Draft>) => {
    setDraft(current => ({ ...current, ...patch }));
    test.reset();
    if ('url' in patch || 'auth_type' in patch || 'username' in patch || 'secret' in patch || 'grafana_uid' in patch || 'indices' in patch) {
      inspect.reset();
    }
    save.reset();
    preview.reset();
  };
  const applyInferredFields = (inferred: Partial<LogFieldMapping>) => {
    setDraft(current => ({ ...current, fields: mergeInferredFields(current.fields, inferred) }));
    setExpandFieldsSignal(count => count + 1);
    save.reset();
    toast({ title: t('inspect.fieldsApplied'), tone: 'ok' });
  };
  // Saving an empty direct address disables monitoring and clears credentials.
  const sent = (): Draft => (viaGrafana
    ? { ...unset, grafana_uid: draft.grafana_uid }
    : draft.url.trim() ? { ...trimmed(draft), grafana_uid: '' } : unset);
  // Replacing Grafana drops the sources picked from its catalog: the server says which first, and
  // the save names the set that was confirmed, so a set that changed meanwhile is asked about again.
  const persist = (draft: Draft, confirmed?: string[]) => {
    save.mutate({ kind: source.kind, ...draft, confirmed }, {
      onSuccess: saved => {
        setConfirmation(null);
        toast({ title: t('saved', { name: saved.name }), tone: 'ok' });
        if (saved.unbound?.length) onUnbound(saved.unbound);
        onDone();
      },
      onError: error => {
        if (error instanceof ApiError && error.code === 'datasources.unbind_changed') ask(draft);
      },
    });
  };
  const ask = (draft: Draft) => {
    preview.mutate({ kind: source.kind, ...draft }, {
      onSuccess: ({ items }) => {
        if (items.length) setConfirmation({ draft, items });
        else persist(draft, []);
      },
    });
  };

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (busy) return;
    const draft = sent();
    save.reset();
    if (source.kind === 'grafana') ask(draft);
    else persist(draft);
  };

  const error = save.error ?? preview.error ?? test.error ?? inspect.error;
  // The server checks the address before the browser address, so with a well-formed address the browser address is the bad one.
  const errorField = error instanceof ApiError && error.code
    ? (error.code === 'datasources.invalid_url' && source.kind === 'grafana' && wellFormed(draft.url) ? 'public_url' : fieldOf[error.code])
    : undefined;
  const fieldError = (field: keyof Draft) => (errorField === field ? error?.message : undefined);

  return (
    <form onSubmit={submit} autoComplete="off" className="flex h-full flex-col">
      <fieldset disabled={busy} className="flex min-w-0 flex-1 flex-col gap-4 px-5 py-4">
        {canUseGrafana && (
          <div>
            <Segmented<'direct' | 'grafana'>
              value={via}
              onChange={value => { setVia(value); test.reset(); inspect.reset(); save.reset(); }}
              label={t('via.label')}
              options={[{ value: 'direct', label: t('via.direct') }, { value: 'grafana', label: t('via.grafana') }]}
            />
          </div>
        )}
        {viaGrafana
          ? <GrafanaPicker key="grafana" kind={source.kind} catalog={catalog} value={draft.grafana_uid} onChange={uid => change({ grafana_uid: uid })} error={fieldError('grafana_uid')} />
          : <DirectFields key="direct" source={source} draft={draft} change={change} keepsSecret={keepsSecret} fieldError={fieldError} expandFieldsSignal={expandFieldsSignal} />}
        <div className="flex min-h-5 flex-col gap-3" role="status">
          {test.data && (
            isLogStoreKind(source.kind) ? (
              <LogStoreProbeCard key={test.submittedAt} result={test.data} />
            ) : (
              <p key={test.submittedAt} className={`ui-reveal flex items-start gap-1.5 text-[13px] leading-5 ${test.data.status === 'ok' ? 'text-ok' : 'text-bad-text'}`}>
                {test.data.status === 'ok' ? <CheckCircle2 size={15} aria-hidden className="mt-0.5 shrink-0" /> : <XCircle size={15} aria-hidden className="mt-0.5 shrink-0 text-bad" />}
                <span className="break-words">{probeText(t, test.data)}</span>
              </p>
            )
          )}
          {inspect.data && (
            <SourceInspectCard
              key={inspect.submittedAt}
              result={inspect.data}
              onApplyFields={isLogStoreKind(source.kind) ? applyInferredFields : undefined}
            />
          )}
        </div>
        <FormError message={errorField ? undefined : error?.message} />
      </fieldset>
      <footer className="sticky bottom-0 flex shrink-0 flex-wrap items-center gap-2 border-t border-panel-2 bg-panel px-5 py-3">
        <Button disabled={test.isPending || (viaGrafana ? !picked : !draft.url.trim())} onClick={() => test.mutate({ kind: source.kind, ...sent() })}>
          {test.isPending && <Spinner />}
          {test.isPending ? t('test.running') : t('test.draft')}
        </Button>
        <Button
          variant="secondary"
          disabled={inspect.isPending || (viaGrafana ? !picked : !draft.url.trim())}
          onClick={() => inspect.mutate({ kind: source.kind, ...sent() })}
        >
          {inspect.isPending ? <Spinner /> : <Radar size={14} aria-hidden />}
          {inspect.isPending ? t('inspect.running') : t('inspect.run')}
        </Button>
        <span className="flex-1" />
        <Button onClick={onDone}>{t('form.cancel')}</Button>
        <Button type="submit" variant="primary" disabled={busy || (viaGrafana && !picked)}>
          {busy && <Spinner />}
          {t(!viaGrafana && !draft.url.trim() ? 'form.disable' : 'form.save')}
        </Button>
      </footer>
      <ConfirmDialog
        open={confirmation !== null}
        onOpenChange={open => {
          if (open || busy) return;
          // Cancelling drops what the dialog was about, the refusal of a changed set included, so the form starts clean.
          setConfirmation(null);
          save.reset();
          preview.reset();
        }}
        tone="primary"
        title={t('unbind.title', { count: confirmation?.items.length ?? 0 })}
        confirm={t('unbind.confirm')}
        pending={busy}
        // A preview that failed after the set changed leaves nothing confirmed to save.
        disabled={!!preview.error}
        error={preview.error?.message ?? save.error?.message}
        onConfirm={() => { if (confirmation) persist(confirmation.draft, confirmation.items.map(item => item.confirm_token)); }}
      >
        <UnbindList items={confirmation?.items ?? []} />
      </ConfirmDialog>
    </form>
  );
}

/** The sources a Grafana change unbinds, each with the address it falls back to; shown in the confirmation before saving or resetting. */
export function UnbindList({ items }: { items: readonly UnboundSource[] }) {
  const { t } = useTranslation('datasources');
  return items.map(item => (
    <span key={item.kind} className="mt-1.5 flex min-w-0 items-center gap-1.5 first:mt-2">
      <span className="shrink-0 font-medium text-fg">{item.name}</span>
      {item.grafana_name && <span className="min-w-0 truncate">{item.grafana_name}</span>}
      <ArrowRight size={13} aria-label={t('unbind.fallsBackTo')} className="shrink-0 text-dim" />
      {item.fallback_url
        ? <span className="min-w-0 truncate font-mono text-[12px] text-fg">{item.fallback_url}</span>
        : <span className="shrink-0">{t('unbind.noFallback')}</span>}
    </span>
  ));
}

/** The Grafana data sources of this kind, to pick the one Picus goes through. */
function GrafanaPicker({ kind, catalog, value, onChange, error }: {
  kind: SourceKind; catalog: ReturnType<typeof useGrafanaCatalog>; value: string; onChange: (uid: string) => void; error?: string;
}) {
  const { t } = useTranslation('datasources');
  const entries = catalog.data?.items.filter(entry => entry.kind === kind) ?? [];
  // A saved choice that Grafana no longer lists shows the placeholder, so it is picked again.
  const known = entries.some(entry => entry.uid === value);
  return (
    <div className="ui-reveal">
    <Field label={t('via.source')} error={error ?? (catalog.isError && (
      <span className="inline-flex flex-wrap items-center gap-2">
        {catalog.error.message}
        <Button size="sm" variant="ghost" disabled={catalog.isFetching} onClick={() => void catalog.refetch()}>{t('retry')}</Button>
      </span>
    ))}>
      {control => (
        <Select value={known ? value : ''} onValueChange={onChange} disabled={entries.length === 0}>
          <SelectTrigger {...control} data-autofocus>
            {catalog.isPending
              ? <span className="inline-flex items-center gap-2 text-dim"><Spinner />{t('via.loading')}</span>
              : <SelectValue placeholder={catalog.data && !entries.length ? t('via.none') : t('via.pick')} />}
          </SelectTrigger>
          <SelectContent>
            {entries.map(entry => (
              <SelectItem key={entry.uid} value={entry.uid}>
                <span className="flex items-center gap-2">{entry.name}<span className="font-mono text-xs text-dim">{entry.type}</span></span>
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
      )}
    </Field>
    </div>
  );
}

function DirectFields({ source, draft, change, keepsSecret, fieldError, expandFieldsSignal }: {
  source: Source; draft: Draft; change: (patch: Partial<Draft>) => void; keepsSecret: boolean; fieldError: (field: keyof Draft) => string | undefined; expandFieldsSignal: number;
}) {
  const { t } = useTranslation('datasources');
  const logStore = isLogStoreKind(source.kind);
  const availableAuthTypes = logStore ? logStoreAuthTypes : authTypes;
  return (
    <div className="ui-reveal flex flex-col gap-4">
        <Field label={t('form.url')} error={fieldError('url')}>
          {control => (
            <Input {...control} data-autofocus value={draft.url} onChange={e => change({ url: e.target.value })} placeholder="http://host:port" spellCheck={false} className="font-mono" />
          )}
        </Field>
        {!draft.url.trim() && <p role="status" className="text-[13px] text-muted">{t('form.disableTip')}</p>}
        {source.kind === 'grafana' && (
          <Field label={<span className="inline-flex items-center gap-1">{t('form.publicUrl')}<InfoTip side="right">{t('form.publicUrlTip')}</InfoTip></span>} error={fieldError('public_url')}>
            {control => <Input {...control} value={draft.public_url} onChange={e => change({ public_url: e.target.value })} placeholder="https://grafana.example.com" spellCheck={false} className="font-mono" />}
          </Field>
        )}
        <Field label={t('form.auth')}>
          {control => (
            <Select value={draft.auth_type} onValueChange={value => change({ auth_type: value as AuthType, secret: '' })}>
              <SelectTrigger {...control}><SelectValue /></SelectTrigger>
              <SelectContent>{availableAuthTypes.map(type => <SelectItem key={type} value={type}>{t(`auth.${type}`)}</SelectItem>)}</SelectContent>
            </Select>
          )}
        </Field>
        {draft.auth_type !== 'none' && (
          <div key={draft.auth_type} className="ui-reveal flex flex-col gap-4 rounded-lg border border-panel-2 bg-bg/40 p-3">
            {draft.auth_type === 'basic' && (
              <Field label={t('form.username')} error={fieldError('username')}>
                {control => <Input {...control} value={draft.username} onChange={e => change({ username: e.target.value })} autoComplete="off" spellCheck={false} />}
              </Field>
            )}
            <Field
              label={draft.auth_type === 'basic' ? t('form.password') : draft.auth_type === 'api_key' ? t('form.apiKey') : t('form.token')}
              hint={draft.auth_type === 'api_key' ? t('form.apiKeyHint') : undefined}
              error={fieldError('secret')}
            >
              {control => (
                <Input
                  {...control} type="password" autoComplete="new-password" value={draft.secret} onChange={e => change({ secret: e.target.value })}
                  placeholder={keepsSecret ? t('form.secretKept') : ''} spellCheck={false} className="font-mono"
                />
              )}
            </Field>
          </div>
        )}
        {logStore && draft.url.trim() !== '' && (
          <LogStoreFields draft={draft} change={change} fieldError={fieldError} expandFieldsSignal={expandFieldsSignal} />
        )}
    </div>
  );
}

/** The scheme and host as written, default port included, the way the server compares them; null when there is none. */
function originOf(address: string): string | null {
  const match = /^([a-z][a-z\d+.-]*):\/\/(?:[^@/?#]*@)?([^/?#]*)/i.exec(address.trim());
  return match ? `${match[1]}://${match[2]}`.toLowerCase() : null;
}

/** Whether the server takes the address: http or https with a host, and no user, query or fragment. */
function wellFormed(address: string): boolean {
  const raw = address.trim();
  if (!URL.canParse(raw) || /[?#]/.test(raw)) return false;
  const url = new URL(raw);
  return (url.protocol === 'http:' || url.protocol === 'https:') && !!url.host && !url.username;
}

const unset: Draft = { url: '', public_url: '', auth_type: 'none', username: '', secret: '', grafana_uid: '' };
const trimmed = (draft: Draft): Draft => ({
  ...draft,
  url: draft.url.trim(),
  public_url: draft.public_url.trim(),
  username: draft.username.trim(),
  ...(draft.engine !== undefined ? { engine: draft.engine.trim() } : {}),
  ...(draft.environment !== undefined ? { environment: draft.environment.trim() } : {}),
  ...(draft.indices !== undefined ? { indices: draft.indices.map(item => item.trim()).filter(Boolean) } : {}),
  ...(draft.fields !== undefined
    ? {
        fields: {
          timestamp: draft.fields.timestamp.trim(),
          service: draft.fields.service.trim(),
          level: draft.fields.level.trim(),
          trace_id: draft.fields.trace_id.trim(),
          message: draft.fields.message.trim(),
          host: draft.fields.host.trim(),
          environment: draft.fields.environment.trim(),
        },
      }
    : {}),
});
