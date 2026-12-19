import { BookOpen, FileText, Sparkles } from 'lucide-react';
import { useEffect, useRef, useState, type ReactElement } from 'react';
import { Trans, useTranslation } from 'react-i18next';
import { Link, useLocation, useSearchParams } from 'react-router';
import { useIncidentOrigin } from '../incidents/origin';
import { ApiError } from '../../lib/api';
import { formatDateTime } from '../../lib/format';
import { useLeaveGuard } from '../../lib/leave';
import { useCanOperate, useTimezone } from '../../lib/session';
import { Badge, Button, ConfirmDialog, EmptyState, InfoTip, Panel, Spinner, StatusDot, TagInput, Tooltip } from '../../ui';
import {
  reviewSelection, useCreatePostmortem, usePostmortemStep, usePostmortemView, useReloadPostmortem, useSavePostmortem,
  type AiField, type Postmortem, type PostmortemView,
} from './api';
import { actionConflict, createDraft, hasActionDetails, isDirty, isOutdated, keepChanges, newKey, reviewInputsChanged, saveBody, syncDraft, type Draft, type Form } from './draft';
import { ActionItemsEditor, AiMark, Disposal, ImpactFacts, LongText, ReadText, Section, TimelineEditor } from './parts';
import { EpisodePicker } from './EpisodePicker';
import { ReviewHistory } from './ReviewHistory';
import { PostmortemBadge } from './PostmortemBadge';

/** A disabled button shows no tooltip of its own, so the reason hangs on a focusable wrapper. */
function WithReason({ reason, children }: { reason: string | null; children: ReactElement }) {
  if (!reason) return children;
  return <Tooltip content={reason}><span tabIndex={0} className="inline-flex [&>button]:pointer-events-none">{children}</span></Tooltip>;
}

/** The longest root cause a postmortem keeps, in characters, as the server counts them. */
const rootCauseMax = 4000;
const aiFieldNames: AiField[] = ['summary', 'root_cause', 'lessons'];

