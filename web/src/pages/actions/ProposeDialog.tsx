import { LoaderCircle, ShieldAlert } from 'lucide-react';
import { useEffect, useMemo, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { Badge, BlockError, Button, Dialog, DialogContent, DialogFooter, Field, InfoTip, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Spinner, Textarea, toast } from '../../ui';
import { useDevices, type DeviceScope } from '../devices/api';
import { useCatalog, useCreateRequest, usePreview, type ActionParam, type ActionRequest } from './api';
import { RiskBadge, SectionTitle, StepsBlock, useActionName } from './parts';

/** The value after the user stopped typing for a moment. */
function useDebounced<T>(value: T, ms: number): T {
  const [settled, setSettled] = useState(value);
  useEffect(() => {
    const timer = window.setTimeout(() => setSettled(value), ms);
    return () => window.clearTimeout(timer);
  }, [value, ms]);
  return settled;
}

/** The parameter a server error points at, when it points at one. */
function badParam(error: unknown): string | undefined {
  return error instanceof ApiError && error.code === 'actions.invalid_params' && typeof error.details?.param === 'string' ? error.details.param : undefined;
}

/** The device's allowed values for a parameter, offered as suggestions; null when the device does not limit it this way. */
function allowedFor(param: ActionParam, scope: DeviceScope | null | undefined): string[] | null {
  if (!scope) return null;
  if (param.kind === 'unit') return scope.units ?? [];
  if (param.kind === 'path') return scope.clean_dirs ?? [];
  return null;
}

/** What a scope refuses outright for this action, before anything is typed; '' when nothing. */
function scopeRefusal(actionID: string | undefined, scope: DeviceScope | null | undefined): '' | 'actions_disabled' | 'no_units' | 'no_dirs' {
  if (!scope || !actionID) return '';
  if (!scope.actions) return 'actions_disabled';
  if (actionID === 'service.restart' && !scope.units?.length) return 'no_units';
  if (actionID === 'files.cleanup' && !scope.clean_dirs?.length) return 'no_dirs';
  return '';
}

function ParamField({ param, value, error, allowed, onChange }: { param: ActionParam; value: string; error?: string; allowed: string[] | null; onChange: (value: string) => void }) {
  const { t } = useTranslation('actions', { keyPrefix: 'params' });
  const label = (
    <span className="inline-flex items-center gap-0.5">
      {t(`${param.name}.label`, { defaultValue: param.name })}
      {!param.required && <span className="font-normal text-dim">{t('optional')}</span>}
      {t(`${param.name}.hint`, { defaultValue: '' }) && <InfoTip>{t(`${param.name}.hint`)}</InfoTip>}
    </span>
  );
  return (
    <div className="flex flex-col gap-1.5">
      <Field label={label} error={error}>
        {control => (
          <Input
            {...control} value={value} onChange={event => onChange(event.target.value)} autoComplete="off" spellCheck={false}
            className={param.kind === 'int' ? 'w-32 tabular-nums' : 'font-mono'}
            {...(param.kind === 'int' ? { type: 'number', inputMode: 'numeric', min: param.min, max: param.max } : {})}
            placeholder={t(`${param.name}.placeholder`, { defaultValue: '' })}
          />
        )}
      </Field>
      {allowed && allowed.length > 0 && (
        <div className="ui-reveal flex flex-wrap items-center gap-1.5" aria-label={t('allowed')}>
          <span className="text-xs text-dim">{t('allowed')}</span>
          {allowed.map(entry => (
            <button
              key={entry} type="button" onClick={() => onChange(entry.replace(/\*$/, ''))}
              className={`motion-fast rounded-md border px-1.5 font-mono text-[11px] leading-5 transition-colors ${value === entry.replace(/\*$/, '') ? 'border-accent bg-accent-soft text-accent-text' : 'border-line text-muted hover:border-line-strong hover:text-fg'}`}
            >
              {entry}
            </button>
          ))}
        </div>
      )}
    </div>
  );
}

/** Files a request to run a catalog action on a device. Nothing runs until another operator approves it. */
export function ProposeDialog({ open, onClose, onCreated }: { open: boolean; onClose: () => void; onCreated: (request: ActionRequest) => void }) {
  const { t } = useTranslation('actions', { keyPrefix: 'propose' });
  const { t: tp } = useTranslation('actions', { keyPrefix: 'params' });
  const { t: td } = useTranslation('devices');
  const name = useActionName();
  const catalog = useCatalog();
  const devices = useDevices();
  const create = useCreateRequest();
  const [actionID, setActionID] = useState('');
  const [values, setValues] = useState<Record<string, string>>({});
  const [deviceID, setDeviceID] = useState('');
  const [reason, setReason] = useState('');
  const [incident, setIncident] = useState('');
  const [tried, setTried] = useState(false);

  const action = catalog.data?.items.find(item => item.id === actionID);
  const params = useMemo(() => {
    if (!action) return null;
    return Object.fromEntries(action.params.flatMap(param => (values[param.name]?.trim() ? [[param.name, values[param.name].trim()]] : [])));
  }, [action, values]);
  const complete = !!action && action.params.every(param => !param.required || params?.[param.name]);
  const previewInput = useDebounced(useMemo(() => (action && complete && params ? { action: action.id, params } : null), [action, complete, params]), 300);
  const preview = usePreview(previewInput);
  const previewBad = badParam(preview.error);
  const submitBad = badParam(create.error);
  const fieldError = (param: string) =>
    ((previewBad === param || submitBad === param) && invalidText(param)) || (notAllowedParam === param && t(`scope.refused.${notAllowed}`)) || (tried && action?.params.find(p => p.name === param)?.required && !params?.[param] ? t('required') : undefined) || undefined;

  // A value the server refused is explained by what the field accepts, not by the parameter's internal name.
  const invalidText = (param: string) => tp(`${param}.hint`, { defaultValue: '' }) || tp('invalid');
  const missing = { action: !action, device: !deviceID, reason: !reason.trim() };
  const noDevices = devices.data?.items.length === 0;
  const canPickDevice = !!devices.data && !noDevices;
  const device = devices.data?.items.find(item => String(item.id) === deviceID);
  const scope = device?.facts.scope;
  const refusal = scopeRefusal(action?.id, scope);
  // The server checks the device's scope too; its refusal points at the field it is about.
  const notAllowed = create.error instanceof ApiError && create.error.code === 'actions.not_allowed_on_device' ? String(create.error.details?.reason ?? '') : '';
  const notAllowedParam = notAllowed === 'unit_not_allowed' ? 'unit' : notAllowed === 'dir_not_allowed' ? 'dir' : '';
  const trimmedIncident = incident.trim();
  const incidentBad = trimmedIncident !== '' && !/^#?[1-9]\d*$/.test(trimmedIncident);
  const incidentNotFound = create.error instanceof ApiError && create.error.code === 'actions.incident_not_found';

  function submit(event: FormEvent) {
    event.preventDefault();
    setTried(true);
    if (!action || !complete || missing.device || missing.reason || refusal || incidentBad) return;
    const incidentID = trimmedIncident ? Number(trimmedIncident.replace(/^#/, '')) : 0;
    create.mutate(
      { action: action.id, params: params ?? {}, device_id: Number(deviceID), reason: reason.trim(), ...(incidentID > 0 ? { incident_id: incidentID } : {}) },
      {
        onSuccess: request => {
          toast({ title: t('done'), description: t('doneHint'), tone: 'ok' });
          onCreated(request);
        },
      },
    );
  }

  const otherError = create.isError && !submitBad && !notAllowedParam && !incidentNotFound
    ? (notAllowed ? t(`scope.refused.${notAllowed}`, { defaultValue: create.error.message }) : create.error.message) : '';
  return (
    <Dialog open={open} onOpenChange={next => { if (!next && !create.isPending) onClose(); }}>
      <DialogContent size="lg" align="top" title={t('title')}>
        <form id="propose-action" onSubmit={submit} noValidate className="flex flex-col gap-3.5">
          <Field
            label={t('device')}
            error={tried && missing.device && !noDevices && !devices.isError ? t('required') : refusal ? t(`scope.${refusal}`) : undefined}
            hint={device && !scope ? t('scope.unreported') : undefined}
          >
            {control => (
              <Select disabled={!canPickDevice} value={deviceID} onValueChange={id => { create.reset(); setDeviceID(id); }}>
                <SelectTrigger {...control} data-autofocus={canPickDevice || undefined}><SelectValue placeholder={devices.isPending ? t('loading') : noDevices ? td('list.empty') : t('pickDevice')} /></SelectTrigger>
                <SelectContent>
                  {devices.data?.items.map(device => (
                    <SelectItem key={device.id} value={String(device.id)}>
                      <span className="inline-flex items-center gap-2">
                        {device.name}
                        {device.primary_ip && <span className="font-mono text-xs text-dim">{device.primary_ip}</span>}
                        {device.status === 'offline' && <Badge>{t('offline')}</Badge>}
                        {device.facts.scope && !device.facts.scope.actions && <Badge tone="warn">{t('scope.closed')}</Badge>}
                      </span>
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            )}
          </Field>

          {devices.isError && <BlockError className="px-0 py-1" message={devices.error.message} onRetry={() => void devices.refetch()} />}
          <Field label={t('action')} error={tried && missing.action ? t('required') : undefined}>
            {control => (
              <Select disabled={!catalog.data} value={actionID} onValueChange={id => { create.reset(); setActionID(id); setValues({}); }}>
                <SelectTrigger {...control}><SelectValue placeholder={catalog.isPending ? t('loading') : t('pickAction')} /></SelectTrigger>
                <SelectContent>
                  {catalog.data?.items.map(item => (
                    <SelectItem key={item.id} value={item.id}>
                      <span className="inline-flex items-center gap-2">{name(item.id)}<RiskBadge risk={item.risk} /></span>
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            )}
          </Field>
          {catalog.isError && <BlockError className="px-0 py-1" message={catalog.error.message} onRetry={() => void catalog.refetch()} />}

          {action && action.params.length > 0 && (
            <div key={action.id} className="ui-reveal grid grid-cols-[repeat(auto-fit,minmax(200px,1fr))] gap-3">
              {action.params.map(param => (
                <ParamField key={param.name} param={param} value={values[param.name] ?? ''} error={fieldError(param.name)} allowed={allowedFor(param, scope)} onChange={value => { create.reset(); setValues({ ...values, [param.name]: value }); }} />
              ))}
            </div>
          )}

          <Field label={t('reason')} error={tried && missing.reason ? t('required') : undefined}>
            {control => <Textarea {...control} rows={3} maxLength={500} value={reason} onChange={event => { create.reset(); setReason(event.target.value); }} />}
          </Field>

          <Field
            label={<span>{t('incident')} <span className="font-normal text-dim">{t('optional')}</span></span>}
            error={incidentBad ? tp('invalid') : incidentNotFound ? create.error?.message : undefined}
          >
            {control => <Input {...control} inputMode="numeric" value={incident} onChange={event => { create.reset(); setIncident(event.target.value.replace(/[^\d#]/g, '')); }} placeholder="#" className="w-32 tabular-nums" />}
          </Field>

          <section aria-live="polite">
            <SectionTitle aside={preview.isFetching && <LoaderCircle size={13} aria-hidden className="animate-spin text-dim" />}>{t('preview')}</SectionTitle>
            {preview.data && previewInput && !preview.isError ? (
              <StepsBlock steps={preview.data.steps} className={`motion-fast transition-opacity ${preview.isPlaceholderData ? 'opacity-60' : ''}`} />
            ) : (
              <div className="rounded-lg border border-dashed border-line px-3.5 py-3 font-mono text-xs leading-5 text-dim">
                {preview.isError && !previewBad ? <span className="text-bad">{preview.error.message}</span> : '—'}
              </div>
            )}
          </section>
          {otherError && <p role="alert" className="ui-reveal text-[13px] text-bad">{otherError}</p>}
        </form>
        <DialogFooter>
          <p className="m-0 flex min-w-0 flex-[1_1_16rem] items-center gap-1.5 text-xs leading-4 text-muted">
            <ShieldAlert size={14} aria-hidden className="shrink-0 text-warn" />{t('consequence')}
          </p>
          <div className="flex items-center gap-2">
            <Button disabled={create.isPending} onClick={onClose}>{t('cancel')}</Button>
            <Button type="submit" form="propose-action" variant="primary" disabled={create.isPending || !!refusal || !canPickDevice || !catalog.data}>
              {create.isPending && <Spinner />}
              {t('submit')}
            </Button>
          </div>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
