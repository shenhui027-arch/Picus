import { useTranslation } from 'react-i18next';
import { Badge, type Tone } from '../../ui';
import type { RevisionStatus } from './api';

const statusTones: Record<RevisionStatus, Tone> = {
  draft: 'info',
  published: 'ok',
  archived: 'neutral',
};

export function RevisionStatusBadge({ status }: { status: RevisionStatus }) {
  const { t } = useTranslation('changeSkills', { keyPrefix: 'status' });
  return <Badge tone={statusTones[status] ?? 'neutral'}>{t(status, { defaultValue: status })}</Badge>;
}

export function ExecutableBadge({ executable }: { executable: boolean }) {
  const { t } = useTranslation('changeSkills', { keyPrefix: 'list' });
  return (
    <Badge tone={executable ? 'ok' : 'warn'}>
      {executable ? t('executable') : t('notExecutable')}
    </Badge>
  );
}

const outcomeTones: Record<string, Tone> = {
  success: 'ok',
  failed: 'bad',
  partial: 'warn',
};

export function OutcomeBadge({ outcome }: { outcome?: string }) {
  const { t } = useTranslation('changeSkills', { keyPrefix: 'detail.outcome' });
  if (!outcome) return null;
  return (
    <Badge tone={outcomeTones[outcome] ?? 'neutral'}>
      {t(outcome, { defaultValue: outcome })}
    </Badge>
  );
}

export function FindingCountBadges({
  errors,
  warnings,
  onClick,
}: {
  errors: number;
  warnings: number;
  onClick?: () => void;
}) {
  const { t } = useTranslation('changeSkills', { keyPrefix: 'list' });
  if (errors <= 0 && warnings <= 0) return null;
  const content = (
    <span className="inline-flex flex-wrap items-center gap-1.5">
      {errors > 0 && <Badge tone="bad">{t('errors', { count: errors })}</Badge>}
      {warnings > 0 && <Badge tone="warn">{t('warnings', { count: warnings })}</Badge>}
    </span>
  );
  if (!onClick) return content;
  return (
    <button
      type="button"
      onClick={onClick}
      className="inline-flex items-center rounded focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-accent-fg"
    >
      {content}
    </button>
  );
}
