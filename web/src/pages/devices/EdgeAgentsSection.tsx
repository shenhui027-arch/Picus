import { MoreHorizontal, TriangleAlert } from 'lucide-react';
import { Fragment, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate } from 'react-router';
import { formatAgo } from '../../lib/format';
import {
  Badge,
  Button,
  ConfirmDialog,
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuLabel,
  DropdownMenuSeparator,
  DropdownMenuTrigger,
  IconButton,
  toast,
  Tooltip,
  WarningBanner,
} from '../../ui';
import {
  agentStatus,
  useApproveAgent,
  useConfirmMerge,
  useRejectAgent,
  useRemoveAgent,
  useSplitAgent,
  type Agent,
  type AgentStatus,
  type ConflictDevice,
  type Device,
} from './api';
import {
  agentErrorText,
  canManageSingleAgent,
  groupAgentCapabilities,
  isHostFallbackActive,
  multiAgentSegments,
  normalizeRuntime,
  splitAroundPlaceholder,
} from './edgeAgents';
import { formatAt } from './format';
import { newerRelease } from './release';

const statusDotStyle: Record<AgentStatus, string> = {
  online: 'bg-ok',
  offline: 'bg-dim',
  pending_approval: 'bg-warn',
};

const statusBadgeTone: Record<AgentStatus, 'ok' | 'neutral' | 'warn'> = {
  online: 'ok',
  offline: 'neutral',
  pending_approval: 'warn',
};

/** Small status dot for an individual Edge runtime segment or row. */
export function AgentStatusDot({ status }: { status: AgentStatus }) {
  return <span aria-hidden className={`inline-block size-1.5 shrink-0 rounded-full ${statusDotStyle[status]}`} />;
}

/** Compact pill shown next to the device name when a machine runs 2+ Edges. */
export function MultiEdgePill({ device }: { device: Pick<Device, 'agents' | 'edge_runtimes' | 'status'> }) {
  const { t } = useTranslation('devices');
  const segments = multiAgentSegments(device);
  if (segments.length < 2) return null;

  const sentinel = '\u0000';
  const [prefix, suffix] = splitAroundPlaceholder(t('edgeAgents.oneDevice', { runtimes: sentinel }), sentinel);
  const joiner = t('edgeAgents.join');
  const tooltipText = segments
    .map(seg => `${t(`edgeAgents.runtime.${seg.runtime}`)} · ${t(`edgeAgents.status.${seg.status}`)}`)
    .join(joiner);

  return (
    <Tooltip content={tooltipText}>
      <span
        tabIndex={0}
        className="inline-flex flex-wrap items-center gap-1 rounded-md border border-line bg-panel-2/80 px-1.5 py-0.5 text-[11px] leading-4 text-muted outline-offset-2"
      >
        {prefix && <span>{prefix}</span>}
        {segments.map((seg, index) => (
          <Fragment key={seg.key}>
            {index > 0 && <span className="text-dim">{joiner.trim()}</span>}
            <span className="inline-flex items-center gap-1 font-medium text-fg">
              <AgentStatusDot status={seg.status} />
              <span>{t(`edgeAgents.runtime.${seg.runtime}`)}</span>
            </span>
          </Fragment>
        ))}
        {suffix && <span>{suffix}</span>}
      </span>
    </Tooltip>
  );
}

/** Alert strip for devices sharing a machine ID across different machines (cloned image). */
export function MachineConflictBanner({ compact = false }: { compact?: boolean }) {
  const { t } = useTranslation('devices');
  if (!compact) {
    return <WarningBanner title={t('edgeAgents.machineConflict')}>{t('edgeAgents.machineConflictHint')}</WarningBanner>;
  }
  return (
    <div role="alert" className="flex items-start gap-2 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2.5 text-xs leading-5">
      <TriangleAlert size={14} aria-hidden className="mt-0.5 shrink-0 text-warn" />
      <div className="min-w-0 flex-1">
        <p className="font-semibold text-warn">{t('edgeAgents.machineConflict')}</p>
        <p className="mt-0.5 text-fg">{t('edgeAgents.machineConflictHint')}</p>
      </div>
    </div>
  );
}

