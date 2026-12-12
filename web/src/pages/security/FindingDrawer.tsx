import { useQueryClient } from '@tanstack/react-query';
import { Network, RotateCw, Siren } from 'lucide-react';
import { useEffect, useMemo, useState, type ReactNode } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router';
import { ApiError } from '../../lib/api';
import { formatDateTime } from '../../lib/format';
import { useCanOperate, useTimezone } from '../../lib/session';
import {
  Badge, BlockError, Button, ConfirmDialog, CopyButton, Dialog, DialogContent, DialogFooter, Drawer, EmptyState, Field, SkeletonRows, Spinner,
  Swap, Textarea, toast, Tooltip, useKept, type Tone,
} from '../../ui';
import { useRelatedIncidents } from '../devices/api';
import { Section } from '../devices/HostSections';
import { incidentTitle, SeverityBadge } from '../incidents/parts';
import { formatTime } from '../incidents/time';
import {
  useFinding, useFindingAction,
  type BaselineEntry, type FindingDetail, type FindingStatus,
} from './api';
import { CategoryLabel, LevelBadge, useRuleText } from './parts';

const statusTone: Record<FindingStatus, Tone> = {
  open: 'warn',
  accepted: 'neutral',
  ignored: 'neutral',
  fixed: 'ok',
};

const relatedWindowMs = 2 * 3600_000;
const recheckTimeoutMs = 30_000;

function EvidenceBlock({ lines }: { lines: string[] }) {
  const { t } = useTranslation('security');
  const text = lines.join('\n');

  return (
    <div className="relative rounded-lg border border-line bg-code-bg">
      <div className="absolute right-1.5 top-1.5">
        <CopyButton text={text} label={t('drawer.copyEvidence')} showText={false} />
      </div>
      <pre className="m-0 overflow-x-auto px-3 py-2.5 pr-10 font-mono text-xs leading-5 text-code-fg">
        {text}
      </pre>
    </div>
  );
}

function FingerprintLine({ value, className = 'text-muted' }: { value: string; className?: string }) {
  if (!value) return <span className="text-dim">—</span>;
  return (
    <Tooltip content={<span className="break-all font-mono">{value}</span>}>
      <span tabIndex={0} className={`block truncate rounded-sm font-mono text-xs outline-offset-2 ${className}`}>{value}</span>
    </Tooltip>
  );
}

function BaselineSourceBadge({ entry }: { entry: BaselineEntry }) {
  const { t } = useTranslation('security');
  if (entry.source === 'accepted') {
    return (
      <Badge tone="accent">
        {entry.accepted_by ? t('baseline.sourceAcceptedBy', { user: entry.accepted_by }) : t('baseline.sourceAccepted')}
      </Badge>
    );
  }
  if (entry.source === 'ignored') {
    return (
      <Badge tone="neutral">
        {entry.accepted_by ? t('baseline.sourceIgnoredBy', { user: entry.accepted_by }) : t('baseline.sourceIgnored')}
      </Badge>
    );
  }
  return <Badge tone="neutral">{t('baseline.sourceAuto')}</Badge>;
}

