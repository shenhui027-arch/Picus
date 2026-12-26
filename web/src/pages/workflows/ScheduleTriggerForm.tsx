import { AlertCircle, CalendarClock, CheckCircle2 } from 'lucide-react';
import { useEffect, useMemo, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatClock } from '../../lib/format';
import { useTimezone } from '../../lib/session';
import { Input, Segmented, Select, SelectContent, SelectItem, SelectTrigger, SelectValue, Spinner, ToggleChips } from '../../ui';
import { intervals, useIntervalLabel } from '../inspections/parts';
import { useCronPreview, type CronPreviewResponse, type Trigger } from './api';
import { Row } from './fields';
import { limits } from './model';

export const CRON_PRESETS = [
  { key: 'daily0830', cron: '30 8 * * *' },
  { key: 'weekday0900', cron: '0 9 * * 1-5' },
  { key: 'monday0900', cron: '0 9 * * 1' },
  { key: 'monthly1st0900', cron: '0 9 1 * *' },
] as const;

const COMMON_TIMEZONES = [
  'Asia/Shanghai',
  'Asia/Tokyo',
  'Asia/Singapore',
  'Asia/Hong_Kong',
  'UTC',
  'Europe/London',
  'Europe/Berlin',
  'America/New_York',
  'America/Los_Angeles',
] as const;

type ScheduleMode = 'interval' | 'cron';

