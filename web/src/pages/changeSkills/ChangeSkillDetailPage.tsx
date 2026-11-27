import { Archive, Check, CheckCircle2, Copy, Pencil, Play } from 'lucide-react';
import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link, useNavigate, useParams } from 'react-router';
import { ApiError } from '../../lib/api';
import { copyToClipboard } from '../../lib/clipboard';
import { formatDateTime } from '../../lib/format';
import { useLeaveGuard } from '../../lib/leave';
import { useMe } from '../../lib/session';
import {
  Badge,
  Ago,
  Button,
  ConfirmDialog,
  EmptyState,
  Page,
  Panel,
  Tabs,
  TabsContent,
  TabsList,
  TabsTrigger,
  toast,
  Tooltip,
  WarningBanner,
} from '../../ui';
import { Crumbs } from '../devices/blocks';
import { useTimezone } from '../incidents/time';
import { SkeletonRows } from '../mcp/parts';
import { useChangeSkill, useUpdateChangeSkill, type Plan } from './api';
import { EvidenceCompareTab } from './EvidenceCompareTab';
import { FindingsTab } from './FindingsTab';
import { publishBlockReason, shortDigest, type EvidenceSelection } from './model';
import { PackageFilesTab } from './PackageFilesTab';
import { ExecutableBadge, FindingCountBadges, OutcomeBadge, RevisionStatusBadge } from './parts';
import { PlanEditor } from './PlanEditor';
import { configApplySteps, ReviewConfigTrigger } from './ReviewConfigDialog';
import { PlanTab, type PlanFocusTarget } from './PlanTab';
import { ArchiveDialog, PublishDialog } from './ReviewDialogs';
import { StartRunDialog } from './StartRunDialog';

type DetailTab = 'evidence' | 'plan' | 'files' | 'findings';

