import { Check, ChevronDown, ChevronRight, Inbox, RefreshCw, ShieldAlert, X } from 'lucide-react';
import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { formatRecent } from '../../lib/format';
import { useCanOperate, useIsAdmin, useTimezone } from '../../lib/session';
import { Badge, Button, Drawer, EmptyState, Input, Segmented, SkeletonRows, Spinner, toast, Tooltip, type Tone } from '../../ui';
import {
  useApproveConfigProposal,
  useConfigProposals,
  useRejectConfigProposal,
  type ConfigProposal,
} from './copilotApi';

const ADMIN_ONLY_PROPOSAL_DOMAINS = new Set(['alert_rule', 'anomaly_rule', 'redaction']);

/** Returns true when approving/rejecting a proposal domain requires the admin role (mirrors backend WriteRole: "admin"). */
export function requiresAdminForProposal(domain: string): boolean {
  return ADMIN_ONLY_PROPOSAL_DOMAINS.has(domain);
}

const domainTone = (domain: string): Tone => {
  switch (domain) {
    case 'alert_rule': return 'accent';
    case 'anomaly_rule': return 'info';
    case 'redaction': return 'warn';
    default: return 'neutral';
  }
};

const statusTone = (status: string): Exclude<Tone, 'accent'> => {
  switch (status) {
    case 'pending': return 'warn';
    case 'approved': return 'info';
    case 'uncertain': return 'warn';
    case 'applied': return 'ok';
    case 'failed': return 'bad';
    default: return 'neutral';
  }
};

function EvidenceBlock({ label, value }: { label: string; value: unknown }) {
  if (value == null || (typeof value === 'object' && !Object.keys(value).length)) return null;
  return (
    <div className="flex min-w-0 flex-col gap-1">
      <span className="text-[11px] font-medium text-muted">{label}</span>
      <pre className="m-0 max-h-56 overflow-auto rounded-lg border border-line bg-code-bg p-2.5 font-mono text-[11px] leading-4 text-code-fg">
        {JSON.stringify(value, null, 2)}
      </pre>
    </div>
  );
}

