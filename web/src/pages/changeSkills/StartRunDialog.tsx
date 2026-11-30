import { ArrowDown, ArrowUp, Play, Plus, RefreshCw, Server, ShieldCheck, Trash2 } from 'lucide-react';
import { useEffect, useMemo, useState, type FormEvent } from 'react';
import { useTranslation } from 'react-i18next';
import { useNavigate } from 'react-router';
import { ApiError } from '../../lib/api';
import {
  Badge,
  Button,
  Dialog,
  DialogContent,
  DialogFooter,
  EmptyState,
  Field,
  Input,
  Select,
  SelectContent,
  SelectItem,
  SelectTrigger,
  SelectValue,
  Spinner,
  Textarea,
  ToggleChips,
} from '../../ui';
import { SkeletonRows } from '../mcp/parts';
import type { PlanParam } from './api';
import { shortDigest } from './model';
import { useRunOptions, useStartChangeRun, type DeviceOption, type RunOptions } from './runsApi';
import {
  editableRunParams,
  initialParamValues,
  lookupEligibility,
  sortRoles,
  validateStartForm,
} from './runsModel';
import { formatHostReason, useReasonText } from './runsParts';

function ParamControl({
  param,
  value,
  error,
  onChange,
}: {
  param: PlanParam;
  value: string;
  error?: string;
  onChange: (next: string) => void;
}) {
  const { t } = useTranslation('changeRuns', { keyPrefix: 'start' });
  const hasValues = (param.values?.length ?? 0) > 0;
  const label = (
    <span className="inline-flex items-center gap-1.5">
      <code className="font-mono text-xs text-fg">{param.name}</code>
      {param.required && <span className="text-xs font-normal text-warn">*</span>}
      {param.default && (
        <span className="text-xs font-normal text-dim">({param.default})</span>
      )}
    </span>
  );
  const hint = param.kind === 'int' && (param.min !== undefined || param.max !== undefined)
    ? t('intRange', { min: param.min ?? '—', max: param.max ?? '—' })
    : undefined;

  if (hasValues && param.values!.length <= 4) {
    return (
      <Field label={label} error={error}>
        {() => (
          <ToggleChips
            single
            aria-label={param.name}
            value={value ? [value] : []}
            options={param.values!.map(v => ({ value: v, label: <span className="font-mono">{v}</span> }))}
            onChange={([picked]) => onChange(picked ?? '')}
            invalid={Boolean(error)}
          />
        )}
      </Field>
    );
  }

  if (hasValues) {
    return (
      <Field label={label} error={error}>
        {control => (
          <Select value={value} onValueChange={onChange}>
            <SelectTrigger {...control} className="font-mono">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              {param.values!.map(v => (
                <SelectItem key={v} value={v}>
                  <span className="font-mono">{v}</span>
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        )}
      </Field>
    );
  }

  return (
    <Field label={label} hint={hint} error={error}>
      {control => (
        <Input
          {...control}
          value={value}
          onChange={event => onChange(event.target.value)}
          className={param.kind === 'int' ? 'w-36 tabular-nums' : 'font-mono'}
          {...(param.kind === 'int'
            ? { type: 'number', inputMode: 'numeric', min: param.min, max: param.max }
            : {})}
          placeholder={param.default || ''}
        />
      )}
    </Field>
  );
}

function StartRunForm({
  options,
  revisionId,
  onClose,
  onReloadSkill,
}: {
  options: RunOptions;
  revisionId: number;
  onClose: () => void;
  onReloadSkill?: () => void;
}) {
  const { t } = useTranslation('changeRuns', { keyPrefix: 'start' });
  const { t: tu } = useTranslation('ui');
  const navigate = useNavigate();
  const startRun = useStartChangeRun(revisionId);
  const reasonText = useReasonText();

  const sortedRoles = useMemo(() => sortRoles(options.roles), [options.roles]);
  const formParams = useMemo(() => editableRunParams(options.params), [options.params]);

  const [versionIndex, setVersionIndex] = useState(0);
  const [bindings, setBindings] = useState<Record<string, number[]>>(() =>
    Object.fromEntries(sortRoles(options.roles).map(role => [role.name, []])),
  );
  const [params, setParams] = useState<Record<string, string>>(() => initialParamValues(options.params));
  const [environment, setEnvironment] = useState('');
  const [note, setNote] = useState('');
  const [tried, setTried] = useState(false);

  const deviceById = useMemo(
    () => new Map<number, DeviceOption>(options.devices.map(d => [d.id, d])),
    [options.devices],
  );
  const boundDeviceIds = useMemo(() => {
    const ids = new Set<number>();
    for (const list of Object.values(bindings)) {
      for (const id of list) ids.add(id);
    }
    return ids;
  }, [bindings]);

  const knownEnvs = useMemo(
    () => Object.keys(options.eligibility ?? {}).filter(Boolean).sort(),
    [options.eligibility],
  );
  const eligibility = lookupEligibility(options.eligibility, environment);

  const validation = useMemo(
    () => validateStartForm(options, { versionIndex, bindings, params }),
    [options, versionIndex, bindings, params],
  );

  const digestChanged =
    startRun.error instanceof ApiError && startRun.error.code === 'change_run.digest_changed';

  function bindHost(roleName: string, deviceId: number) {
    startRun.reset();
    setBindings(prev => {
      const current = prev[roleName] ?? [];
      if (current.includes(deviceId)) return prev;
      return { ...prev, [roleName]: [...current, deviceId] };
    });
  }

  function unbindHost(roleName: string, deviceId: number) {
    startRun.reset();
    setBindings(prev => ({
      ...prev,
      [roleName]: (prev[roleName] ?? []).filter(id => id !== deviceId),
    }));
  }

  function moveHost(roleName: string, index: number, delta: -1 | 1) {
    startRun.reset();
    setBindings(prev => {
      const list = [...(prev[roleName] ?? [])];
      const next = index + delta;
      if (next < 0 || next >= list.length) return prev;
      [list[index], list[next]] = [list[next], list[index]];
      return { ...prev, [roleName]: list };
    });
  }

  function handleSubmit(event: FormEvent) {
    event.preventDefault();
    setTried(true);
    if (validation.hasError) return;
    const pair = options.version_pairs[versionIndex];

    const payloadParams: Record<string, string> = {};
    for (const param of formParams) {
      const raw = (params[param.name] ?? '').trim();
      if (raw !== '') payloadParams[param.name] = raw;
    }

    startRun.mutate(
      {
        digest: options.content_digest,
        from_version: pair?.from ?? '',
        to_version: pair?.to ?? '',
        bindings,
        params: payloadParams,
        environment: environment.trim(),
        note: note.trim(),
      },
      {
        onSuccess: created => {
          onClose();
          void navigate(`/change-skills/runs/${created.id}`);
        },
      },
    );
  }

  const availableDevices = options.devices.filter(d => !boundDeviceIds.has(d.id));
  const bindableCount = options.devices.filter(d => d.bindable && d.online).length;

  return (
    <form onSubmit={handleSubmit} noValidate className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center justify-between gap-2 rounded-lg border border-line bg-bg/60 px-3 py-2 text-xs">
        <div className="flex flex-wrap items-center gap-2">
          <code className="font-mono font-semibold text-fg">{options.skill_name}</code>
          <Badge tone="neutral">v{options.revision}</Badge>
          {options.component && <Badge tone="info">{options.component}</Badge>}
          <code className="font-mono text-dim">{shortDigest(options.content_digest)}</code>
        </div>
        {eligibility && (
          <Badge tone={eligibility.eligible ? 'ok' : 'neutral'}>
            <span className="inline-flex items-center gap-1">
              <ShieldCheck size={12} aria-hidden />
              {t('eligibility', { count: eligibility.successes })}
            </span>
          </Badge>
        )}
      </div>

      {(options.requires_version_pair || options.version_pairs.length > 0) && (
        <Field
          label={t('versionPair')}
          error={tried && validation.versionPair ? t('required') : undefined}
        >
          {control => (
            <Select
              value={options.version_pairs[versionIndex] ? String(versionIndex) : ''}
              onValueChange={val => {
                startRun.reset();
                setVersionIndex(Number(val));
              }}
            >
              <SelectTrigger {...control} data-autofocus className="font-mono">
                <SelectValue placeholder={t(options.requires_version_pair ? 'pickVersion' : 'versionPair')} />
              </SelectTrigger>
              <SelectContent>
                {options.version_pairs.map((pair, idx) => (
                  <SelectItem key={`${pair.from}-${pair.to}-${idx}`} value={String(idx)}>
                    <span className="font-mono">
                      {options.requires_version_pair ? `${pair.from} → ${pair.to}` : pair.from || pair.to}
                    </span>
                  </SelectItem>
                ))}
              </SelectContent>
            </Select>
          )}
        </Field>
      )}

      {/* Roles and host bindings */}
      <section className="flex flex-col gap-2.5">
        <div className="flex items-center justify-between gap-2">
          <span className="text-[13px] font-medium">{t('roles')}</span>
          {bindableCount === 0 && (
            <span className="text-xs text-warn">{t('noBindable')}</span>
          )}
        </div>

        <div className="flex flex-col gap-3">
          {sortedRoles.map(role => {
            const boundIds = bindings[role.name] ?? [];
            const minRequired = Math.max(1, role.min_nodes);
            const roleErr = validation.roles[role.name];
            const enough = boundIds.length >= minRequired;

            return (
              <div
                key={role.name}
                className="flex flex-col gap-2.5 rounded-lg border border-line bg-bg/40 p-3"
              >
                <div className="flex flex-wrap items-center gap-2">
                  <code className="font-mono text-[13px] font-semibold text-fg">{role.name}</code>
                  <Badge tone={enough ? 'ok' : 'warn'}>
                    {boundIds.length} / {t('minNodes', { count: minRequired })}
                  </Badge>
                  <span className="text-xs text-dim">#{role.order}</span>
                  {tried && roleErr === 'min_nodes' && (
                    <span className="text-xs text-bad">{t('minNodesNotMet')}</span>
                  )}
                  {tried && roleErr === 'unbindable' && (
                    <span className="text-xs text-bad">{t('unbindable')}</span>
                  )}
                </div>

                {boundIds.length > 0 && (
                  <ol className="m-0 flex list-none flex-col gap-1.5 p-0">
                    {boundIds.map((id, idx) => {
                      const dev = deviceById.get(id);
                      const unusable = !dev || !dev.bindable || !dev.online;
                      return (
                        <li
                          key={id}
                          className="flex items-center gap-2 rounded-md border border-line bg-panel px-2.5 py-1.5 text-[13px]"
                        >
                          <span className="w-5 text-xs tabular-nums text-dim">{idx + 1}.</span>
                          <Server size={13} aria-hidden className="shrink-0 text-muted" />
                          <span className="min-w-0 flex-1 truncate font-mono text-xs text-fg">
                            {dev?.name ?? `#${id}`}
                          </span>
                          {unusable && <Badge tone="bad">{t('unbindable')}</Badge>}
                          <div className="flex items-center gap-0.5">
                            <button
                              type="button"
                              aria-label={t('moveUp')}
                              disabled={idx === 0}
                              onClick={() => moveHost(role.name, idx, -1)}
                              className="motion-fast grid size-6 place-items-center rounded text-muted transition-colors hover:bg-panel-2 hover:text-fg disabled:opacity-35"
                            >
                              <ArrowUp size={12} aria-hidden />
                            </button>
                            <button
                              type="button"
                              aria-label={t('moveDown')}
                              disabled={idx === boundIds.length - 1}
                              onClick={() => moveHost(role.name, idx, 1)}
                              className="motion-fast grid size-6 place-items-center rounded text-muted transition-colors hover:bg-panel-2 hover:text-fg disabled:opacity-35"
                            >
                              <ArrowDown size={12} aria-hidden />
                            </button>
                            <button
                              type="button"
                              aria-label={t('removeHost')}
                              onClick={() => unbindHost(role.name, id)}
                              className="motion-fast grid size-6 place-items-center rounded text-muted transition-colors hover:bg-bad-soft hover:text-bad-text"
                            >
                              <Trash2 size={12} aria-hidden />
                            </button>
                          </div>
                        </li>
                      );
                    })}
                  </ol>
                )}

                {availableDevices.length > 0 && (
                  <div className="flex flex-col gap-1">
                    <span className="text-xs text-dim">{t('addHost')}</span>
                    <div className="ui-scroll flex max-h-36 flex-col gap-1 overflow-y-auto pr-0.5">
                      {availableDevices.map(dev => {
                        const usable = dev.bindable && dev.online;
                        // Each step a host cannot take repeats its reason: say each reason once.
                        const reasonLine = [...new Set((dev.reasons ?? [])
                          .map(r => formatHostReason(r, reasonText))
                          .filter(Boolean))]
                          .join(' · ');
                        return (
                          <button
                            key={dev.id}
                            type="button"
                            disabled={!usable}
                            onClick={() => bindHost(role.name, dev.id)}
                            className={
                              usable
                                ? 'motion-fast flex items-center gap-2 rounded-md border border-line bg-panel px-2.5 py-1.5 text-left text-xs transition-colors hover:border-accent-fg hover:bg-panel-2'
                                : 'flex cursor-not-allowed items-start gap-2 rounded-md border border-line/60 bg-panel/40 px-2.5 py-1.5 text-left text-xs opacity-55'
                            }
                          >
                            <Plus size={12} aria-hidden className={usable ? 'shrink-0 text-accent-fg' : 'mt-0.5 shrink-0 text-dim'} />
                            <div className="min-w-0 flex-1">
                              <div className="flex flex-wrap items-center gap-1.5">
                                <span className="font-mono text-fg">{dev.name}</span>
                                {!dev.online && <Badge tone="neutral">{t('offline')}</Badge>}
                                {!dev.bindable && <Badge tone="warn">{t('unbindable')}</Badge>}
                              </div>
                              {!usable && reasonLine && (
                                <p className="m-0 mt-0.5 text-[11px] leading-4 text-muted">{reasonLine}</p>
                              )}
                            </div>
                          </button>
                        );
                      })}
                    </div>
                  </div>
                )}
              </div>
            );
          })}
        </div>
      </section>

      {/* Parameters */}
      {formParams.length > 0 && (
        <section className="flex flex-col gap-2.5">
          <span className="text-[13px] font-medium">{t('params')}</span>
          <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
            {formParams.map(param => {
              const errCode = tried ? validation.params[param.name] : undefined;
              const errText = errCode === 'required'
                ? t('required')
                : errCode === 'invalid_int' || errCode === 'invalid_enum'
                  ? t('invalidInt')
                  : undefined;
              return (
                <ParamControl
                  key={param.name}
                  param={param}
                  value={params[param.name] ?? ''}
                  error={errText}
                  onChange={next => {
                    startRun.reset();
                    setParams(prev => ({ ...prev, [param.name]: next }));
                  }}
                />
              );
            })}
          </div>
        </section>
      )}

      {/* Environment & note */}
      <div className="grid grid-cols-1 gap-3 sm:grid-cols-2">
        <Field label={t('environment')}>
          {control => (
            <div className="flex flex-col gap-1.5">
              <Input
                {...control}
                maxLength={64}
                value={environment}
                onChange={event => {
                  startRun.reset();
                  setEnvironment(event.target.value);
                }}
                placeholder="prod / staging"
              />
              {knownEnvs.length > 0 && (
                <ToggleChips
                  single
                  aria-label={t('environment')}
                  value={knownEnvs.includes(environment) ? [environment] : []}
                  options={knownEnvs.map(env => ({ value: env, label: env }))}
                  onChange={([picked]) => {
                    startRun.reset();
                    setEnvironment(picked ?? '');
                  }}
                />
              )}
            </div>
          )}
        </Field>

        <Field label={t('note')}>
          {control => (
            <Textarea
              {...control}
              rows={2}
              maxLength={500}
              value={note}
              onChange={event => {
                startRun.reset();
                setNote(event.target.value);
              }}
            />
          )}
        </Field>
      </div>

      {startRun.isError && (
        <p role="alert" className="ui-reveal m-0 rounded-lg border border-bad-line bg-bad-soft px-3 py-2 text-[13px] text-bad-text">
          {digestChanged ? t('digestChanged') : startRun.error.message}
        </p>
      )}

      <DialogFooter>
        <Button disabled={startRun.isPending} onClick={onClose}>
          {tu('dialog.cancel')}
        </Button>
        {digestChanged ? (
          <Button
            variant="primary"
            onClick={() => {
              startRun.reset();
              onClose();
              onReloadSkill?.();
            }}
          >
            <RefreshCw size={13} aria-hidden />
            {t('reopen')}
          </Button>
        ) : (
          <Button type="submit" variant="primary" disabled={startRun.isPending}>
            {startRun.isPending ? <Spinner /> : <Play size={13} aria-hidden />}
            {t('submit')}
          </Button>
        )}
      </DialogFooter>
    </form>
  );
}

export function StartRunDialog({
  revisionId,
  open,
  onOpenChange,
  onReloadSkill,
}: {
  revisionId: number;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  onReloadSkill?: () => void;
}) {
  const { t } = useTranslation(['changeRuns', 'common']);
  const options = useRunOptions(revisionId, open);

  useEffect(() => {
    if (open) {
      void options.refetch();
    }
    // Refetch on open so eligibility and online hosts stay current.
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [open, revisionId]);

  return (
    <Dialog open={open} onOpenChange={onOpenChange}>
      <DialogContent size="lg" align="top" title={t('changeRuns:start.title')}>
        {options.isPending ? (
          <SkeletonRows rows={5} />
        ) : options.isError || !options.data ? (
          <EmptyState
            tone="bad"
            title={options.error?.message || t('common:pageLoadFailed')}
            action={
              <Button size="sm" onClick={() => void options.refetch()}>
                {t('common:retry')}
              </Button>
            }
          />
        ) : (
          <StartRunForm
            key={`${options.data.revision_id}:${options.data.content_digest}`}
            options={options.data}
            revisionId={revisionId}
            onClose={() => onOpenChange(false)}
            onReloadSkill={onReloadSkill}
          />
        )}
      </DialogContent>
    </Dialog>
  );
}
