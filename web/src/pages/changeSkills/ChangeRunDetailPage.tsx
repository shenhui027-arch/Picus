import {
  AlertTriangle,
  CheckCircle2,
  ChevronDown,
  ChevronUp,
  Clock,
  ExternalLink,
  Layers,
  Play,
  RefreshCw,
  RotateCcw,
  ShieldAlert,
  ShieldCheck,
  XCircle,
} from 'lucide-react';
import { Fragment, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate, useParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatDateTime } from '../../lib/format';
import { useMe, useTimezone } from '../../lib/session';
import {
  Ago,
  Badge,
  Button,
  ConfirmDialog,
  EmptyState,
  Page,
  Panel,
  SkeletonRows,
  Spinner,
  Textarea,
  Tooltip,
  toast,
} from '../../ui';
import { Crumbs } from '../devices/blocks';
import { clockText, useNow } from '../terminal/clock';
import { shortDigest } from './model';
import { RollbackDialog } from './RollbackDialog';
import {
  useCancelChangeRun,
  useChangeRun,
  useRefreshPrecheck,
  useRequestGroupApproval,
  useResumeChangeRun,
  type StepRecord,
} from './runsApi';
import {
  buildProgressMatrix,
  canResolveUnknownStep,
  canShowGroupApproval,
  formatRunVersions,
  hasPrecheckFailure,
  isRunFrozen,
  observeRemainingMs,
  partitionRollback,
  type MatrixCell,
} from './runsModel';
import { formatHostReason, RunStatusBadge, StepStatusBadge, useReasonText } from './runsParts';
import { StepDrawer, type StepDrawerTarget } from './StepDrawer';
import { UnknownResolveDialog } from './UnknownResolveDialog';