export function ScheduleTriggerForm({
  trigger,
  onChange,
  error,
  disabled,
}: {
  trigger: Trigger;
  onChange: (trigger: Trigger) => void;
  error: (field: string) => string | undefined;
  disabled?: boolean;
}) {
  const { t } = useTranslation('workflows');
  const siteTimezone = useTimezone();
  const interval = useIntervalLabel();
  const cronPreview = useCronPreview();

  const initialMode: ScheduleMode = trigger.cron?.trim() ? 'cron' : 'interval';
  const [mode, setMode] = useState<ScheduleMode>(initialMode);
  const [preview, setPreview] = useState<CronPreviewResponse | null>(null);
  const [previewError, setPreviewError] = useState<string | null>(null);

  // Sync mode bidirectionally if an external restore/copilot changes the trigger shape,
  // without kicking the user out of cron mode while clearing the cron input text.
  const hasCron = Boolean(trigger.cron?.trim());
  const isIntervalTrigger = !hasCron && (trigger.cron === undefined || trigger.interval_minutes !== undefined);
  useEffect(() => {
    if (hasCron && mode !== 'cron') setMode('cron');
    else if (isIntervalTrigger && mode !== 'interval') setMode('interval');
  }, [hasCron, isIntervalTrigger, mode]);

  const mutatePreviewRef = useRef(cronPreview.mutate);
  mutatePreviewRef.current = cronPreview.mutate;

  const cronExpr = trigger.cron ?? '';
  const tzValue = trigger.timezone ?? '';
  const effectiveTz = tzValue.trim() || siteTimezone || 'UTC';

  useEffect(() => {
    if (mode !== 'cron') {
      setPreview(null);
      setPreviewError(null);
      return;
    }
    const trimmed = cronExpr.trim();
    if (!trimmed) {
      setPreview(null);
      setPreviewError(null);
      return;
    }
    let cancelled = false;
    const timer = window.setTimeout(() => {
      mutatePreviewRef.current(
        { cron: trimmed, timezone: tzValue.trim() || undefined, count: 5 },
        {
          onSuccess: result => {
            if (cancelled) return;
            setPreview(result);
            setPreviewError(null);
          },
          onError: err => {
            if (cancelled) return;
            setPreview(null);
            setPreviewError(err instanceof Error ? err.message : t('trigger.cronPreviewFailed'));
          },
        },
      );
    }, 280);
    return () => {
      cancelled = true;
      window.clearTimeout(timer);
    };
  }, [mode, cronExpr, tzValue, t]);

  const timezoneOptions = useMemo(() => {
    const list = new Set<string>(COMMON_TIMEZONES);
    if (siteTimezone) list.add(siteTimezone);
    if (tzValue.trim()) list.add(tzValue.trim());
    return [...list];
  }, [siteTimezone, tzValue]);

  const switchMode = (next: ScheduleMode) => {
    if (next === mode) return;
    setMode(next);
    if (next === 'cron') {
      const { interval_minutes: _unused, ...rest } = trigger;
      onChange({
        ...rest,
        type: 'schedule',
        cron: trigger.cron?.trim() || CRON_PRESETS[0].cron,
        timezone: trigger.timezone || siteTimezone || undefined,
      });
    } else {
      const { cron: _unused, ...rest } = trigger;
      onChange({
        ...rest,
        type: 'schedule',
        interval_minutes: trigger.interval_minutes || 60,
      });
    }
  };

  const minutes = trigger.interval_minutes;
  const siteDefaultOption = '\u0000';

  return (
    <div className="flex flex-col gap-3.5">
      <Row label={t('trigger.scheduleMode')}>
        {() => (
          <Segmented<ScheduleMode>
            label={t('trigger.scheduleMode')}
            value={mode}
            onChange={value => { if (!disabled) switchMode(value); }}
            options={[
              { value: 'interval', label: t('trigger.modeInterval') },
              { value: 'cron', label: t('trigger.modeCron') },
            ]}
          />
        )}
      </Row>

      {mode === 'interval' ? (
        <Row label={t('trigger.interval')} error={error('interval_minutes')}>
          {control => (
            <div className="flex flex-col gap-2">
              <ToggleChips
                single
                aria-label={t('trigger.interval')}
                disabled={disabled}
                options={intervals.map(value => ({ value: String(value), label: interval(value) }))}
                value={minutes !== undefined ? [String(minutes)] : []}
                onChange={([value]) => {
                  const { cron: _unused, ...rest } = trigger;
                  onChange({ ...rest, type: 'schedule', interval_minutes: Number(value) });
                }}
              />
              <div className="flex items-center gap-2">
                <Input
                  {...control}
                  type="number"
                  inputMode="numeric"
                  min={limits.intervalMin}
                  max={limits.intervalMax}
                  disabled={disabled}
                  className="w-28 tabular-nums"
                  value={minutes === undefined || Number.isNaN(minutes) ? '' : String(minutes)}
                  onChange={event => {
                    const { cron: _unused, ...rest } = trigger;
                    onChange({
                      ...rest,
                      type: 'schedule',
                      interval_minutes: event.target.value === '' ? Number.NaN : Math.floor(Number(event.target.value)),
                    });
                  }}
                />
                <span className="text-[13px] text-muted">{t('trigger.minutes')}</span>
              </div>
            </div>
          )}
        </Row>
      ) : (
        <div className="ui-reveal flex flex-col gap-3">
          <Row label={t('trigger.cronPresets')}>
            {() => (
              <ToggleChips
                single
                aria-label={t('trigger.cronPresets')}
                disabled={disabled}
                options={CRON_PRESETS.map(preset => ({
                  value: preset.cron,
                  label: t(`trigger.cronPreset.${preset.key}`),
                }))}
                value={CRON_PRESETS.some(p => p.cron === cronExpr.trim()) ? [cronExpr.trim()] : []}
                onChange={([value]) => {
                  const { interval_minutes: _unused, ...rest } = trigger;
                  onChange({ ...rest, type: 'schedule', cron: value });
                }}
              />
            )}
          </Row>

          <Row label={t('trigger.cronExpr')} tip={t('trigger.cronTip')} error={error('cron')}>
            {control => (
              <Input
                {...control}
                disabled={disabled}
                spellCheck={false}
                placeholder="30 8 * * *"
                className="font-mono text-xs"
                value={cronExpr}
                onChange={event => {
                  const { interval_minutes: _unused, ...rest } = trigger;
                  onChange({ ...rest, type: 'schedule', cron: event.target.value });
                }}
              />
            )}
          </Row>

          <Row label={t('trigger.timezone')} optional error={error('timezone')}>
            {control => (
              <Select
                value={tzValue.trim() || siteDefaultOption}
                disabled={disabled}
                onValueChange={next => onChange({ ...trigger, timezone: next === siteDefaultOption ? undefined : next })}
              >
                <SelectTrigger {...control} className="font-mono text-xs">
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value={siteDefaultOption} className="text-muted">
                    {t('trigger.siteTimezone', { timezone: siteTimezone || 'UTC' })}
                  </SelectItem>
                  {timezoneOptions.map(zone => (
                    <SelectItem key={zone} value={zone} className="font-mono text-xs">
                      {zone}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            )}
          </Row>

          <div className="rounded-lg border border-line bg-bg/50 px-3 py-2.5 text-xs">
            <div className="flex items-center justify-between gap-2">
              <span className="inline-flex items-center gap-1.5 font-medium text-muted">
                <CalendarClock size={13} aria-hidden className="text-accent-fg" />
                {t('trigger.cronPreviewTitle')}
              </span>
              {cronPreview.isPending && <Spinner size={12} />}
              {!cronPreview.isPending && preview?.valid && (
                <span className="inline-flex items-center gap-1 text-[11px] text-ok">
                  <CheckCircle2 size={12} aria-hidden />
                  {preview.timezone || effectiveTz}
                </span>
              )}
            </div>

            {previewError && (
              <p role="alert" className="m-0 mt-1.5 flex items-start gap-1.5 text-bad-text">
                <AlertCircle size={13} aria-hidden className="mt-0.5 shrink-0" />
                <span>{previewError}</span>
              </p>
            )}

            {!previewError && preview && !preview.valid && (
              <p role="alert" className="m-0 mt-1.5 flex items-start gap-1.5 text-bad-text">
                <AlertCircle size={13} aria-hidden className="mt-0.5 shrink-0" />
                <span>{preview.error || t('issue.bad_cron')}</span>
              </p>
            )}

            {!previewError && preview?.valid && preview.next_runs.length > 0 && (
              <ol className="m-0 mt-2 flex list-none flex-col gap-1 p-0 font-mono text-[11px] tabular-nums text-fg">
                {preview.next_runs.map((iso, index) => (
                  <li key={iso} className="flex items-center justify-between gap-2 rounded bg-panel/60 px-2 py-1">
                    <span className="text-dim">#{index + 1}</span>
                    <span>{formatClock(iso, preview.timezone || effectiveTz, true)}</span>
                  </li>
                ))}
              </ol>
            )}

            {!cronPreview.isPending && !preview && !previewError && (
              <p className="m-0 mt-1.5 text-[11px] text-dim">{t('trigger.cronPreviewEmpty')}</p>
            )}
          </div>
        </div>
      )}
    </div>
  );
}
