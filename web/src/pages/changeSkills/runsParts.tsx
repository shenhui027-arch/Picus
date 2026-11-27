import { Check, CircleHelp, Clock, LoaderCircle, X } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Badge, type Tone } from '../../ui';
import type { ApprovalClass, HostReason, RunStatus, StepStatus } from './runsApi';

const runStatusTones: Record<RunStatus, Tone> = {
  prechecking: 'info',
  precheck_failed: 'bad',
  ready: 'info',
  running: 'info',
  paused: 'warn',
  unknown: 'warn',
  failed: 'bad',
  succeeded: 'ok',
  cancelled: 'neutral',
  expired: 'neutral',
  rolling_back: 'info',
  rolled_back: 'neutral',
  rollback_failed: 'bad',
  manual: 'warn',
};

export function RunStatusBadge({ status }: { status: RunStatus }) {
  const { t } = useTranslation('changeRuns', { keyPrefix: 'status' });
  return (
    <Badge tone={runStatusTones[status] ?? 'neutral'}>
      {t(status, { defaultValue: status })}
    </Badge>
  );
}

const stepStatusTones: Record<StepStatus, Tone> = {
  waiting: 'neutral',
  awaiting_approval: 'warn',
  approved: 'info',
  dispatched: 'info',
  succeeded: 'ok',
  failed: 'bad',
  unknown: 'warn',
  refused: 'bad',
  skipped: 'neutral',
  cancelled: 'neutral',
  expired: 'neutral',
  superseded: 'neutral',
};

export function StepStatusBadge({ status }: { status: StepStatus }) {
  const { t } = useTranslation('changeRuns', { keyPrefix: 'stepStatus' });
  return (
    <Badge tone={stepStatusTones[status] ?? 'neutral'}>
      <span className="inline-flex items-center gap-1">
        {status === 'dispatched' && <LoaderCircle size={11} aria-hidden className="animate-spin" />}
        {status === 'succeeded' && <Check size={11} aria-hidden />}
        {(status === 'failed' || status === 'refused') && <X size={11} aria-hidden />}
        {status === 'unknown' && <CircleHelp size={11} aria-hidden />}
        {status === 'awaiting_approval' && <Clock size={11} aria-hidden />}
        <span>{t(status, { defaultValue: status })}</span>
      </span>
    </Badge>
  );
}

const classTones: Record<ApprovalClass, Tone> = {
  root: 'bad',
  package: 'warn',
  config: 'warn',
  restart: 'warn',
};

export function ApprovalClassBadges({ classes }: { classes?: string[] }) {
  const { t } = useTranslation('changeRuns', { keyPrefix: 'classes' });
  if (!classes || classes.length === 0) return null;
  return (
    <span className="inline-flex flex-wrap items-center gap-1">
      {classes.map(cls => (
        <Badge key={cls} tone={classTones[cls as ApprovalClass] ?? 'warn'}>
          {t(cls, { defaultValue: cls })}
        </Badge>
      ))}
    </span>
  );
}

/** Translates a changerun reason code and optional Edge/scope detail into the active language. */
export function useReasonText(): (reason?: string, detail?: string) => string {
  const { t, i18n } = useTranslation(['changeRuns', 'actions']);
  return (reason, detail) => {
    if (!reason && !detail) return '';
    const base = reason ? t(`changeRuns:reasons.${reason}`, { defaultValue: reason }) : '';
    if (!detail) return base;
    const [refusalKey, param] = detail.split(':');
    const detailText = refusalKey === 'invalid_params' && param
      ? t('actions:refused.invalid_params', {
          param: t(`actions:params.${param}.label`, { defaultValue: param }),
        })
      : t(`actions:refused.${refusalKey}`, { defaultValue: detail });
    if (reason === 'not_allowed' && i18n.exists(`actions:refused.${refusalKey}`)) return detailText;
    return base && detailText !== base ? `${base}（${detailText}）` : detailText || base;
  };
}

export function formatHostReason(
  item: HostReason,
  translate: (reason?: string, detail?: string) => string,
): string {
  return translate(item.reason, item.detail);
}