function PostmortemEditor({ view, incidentId }: { view: PostmortemView; incidentId: number }) {
  const { t } = useTranslation('postmortem');
  const unknownEpisode = !view.durations?.episode_number;
  const canEdit = useCanOperate() && !unknownEpisode;
  const origin = useIncidentOrigin();
  const timezone = useTimezone();
  const postmortem = view.postmortem as Postmortem;
  const confirmed = postmortem.status === 'confirmed';

  const [editor, setEditor] = useState(() => createDraft(postmortem));
  const [preview, setPreview] = useState<{ draft: Draft; confirmed: boolean } | null>(null);
  const form = preview?.draft.form ?? editor.form;
  const editable = canEdit && !preview;
  const actionsChanged = preview && actionConflict(editor, preview.draft);
  const setForm = (update: (current: Form) => Form) => setEditor(current => ({ ...current, form: update(current.form) }));
  // Each AI-filled field gets a new revision, so its new text eases in rather than snapping.
  const [revisions, setRevisions] = useState<Record<AiField, number>>({ summary: 0, root_cause: 0, lessons: 0 });
  const fresh = useRef(new Set<number>()).current;
  const dirty = isDirty(editor);

  const synced = syncDraft(editor, postmortem);
  if (synced !== editor) setEditor(synced);

  const save = useSavePostmortem(incidentId);
  const confirm = usePostmortemStep(incidentId, 'confirm');
  const draft = usePostmortemStep(incidentId, 'draft');
  const saveCase = usePostmortemStep(incidentId, 'case');
  const busy = save.isPending || confirm.isPending || draft.isPending || saveCase.isPending;
  const failed = [save, confirm, draft, saveCase].find(mutation => mutation.isError)?.error ?? null;
  const conflict = isOutdated(editor, postmortem) || (failed instanceof ApiError && failed.code === 'postmortem.conflict');
  const reopened = !view.eligible && !unknownEpisode;
  const timing = view.durations;
  const previous = !!timing && timing.episode_number < timing.episode_count;
  const confirmLabel = previous && !unknownEpisode && !reopened
    ? t('confirm.episode', { number: timing.episode_number })
    : t('confirm.button');
  const reloadView = useReloadPostmortem(incidentId, postmortem.id);
  const [reloading, setReloading] = useState<'load' | 'review' | null>(null);

  // A dialog must never transfer consent to a different draft, investigation or episode.
  const [question, ask] = useState<{ action: 'draft' | 'confirm' | 'import'; view: PostmortemView } | null>(null);
  const asking = question?.action;
  if (question && (question.view.postmortem?.version !== postmortem.version ||
    question.view.latest_episode_id !== view.latest_episode_id || question.view.eligible !== view.eligible ||
    (asking === 'import' && question.view.investigation !== view.investigation))) ask(null);
  const leave = useLeaveGuard(dirty && canEdit, reviewSelection);

  const adopt = (next: PostmortemView) => {
    if (next.postmortem?.id !== postmortem.id) return;
    setEditor(createDraft(next.postmortem));
  };
  const reset = () => [save, confirm, draft, saveCase].forEach(mutation => mutation.reset());
  const resolve = (next: Draft) => {
    setEditor(next);
    setPreview(null);
    reset();
  };
  const reload = async (action: 'load' | 'review') => {
    setReloading(action);
    try {
      const latest = (await reloadView()).postmortem;
      if (!latest) return;
      const next = createDraft(latest);
      if (action === 'review') setPreview({ draft: next, confirmed: latest.status === 'confirmed' });
      else resolve(next);
    } catch {
      // The conflict note stays; the button can be pressed again.
    } finally {
      setReloading(null);
    }
  };
  const reviewOrKeep = () => {
    if (!preview || isOutdated(preview.draft, postmortem)) void reload('review');
    else resolve(keepChanges(editor, preview.draft, preview.confirmed));
  };

  /** Saves pending edits first, so a step never acts on an older version than the one on screen. */
  const flush = async (): Promise<number | null> => {
    if (!dirty) return editor.base.version;
    try {
      const saved = await save.mutateAsync({ id: postmortem.id, body: saveBody(editor) });
      // PUT returns a fresh view. A second writer may have committed before that read.
      if (saved.postmortem?.id !== postmortem.id || saved.postmortem.version !== editor.base.version + 1) return null;
      adopt(saved);
      return saved.eligible && saved.latest_episode_id === view.latest_episode_id ? saved.postmortem.version : null;
    } catch {
      return null;
    }
  };
  const runStep = async (step: typeof confirm, after?: (view: PostmortemView) => void) => {
    if (conflict || reopened || busy) return;
    reset();
    const version = await flush();
    if (version === null) return;
    step.mutate({ id: postmortem.id, version, latestEpisodeId: view.latest_episode_id }, { onSuccess: next => { adopt(next); after?.(next); } });
  };

  const setText = (field: AiField, value: string) =>
    setForm(current => ({ ...current, [field]: value, ai_fields: current.ai_fields.filter(name => name !== field) }));
  const bump = (fields: AiField[]) => setRevisions(current => ({ ...current, ...Object.fromEntries(fields.map(field => [field, current[field] + 1])) }));

  const startDraft = () => {
    ask(null);
    void runStep(draft, next => bump(next.postmortem?.ai_fields ?? []));
  };
  const importConclusion = () => {
    ask(null);
    if (!view.investigation) return;
    setForm(current => ({ ...current, root_cause: conclusion, ai_fields: [...new Set<AiField>([...current.ai_fields, 'root_cause'])] }));
    bump(['root_cause']);
  };

  const aiOn = (field: AiField) => !confirmed && form.ai_fields.includes(field);
  const hasText = aiFieldNames.some(field => form[field].trim() !== '');
  const blankLine = form.timeline.some(item => !item.omitted && !item.text.trim());
  const blankItem = form.action_items.some(item => !item.text.trim() && hasActionDetails(item));
  const missingOwner = form.action_items.some(item => item.owner_kind === 'user' ? !item.owner_user_id : item.owner_kind === 'team' && !item.owner.trim());
  const missingNote = form.action_items.some(item => item.status === 'done' && item.effect && !item.effect_note?.trim() &&
    !reviewInputsChanged(item, editor.savedActions.find(old => old.id === item.id)));
  const rootCauseMissing = !form.root_cause.trim();
  const saveReason = blankLine ? t('reason.blankLine') : blankItem ? t('reason.blankItem') :
    missingOwner ? t('effect.missingOwner') : missingNote ? t('effect.missingNote') : confirmed && rootCauseMissing ? t('reason.rootCause') : null;
  const confirmReason = reopened ? t('reason.reopened') : unknownEpisode ? t('unknownEpisode') : rootCauseMissing ? t('reason.rootCause') : saveReason;
  const draftReason = previous ? t('reason.previous') : reopened ? t('reason.reopened') : !view.ai.model_configured ? t('reason.noModel') : saveReason;
  const investigation = view.investigation;
  // A report that found no fault is carried over as that finding, cut to what the field holds.
  const conclusion = Array.from(investigation?.root_cause || (investigation?.no_fault ? t('noFaultConclusion', { reason: investigation.no_fault }) : '')).slice(0, rootCauseMax).join('');
  const canImport = canEdit && !reopened && !previous && !confirmed && !!conclusion && conclusion !== form.root_cause;
  const investigationState = investigation?.status === 'confirmed' ? 'confirmed' : 'unconfirmed';
  const casePending = previous ? t('reason.previous') : reopened ? t('reason.reopened') : saveReason;

  const textField = (field: AiField, label: string, max: number, extra?: ReactElement | false) => (
    <Section title={label} extra={<>{aiOn(field) && <AiMark />}{extra}</>}>
      <div key={revisions[field]} className={revisions[field] ? 'ui-swap' : undefined}>
        {editable ? <LongText label={label} value={form[field]} maxLength={max} onChange={value => setText(field, value)} /> : <ReadText text={form[field]} />}
      </div>
    </Section>
  );

  const hasDisposal = !unknownEpisode && ((view.disposal.actions?.length ?? 0) > 0 || (view.disposal.workflow_runs?.length ?? 0) > 0);
  const hasHistory = (view.history?.length ?? 0) > 0;
  const hasSidebar = hasDisposal || hasHistory;
  const impactContent = (
    <div className={hasSidebar ? 'flex flex-col gap-3 px-[var(--panel-gutter)] py-3' : 'flex flex-wrap items-center gap-x-5 gap-y-2.5 px-[var(--panel-gutter)] py-2.5'}>
      <div className={hasSidebar ? undefined : 'min-w-[220px] flex-1'}>
        {editable ? (
          <TagInput
            aria-label={t('impact.services')} placeholder={t('impact.addService')} value={form.services} max={30} mono
            accept={word => word.length <= 100} onChange={services => setForm(current => ({ ...current, services }))}
          />
        ) : form.services.length > 0 ? (
          <div className="flex flex-wrap gap-1">{form.services.map(name => <span key={name} className="rounded-md bg-panel-2 px-2 font-mono text-xs leading-6">{name}</span>)}</div>
        ) : (
          <p className="m-0 text-[13px] text-dim">{t('impact.noServices')}</p>
        )}
      </div>
      {view.durations && (
        <div className={hasSidebar ? undefined : 'min-w-0'}>
          <ImpactFacts durations={view.durations} timezone={timezone} />
        </div>
      )}
    </div>
  );

  // One solid button: Save while there are edits, otherwise Confirm on a draft.
  const primary = dirty ? 'save' : confirmed ? null : 'confirm';

  return (
    <div className="flex flex-col gap-4">
      <div className="flex flex-wrap items-center gap-x-3 gap-y-2">
        <PostmortemBadge status={postmortem.status} previous={reopened || previous || unknownEpisode} />
        {unknownEpisode && <span className="text-[13px] text-muted">{t('rounds.readOnly')}</span>}
        {view.durations && !unknownEpisode && view.durations.episode_count > 1 && (
          <span className="text-[13px] tabular-nums text-muted">
            {t('reviewEpisode', { number: view.durations.episode_number, total: view.durations.episode_count })}
          </span>
        )}
        {confirmed && postmortem.confirmed_at ? (
          <span className="text-[13px] text-muted">
            <Trans t={t} i18nKey="confirmedBy" values={{ name: postmortem.confirmed_by_name || t('someone'), when: formatDateTime(postmortem.confirmed_at, timezone, { dateStyle: 'medium', timeStyle: 'short' }) }} components={{ name: <span className="text-fg" /> }} />
          </span>
        ) : (
          <span className="text-[13px] text-muted">{t('updatedBy', { name: postmortem.updated_by_name || postmortem.created_by_name || t('someone'), when: formatDateTime(postmortem.updated_at, timezone, { dateStyle: 'medium', timeStyle: 'short' }) })}</span>
        )}
        {reopened && <span className="ui-reveal"><Badge tone="warn">{t('reopened')}</Badge></span>}
        {dirty && canEdit && <span className="ui-reveal inline-flex items-center gap-1.5 text-xs text-warn"><StatusDot tone="warn" size="xs" />{t('unsaved')}</span>}
        {view.case && (
          <span className="ui-reveal inline-flex items-center gap-2 text-[13px]">
            <Link to={`/knowledge/documents/${view.case.document_id}`} className="motion-fast inline-flex items-center gap-1.5 font-medium text-accent-fg transition-colors hover:underline">
              <BookOpen size={14} aria-hidden />{t('case.link')}
            </Link>
            {view.case.stale && <Badge tone="warn">{t('case.stale')}</Badge>}
          </span>
        )}
        {view.page ? (
          <span className="ui-reveal inline-flex items-center gap-1.5 text-[13px]">
            <Link to={`/reports/${view.page.page_id}/v/${view.page.version}`} className="motion-fast inline-flex items-center gap-1.5 font-medium text-accent-fg transition-colors hover:underline">
              <FileText size={14} aria-hidden />{t('page.open')}
            </Link>
            <span className="text-xs tabular-nums text-dim">{t('page.version', { version: view.page.version })}</span>
          </span>
        ) : !unknownEpisode && (
          <span className="text-xs text-dim">{t('page.unpublished')}</span>
        )}
        {editable && (
          <div className="ml-auto flex flex-wrap items-center gap-2">
            {!confirmed && (
              <WithReason reason={draftReason}>
                <Button size="sm" disabled={busy || conflict || !!draftReason} onClick={() => (hasText ? ask({ action: 'draft', view }) : startDraft())}>
                  {draft.isPending ? <Spinner /> : <Sparkles size={14} aria-hidden />}
                  {draft.isPending ? t('draft.running') : t('draft.button')}
                </Button>
              </WithReason>
            )}
            {confirmed && (!view.case || view.case.stale) && (
              <WithReason reason={casePending}>
                <Button size="sm" disabled={busy || conflict || !!casePending} onClick={() => void runStep(saveCase)}>
                  {saveCase.isPending ? <Spinner /> : <BookOpen size={14} aria-hidden />}
                  {view.case ? t('case.update') : t('case.save')}
                </Button>
              </WithReason>
            )}
            {!confirmed && (
              <WithReason reason={confirmReason}>
                <Button size="sm" variant={primary === 'confirm' ? 'primary' : 'secondary'} disabled={busy || conflict || !!confirmReason} onClick={() => (form.ai_fields.length > 0 ? ask({ action: 'confirm', view }) : void runStep(confirm))}>
                  {confirm.isPending && <Spinner />}{confirmLabel}
                </Button>
              </WithReason>
            )}
            {dirty && (
              <WithReason reason={saveReason}>
                <Button
                  size="sm" variant="primary" className="ui-reveal" disabled={busy || conflict || !!saveReason}
                  onClick={() => { reset(); void flush(); }}
                >
                  {save.isPending && <Spinner />}{t('save')}
                </Button>
              </WithReason>
            )}
          </div>
        )}
        {canEdit && (conflict || preview) && (
          <div className="ui-reveal flex basis-full flex-wrap items-center gap-x-3 gap-y-1.5 text-[13px] text-warn">
            <span role="alert">{t(actionsChanged ? 'effect.conflict' : preview ? 'conflict.review' : 'conflict.text')}</span>
            <Button size="sm" disabled={!!reloading || busy} onClick={() => void reload('load')}>{reloading === 'load' && <Spinner />}{t(dirty ? 'conflict.discard' : 'conflict.reload')}</Button>
            {dirty && <Button size="sm" disabled={!!reloading || busy} onClick={reviewOrKeep}>{reloading === 'review' && <Spinner />}{t(actionsChanged ? 'effect.keepOther' : preview ? 'conflict.keep' : 'conflict.compare')}</Button>}
          </div>
        )}
        {failed && !conflict && <p role="alert" className="ui-reveal m-0 basis-full text-[13px] text-bad">{failed.message}</p>}
      </div>

      <div inert={busy || !!reloading} className={hasSidebar ? 'flex flex-wrap items-start gap-3.5' : 'flex flex-col gap-3.5'}>
        {!hasSidebar && <Panel title={t('fields.impact')}>{impactContent}</Panel>}
        <div className={`min-w-0 ${hasSidebar ? 'flex-[999_1_560px]' : 'w-full'} motion-base transition-opacity ${draft.isPending ? 'opacity-60' : ''}`}>
          <Panel>
            {textField('summary', t('fields.summary'), 2000)}
            <Section title={t('fields.timeline')} extra={<span className="-ml-2"><InfoTip>{t('timeline.onsetHint')}</InfoTip></span>}>
              <TimelineEditor
                items={form.timeline} editable={editable} timezone={timezone} fresh={fresh} newKey={newKey}
                onChange={update => setForm(current => ({ ...current, timeline: update(current.timeline) }))}
              />
            </Section>
            {textField('root_cause', t('fields.rootCause'), rootCauseMax, !!investigation && (
              <>
                <Link className="text-xs font-normal text-accent-fg hover:underline" state={origin}
                  to={`/incidents/${incidentId}?report=${investigation.report_id}#investigation`}>
                  {t('import.report', { id: investigation.report_id, state: t(`import.${investigationState}`) })}
                </Link>
                {editable && canImport && (
                  <Button
                    variant="ghost" size="sm" className="ml-auto" disabled={busy || conflict}
                    onClick={() => (form.root_cause.trim() ? ask({ action: 'import', view }) : importConclusion())}
                  >
                    <Sparkles size={13} aria-hidden />{t('import.button')}
                  </Button>
                )}
              </>
            ))}
            <Section title={t('fields.actionItems')}>
              <ActionItemsEditor
                incidentId={incidentId} reviewId={postmortem.id}
                items={form.action_items} confirmed={confirmed} saved={(preview?.draft ?? editor).savedActions}
                observations={conflict && !preview ? undefined : view.observations} editable={editable} timezone={timezone} fresh={fresh} newKey={newKey}
                onChange={update => setForm(current => ({ ...current, action_items: update(current.action_items) }))}
              />
            </Section>
            {textField('lessons', t('fields.lessons'), 4000)}
          </Panel>
        </div>

        {hasSidebar && (
          <div className="flex min-w-0 flex-[1_1_clamp(300px,28.75%,400px)] flex-col gap-3.5 lg:sticky lg:top-4 lg:self-start lg:max-h-[calc(100dvh-2rem)] lg:overflow-y-auto">
            <Panel title={t('fields.impact')}>
              {impactContent}
            </Panel>
            <ReviewHistory incidentId={incidentId} view={view} />
            {hasDisposal && (
              <Panel title={t('fields.disposal')}>
                <div className="px-[var(--panel-gutter)] py-2.5"><Disposal disposal={view.disposal} timezone={timezone} /></div>
              </Panel>
            )}
          </div>
        )}
      </div>

      <ConfirmDialog
        open={asking === 'draft'} onOpenChange={open => { if (!open) ask(null); }} tone="primary"
        title={t('draft.overwriteTitle')} confirm={t('draft.overwrite')} onConfirm={startDraft}
      >
        {t('draft.overwriteText')}
      </ConfirmDialog>
      <ConfirmDialog
        open={asking === 'import'} onOpenChange={open => { if (!open) ask(null); }} tone="primary"
        title={t('import.replaceTitle')} confirm={t('import.replace')} onConfirm={importConclusion}
      >
        {t('import.replaceText', { source: t(investigationState === 'confirmed' ? 'import.sourceConfirmed' : 'import.sourceUnconfirmed') })}
      </ConfirmDialog>
      <ConfirmDialog
        open={asking === 'confirm'} onOpenChange={open => { if (!open) ask(null); }} tone="primary"
        title={t('confirm.aiTitle')} confirm={confirmLabel} onConfirm={() => { ask(null); void runStep(confirm); }}
      >
        {t('confirm.aiText')}
      </ConfirmDialog>
      <ConfirmDialog
        open={leave.held} onOpenChange={open => { if (!open) leave.stay(); }} title={t('discard.title')} confirm={t('discard.confirm')}
        onConfirm={leave.leave}
      >
        {t('discard.text')}
      </ConfirmDialog>
    </div>
  );
}

