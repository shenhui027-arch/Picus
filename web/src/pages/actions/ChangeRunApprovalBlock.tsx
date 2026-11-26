import { ExternalLink, Layers, RotateCcw, ShieldAlert } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { Badge } from '../../ui';
import { shortDigest } from '../changeSkills/model';
import { ApprovalClassBadges } from '../changeSkills/runsParts';
import type { ActionRequest } from './api';
import { extractChangePrecheck } from './changeApproval';
import { isChangeGroup, SectionTitle, useActionName } from './parts';

export function ChangeRunApprovalBlock({ request }: { request: ActionRequest }) {
  const { t } = useTranslation(['actions', 'changeRuns']);
  const actionName = useActionName();
  const change = request.change;
  if (!change) return null;

  const isGroup = isChangeGroup(request);
  const precheck = extractChangePrecheck(change, request.params);
  const hasPrecheck =
    Boolean(precheck.artifact) ||
    precheck.transaction.length > 0 ||
    precheck.scriptlets !== null ||
    precheck.baseline.length > 0 ||
    precheck.configEdits.length > 0;

  return (
    <section className="flex flex-col gap-3 rounded-lg border border-line bg-bg/40 p-3.5">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <div className="flex flex-wrap items-center gap-2">
          <Layers size={14} aria-hidden className="text-accent-fg" />
          <span className="text-[13px] font-semibold text-fg">
            {t('actions:change.run', { id: change.run_id })}
          </span>
          {change.direction === 'rollback' && (
            <Badge tone="warn">
              <span className="inline-flex items-center gap-1">
                <RotateCcw size={11} aria-hidden />
                {t('changeRuns:direction.rollback')}
              </span>
            </Badge>
          )}
        </div>
        <Link
          to={`/change-skills/runs/${change.run_id}`}
          className="motion-fast inline-flex items-center gap-1 text-xs font-medium text-accent-fg transition-colors hover:text-accent-text hover:underline"
        >
          <ExternalLink size={12} aria-hidden />
          {t('actions:change.openRun')}
        </Link>
      </div>

      <dl className="m-0 grid grid-cols-1 gap-2 sm:grid-cols-2">
        <div className="rounded border border-line/70 bg-panel px-2.5 py-2 text-xs">
          <dt className="text-dim">{t('actions:change.skill')}</dt>
          <dd className="m-0 mt-0.5 flex flex-wrap items-center gap-1.5">
            <code className="font-mono font-medium text-fg">{change.skill_name}</code>
            <Badge tone="neutral">v{change.revision}</Badge>
            {change.content_digest && (
              <code className="font-mono text-[11px] text-dim">{shortDigest(change.content_digest)}</code>
            )}
          </dd>
        </div>

        <div className="rounded border border-line/70 bg-panel px-2.5 py-2 text-xs">
          <dt className="text-dim">{t('actions:change.versions')}</dt>
          <dd className="m-0 mt-0.5 font-mono text-fg">
            {change.from_version} → {change.to_version}
          </dd>
        </div>

        {(change.role || change.seq || change.attempt) && (
          <div className="rounded border border-line/70 bg-panel px-2.5 py-2 text-xs sm:col-span-2">
            <dt className="text-dim">{t('actions:change.role')}</dt>
            <dd className="m-0 mt-0.5 flex flex-wrap items-center gap-2">
              {change.role && <Badge tone="neutral">{change.role}</Badge>}
              {change.seq ? (
                <span className="text-fg">{t('actions:change.step', { seq: change.seq })}</span>
              ) : null}
              {change.attempt ? (
                <span className="text-muted">{t('actions:change.attempt', { count: change.attempt })}</span>
              ) : null}
            </dd>
          </div>
        )}
      </dl>

      {(change.classes?.length ?? 0) > 0 && (
        <div className="flex flex-wrap items-center gap-2 rounded border border-warn/40 bg-warn-soft/60 px-3 py-2 text-xs">
          <ShieldAlert size={14} aria-hidden className="shrink-0 text-warn" />
          <span className="font-medium text-muted">{t('actions:change.classes')}:</span>
          <ApprovalClassBadges classes={change.classes} />
          <Badge tone="warn">{t('actions:change.perHost')}</Badge>
        </div>
      )}

      {(isGroup || (change.group?.length ?? 0) > 0) && (
        <div className="flex flex-col gap-2">
          <div className="flex flex-wrap items-center justify-between gap-2">
            <SectionTitle>{t('actions:change.group', { count: change.group?.length ?? 0 })}</SectionTitle>
          </div>
          <p className="m-0 rounded border border-line bg-panel-2/40 px-2.5 py-1.5 text-xs text-muted">
            {t('actions:change.groupNote')}
          </p>
          {(change.group?.length ?? 0) > 0 && (
            <ul className="m-0 flex max-h-48 list-none flex-col divide-y divide-panel-2 overflow-y-auto rounded border border-line bg-panel p-0 text-xs">
              {change.group!.map(item => (
                <li key={`${item.step_id}-${item.seq}`} className="flex flex-wrap items-center gap-2 px-2.5 py-1.5">
                  <span className="tabular-nums text-dim">#{item.seq}</span>
                  <code className="font-mono text-fg">{item.device_name}</code>
                  <span className="font-medium text-fg">{actionName(item.action)}</span>
                  <code className="ml-auto font-mono text-[11px] text-dim">{item.action}</code>
                </li>
              ))}
            </ul>
          )}
        </div>
      )}

      {hasPrecheck && (
        <div className="flex flex-col gap-2">
          <SectionTitle>{t('actions:change.precheck')}</SectionTitle>
          <div className="flex flex-col gap-2 rounded border border-line bg-panel px-3 py-2.5 text-xs">
            {precheck.artifact && (
              <div className="flex flex-col gap-0.5">
                <span className="text-dim">{t('actions:change.artifact')}</span>
                <div className="flex flex-wrap items-center gap-2 font-mono">
                  {precheck.artifact.file && <span className="text-fg">{precheck.artifact.file}</span>}
                  {precheck.artifact.sha256 && (
                    <span className="break-all text-code-fg">{precheck.artifact.sha256}</span>
                  )}
                </div>
              </div>
            )}

            {precheck.transaction.length > 0 && (
              <div className="flex flex-col gap-0.5">
                <span className="text-dim">{t('actions:change.transaction')}</span>
                <p className="m-0 font-mono text-fg">{precheck.transaction.join(', ')}</p>
              </div>
            )}

            {precheck.scriptlets !== null && (
              <div className="flex flex-wrap items-center gap-1.5">
                {precheck.scriptlets.length > 0 ? (
                  <Badge tone="warn">
                    {t('actions:change.scriptlets', { names: precheck.scriptlets.join(', ') })}
                  </Badge>
                ) : (
                  <Badge tone="neutral">{t('actions:change.noScriptlets')}</Badge>
                )}
              </div>
            )}

            {precheck.baseline.length > 0 && (
              <div className="flex flex-col gap-1">
                <span className="text-dim">{t('actions:change.baseline')}</span>
                <ul className="m-0 flex list-none flex-col gap-0.5 p-0 font-mono">
                  {precheck.baseline.map(item => (
                    <li key={item.path} className="flex flex-wrap items-baseline justify-between gap-2">
                      <span className="text-fg">{item.path}</span>
                      <span className="text-dim">{shortDigest(item.sha256)}</span>
                    </li>
                  ))}
                </ul>
              </div>
            )}

            {precheck.configEdits.length > 0 && (
              <div className="flex flex-col gap-1">
                <span className="text-dim">{t('actions:change.configEdits')}</span>
                <dl className="m-0 flex flex-col gap-1 rounded border border-line/70 bg-code-bg px-2.5 py-2 font-mono">
                  {precheck.configEdits.map(edit => (
                    <div key={`${edit.file ?? ''}:${edit.field}`} className="flex flex-wrap items-baseline gap-2">
                      {edit.file && <span className="text-dim">{edit.file}</span>}
                      <dt className="text-accent-text">{edit.field}</dt>
                      <dd className="m-0 text-dim">=</dd>
                      <dd className="m-0 break-all text-code-fg">{edit.value}</dd>
                    </div>
                  ))}
                </dl>
              </div>
            )}
          </div>
        </div>
      )}

      {change.rollback && (
        <div className="flex flex-col gap-1 text-xs">
          <SectionTitle>{t('actions:change.rollback')}</SectionTitle>
          <p className="m-0 rounded border border-line bg-panel px-3 py-2 text-muted">
            {change.rollback}
          </p>
        </div>
      )}
    </section>
  );
}