/** Single proposal card (exported for focused unit testing). */
export function ProposalItemCard({
  proposal,
  canOperate,
  isAdmin,
  approving,
  rejecting,
  onApprove,
  onReject,
}: {
  proposal: ConfigProposal;
  canOperate: boolean;
  isAdmin: boolean;
  approving: boolean;
  rejecting: boolean;
  onApprove: (id: number, note: string) => void;
  onReject: (id: number, note: string) => void;
}) {
  const { t } = useTranslation('alertrules');
  const timezone = useTimezone();
  const [expanded, setExpanded] = useState(false);
  const [note, setNote] = useState('');

  const isPending = proposal.status === 'pending';
  const { conflict } = proposal;
  const legacy = !proposal.payload_sha256;
  const needsAdmin = requiresAdminForProposal(proposal.domain);
  const canReview = isPending && (needsAdmin ? isAdmin : canOperate);
  const busy = approving || rejecting;
  const domainLabel = t(`proposals.domain.${proposal.domain}`, { defaultValue: proposal.domain });
  const adminRequiredHint = t('proposals.adminRequired', { domain: domainLabel });

  return (
    <article className="flex min-w-0 flex-col gap-3 rounded-xl border border-line bg-panel/45 p-3.5 [overflow-wrap:anywhere]">
      <header className="flex flex-wrap items-start justify-between gap-2">
        <div className="min-w-0 flex-1 space-y-1">
          <div className="flex flex-wrap items-center gap-1.5">
            <span className="font-mono text-xs text-dim">#{proposal.id}</span>
            <Badge tone={domainTone(proposal.domain)}>
              {t(`proposals.domain.${proposal.domain}`, { defaultValue: proposal.domain })}
            </Badge>
            <Badge tone="neutral">
              {t(`proposals.source.${proposal.source}`, { defaultValue: proposal.source })}
            </Badge>
            <Badge tone={statusTone(proposal.status)}>
              {t(`proposals.status.${proposal.status}`, { defaultValue: proposal.status })}
            </Badge>
            {isPending && needsAdmin && !isAdmin && (
              <Badge tone="warn" data-testid="proposal-admin-only-badge">
                {t('proposals.adminOnlyBadge')}
              </Badge>
            )}
          </div>
          <h4 className="m-0 text-[13px] font-semibold text-fg">{proposal.title}</h4>
        </div>
        <span className="whitespace-nowrap text-xs tabular-nums text-dim">
          {formatRecent(proposal.created_at, timezone)}
        </span>
      </header>

      <div className="flex flex-wrap items-center gap-x-4 gap-y-1 text-xs text-muted">
        <span>{t('proposals.proposer', { who: proposal.proposed_by || '—' })}</span>
        {proposal.entry_key && (
          <span>
            {t('proposals.entryKey')}:{' '}
            <code className="rounded bg-panel-2 px-1 py-0.5 font-mono text-[11px] text-fg">{proposal.entry_key}</code>
          </span>
        )}
        {proposal.base_version != null && (
          <span>{t('proposals.baseVersion', { version: proposal.base_version })}</span>
        )}
        {proposal.execution_id && (
          <span className="break-all">{t('proposals.executionId', { id: proposal.execution_id })}</span>
        )}
        {proposal.receipt && (
          <span className="break-all">{t('proposals.receipt', { receipt: proposal.receipt })}</span>
        )}
        {proposal.reviewed_by && (
          <span>
            {t('proposals.reviewer', { who: proposal.reviewed_by })}
            {proposal.reviewed_at ? ` · ${formatRecent(proposal.reviewed_at, timezone)}` : ''}
          </span>
        )}
      </div>

      {proposal.summary && (
        <p className="m-0 text-xs leading-5 text-muted">{proposal.summary}</p>
      )}

      {proposal.review_note && (
        <p className="m-0 rounded-md bg-panel-2/60 px-2.5 py-1.5 text-xs text-muted">
          {proposal.review_note}
        </p>
      )}

      {legacy && isPending && (
        <p role="status" className="m-0 text-xs leading-5 text-warn">{t('proposals.legacyPending')}</p>
      )}

      {conflict ? (
        <div role="alert" className="break-words rounded-lg border border-warn/40 bg-warn-soft px-3 py-2 text-xs leading-5 text-fg">
          {conflict.reload_required
            ? t('proposals.reloadRequired')
            : t('proposals.versionConflict', { base: conflict.base_version, latest: conflict.latest_version })}
          {!!conflict.changed_fields?.length && (
            <div className="break-all font-mono">{conflict.changed_fields.join(', ')}</div>
          )}
        </div>
      ) : proposal.apply_error && (
        <div role="alert" className="flex items-start gap-2 rounded-lg border border-bad-line bg-bad-soft/60 px-2.5 py-2 text-xs text-bad-text">
          <ShieldAlert size={14} aria-hidden className="mt-0.5 shrink-0" />
          <span>
            <strong>{t('proposals.applyError')}：</strong>
            {proposal.apply_error}
          </span>
        </div>
      )}

      <div>
        <button
          type="button"
          aria-expanded={expanded}
          onClick={() => setExpanded(open => !open)}
          className="motion-fast inline-flex items-center gap-1 text-xs font-medium text-accent-text transition-opacity hover:opacity-80"
        >
          {expanded ? <ChevronDown size={14} aria-hidden /> : <ChevronRight size={14} aria-hidden />}
          {t(expanded ? 'proposals.hideDetails' : 'proposals.showDetails')}
        </button>
        {expanded && (
          <div className="ui-reveal mt-2 flex flex-col gap-2.5">
            <EvidenceBlock label={t('proposals.payloadLabel')} value={proposal.payload} />
            {!legacy && (
              <>
                <EvidenceBlock label={t('proposals.validationLabel')} value={proposal.validation} />
                <EvidenceBlock label={t('proposals.backtestLabel')} value={proposal.backtest} />
              </>
            )}
            <EvidenceBlock
              label={t('proposals.unverified')}
              value={proposal.submitter_evidence ?? (legacy ? { validation: proposal.validation, backtest: proposal.backtest } : null)}
            />
          </div>
        )}
      </div>

      {isPending && (
        <div className="flex flex-col gap-2 border-t border-panel-2 pt-2.5">
          {canReview ? (
            <>
              <Input
                aria-label={t('proposals.reviewNotePlaceholder')}
                value={note}
                onChange={e => setNote(e.target.value)}
                placeholder={t('proposals.reviewNotePlaceholder')}
                disabled={busy}
              />
              <div className="flex flex-wrap items-center gap-2">
                <Button
                  size="sm"
                  variant="primary"
                  disabled={busy || legacy}
                  onClick={() => onApprove(proposal.id, note.trim())}
                >
                  {approving ? <Spinner size={12} /> : <Check size={13} aria-hidden />}
                  {t('proposals.approve')}
                </Button>
                <Button
                  size="sm"
                  variant="danger"
                  disabled={busy}
                  onClick={() => onReject(proposal.id, note.trim())}
                >
                  {rejecting ? <Spinner size={12} /> : <X size={13} aria-hidden />}
                  {t('proposals.reject')}
                </Button>
              </div>
            </>
          ) : needsAdmin ? (
            <Tooltip content={adminRequiredHint}>
              <span data-testid="proposal-admin-only-hint" className="inline-flex w-fit items-center gap-1.5 text-xs text-warn">
                <ShieldAlert size={13} aria-hidden />
                {adminRequiredHint}
              </span>
            </Tooltip>
          ) : null}
        </div>
      )}
    </article>
  );
}

