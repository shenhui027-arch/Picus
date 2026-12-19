import { Eye, EyeOff } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { formatNumber } from '../../lib/format';
import { Badge, Button, InfoTip, Spinner, Tooltip } from '../../ui';
import type { AnomalyInfo } from './api';

const dash = <span className="text-dim">—</span>;

/** "影子运行" badge for an anomaly rule whose alerts are only counted. */
export function ShadowBadge({ anomaly }: { anomaly?: AnomalyInfo | null }) {
  const { t } = useTranslation('alertrules');
  if (anomaly?.mode !== 'shadow') return null;
  const held = anomaly.shadow_isolation?.ok === false;
  return (
    <Tooltip content={t(held ? 'noise.heldHint' : 'noise.shadowNote')}>
      <span tabIndex={0} className="inline-flex rounded">
        <Badge tone={held ? 'warn' : 'info'}>{t(held ? 'noise.held' : 'noise.shadow')}</Badge>
      </span>
    </Tooltip>
  );
}

function ShadowNote({ isolation }: { isolation?: AnomalyInfo['shadow_isolation'] }) {
  const { t } = useTranslation('alertrules');
  // What shadow running means is on the badge; only a rule whose alerts are held back gets a note of its own.
  if (isolation?.ok !== false) return null;
  const receivers = isolation.receivers ?? [];
  return (
    <p role="status" className="m-0 rounded-md border border-warn/30 bg-warn-soft/40 px-2.5 py-2 text-xs leading-5 text-fg">
      {receivers.length > 0
        ? t('noise.heldReceivers', { receivers: receivers.join(t('noise.receiverSeparator')) })
        : t('noise.heldOther', { reason: isolation.reason })}
    </p>
  );
}

/**
 * How loud an anomaly rule has been, and whether it runs in shadow. The numbers come from incidents,
 * their investigations and the shadow firings Picus already keeps; nothing here is collected for it.
 */
export function AnomalyNoiseCard({ anomaly, canChange, changing, onModeChange }: {
  anomaly: AnomalyInfo;
  canChange: boolean;
  changing: boolean;
  onModeChange: (mode: 'active' | 'shadow') => void;
}) {
  const { t } = useTranslation('alertrules');
  const shadow = anomaly.mode === 'shadow';
  const noise = anomaly.noise;
  const button = (
    <Button size="sm" disabled={!canChange || changing} onClick={() => onModeChange(shadow ? 'active' : 'shadow')}>
      {changing ? <Spinner /> : shadow ? <Eye size={13} aria-hidden /> : <EyeOff size={13} aria-hidden />}
      {t(shadow ? 'noise.goLive' : 'noise.toShadow')}
    </Button>
  );

  if (!noise && !shadow) {
    return (
      <section aria-label={t('noise.title')} className="flex flex-wrap items-center gap-2 rounded-[10px] border border-line bg-bg/50 px-3.5 py-2">
        <h3 className="m-0 text-[13px] font-semibold text-fg">{t('noise.title')}</h3>
        <span className="min-w-0 flex-1 text-xs text-dim">{t('noise.unavailable')}</span>
        <span>
          {canChange ? button : (
            <Tooltip content={t('noise.noPermission')}>
              <span tabIndex={0} className="inline-flex rounded [&>button]:pointer-events-none">{button}</span>
            </Tooltip>
          )}
        </span>
      </section>
    );
  }

  return (
    <section aria-label={t('noise.title')} className="flex flex-col gap-3 rounded-[10px] border border-line bg-bg/50 p-3.5">
      <header className="flex flex-wrap items-center gap-2">
        <h3 className="m-0 text-[13px] font-semibold text-fg">{t('noise.title')}</h3>
        {noise && <span className="-mx-1.5"><InfoTip>{t('noise.window')}</InfoTip></span>}
        <ShadowBadge anomaly={anomaly} />
        <span className="ml-auto">
          {canChange ? button : (
            <Tooltip content={t('noise.noPermission')}>
              <span tabIndex={0} className="inline-flex rounded [&>button]:pointer-events-none">{button}</span>
            </Tooltip>
          )}
        </span>
      </header>
      {shadow && <ShadowNote isolation={anomaly.shadow_isolation} />}
      {noise ? (
        <dl className="m-0 grid grid-cols-[minmax(84px,max-content)_minmax(0,1fr)] gap-x-4 gap-y-2 text-[13px] leading-5">
          <dt className="text-dim">{t('noise.firings')}</dt>
          <dd className="m-0 tabular-nums">{t('noise.firingsValue', { week: noise.firings_7d, month: noise.firings_30d })}</dd>
          <dt className="text-dim">{t('noise.avgDuration')}</dt>
          <dd className="m-0 tabular-nums">
            {noise.avg_minutes_30d == null ? dash : t('noise.minutes', { value: formatNumber(noise.avg_minutes_30d, { maximumFractionDigits: 1 }) })}
          </dd>
          {!shadow && (
            <>
              <dt className="text-dim">{t('noise.investigations')}</dt>
              <dd className="m-0 tabular-nums">
                {noise.investigated_30d === 0 ? dash : t('noise.investigationsValue', {
                  total: noise.investigated_30d, noFault: noise.no_fault_30d, confirmed: noise.confirmed_30d,
                })}
              </dd>
            </>
          )}
        </dl>
      ) : (
        <p className="m-0 text-xs text-dim">{t('noise.unavailable')}</p>
      )}
    </section>
  );
}
