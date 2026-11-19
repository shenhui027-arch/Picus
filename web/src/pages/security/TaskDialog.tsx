import { Check as CheckIcon, Search } from 'lucide-react';
import { useId, useMemo, useState, type FormEvent, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { ApiError } from '../../lib/api';
import {
  Badge, Button, ConfirmDialog, Dialog, DialogContent, Field, Input, Select, SelectContent, SelectItem,
  SelectTrigger, SelectValue, Spinner, Switch, Tabs, TabsList, TabsTrigger, toast,
} from '../../ui';
import { cx } from '../../ui/cx';
import { Expand } from '../mcp/parts';
import {
  categories, useDeleteTask, useOverview, useRules, useSaveTask,
  type Task, type TaskInput,
} from './api';
import { CategoryLabel, scanTone, taskIntervalPresets, useRuleText, useTaskIntervalLabel } from './parts';

function Toggle({ on, onToggle, children, invalid }: { on: boolean; onToggle: () => void; children: ReactNode; invalid?: boolean }) {
  return (
    <button
      type="button"
      role="checkbox"
      aria-checked={on}
      onClick={onToggle}
      className={cx(
        'motion-fast inline-flex h-8 min-w-0 items-center gap-2 rounded-lg border px-2.5 text-left text-[13px] transition-[background-color,border-color,color,transform] active:scale-[0.98]',
        on
          ? 'border-accent bg-accent-soft text-accent-text'
          : invalid
            ? 'border-bad text-fg hover:bg-panel-2'
            : 'border-line-strong text-fg hover:bg-panel-2',
      )}
    >
      <span
        aria-hidden
        className={cx(
          'motion-fast grid size-3.5 shrink-0 place-items-center rounded-[4px] border transition-colors',
          on ? 'border-accent-fg bg-accent-fg text-bg' : 'border-dim',
        )}
      >
        <CheckIcon
          size={10}
          strokeWidth={3}
          className={cx('motion-fast transition-[opacity,transform]', on ? 'scale-100 opacity-100' : 'scale-50 opacity-0')}
        />
      </span>
      {children}
    </button>
  );
}

function toggleSet<T>(set: Set<T>, value: T): Set<T> {
  const next = new Set(set);
  if (!next.delete(value)) next.add(value);
  return next;
}

const isPreset = (minutes: number): boolean =>
  (taskIntervalPresets as readonly number[]).includes(minutes);

export function TaskDialog({
  open,
  task,
  onClose,
}: {
  open: boolean;
  task?: Task;
  onClose: () => void;
}) {
  const { t } = useTranslation('security');
  const intervalLabel = useTaskIntervalLabel();
  const ruleText = useRuleText();
  const overview = useOverview();
  const rulesQuery = useRules();
  const saveTask = useSaveTask();
  const deleteTask = useDeleteTask();

  const formId = useId();
  const enabledId = useId();

  const initialInterval = task?.interval_minutes ?? 30;
  const [name, setName] = useState(task?.name ?? '');
  const [intervalChoice, setIntervalChoice] = useState<string>(() =>
    isPreset(initialInterval) ? String(initialInterval) : 'custom',
  );
  const [customMinutes, setCustomMinutes] = useState<string>(() =>
    isPreset(initialInterval) ? '60' : String(initialInterval),
  );
  const [allDevices, setAllDevices] = useState(!task || task.device_ids.length === 0);
  const [deviceIds, setDeviceIds] = useState<Set<number>>(() => new Set(task?.device_ids ?? []));
  const [allRules, setAllRules] = useState(!task || task.rule_ids.length === 0);
  const [ruleIds, setRuleIds] = useState<Set<string>>(() => new Set(task?.rule_ids ?? []));
  const [ruleSearch, setRuleSearch] = useState('');
  const [enabled, setEnabled] = useState(task?.enabled ?? true);
  const [tried, setTried] = useState(false);
  const [deleting, setDeleting] = useState(false);

  const devices = useMemo(() => overview.data?.devices ?? [], [overview.data]);
  const liveDeviceIds = useMemo(
    () => (overview.data ? new Set(overview.data.devices.map(d => d.device_id)) : null),
    [overview.data],
  );
  const validDeviceIds = useMemo(
    () => (liveDeviceIds ? [...deviceIds].filter(id => liveDeviceIds.has(id)) : [...deviceIds]),
    [deviceIds, liveDeviceIds],
  );
  const staleDeviceIds = useMemo(
    () => (liveDeviceIds ? [...deviceIds].filter(id => !liveDeviceIds.has(id)) : []),
    [deviceIds, liveDeviceIds],
  );

  const scannableRules = useMemo(
    () => (rulesQuery.data?.items ?? []).filter(item => !item.covered_by),
    [rulesQuery.data],
  );
  const liveRuleIds = useMemo(
    () => (rulesQuery.data ? new Set(scannableRules.map(item => item.id)) : null),
    [rulesQuery.data, scannableRules],
  );
  const validRuleIds = useMemo(
    () => (liveRuleIds ? [...ruleIds].filter(id => liveRuleIds.has(id)) : [...ruleIds]),
    [ruleIds, liveRuleIds],
  );

  const groupedRules = useMemo(() => {
    const needle = ruleSearch.trim().toLowerCase();
    return categories
      .map(cat => ({
        category: cat,
        items: scannableRules.filter(item => {
          if (item.category !== cat) return false;
          if (!needle) return true;
          const text = ruleText(item.id, item.category);
          return (
            item.id.toLowerCase().includes(needle) ||
            text.title.toLowerCase().includes(needle) ||
            text.desc.toLowerCase().includes(needle)
          );
        }),
      }))
      .filter(group => group.items.length > 0);
  }, [scannableRules, ruleSearch, ruleText]);

  const resolvedMinutes = intervalChoice === 'custom' ? Number(customMinutes.trim()) : Number(intervalChoice);
  const invalidInterval = intervalChoice === 'custom' && (
    customMinutes.trim() === '' ||
    !Number.isInteger(resolvedMinutes) ||
    resolvedMinutes < 5 ||
    resolvedMinutes > 10080
  );

  const missingName = !name.trim();
  const missingDevices = !allDevices && validDeviceIds.length === 0;
  const missingRules = !allRules && validRuleIds.length === 0;

  const submit = (event: FormEvent) => {
    event.preventDefault();
    setTried(true);
    if (missingName || invalidInterval || missingDevices || missingRules) return;
    const input: TaskInput = {
      name: name.trim(),
      enabled,
      interval_minutes: resolvedMinutes,
      device_ids: allDevices ? [] : validDeviceIds,
      rule_ids: allRules ? [] : validRuleIds,
    };
    saveTask.mutate(
      { id: task?.id, input },
      {
        onSuccess: () => {
          toast({ title: t(task ? 'taskDialog.saved' : 'taskDialog.created', { name: input.name }), tone: 'ok' });
          onClose();
        },
      },
    );
  };

  return (
    <Dialog open={open} onOpenChange={next => { if (!next && !saveTask.isPending) onClose(); }}>
      <DialogContent size="lg" align="top" title={t(task ? 'taskDialog.editTitle' : 'taskDialog.createTitle')}>
        <form id={formId} onSubmit={submit} noValidate className="flex flex-col gap-4">
          <Field label={t('taskDialog.name')} error={tried && missingName ? t('taskDialog.required') : undefined}>
            {control => (
              <Input
                {...control}
                data-autofocus
                autoFocus
                maxLength={100}
                value={name}
                onChange={event => setName(event.target.value)}
                placeholder={t('taskDialog.namePlaceholder')}
              />
            )}
          </Field>

          <div className="flex flex-wrap items-start gap-x-6 gap-y-3">
            <div className="w-52">
              <Field label={t('taskDialog.interval')}>
                {control => (
                  <Select value={intervalChoice} onValueChange={setIntervalChoice}>
                    <SelectTrigger {...control}><SelectValue /></SelectTrigger>
                    <SelectContent>
                      {taskIntervalPresets.map(minutes => (
                        <SelectItem key={minutes} value={String(minutes)}>
                          {intervalLabel(minutes)}
                        </SelectItem>
                      ))}
                      <SelectItem value="custom">{t('taskDialog.customInterval')}</SelectItem>
                    </SelectContent>
                  </Select>
                )}
              </Field>
            </div>

            {intervalChoice === 'custom' && (
              <div className="ui-reveal w-48">
                <Field
                  label={t('taskDialog.customMinutesLabel')}
                  error={tried && invalidInterval ? t('taskDialog.invalidInterval') : undefined}
                >
                  {control => (
                    <Input
                      {...control}
                      type="number"
                      min={5}
                      max={10080}
                      step={1}
                      value={customMinutes}
                      onChange={event => setCustomMinutes(event.target.value)}
                    />
                  )}
                </Field>
              </div>
            )}

            <div className="flex h-8 items-center gap-2 self-end">
              <Switch id={enabledId} checked={enabled} onCheckedChange={setEnabled} />
              <label htmlFor={enabledId} className="cursor-pointer select-none text-[13px]">{t('taskDialog.enabled')}</label>
            </div>
          </div>

          <div className="flex flex-col gap-2">
            <span className="text-[13px] font-medium">{t('taskDialog.devices')}</span>
            <Tabs value={allDevices ? 'all' : 'some'} onValueChange={value => setAllDevices(value === 'all')}>
              <TabsList aria-label={t('taskDialog.devices')}>
                <TabsTrigger value="all">{t('tasks.scopeAllDevices')}</TabsTrigger>
                <TabsTrigger value="some">{t('taskDialog.someDevices')}</TabsTrigger>
              </TabsList>
            </Tabs>
            <Expand open={!allDevices}>
              <div className="flex flex-col gap-1.5 pt-1">
                {overview.isPending && <span className="ui-skeleton h-8 w-48 rounded-lg" />}
                {overview.isError && <p role="alert" className="m-0 text-[13px] text-bad">{overview.error.message}</p>}
                {overview.data && devices.length === 0 && (
                  <p className="m-0 text-[13px] text-muted">{t('taskDialog.noDevices')}</p>
                )}
                <div className="flex max-h-40 flex-wrap gap-2 overflow-y-auto">
                  {devices.map(device => (
                    <Toggle
                      key={device.device_id}
                      on={deviceIds.has(device.device_id)}
                      invalid={tried && missingDevices}
                      onToggle={() => setDeviceIds(toggleSet(deviceIds, device.device_id))}
                    >
                      <span className="truncate font-mono text-xs">{device.device_name}</span>
                      {device.status !== 'ok' && device.status !== 'pending' && (
                        <Badge tone={scanTone[device.status]}>{t(`scan.${device.status}`)}</Badge>
                      )}
                    </Toggle>
                  ))}
                  {staleDeviceIds.map(id => (
                    <Toggle key={id} on invalid onToggle={() => setDeviceIds(toggleSet(deviceIds, id))}>
                      <span className="font-mono text-xs">#{id}</span>
                      <Badge tone="warn">{t('taskDialog.removedDevice')}</Badge>
                    </Toggle>
                  ))}
                </div>
                {tried && missingDevices && (
                  <p role="alert" className="ui-reveal m-0 text-xs text-bad">{t('taskDialog.pickDevice')}</p>
                )}
              </div>
            </Expand>
          </div>

          <div className="flex flex-col gap-2">
            <span className="text-[13px] font-medium">{t('taskDialog.rules')}</span>
            <Tabs value={allRules ? 'all' : 'some'} onValueChange={value => setAllRules(value === 'all')}>
              <TabsList aria-label={t('taskDialog.rules')}>
                <TabsTrigger value="all">{t('tasks.scopeAllRules')}</TabsTrigger>
                <TabsTrigger value="some">{t('taskDialog.someRules')}</TabsTrigger>
              </TabsList>
            </Tabs>
            <Expand open={!allRules}>
              <div className="flex flex-col gap-2.5 pt-1">
                <div className="relative max-w-[260px]">
                  <Search size={14} aria-hidden className="pointer-events-none absolute left-2.5 top-1/2 -translate-y-1/2 text-dim" />
                  <Input
                    type="search"
                    aria-label={t('taskDialog.searchRules')}
                    placeholder={t('taskDialog.searchRules')}
                    value={ruleSearch}
                    onChange={event => setRuleSearch(event.target.value)}
                    className="pl-8 [&::-webkit-search-cancel-button]:appearance-none"
                  />
                </div>
                {rulesQuery.isPending && <span className="ui-skeleton h-8 w-56 rounded-lg" />}
                {rulesQuery.isError && <p role="alert" className="m-0 text-[13px] text-bad">{rulesQuery.error.message}</p>}
                {rulesQuery.data && groupedRules.length === 0 && (
                  <p className="m-0 text-[13px] text-muted">{t('rules.empty')}</p>
                )}
                <div className="flex max-h-56 flex-col gap-2.5 overflow-y-auto pr-1">
                  {groupedRules.map(group => (
                    <div key={group.category} className="flex flex-col gap-1.5">
                      <CategoryLabel category={group.category} className="text-xs font-medium" />
                      <div className="flex flex-wrap gap-2">
                        {group.items.map(rule => (
                          <Toggle
                            key={rule.id}
                            on={ruleIds.has(rule.id)}
                            invalid={tried && missingRules}
                            onToggle={() => setRuleIds(toggleSet(ruleIds, rule.id))}
                          >
                            <span className="truncate">{ruleText(rule.id, rule.category).title}</span>
                            {!rule.enabled && <Badge tone="neutral">{t('taskDialog.ruleOff')}</Badge>}
                          </Toggle>
                        ))}
                      </div>
                    </div>
                  ))}
                </div>
                {tried && missingRules && (
                  <p role="alert" className="ui-reveal m-0 text-xs text-bad">{t('taskDialog.pickRule')}</p>
                )}
              </div>
            </Expand>
          </div>

          {saveTask.isError && (
            <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">{saveTask.error.message}</p>
          )}
        </form>

        <div className="mt-1 flex items-center gap-2">
          {task && (
            <Button variant="danger" disabled={saveTask.isPending} onClick={() => setDeleting(true)}>
              {t('tasks.deleteConfirm')}
            </Button>
          )}
          <span className="flex-1" />
          <Button disabled={saveTask.isPending} onClick={onClose}>{t('taskDialog.cancel')}</Button>
          <Button type="submit" form={formId} variant="primary" disabled={saveTask.isPending}>
            {saveTask.isPending && <Spinner />}
            {t(task ? 'taskDialog.save' : 'taskDialog.create')}
          </Button>
        </div>

        {task && (
          <ConfirmDialog
            open={deleting}
            onOpenChange={next => { if (!deleteTask.isPending) setDeleting(next); }}
            title={t('tasks.deleteTitle', { name: task.name })}
            confirm={t('tasks.deleteConfirm')}
            pending={deleteTask.isPending}
            onConfirm={() => {
              deleteTask.mutate(task.id, {
                onSuccess: () => {
                  toast({ title: t('tasks.deleted', { name: task.name }), tone: 'ok' });
                  setDeleting(false);
                  onClose();
                },
                onError: err => toast({ title: err.message, tone: err instanceof ApiError && err.status === 409 ? 'warn' : 'bad' }),
              });
            }}
          >
            {t('tasks.deleteText')}
          </ConfirmDialog>
        )}
      </DialogContent>
    </Dialog>
  );
}