/** The incident's postmortem: started from here once the incident is over, then written, confirmed and kept as a case. */
export function PostmortemPanel({ incidentId, over }: { incidentId: number; over: boolean }) {
  const { t } = useTranslation('postmortem');
  const canEdit = useCanOperate();
  const [params, setParams] = useSearchParams();
  const { state } = useLocation();
  const selection = reviewSelection(params);
  const view = usePostmortemView(incidentId, selection);
  const create = useCreatePostmortem(incidentId);

  // Resolve an old incident-only link once. Background invalidation after a reopen
  // must keep the editor on its original record, including an unsaved draft.
  useEffect(() => {
    if (selection || !view.data?.postmortem || view.isFetching || params.get('tab') !== 'postmortem') return;
    const next = new URLSearchParams(params);
    next.set('postmortem_id', String(view.data.postmortem.id));
    setParams(next, { replace: true, state });
  }, [selection, view.data, view.isFetching, params, setParams, state]);

  if (view.isPending) {
    return (
      <div role="status" aria-label={t('loading')} className="flex flex-wrap items-start gap-4">
        <div className="flex min-w-0 flex-[999_1_560px] flex-col gap-3 rounded-[10px] border border-line bg-panel px-5 py-4">
          <div className="ui-skeleton h-4 w-24 rounded" />
          <div className="ui-skeleton h-16 rounded-lg" />
          <div className="ui-skeleton h-4 w-24 rounded" />
          <div className="ui-skeleton h-24 rounded-lg" />
        </div>
        <div className="ui-skeleton h-40 min-w-0 flex-[1_1_300px] rounded-[10px]" />
      </div>
    );
  }
  if (!view.data) {
    return <Panel><EmptyState tone="bad" title={t('failed')} action={
      <div className="flex gap-2">
        <Button size="sm" onClick={() => void view.refetch()}>{t('retry')}</Button>
        {selection && <Button size="sm" onClick={() => {
          const next = new URLSearchParams(params);
          next.delete('postmortem_id');
          next.delete('episode_id');
          setParams(next, { replace: true, state });
        }}>{t('rounds.latest')}</Button>}
      </div>
    }>{view.error?.message}</EmptyState></Panel>;
  }
  const data = view.data;
  const eligible = over && data.eligible;
  const multiple = data.episodes?.length > 1;
  const unassignedOnly = multiple && !data.latest_episode_id;
  const emptyTitle = unassignedOnly ? t('rounds.choose')
    : !eligible ? t('empty.notOver') : multiple ? t('rounds.noReview') : t('empty.title');
  return (
    <div className="page-enter flex min-w-0 flex-col gap-4">
      {multiple && <EpisodePicker key={selection} view={data} incidentId={incidentId} disabled={create.isPending} />}
      {!data.postmortem && <ReviewHistory key={data.selected_episode_id} incidentId={incidentId} view={data} />}
      {data.postmortem ? (
        <PostmortemEditor key={data.postmortem.id} view={{ ...data, eligible }} incidentId={incidentId} />
      ) : (
        <Panel>
          <EmptyState
            icon={<FileText size={20} />}
            title={emptyTitle}
            action={eligible && canEdit ? (
              <Button variant="primary" disabled={create.isPending} onClick={() => create.mutate(data)}>{create.isPending && <Spinner />}{t('empty.start')}</Button>
            ) : undefined}
          >
            {create.isError ? <span role="alert" className="text-bad">{create.error.message}</span>
              : !eligible && data.selected_episode_id && !data.history?.length ? t('history.empty') : undefined}
          </EmptyState>
        </Panel>
      )}
    </div>
  );
}