function RelatedSection({ detail }: { detail: FindingDetail }) {
  const { t } = useTranslation('security');
  const { t: ti } = useTranslation('incidents');
  const { t: td } = useTranslation('devices');
  const timezone = useTimezone();
  const related = useRelatedIncidents(`hosts/${detail.device_id}`);

  const concurrent = useMemo(() => {
    const minAt = Date.parse(detail.first_seen_at) - relatedWindowMs;
    const maxAt = Date.parse(detail.last_seen_at) + relatedWindowMs;
    return (related.data?.items ?? [])
      .filter(inc => {
        if (detail.incident_id !== null && inc.id === detail.incident_id) return false;
        const started = Date.parse(inc.started_at);
        return Number.isFinite(started) && started >= minAt && started <= maxAt;
      });
  }, [related.data, detail.first_seen_at, detail.last_seen_at, detail.incident_id]);

  const hasTopology = detail.topology_node_id !== null;
  const hasOwnIncident = detail.incident_id !== null;
  const partial = related.data?.truncated || concurrent.length > 5;
  const missing = related.data?.state === 'not_in_topology';
  const nothingRelated = !hasTopology && !hasOwnIncident && related.isSuccess && !partial && !missing && concurrent.length === 0;

  return (
    <Section title={t('drawer.related')}>
      {nothingRelated ? (
        <p className="m-0 text-[13px] text-dim">{t('drawer.noRelated')}</p>
      ) : (
        <div className="flex flex-col gap-2">
          {(hasTopology || hasOwnIncident) && (
            <div className="flex flex-wrap items-center gap-x-4 gap-y-1.5 text-[13px]">
              {hasTopology && (
                <Link
                  to={`/topology?node=${detail.topology_node_id}`}
                  className="motion-fast inline-flex items-center gap-1.5 rounded font-medium text-accent-fg transition-colors hover:text-accent-text"
                >
                  <Network size={14} aria-hidden />
                  {t('drawer.viewInTopology')}
                </Link>
              )}
              {hasOwnIncident && (
                <Link
                  to={`/incidents/${detail.incident_id}`}
                  className="motion-fast inline-flex items-center gap-1.5 rounded font-medium text-accent-fg transition-colors hover:text-accent-text"
                >
                  <Siren size={14} aria-hidden />
                  {t('drawer.incident', { id: detail.incident_id })}
                </Link>
              )}
            </div>
          )}

          {related.data && related.isError && <span role="status" className="text-xs text-warn">{td('stale')}</span>}
          {missing && <span role="status" className="text-xs text-muted">{td('incidents.notInTopology')}</span>}
          {partial && (
            <p role="status" className="text-xs text-muted">
              {td(related.data?.truncated ? 'incidents.truncated' : 'incidents.firstFive')}{' '}
              <Link to={`/devices/hosts/${detail.device_id}`} className="text-accent-fg hover:underline">{td('incidents.openHost')}</Link>
            </p>
          )}
          {related.isPending ? (
            <span aria-hidden className="ui-skeleton h-5 w-48 rounded" />
          ) : related.isError && !related.data ? (
            <BlockError message={related.error.message} onRetry={() => void related.refetch()} />
          ) : concurrent.length > 0 ? (
            <div className="flex flex-col gap-1">
              <span className="text-xs text-dim">{t('drawer.concurrentAlerts')}</span>
              <ul className="m-0 flex list-none flex-col divide-y divide-panel-2 overflow-hidden rounded-lg border border-line p-0">
                {concurrent.slice(0, 5).map(inc => {
                  const title = incidentTitle(inc, ti);
                  return (
                    <li key={inc.id}>
                      <Link
                        to={`/incidents/${inc.id}`}
                        data-quiet-focus
                        className="motion-fast flex items-center gap-2.5 px-3 py-2 text-[13px] transition-colors hover:bg-panel-2 focus-visible:bg-panel-2"
                      >
                        <SeverityBadge severity={inc.severity} />
                        <span className="flex min-w-0 flex-1 flex-col">
                          <span className="truncate font-medium text-fg">{title}</span>
                          {inc.ambiguous && <span className="text-xs text-warn">{td('incidents.ambiguous')}</span>}
                        </span>
                        <time dateTime={inc.started_at} className="shrink-0 whitespace-nowrap text-xs tabular-nums text-dim">
                          {formatTime(inc.started_at, timezone)}
                        </time>
                      </Link>
                    </li>
                  );
                })}
              </ul>
            </div>
          ) : null}
        </div>
      )}
    </Section>
  );
}

