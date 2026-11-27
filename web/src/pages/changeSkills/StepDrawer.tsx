import { Check, Copy, ExternalLink, RotateCcw, ShieldCheck } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { copyToClipboard } from '../../lib/clipboard';
import { formatDateTime } from '../../lib/format';
import { Badge, Button, Drawer, Spinner, toast, useKept } from '../../ui';
import { useTimezone } from '../incidents/time';
import { formatSpan } from '../investigate/format';
import { shortDigest } from './model';
import {
  useRetryRunStep,
  type ChangeProbeResult,
  type ChangeRun,
  type PlannedStep,
  type StepRecord,
} from './runsApi';
import {
  canResolveUnknownStep,
  diffChangeStates,
  parseConfigFields,
} from './runsModel';
import { ApprovalClassBadges, StepStatusBadge, useReasonText } from './runsParts';

export interface StepDrawerTarget {
  title: string;
  planned?: PlannedStep;
  latest: StepRecord | null;
  attempts: StepRecord[];
}

export function StepDrawer({
  run,
  target,
  open,
  currentUsername,
  onClose,
  onOpenResolve,
}: {
  run: ChangeRun;
  target: StepDrawerTarget | null;
  open: boolean;
  currentUsername?: string;
  onClose: () => void;
  onOpenResolve: (step: StepRecord) => void;
}) {
  const { t } = useTranslation(['changeRuns', 'actions', 'common']);
  const timezone = useTimezone();
  const reasonText = useReasonText();
  const retry = useRetryRunStep(run.id);
  const kept = useKept(target);
  const [selectedAttemptId, setSelectedAttemptId] = useState<number | null>(null);
  const [copiedOp, setCopiedOp] = useState(false);

  const activeTarget = target ?? kept;
  const attempts = activeTarget?.attempts ?? [];
  const selected =
    attempts.find(item => item.id === selectedAttemptId) ??
    activeTarget?.latest ??
    attempts[attempts.length - 1] ??
    null;

  const planned = activeTarget?.planned;
  const action = selected?.action ?? planned?.action ?? '';
  const params = selected?.params ?? planned?.params;
  const configEdits = action === 'config.apply' ? parseConfigFields(params?.fields) : [];
  const receipt = selected?.receipt ?? null;
  const backup = selected?.backup ?? receipt?.backup ?? null;
  const stateDiff = diffChangeStates(receipt?.before, receipt?.after);
  const backupExpired = backup ? Date.parse(backup.expires_at) < Date.now() : false;

  const canRetry =
    Boolean(selected) &&
    (selected!.status === 'failed' || selected!.status === 'refused') &&
    (run.status === 'failed' || run.status === 'paused') &&
    run.can_start;
  const canResolve = selected ? canResolveUnknownStep(run, selected, currentUsername) : false;

  async function handleCopyOp(opId: string) {
    const ok = await copyToClipboard(opId);
    if (ok) {
      setCopiedOp(true);
      window.setTimeout(() => setCopiedOp(false), 1600);
    } else {
      toast({ title: t('common:copyFailed'), tone: 'warn' });
    }
  }

  return (
    <Drawer
      open={open && Boolean(activeTarget)}
      onClose={() => {
        setSelectedAttemptId(null);
        retry.reset();
        onClose();
      }}
      width="w-[min(680px,100vw)]"
      title={activeTarget?.title || action || (selected ? `#${selected.seq}` : '')}
      meta={
        activeTarget && (
          <div className="flex flex-wrap items-center gap-1.5 text-xs">
            {selected && <StepStatusBadge status={selected.status} />}
            {selected && (
              <Badge tone={selected.direction === 'rollback' ? 'warn' : 'neutral'}>
                {t(`changeRuns:direction.${selected.direction}`)}
              </Badge>
            )}
            <Badge tone="neutral">{selected?.role || planned?.role || '—'}</Badge>
            {(selected?.device_name || planned?.device) && (
              <code className="rounded bg-panel-2 px-1.5 py-0.5 font-mono text-xs text-fg">
                {selected?.device_name || planned?.device}
              </code>
            )}
            {(selected || planned) && (
              <span className="tabular-nums text-dim">
                #{selected?.seq ?? planned?.seq}
              </span>
            )}
            {selected && selected.attempt > 1 && (
              <Badge tone="neutral">{t('changeRuns:detail.attempt', { count: selected.attempt })}</Badge>
            )}
            {selected?.already_at && (
              <Badge tone="info">{t('changeRuns:detail.alreadyAt')}</Badge>
            )}
          </div>
        )
      }
      footer={
        selected && (selected.request_id || canRetry || canResolve) ? (
          <>
            {selected.request_id && (
              <Link
                to={`/approvals?id=${selected.request_id}`}
                className="motion-fast inline-flex h-[34px] items-center gap-1.5 rounded-lg border border-line-strong bg-panel px-3 text-[13px] font-medium text-fg transition-colors hover:bg-panel-2"
              >
                <ExternalLink size={13} aria-hidden />
                {t('changeRuns:detail.openApproval')} #{selected.request_id}
              </Link>
            )}
            <span className="flex-1" />
            {canRetry && (
              <Button
                variant="primary"
                disabled={retry.isPending}
                onClick={() =>
                  retry.mutate(selected.id, {
                    onSuccess: () => {
                      toast({ title: t('changeRuns:detail.retry'), tone: 'ok' });
                    },
                  })
                }
              >
                {retry.isPending ? <Spinner /> : <RotateCcw size={13} aria-hidden />}
                {t('changeRuns:detail.retry')}
              </Button>
            )}
            {canResolve && (
              <Button variant="primary" onClick={() => onOpenResolve(selected)}>
                {t('changeRuns:unknown.title')}
              </Button>
            )}
          </>
        ) : undefined
      }
    >
      {activeTarget && (
        <div className="flex flex-col gap-5 px-5 py-4 text-[13px]">
          {attempts.length > 1 && (
            <div className="flex flex-wrap items-center gap-1.5">
              <span className="text-xs text-dim">{t('changeRuns:detail.attempts')}:</span>
              {attempts.map(item => (
                <button
                  key={item.id}
                  type="button"
                  onClick={() => setSelectedAttemptId(item.id)}
                  className={
                    selected?.id === item.id
                      ? 'rounded-md border border-accent bg-accent-soft px-2 py-0.5 text-xs font-medium text-accent-text'
                      : 'rounded-md border border-line bg-bg px-2 py-0.5 text-xs text-muted hover:border-line-strong hover:text-fg'
                  }
                >
                  {t('changeRuns:detail.attempt', { count: item.attempt })}
                </button>
              ))}
            </div>
          )}

          {selected?.reason && (
            <div role="alert" className="rounded-lg border border-bad-line bg-bad-soft px-3.5 py-2.5 text-bad-text">
              {reasonText(selected.reason)}
            </div>
          )}

          {retry.isError && (
            <p role="alert" className="m-0 rounded-lg border border-bad-line bg-bad-soft px-3.5 py-2 text-bad-text">
              {retry.error.message}
            </p>
          )}

          {/* Approval & OpID metadata */}
          <dl className="m-0 grid grid-cols-1 gap-2.5 sm:grid-cols-2">
            <div className="rounded-lg border border-line px-3 py-2.5">
              <dt className="text-xs text-dim">{t('changeRuns:list.columns.mode')}</dt>
              <dd className="m-0 mt-1 flex flex-wrap items-center gap-1.5">
                <Badge tone="neutral">
                  {t(`changeRuns:approval.${selected?.approval ?? planned?.approval ?? 'none'}`)}
                </Badge>
                <ApprovalClassBadges classes={planned?.classes} />
              </dd>
            </div>

            {selected?.op_id && (
              <div className="rounded-lg border border-line px-3 py-2.5">
                <dt className="text-xs text-dim">{t('changeRuns:detail.opId')}</dt>
                <dd className="m-0 mt-1 flex items-center gap-1.5">
                  <code className="min-w-0 flex-1 truncate font-mono text-xs text-code-fg">
                    {selected.op_id}
                  </code>
                  <button
                    type="button"
                    aria-label={t('changeRuns:detail.opId')}
                    onClick={() => void handleCopyOp(selected.op_id!)}
                    className="rounded p-1 text-dim hover:bg-panel-2 hover:text-fg"
                  >
                    {copiedOp ? <Check size={12} className="text-ok" aria-hidden /> : <Copy size={12} aria-hidden />}
                  </button>
                </dd>
              </div>
            )}
          </dl>

          {/* Action & params */}
          {action && (
            <section className="flex flex-col gap-2">
              <h3 className="m-0 text-xs font-semibold text-muted">{t('changeRuns:detail.actionParams')}</h3>
              <div className="rounded-lg border border-line bg-code-bg px-3.5 py-2.5">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="font-medium text-fg">
                    {t(`actions:catalog.${action}.name`, { defaultValue: action })}
                  </span>
                  <code className="font-mono text-xs text-dim">{action}</code>
                </div>
                {params && Object.keys(params).length > 0 && (
                  <dl className="m-0 mt-2 grid grid-cols-1 gap-1.5 border-t border-line/60 pt-2 text-xs">
                    {Object.entries(params)
                      .filter(([key]) => !(action === 'config.apply' && key === 'fields'))
                      .map(([key, val]) => (
                        <div key={key} className="flex flex-wrap gap-x-2">
                          <dt className="font-mono text-dim">{key}:</dt>
                          <dd className="m-0 break-all font-mono text-code-fg">{val}</dd>
                        </div>
                      ))}
                  </dl>
                )}
              </div>

              {configEdits.length > 0 && (
                <div className="rounded-lg border border-line bg-panel-2/30 p-3">
                  <p className="m-0 mb-1.5 text-xs font-medium text-muted">
                    {t('changeRuns:detail.configEdits')}
                  </p>
                  <dl className="m-0 flex flex-col gap-1 font-mono text-xs">
                    {configEdits.map(item => (
                      <div key={item.field} className="flex flex-wrap items-baseline gap-2">
                        <dt className="text-accent-text">{item.field}</dt>
                        <dd className="m-0 text-dim">=</dd>
                        <dd className="m-0 break-all text-fg">{item.value}</dd>
                      </div>
                    ))}
                  </dl>
                </div>
              )}
            </section>
          )}

          {/* Restore point */}
          {backup && (
            <section className="flex flex-col gap-2">
              <h3 className="m-0 flex items-center gap-1.5 text-xs font-semibold text-muted">
                <ShieldCheck size={13} aria-hidden className="text-ok" />
                {t('changeRuns:detail.backup')}
              </h3>
              <div className="rounded-lg border border-line px-3.5 py-2.5 text-xs">
                <div className="flex flex-wrap items-center gap-2">
                  <code className="font-mono font-semibold text-fg">{backup.id}</code>
                  <code className="font-mono text-muted">{backup.root}</code>
                  <Badge tone={backupExpired ? 'bad' : 'neutral'}>
                    {backupExpired
                      ? t('changeRuns:detail.backupExpired')
                      : t('changeRuns:detail.backupExpires', {
                          date: formatDateTime(backup.expires_at, timezone, {
                            dateStyle: 'short',
                            timeStyle: 'short',
                          }),
                        })}
                  </Badge>
                </div>
                {backup.files.length > 0 && (
                  <ul className="m-0 mt-2 flex list-none flex-col gap-1 border-t border-line/60 p-0 pt-2 font-mono text-[11px] text-muted">
                    {backup.files.map(file => (
                      <li key={file.path} className="flex flex-wrap items-center justify-between gap-2">
                        <span className="truncate text-fg">{file.path}</span>
                        <span className="text-dim">{shortDigest(file.sha256)}</span>
                      </li>
                    ))}
                  </ul>
                )}
              </div>
            </section>
          )}

          {Array.isArray(selected?.post) && selected.post.length > 0 && (
            <section className="flex flex-col gap-2">
              <h3 className="m-0 text-xs font-semibold text-muted">{t('changeRuns:detail.probes')}</h3>
              <ul className="m-0 flex list-none flex-col divide-y divide-line rounded-lg border border-line p-0">
                {(selected.post as ChangeProbeResult[]).map(probe => (
                  <li key={probe.key} className="flex flex-wrap items-center gap-2 px-3 py-2 text-[13px]">
                    <code className="font-mono text-xs text-fg">{probe.key}</code>
                    <Badge tone={probe.ok ? 'ok' : probe.unavailable ? 'neutral' : 'bad'}>
                      {t(probe.ok ? 'changeRuns:probe.ok' : probe.unavailable ? 'changeRuns:probe.unavailable' : 'changeRuns:probe.failed')}
                    </Badge>
                    {probe.version && <span className="font-mono text-xs text-muted">{probe.version}</span>}
                    {!probe.ok && probe.reason && <span className="text-xs text-dim">{reasonText(probe.reason)}</span>}
                  </li>
                ))}
              </ul>
            </section>
          )}

          {/* Execution receipt */}
          {receipt && (
            <section className="flex flex-col gap-2.5">
              <div className="flex flex-wrap items-center gap-2">
                <h3 className="m-0 text-xs font-semibold text-muted">{t('changeRuns:detail.receipt')}</h3>
                {receipt.replayed && (
                  <Badge tone="info">{t('changeRuns:detail.replayed')}</Badge>
                )}
                {receipt.result.duration_ms > 0 && (
                  <span className="text-xs tabular-nums text-dim">
                    {formatSpan(receipt.result.duration_ms)}
                  </span>
                )}
              </div>

              {stateDiff.hasState && (
                <div className="overflow-x-auto rounded-lg border border-line">
                  <table className="w-full border-collapse text-xs">
                    <thead className="bg-panel-2/40 text-left text-dim">
                      <tr>
                        <th className="px-3 py-2 font-medium">—</th>
                        <th className="px-3 py-2 font-medium">{t('changeRuns:detail.before')}</th>
                        <th className="px-3 py-2 font-medium">{t('changeRuns:detail.after')}</th>
                      </tr>
                    </thead>
                    <tbody className="divide-y divide-panel-2 font-mono">
                      {(receipt.before?.installed_version || receipt.after?.installed_version) && (
                        <tr>
                          <td className="px-3 py-2 font-sans text-muted">version</td>
                          <td className="px-3 py-2 text-fg">{receipt.before?.installed_version || '—'}</td>
                          <td className={stateDiff.versionChanged ? 'px-3 py-2 font-semibold text-ok' : 'px-3 py-2 text-fg'}>
                            {receipt.after?.installed_version || '—'}
                          </td>
                        </tr>
                      )}
                      {(receipt.before?.unit_active || receipt.after?.unit_active) && (
                        <tr>
                          <td className="px-3 py-2 font-sans text-muted">unit</td>
                          <td className="px-3 py-2 text-fg">{receipt.before?.unit_active || '—'}</td>
                          <td className={stateDiff.unitChanged ? 'px-3 py-2 font-semibold text-ok' : 'px-3 py-2 text-fg'}>
                            {receipt.after?.unit_active || '—'}
                          </td>
                        </tr>
                      )}
                      {stateDiff.configRows.map(row => (
                        <tr key={row.path}>
                          <td className="px-3 py-2 text-muted">{row.path}</td>
                          <td className="px-3 py-2 text-dim">{shortDigest(row.before ?? '')}</td>
                          <td className={row.changed ? 'px-3 py-2 font-semibold text-ok' : 'px-3 py-2 text-dim'}>
                            {shortDigest(row.after ?? '')}
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}

              {receipt.package && (
                <div className="rounded-lg border border-line px-3.5 py-2.5 text-xs">
                  <div className="flex flex-wrap items-center gap-2">
                    <Badge tone="neutral">{receipt.package.manager}</Badge>
                    <code className="font-mono text-fg">{receipt.package.file}</code>
                    <code className="font-mono text-dim">{shortDigest(receipt.package.sha256)}</code>
                  </div>
                  {(receipt.package.scriptlets?.length ?? 0) > 0 && (
                    <p className="m-0 mt-1.5 text-warn">
                      {t('actions:change.scriptlets', { names: receipt.package.scriptlets!.join(', ') })}
                    </p>
                  )}
                  {(receipt.package.transaction?.length ?? 0) > 0 && (
                    <p className="m-0 mt-1 font-mono text-[11px] text-muted">
                      {receipt.package.transaction!.join(', ')}
                    </p>
                  )}
                </div>
              )}

              {(receipt.result.output || receipt.result.exit_code !== 0) && (
                <div>
                  <div className="mb-1 flex items-center justify-between text-xs text-dim">
                    <span>{t('changeRuns:detail.output')}</span>
                    <span className="tabular-nums">
                      {t('actions:steps.exitCode', { code: receipt.result.exit_code })}
                    </span>
                  </div>
                  {receipt.result.output && (
                    <pre className="m-0 max-h-64 overflow-auto rounded-lg border border-line bg-code-bg px-3 py-2.5 font-mono text-xs leading-5 text-code-fg whitespace-pre-wrap break-words">
                      {receipt.result.output}
                    </pre>
                  )}
                </div>
              )}
            </section>
          )}

          {selected?.resolved_by && (
            <div className="rounded-lg border border-line bg-panel-2/40 px-3.5 py-2.5 text-xs text-muted">
              <span className="font-medium text-fg">
                {t('changeRuns:detail.resolvedBy', { name: selected.resolved_by })}
              </span>
              {selected.resolution && (
                <span className="ml-2">
                  · {t(`changeRuns:unknown.outcome.${selected.resolution}`, { defaultValue: selected.resolution })}
                </span>
              )}
            </div>
          )}
        </div>
      )}
    </Drawer>
  );
}