/** Lists the devices sharing this machine ID; an administrator can confirm one and merge it in. */
export function MachineConflictReview({ device, isAdmin }: { device: Device; isAdmin: boolean }) {
  const { t } = useTranslation('devices');
  const merge = useConfirmMerge();
  const [target, setTarget] = useState<ConflictDevice | null>(null);
  const others = device.machine_conflict_with ?? [];
  return (
    <div className="space-y-2">
      <MachineConflictBanner compact />
      {others.length > 0 && (
        <ul className="space-y-1.5">
          {others.map(other => (
            <li key={other.id} className="flex items-center justify-between gap-3 rounded-md border border-line px-3 py-2 text-xs">
              <Link to={`/devices/hosts/${other.id}`} className="min-w-0 truncate font-medium text-accent-fg hover:underline">
                {other.name} · {t(`edgeAgents.status.${other.status}`)}
              </Link>
              {isAdmin && (
                <Button size="sm" variant="secondary" onClick={() => setTarget(other)}>
                  {t('edgeAgents.mergeConfirm')}
                </Button>
              )}
            </li>
          ))}
        </ul>
      )}
      <ConfirmDialog
        open={target !== null}
        onOpenChange={open => {
          if (!open && !merge.isPending) setTarget(null);
        }}
        title={t('edgeAgents.mergeTitle')}
        confirm={t('edgeAgents.mergeConfirm')}
        pending={merge.isPending}
        tone="primary"
        error={merge.error ? String((merge.error as Error).message) : undefined}
        onConfirm={() => {
          if (!target) return;
          merge.mutate(
            { deviceId: device.id, sourceId: target.id },
            {
              onSuccess: () => {
                toast({ title: t('edgeAgents.merged'), tone: 'ok' });
                setTarget(null);
              },
            },
          );
        }}
      >
        {t('edgeAgents.mergeDescription', { name: target?.name ?? '' })}
      </ConfirmDialog>
    </div>
  );
}

type PendingAction = { kind: 'remove' | 'split' | 'approve' | 'reject'; agent: Agent } | null;