export function ChangeRunDetailPage() {
  const { t } = useTranslation(['changeRuns', 'changeSkills', 'common', 'ui']);
  const id = Number(useParams().id);
  const navigate = useNavigate();
  const timezone = useTimezone();
  const me = useMe().data;
  const reasonText = useReasonText();

  const runQuery = useChangeRun(id);
  const refresh = useRefreshPrecheck(id);
  const resume = useResumeChangeRun(id);
  const requestGroup = useRequestGroupApproval(id);
  const cancelRun = useCancelChangeRun(id);

  const [drawerTarget, setDrawerTarget] = useState<StepDrawerTarget | null>(null);
  const [resolveTarget, setResolveTarget] = useState<StepRecord | null>(null);
  const [rollbackOpen, setRollbackOpen] = useState(false);
  const [cancelOpen, setCancelOpen] = useState(false);
  const [cancelNote, setCancelNote] = useState('');
  const [groupOpen, setGroupOpen] = useState(false);
  const [precheckOpenChoice, setPrecheckOpenChoice] = useState<boolean | null>(null);

  const now = useNow(1000);
  const run = runQuery.data;

  const matrix = useMemo(() => (run ? buildProgressMatrix(run) : null), [run]);
  const rollback = useMemo(() => (run ? partitionRollback(run) : null), [run]);

  if (runQuery.isPending) {
    return (
      <Page>
        <Crumbs
          items={[
            { label: t('changeSkills:title'), to: '/change-skills' },
            { label: t('changeRuns:tabs.runs'), to: '/change-skills/runs' },
            { label: `#${id}` },
          ]}
        />
        <Panel>
          <SkeletonRows rows={6} />
        </Panel>
      </Page>
    );
  }

  if (runQuery.isError || !run || !matrix || !rollback) {
    const missing = runQuery.error instanceof ApiError && runQuery.error.status === 404;
    return (
      <Page>
        <Crumbs
          items={[
            { label: t('changeSkills:title'), to: '/change-skills' },
            { label: t('changeRuns:tabs.runs'), to: '/change-skills/runs' },
            { label: `#${id}` },
          ]}
        />
        <Panel>
          <EmptyState
            tone={missing ? 'neutral' : 'bad'}
            title={missing ? t('changeRuns:detail.notFound') : t('changeRuns:detail.loadFailed')}
            action={
              missing ? (
                <Button size="sm" onClick={() => void navigate('/change-skills/runs')}>
                  {t('changeRuns:detail.backToRuns')}
                </Button>
              ) : (
                <Button size="sm" onClick={() => void runQuery.refetch()}>
                  {t('common:retry')}
                </Button>
              )
            }
          >
            {!missing && runQuery.error?.message}
          </EmptyState>
        </Panel>
      </Page>
    );
  }

  const precheckFailed = hasPrecheckFailure(run);
  const version = formatRunVersions(run.from_version, run.to_version);
  const frozen = isRunFrozen(run.status);
  const showGroupBtn = canShowGroupApproval(run);
  const canRefresh =
    run.can_start &&
    (run.status === 'precheck_failed' || run.status === 'ready' || run.status === 'paused');
  const canBeginOrResume = run.can_start && (run.status === 'ready' || run.status === 'paused');
  const unknownStep =
    run.status === 'unknown'
      ? (run.steps ?? []).find(step => step.status === 'unknown') ?? null
      : null;
  const canResolveUnknown =
    unknownStep !== null && canResolveUnknownStep(run, unknownStep, me?.username);

  const activeObserve = (run.steps ?? []).find(
    step =>
      step.phase === 'observe' &&
      (step.status === 'dispatched' || step.status === 'approved'),
  );
  const activeObserveLeft = activeObserve
    ? observeRemainingMs(activeObserve, run.plan.observe_seconds, now)
    : null;

  const showRollbackPanel =
    rollback.steps.length > 0 ||
    rollback.manualItems.length > 0 ||
    run.status === 'rolling_back' ||
    run.status === 'rolled_back' ||
    run.status === 'rollback_failed';

  const mutationError = refresh.error ?? resume.error ?? requestGroup.error ?? cancelRun.error;
  const precheckHosts = run.precheck ?? [];
  const hasPrecheck = precheckHosts.length > 0;
  const allPrecheckOk = hasPrecheck && precheckHosts.every(host => host.ok);
  const enteredExecution = !['prechecking', 'precheck_failed', 'ready'].includes(run.status);
  const precheckCollapsedByDefault = enteredExecution && allPrecheckOk;
  const precheckExpanded = precheckOpenChoice ?? !precheckCollapsedByDefault;

  const precheckPanel = hasPrecheck ? (
    precheckCollapsedByDefault && !precheckExpanded ? (
      <section className="flex flex-wrap items-center gap-2 rounded-[var(--radius-panel)] border border-line bg-panel px-4 py-2.5 text-[13px]">
        <CheckCircle2 size={15} aria-hidden className="shrink-0 text-ok" />
        <h2 className="m-0 text-[13px] font-semibold text-fg">{t('changeRuns:detail.precheck')}</h2>
        <Badge tone="ok">{t('changeRuns:stepStatus.succeeded')}</Badge>
        <Badge tone="neutral">{precheckHosts.length}</Badge>
        {run.precheck_at && (
          <span className="text-xs text-dim">
            {formatDateTime(run.precheck_at, timezone, { dateStyle: 'short', timeStyle: 'short' })}
          </span>
        )}
        <Button
          size="sm"
          variant="ghost"
          className="ml-auto"
          aria-expanded={false}
          aria-label={t('changeRuns:detail.precheck')}
          onClick={() => setPrecheckOpenChoice(true)}
        >
          <ChevronDown size={14} aria-hidden />
        </Button>
      </section>
    ) : (
      <Panel
        title={t('changeRuns:detail.precheck')}
        actions={
          <div className="flex items-center gap-2">
            {run.precheck_at && (
              <span className="text-xs text-dim">
                {formatDateTime(run.precheck_at, timezone, { dateStyle: 'short', timeStyle: 'short' })}
              </span>
            )}
            {precheckCollapsedByDefault && (
              <Button
                size="sm"
                variant="ghost"
                aria-expanded={true}
                aria-label={t('changeRuns:detail.precheck')}
                onClick={() => setPrecheckOpenChoice(false)}
              >
                <ChevronUp size={14} aria-hidden />
              </Button>
            )}
          </div>
        }
      >
        <div className="flex flex-col divide-y divide-panel-2">
          {precheckHosts.map(host => (
            <div key={host.device_id} className="flex flex-col gap-2 px-4 py-3 text-xs">
              <div className="flex flex-wrap items-center gap-2">
                {host.ok ? (
                  <CheckCircle2 size={14} aria-hidden className="text-ok" />
                ) : (
                  <XCircle size={14} aria-hidden className="text-bad" />
                )}
                <code className="font-mono text-[13px] font-semibold text-fg">{host.device}</code>
                <Badge tone={host.ok ? 'ok' : 'bad'}>
                  {host.ok ? t('changeRuns:stepStatus.succeeded') : t('changeRuns:status.precheck_failed')}
                </Badge>
                {host.result?.package_manager && (
                  <Badge tone="neutral">
                    {t('changeRuns:detail.packageManager')}: {host.result.package_manager}
                  </Badge>
                )}
                {host.result && (
                  <span className="text-muted">
                    {t('changeRuns:detail.backupFree', { mb: host.result.backup_free_mb })}
                  </span>
                )}
                {host.result?.terminal_open && (
                  <Badge tone="warn">{t('changeRuns:reasons.terminal_open')}</Badge>
                )}
              </div>

              {(host.reasons?.length ?? 0) > 0 && (
                <ul className="m-0 flex list-disc flex-col gap-0.5 pl-5 text-bad-text">
                  {host.reasons!.map((item, idx) => (
                    <li key={`${item.reason}-${idx}`}>
                      {item.seq ? `#${item.seq} · ` : ''}
                      {formatHostReason(item, reasonText)}
                    </li>
                  ))}
                </ul>
              )}

              {host.result && (host.result.actions.length > 0 || host.result.probes.length > 0) && (
                <div className="flex flex-wrap gap-2 pt-0.5">
                  {host.result.actions.map(finding => (
                    <div
                      key={finding.key}
                      className="rounded border border-line bg-bg/50 px-2.5 py-1.5 font-mono text-[11px]"
                    >
                      <span className={finding.ok ? 'text-ok' : 'text-bad'}>{finding.key}</span>
                      {finding.installed_version && (
                        <span className="ml-2 text-muted">{t('changeRuns:detail.installedVersion', { version: finding.installed_version })}</span>
                      )}
                      {finding.artifact && (
                        <span className="ml-2 text-dim">{t('changeRuns:detail.packageDigest', { digest: shortDigest(finding.artifact.sha256) })}</span>
                      )}
                      {!finding.ok && finding.reason && (
                        <span className="ml-2 font-sans text-bad-text">{reasonText(finding.reason)}</span>
                      )}
                    </div>
                  ))}
                  {host.result.probes.map(probe => (
                    <div
                      key={probe.key}
                      className="rounded border border-line bg-bg/50 px-2.5 py-1.5 font-mono text-[11px]"
                    >
                      <span className={probe.ok ? 'text-ok' : 'text-bad'}>{probe.key}</span>
                      {probe.version && <span className="ml-2 text-fg">{probe.version}</span>}
                    </div>
                  ))}
                </div>
              )}
            </div>
          ))}
        </div>
      </Panel>
    )
  ) : null;

  function openMatrixCell(cell: MatrixCell, fallbackTitle: string) {
    setDrawerTarget({
      title: cell.planned?.title || fallbackTitle,
      planned: cell.planned,
      latest: cell.latest,
      attempts: cell.attempts,
    });
  }

  return (
    <Page>
      <div className="flex flex-col gap-3">
        <Crumbs
          items={[
            { label: t('changeSkills:title'), to: '/change-skills' },
            { label: t('changeRuns:tabs.runs'), to: '/change-skills/runs' },
            { label: `#${run.id} ${run.skill_name}` },
          ]}
        />

        <header className="flex flex-wrap items-start justify-between gap-3">
          <div className="flex min-w-0 flex-[1_1_20rem] flex-col gap-1.5 [overflow-wrap:anywhere]">
            <div className="flex flex-wrap items-center gap-2">
              <h1 className="m-0 text-xl font-semibold leading-7">
                #{run.id} {run.skill_name}
              </h1>
              <Badge tone="neutral">v{run.revision}</Badge>
              <RunStatusBadge status={run.status} />
              <Badge tone={run.mode === 'group' ? 'info' : 'neutral'}>
                {t(`changeRuns:mode.${run.mode}`, { defaultValue: run.mode })}
              </Badge>
              {run.environment && <Badge tone="neutral">{run.environment}</Badge>}
            </div>

            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted">
              {version && <code className="font-mono text-fg">{version}</code>}
              {run.component && <code className="font-mono text-fg">{run.component}</code>}
              <span>
                {t('changeRuns:list.columns.requester')}: <strong className="font-medium text-fg">{run.requested_by}</strong>
              </span>
              <Ago at={run.created_at} timezone={timezone} />
              <span>
                {t('changeRuns:detail.expiresAt')}: {formatDateTime(run.expires_at, timezone, { dateStyle: 'short', timeStyle: 'short' })}
              </span>
              {run.rollback_expires_at && (
                <span>
                  {t('changeRuns:detail.rollbackExpiresAt')}: {formatDateTime(run.rollback_expires_at, timezone, { dateStyle: 'short', timeStyle: 'short' })}
                </span>
              )}
              <Badge tone={run.eligibility.eligible ? 'ok' : 'neutral'}>
                <span className="inline-flex items-center gap-1">
                  <ShieldCheck size={12} aria-hidden />
                  {t('changeRuns:start.eligibility', { count: run.eligibility.successes })}
                </span>
              </Badge>
              <Link
                to={`/change-skills/${run.revision_id}`}
                className="inline-flex items-center gap-1 text-accent-fg hover:underline"
              >
                <ExternalLink size={11} aria-hidden />
                {t('changeRuns:detail.openSkill')}
              </Link>
              {run.group_request_id && (
                <Link
                  to={`/approvals?id=${run.group_request_id}`}
                  className="inline-flex items-center gap-1 text-accent-fg hover:underline"
                >
                  <Layers size={11} aria-hidden />
                  {t('changeRuns:detail.openGroupApproval')} #{run.group_request_id}
                </Link>
              )}
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {canRefresh && (
              <Button
                variant={run.status === 'precheck_failed' ? 'primary' : 'secondary'}
                disabled={refresh.isPending}
                onClick={() => refresh.mutate()}
              >
                {refresh.isPending ? <Spinner /> : <RefreshCw size={14} aria-hidden />}
                {t('changeRuns:detail.refresh')}
              </Button>
            )}

            {canBeginOrResume && (
              <Button
                variant="primary"
                disabled={resume.isPending}
                onClick={() => resume.mutate()}
              >
                {resume.isPending ? <Spinner /> : <Play size={14} aria-hidden />}
                {t(run.status === 'ready' ? 'changeRuns:detail.begin' : 'changeRuns:detail.resume')}
              </Button>
            )}

            {showGroupBtn && (
              <Tooltip content={t('changeRuns:detail.groupNote')}>
                <Button disabled={requestGroup.isPending} onClick={() => setGroupOpen(true)}>
                  <Layers size={14} aria-hidden />
                  {t('changeRuns:detail.groupApproval')}
                </Button>
              </Tooltip>
            )}

            {run.can_rollback && (
              <Button variant="danger" onClick={() => setRollbackOpen(true)}>
                <RotateCcw size={14} aria-hidden />
                {t('changeRuns:detail.rollback')}
              </Button>
            )}

            {run.can_cancel && (
              <Button variant="ghost" onClick={() => setCancelOpen(true)}>
                <XCircle size={14} aria-hidden />
                {t('changeRuns:detail.cancel')}
              </Button>
            )}
          </div>
        </header>

        {run.rollback_unavailable_reason && (
          <p role="status" className="m-0 text-xs text-muted">
            {t('changeRuns:detail.rollbackUnavailable', { reason: reasonText(run.rollback_unavailable_reason) })}
          </p>
        )}

        {mutationError && (
          <p role="alert" className="m-0 rounded-lg border border-bad-line bg-bad-soft px-3.5 py-2 text-[13px] text-bad-text">
            {mutationError.message}
          </p>
        )}

        {precheckFailed && (
          <div role="alert" className="flex flex-wrap items-center gap-3 rounded-[10px] border border-bad-line bg-bad-soft px-4 py-3 text-[13px]">
            <ShieldAlert size={16} aria-hidden className="shrink-0 text-bad" />
            <div className="min-w-0 flex-1">
              <p className="m-0 font-semibold text-bad-text">{t('changeRuns:detail.nothingWritten')}</p>
              {run.reason && (
                <p className="m-0 mt-0.5 text-muted">
                  {reasonText(run.reason, run.precheck?.flatMap(host => host.reasons ?? []).find(item => item.reason === run.reason)?.detail)}
                </p>
              )}
            </div>
          </div>
        )}

        {frozen && (
          <div role="alert" className="flex flex-wrap items-center gap-3 rounded-[10px] border border-warn/40 bg-warn-soft px-4 py-3 text-[13px]">
            <AlertTriangle size={16} aria-hidden className="shrink-0 text-warn" />
            <div className="min-w-0 flex-1">
              <p className="m-0 font-semibold text-warn">{t('changeRuns:detail.frozen')}</p>
              {run.reason && <p className="m-0 mt-0.5 text-fg">{reasonText(run.reason)}</p>}
            </div>
            {canResolveUnknown && unknownStep && (
              <Button size="sm" variant="primary" onClick={() => setResolveTarget(unknownStep)}>
                {t('changeRuns:unknown.title')}
              </Button>
            )}
          </div>
        )}

        {activeObserve && activeObserveLeft !== null && (
          <div role="status" className="flex items-center gap-2 rounded-[10px] border border-accent/40 bg-accent-soft px-4 py-2.5 text-[13px] text-accent-text">
            <Clock size={15} aria-hidden />
            <span className="font-medium tabular-nums">
              {t('changeRuns:detail.observeRemaining', { time: clockText(activeObserveLeft) })}
            </span>
          </div>
        )}
      </div>

      {precheckFailed && precheckPanel}

      {/* Progress matrix */}
      <Panel
        title={t('changeRuns:detail.matrix')}
        actions={
          run.plan.observe_seconds > 0 && (
            <span className="text-xs text-dim">
              {t('changeRuns:detail.observe', { seconds: run.plan.observe_seconds })}
            </span>
          )
        }
      >
        <div className="overflow-x-auto">
          <table className="w-full min-w-[780px] border-collapse text-[13px]">
            <thead>
              <tr className="border-b border-line text-left text-xs text-dim">
                <th rowSpan={2} className="w-[180px] bg-panel px-4 py-2.5 font-medium align-bottom">
                  {t('changeRuns:detail.host')}
                </th>
                {matrix.phaseGroups.map(group => (
                  <th
                    key={group.phase}
                    colSpan={group.columns.length}
                    className="border-l border-panel-2 px-3 py-2 text-center font-semibold text-muted"
                  >
                    {t(`changeRuns:phase.${group.phase}`)}
                  </th>
                ))}
              </tr>
              <tr className="border-b border-line text-left text-xs text-muted">
                {matrix.columns.map(col => (
                  <th key={col.key} className="border-l border-panel-2 px-3 py-2 font-medium">
                    <span className="block truncate">{col.title || t(`changeRuns:phase.${col.phase}`)}</span>
                    {col.action && col.action !== col.title && <code className="font-mono text-[11px] text-dim">{col.action}</code>}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody className="divide-y divide-panel-2">
              {matrix.roleGroups.map(group => (
                <Fragment key={group.role}>
                  <tr className="bg-panel-2/35">
                    <td colSpan={1 + matrix.columns.length} className="px-4 py-1.5 text-xs font-semibold text-muted">
                      <code className="font-mono text-fg">{group.role}</code>
                      <span className="ml-2 text-dim">#{group.order}</span>
                    </td>
                  </tr>
                  {group.hosts.map((host, hostIdx) => (
                    <tr key={host.deviceId} className="align-top">
                      <td className="px-4 py-3 font-mono text-xs font-medium text-fg">
                        {host.deviceName}
                      </td>
                      {matrix.columns.map(col => {
                        if (col.phase === 'observe') {
                          if (hostIdx > 0) return null;
                          const cell = group.observeCell;
                          const step = cell?.latest ?? null;
                          const left = step
                            ? observeRemainingMs(step, run.plan.observe_seconds, now)
                            : null;
                          return (
                            <td
                              key={col.key}
                              rowSpan={group.hosts.length}
                              className="border-l border-panel-2 px-3 py-3 align-middle"
                            >
                              {cell ? (
                                <button
                                  type="button"
                                  onClick={() => openMatrixCell(cell, t('changeRuns:phase.observe'))}
                                  className="motion-fast flex w-full flex-col items-start gap-1 rounded-lg border border-line bg-bg/50 px-2.5 py-2 text-left transition-colors hover:border-line-strong hover:bg-panel-2/50"
                                >
                                  {step ? <StepStatusBadge status={step.status} /> : <Badge>{t('changeRuns:stepStatus.waiting')}</Badge>}
                                  {left !== null && (
                                    <span className="font-mono text-xs tabular-nums text-accent-text">
                                      {clockText(left)}
                                    </span>
                                  )}
                                </button>
                              ) : (
                                <span className="text-xs text-dim">—</span>
                              )}
                            </td>
                          );
                        }

                        const cell = host.cells[col.key];
                        if (!cell) {
                          return (
                            <td key={col.key} className="border-l border-panel-2 px-3 py-3 text-xs text-dim">
                              —
                            </td>
                          );
                        }
                        const step = cell.latest;
                        const approvalKind = step?.approval ?? cell.planned?.approval ?? 'none';
                        return (
                          <td key={col.key} className="border-l border-panel-2 px-2.5 py-2.5">
                            <div className="motion-fast relative flex w-full flex-col items-start gap-1 rounded-lg border border-line bg-bg/50 px-2.5 py-2 text-left transition-colors hover:border-line-strong hover:bg-panel-2/50">
                              <button
                                type="button"
                                onClick={() => openMatrixCell(cell, col.title)}
                                className="flex flex-wrap items-center gap-1 text-left after:absolute after:inset-0 after:rounded-lg after:content-[''] focus-visible:outline-none focus-visible:after:outline-2 focus-visible:after:outline-offset-2 focus-visible:after:outline-accent-fg"
                              >
                                {step ? <StepStatusBadge status={step.status} /> : <Badge>{t('changeRuns:stepStatus.waiting')}</Badge>}
                                {step && step.attempt > 1 && (
                                  <Badge tone="neutral">
                                    {t('changeRuns:detail.attempt', { count: step.attempt })}
                                  </Badge>
                                )}
                                {step?.already_at && (
                                  <Badge tone="info">{t('changeRuns:detail.alreadyAt')}</Badge>
                                )}
                              </button>

                              <div className="pointer-events-none relative z-10 flex flex-wrap items-center gap-1.5 text-[11px] text-dim">
                                {step?.reason === 'version_unchecked' ? (
                                  <span>{t('changeRuns:reasons.version_unchecked')}</span>
                                ) : step?.request_id ? (
                                  <Link
                                    to={`/approvals?id=${step.request_id}`}
                                    className="pointer-events-auto font-medium text-accent-fg hover:underline"
                                  >
                                    {step.status === 'awaiting_approval'
                                      ? t('changeRuns:detail.openApproval')
                                      : `#${step.request_id}`}
                                  </Link>
                                ) : approvalKind !== 'none' ? (
                                  <span>{t(`changeRuns:approval.${approvalKind}`)}</span>
                                ) : null}
                              </div>
                            </div>
                          </td>
                        );
                      })}
                    </tr>
                  ))}
                </Fragment>
              ))}
            </tbody>
          </table>
        </div>
      </Panel>

      {/* Precheck panel */}
      {!precheckFailed && precheckPanel}

      {/* Rollback section (separate segment) */}
      {showRollbackPanel && (
        <Panel
          title={
            <span className="inline-flex items-center gap-2">
              <RotateCcw size={14} aria-hidden className="text-muted" />
              {t('changeRuns:rollback.title')}
            </span>
          }
          actions={<Badge tone="neutral">{t('changeRuns:rollback.onlyPoint')}</Badge>}
        >
          <div className="flex flex-col divide-y divide-panel-2">
            {rollback.steps.map(group => {
              const step = group.latest;
              return (
                <div
                  key={`${group.seq}:${group.deviceId}`}
                  className="flex flex-wrap items-center gap-2 px-4 py-3 text-xs"
                >
                  <button
                    type="button"
                    onClick={() =>
                      setDrawerTarget({
                        title: `${t('changeRuns:direction.rollback')} #${step.seq}`,
                        latest: step,
                        attempts: group.attempts,
                      })
                    }
                    className="flex flex-wrap items-center gap-2 text-left hover:underline"
                  >
                    <StepStatusBadge status={step.status} />
                    <span className="tabular-nums text-dim">#{step.seq}</span>
                    <code className="font-mono font-medium text-fg">{step.device_name}</code>
                    {step.action && <code className="font-mono text-code-fg">{step.action}</code>}
                    {step.attempt > 1 && (
                      <Badge tone="neutral">{t('changeRuns:detail.attempt', { count: step.attempt })}</Badge>
                    )}
                  </button>
                  {step.request_id && (
                    <Link
                      to={`/approvals?id=${step.request_id}`}
                      className="ml-auto text-accent-fg hover:underline"
                    >
                      {t('changeRuns:detail.openApproval')} #{step.request_id}
                    </Link>
                  )}
                </div>
              );
            })}

            {rollback.manualItems.map(item => (
              <div
                key={`manual-${item.forSeq}`}
                className="flex flex-wrap items-center gap-2 px-4 py-3 text-xs"
              >
                <Badge tone="warn">{t('changeRuns:rollback.manual')}</Badge>
                <span className="tabular-nums text-dim">#{item.forSeq}</span>
                <code className="font-mono text-fg">{item.device}</code>
                <span className="font-medium text-fg">{item.title}</span>
                <span className="text-muted">{item.manual}</span>
              </div>
            ))}
          </div>
        </Panel>
      )}

      {/* Drawers and dialogs */}
      <StepDrawer
        run={run}
        target={drawerTarget}
        open={Boolean(drawerTarget)}
        currentUsername={me?.username}
        onClose={() => setDrawerTarget(null)}
        onOpenResolve={step => {
          setDrawerTarget(null);
          setResolveTarget(step);
        }}
      />

      {!me || me.username === run.requested_by ? null : (
        <UnknownResolveDialog
          runId={run.id}
          step={resolveTarget}
          open={Boolean(resolveTarget)}
          onClose={() => setResolveTarget(null)}
        />
      )}

      <RollbackDialog run={run} open={rollbackOpen && run.can_rollback} onClose={() => setRollbackOpen(false)} />

      <ConfirmDialog
        open={groupOpen}
        onOpenChange={setGroupOpen}
        tone="primary"
        title={t('changeRuns:detail.groupApproval')}
        confirm={t('changeRuns:detail.groupApproval')}
        pending={requestGroup.isPending}
        error={requestGroup.error?.message}
        onConfirm={() => {
          requestGroup.mutate(undefined, {
            onSuccess: () => {
              setGroupOpen(false);
              toast({ title: t('changeRuns:detail.groupApproval'), tone: 'ok' });
            },
          });
        }}
      >
        {t('changeRuns:detail.groupNote')}
      </ConfirmDialog>

      <ConfirmDialog
        open={cancelOpen}
        onOpenChange={next => {
          if (!next) setCancelNote('');
          setCancelOpen(next);
        }}
        title={t('changeRuns:detail.cancel')}
        confirm={t('changeRuns:detail.cancel')}
        pending={cancelRun.isPending}
        error={cancelRun.error?.message}
        onConfirm={() => {
          cancelRun.mutate(cancelNote.trim(), {
            onSuccess: () => {
              setCancelNote('');
              setCancelOpen(false);
              toast({ title: t('changeRuns:status.cancelled') });
            },
          });
        }}
      >
        <div className="flex flex-col gap-2.5">
          <p className="m-0">{t('changeRuns:detail.cancelConfirm')}</p>
          <Textarea
            rows={2}
            maxLength={500}
            value={cancelNote}
            onChange={event => setCancelNote(event.target.value)}
            placeholder={t('changeRuns:start.note')}
          />
        </div>
      </ConfirmDialog>
    </Page>
  );
}
