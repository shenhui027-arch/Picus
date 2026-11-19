import type { UseQueryResult } from '@tanstack/react-query';
import { ChevronRight } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatDateTime } from '../../lib/format';
import { Count, Swap, Tooltip, useArrivals } from '../../ui';
import { cx } from '../../ui/cx';
import type { ActiveAlert } from '../incidents/api';
import { incidentTitle, SeverityBadge } from '../incidents/parts';
import { formatTime, useTimezone } from '../incidents/time';
import type { HomeIncidents } from './api';
import { Dot, HomePanel, PanelError, panelLink, Quiet, SkeletonRows, useDepartures } from './parts';

function Row({ alert, timezone, arrived, gone, onGone }: {
  alert: ActiveAlert;
  timezone: string | undefined;
  arrived: boolean;
  gone: boolean;
  onGone: () => void;
}) {
  const { t } = useTranslation('incidents');
  const title = incidentTitle(alert, t);
  const firing = alert.activity.status === 'firing';
  const statusText = firing ? t('alerts.status.firing') : t('alerts.status.resolving');
  return (
    <li
      className={cx(
        'group relative grid grid-cols-[30px_minmax(0,1fr)_auto] items-center gap-x-3 gap-y-0.5 border-t border-panel-2 px-4 py-2.5 text-[13px] first:border-t-0 last:rounded-b-[9px]',
        '@[640px]:grid-cols-[30px_minmax(0,1fr)_auto_minmax(80px,auto)]',
        'motion-fast transition-colors hover:bg-panel-2 has-[[data-row-link]:focus-visible]:bg-panel-2 has-[[data-row-link]:focus-visible]:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]',
        arrived && !gone && 'ui-reveal',
        gone && 'ui-leave',
      )}
      onAnimationEnd={gone ? event => { if (event.target === event.currentTarget) onGone(); } : undefined}
    >
      <span className="col-start-1 row-start-1 self-start pt-px @[640px]:row-span-2 @[640px]:self-center @[640px]:pt-0">
        <SeverityBadge severity={alert.severity} />
      </span>
      <span className="col-start-2 row-start-1 min-w-0">
        <Link
          to={`/incidents/${alert.id}`}
          data-row-link
          data-quiet-focus
          className="block min-w-0 font-medium after:absolute after:inset-0 after:content-['']"
        >
          <Tooltip content={title}><span className="relative z-10 block truncate">{title}</span></Tooltip>
        </Link>
      </span>
      <span className="col-start-2 row-start-2 min-w-0 text-xs text-muted">
        <Swap token={String(alert.activity.trigger_count)} className="block truncate tabular-nums">
          {t('alerts.triggered', { count: alert.activity.trigger_count })}
        </Swap>
      </span>
      <span className="col-start-3 row-start-1 justify-self-end text-xs @[640px]:row-span-2 @[640px]:self-center @[640px]:justify-self-start @[640px]:text-[13px]">
        <Swap token={alert.activity.status} className="inline-flex items-center gap-1.5 whitespace-nowrap">
          <Dot tone={firing ? 'bad' : 'neutral'} />
          <span className={firing ? 'text-fg' : 'text-muted'}>{statusText}</span>
        </Swap>
      </span>
      <Tooltip content={formatDateTime(alert.activity.last_triggered_at, timezone)}>
        <time
          dateTime={alert.activity.last_triggered_at}
          tabIndex={0}
          className="relative z-10 col-start-3 row-start-2 justify-self-end whitespace-nowrap rounded-sm text-right text-xs tabular-nums text-muted outline-offset-2 @[640px]:col-start-4 @[640px]:row-span-2 @[640px]:row-start-1 @[640px]:self-center @[640px]:text-[13px]"
        >
          {t('alerts.lastTriggered', { time: formatTime(alert.activity.last_triggered_at, timezone) })}
        </time>
      </Tooltip>
      {alert.related_fault && (
        <span className="col-span-2 col-start-2 row-start-3 flex min-w-0 items-center gap-1.5 pt-0.5 text-xs text-muted @[640px]:col-span-3 @[640px]:col-start-2">
          <Tooltip content={alert.related_fault.title}>
            <span tabIndex={0} className="relative z-10 truncate rounded-sm outline-offset-2">
              {t('alerts.relatedFault', { title: alert.related_fault.title })}
            </span>
          </Tooltip>
          <span aria-hidden className="shrink-0 text-dim">·</span>
          <Link
            to={`/incidents/${alert.related_fault.report_incident_id}?report=${alert.related_fault.report_id}#investigation`}
            className="motion-fast relative z-10 shrink-0 whitespace-nowrap rounded-sm text-accent-fg outline-offset-2 transition-colors hover:text-accent-text"
          >
            {t('alerts.viewAnalysis')}
          </Link>
        </span>
      )}
    </li>
  );
}

export function AlertsPanel({ query, className }: { query: UseQueryResult<HomeIncidents>; className?: string }) {
  const { t } = useTranslation(['home', 'incidents']);
  const timezone = useTimezone();
  const { data } = query;
  const ok = data?.state === 'ok';
  const items = ok ? data.active_alerts ?? [] : undefined;
  const total = ok ? data.active_alert_total ?? 0 : undefined;
  const arrived = useArrivals(items?.map(item => item.activity.id));
  const { rows, done } = useDepartures(items, item => String(item.activity.id));
  return (
    <HomePanel
      title={t('alerts.title')}
      warning={ok && (data.stale || query.isError) ? t('stale') : undefined}
      action={
        <Link
          to="/incidents?view=alerts"
          aria-label={total !== undefined ? t('alerts.total', { count: total }) : t('alerts.title')}
          className={cx(panelLink, 'group inline-flex items-center gap-0.5')}
        >
          {total !== undefined && <Count value={total} />}
          <ChevronRight size={14} aria-hidden className="motion-fast transition-transform group-hover:translate-x-0.5" />
        </Link>
      }
      className={className}
    >
      {data && !ok ? (
        <PanelError onRetry={() => void query.refetch()} />
      ) : items ? (
        items.length === 0 && rows.length === 0 ? (
          <Quiet>{t('incidents:alerts.empty')}</Quiet>
        ) : (
          <ul>
            {rows.map(({ item, key, gone }) => (
              <Row key={key} alert={item} timezone={timezone} arrived={arrived(item.activity.id)} gone={gone} onGone={() => done(key)} />
            ))}
          </ul>
        )
      ) : query.isError ? (
        <PanelError onRetry={() => void query.refetch()} />
      ) : (
        <SkeletonRows rows={3} lead />
      )}
    </HomePanel>
  );
}