/** Config Proposals approval inbox drawer (used from AlertRulesPage and McpPage). */
export function ConfigProposalsDrawer({ open, onClose }: { open: boolean; onClose: () => void }) {
  const { t } = useTranslation('alertrules');
  const [filter, setFilter] = useState<'pending' | ''>('pending');
  const proposals = useConfigProposals(filter, open);
  const approve = useApproveConfigProposal();
  const reject = useRejectConfigProposal();
  const canOperate = useCanOperate();
  const isAdmin = useIsAdmin();

  const handleApprove = (id: number, review_note: string) => {
    approve.mutate(
      { id, review_note },
      {
        onSuccess: updated => {
          if (updated.status === 'failed') {
            toast({ title: t('proposals.failedToast', { id }), description: updated.apply_error, tone: 'bad' });
          } else if (updated.status === 'applied') {
            toast({ title: t('proposals.approvedToast', { id }), tone: 'ok' });
          } else {
            toast({
              title: t('proposals.reviewResult', { id, status: t(`proposals.status.${updated.status}`, { defaultValue: updated.status }) }),
              description: updated.apply_error,
              tone: statusTone(updated.status),
            });
          }
          if (updated.status !== 'applied') setFilter('');
        },
        onError: err => toast({ title: err.message, tone: 'bad' }),
      },
    );
  };

  const handleReject = (id: number, review_note: string) => {
    reject.mutate(
      { id, review_note },
      {
        onSuccess: () => toast({ title: t('proposals.rejectedToast', { id }), tone: 'ok' }),
        onError: err => toast({ title: err.message, tone: 'bad' }),
      },
    );
  };

  const items = proposals.data?.items ?? [];

  return (
    <Drawer
      open={open}
      onClose={onClose}
      width="w-[min(740px,100vw)]"
      title={
        <span className="inline-flex items-center gap-2">
          <Inbox size={16} aria-hidden className="text-accent-fg" />
          {t('proposals.title')}
          {typeof proposals.data?.pending_count === 'number' && proposals.data.pending_count > 0 && (
            <Badge tone="warn" className="tabular-nums">{proposals.data.pending_count}</Badge>
          )}
        </span>
      }
      meta={<span className="text-xs text-muted">{t('proposals.subtitle')}</span>}
      actions={
        <Button size="sm" disabled={proposals.isFetching} onClick={() => void proposals.refetch()}>
          {proposals.isFetching ? <Spinner size={13} /> : <RefreshCw size={13} aria-hidden />}
          {t('proposals.refresh')}
        </Button>
      }
    >
      <div className="flex flex-col gap-4 px-5 py-4">
        <div className="flex items-center justify-between gap-2">
          <Segmented<'pending' | ''>
            value={filter}
            onChange={setFilter}
            label={t('proposals.title')}
            options={[
              { value: 'pending', label: t('proposals.filterPending') },
              { value: '', label: t('proposals.filterAll') },
            ]}
          />
          {proposals.data && (
            <span className="text-xs tabular-nums text-dim">
              {items.length}
            </span>
          )}
        </div>

        {proposals.isPending && <SkeletonRows rows={3} />}
        {proposals.isError && !proposals.data && (
          <EmptyState
            tone="bad"
            title={proposals.error.message}
            action={<Button size="sm" onClick={() => void proposals.refetch()}>{t('retry')}</Button>}
          />
        )}
        {proposals.data && items.length === 0 && (
          <EmptyState
            icon={<Inbox size={18} />}
            title={t(filter === 'pending' ? 'proposals.emptyPending' : 'proposals.emptyAll')}
          />
        )}
        {items.length > 0 && (
          <div className="flex flex-col gap-3">
            {items.map(proposal => (
              <ProposalItemCard
                key={proposal.id}
                proposal={proposal}
                canOperate={canOperate}
                isAdmin={isAdmin}
                approving={approve.isPending && approve.variables?.id === proposal.id}
                rejecting={reject.isPending && reject.variables?.id === proposal.id}
                onApprove={handleApprove}
                onReject={handleReject}
              />
            ))}
          </div>
        )}
      </div>
    </Drawer>
  );
}
