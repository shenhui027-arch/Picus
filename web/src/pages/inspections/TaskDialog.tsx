import { useId, useMemo, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import { Badge, BlockError, Button, ConfirmDialog, Dialog, DialogContent, DialogFooter, Expand, Field, InfoTip, Input, Segmented, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Spinner, Switch, Textarea, ToggleChips, toast } from '../../ui';
import { useDevices } from '../devices/api';
import { useChecks, useCreateTask, useDeleteTask, useUpdateTask, type Check, type Task, type TaskInput } from './api';
import { intervals, thresholdText, useCheckName, useIntervalLabel } from './parts';

/** "a.service, b.service" or one per line, as a list. */
const splitTargets = (text: string) => text.split(/[\n,，]/).map(part => part.trim()).filter(Boolean);

const maxTargets = 20;
const unitPattern = /^[A-Za-z0-9][A-Za-z0-9@_.:-]{0,127}$/;
const nonServiceSuffixes = ['.socket', '.target', '.timer', '.mount', '.automount', '.swap', '.path', '.slice', '.scope', '.device'];

function isValidUnit(raw: string): boolean {
  if (!unitPattern.test(raw) || raw === '.service') return false;
  return !nonServiceSuffixes.some(suffix => raw.endsWith(suffix));
}

function isValidEndpoint(raw: string): boolean {
  let host = '';
  let port = '';
  if (raw.startsWith('[')) {
    const close = raw.indexOf(']:');
    if (close <= 1 || raw.indexOf(']', 1) !== close) return false;
    host = raw.slice(1, close);
    port = raw.slice(close + 2);
  } else {
    const colon = raw.indexOf(':');
    if (colon <= 0 || raw.indexOf(':', colon + 1) !== -1) return false;
    host = raw.slice(0, colon);
    port = raw.slice(colon + 1);
  }
  if (!host || !/^\d+$/.test(port)) return false;
  const num = Number(port);
  return num >= 1 && num <= 65535;
}

/** Creates an inspection task, or edits one (and may delete it). */
export function TaskDialog({ open, task, onClose, onDeleted }: { open: boolean; task?: Task; onClose: () => void; onDeleted: () => void }) {
  const { t } = useTranslation('inspections');
  const checkName = useCheckName();
  const intervalLabel = useIntervalLabel();
  const catalog = useChecks();
  const devices = useDevices();
  const create = useCreateTask();
  const update = useUpdateTask(task?.id ?? 0);
  const remove = useDeleteTask(task?.id ?? 0);
  const mutation = task ? update : create;
  const formID = useId();
  const enabledID = useId();

  const [name, setName] = useState(task?.name ?? '');
  const [picked, setPicked] = useState<Set<string>>(() => new Set(task?.checks.map(check => check.id) ?? ['disk', 'memory', 'load']));
  const [targets, setTargets] = useState<Record<string, string>>(() => Object.fromEntries((task?.checks ?? []).map(check => [check.id, (check.targets ?? []).join('\n')])));
  const [allDevices, setAllDevices] = useState(!task || task.device_ids.length === 0);
  const [deviceIDs, setDeviceIDs] = useState<Set<number>>(() => new Set(task?.device_ids ?? []));
  const [interval, setIntervalMinutes] = useState(String(task?.interval_minutes ?? 1440));
  const [enabled, setEnabled] = useState(task?.enabled ?? true);
  const [tried, setTried] = useState(false);
  const [deleting, setDeleting] = useState(false);

  const checks = catalog.data?.items ?? [];
  const needsTargets = (check: Check) => check.targets !== 'none';
  const chosen = checks.filter(check => picked.has(check.id));
  const liveIDs = useMemo(() => (devices.data ? new Set(devices.data.items.map(device => device.id)) : null), [devices.data]);
  const validDeviceIDs = useMemo(() => (liveIDs ? [...deviceIDs].filter(id => liveIDs.has(id)) : [...deviceIDs]), [deviceIDs, liveIDs]);
  const staleDeviceIDs = useMemo(() => (liveIDs ? [...deviceIDs].filter(id => !liveIDs.has(id)) : []), [deviceIDs, liveIDs]);

  const targetError = (check: Check): string | undefined => {
    if (!needsTargets(check)) return undefined;
    const list = splitTargets(targets[check.id] ?? '');
    if (list.length === 0) return t('dialog.required');
    if (list.length > maxTargets) return t('dialog.tooManyTargets', { max: maxTargets });
    if (check.targets === 'units' && list.some(item => !isValidUnit(item))) return t('dialog.invalidUnit');
    if (check.targets === 'endpoints' && list.some(item => !isValidEndpoint(item))) return t('dialog.invalidEndpoint');
    return undefined;
  };
  const badTargets = chosen.filter(check => !!targetError(check));
  const missing = {
    name: !name.trim(),
    checks: chosen.length === 0,
    devices: !allDevices && validDeviceIDs.length === 0,
  };
  const serverError = mutation.error instanceof ApiError ? mutation.error : null;
  const badCheck = serverError?.code === 'inspections.invalid_checks' && typeof serverError.details?.check === 'string' ? serverError.details.check : '';
  const serverMessage = serverError?.code === 'inspections.invalid_checks' && badCheck
    ? t('errors.invalid_checks', { check: checkName(badCheck) })
    : serverError?.message;
  const fieldOf: Record<string, string> = { 'inspections.invalid_name': 'name', 'inspections.invalid_checks': 'checks', 'inspections.invalid_interval': 'interval', 'inspections.device_not_found': 'devices' };
  const serverField = serverError?.code ? fieldOf[serverError.code] : undefined;
  const errorFor = (field: string) => (serverField === field ? serverMessage : undefined);
  const intervalOptions = intervals.includes(Number(interval)) ? intervals : [...intervals, Number(interval)].sort((a, b) => a - b);

  function toggle<T>(set: Set<T>, value: T): Set<T> {
    const next = new Set(set);
    if (!next.delete(value)) next.add(value);
    return next;
  }

  function submit(event: FormEvent) {
    event.preventDefault();
    setTried(true);
    if (missing.name || missing.checks || badTargets.length > 0 || missing.devices) return;
    const body: TaskInput = {
      name: name.trim(),
      checks: chosen.map(check => (needsTargets(check) ? { id: check.id, targets: splitTargets(targets[check.id] ?? '') } : { id: check.id })),
      device_ids: allDevices ? [] : validDeviceIDs,
      interval_minutes: Number(interval),
      enabled,
    };
    mutation.mutate(body, {
      onSuccess: () => {
        toast({ title: t(task ? 'dialog.saved' : 'dialog.created', { name: body.name }), tone: 'ok' });
        onClose();
      },
    });
  }

  return (
    <Dialog open={open} onOpenChange={next => { if (!next) onClose(); }}>
      <DialogContent size="lg" align="top" title={t(task ? 'dialog.editTitle' : 'dialog.createTitle')}>
        <form id={formID} onSubmit={submit} noValidate className="flex flex-col gap-4">
          <Field label={t('dialog.name')} error={(tried && missing.name ? t('dialog.required') : undefined) ?? errorFor('name')}>
            {control => <Input {...control} data-autofocus autoFocus maxLength={80} value={name} onChange={event => setName(event.target.value)} placeholder={t('dialog.namePlaceholder')} />}
          </Field>

          <fieldset className="m-0 flex flex-col gap-2 border-0 p-0">
            <legend className="mb-1.5 p-0 text-[13px] font-medium">{t('dialog.checks')}</legend>
            {catalog.isPending && <div className="flex gap-2">{[0, 1, 2, 3].map(index => <span key={index} className="ui-skeleton h-8 w-24 rounded-lg" />)}</div>}
            {catalog.isError && <BlockError className="px-0 py-1" message={catalog.error.message} onRetry={() => void catalog.refetch()} />}
            <div className="grid grid-cols-2 gap-2 sm:flex sm:flex-wrap">
              {checks.map(check => (
                <span key={check.id} className="inline-flex items-center">
                  <ToggleChips
                    className="[&>button]:h-auto [&>button]:min-h-[var(--control-height)]"
                    value={picked.has(check.id) ? [check.id] : []}
                    onChange={() => setPicked(toggle(picked, check.id))}
                    invalid={badCheck === check.id}
                    aria-label={checkName(check.id)}
                    options={[{ value: check.id, label: checkName(check.id) }]}
                  />
                  <InfoTip>{thresholdText(t, check.unit, check.warn, check.fail)}</InfoTip>
                </span>
              ))}
            </div>
            {tried && missing.checks && <p role="alert" className="ui-reveal m-0 text-xs text-bad">{t('dialog.pickCheck')}</p>}
            {!badCheck && errorFor('checks') && <p role="alert" className="ui-reveal m-0 text-xs text-bad">{errorFor('checks')}</p>}
            {checks.filter(needsTargets).map(check => (
              <Expand key={check.id} open={picked.has(check.id)}>
                <div className="pt-1">
                  <Field
                    label={check.targets === 'endpoints'
                      ? <span className="inline-flex items-center gap-0.5">{t('dialog.targets.endpoints')}<InfoTip>{t('dialog.certScope')}</InfoTip></span>
                      : t(`dialog.targets.${check.targets}`, { name: checkName(check.id) })}
                    error={(tried ? targetError(check) : undefined) ?? (badCheck === check.id ? serverMessage : undefined)}
                  >
                    {control => (
                      <Textarea
                        {...control} rows={2} spellCheck={false} className="font-mono" value={targets[check.id] ?? ''}
                        onChange={event => setTargets({ ...targets, [check.id]: event.target.value })}
                        placeholder={t(`dialog.targetsPlaceholder.${check.targets}`)}
                      />
                    )}
                  </Field>
                </div>
              </Expand>
            ))}
          </fieldset>

          <div className="flex flex-col gap-2">
            <span className="text-[13px] font-medium">{t('dialog.devices')}</span>
            <div>
              <Segmented
                value={allDevices ? 'all' : 'some'}
                onChange={value => setAllDevices(value === 'all')}
                label={t('dialog.devices')}
                options={[
                  { value: 'all', label: t('scope.allDevices') },
                  { value: 'some', label: t('dialog.someDevices') },
                ]}
              />
            </div>
            <Expand open={!allDevices}>
              <div className="flex flex-col gap-1.5 pt-1">
                {devices.isPending && <span className="ui-skeleton h-8 w-48 rounded-lg" />}
                {devices.isError && <BlockError className="px-0 py-1" message={devices.error.message} onRetry={() => void devices.refetch()} />}
                {devices.data && devices.data.items.length === 0 && <p className="m-0 text-[13px] text-muted">{t('dialog.noDevices')}</p>}
                {(devices.data?.items.length || staleDeviceIDs.length > 0) && (
                  <ToggleChips
                    value={[...deviceIDs].map(String)}
                    onChange={next => setDeviceIDs(new Set(next.map(Number)))}
                    invalid={(tried && missing.devices) || staleDeviceIDs.length > 0}
                    aria-label={t('dialog.devices')}
                    className="max-h-40 overflow-y-auto"
                    options={[
                      ...(devices.data?.items.map(device => ({
                        value: String(device.id),
                        label: (
                          <>
                            <span className="truncate">{device.name}</span>
                            {device.status === 'offline' && <Badge>{t('dialog.offline')}</Badge>}
                          </>
                        ),
                      })) ?? []),
                      ...staleDeviceIDs.map(id => ({
                        value: String(id),
                        label: (
                          <>
                            <span className="font-mono">#{id}</span>
                            <Badge tone="warn">{t('dialog.removed')}</Badge>
                          </>
                        ),
                      })),
                    ]}
                  />
                )}
                {tried && missing.devices && <p role="alert" className="ui-reveal m-0 text-xs text-bad">{t('dialog.pickDevice')}</p>}
                {errorFor('devices') && <p role="alert" className="ui-reveal m-0 text-xs text-bad">{errorFor('devices')}</p>}
              </div>
            </Expand>
          </div>

          <div className="flex flex-wrap items-end gap-x-6 gap-y-3">
            <div className="w-48">
              <Field label={t('dialog.interval')} error={errorFor('interval')}>
                {control => (
                  <Select value={interval} onValueChange={setIntervalMinutes}>
                    <SelectTrigger {...control}><SelectValue /></SelectTrigger>
                    <SelectContent>
                      {intervalOptions.map(minutes => <SelectItem key={minutes} value={String(minutes)}>{intervalLabel(minutes)}</SelectItem>)}
                    </SelectContent>
                  </Select>
                )}
              </Field>
            </div>
            <div className="flex h-8 items-center gap-2">
              <Switch id={enabledID} checked={enabled} onCheckedChange={setEnabled} />
              <label htmlFor={enabledID} className="cursor-pointer select-none text-[13px]">{t('dialog.enabled')}</label>
            </div>
          </div>

          {serverError && !serverField && <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">{serverError.message}</p>}
          {mutation.isError && !serverError && <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">{mutation.error.message}</p>}
        </form>

        <DialogFooter>
          {task && <Button variant="danger" onClick={() => setDeleting(true)}>{t('dialog.delete')}</Button>}
          <span className="flex-1" />
          <Button onClick={onClose}>{t('dialog.cancel')}</Button>
          <Button type="submit" form={formID} variant="primary" disabled={mutation.isPending}>
            {mutation.isPending && <Spinner />}
            {t(task ? 'dialog.save' : 'dialog.create')}
          </Button>
        </DialogFooter>
        {task && (
          <ConfirmDialog
            open={deleting} onOpenChange={setDeleting} title={t('dialog.deleteTitle', { name: task.name })} confirm={t('dialog.delete')}
            pending={remove.isPending}
            onConfirm={() => remove.mutate(undefined, {
              onSuccess: () => { toast({ title: t('dialog.deleted', { name: task.name }) }); setDeleting(false); onDeleted(); onClose(); },
              onError: error => toast({ title: error.message, tone: 'bad' }),
            })}
          >
            {t('dialog.deleteText')}
          </ConfirmDialog>
        )}
      </DialogContent>
    </Dialog>
  );
}
