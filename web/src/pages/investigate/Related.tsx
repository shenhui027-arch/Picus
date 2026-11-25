import type { ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Button } from '../../ui';
import { incidentTitle, SeverityBadge } from '../incidents/parts';
import type { Judgment, Relation } from './api';
import { useDecideJudgment, useJudgments } from './api';
import { InvestigateRefChips } from './EvidenceChips';

const order: Relation[] = ['cause', 'symptom', 'unknown', 'unrelated'];
const dot: Record<Relation, string> = { cause: 'bg-bad', symptom: 'bg-warn', unknown: 'bg-line-strong', unrelated: 'bg-panel-2 ring-1 ring-line-strong' };

/** One judgment: the incident, why, and what a person may do about it. */
function Row({ item, reportId, canOperate }: { item: Judgment; reportId: number; canOperate: boolean }) {
  const { t } = useTranslation('investigate');
  const { t: tIncidents } = useTranslation('incidents');
  const decide = useDecideJudgment(reportId);
  const inc = item.incident;
  // A proposal about where the incident is goes stale once someone moved it: no buttons then.
  const stale = !!inc && (item.effect === 'suggest_attach' ? inc.group_id === item.group_id : inc.group_id !== item.group_id);
  const pending = item.decision === '' && !stale && (item.effect === 'suggest_remove' || item.effect === 'suggest_attach');
  const revertible = item.decision === '' && !stale && item.effect === 'attached';
  const act = (action: 'accept' | 'dismiss' | 'revert') => decide.mutate({ incidentId: item.incident_id, action });
  return (
    <li className="ui-reveal flex flex-col gap-1 border-t border-panel-2 py-2 first:border-t-0">
      <span className="flex flex-wrap items-center gap-x-2 gap-y-1">
        {inc && <SeverityBadge severity={inc.severity} />}
        <Link to={`/incidents/${item.incident_id}`} className="min-w-0 font-medium text-fg hover:underline">
          {inc ? incidentTitle(inc, tIncidents) : `#${item.incident_id}`}
        </Link>
        <span className="text-xs text-dim">#{item.incident_id}{inc?.object ? ` · ${inc.object}` : ''}{!item.in_group && ` · ${t('related.outside')}`}</span>
        {item.effect && <span className="text-xs text-muted">{t(`related.effect.${item.effect}`)}</span>}
        {item.decision && <span className="text-xs text-dim">{t(`related.decision.${item.decision}`, { name: item.decided_by_name })}</span>}
        {!item.decision && stale && item.effect !== '' && <span className="text-xs text-dim">{t('related.stale')}</span>}
      </span>
      <span className="break-words text-[13px] leading-5 text-muted">{item.reason || (item.reason_code ? t(`related.reasonCode.${item.reason_code}`) : '')}{item.refs.length > 0 && <InvestigateRefChips refs={item.refs} citedText={item.reason} className="ml-1.5" />}</span>
      {canOperate && (pending || revertible) && (
        <span className="flex flex-wrap items-center gap-2">
          {pending && (
            <>
              <Button size="sm" disabled={decide.isPending} onClick={() => act('accept')}>{t(item.effect === 'suggest_remove' ? 'related.acceptRemove' : 'related.acceptAttach')}</Button>
              <Button size="sm" variant="ghost" disabled={decide.isPending} onClick={() => act('dismiss')}>{t('related.dismiss')}</Button>
            </>
          )}
          {revertible && <Button size="sm" variant="ghost" disabled={decide.isPending} onClick={() => act('revert')}>{t('related.revert')}</Button>}
          {decide.isError && <span role="alert" className="text-xs text-bad">{decide.error.message}</span>}
        </span>
      )}
    </li>
  );
}

/** The investigation's judgments of the concurrent alerts, by relation: cause, symptoms, unknown, unrelated. */
export function RelatedAlerts({ reportId, canOperate, heading }: { reportId: number; canOperate: boolean; heading: (text: string) => ReactNode }) {
  const { t } = useTranslation('investigate');
  const judgments = useJudgments(reportId, true);
  if (judgments.isError) {
    return (
      <p role="alert" className="m-0 text-[13px] text-bad-text">
        {t('related.loadFailed', { message: judgments.error.message })} <button type="button" className="font-semibold underline" onClick={() => void judgments.refetch()}>{t('retry')}</button>
      </p>
    );
  }
  const items = judgments.data?.items ?? [];
  if (items.length === 0) return null;
  return (
    <div>
      {heading(t('related.title'))}
      <div className="flex flex-col gap-3">
        {order.map(relation => {
          const group = items.filter(item => item.relation === relation);
          if (group.length === 0) return null;
          return (
            <section key={relation} aria-label={t(`related.relation.${relation}`)}>
              <h4 className="mb-0.5 flex items-center gap-1.5 text-xs font-medium text-muted">
                <span aria-hidden className={`inline-block size-1.5 rounded-full ${dot[relation]}`} />
                {t(`related.relation.${relation}`)} <span className="text-dim">{group.length}</span>
              </h4>
              <ul className="text-[13px]">
                {group.map(item => <Row key={item.incident_id} item={item} reportId={reportId} canOperate={canOperate} />)}
              </ul>
            </section>
          );
        })}
      </div>
    </div>
  );
}
