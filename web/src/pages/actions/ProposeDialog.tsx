import { LoaderCircle, ShieldAlert } from 'lucide-react';
import { useEffect, useMemo, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { Badge, Button, Dialog, DialogContent, Field, InfoTip, Input, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Textarea, toast } from '../../ui';
import { useDevices } from '../devices/api';
import { useCatalog, useCreateRequest, usePreview, type ActionParam, type ActionRequest } from './api';
import { CommandBlock, RiskBadge, SectionTitle, useActionName } from './parts';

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

function ParamField({ param, value, error, onChange }: { param: ActionParam; value: string; error?: string; onChange: (value: string) => void }) {
  const { t } = useTranslation('actions', { keyPrefix: 'params' });
  const label = (
    <span className="inline-flex items-center gap-0.5">
      {t(`${param.name}.label`, { defaultValue: param.name })}
      {!param.required && <span className="font-normal text-dim">{t('optional')}</span>}
      {t(`${param.name}.hint`, { defaultValue: '' }) && <InfoTip>{t(`${param.name}.hint`)}</InfoTip>}
    </span>
  );
  return (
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
  );
}

/** Files a request to run a catalog action on a device. Nothing runs until another operator approves it. */
export function ProposeDialog({ open, onClose, onCreated }: { open: boolean; onClose: () => void; onCreated: (request: ActionRequest) => void }) {
  const { t } = useTranslation('actions', { keyPrefix: 'propose' });
  const { t: tp } = useTranslation('actions', { keyPrefix: 'params' });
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
    ((previewBad === param || submitBad === param) && invalidText(param)) || (tried && action?.params.find(p => p.name === param)?.required && !params?.[param] ? t('required') : undefined) || undefined;

  // A value the server refused is explained by what the field accepts, not by the parameter's internal name.
  const invalidText = (param: string) => tp(`${param}.hint`, { defaultValue: '' }) || tp('invalid');
  const missing = { action: !action, device: !deviceID, reason: !reason.trim() };

  function submit(event: FormEvent) {
    event.preventDefault();
    setTried(true);
    if (!action || !complete || missing.device || missing.reason) return;
    const incidentID = Number(incident.replace(/^#/, ''));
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

  const otherError = create.isError && !submitBad ? create.error.message : '';
  return (
    <Dialog open={open} onOpenChange={next => { if (!next) onClose(); }}>
      <DialogContent size="lg" align="top" title={t('title')}>
        <form id="propose-action" onSubmit={submit} noValidate className="flex flex-col gap-3.5">
          <Field label={t('action')} error={tried && missing.action ? t('required') : undefined}>
            {control => (
              <Select value={actionID} onValueChange={id => { setActionID(id); setValues({}); }}>
                <SelectTrigger {...control} data-autofocus><SelectValue placeholder={catalog.isPending ? t('loading') : t('pickAction')} /></SelectTrigger>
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
          {catalog.isError && <p role="alert" className="ui-reveal text-[13px] text-bad">{catalog.error.message}</p>}

          {action && action.params.length > 0 && (
            <div key={action.id} className="ui-reveal grid grid-cols-[repeat(auto-fit,minmax(200px,1fr))] gap-3">
              {action.params.map(param => (
                <ParamField key={param.name} param={param} value={values[param.name] ?? ''} error={fieldError(param.name)} onChange={value => setValues({ ...values, [param.name]: value })} />
              ))}
            </div>
          )}

          <Field label={t('device')} error={tried && missing.device ? t('required') : devices.isError ? devices.error.message : undefined}>
            {control => (
              <Select value={deviceID} onValueChange={setDeviceID}>
                <SelectTrigger {...control}><SelectValue placeholder={devices.isPending ? t('loading') : t('pickDevice')} /></SelectTrigger>
                <SelectContent>
                  {devices.data?.items.map(device => (
                    <SelectItem key={device.id} value={String(device.id)}>
                      <span className="inline-flex items-center gap-2">
                        {device.name}
                        {device.primary_ip && <span className="font-mono text-xs text-dim">{device.primary_ip}</span>}
                        {device.status === 'offline' && <Badge>{t('offline')}</Badge>}
                      </span>
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            )}
          </Field>

          <Field label={t('reason')} error={tried && missing.reason ? t('required') : undefined}>
            {control => <Textarea {...control} rows={3} maxLength={500} value={reason} onChange={event => setReason(event.target.value)} />}
          </Field>

          <Field label={<span>{t('incident')} <span className="font-normal text-dim">{t('optional')}</span></span>}>
            {control => <Input {...control} inputMode="numeric" value={incident} onChange={event => setIncident(event.target.value.replace(/[^\d#]/g, ''))} placeholder="#" className="w-32 tabular-nums" />}
          </Field>

          <section aria-live="polite">
            <SectionTitle aside={preview.isFetching && <LoaderCircle size={13} aria-hidden className="animate-spin text-dim" />}>{t('preview')}</SectionTitle>
            {preview.data && previewInput && !preview.isError ? (
              <CommandBlock commands={preview.data.commands} className={`motion-fast transition-opacity ${preview.isPlaceholderData ? 'opacity-60' : ''}`} />
            ) : (
              <div className="rounded-lg border border-dashed border-line px-3.5 py-3 font-mono text-xs leading-5 text-dim">
                {preview.isError && !previewBad ? <span className="text-bad">{preview.error.message}</span> : '—'}
              </div>
            )}
          </section>
          {otherError && <p role="alert" className="ui-reveal text-[13px] text-bad">{otherError}</p>}
        </form>
        <div className="mt-1 flex flex-wrap items-center gap-2">
          <p className="m-0 flex min-w-0 flex-1 items-center gap-1.5 text-xs leading-4 text-muted">
            <ShieldAlert size={14} aria-hidden className="shrink-0 text-warn" />{t('consequence')}
          </p>
          <Button onClick={onClose}>{t('cancel')}</Button>
          <Button type="submit" form="propose-action" variant="primary" disabled={create.isPending}>
            {create.isPending && <LoaderCircle size={14} aria-hidden className="animate-spin" />}
            {t('submit')}
          </Button>
        </div>
      </DialogContent>
    </Dialog>
  );
}
