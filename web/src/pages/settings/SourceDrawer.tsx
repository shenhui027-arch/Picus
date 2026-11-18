import { CheckCircle2, RotateCcw, XCircle } from 'lucide-react';
import { useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { formatRecent } from '../../lib/format';
import { useSystemInfo } from '../../lib/session';
import {
  Badge, Button, ConfirmDialog, Drawer, Field, IconButton, InfoTip, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Spinner, toast, ToggleChips, useKept,
} from '../../ui';
import {
  authTypes, savedDraft, useGrafanaCatalog, useResetSource, useSaveSource, useTestSource, viaGrafanaKinds, type AuthType, type Draft, type Source, type SourceKind,
} from './api';
import { FormError, probeText, useOpenCount } from './parts';

/** Editing one data source in a side drawer; `source` null closes it. */
export function SourceDrawer({ source, onClose }: { source: Source | null; onClose: () => void }) {
  const { t } = useTranslation('datasources');
  const system = useSystemInfo();
  const kept = useKept(source);
  const reset = useResetSource();
  const [confirming, setConfirming] = useState(false);
  const opened = useOpenCount(!!source);

  const restore = () =>
    reset.mutate(kept!.kind, {
      onSuccess: () => { setConfirming(false); toast({ title: t('reset.done', { name: kept!.name }), tone: 'ok' }); onClose(); },
      onError: error => toast({ title: error.message, tone: 'bad' }),
    });

  return (
    <Drawer
      open={!!source}
      onClose={onClose}
      width="w-[min(500px,100vw)]"
      title={kept ? t('drawer.title', { name: kept.name }) : ''}
      meta={kept && (
        <span className="flex items-center gap-2 text-xs text-dim">
          <Badge tone={kept.origin === 'saved' ? 'accent' : 'neutral'}>{t(`origin.${kept.origin}`)}</Badge>
          {kept.origin === 'saved' && kept.updated_at && t('origin.savedBy', { who: kept.updated_by || '—', when: formatRecent(kept.updated_at, system.data?.site.timezone) })}
        </span>
      )}
      actions={kept?.origin === 'saved' && (
        <IconButton label={t('reset.action')} onClick={() => setConfirming(true)} className="size-8 rounded-lg"><RotateCcw size={15} aria-hidden /></IconButton>
      )}
    >
      {kept && <SourceForm key={`${kept.kind}-${opened}`} source={kept} onDone={onClose} />}
      <ConfirmDialog
        open={confirming}
        onOpenChange={setConfirming}
        title={t('reset.title', { name: kept?.name ?? '' })}
        confirm={t('reset.confirm')}
        pending={reset.isPending}
        onConfirm={restore}
      >
        {t('reset.body')}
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
};

function SourceForm({ source, onDone }: { source: Source; onDone: () => void }) {
  const { t } = useTranslation(['datasources', 'home']);
  const save = useSaveSource();
  const test = useTestSource();
  const [draft, setDraft] = useState<Draft>(savedDraft(source));
  const canUseGrafana = viaGrafanaKinds.includes(source.kind);
  const [via, setVia] = useState<'direct' | 'grafana'>(source.grafana_uid ? 'grafana' : 'direct');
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
    save.reset();
  };
  // No address means not configured, so there is nothing to sign in to either.
  const sent = (): Draft => (viaGrafana
    ? { ...unset, grafana_uid: draft.grafana_uid }
    : draft.url.trim() ? { ...trimmed(draft), grafana_uid: '' } : unset);
  const submit = (event: FormEvent) => {
    event.preventDefault();
    save.mutate({ kind: source.kind, ...sent() }, {
      onSuccess: saved => { toast({ title: t('saved', { name: saved.name }), tone: 'ok' }); onDone(); },
    });
  };

  const error = save.error ?? test.error;
  // The server checks the address before the browser address, so with a well-formed address the browser address is the bad one.
  const errorField = error instanceof ApiError && error.code
    ? (error.code === 'datasources.invalid_url' && source.kind === 'grafana' && wellFormed(draft.url) ? 'public_url' : fieldOf[error.code])
    : undefined;
  const fieldError = (field: keyof Draft) => (errorField === field ? error?.message : undefined);

  return (
    <form onSubmit={submit} autoComplete="off" className="flex h-full flex-col">
      <div className="flex flex-1 flex-col gap-4 px-5 py-4">
        {canUseGrafana && (
          <ToggleChips
            single aria-label={t('via.label')} value={[via]}
            onChange={([value]) => { setVia(value); test.reset(); save.reset(); }}
            options={[{ value: 'direct', label: t('via.direct') }, { value: 'grafana', label: t('via.grafana') }]}
          />
        )}
        {viaGrafana
          ? <GrafanaPicker key="grafana" kind={source.kind} catalog={catalog} value={draft.grafana_uid} onChange={uid => change({ grafana_uid: uid })} error={fieldError('grafana_uid')} />
          : <DirectFields key="direct" source={source} draft={draft} change={change} keepsSecret={keepsSecret} fieldError={fieldError} />}
        <div className="min-h-5" role="status">
          {test.data && (
            <p key={test.submittedAt} className={`ui-reveal flex items-start gap-1.5 text-[13px] leading-5 ${test.data.status === 'ok' ? 'text-ok' : 'text-bad-text'}`}>
              {test.data.status === 'ok' ? <CheckCircle2 size={15} aria-hidden className="mt-0.5 shrink-0" /> : <XCircle size={15} aria-hidden className="mt-0.5 shrink-0 text-bad" />}
              <span className="break-words">{probeText(t, test.data)}</span>
            </p>
          )}
        </div>
        <FormError message={errorField ? undefined : error?.message} />
      </div>
      <footer className="sticky bottom-0 flex shrink-0 items-center gap-2 border-t border-panel-2 bg-panel px-5 py-3">
        <Button disabled={test.isPending || (viaGrafana ? !picked : !draft.url.trim())} onClick={() => test.mutate({ kind: source.kind, ...sent() })}>
          {test.isPending && <Spinner />}
          {test.isPending ? t('test.running') : t('test.draft')}
        </Button>
        <span className="flex-1" />
        <Button onClick={onDone}>{t('form.cancel')}</Button>
        <Button type="submit" variant="primary" disabled={save.isPending || (viaGrafana && !picked)}>
          {save.isPending && <Spinner />}
          {t('form.save')}
        </Button>
      </footer>
    </form>
  );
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

function DirectFields({ source, draft, change, keepsSecret, fieldError }: {
  source: Source; draft: Draft; change: (patch: Partial<Draft>) => void; keepsSecret: boolean; fieldError: (field: keyof Draft) => string | undefined;
}) {
  const { t } = useTranslation('datasources');
  return (
    <div className="ui-reveal flex flex-col gap-4">
        <Field label={t('form.url')} error={fieldError('url')}>
          {control => (
            <Input {...control} data-autofocus value={draft.url} onChange={e => change({ url: e.target.value })} placeholder="http://host:port" spellCheck={false} className="font-mono" />
          )}
        </Field>
        {source.kind === 'grafana' && (
          <Field label={<span className="inline-flex items-center gap-1">{t('form.publicUrl')}<InfoTip side="right">{t('form.publicUrlTip')}</InfoTip></span>} error={fieldError('public_url')}>
            {control => <Input {...control} value={draft.public_url} onChange={e => change({ public_url: e.target.value })} placeholder="https://grafana.example.com" spellCheck={false} className="font-mono" />}
          </Field>
        )}
        <Field label={t('form.auth')}>
          {control => (
            <Select value={draft.auth_type} onValueChange={value => change({ auth_type: value as AuthType, secret: '' })}>
              <SelectTrigger {...control}><SelectValue /></SelectTrigger>
              <SelectContent>{authTypes.map(type => <SelectItem key={type} value={type}>{t(`auth.${type}`)}</SelectItem>)}</SelectContent>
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
            <Field label={draft.auth_type === 'basic' ? t('form.password') : t('form.token')} error={fieldError('secret')}>
              {control => (
                <Input
                  {...control} type="password" autoComplete="new-password" value={draft.secret} onChange={e => change({ secret: e.target.value })}
                  placeholder={keepsSecret ? t('form.secretKept') : ''} spellCheck={false} className="font-mono"
                />
              )}
            </Field>
          </div>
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
const trimmed = (draft: Draft): Draft => ({ ...draft, url: draft.url.trim(), public_url: draft.public_url.trim(), username: draft.username.trim() });