function Body({ detail }: { detail: FindingDetail }) {
  const { t } = useTranslation('security');
  const ruleText = useRuleText();
  const timezone = useTimezone();
  const evidence = detail.evidence ?? [];
  const attrEntries = Object.entries(detail.attrs ?? {});
  const baseline = detail.baseline;
  const { fix } = ruleText(detail.rule_id, detail.category);
  const showNote = Boolean(detail.note && detail.note !== baseline?.note);

  return (
    <div key={detail.id} className="ui-swap flex flex-col gap-3.5 px-5 py-4">
      <Section title={t('drawer.object')}>
        <p className="m-0 break-words text-[13px] leading-5 text-fg">{detail.summary}</p>
        {detail.item_key && detail.item_key !== detail.summary && (
          <div className="flex items-baseline gap-2 text-xs">
            <span className="shrink-0 text-dim">{t('drawer.itemKey')}</span>
            <span className="min-w-0 break-all font-mono text-muted">{detail.item_key}</span>
          </div>
        )}
      </Section>

      <Section title={t('drawer.evidence')}>
        {evidence.length === 0 ? <span className="text-[13px] text-dim">—</span> : <EvidenceBlock lines={evidence} />}
      </Section>

      {attrEntries.length > 0 && (
        <Section title={t('drawer.attrs')}>
          <dl className="m-0 grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-1 text-xs leading-5">
            {attrEntries.map(([key, value]) => (
              <div key={key} className="contents">
                <dt className="font-mono text-muted">{key}</dt>
                <dd className="m-0 break-all font-mono text-fg">{value}</dd>
              </div>
            ))}
          </dl>
        </Section>
      )}

      {fix && (
        <Section title={t('drawer.fix')}>
          <p className="m-0 text-[13px] leading-5 text-fg">{fix}</p>
        </Section>
      )}

      <Section title={t('drawer.baseline')}>
        {baseline ? (
          <div className="flex flex-col gap-1.5">
            {baseline.summary && <p className="m-0 break-all font-mono text-xs leading-5 text-fg">{baseline.summary}</p>}
            {detail.change === 'changed' ? (
              <div className="grid grid-cols-[max-content_minmax(0,1fr)] items-baseline gap-x-3 gap-y-1 rounded-lg border border-line bg-bg/50 px-3 py-2 text-xs">
                <span className="text-dim">{t('drawer.before')}</span>
                <FingerprintLine value={baseline.fingerprint} className="text-muted" />
                <span className="font-medium text-warn">{t('drawer.now')}</span>
                <FingerprintLine value={detail.fingerprint} className="text-fg" />
              </div>
            ) : (
              baseline.fingerprint && <FingerprintLine value={baseline.fingerprint} />
            )}
            <div className="flex flex-wrap items-center gap-x-2 gap-y-1 text-xs text-muted">
              <BaselineSourceBadge entry={baseline} />
              <span className="tabular-nums text-dim">{formatDateTime(baseline.created_at, timezone)}</span>
            </div>
            {baseline.note && <p className="m-0 break-words text-xs text-muted">{baseline.note}</p>}
          </div>
        ) : (
          <p className="m-0 text-[13px] text-muted">{t('drawer.noBaseline')}</p>
        )}
      </Section>

      <RelatedSection detail={detail} />

      <Section title={t('drawer.timing')}>
        <dl className="m-0 grid grid-cols-[max-content_minmax(0,1fr)] gap-x-4 gap-y-1 text-[13px] leading-5">
          <dt className="text-muted">{t('drawer.firstSeen')}</dt>
          <dd className="m-0 tabular-nums">{formatDateTime(detail.first_seen_at, timezone)}</dd>
          <dt className="text-muted">{t('drawer.lastSeen')}</dt>
          <dd className="m-0 tabular-nums">{formatDateTime(detail.last_seen_at, timezone)}</dd>
          {detail.closed_at && (
            <>
              <dt className="text-muted">{t('drawer.closedAt')}</dt>
              <dd className="m-0 tabular-nums">
                {detail.closed_by
                  ? t('drawer.closedBy', { time: formatDateTime(detail.closed_at, timezone), user: detail.closed_by })
                  : formatDateTime(detail.closed_at, timezone)}
              </dd>
            </>
          )}
          {showNote && (
            <>
              <dt className="text-muted">{t('drawer.note')}</dt>
              <dd className="m-0 break-words text-muted">{detail.note}</dd>
            </>
          )}
        </dl>
      </Section>
    </div>
  );
}

