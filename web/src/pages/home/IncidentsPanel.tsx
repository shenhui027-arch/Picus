import type { UseQueryResult } from '@tanstack/react-query';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { formatDuration } from '../../lib/format';
import { Swap, Tooltip, useArrivals, type Tone } from '../../ui';
import { cx } from '../../ui/cx';
import { assigneeName, incidentDuration, incidentTitle, SeverityBadge } from '../incidents/parts';
import type { ActiveIncident, FindingStatus, HomeIncidents } from './api';
import { Dot, HomePanel, PanelError, panelLink, Quiet, SkeletonRows, useDepartures } from './parts';

const findingTone: Record<FindingStatus, Tone> = {
  queued: 'info', investigating: 'info', awaiting_review: 'accent', confirmed: 'ok', rejected: 'neutral', inconclusive: 'neutral', failed: 'neutral', skipped: 'neutral',
};
const findingText: Partial<Record<FindingStatus, string>> = { queued: 'text-info', investigating: 'text-info', awaiting_review: 'text-accent-text', confirmed: 'text-ok' };

/** An investigation that was never started says nothing worth a line. */
const shown = (incident: ActiveIncident) => !!incident.finding && incident.finding.status !== 'skipped';

/** Where the AI investigation stands, and its root cause in one line when it reached one. */
function Finding({ incident }: { incident: ActiveIncident }) {
  const { t } = useTranslation(['home', 'investigate']);
  const { finding } = incident;
  if (!finding || !shown(incident)) return null;
  const status = <span className={cx('shrink-0 whitespace-nowrap', findingText[finding.status] ?? 'text-dim')}>{t(`investigate:status.${finding.status}`)}</span>;
  return (
    <Swap token={`${finding.status}:${finding.root_cause}:${finding.no_fault ?? ''}`} className="flex min-w-0 items-center gap-1.5">
      <Dot tone={findingTone[finding.status]} className={finding.status === 'investigating' ? 'home-pulse' : undefined} />
      {status}
      {finding.root_cause && <span className="truncate text-muted">{finding.root_cause}</span>}
      {!finding.root_cause && finding.no_fault && <span className="truncate text-muted">{t('investigate:noFault')} · {finding.no_fault}</span>}
    </Swap>
  );
}

function Row({ incident, arrived, gone, onGone }: { incident: ActiveIncident; arrived: boolean; gone: boolean; onGone: () => void }) {
  const { t } = useTranslation('home');
  const { t: ti } = useTranslation('incidents');
  const assignee = assigneeName(incident);
  const title = incidentTitle(incident, ti);
  const owner = <span className={assignee ? '' : 'text-dim'}>{assignee || t('incidents.unassigned')}</span>;
  return (
    <li className={cx('group relative border-t border-panel-2 first:border-t-0 last:rounded-b-[9px]', arrived && 'ui-reveal', gone && 'ui-leave')} onAnimationEnd={gone ? onGone : undefined}>
      <Link
        to={`/incidents/${incident.id}`}
        className={cx(
          'motion-fast grid grid-cols-[30px_minmax(0,1fr)_auto] items-center gap-x-3 gap-y-1 px-4 py-2.5 text-[13px] transition-colors group-last:rounded-b-[9px] hover:bg-panel-2 focus-visible:bg-panel-2 focus-visible:shadow-[inset_0_0_0_1.5px_var(--color-accent-fg)]',
          '@[640px]:grid-cols-[30px_minmax(0,1.15fr)_minmax(0,1fr)_76px_84px]',
        )}
        data-quiet-focus
      >
        <span className="self-start pt-px @[640px]:self-center"><SeverityBadge severity={incident.severity} /></span>
        <span className="flex min-w-0 flex-col">
          <Tooltip content={title}><span className="truncate font-medium">{title}</span></Tooltip>
          <span className="flex min-w-0 gap-1.5 text-xs text-muted">
            {incident.service && <span className="truncate font-mono">{incident.service}</span>}
            <span className="shrink-0 whitespace-nowrap text-dim">{t('incidents.alerts', { count: incident.firing_count })}</span>
            <span className="shrink-0 whitespace-nowrap @[640px]:hidden">· {owner}</span>
          </span>
        </span>
        <span className={cx('col-span-2 col-start-2 row-start-2 min-w-0 text-xs @[640px]:col-span-1 @[640px]:col-start-3 @[640px]:row-start-1 @[640px]:text-[13px]', shown(incident) ? 'flex' : 'hidden @[640px]:flex')}>
          <Finding incident={incident} />
        </span>
        <span className="col-start-3 row-start-1 whitespace-nowrap text-right tabular-nums text-muted @[640px]:col-start-4">{formatDuration(incidentDuration(incident))}</span>
        <span className="hidden truncate text-right @[640px]:block">{owner}</span>
      </Link>
    </li>
  );
}

export function IncidentsPanel({ query, className }: { query: UseQueryResult<HomeIncidents>; className?: string }) {
  const { t } = useTranslation('home');
  const { data } = query;
  const ok = data?.state === 'ok';
  const items = ok ? data.items ?? [] : undefined;
  const arrived = useArrivals(items?.map(item => item.id));
  const { rows, done } = useDepartures(items, item => String(item.id));
  const more = ok ? data.total - (data.items?.length ?? 0) : 0;
  return (
    <HomePanel
      title={t('incidents.title')}
      count={ok ? data.total : undefined}
      warning={ok && (data.stale || query.isError) ? t('stale') : ok && data.findings_state === 'error' ? t('incidents.findingsFailed') : undefined}
      action={<Link to="/incidents" className={panelLink}>{more > 0 ? t('incidents.allMore', { count: more }) : t('incidents.all')}</Link>}
      className={className}
    >
      {data && !ok ? (
        <PanelError onRetry={() => void query.refetch()} />
      ) : items ? (
        items.length === 0 && rows.length === 0 ? (
          <Quiet>{t('incidents.none')}</Quiet>
        ) : (
          <ul>
            {rows.map(({ item, key, gone }) => <Row key={key} incident={item} arrived={arrived(item.id)} gone={gone} onGone={() => done(key)} />)}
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
