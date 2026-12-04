import { Cable, Check, Server } from 'lucide-react';
import { useState, type FormEvent, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Button, Dialog, DialogContent, DialogFooter, Field, InfoTip, Input, Spinner, StatusDot, Textarea, toast } from '../../ui';
import { cx } from '../../ui/cx';
import { FormError, useOpenCount } from '../settings/parts';
import { useEdgeDevices, useSaveCluster, useTestDraft, type Cluster, type ClusterMode, type Draft, type TestResult } from './api';
import { InsecureMarks, isPlainHTTP, ReasonDetail, Segmented, useReasonText } from './parts';

type Auth = 'kubeconfig' | 'token';

/** Add or edit a cluster: how Picus reaches it, the credentials or the Edge, and a test before saving. */
export function ClusterDialog({ open, cluster, onClose }: { open: boolean; cluster: Cluster | null; onClose: () => void }) {
  const { t } = useTranslation('kube');
  // Each opening starts a fresh form; closing keeps the last one on screen while it animates out.
  const count = useOpenCount(open);
  return (
    <Dialog open={open} onOpenChange={next => { if (!next) onClose(); }}>
      <DialogContent title={cluster ? t('form.editTitle', { name: cluster.name }) : t('form.addTitle')} size="lg" align="top">
        <ClusterForm key={count} cluster={cluster} onDone={onClose} />
      </DialogContent>
    </Dialog>
  );
}