export function FindingDrawer({ id, onClose }: { id: number | null; onClose: () => void }) {
  const { t } = useTranslation('security');
  const ruleText = useRuleText();
  const client = useQueryClient();
  const canOperate = useCanOperate();

  const [recheckState, setRecheckState] = useState<{
    findingId: number;
    baselineStatus: FindingStatus;
    baselineLastSeen: string;
    startedAt: number;
  } | null>(null);

  const isRechecking = id !== null && recheckState !== null && recheckState.findingId === id;
  const query = useFinding(id, isRechecking);
  const accept = useFindingAction('accept');
  const ignore = useFindingAction('ignore');
  const reopen = useFindingAction('reopen');
  const recheck = useFindingAction('recheck');

  const kept = useKept(id !== null ? (query.data ?? null) : null);
  const keptId = useKept(id);
  const detail = id !== null ? (query.data ?? null) : kept;

  const [noteModal, setNoteModal] = useState<{ mode: 'accept' | 'ignore'; findingId: number } | null>(null);
  const [note, setNote] = useState('');
  const [reopenFor, setReopenFor] = useState<number | null>(null);

  useEffect(() => {
    if (!recheckState || !query.data || query.data.id !== recheckState.findingId) return;
    if (
      query.data.last_seen_at !== recheckState.baselineLastSeen ||
      query.data.status !== recheckState.baselineStatus
    ) {
      setRecheckState(null);
      void client.invalidateQueries({ queryKey: ['host-security'] });
    }
  }, [recheckState, query.data, client]);

  useEffect(() => {
    if (!recheckState) return;
    const remaining = Math.max(0, recheckState.startedAt + recheckTimeoutMs - Date.now());
    const timer = window.setTimeout(() => {
      setRecheckState(null);
      void client.invalidateQueries({ queryKey: ['host-security'] });
    }, remaining);
    return () => window.clearTimeout(timer);
  }, [recheckState, client]);

  const handleConflict = (err: unknown): boolean => {
    if (err instanceof ApiError && err.status === 409) {
      toast({ title: err.message, tone: 'warn' });
      setNoteModal(null);
      setReopenFor(null);
      void client.invalidateQueries({ queryKey: ['host-security'] });
      return true;
    }
    return false;
  };

  const openNoteModal = (mode: 'accept' | 'ignore', findingId: number) => {
    accept.reset();
    ignore.reset();
    setNote('');
    setNoteModal({ mode, findingId });
  };

  const activeNoteMutation = noteModal?.mode === 'ignore' ? ignore : accept;
  const noteModalOpen = detail !== null && noteModal !== null && noteModal.findingId === detail.id;
  const reopenOpen = detail !== null && reopenFor === detail.id;

  const submitNoteAction = () => {
    if (!detail || !noteModal) return;
    const mode = noteModal.mode;
    const mutation = mode === 'accept' ? accept : ignore;
    mutation.mutate(
      { id: detail.id, note: note.trim() },
      {
        onSuccess: () => {
          toast({ title: t(`${mode}.done`), tone: 'ok' });
          setNoteModal(null);
        },
        onError: err => {
          handleConflict(err);
        },
      },
    );
  };

  const submitReopen = () => {
    if (!detail) return;
    reopen.mutate(
      { id: detail.id },
      {
        onSuccess: () => {
          toast({ title: t('reopen.done'), tone: 'ok' });
          setReopenFor(null);
        },
        onError: err => {
          if (!handleConflict(err)) {
            toast({ title: err.message, tone: 'bad' });
          }
        },
      },
    );
  };

  const triggerRecheck = () => {
    if (!detail) return;
    const baselineStatus = detail.status;
    const baselineLastSeen = detail.last_seen_at;
    const targetId = detail.id;
    recheck.mutate(
      { id: targetId },
      {
        onSuccess: () => {
          toast({ title: t('recheck.started'), tone: 'ok' });
          setRecheckState({ findingId: targetId, baselineStatus, baselineLastSeen, startedAt: Date.now() });
        },
        onError: err => {
          if (!handleConflict(err)) {
            toast({ title: err.message, tone: 'bad' });
          }
        },
      },
    );
  };

  const wrapOperate = (button: ReactNode) =>
    canOperate ? (
      button
    ) : (
      <Tooltip content={t('readOnly')}>
        <span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">
          {button}
        </span>
      </Tooltip>
    );

  const recheckBusy = isRechecking || (recheck.isPending && recheck.variables?.id === detail?.id);

  let footer: ReactNode;
  if (detail) {
    if (detail.status === 'open') {
      footer = (
        <div className="flex w-full items-center gap-2">
          {wrapOperate(
            <Button variant="ghost" disabled={!canOperate || recheckBusy} onClick={triggerRecheck}>
              {recheckBusy ? <Spinner size={13} /> : <RotateCw size={13} aria-hidden />}
              {t('recheck.action')}
            </Button>,
          )}
          <div className="ml-auto flex items-center gap-2">
            {wrapOperate(
              <Button disabled={!canOperate} onClick={() => openNoteModal('ignore', detail.id)}>
                {t('ignore.action')}
              </Button>,
            )}
            {wrapOperate(
              <Button variant="primary" disabled={!canOperate} onClick={() => openNoteModal('accept', detail.id)}>
                {t('accept.action')}
              </Button>,
            )}
          </div>
        </div>
      );
    } else if (detail.status === 'accepted' || detail.status === 'ignored') {
      footer = (
        <div className="ml-auto flex items-center">
          {wrapOperate(
            <Button disabled={!canOperate} onClick={() => { reopen.reset(); setReopenFor(detail.id); }}>
              {t('reopen.action')}
            </Button>,
          )}
        </div>
      );
    } else if (detail.status === 'fixed') {
      footer = (
        <div className="ml-auto flex items-center">
          {wrapOperate(
            <Button disabled={!canOperate || recheckBusy} onClick={triggerRecheck}>
              {recheckBusy ? <Spinner size={13} /> : <RotateCw size={13} aria-hidden />}
              {t('recheck.action')}
            </Button>,
          )}
        </div>
      );
    }
  }

  const inlineNoteError = activeNoteMutation.isError &&
    !(activeNoteMutation.error instanceof ApiError && activeNoteMutation.error.status === 409)
    ? activeNoteMutation.error.message
    : undefined;

  const modeKey = noteModal?.mode ?? 'accept';

  return (
    <>
      <Drawer
        open={id !== null}
        onClose={onClose}
        width="w-[min(640px,100vw)]"
        title={detail ? ruleText(detail.rule_id, detail.category).title : keptId ? `#${keptId}` : ''}
        meta={detail && (
          <span className="flex flex-wrap items-center gap-x-2 gap-y-1 text-[13px]">
            <LevelBadge level={detail.level} />
            <Swap token={detail.status}>
              <Badge tone={statusTone[detail.status]}>{t(`status.${detail.status}`)}</Badge>
            </Swap>
            <CategoryLabel category={detail.category} />
            <span aria-hidden className="text-dim">·</span>
            <Link
              to={`/devices/hosts/${detail.device_id}`}
              className="motion-fast rounded font-mono text-accent-fg transition-colors hover:text-accent-text hover:underline"
            >
              {detail.device_name}
            </Link>
            {recheckBusy && (
              <span className="ui-reveal inline-flex items-center gap-1.5 text-xs text-accent-fg">
                <Spinner size={12} />
                {t('recheck.running')}
              </span>
            )}
          </span>
        )}
        footer={footer}
      >
        {detail ? (
          <Body detail={detail} />
        ) : query.isPending ? (
          <div role="status" aria-label={t('common:loading')}><SkeletonRows rows={4} /></div>
        ) : query.isError ? (
          query.error instanceof ApiError && query.error.status === 404 ? (
            <EmptyState title={query.error.message} />
          ) : (
            <EmptyState
              tone="bad"
              title={t('drawer.failed')}
              action={<Button size="sm" onClick={() => void query.refetch()}>{t('common:retry')}</Button>}
            >
              {query.error.message}
            </EmptyState>
          )
        ) : null}
      </Drawer>

      <Dialog
        open={noteModalOpen}
        onOpenChange={next => {
          if (!next && !activeNoteMutation.isPending) setNoteModal(null);
        }}
      >
        <DialogContent size="sm" title={t(`${modeKey}.title`)} description={t(`${modeKey}.hint`)}>
          <Field label={t(`${modeKey}.note`)}>
            {control => (
              <Textarea
                {...control}
                data-autofocus
                rows={3}
                maxLength={500}
                placeholder={t(`${modeKey}.notePlaceholder`)}
                value={note}
                onChange={event => setNote(event.target.value)}
              />
            )}
          </Field>
          {inlineNoteError && <p role="alert" className="ui-reveal m-0 text-[13px] text-bad">{inlineNoteError}</p>}
          <DialogFooter>
            <Button disabled={activeNoteMutation.isPending} onClick={() => setNoteModal(null)}>
              {t(`${modeKey}.cancel`)}
            </Button>
            <Button variant="primary" disabled={activeNoteMutation.isPending} onClick={submitNoteAction}>
              {activeNoteMutation.isPending && <Spinner />}
              {t(`${modeKey}.confirm`)}
            </Button>
          </DialogFooter>
        </DialogContent>
      </Dialog>

      <ConfirmDialog
        open={reopenOpen}
        onOpenChange={next => { if (!next && !reopen.isPending) setReopenFor(null); }}
        title={t('reopen.title')}
        confirm={t('reopen.confirm')}
        tone="primary"
        pending={reopen.isPending}
        onConfirm={submitReopen}
      >
        {t('reopen.text')}
      </ConfirmDialog>
    </>
  );
}
