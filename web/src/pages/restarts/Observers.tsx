import { useTranslation } from 'react-i18next';
import { Badge, Tooltip } from '../../ui';
import { useRestartObservers } from './api';

/**
 * One line per form of the device: watched, watched without the journal (unit properties only),
 * or not watched and why. Forms that do not apply here are left out.
 */
export function RestartObservers({ deviceId }: { deviceId: number }) {
  const { t } = useTranslation('restarts');
  const items = (useRestartObservers(deviceId).data?.items ?? []).filter(o => o.reason !== 'not_applicable');
  if (items.length === 0) return <span className="text-dim">{t('observers.none')}</span>;
  return (
    <>
      {items.map(o => {
        const form = t(`form.${o.form}`);
        // A watched form carries a detail only when it is watched in a reduced way (unit properties for systemd).
        const reduced = o.observable && !!o.detail;
        const why = o.observable ? (reduced ? o.detail : '') : [t(`coverage.reason.${o.reason}`, { defaultValue: o.reason }), o.detail].filter(Boolean).join('：');
        const badge = <Badge tone={!o.observable ? 'bad' : reduced ? 'warn' : 'neutral'}>{form} · {t(!o.observable ? 'observers.off' : reduced ? 'observers.reduced' : 'observers.on')}</Badge>;
        return why ? (
          <Tooltip key={o.form} content={why}>
            <span tabIndex={0} className="rounded-sm outline-offset-2">{badge}</span>
          </Tooltip>
        ) : <span key={o.form}>{badge}</span>;
      })}
    </>
  );
}