function ClusterForm({ cluster, onDone }: { cluster: Cluster | null; onDone: () => void }) {
  const { t } = useTranslation('kube');
  const save = useSaveCluster();
  const test = useTestDraft();
  const [name, setName] = useState(cluster?.name ?? '');
  const [mode, setMode] = useState<ClusterMode>(cluster?.mode ?? 'direct');
  const [auth, setAuth] = useState<Auth>(cluster?.auth_type === 'token' ? 'token' : 'kubeconfig');
  const [kubeconfig, setKubeconfig] = useState('');
  const [context, setContext] = useState('');
  const [apiURL, setApiURL] = useState(cluster?.mode === 'direct' && cluster.auth_type === 'token' ? cluster.api_url : '');
  const [token, setToken] = useState('');
  const [ca, setCa] = useState('');
  const [deviceID, setDeviceID] = useState(cluster?.device_id ?? 0);
  const [nameError, setNameError] = useState('');

  // Saved credentials stand in for empty fields only on the same way of signing in, and a token
  // only for the address it was saved with (as the server compares it: trailing slashes dropped).
  const savedAuth = cluster?.mode === 'direct' && cluster.has_secret ? cluster.auth_type : '';
  const keepsSecret = savedAuth === auth && (auth === 'kubeconfig' || apiURL.trim().replace(/\/+$/, '') === cluster?.api_url);

  const draft = (): Draft => ({
    name: name.trim(),
    mode,
    kubeconfig: mode === 'direct' && auth === 'kubeconfig' ? kubeconfig : '',
    context: mode === 'direct' && auth === 'kubeconfig' ? context.trim() : '',
    api_url: mode === 'direct' && auth === 'token' ? apiURL.trim() : '',
    token: mode === 'direct' && auth === 'token' ? token.trim() : '',
    ca: mode === 'direct' && auth === 'token' ? ca.trim() : '',
    device_id: mode === 'edge' ? deviceID : 0,
  });

  const runTest = () => {
    // The server checks the whole form, name included, before it tests.
    if (!name.trim()) {
      setNameError(t('form.nameRequired'));
      return;
    }
    test.mutate({ ...draft(), ...(cluster ? { id: cluster.id } : {}) });
  };
  // A test answers for the form as it was; editing the form makes it stale.
  const touched = <T,>(set: (value: T) => void) => (value: T) => { set(value); if (test.data || test.error) test.reset(); };

  const submit = (event: FormEvent) => {
    event.preventDefault();
    if (!name.trim()) {
      setNameError(t('form.nameRequired'));
      return;
    }
    save.mutate({ id: cluster?.id, draft: draft() }, {
      onSuccess: saved => {
        toast({ title: t(cluster ? 'form.updated' : 'form.created', { name: saved.name }), tone: 'ok' });
        onDone();
      },
    });
  };

  // What the form would connect with: what is typed, or else what is saved and kept.
  const pasted = kubeconfig.trim() !== '';
  const keptSaved = !!cluster && cluster.mode === 'direct' && mode === 'direct' && keepsSecret;
  const insecureTLS = mode === 'direct' && (pasted ? /insecure-skip-tls-verify:\s*true/.test(kubeconfig) : keptSaved && !cluster.tls_verify);
  const insecureHTTP = mode === 'direct' && (auth === 'token' && apiURL.trim() !== '' ? isPlainHTTP(apiURL)
    : pasted ? /server:\s*['"]?http:\/\//.test(kubeconfig) : keptSaved && isPlainHTTP(cluster.api_url));

  const canTest = mode === 'edge' ? deviceID > 0
    : auth === 'kubeconfig' ? kubeconfig.trim() !== '' || keepsSecret
    : apiURL.trim() !== '' && (token.trim() !== '' || keepsSecret);

  return (
    <form onSubmit={submit} className="flex flex-col gap-4" noValidate>
      <Field label={t('form.name')} error={nameError}>
        {control => <Input {...control} data-autofocus value={name} maxLength={80} onChange={event => { setName(event.target.value); setNameError(''); }} placeholder={t('form.namePlaceholder')} />}
      </Field>

      <fieldset className="flex flex-col gap-1.5">
        <legend className="mb-1.5 text-[13px] font-medium">{t('form.mode')}</legend>
        <div role="radiogroup" aria-label={t('form.mode')} className="grid grid-cols-2 gap-2">
          <ModeCard selected={mode === 'direct'} onSelect={() => touched(setMode)('direct')} icon={<Cable size={16} aria-hidden />} title={t('mode.direct')} text={t('form.directText')} />
          <ModeCard selected={mode === 'edge'} onSelect={() => touched(setMode)('edge')} icon={<Server size={16} aria-hidden />} title={t('mode.edge')} text={t('form.edgeText')} />
        </div>
      </fieldset>

      <div key={mode} className="ui-reveal flex flex-col gap-4">
        {mode === 'direct' ? (
          <>
            <Segmented<Auth>
              label={t('form.auth')}
              value={auth}
              onChange={touched(setAuth)}
              options={[{ value: 'kubeconfig', label: t('form.authKubeconfig') }, { value: 'token', label: t('form.authToken') }]}
            />
            {auth === 'kubeconfig' ? (
              <div key="kubeconfig" className="ui-reveal flex flex-col gap-4">
                <Field label={t('form.kubeconfig')}>
                  {control => (
                    <Textarea
                      {...control} editor spellCheck={false} autoComplete="off" rows={9}
                      value={kubeconfig} onChange={event => touched(setKubeconfig)(event.target.value)}
                      placeholder={keepsSecret ? t('form.savedKeep') : t('form.kubeconfigPlaceholder')}
                      className="max-h-[40vh] min-h-[180px] resize-y text-xs leading-5"
                    />
                  )}
                </Field>
                <Field label={t('form.context')}>
                  {/* A kept kubeconfig keeps its context too: a new one goes with a new kubeconfig. */}
                  {control => <Input {...control} disabled={keepsSecret && !pasted} value={context} onChange={event => touched(setContext)(event.target.value)} placeholder={t('form.contextPlaceholder')} className="font-mono" />}
                </Field>
              </div>
            ) : (
              <div key="token" className="ui-reveal flex flex-col gap-4">
                <Field label={t('form.apiURL')}>
                  {control => <Input {...control} value={apiURL} onChange={event => touched(setApiURL)(event.target.value)} placeholder="https://10.0.0.10:6443" className="font-mono" spellCheck={false} />}
                </Field>
                <Field label={t('form.token')}>
                  {control => (
                    <Input
                      {...control} type="password" autoComplete="off" spellCheck={false} className="font-mono"
                      value={token} onChange={event => touched(setToken)(event.target.value)}
                      placeholder={keepsSecret ? t('form.savedKeep') : t('form.tokenPlaceholder')}
                    />
                  )}
                </Field>
                <Field label={t('form.ca')}>
                  {control => (
                    <Textarea
                      {...control} editor spellCheck={false} autoComplete="off" rows={4}
                      value={ca} onChange={event => touched(setCa)(event.target.value)}
                      placeholder={keepsSecret && cluster?.has_ca ? t('form.savedKeep') : '-----BEGIN CERTIFICATE-----'}
                      className="min-h-[96px] resize-y text-xs leading-5"
                    />
                  )}
                </Field>
              </div>
            )}
          </>
        ) : (
          <EdgePicker value={deviceID} onChange={touched(setDeviceID)} />
        )}
      </div>

      {(insecureTLS || insecureHTTP) && <div className="ui-reveal"><InsecureMarks tls={insecureTLS} plain={insecureHTTP} /></div>}
      <TestOutcome pending={test.isPending} result={test.data} error={test.error} />
      <FormError message={save.error?.message} />

      <DialogFooter>
        <Button onClick={runTest} disabled={!canTest || test.isPending} className="mr-auto">
          {test.isPending && <Spinner />}{t('test.run')}
        </Button>
        <Button onClick={onDone}>{t('form.cancel')}</Button>
        <Button type="submit" variant="primary" disabled={save.isPending}>
          {save.isPending && <Spinner />}{t('form.save')}
        </Button>
      </DialogFooter>
    </form>
  );
}

function ModeCard({ selected, onSelect, icon, title, text }: { selected: boolean; onSelect: () => void; icon: ReactNode; title: string; text: string }) {
  return (
    <button
      type="button"
      role="radio"
      aria-checked={selected}
      onClick={onSelect}
      className={cx(
        'motion-fast relative flex flex-col items-start gap-1 rounded-lg border px-3.5 py-3 text-left transition-[background-color,border-color,transform] active:scale-[0.99]',
        selected ? 'border-accent-fg bg-accent-soft' : 'border-line-strong bg-bg hover:border-dim',
      )}
    >
      <span className={cx('flex items-center gap-2 text-[13px] font-semibold', selected ? 'text-accent-text' : 'text-fg')}>{icon}{title}</span>
      <span className="text-xs leading-4 text-muted">{text}</span>
      <span aria-hidden className={cx('motion-fast absolute right-2.5 top-2.5 grid size-4 place-items-center rounded-full bg-accent text-on-accent transition-[opacity,transform]', selected ? 'scale-100 opacity-100' : 'scale-50 opacity-0')}>
        <Check size={11} strokeWidth={3} />
      </span>
    </button>
  );
}

function EdgePicker({ value, onChange }: { value: number; onChange: (id: number) => void }) {
  const { t } = useTranslation('kube');
  const devices = useEdgeDevices(true);
  const items = devices.data?.items ?? [];
  return (
    <div className="flex flex-col gap-1.5">
      <div className="flex items-center gap-1">
        <span id="kube-edge-label" className="text-[13px] font-medium">{t('form.edge')}</span>
        <InfoTip>{t('form.edgeTip')}</InfoTip>
      </div>
      {devices.isPending && (
        <div role="status" aria-label={t('loading')} className="flex flex-col gap-1.5">
          {[0, 1].map(row => <span key={row} className="ui-skeleton h-[52px] rounded-lg" />)}
        </div>
      )}
      {devices.isError && (
        <div className="flex flex-col items-start gap-2">
          <FormError message={devices.error.message} />
          <Button size="sm" onClick={() => void devices.refetch()}>{t('retry')}</Button>
        </div>
      )}
      {devices.data && items.length === 0 && <p className="text-[13px] text-muted">{t('form.noEdges')}</p>}
      {items.length > 0 && (
        <div role="radiogroup" aria-labelledby="kube-edge-label" className="flex max-h-[260px] flex-col gap-1.5 overflow-y-auto">
          {items.map(device => {
            const api = device.facts?.kube_api ?? '';
            const selected = device.id === value;
            return (
              <button
                key={device.id}
                type="button"
                role="radio"
                aria-checked={selected}
                onClick={() => onChange(device.id)}
                className={cx(
                  'motion-fast flex items-center gap-3 rounded-lg border px-3 py-2.5 text-left transition-[background-color,border-color]',
                  selected ? 'border-accent-fg bg-accent-soft' : 'border-line-strong bg-bg hover:border-dim',
                )}
              >
                <StatusDot tone={device.status === 'online' ? 'ok' : 'neutral'} />
                <span className="flex min-w-0 flex-1 flex-col">
                  <span className="truncate text-[13px] font-medium">{device.name}</span>
                  {api
                    ? <span className="truncate font-mono text-xs text-muted">{api}</span>
                    : <span className="text-xs text-warn">{t('form.edgeNoApi')}</span>}
                  {isPlainHTTP(api) && <span className="mt-0.5"><InsecureMarks tls={false} plain /></span>}
                </span>
                <span className="shrink-0 text-xs text-dim">{t(`form.edgeStatus.${device.status}`)}</span>
              </button>
            );
          })}
        </div>
      )}
    </div>
  );
}

function TestOutcome({ pending, result, error }: { pending: boolean; result: TestResult | undefined; error: Error | null }) {
  const { t } = useTranslation('kube');
  const reasonText = useReasonText();
  if (pending) {
    return <p role="status" className="ui-reveal flex items-center gap-2 text-[13px] text-muted"><Spinner />{t('test.running')}</p>;
  }
  if (error) return <FormError message={error.message} />;
  if (!result) return null;
  if (result.ok) {
    return (
      <div role="status" className="ui-reveal flex items-center gap-2.5 rounded-lg border border-ok-line bg-ok-soft px-3 py-2 text-[13px] text-ok">
        <Check size={15} aria-hidden />
        <span className="font-medium">{t('test.ok')}</span>
        <span className="ml-auto flex items-center gap-3 font-mono text-xs tabular-nums">
          {result.version && <span>{result.version}</span>}
          <span>{t('test.latency', { ms: result.latency_ms })}</span>
        </span>
      </div>
    );
  }
  return (
    <div role="alert" className="ui-reveal flex flex-col gap-1.5 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px]">
      <p className="flex items-center gap-2 font-medium text-bad-text"><StatusDot tone="bad" />{reasonText(result.reason)}</p>
      <ReasonDetail reason={result.reason} />
    </div>
  );
}