export function ChangeSkillDetailPage() {
  const { t } = useTranslation('changeSkills');
  const { t: tc } = useTranslation('common');
  const { t: tRuns } = useTranslation('changeRuns');
  const { t: tErr } = useTranslation('errors');
  const id = Number(useParams().id);
  const navigate = useNavigate();
  const timezone = useTimezone();
  const me = useMe().data;
  const query = useChangeSkill(id);
  const updatePlan = useUpdateChangeSkill(id);

  const [tab, setTab] = useState<DetailTab>('evidence');
  const [selection, setSelection] = useState<EvidenceSelection>(null);
  const [focusedTarget, setFocusedTarget] = useState<PlanFocusTarget | null>(null);
  const [editing, setEditing] = useState(false);
  const [dirty, setDirty] = useState(false);
  const [confirmDiscardOpen, setConfirmDiscardOpen] = useState(false);
  const [publishOpen, setPublishOpen] = useState(false);
  const [archiveOpen, setArchiveOpen] = useState(false);
  const [runOpen, setRunOpen] = useState(false);
  const [copiedDigest, setCopiedDigest] = useState(false);
  // Capture the content digest seen when the reviewer opened or reloaded this draft.
  const [seenDigest, setSeenDigest] = useState<{ id: number; digest: string } | null>(null);

  const draft = query.data;
  useEffect(() => {
    if (draft && (!seenDigest || seenDigest.id !== draft.id)) {
      setSeenDigest({ id: draft.id, digest: draft.content_digest });
    }
  }, [draft, seenDigest]);

  const leaveGuard = useLeaveGuard(editing && dirty);

  if (query.isPending) {
    return (
      <Page>
        <Crumbs items={[{ label: t('title'), to: '/change-skills' }, { label: `#${id}` }]} />
        <Panel>
          <SkeletonRows rows={6} />
        </Panel>
      </Page>
    );
  }

  if (query.isError || !draft) {
    const missing = query.error instanceof ApiError && query.error.status === 404;
    return (
      <Page>
        <Crumbs items={[{ label: t('title'), to: '/change-skills' }, { label: `#${id}` }]} />
        <Panel>
          <EmptyState
            tone="bad"
            title={missing ? t('detail.notFound') : t('detail.loadFailed')}
            action={
              missing ? (
                <Button size="sm" onClick={() => void navigate('/change-skills')}>
                  {t('detail.backToList')}
                </Button>
              ) : (
                <Button size="sm" onClick={() => void query.refetch()}>
                  {tc('retry')}
                </Button>
              )
            }
          >
            {!missing && query.error?.message}
          </EmptyState>
        </Panel>
      </Page>
    );
  }

  const loadedDigest = seenDigest && seenDigest.id === draft.id ? seenDigest.digest : draft.content_digest;
  const blockReason = publishBlockReason(draft, me?.role);

  async function handleCopyDigest() {
    if (!draft) return;
    const ok = await copyToClipboard(draft.content_digest);
    if (ok) {
      setCopiedDigest(true);
      window.setTimeout(() => setCopiedDigest(false), 1800);
    } else {
      toast({ title: tc('copyFailed'), tone: 'warn' });
    }
  }

  function handleCancelEdit() {
    if (dirty) {
      setConfirmDiscardOpen(true);
    } else {
      setEditing(false);
    }
  }

  function handleSavePlan(nextPlan: Plan) {
    updatePlan.mutate(nextPlan, {
      onSuccess: updated => {
        setSeenDigest({ id: updated.id, digest: updated.content_digest });
        setDirty(false);
        setEditing(false);
        toast({ title: t('review.saved'), tone: 'ok' });
      },
    });
  }

  function handleReloadDraft() {
    void query.refetch().then(res => {
      if (res.data) {
        setSeenDigest({ id: res.data.id, digest: res.data.content_digest });
      }
    });
  }

  return (
    <Page>
      <div className="flex flex-col gap-3">
        <Crumbs
          items={[
            { label: t('title'), to: '/change-skills' },
            { label: draft.title || draft.skill_name },
          ]}
        />

        <header className="flex flex-wrap items-start justify-between gap-3">
          <div className="flex min-w-0 flex-1 flex-col gap-1.5">
            <div className="flex flex-wrap items-center gap-2">
              <h1 className="m-0 text-xl font-semibold leading-7">{draft.title || draft.skill_name}</h1>
              <Badge tone="neutral">{t('detail.revision', { revision: draft.revision })}</Badge>
              <RevisionStatusBadge status={draft.status} />
              <ExecutableBadge executable={draft.executable} />
              <FindingCountBadges
                errors={draft.error_count}
                warnings={draft.warning_count}
                onClick={() => setTab('findings')}
              />
            </div>
            <div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted">
              <code className="font-mono text-fg">{draft.skill_name}</code>
              {draft.component && (
                <span>
                  {t('list.columns.component')}: <strong className="font-mono font-medium text-fg">{draft.component}</strong>
                </span>
              )}
              {draft.model && (
                <span>
                  {t('detail.model')}: <code className="font-mono text-fg">{draft.model}</code>
                </span>
              )}
              <span>
                {draft.source_change_id ? (
                  <Link to={`/changes/${draft.source_change_id}`} className="text-accent-fg hover:underline">
                    {t('detail.sourceChange', { id: draft.source_change_id })}
                  </Link>
                ) : (
                  <span className="text-dim">{t('detail.sourcePurged')}</span>
                )}
              </span>
              {draft.source_outcome && (
                <span className="inline-flex items-center gap-1">
                  <span>{t('detail.sourceOutcome')}:</span>
                  <OutcomeBadge outcome={draft.source_outcome} />
                </span>
              )}
            </div>
          </div>

          <div className="flex flex-wrap items-center gap-2">
            {draft.can_edit && !editing && (
              <Button
                onClick={() => {
                  updatePlan.reset();
                  setTab('plan');
                  setEditing(true);
                }}
              >
                <Pencil size={14} aria-hidden />
                {t('review.edit')}
              </Button>
            )}

            {draft.status === 'draft' && !draft.can_edit && me?.role === 'admin' && configApplySteps(draft).length > 0 && (
              <ReviewConfigTrigger draft={draft} onSaved={saved => setSeenDigest({ id: saved.id, digest: saved.content_digest })} />
            )}

            {draft.can_archive && (
              <Button onClick={() => setArchiveOpen(true)}>
                <Archive size={14} aria-hidden />
                {t('review.archive')}
              </Button>
            )}

            {draft.status === 'published' && (
              draft.executable ? (
                <Button variant="primary" onClick={() => setRunOpen(true)}>
                  <Play size={14} aria-hidden />
                  {tRuns('start.action')}
                </Button>
              ) : (
                <Tooltip content={tErr('change_run.not_executable')}>
                  <span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">
                    <Button variant="primary" disabled>
                      <Play size={14} aria-hidden />
                      {tRuns('start.action')}
                    </Button>
                  </span>
                </Tooltip>
              )
            )}

            {draft.status === 'draft' && (
              draft.can_publish ? (
                <Button variant="primary" onClick={() => setPublishOpen(true)}>
                  <CheckCircle2 size={14} aria-hidden />
                  {t('review.publish')}
                </Button>
              ) : blockReason ? (
                <Tooltip content={t(`review.${blockReason}`)}>
                  <span tabIndex={0} className="inline-flex rounded-lg [&>button]:pointer-events-none">
                    <Button variant="primary" disabled>
                      <CheckCircle2 size={14} aria-hidden />
                      {t('review.publish')}
                    </Button>
                  </span>
                </Tooltip>
              ) : null
            )}
          </div>
        </header>

        {/* Metadata bar */}
        <dl className="m-0 grid grid-cols-2 gap-3 rounded-[10px] border border-line bg-panel px-4 py-3 text-[13px] md:grid-cols-4 xl:grid-cols-6">
          <div className="min-w-0">
            <dt className="text-xs text-dim">{t('detail.digest')}</dt>
            <dd className="m-0 mt-0.5 flex items-center gap-1.5">
              <Tooltip content={draft.content_digest}>
                <code tabIndex={0} className="truncate font-mono text-xs text-code-fg">
                  {shortDigest(draft.content_digest)}
                </code>
              </Tooltip>
              <button
                type="button"
                aria-label={t('detail.copyDigest')}
                onClick={() => void handleCopyDigest()}
                className="rounded p-1 text-dim hover:bg-panel-2 hover:text-fg"
              >
                {copiedDigest ? <Check size={12} className="text-ok" aria-hidden /> : <Copy size={12} aria-hidden />}
              </button>
            </dd>
          </div>
          <div className="min-w-0">
            <dt className="text-xs text-dim">{t('detail.author')}</dt>
            <dd className="m-0 mt-0.5 truncate">{draft.author || '—'}</dd>
          </div>
          <div className="min-w-0">
            <dt className="text-xs text-dim">{t('detail.reviewer')}</dt>
            <dd className="m-0 mt-0.5 truncate text-muted">{draft.reviewer || '—'}</dd>
          </div>
          <div className="min-w-0">
            <dt className="text-xs text-dim">{t('detail.updatedAt')}</dt>
            <dd className="m-0 mt-0.5 truncate">
              <Ago at={draft.updated_at} timezone={timezone} />
            </dd>
          </div>
          {draft.published_at && (
            <div className="min-w-0">
              <dt className="text-xs text-dim">{t('detail.publishedAt')}</dt>
              <dd className="m-0 mt-0.5 truncate text-muted">
                {formatDateTime(draft.published_at, timezone, { dateStyle: 'short', timeStyle: 'short' })}
              </dd>
            </div>
          )}
          {draft.status === 'draft' && draft.expires_at && (
            <div className="min-w-0">
              <dt className="text-xs text-dim">{t('list.expires', { date: '' }).trim()}</dt>
              <dd className="m-0 mt-0.5 truncate tabular-nums text-muted">
                {formatDateTime(draft.expires_at, timezone, { dateStyle: 'medium' })}
              </dd>
            </div>
          )}
          {draft.archived_at && (
            <div className="min-w-0">
              <dt className="text-xs text-dim">{t('detail.archivedAt')}</dt>
              <dd className="m-0 mt-0.5 truncate text-muted">
                {formatDateTime(draft.archived_at, timezone, { dateStyle: 'short', timeStyle: 'short' })}
              </dd>
            </div>
          )}
        </dl>

        {draft.status === 'draft' && !draft.executable && (
          <WarningBanner title={t('review.notExecutableHint')} />
        )}

        {draft.status === 'draft' && blockReason && (
          <p className="m-0 text-xs text-muted">{t(`review.${blockReason}`)}</p>
        )}

        {draft.archive_note && (
          <div className="rounded-[10px] border border-line bg-panel-2/40 px-4 py-2.5 text-[13px]">
            <span className="mr-2 text-xs font-medium text-dim">{t('review.archiveNote')}:</span>
            <span className="text-fg">{draft.archive_note}</span>
          </div>
        )}
      </div>

      <Tabs value={tab} onValueChange={value => setTab(value as DetailTab)}>
        <TabsList>
          <TabsTrigger value="evidence">{t('detail.tabs.evidence')}</TabsTrigger>
          <TabsTrigger value="plan">{t('detail.tabs.plan')}</TabsTrigger>
          <TabsTrigger value="files">{t('detail.tabs.files')}</TabsTrigger>
          <TabsTrigger value="findings">
            {t('detail.tabs.findings')}
            {(draft.error_count > 0 || draft.warning_count > 0) && (
              <Badge tone={draft.error_count > 0 ? 'bad' : 'warn'}>
                {draft.error_count + draft.warning_count}
              </Badge>
            )}
          </TabsTrigger>
        </TabsList>

        <TabsContent value="evidence">
          <EvidenceCompareTab
            draft={draft}
            selection={selection}
            onSelect={setSelection}
            onJumpToStep={stepId => {
              setFocusedTarget({ step: stepId });
              setTab('plan');
            }}
          />
        </TabsContent>

        <TabsContent value="plan">
          {editing ? (
            <PlanEditor
              initialPlan={draft.plan}
              pending={updatePlan.isPending}
              error={updatePlan.error?.message}
              onDirtyChange={setDirty}
              onSave={handleSavePlan}
              onCancel={handleCancelEdit}
            />
          ) : (
            <PlanTab
              draft={draft}
              focusedTarget={focusedTarget}
              onJumpToEvidence={eventId => {
                setSelection({ kind: 'event', eventId });
                setTab('evidence');
              }}
            />
          )}
        </TabsContent>

        <TabsContent value="files">
          <PackageFilesTab files={draft.files} />
        </TabsContent>

        <TabsContent value="findings">
          <FindingsTab
            draft={draft}
            onLocate={target => {
              setFocusedTarget(target);
              setTab('plan');
            }}
          />
        </TabsContent>
      </Tabs>

      <PublishDialog
        draft={draft}
        loadedDigest={loadedDigest}
        open={publishOpen}
        onOpenChange={setPublishOpen}
        onReload={handleReloadDraft}
      />

      <ArchiveDialog draftId={draft.id} open={archiveOpen} onOpenChange={setArchiveOpen} />

      <StartRunDialog
        revisionId={draft.id}
        open={runOpen}
        onOpenChange={setRunOpen}
        onReloadSkill={handleReloadDraft}
      />

      <ConfirmDialog
        open={confirmDiscardOpen}
        onOpenChange={setConfirmDiscardOpen}
        title={t('review.discardTitle')}
        confirm={t('review.discard')}
        onConfirm={() => {
          setConfirmDiscardOpen(false);
          setDirty(false);
          setEditing(false);
        }}
      >
        {t('review.discardText')}
      </ConfirmDialog>

      <ConfirmDialog
        open={leaveGuard.held}
        onOpenChange={next => {
          if (!next) leaveGuard.stay();
        }}
        title={t('review.discardTitle')}
        confirm={t('review.discard')}
        onConfirm={leaveGuard.leave}
      >
        {t('review.discardText')}
      </ConfirmDialog>
    </Page>
  );
}