/** Per-Edge rows inside EdgeGrantsSection: runtime, status, version, last heartbeat, grouped capabilities, and admin actions. */
export function EdgeAgentsList({
  device,
  now,
  timezone,
  isAdmin = false,
  recommended = '',
}: {
  device: Device;
  now?: string;
  timezone?: string;
  isAdmin?: boolean;
  recommended?: string;
}) {
  const { t } = useTranslation('devices');
  const navigate = useNavigate();
  const removeAgent = useRemoveAgent();
  const splitAgent = useSplitAgent();
  const approveAgent = useApproveAgent();
  const rejectAgent = useRejectAgent();
  const [action, setAction] = useState<PendingAction>(null);

  const agents = device.agents ?? [];
  const fallbackActive = isHostFallbackActive(agents);
  const canManage = canManageSingleAgent(agents);

  if (agents.length === 0 && !fallbackActive) return null;

  const activeMutation =
    action?.kind === 'remove'
      ? removeAgent
      : action?.kind === 'split'
        ? splitAgent
        : action?.kind === 'approve'
          ? approveAgent
          : action?.kind === 'reject'
            ? rejectAgent
            : null;

  const openAction = (kind: NonNullable<PendingAction>['kind'], agent: Agent) => {
    removeAgent.reset();
    splitAgent.reset();
    approveAgent.reset();
    rejectAgent.reset();
    setAction({ kind, agent });
  };

  const confirmAction = () => {
    if (!action) return;
    const target = { deviceId: device.id, agentId: action.agent.id };
    switch (action.kind) {
      case 'remove':
        removeAgent.mutate(target, {
          onSuccess: () => {
            setAction(null);
            toast({ title: t('edgeAgents.removed'), tone: 'ok' });
          },
        });
        break;
      case 'split':
        splitAgent.mutate(target, {
          onSuccess: result => {
            setAction(null);
            toast({ title: t('edgeAgents.splitDone'), tone: 'ok' });
            navigate(`/devices/hosts/${result.device_id}`);
          },
        });
        break;
      case 'approve':
        approveAgent.mutate(target, {
          onSuccess: () => {
            setAction(null);
            toast({ title: t('edgeAgents.approved'), tone: 'ok' });
          },
        });
        break;
      case 'reject':
        rejectAgent.mutate(target, {
          onSuccess: () => {
            setAction(null);
            toast({ title: t('edgeAgents.rejected'), tone: 'ok' });
          },
        });
        break;
    }
  };

  const dialogTitle = action ? t(`edgeAgents.${action.kind}`) : '';
  const dialogDescription = action ? t(`edgeAgents.${action.kind}Confirm`) : '';
  const dialogConfirm = action
    ? action.kind === 'remove'
      ? t('remove.confirm')
      : t(`edgeAgents.${action.kind}`)
    : '';
  const dialogTone = action?.kind === 'split' || action?.kind === 'approve' ? 'primary' : 'danger';
  const dialogError = activeMutation?.isError
    ? agentErrorText(activeMutation.error, t('edgeAgents.lastAgent'))
    : undefined;

  return (
    <div className="flex flex-col gap-2">
      {fallbackActive && (
        <div role="status" className="flex items-start gap-2 rounded-lg border border-warn/40 bg-warn-soft px-3 py-2 text-xs leading-5 text-warn">
          <TriangleAlert size={13} aria-hidden className="mt-0.5 shrink-0" />
          <span>{t('edgeAgents.fallback')}</span>
        </div>
      )}

      {agents.length > 0 && (
        <ul className="divide-y divide-line rounded-lg border border-line bg-panel-2/35">
          {agents.map(agent => {
            const runtime = normalizeRuntime(agent.runtime);
            const link = agent.edge_link;
            const upgrade =
              Boolean(agent.edge_version) &&
              link?.status !== 'edge_outdated' &&
              newerRelease(recommended, agent.edge_version);
            const groups = groupAgentCapabilities(agent.capabilities);
            const isPending = agentStatus(agent) === 'pending_approval';

            return (
              <li key={agent.id} className="flex flex-col gap-1.5 px-3 py-2.5">
                <div className="flex flex-wrap items-center gap-x-2 gap-y-1">
                  <AgentStatusDot status={agentStatus(agent)} />
                  <span className="text-[13px] font-medium text-fg">{t(`edgeAgents.runtime.${runtime}`)}</span>
                  <Badge tone={statusBadgeTone[agentStatus(agent)]}>{t(`edgeAgents.status.${agentStatus(agent)}`)}</Badge>

                  {agent.edge_version ? (
                    <span className="font-mono text-xs text-muted">{agent.edge_version}</span>
                  ) : (
                    <span className="text-xs text-dim">{t('grants.unknown')}</span>
                  )}
                  {link && (
                    <span className="text-xs tabular-nums text-muted">
                      {t('grants.protocol', { n: link.protocol || '—' })}
                    </span>
                  )}
                  {link?.status === 'edge_outdated' && (
                    recommended ? (
                      <Tooltip content={t('grants.upgradeHint', { version: recommended })}>
                        <span tabIndex={0} className="rounded-sm outline-offset-2">
                          <Badge tone="bad">{t('grants.edgeOutdated')}</Badge>
                        </span>
                      </Tooltip>
                    ) : (
                      <Badge tone="bad">{t('grants.edgeOutdated')}</Badge>
                    )
                  )}
                  {link?.status === 'server_outdated' && <Badge tone="warn">{t('grants.serverOutdated')}</Badge>}
                  {upgrade && (
                    <Tooltip content={t('grants.upgradeHint', { version: recommended })}>
                      <span tabIndex={0} className="rounded-sm outline-offset-2">
                        <Badge tone="info">{t('grants.upgrade', { version: recommended })}</Badge>
                      </span>
                    </Tooltip>
                  )}

                  <div className="ml-auto flex shrink-0 items-center gap-1">
                    {agent.last_seen_at ? (
                      <Tooltip content={formatAt(agent.last_seen_at, timezone)}>
                        <span className="text-xs tabular-nums text-dim">
                          {now ? formatAgo(agent.last_seen_at, now) : formatAt(agent.last_seen_at, timezone)}
                        </span>
                      </Tooltip>
                    ) : (
                      <span className="text-xs text-dim">{t('values.never')}</span>
                    )}

                    {isAdmin && (
                      <DropdownMenu>
                        <DropdownMenuTrigger asChild>
                          <IconButton label={t('edgeAgents.actions')} tooltip={false}>
                            <MoreHorizontal size={14} aria-hidden />
                          </IconButton>
                        </DropdownMenuTrigger>
                        <DropdownMenuContent>
                          <DropdownMenuItem disabled={!canManage} onSelect={() => openAction('split', agent)}>
                            {t('edgeAgents.split')}
                          </DropdownMenuItem>
                          <DropdownMenuItem
                            tone="danger"
                            disabled={!canManage}
                            onSelect={() => openAction('remove', agent)}
                          >
                            {t('edgeAgents.remove')}
                          </DropdownMenuItem>
                          {!canManage && (
                            <>
                              <DropdownMenuSeparator />
                              <DropdownMenuLabel className="max-w-[220px] whitespace-normal leading-4">
                                {t('edgeAgents.lastAgent')}
                              </DropdownMenuLabel>
                            </>
                          )}
                        </DropdownMenuContent>
                      </DropdownMenu>
                    )}
                  </div>
                </div>

                {isPending ? (
                  <div className="flex flex-wrap items-center gap-2 pl-3.5">
                    <Badge tone="neutral">{t('edgeAgents.standby')}</Badge>
                    <span className="text-xs text-warn">{t('edgeAgents.pendingApprovalHint')}</span>
                    {isAdmin && (
                      <div className="ml-auto flex items-center gap-1.5">
                        <Button size="sm" variant="primary" onClick={() => openAction('approve', agent)}>
                          {t('edgeAgents.approve')}
                        </Button>
                        <Button size="sm" variant="danger" onClick={() => openAction('reject', agent)}>
                          {t('edgeAgents.reject')}
                        </Button>
                      </div>
                    )}
                  </div>
                ) : groups.empty ? (
                  <div className="flex items-center pl-3.5">
                    <Badge tone="neutral">{t('edgeAgents.standby')}</Badge>
                  </div>
                ) : (
                  <div className="flex flex-col gap-1 pl-3.5">
                    {groups.host.length > 0 && (
                      <div className="flex flex-wrap items-center gap-1">
                        <span className="mr-1 text-[11px] font-medium text-dim">{t('edgeAgents.layer.host')}</span>
                        {groups.host.map(cap => (
                          <span
                            key={cap}
                            className="inline-flex items-center rounded border border-line bg-panel px-1.5 py-px text-[11px] leading-4 text-fg"
                          >
                            {t(`edgeAgents.capability.${cap}`)}
                          </span>
                        ))}
                      </div>
                    )}
                    {groups.cluster.length > 0 && (
                      <div className="flex flex-wrap items-center gap-1">
                        <span className="mr-1 text-[11px] font-medium text-dim">{t('edgeAgents.layer.cluster')}</span>
                        {groups.cluster.map(cap => (
                          <span
                            key={cap}
                            className="inline-flex items-center rounded border border-line bg-panel px-1.5 py-px text-[11px] leading-4 text-fg"
                          >
                            {t(`edgeAgents.capability.${cap}`)}
                          </span>
                        ))}
                      </div>
                    )}
                  </div>
                )}
              </li>
            );
          })}
        </ul>
      )}

      <ConfirmDialog
        open={action !== null}
        onOpenChange={open => {
          if (!open && !activeMutation?.isPending) setAction(null);
        }}
        title={dialogTitle}
        confirm={dialogConfirm}
        pending={activeMutation?.isPending}
        tone={dialogTone}
        error={dialogError}
        onConfirm={confirmAction}
      >
        {dialogDescription}
      </ConfirmDialog>
    </div>
  );
}
